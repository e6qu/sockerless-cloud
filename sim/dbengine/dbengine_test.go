package dbengine

import (
	"io"
	"net"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

func TestListenLoopbackGivesEachIdentityItsOwnAddress(t *testing.T) {
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := probe.Addr().(*net.TCPAddr).Port
	_ = probe.Close()
	t.Cleanup(func() { ReleaseLoopback("project-a/orders"); ReleaseLoopback("project-a/billing") })

	first, err := ListenLoopback("project-a/orders", port)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := ListenLoopback("project-a/billing", port)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	for _, listener := range []net.Listener{first, second} {
		address := listener.Addr().(*net.TCPAddr)
		if !address.IP.IsLoopback() || address.Port != port {
			t.Fatalf("listener address %s, want a loopback address at port %d", address, port)
		}
	}
	if first.Addr().String() == second.Addr().String() {
		t.Fatalf("two identities share %s", first.Addr())
	}

	// One identity has one address: a second listener under it binds the
	// same address, which its first listener still holds.
	if duplicate, err := ListenLoopback("project-a/orders", port); err == nil {
		got := duplicate.Addr().String()
		_ = duplicate.Close()
		t.Fatalf("a second listener for one identity bound %s beside %s", got, first.Addr())
	}
	_ = first.Close()
	again, err := ListenLoopback("project-a/orders", port)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if again.Addr().String() != first.Addr().String() {
		t.Fatalf("the identity's address moved from %s to %s", first.Addr(), again.Addr())
	}
}

// TestListenLoopbackKeepsTheAdvertisedPort pins that a taken port is an error,
// never a different port: the control plane advertises the engine's port, and
// an endpoint serving another one would make that coordinate a lie.
func TestListenLoopbackKeepsTheAdvertisedPort(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux refuses a specific-address bind under a listening wildcard socket")
	}
	occupant, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupant.Close()
	port := occupant.Addr().(*net.TCPAddr).Port
	listener, err := ListenLoopback("db-1", port)
	if err == nil {
		got := listener.Addr().String()
		_ = listener.Close()
		t.Fatalf("ListenLoopback bound %s while every loopback address's port %d was taken", got, port)
	}
}

func TestSelfSignedCertificateIsGeneratedOnce(t *testing.T) {
	certificate := SelfSignedCertificate("Managed database simulator")
	first, err := certificate()
	if err != nil {
		t.Fatal(err)
	}
	second, err := certificate()
	if err != nil {
		t.Fatal(err)
	}
	if first.Leaf == nil || first.Leaf.Subject.CommonName != "Managed database simulator" {
		t.Fatalf("certificate subject = %v", first.Leaf)
	}
	if string(first.Certificate[0]) != string(second.Certificate[0]) {
		t.Fatal("a second call generated a different certificate")
	}
}

func TestQuoting(t *testing.T) {
	for _, testCase := range []struct{ got, want string }{
		{QuoteIdentifier(`app"user`), `"app""user"`},
		{QuoteMySQLIdentifier("app`db"), "`app``db`"},
		{QuoteLiteral(`it's \n`), `'it''s \n'`},
		{QuoteMySQLLiteral(`it's \'`), `'it''s \\'''`},
		{ShellQuote(`it's`), `'it'\''s'`},
	} {
		if testCase.got != testCase.want {
			t.Errorf("quoted %s, want %s", testCase.got, testCase.want)
		}
	}
}

// TestRelayPropagatesHalfClose checks that a client finishing its side
// reaches the engine as EOF while the engine's answer still reaches the client.
func TestRelayPropagatesHalfClose(t *testing.T) {
	clientSide, proxyClient := tcpPair(t)
	proxyEngine, engineSide := tcpPair(t)
	go relay(proxyClient, proxyEngine)

	if _, err := clientSide.Write([]byte("SELECT 1")); err != nil {
		t.Fatal(err)
	}
	if err := clientSide.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	_ = engineSide.SetDeadline(time.Now().Add(5 * time.Second))
	request, err := io.ReadAll(engineSide)
	if err != nil || string(request) != "SELECT 1" {
		t.Fatalf("engine read %q, %v", request, err)
	}
	if _, err := engineSide.Write([]byte("1")); err != nil {
		t.Fatal(err)
	}
	_ = engineSide.Close()
	_ = clientSide.SetDeadline(time.Now().Add(5 * time.Second))
	answer, err := io.ReadAll(clientSide)
	if err != nil || string(answer) != "1" {
		t.Fatalf("client read %q, %v", answer, err)
	}
}

func tcpPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		connection, _ := listener.Accept()
		accepted <- connection
	}()
	dialed, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)))
	if err != nil {
		t.Fatal(err)
	}
	other := <-accepted
	t.Cleanup(func() { _ = dialed.Close(); _ = other.Close() })
	return dialed, other
}

func TestAnEngineWithoutAnImageIsRefused(t *testing.T) {
	i := &Instance{Name: "no-image", Engine: Postgres16}
	if _, _, _, err := i.start(); err == nil || !strings.Contains(err.Error(), "names no image") {
		t.Fatalf("an engine with no image started: %v", err)
	}
	if got := Postgres16.WithImage("example/postgres:16").Image; got != "example/postgres:16" {
		t.Fatalf("WithImage: %q", got)
	}
}

type firstLineSink struct {
	once    sync.Once
	written chan struct{}
}

func (s *firstLineSink) WriteLog(sim.LogLine) { s.once.Do(func() { close(s.written) }) }

// TestDiscardEndsAnEngineStillInitialising pins that deleting a resource whose
// MySQL engine is still laying down its data directory does not wait out the
// stop grace: the image's entrypoint ignores SIGTERM until it has initialised.
func TestDiscardEndsAnEngineStillInitialising(t *testing.T) {
	if _, err := sim.InitDocker("aws", true, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	volume := "sockerless-dbengine-discard-" + suffix
	t.Cleanup(func() { sim.RemoveVolumeSettled(volume, "test") })
	sink := &firstLineSink{written: make(chan struct{})}
	instance := &Instance{
		Name:     "discard test",
		Engine:   MySQL80.WithImage("mirror.gcr.io/library/mysql:8.0"),
		Volume:   volume,
		Labels:   map[string]string{"sockerless-dbengine-discard-test": suffix},
		Platform: FixedPlatform("linux/amd64"),
		Environment: func() (map[string]string, error) {
			return map[string]string{"MYSQL_ROOT_PASSWORD": "discard-test"}, nil
		},
		Log: sink,
	}
	started := make(chan error, 1)
	go func() { started <- instance.Ensure() }()
	select {
	case <-sink.written:
	case err := <-started:
		t.Fatalf("the engine start ended before the engine wrote a line: %v", err)
	}
	// The container writes before the start records it, so Discard may land in
	// either order; it ends the engine both ways.
	begun := time.Now()
	if err := instance.Discard(); err != nil {
		t.Fatalf("Discard: %v", err)
	}
	if elapsed := time.Since(begun); elapsed >= stopGrace {
		t.Fatalf("Discard took %s, the stop grace or longer", elapsed)
	}
	if err := <-started; err == nil {
		t.Fatal("the engine start succeeded after Discard")
	}
	existing, err := sim.FindExistingContainers(instance.Labels)
	if err != nil {
		t.Fatal(err)
	}
	for _, container := range existing {
		if container.Running {
			t.Fatalf("container %s still runs after Discard", container.ID)
		}
	}
}

// An engine that stops before it accepts clients is reported with its exit
// status and its last output, which says why it stopped: the engine's own log
// sink may be a store the reader of the error cannot see.
func TestEnsureReportsWhyTheEngineStopped(t *testing.T) {
	if _, err := sim.InitDocker("aws", true, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	volume := "sockerless-dbengine-stopped-" + suffix
	t.Cleanup(func() { sim.RemoveVolumeSettled(volume, "test") })
	engine := MySQL80.WithImage("mirror.gcr.io/library/mysql:8.0")
	engine.Args = []string{"--no-such-engine-option"}
	instance := &Instance{
		Name:     "stopped engine test",
		Engine:   engine,
		Volume:   volume,
		Labels:   map[string]string{"sockerless-dbengine-stopped-test": suffix},
		Platform: FixedPlatform("linux/amd64"),
		Environment: func() (map[string]string, error) {
			return map[string]string{"MYSQL_ROOT_PASSWORD": "stopped-test"}, nil
		},
	}
	t.Cleanup(func() { _ = instance.Discard() })
	err := instance.Ensure()
	if err == nil {
		t.Fatal("an engine refusing its arguments started")
	}
	if !strings.Contains(err.Error(), "exited with status 1") || !strings.Contains(err.Error(), "no-such-engine-option") {
		t.Fatalf("the error does not say how and why the engine stopped: %v", err)
	}
}

// engineOutput passes every line on and keeps only the last
// engineOutputLines of the current container.
func TestEngineOutputKeepsTheLastLinesOfTheCurrentContainer(t *testing.T) {
	var next collectingSink
	var output engineOutput
	output.begin(&next).WriteLog(sim.LogLine{Text: "from an earlier container"})
	sink := output.begin(&next)
	for n := 0; n < engineOutputLines+5; n++ {
		sink.WriteLog(sim.LogLine{Text: "line " + strconv.Itoa(n)})
	}
	if len(next.lines) != engineOutputLines+6 {
		t.Fatalf("the instance's sink got %d lines, want %d", len(next.lines), engineOutputLines+6)
	}
	kept := strings.Split(output.last(), "\n")
	if len(kept) != engineOutputLines || kept[0] != "line 5" || kept[len(kept)-1] != "line "+strconv.Itoa(engineOutputLines+4) {
		t.Fatalf("kept %d lines from %q to %q", len(kept), kept[0], kept[len(kept)-1])
	}
}

type collectingSink struct {
	mu    sync.Mutex
	lines []string
}

func (s *collectingSink) WriteLog(line sim.LogLine) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lines = append(s.lines, line.Text)
}

// An identifier serving two ports takes an address on which both are free:
// another process holding one of them on the address the identifier would
// otherwise take moves it to the next.
func TestListenLoopbackPortsSkipsAnAddressHoldingOneOfThem(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux routes all of 127.0.0.0/8 to the loopback interface")
	}
	ports := make([]int, 2)
	for i := range ports {
		probe, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ports[i] = probe.Addr().(*net.TCPAddr).Port
		_ = probe.Close()
	}
	const identifier = "cache-with-two-ports"
	var seed byte = 2
	for i := 0; i < len(identifier); i++ {
		seed += identifier[i]
	}
	derived := "127.0.0." + strconv.Itoa(2+int(seed)%253)
	squatter, err := net.Listen("tcp", net.JoinHostPort(derived, strconv.Itoa(ports[1])))
	if err != nil {
		t.Fatal(err)
	}
	defer squatter.Close()
	t.Cleanup(func() { ReleaseLoopback(identifier) })
	listeners, err := ListenLoopbackPorts(identifier, ports)
	if err != nil {
		t.Fatal(err)
	}
	for _, listener := range listeners {
		defer listener.Close()
		if host, _, _ := net.SplitHostPort(listener.Addr().String()); host == derived {
			t.Fatalf("bound %s on the address another process holds a port of", listener.Addr())
		}
	}
	first, _, _ := net.SplitHostPort(listeners[0].Addr().String())
	second, _, _ := net.SplitHostPort(listeners[1].Addr().String())
	if first != second {
		t.Fatalf("the ports took two addresses, %s and %s", first, second)
	}
}

// Output answers a command's standard output alone, and a failing command's
// error carries what it wrote without the engine's stream framing. JoinNetwork
// attaches the engine once and leaves an engine already on the network as it
// joined.
func TestOutputAndJoinNetworkReachTheRunningEngine(t *testing.T) {
	if _, err := sim.InitDocker("aws", true, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	suffix := strconv.FormatInt(time.Now().UnixNano(), 10)
	volume := "sockerless-dbengine-output-" + suffix
	network := "sockerless-dbengine-output-" + suffix
	t.Cleanup(func() { sim.RemoveVolumeSettled(volume, "test") })
	instance := &Instance{
		Name:     "output test",
		Engine:   Postgres16.WithImage("mirror.gcr.io/library/postgres:16-alpine"),
		Volume:   volume,
		Labels:   map[string]string{"sockerless-dbengine-output-test": suffix},
		Platform: FixedPlatform("linux/" + runtime.GOARCH),
		Environment: func() (map[string]string, error) {
			return PostgresEnvironment("output", "output-test", "output"), nil
		},
	}
	t.Cleanup(func() {
		if err := sim.RemoveDockerNetwork(network); err != nil {
			t.Error(err)
		}
	})
	if _, err := instance.Output([]string{"true"}); err == nil {
		t.Fatal("Output ran a command with no engine running")
	}
	t.Cleanup(func() { _ = instance.Discard() })
	if err := instance.Ensure(); err != nil {
		t.Fatal(err)
	}
	out, err := instance.Output([]string{"psql", "-U", "output", "-At", "-c", "SELECT 6 * 7"})
	if err != nil || out != "42\n" {
		t.Fatalf("Output = %q, %v; want \"42\\n\"", out, err)
	}
	_, err = instance.Output([]string{"sh", "-c", "echo refused >&2; exit 3"})
	if err == nil || !strings.HasSuffix(err.Error(), "engine command exited 3: refused") {
		t.Fatalf("a failing command's error = %v", err)
	}
	for range 2 {
		if err := instance.JoinNetwork(network, []string{"primary"}); err != nil {
			t.Fatalf("JoinNetwork: %v", err)
		}
	}
	_, handle := instance.snapshot()
	joined, err := sim.ContainerNetworkAddresses(t.Context(), handle.ContainerID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := joined[network]; !ok {
		t.Fatalf("the engine's networks %v miss %s", joined, network)
	}
}
