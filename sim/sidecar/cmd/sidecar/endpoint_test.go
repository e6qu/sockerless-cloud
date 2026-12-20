//go:build linux

package main

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestServeEndpointCarriesTheCallersHostAndAddress starts the endpoint mode
// against an in-process upstream and checks that a request reaches it with
// the Host its caller sent, the caller's address and the node's own token,
// whatever token and address the caller claimed.
func TestServeEndpointCarriesTheCallersHostAndAddress(t *testing.T) {
	var gotToken, gotClient, gotHost, gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	done := make(chan error, 1)
	go func() { done <- serveEndpoint(ctx, pw); _ = pw.Close() }()
	line, err := bufio.NewReader(pr).ReadString('\n')
	if err != nil {
		t.Fatalf("serveEndpoint printed nothing: %v (%v)", err, <-done)
	}
	go func() { _, _ = io.Copy(io.Discard, pr) }()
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
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serveEndpoint: %v", err)
	}
}
