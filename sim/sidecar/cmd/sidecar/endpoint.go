//go:build linux

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/netrules"
)

// endpointServingPrefix opens the line serveEndpoint prints once it listens;
// sidecar.StartInterfaceEndpointNode waits for it.
const endpointServingPrefix = "sidecar: endpoint serving"

// serveEndpoint stands at a network interface of an interface VPC endpoint,
// serves TLS there with the certificates of its state and the handshakes
// their policies allow, and carries each HTTP request on to the simulator as
// the service the endpoint fronts receives it: with the Host the caller
// sent, the caller's address, and the token that names the interface. SIDECAR_ENDPOINT_LISTEN lists the addresses it
// listens on.
func serveEndpoint(ctx context.Context, out io.Writer) error {
	return serveEndpointWith(ctx, out, programEndpointIngress)
}

// serveEndpointWith serves with program holding the interface's security
// groups in force.
func serveEndpointWith(ctx context.Context, out io.Writer, program func(stages [][]netrules.PacketRule, ipv6 bool) error) error {
	listen := strings.Split(os.Getenv("SIDECAR_ENDPOINT_LISTEN"), ",")
	upstream, err := url.Parse(os.Getenv("SIDECAR_HTTP_UPSTREAM"))
	if err != nil || upstream.Scheme == "" || upstream.Host == "" {
		return fmt.Errorf("SIDECAR_HTTP_UPSTREAM %q is not an http URL", os.Getenv("SIDECAR_HTTP_UPSTREAM"))
	}
	token := os.Getenv("SIDECAR_TOKEN")
	if token == "" {
		return errors.New("SIDECAR_TOKEN is empty")
	}
	ingress := newEndpointIngress(upstream, token, program)
	for _, addr := range listen {
		if host, _, err := net.SplitHostPort(addr); err == nil {
			if ip, err := netip.ParseAddr(host); err == nil && ip.Is6() {
				ingress.ipv6 = true
			}
		}
	}
	if err := ingress.apply(ctx); err != nil {
		return err
	}
	var listeners []net.Listener
	defer func() {
		for _, l := range listeners {
			_ = l.Close()
		}
	}()
	var bound []string
	for _, addr := range listen {
		if addr == "" {
			continue
		}
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return fmt.Errorf("listen %s: %w", addr, err)
		}
		network := "tcp4"
		if ip, err := netip.ParseAddr(host); err == nil && ip.Is6() {
			network = "tcp6"
		}
		l, err := net.Listen(network, addr)
		if err != nil {
			return fmt.Errorf("listen %s: %w", addr, err)
		}
		listeners = append(listeners, l)
		bound = append(bound, l.Addr().String())
	}
	if len(listeners) == 0 {
		return errors.New("SIDECAR_ENDPOINT_LISTEN names no address")
	}
	server := &http.Server{
		Handler:           proxyHandler(config{httpUpstream: upstream, token: token}),
		ReadHeaderTimeout: 10 * time.Second,
		TLSConfig:         &tls.Config{GetConfigForClient: ingress.configFor},
	}
	var wg sync.WaitGroup
	for _, l := range listeners {
		wg.Add(1)
		go func() { defer wg.Done(); _ = server.ServeTLS(l, "", "") }()
	}
	fmt.Fprintf(out, "%s %s -> %s\n", endpointServingPrefix, strings.Join(bound, ","), upstream)
	wg.Add(1)
	go func() { defer wg.Done(); ingress.follow(ctx, out) }()
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdown)
	wg.Wait()
	return nil
}
