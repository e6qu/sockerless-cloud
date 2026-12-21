package main

import (
	"context"
	"encoding/json"
	"log"
	"math/rand/v2"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// lambdaTrace is one invocation's place in an AWS X-Ray trace. services-xray
// fixes the modes: PassThrough forwards the caller's header and records
// nothing, and Active records the AWS::Lambda and AWS::Lambda::Function
// segments of a sampled request.
type lambdaTrace struct {
	header   string
	active   bool
	received time.Time

	root, upstreamParent string
	passThrough          []string
	sampled              bool

	serviceID, functionID string
	initStart, initEnd    time.Time
	invokeStart           time.Time
	responded             time.Time
}

type lambdaTraceHeaderKey struct{}

// lambdaWithTraceHeader carries the X-Amzn-Trace-Id the invoking request sent
// to the invocation it starts.
func lambdaWithTraceHeader(ctx context.Context, header string) context.Context {
	return context.WithValue(ctx, lambdaTraceHeaderKey{}, header)
}

type lambdaTraceKey struct{}

func lambdaTraceOf(ctx context.Context) *lambdaTrace {
	t, _ := ctx.Value(lambdaTraceKey{}).(*lambdaTrace)
	return t
}

// lambdaStartTrace makes the invocation's sampling decision. An upstream
// decision wins in either mode; without one, Active samples by Lambda's own
// fixed rate and PassThrough "generates a header and makes the decision not
// to sample".
func lambdaStartTrace(ctx context.Context, fn LambdaFunction) *lambdaTrace {
	header, _ := ctx.Value(lambdaTraceHeaderKey{}).(string)
	mode, _ := fn.TracingConfig["Mode"].(string)
	t := &lambdaTrace{header: header, active: mode == "Active", received: time.Now(),
		serviceID: sim.RandomHex(16), functionID: sim.RandomHex(16)}
	decided := false
	for _, field := range strings.Split(header, ";") {
		name, value, _ := strings.Cut(strings.TrimSpace(field), "=")
		switch name {
		case "":
		case "Root":
			if xrayTraceIDPattern.MatchString(value) {
				t.root = value
			}
		case "Parent":
			t.upstreamParent = value
		case "Sampled":
			switch value {
			case "1":
				decided, t.sampled = true, true
			case "0":
				decided = true
			}
		default:
			t.passThrough = append(t.passThrough, strings.TrimSpace(field))
		}
	}
	if t.root == "" {
		t.root = apigwNewTraceID(t.received)
		t.header = ""
	}
	if !decided && t.active {
		t.sampled = lambdaTraceSampler.decide(fn.FunctionArn, t.received)
	}
	if !t.active {
		t.sampled = false
	}
	return t
}

// runtimeHeader is the Lambda-Runtime-Trace-Id the runtime receives. A sampled
// invocation names the function segment as the parent of the subsegments the
// function's code records.
func (t *lambdaTrace) runtimeHeader() string {
	if !t.active && t.header != "" {
		return t.header
	}
	fields := []string{"Root=" + t.root}
	switch {
	case t.sampled:
		fields = append(fields, "Parent="+t.functionID, "Sampled=1")
	default:
		if t.upstreamParent != "" {
			fields = append(fields, "Parent="+t.upstreamParent)
		}
		fields = append(fields, "Sampled=0")
	}
	return strings.Join(append(fields, t.passThrough...), ";")
}

// lambdaSampler is services-xray's rate: "1 request per second and 5 percent
// of additional requests", which a function cannot configure.
type lambdaSampler struct {
	mu   sync.Mutex
	used map[string]int64
}

var lambdaTraceSampler = &lambdaSampler{used: map[string]int64{}}

func (s *lambdaSampler) decide(functionARN string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.used[functionARN] != now.Unix() {
		s.used[functionARN] = now.Unix()
		return true
	}
	return rand.Float64() < 0.05
}

// lambdaRecordTrace sends a sampled invocation's two segments to X-Ray as the
// function's execution role, which services-xray requires to hold
// xray:PutTraceSegments; a role without it records no trace.
func lambdaRecordTrace(fn LambdaFunction, t *lambdaTrace, requestID string, status int, unhandled bool) {
	if t == nil || !t.sampled {
		return
	}
	end := time.Now()
	service := map[string]any{
		"name": fn.FunctionName, "id": t.serviceID, "trace_id": t.root, "origin": "AWS::Lambda",
		"start_time": xrayEpoch(t.received), "end_time": xrayEpoch(end),
		"resource_arn": fn.FunctionArn,
		"aws":          map[string]any{"request_id": requestID},
		"http":         map[string]any{"response": map[string]any{"status": status}},
	}
	if t.upstreamParent != "" {
		service["parent_id"] = t.upstreamParent
	}
	apigwStatusFlags(service, status)
	documents := []map[string]any{service}
	if !t.invokeStart.IsZero() {
		start := t.invokeStart
		if !t.initStart.IsZero() {
			start = t.initStart
		}
		responded := t.responded
		if responded.IsZero() {
			responded = end
		}
		function := map[string]any{
			"name": fn.FunctionName, "id": t.functionID, "trace_id": t.root, "parent_id": t.serviceID,
			"origin": "AWS::Lambda::Function", "resource_arn": fn.FunctionArn,
			"start_time": xrayEpoch(start), "end_time": xrayEpoch(responded),
			"aws": map[string]any{"request_id": requestID},
		}
		if unhandled {
			function["fault"] = true
		}
		if !t.initStart.IsZero() {
			function["subsegments"] = []map[string]any{{
				"id": sim.RandomHex(16), "name": "Init",
				"start_time": xrayEpoch(t.initStart), "end_time": xrayEpoch(t.initEnd),
			}}
		}
		documents = append(documents, function)
	}
	encoded := make([]string, 0, len(documents))
	for _, d := range documents {
		raw, err := json.Marshal(d)
		if err != nil {
			log.Printf("lambda: %s records no trace: %v", fn.FunctionName, err)
			return
		}
		encoded = append(encoded, string(raw))
	}
	body, err := json.Marshal(map[string]any{"TraceSegmentDocuments": encoded})
	if err != nil {
		log.Printf("lambda: %s records no trace: %v", fn.FunctionName, err)
		return
	}
	actor := awsActor{Service: "lambda.amazonaws.com", Source: fn.FunctionArn, Role: fn.Role}
	header := http.Header{"Content-Type": {"application/json"}}
	code, _, reply, err := awsCall(context.Background(), actor, "xray", http.MethodPost, "/TraceSegments", header, body)
	if err != nil {
		log.Printf("lambda: %s records no trace: %v", fn.FunctionName, err)
		return
	}
	if code >= http.StatusBadRequest {
		log.Printf("lambda: %s records no trace: %d %s", fn.FunctionName, code, reply)
	}
}
