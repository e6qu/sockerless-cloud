//go:build linux

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/sim/netrules"
	"github.com/e6qu/sockerless-cloud/sim/sidecar/vpce"
)

// TestServeEndpointCarriesTheCallersHostAndAddress starts the endpoint mode
// against an in-process upstream and checks that a request reaches it with
// the Host its caller sent, the caller's address and the node's own token,
// whatever token and address the caller claimed. The node holds its
// interface's security groups in force before it serves, and again each time
// the simulator answers its state poll with another state.
func TestServeEndpointCarriesTheCallersHostAndAddress(t *testing.T) {
	first := [][]netrules.PacketRule{{{Protocol: "tcp", SourceCIDR: "10.1.0.0/16", FromPort: 80, ToPort: 80}}}
	second := [][]netrules.PacketRule{{}}
	changed := make(chan struct{})
	var gotToken, gotClient, gotHost, gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == vpce.StatePath {
			if r.Header.Get(tokenHeader) != "n0d3" {
				http.Error(w, "token", http.StatusUnauthorized)
				return
			}
			state := vpce.State{Version: "1", Ingress: first}
			if r.URL.Query().Get("version") == "1" {
				select {
				case <-changed:
				case <-r.Context().Done():
					return
				}
				state = vpce.State{Version: "2", Ingress: second}
			}
			if r.URL.Query().Get("version") == "2" {
				<-r.Context().Done()
				return
			}
			_ = json.NewEncoder(w).Encode(state)
			return
		}
		gotToken, gotClient = r.Header.Get(tokenHeader), r.Header.Get(clientHeader)
		gotHost, gotPath = r.Host, r.URL.RequestURI()
		_, _ = io.WriteString(w, "invoked")
	}))
	defer upstream.Close()
	t.Setenv("SIDECAR_ENDPOINT_LISTEN", "127.0.0.1:0,127.0.0.1:0")
	t.Setenv("SIDECAR_HTTP_UPSTREAM", upstream.URL)
	t.Setenv("SIDECAR_TOKEN", "n0d3")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pr, pw := io.Pipe()
	programmed := make(chan [][]netrules.PacketRule, 2)
	program := func(stages [][]netrules.PacketRule) error { programmed <- stages; return nil }
	done := make(chan error, 1)
	go func() { done <- serveEndpointWith(ctx, pw, program); _ = pw.Close() }()
	line, err := bufio.NewReader(pr).ReadString('\n')
	if err != nil {
		t.Fatalf("serveEndpoint printed nothing: %v (%v)", err, <-done)
	}
	go func() { _, _ = io.Copy(io.Discard, pr) }()
	if got := <-programmed; !reflect.DeepEqual(got, first) {
		t.Fatalf("the node served under %v, want %v", got, first)
	}
	rest, ok := strings.CutPrefix(line, endpointServingPrefix+" ")
	if !ok {
		t.Fatalf("serving line %q", line)
	}
	addrs, _, _ := strings.Cut(rest, " ")
	bound := strings.Split(addrs, ",")
	if len(bound) != 2 {
		t.Fatalf("listens on %v, want two addresses", bound)
	}
	for _, addr := range bound {
		req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/prod/pets?limit=2", nil)
		req.Host = "a1b2c3.execute-api.us-east-1.amazonaws.com"
		req.Header.Set(tokenHeader, "forged")
		req.Header.Set(clientHeader, "10.9.9.9")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(body) != "invoked" {
			t.Fatalf("body %q", body)
		}
		if gotToken != "n0d3" || gotClient != "127.0.0.1" || gotHost != req.Host || gotPath != "/prod/pets?limit=2" {
			t.Fatalf("upstream saw token %q client %q host %q path %q", gotToken, gotClient, gotHost, gotPath)
		}
	}
	close(changed)
	if got := <-programmed; !reflect.DeepEqual(got, second) {
		t.Fatalf("the node applied %v after the change, want %v", got, second)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serveEndpoint: %v", err)
	}
}
