//go:build linux

// Command sidecar stands in for a cloud network's fixed addresses from inside
// the network: it answers DNS at the cloud's resolver address and the
// metadata endpoints at the address the cloud serves them on, and forwards
// both to the simulator that started it. It holds no capability and no secret
// but the token the simulator minted for it. As `sidecar shares` it serves
// the engine volumes bound under /exports to guests over NFSv4 instead, as
// `sidecar egress` it is a NAT gateway: it carries the connections the guests
// routed through it open toward the outside, from its own address, and as
// `sidecar forward` it owns a workload's network namespace and relays the
// loopback ports it names to endpoints on the workload's network. As
// `sidecar hold` it owns a workload's namespace and does nothing else, and as
// `sidecar route` it sets the routes of the namespace it joined, and as
// `sidecar address` it adds addresses to the loopback of the namespace it
// joined. As `sidecar endpoint` it stands at a network interface of an
// interface VPC endpoint and carries what callers send there to the
// simulator.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	xipv4 "golang.org/x/net/ipv4"

	"github.com/e6qu/sockerless-cloud/sim/procimage"
)

const (
	tokenHeader  = "X-Sockerless-Sidecar-Token"
	clientHeader = "X-Sockerless-Sidecar-Client"
)

// dnsTimeout bounds one forwarded query; a stub resolver retries within a few
// seconds.
const dnsTimeout = 3 * time.Second

type config struct {
	dnsListen    string
	httpListen   string
	dnsUpstream  string
	httpUpstream *url.URL
	token        string
}

func configFromEnv() (config, error) {
	c := config{
		dnsListen:   envOr("SIDECAR_DNS_LISTEN", ":53"),
		httpListen:  envOr("SIDECAR_HTTP_LISTEN", ":80"),
		dnsUpstream: os.Getenv("SIDECAR_DNS_UPSTREAM"),
		token:       os.Getenv("SIDECAR_TOKEN"),
	}
	if _, _, err := net.SplitHostPort(c.dnsUpstream); err != nil {
		return c, fmt.Errorf("SIDECAR_DNS_UPSTREAM %q: %w", c.dnsUpstream, err)
	}
	upstream, err := url.Parse(os.Getenv("SIDECAR_HTTP_UPSTREAM"))
	if err != nil || upstream.Scheme == "" || upstream.Host == "" {
		return c, fmt.Errorf("SIDECAR_HTTP_UPSTREAM %q is not an http URL", os.Getenv("SIDECAR_HTTP_UPSTREAM"))
	}
	c.httpUpstream = upstream
	if c.token == "" {
		return c, errors.New("SIDECAR_TOKEN is empty")
	}
	return c, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "shares" || os.Args[1] == "egress") {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		serve := serveShares
		if os.Args[1] == "egress" {
			serve = serveEgress
		}
		if err := serve(ctx, os.Stdout); err != nil {
			log.Fatalf("sidecar: %v", err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "gwlb" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		if err := serveGWLB(ctx, os.Stdout); err != nil {
			log.Fatalf("sidecar: %v", err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "endpoint" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		if err := serveEndpoint(ctx, os.Stdout); err != nil {
			log.Fatalf("sidecar: %v", err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "route" {
		if err := serveRoute(os.Stdout, os.Args[2:]); err != nil {
			log.Fatalf("sidecar: %v", err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "address" {
		if err := serveAddress(os.Stdout, os.Args[2:]); err != nil {
			log.Fatalf("sidecar: %v", err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "hold" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		fmt.Fprintln(os.Stdout, "sidecar: hold")
		<-ctx.Done()
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "forward" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		if err := serveForward(ctx, os.Stdout, os.Args[2:]); err != nil {
			log.Fatalf("sidecar: %v", err)
		}
		return
	}
	if len(os.Args) > 1 {
		if err := readProcess(os.Args[1:]); err != nil {
			log.Fatalf("sidecar: %v", err)
		}
		return
	}
	cfg, err := configFromEnv()
	if err != nil {
		log.Fatalf("sidecar: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := run(ctx, cfg, os.Stdout); err != nil {
		log.Fatalf("sidecar: %v", err)
	}
}

// run serves until ctx ends.
func run(ctx context.Context, cfg config, out io.Writer) error {
	udp, tcp, err := listenDNS(cfg.dnsListen)
	if err != nil {
		return err
	}
	defer func() { _ = udp.Close() }()
	defer func() { _ = tcp.Close() }()
	httpListener, err := net.Listen("tcp4", cfg.httpListen)
	if err != nil {
		return fmt.Errorf("listen http %s: %w", cfg.httpListen, err)
	}
	fmt.Fprintf(out, "sidecar: dns %s http %s -> dns %s http %s\n", udp.LocalAddr(), httpListener.Addr(), cfg.dnsUpstream, cfg.httpUpstream)
	if boundAddrs != nil {
		boundAddrs <- [2]string{udp.LocalAddr().String(), httpListener.Addr().String()}
	}

	server := &http.Server{Handler: proxyHandler(cfg), ReadHeaderTimeout: 10 * time.Second}
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); serveUDP(ctx, udp, cfg.dnsUpstream) }()
	go func() { defer wg.Done(); serveTCP(ctx, tcp, cfg.dnsUpstream) }()
	go func() { defer wg.Done(); _ = server.Serve(httpListener) }()
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdown)
	_ = udp.Close()
	_ = tcp.Close()
	wg.Wait()
	return nil
}

// listenDNS binds UDP and TCP on one port, because a stub resolver retries a
// truncated UDP answer over TCP on the same port. For port 0 the kernel picks
// the UDP port, which another process may already hold for TCP, so a pair that
// cannot be completed is released and picked again.
func listenDNS(addr string) (net.PacketConn, net.Listener, error) {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, nil, fmt.Errorf("listen dns %s: %w", addr, err)
	}
	for attempt := 1; ; attempt++ {
		udp, err := net.ListenPacket("udp4", addr)
		if err != nil {
			return nil, nil, fmt.Errorf("listen dns udp %s: %w", addr, err)
		}
		tcp, err := net.Listen("tcp4", udp.LocalAddr().String())
		if err == nil {
			return udp, tcp, nil
		}
		_ = udp.Close()
		if port != "0" || !errors.Is(err, syscall.EADDRINUSE) || attempt == 16 {
			return nil, nil, fmt.Errorf("listen dns tcp %s: %w", udp.LocalAddr(), err)
		}
	}
}

// boundAddrs, when a test sets it, receives the listen addresses.
var boundAddrs chan [2]string

// serveUDP relays each datagram to the upstream over a socket of its own, so
// answers cannot cross between queriers, and sends the answer back to the
// querier that asked, from the address it asked: the sidecar also answers at
// the cloud's fixed addresses on its loopback (Azure's 168.63.129.16), and a
// stub resolver drops an answer from any other source.
func serveUDP(ctx context.Context, pc net.PacketConn, upstream string) {
	conn := xipv4.NewPacketConn(pc)
	pktinfo := conn.SetControlMessage(xipv4.FlagDst, true) == nil
	buf := make([]byte, 65535)
	for {
		n, cm, from, err := conn.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		var reply *xipv4.ControlMessage
		if pktinfo && cm != nil && cm.Dst != nil {
			reply = &xipv4.ControlMessage{Src: cm.Dst}
		}
		query := append([]byte(nil), buf[:n]...)
		go func() {
			answer, err := exchangeUDP(upstream, query)
			if err != nil {
				return
			}
			_, _ = conn.WriteTo(answer, reply, from)
		}()
	}
}

func exchangeUDP(upstream string, query []byte) ([]byte, error) {
	conn, err := net.DialTimeout("udp4", upstream, dnsTimeout)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(dnsTimeout))
	if _, err := conn.Write(query); err != nil {
		return nil, err
	}
	answer := make([]byte, 65535)
	n, err := conn.Read(answer)
	if err != nil {
		return nil, err
	}
	return answer[:n], nil
}

// serveTCP relays each connection to the upstream byte for byte: DNS over TCP
// frames its messages itself.
func serveTCP(ctx context.Context, l net.Listener, upstream string) {
	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		go func() {
			defer func() { _ = conn.Close() }()
			up, err := net.DialTimeout("tcp4", upstream, dnsTimeout)
			if err != nil {
				return
			}
			defer func() { _ = up.Close() }()
			done := make(chan struct{}, 2)
			go func() { _, _ = io.Copy(up, conn); done <- struct{}{} }()
			go func() { _, _ = io.Copy(conn, up); done <- struct{}{} }()
			<-done
		}()
	}
}

// proxyHandler forwards every request to the simulator with the sidecar's
// token and the querier's address, and nothing a querier set under those
// names: the simulator trusts the pair only together.
func proxyHandler(cfg config) http.Handler {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(cfg.httpUpstream)
			pr.Out.Host = pr.In.Host
			pr.Out.Header.Del(tokenHeader)
			pr.Out.Header.Del(clientHeader)
			pr.Out.Header.Set(tokenHeader, cfg.token)
			if host, _, err := net.SplitHostPort(pr.In.RemoteAddr); err == nil {
				pr.Out.Header.Set(clientHeader, host)
			}
		},
		FlushInterval: -1,
	}
	return proxy
}

// readProcess answers the simulator's read of a workload's process from inside
// the workload's pid namespace, where this program runs with permission to
// trace: "maps <pid>" copies the process's mapping table and "core <pid>"
// writes an ELF core of it, each to the file of that name under /out, the
// directory the simulator mounted to receive it.
func readProcess(args []string) error {
	if len(args) != 2 || (args[0] != "maps" && args[0] != "core") {
		return errors.New("usage: sidecar maps|core <pid>")
	}
	pid, err := strconv.Atoi(args[1])
	if err != nil {
		return fmt.Errorf("pid %q: %w", args[1], err)
	}
	out, err := os.OpenFile("/out/"+args[0], os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	switch args[0] {
	case "maps":
		maps, err := os.Open(fmt.Sprintf("/proc/%d/maps", pid))
		if err != nil {
			return errors.Join(err, out.Close())
		}
		defer maps.Close()
		if _, err := io.Copy(out, maps); err != nil {
			return errors.Join(err, out.Close())
		}
	case "core":
		if err := procimage.DumpProcess(out, pid); err != nil {
			return errors.Join(err, out.Close())
		}
	}
	return out.Close()
}
