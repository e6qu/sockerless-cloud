package main

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
)

// awsQueryProtocol holds one query-protocol service's error and response writers.
type awsQueryProtocol struct {
	writeError    func(w http.ResponseWriter, code, message string, status int, requestID string)
	writeResponse func(w http.ResponseWriter, action, body, requestID string)
}

var (
	rdsQuery = awsQueryProtocol{rdsErrorXML, rdsXMLResponse}
	ecQuery  = awsQueryProtocol{ecErrorXML, ecXMLResponse}
)

// awsQueryDescribeNamed writes every resource, or only the one the name parameter names, refusing a name no resource has.
func awsQueryDescribeNamed[T any](q awsQueryProtocol, w http.ResponseWriter, r *http.Request, list []T, param string, name, render func(T) string, action, listElem, missingCode, missingKind string) {
	wanted := r.FormValue(param)
	matched := false
	var b strings.Builder
	b.WriteString("<" + listElem + ">")
	for _, it := range list {
		if wanted != "" && name(it) != wanted {
			continue
		}
		matched = true
		b.WriteString(render(it))
	}
	if wanted != "" && !matched {
		q.writeError(w, missingCode, fmt.Sprintf("%s %q not found", missingKind, wanted), http.StatusNotFound, sim.RequestID(r.Context()))
		return
	}
	b.WriteString("</" + listElem + ">")
	q.writeResponse(w, action, b.String(), sim.RequestID(r.Context()))
}
