package lbplane

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A connection DialFrom hands in reaches the resolver and the admission
// check as one from the address the caller declared, and its bytes reach the
// target as a socket client's do.
func TestTCPProxyDialFromCarriesTheDeclaredClient(t *testing.T) {
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer upstream.Close()
	go func() {
		for {
			conn, err := upstream.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				line, _ := bufio.NewReader(conn).ReadString('\n')
				_, _ = io.WriteString(conn, "echo "+line)
			}()
		}
	}()
	flows := make(chan Flow, 1)
	proxy, err := StartTCPProxy("127.0.0.1:0", func(_ context.Context, flow Flow) (string, error) {
		flows <- flow
		return upstream.Addr().String(), nil
	})
	require.NoError(t, err)
	defer proxy.Close()
	admitted := make(chan netip.Addr, 1)
	proxy.SetAdmit(func(client netip.Addr, _ string) error {
		admitted <- client
		return nil
	})

	declared := netip.MustParseAddrPort("10.103.1.12:40001")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := proxy.DialFrom(ctx, declared)
	require.NoError(t, err)
	defer conn.Close()
	_, err = io.WriteString(conn, "hello\n")
	require.NoError(t, err)
	reply, err := bufio.NewReader(conn).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "echo hello\n", reply)
	flow := <-flows
	require.Equal(t, declared, flow.Client)
	require.Equal(t, netip.MustParseAddrPort(proxy.Address), flow.Local)
	require.Equal(t, declared.Addr(), <-admitted)
}

func TestHTTPSServerDialFromCarriesTheDeclaredClient(t *testing.T) {
	remotes := make(chan string, 1)
	srv, err := StartHTTPSServer("127.0.0.1:0", ListenerTLSConfig(selfSigned(t, "alb.example"), nil), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		remotes <- r.RemoteAddr
		_, _ = io.WriteString(w, "served")
	}), time.Minute)
	require.NoError(t, err)
	declared := netip.MustParseAddrPort("10.103.2.7:40002")
	client := http.Client{Transport: &http.Transport{
		DialContext:     func(ctx context.Context, _, _ string) (net.Conn, error) { return srv.DialFrom(ctx, declared) },
		TLSClientConfig: &tls.Config{ServerName: "alb.example", InsecureSkipVerify: true}, //nolint:gosec // self-signed test listener
	}}
	resp, err := client.Get("https://alb.example/")
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, "served", string(body))
	require.Equal(t, declared.String(), <-remotes)

	client.CloseIdleConnections()
	require.NoError(t, srv.Close())
	_, err = srv.DialFrom(context.Background(), declared)
	require.ErrorIs(t, err, net.ErrClosed, "a closed server takes no connection")
}
