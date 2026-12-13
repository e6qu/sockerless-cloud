package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Entry is one line of a trace, stamped when it was written.
type Entry struct {
	At      time.Time
	Stage   string
	Message string
}

// StageTiming is how long one pipeline stage ran.
type StageTiming struct {
	Stage    string
	Duration time.Duration
}

// Trace records what a request went through: the messages each stage wrote
// and how long each stage took, measured. A cloud renders it in its own
// format, as Amazon API Gateway's TestInvokeMethod renders its execution log.
type Trace struct {
	mu      sync.Mutex
	start   time.Time
	stage   string
	entries []Entry
	timings []StageTiming
}

// NewTrace starts a trace now.
func NewTrace() *Trace {
	return &Trace{start: time.Now()}
}

// Start is when the trace began.
func (t *Trace) Start() time.Time { return t.start }

// Logf writes a message under the stage running now.
func (t *Trace) Logf(format string, args ...any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.entries = append(t.entries, Entry{At: time.Now(), Stage: t.stage, Message: fmt.Sprintf(format, args...)})
}

// Entries returns the messages in the order they were written.
func (t *Trace) Entries() []Entry {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]Entry(nil), t.entries...)
}

// Timings returns each stage that ran, in order, with its duration.
func (t *Trace) Timings() []StageTiming {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]StageTiming(nil), t.timings...)
}

// Elapsed is the time since the trace began.
func (t *Trace) Elapsed() time.Duration { return time.Since(t.start) }

// Stage times run as the stage named name.
func (t *Trace) Stage(name string, run func() error) error {
	t.mu.Lock()
	outer := t.stage
	t.stage = name
	t.mu.Unlock()
	began := time.Now()
	err := run()
	t.mu.Lock()
	t.timings = append(t.timings, StageTiming{Stage: name, Duration: time.Since(began)})
	t.stage = outer
	t.mu.Unlock()
	return err
}

// The pipeline's stages, in the order Run calls them.
const (
	StageAuthorize         = "authorize"
	StageTransformRequest  = "transform request"
	StageCallBackend       = "call backend"
	StageTransformResponse = "transform response"
)

// Pipeline is one invocation's stages as hooks on the cloud's exchange type
// E, which carries the request, the backend's answer and whatever the
// cloud's vocabulary needs between stages. A nil hook is skipped.
type Pipeline[E any] struct {
	Authorize         func(ctx context.Context, exchange E) error
	TransformRequest  func(ctx context.Context, exchange E) error
	CallBackend       func(ctx context.Context, exchange E) error
	TransformResponse func(ctx context.Context, exchange E) error
}

// Run calls the stages in order, timing each in trace, and stops at the
// first that fails.
func (p Pipeline[E]) Run(ctx context.Context, trace *Trace, exchange E) error {
	for _, stage := range []struct {
		name string
		hook func(context.Context, E) error
	}{
		{StageAuthorize, p.Authorize},
		{StageTransformRequest, p.TransformRequest},
		{StageCallBackend, p.CallBackend},
		{StageTransformResponse, p.TransformResponse},
	} {
		if stage.hook == nil {
			continue
		}
		if err := trace.Stage(stage.name, func() error { return stage.hook(ctx, exchange) }); err != nil {
			return err
		}
	}
	return nil
}

// Refusal is a response the gateway makes itself instead of the backend's:
// a route it cannot find, a caller it does not admit, a backend that failed.
// Kind is the cloud's name for it, such as Amazon API Gateway's gateway
// response type.
type Refusal struct {
	Kind    string
	Status  int
	Message string
	Header  http.Header
	Err     error
}

func (r *Refusal) Error() string {
	if r.Err != nil {
		return r.Kind + ": " + r.Message + ": " + r.Err.Error()
	}
	return r.Kind + ": " + r.Message
}

func (r *Refusal) Unwrap() error { return r.Err }

// AsRefusal returns the refusal err carries.
func AsRefusal(err error) (*Refusal, bool) {
	var refusal *Refusal
	ok := errors.As(err, &refusal)
	return refusal, ok
}
