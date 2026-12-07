package audit

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRecorderKeepsTheFirstStatusAndTheBody(t *testing.T) {
	inner := httptest.NewRecorder()
	w := &Recorder{ResponseWriter: inner, KeepBody: true}
	w.WriteHeader(http.StatusConflict)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("taken"))
	if w.Status() != http.StatusConflict {
		t.Fatalf("status %d, want the first one written", w.Status())
	}
	if body := w.Body(); string(body) != "taken" {
		t.Fatalf("body %q", body)
	}
	if inner.Body.String() != "taken" || inner.Code != http.StatusConflict {
		t.Fatalf("the client received %d %q", inner.Code, inner.Body.String())
	}
}

func TestRecorderAnswers200UntilTheHandlerWrites(t *testing.T) {
	w := &Recorder{ResponseWriter: httptest.NewRecorder()}
	if w.Status() != http.StatusOK {
		t.Fatalf("status %d before anything was written", w.Status())
	}
	_, _ = w.Write([]byte("unkept"))
	if body := w.Body(); body != nil {
		t.Fatalf("a recorder that keeps no body reported %q", body)
	}
}

func TestRecorderDropsABodyPastItsLimit(t *testing.T) {
	inner := httptest.NewRecorder()
	w := &Recorder{ResponseWriter: inner, KeepBody: true, Limit: 4}
	_, _ = w.Write([]byte("abc"))
	_, _ = w.Write([]byte("de"))
	if body := w.Body(); body != nil {
		t.Fatalf("a body past the limit was kept: %q", body)
	}
	if inner.Body.String() != "abcde" {
		t.Fatalf("the client received %q", inner.Body.String())
	}
}

func TestCaptureBodyLeavesTheHandlerAnIdenticalBody(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("payload"))
	got, ok := CaptureBody(r, 0)
	if !ok || string(got) != "payload" {
		t.Fatalf("captured %q, %v", got, ok)
	}
	rest, _ := io.ReadAll(r.Body)
	if string(rest) != "payload" {
		t.Fatalf("the handler read %q", rest)
	}

	r = httptest.NewRequest(http.MethodPost, "/", strings.NewReader("too long"))
	if got, ok := CaptureBody(r, 3); ok || got != nil {
		t.Fatalf("a body past the limit was captured: %q", got)
	}
	rest, _ = io.ReadAll(r.Body)
	if string(rest) != "too long" {
		t.Fatalf("the handler read %q after a refused capture", rest)
	}
}

func TestMiddlewareRecordsOnlyTheCallsItClaims(t *testing.T) {
	var calls []Call
	handler := Middleware(func(r *http.Request) (Capture, bool) {
		if r.URL.Path != "/audited" {
			return Capture{}, false
		}
		return Capture{RequestBody: true, ResponseBody: true, Record: func(c Call) { calls = append(calls, c) }}, true
	})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Seen", string(body))
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("made"))
	}))

	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/other", strings.NewReader("x")))
	if len(calls) != 0 {
		t.Fatalf("an unclaimed call was recorded: %+v", calls)
	}
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/audited", strings.NewReader("spec")))
	if len(calls) != 1 {
		t.Fatalf("recorded %d calls", len(calls))
	}
	c := calls[0]
	if string(c.RequestBody) != "spec" || c.Status != http.StatusCreated || string(c.ResponseBody) != "made" || c.Header.Get("X-Seen") != "spec" || c.At.IsZero() {
		t.Fatalf("recorded %+v", c)
	}
}
