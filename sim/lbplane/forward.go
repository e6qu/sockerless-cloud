package lbplane

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

// ErrClientWentAway marks a forward that failed because the client
// disconnected, not because the target did.
var ErrClientWentAway = errors.New("client closed the request before the target answered")

// StatusClientClosedRequest is the non-standard status nginx and the cloud
// load-balancer access logs record for a request its client abandoned.
const StatusClientClosedRequest = 499

// ErrAnswerStarted marks a forward that failed after the target's status and
// headers reached the client, which can then no longer be answered with an
// error status.
var ErrAnswerStarted = errors.New("the target's answer was cut off")

// ErrDeclined reports that Upstream.Decline refused the target's answer, so
// Forward wrote nothing and the caller may still answer the client.
var ErrDeclined = errors.New("the target's answer was declined")

// SendError is a forward that reached no answer from the target. Forward has
// written nothing to the client when it returns one.
type SendError struct {
	Address string
	Err     error
}

func (e *SendError) Error() string { return fmt.Sprintf("forward to %s: %v", e.Address, e.Err) }

func (e *SendError) Unwrap() error { return e.Err }

// Upstream describes where and how a load balancer forwards one request.
type Upstream struct {
	// Scheme is "http" or "https".
	Scheme string
	// Address is the target's host:port.
	Address string
	// Path is the escaped path and RawQuery the query the target receives.
	Path     string
	RawQuery string
	// Host is the Host header the target receives; empty keeps the client's.
	Host string
	// Header replaces the client's request headers when set. Forward still
	// removes the hop-by-hop headers from it.
	Header http.Header
	// RequestHeader, when set, edits the headers the target receives once the
	// client's hop-by-hop headers are gone, so a header the client nominated in
	// Connection cannot strip one the load balancer adds.
	RequestHeader func(header http.Header)
	// Body replaces the client's request body when set.
	Body io.Reader
	// Timeout bounds a request/response exchange from start to finish. An
	// upgraded connection is not one — a WebSocket is meant to last for hours —
	// so it never applies there.
	Timeout time.Duration
	// IdleTimeout bounds how long the forward may pass with no byte moving in
	// either direction; every byte read from the client or the target restarts
	// it, so it never cuts off an answer that keeps flowing. It covers an
	// upgraded connection too.
	IdleTimeout time.Duration
	// Activity, when set, runs whenever bytes restart the IdleTimeout.
	Activity func()
	// SkipTargetVerification accepts any certificate an https target
	// presents, as a load balancer that does not validate its targets does.
	SkipTargetVerification bool
	// ResponseHeader, when set, edits the target's response headers before
	// they are written to the client.
	ResponseHeader func(status int, header http.Header)
	// Decline, when set, may refuse the target's answer by status; Forward then
	// discards it and returns ErrDeclined.
	Decline func(status int) bool
	// Stream relays each piece of the target's answer to the client as it
	// arrives, as a front end that streams responses does, rather than as the
	// client's connection buffers it.
	Stream bool
	// Admit, when set, decides whether the flow may reach the target at all —
	// what the target's security group, network security group or firewall
	// allows from the load balancer. Forward returns its error, wrapped in
	// ErrNotAdmitted, without opening a connection.
	Admit func(client netip.Addr) error
}

// Forward wraps ErrNotAdmitted when Upstream.Admit refuses the flow.
var ErrNotAdmitted = errors.New("the target's rules do not admit the flow")

// clientAddr reads the address of a request's remote end.
func clientAddr(remote string) netip.Addr {
	if ap, err := netip.ParseAddrPort(remote); err == nil {
		return ap.Addr().Unmap()
	}
	addr, _ := netip.ParseAddr(remote)
	return addr.Unmap()
}

// hopByHopHeaders belong to one connection, and a proxy never forwards them
// (RFC 9110 section 7.6.1).
var hopByHopHeaders = []string{
	"Connection", "Keep-Alive", "Proxy-Connection", "Proxy-Authenticate",
	"Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
}

// RemoveHopByHopHeaders removes the headers that belong to one connection,
// including each one the Connection header nominates.
func RemoveHopByHopHeaders(header http.Header) {
	for _, value := range header.Values("Connection") {
		for _, name := range strings.Split(value, ",") {
			if name = strings.TrimSpace(name); name != "" {
				header.Del(name)
			}
		}
	}
	for _, name := range hopByHopHeaders {
		header.Del(name)
	}
}

// Forward sends r to the target up names and relays its answer: headers,
// status and body, or — for a 101 Switching Protocols — the upgraded
// connection itself.
//
// A load balancer hands a target's redirect back to its client and never
// follows it: the forwarding client keeps no cookie jar, so following one
// would drop every Set-Cookie the redirect carried and break each OpenID
// Connect sign-in behind the load balancer.
func Forward(w http.ResponseWriter, r *http.Request, up Upstream) error {
	ctx := r.Context()
	if up.Admit != nil {
		if err := up.Admit(clientAddr(r.RemoteAddr)); err != nil {
			return fmt.Errorf("%w: %w", ErrNotAdmitted, err)
		}
	}
	upgrade := IsUpgradeRequest(r)
	if !upgrade && up.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, up.Timeout)
		defer cancel()
	}
	ctx, idle, cancelIdle := watchExchange(ctx, up.IdleTimeout, up.Activity)
	defer cancelIdle(nil)
	defer idle.stop()
	target := up.Scheme + "://" + up.Address + up.Path
	if up.RawQuery != "" {
		target += "?" + up.RawQuery
	}
	body := up.Body
	if body == nil {
		body = r.Body
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, target, body)
	if err != nil {
		return err
	}
	if up.Body == nil {
		req.ContentLength = r.ContentLength
	}
	if idle != nil && req.Body != nil && req.Body != http.NoBody {
		req.Body = idleReadCloser{Reader: idle.reader(req.Body), Closer: req.Body}
	}
	header := up.Header
	if header == nil {
		header = r.Header.Clone()
	}
	RemoveHopByHopHeaders(header)
	if up.RequestHeader != nil {
		up.RequestHeader(header)
	}
	if upgrade {
		header.Set("Connection", "Upgrade")
		header.Set("Upgrade", r.Header.Get("Upgrade"))
	}
	req.Header = header
	req.Host = up.Host
	if req.Host == "" {
		req.Host = r.Host
	}
	client := http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if up.SkipTargetVerification {
		client.Transport = unverifiedTransport
	}
	resp, err := client.Do(req)
	if err != nil {
		// A browser abandons in-flight requests whenever it navigates, and the
		// forward inherits the inbound context, so a client hanging up surfaces
		// here. That is not a failed target, and must not read as one.
		if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
			return ErrClientWentAway
		}
		if errors.Is(context.Cause(ctx), ErrIdleTimeout) {
			return &SendError{Address: up.Address, Err: ErrIdleTimeout}
		}
		return &SendError{Address: up.Address, Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusSwitchingProtocols {
		idle.stop()
		return tunnelUpgradedResponse(w, resp, up.IdleTimeout, up.Activity)
	}
	if up.Decline != nil && up.Decline(resp.StatusCode) {
		_, _ = io.Copy(io.Discard, resp.Body)
		return ErrDeclined
	}
	responseHeader := resp.Header.Clone()
	RemoveHopByHopHeaders(responseHeader)
	if up.ResponseHeader != nil {
		up.ResponseHeader(resp.StatusCode, responseHeader)
	}
	for key, values := range responseHeader {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	var dst io.Writer = w
	if up.Stream {
		flushing := flushWriter{w: w, rc: http.NewResponseController(w)}
		if err := flushing.rc.Flush(); err != nil {
			return fmt.Errorf("%w: %w", ErrAnswerStarted, err)
		}
		dst = flushing
	}
	if _, err = io.Copy(dst, idle.reader(resp.Body)); err != nil {
		if errors.Is(context.Cause(ctx), ErrIdleTimeout) {
			err = ErrIdleTimeout
		}
		return fmt.Errorf("%w: %w", ErrAnswerStarted, err)
	}
	return nil
}

// Hostname reduces a Host header to the name a data plane is addressed by: no
// port, lower case, no trailing root dot.
func Hostname(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

// One shared transport pools connections to targets across requests, as the
// default transport does.
var unverifiedTransport = newUnverifiedTransport()

func newUnverifiedTransport() *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // the load balancers this serves do not validate target certificates
	}
}

// flushWriter sends each write to the client at once.
type flushWriter struct {
	w  io.Writer
	rc *http.ResponseController
}

func (f flushWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if err != nil {
		return n, err
	}
	return n, f.rc.Flush()
}
