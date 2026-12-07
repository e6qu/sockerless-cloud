package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/idem"
)

// A write to Compute Engine or Memorystore for Redis Cluster may carry a
// requestId. Their Discovery descriptions say that a retry under the same ID is
// ignored once the original request was received, so the retry answers the
// original operation rather than running again, and that the ID is a valid UUID
// other than the zero UUID.

type gcpRequestIDRecord struct {
	Operation string `json:"operation"`
}

var gcpRequestIDs *idem.Ledger[gcpRequestIDRecord]

var (
	gcpRequestIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	gcpRequestIDProject = regexp.MustCompile(`/projects/([^/]+)/`)
)

const gcpZeroUUID = "00000000-0000-0000-0000-000000000000"

// errGCPRequestNotRecorded marks a request whose answer names no operation,
// so a retry runs again.
var errGCPRequestNotRecorded = errors.New("the answer names no operation")

func gcpRequestIDMiddleware(srv *sim.Server) func(http.Handler) http.Handler {
	gcpRequestIDs = idem.New[gcpRequestIDRecord](srv.DB(), "gcp_request_ids", 0)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.URL.Query().Get("requestId")
			if id == "" || r.Method == http.MethodGet || !gcpTakesRequestID(r) {
				next.ServeHTTP(w, r)
				return
			}
			if !gcpRequestIDPattern.MatchString(id) || id == gcpZeroUUID {
				GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT",
					"Invalid value for field 'requestId': '%s'. The request ID must be a valid UUID with the exception that zero UUID is not supported.", id)
				return
			}
			scope := ""
			if m := gcpRequestIDProject.FindStringSubmatch(r.URL.Path); m != nil {
				scope = m[1]
			}
			record, replayed, err := gcpRequestIDs.Do(scope, id, nil, func() (gcpRequestIDRecord, error) {
				capture := &gcpCapturingWriter{ResponseWriter: w}
				next.ServeHTTP(capture, r)
				operation := capture.operationPath(r.URL.Path)
				if operation == "" {
					return gcpRequestIDRecord{}, errGCPRequestNotRecorded
				}
				return gcpRequestIDRecord{Operation: operation}, nil
			})
			if err != nil || !replayed {
				return
			}
			replay := r.Clone(r.Context())
			replay.Method = http.MethodGet
			replay.URL = &url.URL{Path: record.Operation}
			replay.RequestURI = record.Operation
			replay.Body, replay.ContentLength = http.NoBody, 0
			next.ServeHTTP(w, replay)
		})
	}
}

// gcpTakesRequestID reports whether the Discovery method serving r declares a
// requestId query parameter.
func gcpTakesRequestID(r *http.Request) bool {
	candidates := gateMatchDiscovery(gcpServiceFromHost(r), r.Method, r.URL.EscapedPath())
	if len(candidates) == 0 {
		return false
	}
	chosen, ok := gateChooseDiscovery(r, candidates)
	return ok && chosen.method.requestID
}

// gcpCapturingWriter passes a response through and keeps its status and the
// start of its body.
type gcpCapturingWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

const gcpCapturedBodyLimit = 1 << 20

func (c *gcpCapturingWriter) WriteHeader(status int) {
	if c.status == 0 {
		c.status = status
	}
	c.ResponseWriter.WriteHeader(status)
}

func (c *gcpCapturingWriter) Write(p []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	if room := gcpCapturedBodyLimit - c.body.Len(); room > 0 {
		c.body.Write(p[:min(len(p), room)])
	}
	return c.ResponseWriter.Write(p)
}

func (c *gcpCapturingWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

var gcpLongRunningOperationName = regexp.MustCompile(`^projects/[^/]+/locations/[^/]+/operations/[^/]+$`)

// operationPath is the path that reads the operation a successful answer to a
// request for requestPath returned, or "": a Compute Engine operation's
// selfLink, or a google.longrunning.Operation's name under the request's own
// version prefix.
func (c *gcpCapturingWriter) operationPath(requestPath string) string {
	if c.status < 200 || c.status > 299 {
		return ""
	}
	var op struct {
		Kind     string `json:"kind"`
		SelfLink string `json:"selfLink"`
		Name     string `json:"name"`
		Done     *bool  `json:"done"`
	}
	if json.Unmarshal(c.body.Bytes(), &op) != nil {
		return ""
	}
	if op.Kind == "compute#operation" {
		link, err := url.Parse(op.SelfLink)
		if err != nil || link.Path == "" {
			return ""
		}
		return link.Path
	}
	prefix, _, found := strings.Cut(requestPath, "/projects/")
	if op.Kind != "" || op.Done == nil || !found || !gcpLongRunningOperationName.MatchString(op.Name) {
		return ""
	}
	return prefix + "/" + op.Name
}
