package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestTableMatchesTheMostSpecificTemplate(t *testing.T) {
	var table Table[string]
	for _, r := range []struct{ method, template, target string }{
		{"GET", "/", "root"},
		{"GET", "/pets", "list"},
		{"GET", "/pets/{petId}", "one"},
		{"GET", "/pets/dog", "dog"},
		{"ANY", "/pets/{petId}", "any-one"},
		{"ANY", "/{proxy+}", "proxy"},
		{"POST", "/pets/{petId}/toys/{toy+}", "toys"},
	} {
		if err := table.Add(r.method, r.template, r.target); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		method, path, want string
		params             map[string]string
	}{
		{"GET", "/", "root", map[string]string{}},
		{"GET", "/pets", "list", map[string]string{}},
		{"GET", "/pets/", "list", map[string]string{}},
		{"GET", "/pets/dog", "dog", map[string]string{}},
		{"GET", "/pets/cat", "one", map[string]string{"petId": "cat"}},
		{"DELETE", "/pets/cat", "any-one", map[string]string{"petId": "cat"}},
		{"GET", "/pets/a%20b", "one", map[string]string{"petId": "a b"}},
		{"POST", "/pets/7/toys/ball/red", "toys", map[string]string{"petId": "7", "toy": "ball/red"}},
		{"GET", "/owners/7/pets", "proxy", map[string]string{"proxy": "owners/7/pets"}},
	} {
		m, ok, _ := table.Match(c.method, c.path)
		if !ok || m.Route.Target != c.want {
			t.Errorf("%s %s matched %q (ok=%v), want %q", c.method, c.path, m.Route.Target, ok, c.want)
			continue
		}
		if len(m.Params) != len(c.params) {
			t.Errorf("%s %s captured %v, want %v", c.method, c.path, m.Params, c.params)
		}
		for k, v := range c.params {
			if m.Params[k] != v {
				t.Errorf("%s %s captured %s=%q, want %q", c.method, c.path, k, m.Params[k], v)
			}
		}
	}
}

func TestTableReportsAPathWhoseMethodsDoNotMatch(t *testing.T) {
	var table Table[int]
	_ = table.Add("GET", "/pets", 1)
	if _, ok, pathMatched := table.Match("POST", "/pets"); ok || !pathMatched {
		t.Fatalf("POST /pets: ok=%v pathMatched=%v, want a path match without a route", ok, pathMatched)
	}
	if _, ok, pathMatched := table.Match("GET", "/owners"); ok || pathMatched {
		t.Fatalf("GET /owners: ok=%v pathMatched=%v, want no match at all", ok, pathMatched)
	}
}

func TestGreedyParametersNeedASegmentAndComeLast(t *testing.T) {
	var table Table[int]
	if err := table.Add("GET", "/{proxy+}/x", 1); err == nil {
		t.Fatal("a greedy parameter before the last segment was accepted")
	}
	_ = table.Add("GET", "/files/{*rest}", 2)
	if _, ok, _ := table.Match("GET", "/files"); ok {
		t.Fatal("a greedy parameter matched no segment")
	}
	m, ok, _ := table.Match("GET", "/files/a/b.txt")
	if !ok || m.Params["rest"] != "a/b.txt" {
		t.Fatalf("/files/a/b.txt captured %v", m.Params)
	}
}

func TestExpandEscapesSegmentsAndKeepsGreedySlashes(t *testing.T) {
	got := Expand("https://backend/pets/{id}/{proxy+}?q={missing}", map[string]string{"id": "a b", "proxy": "x/y z"})
	if want := "https://backend/pets/a%20b/x/y%20z?q={missing}"; got != want {
		t.Fatalf("Expand = %q, want %q", got, want)
	}
}

type exchange struct{ calls []string }

func TestPipelineRunsTheStagesInOrderAndStopsAtARefusal(t *testing.T) {
	ex := &exchange{}
	step := func(name string, err error) func(context.Context, *exchange) error {
		return func(_ context.Context, e *exchange) error {
			e.calls = append(e.calls, name)
			return err
		}
	}
	refused := &Refusal{Kind: "UNAUTHORIZED", Status: 401, Message: "Unauthorized"}
	trace := NewTrace()
	err := Pipeline[*exchange]{
		Authorize:        step("authorize", nil),
		TransformRequest: step("request", refused),
		CallBackend:      step("backend", nil),
	}.Run(context.Background(), trace, ex)
	if got, ok := AsRefusal(err); !ok || got != refused {
		t.Fatalf("Run returned %v, want the refusal", err)
	}
	if strings.Join(ex.calls, ",") != "authorize,request" {
		t.Fatalf("stages ran %v", ex.calls)
	}
	timings := trace.Timings()
	if len(timings) != 2 || timings[0].Stage != StageAuthorize || timings[1].Stage != StageTransformRequest {
		t.Fatalf("timings %v", timings)
	}
}

func TestTraceMeasuresEachStage(t *testing.T) {
	trace := NewTrace()
	var inside time.Duration
	_ = trace.Stage("backend", func() error {
		began := time.Now()
		trace.Logf("calling %s", "backend")
		inside = time.Since(began)
		return nil
	})
	timings := trace.Timings()
	if len(timings) != 1 || timings[0].Stage != "backend" || timings[0].Duration < inside {
		t.Fatalf("timings %v, want one backend stage lasting at least %v", timings, inside)
	}
	if entries := trace.Entries(); len(entries) != 1 || entries[0].Stage != "backend" || entries[0].Message != "calling backend" {
		t.Fatalf("entries %v", entries)
	}
}

func TestCallHTTPForwardsAndStripsConnectionHeaders(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("X-Drop") != "" || r.Header.Get("Keep-Alive") != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("X-Seen", r.Method+" "+r.URL.RequestURI()+" "+string(body)+" "+r.Host)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("made"))
	}))
	defer backend.Close()
	header := http.Header{"Connection": {"X-Drop"}, "X-Drop": {"1"}, "Keep-Alive": {"5"}, "Host": {"api.example.com"}}
	resp, err := CallHTTP(context.Background(), backend.Client(), Request{Method: "PUT", URL: backend.URL + "/a?b=c", Header: header, Body: []byte("x")}, time.Second, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != http.StatusCreated || string(resp.Body) != "made" || resp.Header.Get("X-Seen") != "PUT /a?b=c x api.example.com" {
		t.Fatalf("response %d %q %v", resp.Status, resp.Body, resp.Header)
	}
}

func TestCallHTTPTellsATimeoutFromAFailure(t *testing.T) {
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	defer close(release)
	_, err := CallHTTP(context.Background(), slow.Client(), Request{Method: "GET", URL: slow.URL}, 50*time.Millisecond, 1024)
	var backendErr *BackendError
	if !errors.As(err, &backendErr) || !backendErr.Timeout {
		t.Fatalf("slow backend: %v, want a timeout", err)
	}

	closed := httptest.NewServer(http.NotFoundHandler())
	url := closed.URL
	closed.Close()
	_, err = CallHTTP(context.Background(), http.DefaultClient, Request{Method: "GET", URL: url}, time.Second, 1024)
	if !errors.As(err, &backendErr) || backendErr.Timeout {
		t.Fatalf("closed backend: %v, want a failure that is not a timeout", err)
	}

	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, 2048)) }))
	defer big.Close()
	_, err = CallHTTP(context.Background(), big.Client(), Request{Method: "GET", URL: big.URL}, time.Second, 1024)
	if !errors.As(err, &backendErr) || backendErr.Timeout {
		t.Fatalf("oversized answer: %v, want a failure", err)
	}
}

// The cases are the regular expressions api-gateway-path-templating.md.gz and
// espv2-httppattern-util.go.gz give: `*` is [^/]+, `**` is .*, and every
// template admits one optional trailing slash.
func TestKeepSlashesMatchesAsGoogleTemplatesDo(t *testing.T) {
	table := Table[string]{KeepSlashes: true}
	for _, r := range []struct{ method, template, target string }{
		{"GET", "/", "root"},
		{"GET", "/shelves", "list"},
		{"GET", "/shelves/{shelf}/books/{book=*}", "book"},
		{"GET", "/files/{path=**}", "files"},
	} {
		if err := table.Add(r.method, r.template, r.target); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		path, want string
		raw        map[string]string
	}{
		{"/", "root", map[string]string{}},
		{"/shelves", "list", map[string]string{}},
		{"/shelves/", "list", map[string]string{}},
		{"/shelves//", "", nil},
		{"/shelves/s1/books/b%2F2", "book", map[string]string{"shelf": "s1", "book": "b%2F2"}},
		{"/shelves/s1/books/b2/", "book", map[string]string{"shelf": "s1", "book": "b2"}},
		{"/shelves//books/b2", "", nil},
		{"/files", "", nil},
		{"/files/", "files", map[string]string{"path": ""}},
		{"/files/a//b/", "files", map[string]string{"path": "a//b/"}},
	} {
		m, ok, _ := table.Match("GET", c.path)
		if c.want == "" {
			if ok {
				t.Errorf("GET %s matched %q, want no route", c.path, m.Route.Target)
			}
			continue
		}
		if !ok || m.Route.Target != c.want {
			t.Errorf("GET %s matched %q (ok=%v), want %q", c.path, m.Route.Target, ok, c.want)
			continue
		}
		for k, v := range c.raw {
			if m.RawParams[k] != v {
				t.Errorf("GET %s captured %s=%q as written, want %q", c.path, k, m.RawParams[k], v)
			}
		}
	}
	if m, _, _ := table.Match("GET", "/shelves/s1/books/b%2F2"); m.Params["book"] != "b/2" {
		t.Errorf("decoded book = %q, want b/2", m.Params["book"])
	}
	if err := table.Add("GET", "/files/{path=**}/tail", "x"); err == nil {
		t.Error("a `**` parameter before the last segment was accepted")
	}
	if got := Expand("/files/{path=**}/{name=*}", map[string]string{"path": "a/b c", "name": "n"}); got != "/files/a/b%20c/n" {
		t.Errorf("Expand = %q", got)
	}
}
