package placement

import (
	"bytes"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

func TestContainerBackendRunsSessions(t *testing.T) {
	sim.InitDocker("aws", true, t.TempDir())
	platform := "linux/" + runtime.GOARCH
	if err := sim.PullImage(t.Context(), testImage, platform); err != nil {
		t.Fatal(err)
	}
	handle, err := ContainerBackend{}.Place(t.Context(), Workload{
		Image:        testImage,
		Architecture: platform,
		Command:      []string{"sleep", "300"},
		Name:         "sockerless-sim-placement-session-" + time.Now().Format("150405.000000"),
		Timeout:      5 * time.Minute,
	}, sim.NoopSink{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(handle.Cancel)

	piped, err := handle.Session(t.Context(), SessionSpec{Command: []string{"sh", "-c", "cat; echo to-stderr >&2; exit 3"}})
	if err != nil {
		t.Fatal(err)
	}
	defer piped.Close() //nolint:errcheck
	if _, err := piped.Write([]byte("from stdin")); err != nil {
		t.Fatal(err)
	}
	if err := piped.CloseStdin(); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code, err := piped.Stream(&stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	if stdout.String() != "from stdin" || stderr.String() != "to-stderr\n" || code != 3 {
		t.Fatalf("the session answered stdout %q, stderr %q, exit %d", stdout.String(), stderr.String(), code)
	}

	terminal, err := handle.Session(t.Context(), SessionSpec{Command: []string{"sh", "-c", "tty; read line; stty size; echo got:$line"}, TTY: true, Rows: 30, Cols: 100})
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close() //nolint:errcheck
	if err := terminal.Resize(40, 120); err != nil {
		t.Fatal(err)
	}
	if _, err := terminal.Write([]byte("typed\n")); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code, err := terminal.Stream(&stdout, &stderr); err != nil || code != 0 || stderr.Len() != 0 {
		t.Fatalf("the terminal session exited %d (%v) with stderr %q; stdout %q", code, err, stderr.String(), stdout.String())
	}
	for _, want := range []string{"/dev/pts/", "40 120", "got:typed"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("the terminal session wrote %q, without %q", stdout.String(), want)
		}
	}
}
