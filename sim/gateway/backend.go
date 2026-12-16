package gateway

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Request is what a gateway sends its backend.
type Request struct {
	Method string
	URL    string
	Header http.Header
	Body   []byte
}

// Response is a backend's answer, or the one the gateway makes in its place.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// BackendError is a backend call that got no answer. Timeout separates a
// backend that did not answer in time from one that could not be reached
// or answered something unreadable, which gateways report differently.
type BackendError struct {
	Timeout bool
	Err     error
}

func (e *BackendError) Error() string {
	if e.Timeout {
		return "backend timed out: " + e.Err.Error()
	}
	return "backend failed: " + e.Err.Error()
}

func (e *BackendError) Unwrap() error { return e.Err }

// The headers that describe one connection rather than the message, which
// RFC 9110 section 7.6.1 says a proxy does not forward.
var hopByHop = []string{"Connection", "Keep-Alive", "Proxy-Connection", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"}

// StripHopByHop removes the connection-scoped headers from h, including
// those its Connection header names.
func StripHopByHop(h http.Header) {
	for _, value := range h.Values("Connection") {
		for _, name := range strings.Split(value, ",") {
			h.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range hopByHop {
		h.Del(name)
	}
}

// CallHTTP sends req over HTTP and reads the answer, bounded by timeout and
// by maxBody bytes of response body. The client's own redirect and TLS
// settings apply.
func CallHTTP(ctx context.Context, client *http.Client, req Request, timeout time.Duration, maxBody int64) (Response, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	outbound, err := http.NewRequestWithContext(ctx, req.Method, req.URL, bytes.NewReader(req.Body))
	if err != nil {
		return Response{}, &BackendError{Err: err}
	}
	outbound.Header = req.Header.Clone()
	if outbound.Header == nil {
		outbound.Header = http.Header{}
	}
	StripHopByHop(outbound.Header)
	if host := outbound.Header.Get("Host"); host != "" {
		outbound.Host = host
		outbound.Header.Del("Host")
	}
	answer, err := client.Do(outbound)
	if err != nil {
		return Response{}, &BackendError{Timeout: errors.Is(ctx.Err(), context.DeadlineExceeded), Err: err}
	}
	defer answer.Body.Close()
	body, err := io.ReadAll(io.LimitReader(answer.Body, maxBody+1))
	if err != nil {
		return Response{}, &BackendError{Timeout: errors.Is(ctx.Err(), context.DeadlineExceeded), Err: err}
	}
	if int64(len(body)) > maxBody {
		return Response{}, &BackendError{Err: fmt.Errorf("response body exceeds %d bytes", maxBody)}
	}
	header := answer.Header.Clone()
	StripHopByHop(header)
	return Response{Status: answer.StatusCode, Header: header, Body: body}, nil
}
