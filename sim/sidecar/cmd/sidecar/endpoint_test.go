//go:build linux

package main

import (
	"bufio"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/netrules"
	"github.com/e6qu/sockerless-cloud/sim/sidecar/vpce"
	"github.com/e6qu/sockerless-cloud/sim/simca"
)

// endpointTestCertificate issues a certificate for names under root.
func endpointTestCertificate(t *testing.T, root *x509.Certificate, rootKey crypto.Signer, names ...string) vpce.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := simca.Sign(&x509.Certificate{
		Subject: pkix.Name{CommonName: names[0]}, DNSNames: names,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, key.Public(), root, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM, err := simca.PrivateKeyPEM(key)
	if err != nil {
		t.Fatal(err)
	}
	return vpce.Certificate{Names: names, ChainPEM: issued.PEM(), KeyPEM: keyPEM}
}

// TestServeEndpointCarriesTheCallersHostAndAddress starts the endpoint mode
// against an in-process upstream and checks that a request reaches it over
// TLS with the Host its caller sent, the caller's address and the node's own
// token, whatever token and address the caller claimed. The node presents
// the certificate that names the caller's server name exactly, else one whose
// wildcard covers it, the first for any other, with the handshake that
// certificate's policy allows; holds its interface's security groups in force
// before it serves; and takes both again each time the simulator answers its
// state poll with another state.
func TestServeEndpointCarriesTheCallersHostAndAddress(t *testing.T) {
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root, err := simca.SelfSign(simca.AuthorityTemplate(pkix.Name{CommonName: "endpoint test root"}, time.Now().Add(-time.Hour), time.Now().Add(time.Hour)), rootKey)
	if err != nil {
		t.Fatal(err)
	}
	service := endpointTestCertificate(t, root.Cert, rootKey, "*.execute-api.us-east-1.amazonaws.com", "*.execute-api.us-east-1.vpce.amazonaws.com")
	service.TLS = vpce.TLSPolicy{MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS13, NextProtos: []string{"http/1.1"}}
	domain := endpointTestCertificate(t, root.Cert, rootKey, "orders.example.com")
	domain.TLS = vpce.TLSPolicy{MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS12, CipherSuites: []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384}}
	api := service
	api.Names = []string{"a1b2c3.execute-api.us-east-1.amazonaws.com"}
	api.TLS = vpce.TLSPolicy{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13}
	first := [][]netrules.PacketRule{{{Protocol: "tcp", SourceCIDR: "10.1.0.0/16", FromPort: 443, ToPort: 443}}}
	second := [][]netrules.PacketRule{{}}
	changed := make(chan struct{})
	var gotToken, gotClient, gotHost, gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == vpce.StatePath {
			if r.Header.Get(tokenHeader) != "n0d3" {
				http.Error(w, "token", http.StatusUnauthorized)
				return
			}
			state := vpce.State{Version: "1", Ingress: first, Certificates: []vpce.Certificate{service}}
			if r.URL.Query().Get("version") == "1" {
				select {
				case <-changed:
				case <-r.Context().Done():
					return
				}
				state = vpce.State{Version: "2", Ingress: second, Certificates: []vpce.Certificate{service, domain, api}}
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
	program := func(stages [][]netrules.PacketRule, _ bool) error { programmed <- stages; return nil }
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
	roots := x509.NewCertPool()
	roots.AddCert(root.Cert)
	// dialWith reaches addr as serverName over HTTP/2 where the node offers
	// it, verifying the node against roots, with versions the client allows.
	dialWith := func(addr, serverName string, minVersion, maxVersion uint16) (*http.Response, error) {
		req, _ := http.NewRequest(http.MethodGet, "https://"+serverName+"/prod/pets?limit=2", nil)
		req.Header.Set(tokenHeader, "forged")
		req.Header.Set(clientHeader, "10.9.9.9")
		client := &http.Client{Transport: &http.Transport{
			TLSClientConfig:   &tls.Config{RootCAs: roots, MinVersion: minVersion, MaxVersion: maxVersion},
			ForceAttemptHTTP2: true,
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			},
		}}
		return client.Do(req)
	}
	dial := func(addr, serverName string) (*http.Response, error) { return dialWith(addr, serverName, 0, 0) }
	for _, addr := range bound {
		resp, err := dial(addr, "a1b2c3.execute-api.us-east-1.amazonaws.com")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if string(body) != "invoked" {
			t.Fatalf("body %q", body)
		}
		if gotToken != "n0d3" || gotClient != "127.0.0.1" || gotHost != "a1b2c3.execute-api.us-east-1.amazonaws.com" || gotPath != "/prod/pets?limit=2" {
			t.Fatalf("upstream saw token %q client %q host %q path %q", gotToken, gotClient, gotHost, gotPath)
		}
	}
	if _, err := dial(bound[0], "orders.example.com"); err == nil {
		t.Fatal("the node presented a certificate for a name its state does not carry yet")
	}
	close(changed)
	if got := <-programmed; !reflect.DeepEqual(got, second) {
		t.Fatalf("the node applied %v after the change, want %v", got, second)
	}
	resp, err := dial(bound[0], "orders.example.com")
	if err != nil {
		t.Fatalf("the node serves the domain's certificate once its state carries it: %v", err)
	}
	_ = resp.Body.Close()
	if resp.TLS.Version != tls.VersionTLS12 || resp.TLS.CipherSuite != tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384 {
		t.Fatalf("the domain's handshake took %s with %s, want its policy's TLS 1.2 suite",
			tls.VersionName(resp.TLS.Version), tls.CipherSuiteName(resp.TLS.CipherSuite))
	}
	if _, err := dialWith(bound[0], "orders.example.com", tls.VersionTLS13, 0); err == nil {
		t.Fatal("the domain's policy admitted TLS 1.3")
	}
	resp, err = dial(bound[0], "vpce-0a1b-2c3d.execute-api.us-east-1.vpce.amazonaws.com")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.TLS.NegotiatedProtocol != "http/1.1" || resp.ProtoMajor != 1 {
		t.Fatalf("a client offering HTTP/2 negotiated %q and spoke %s", resp.TLS.NegotiatedProtocol, resp.Proto)
	}
	if _, err := dialWith(bound[0], "a1b2c3.execute-api.us-east-1.amazonaws.com", 0, tls.VersionTLS12); err == nil {
		t.Fatal("the wildcard's policy answered a name another certificate names exactly")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serveEndpoint: %v", err)
	}
}
