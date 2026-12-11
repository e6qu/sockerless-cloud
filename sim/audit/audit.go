// Package audit captures API calls for a cloud's audit trail — AWS
// CloudTrail, Cloud Audit Logs, the Azure Activity Log: the request body a
// handler consumes, and the status, headers and body it answers.
package audit

import (
	"bytes"
	"io"
	"net/http"
	"time"
)

// Recorder passes a handler's answer through and keeps its status and, when
// KeepBody is set, its body up to Limit bytes; Limit 0 keeps all of it.
type Recorder struct {
	http.ResponseWriter
	KeepBody bool
	Limit    int
	status   int
	body     bytes.Buffer
	overflow bool
}

// The first status written is the one the client receives; net/http ignores
// a later WriteHeader.
func (w *Recorder) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *Recorder) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.KeepBody && !w.overflow {
		if w.Limit > 0 && w.body.Len()+len(p) > w.Limit {
			w.overflow = true
			w.body.Reset()
		} else {
			w.body.Write(p)
		}
	}
	return w.ResponseWriter.Write(p)
}

// Flush passes a streaming handler's flush through to the client.
func (w *Recorder) Flush() {
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *Recorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Status is the status the handler answered: 200 when it wrote nothing, as
// net/http answers.
func (w *Recorder) Status() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

// Body is the answer's body: nil when the recorder keeps none or the body
// outgrew Limit.
func (w *Recorder) Body() []byte {
	if !w.KeepBody || w.overflow {
		return nil
	}
	return w.body.Bytes()
}

// CaptureBody reads r's body for the record and leaves the handler an
// identical one. A body longer than limit bytes (limit 0 bounds none) is not
// captured: the handler still reads all of it, and CaptureBody answers false.
func CaptureBody(r *http.Request, limit int) ([]byte, bool) {
	if r.Body == nil {
		return nil, true
	}
	original := r.Body
	reader := io.Reader(original)
	if limit > 0 {
		reader = io.LimitReader(original, int64(limit)+1)
	}
	head, err := io.ReadAll(reader)
	if err != nil || (limit > 0 && len(head) > limit) {
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(head), original), original}
		return nil, false
	}
	r.Body = struct {
		io.Reader
		io.Closer
	}{bytes.NewReader(head), original}
	return head, true
}

// Call is an audited call as its handler answered it. A body the capture
// did not keep is nil.
type Call struct {
	Request      *http.Request
	At           time.Time
	RequestBody  []byte
	Status       int
	Header       http.Header
	ResponseBody []byte
}

// Capture says what one call keeps and records it once answered.
type Capture struct {
	RequestBody  bool
	ResponseBody bool
	// Limit bounds each kept body; 0 bounds none.
	Limit  int
	Record func(Call)
}

// Middleware audits the calls resolve claims: it keeps what the call's
// Capture asks for, runs the handler and hands the answered call to Record.
// A call resolve does not claim passes through untouched.
func Middleware(resolve func(*http.Request) (Capture, bool)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			capture, ok := resolve(r)
			if !ok {
				next.ServeHTTP(w, r)
				return
			}
			call := Call{Request: r, At: time.Now()}
			if capture.RequestBody {
				call.RequestBody, _ = CaptureBody(r, capture.Limit)
			}
			recorder := &Recorder{ResponseWriter: w, KeepBody: capture.ResponseBody, Limit: capture.Limit}
			next.ServeHTTP(recorder, r)
			call.Status = recorder.Status()
			call.Header = recorder.Header()
			call.ResponseBody = recorder.Body()
			capture.Record(call)
		})
	}
}
