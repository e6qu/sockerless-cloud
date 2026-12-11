package main

import (
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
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

// awsQueryDescribeNamed writes one page of the resources, or only the one the
// name parameter names, refusing a name no resource has. A page holds
// MaxRecords resources in name order, 100 unless set, within the bounds the
// operation documents; the Marker it answers names the next page's first
// resource.
func awsQueryDescribeNamed[T any](q awsQueryProtocol, w http.ResponseWriter, r *http.Request, list []T, param string, name, render func(T) string, action, listElem, missingCode, missingKind string) {
	requestID := sim.RequestID(r.Context())
	maxRecords := 100
	if value := r.FormValue("MaxRecords"); value != "" {
		least, most := awsQueryMaxRecordsBounds(action)
		n, err := strconv.Atoi(value)
		if err != nil || n < least || n > most {
			q.writeError(w, "InvalidParameterValue", fmt.Sprintf("MaxRecords must be between %d and %d.", least, most), http.StatusBadRequest, requestID)
			return
		}
		maxRecords = n
	}
	wanted, marker := r.FormValue(param), r.FormValue("Marker")
	sorted := append([]T(nil), list...)
	sort.SliceStable(sorted, func(i, j int) bool { return name(sorted[i]) < name(sorted[j]) })
	matched, count, next := false, 0, ""
	var b strings.Builder
	b.WriteString("<" + listElem + ">")
	for _, it := range sorted {
		if wanted != "" && name(it) != wanted {
			continue
		}
		matched = true
		if marker != "" && name(it) < marker {
			continue
		}
		if count == maxRecords {
			next = name(it)
			break
		}
		count++
		b.WriteString(render(it))
	}
	if wanted != "" && !matched {
		q.writeError(w, missingCode, fmt.Sprintf("%s %q not found", missingKind, wanted), http.StatusNotFound, requestID)
		return
	}
	b.WriteString("</" + listElem + ">")
	if next != "" {
		b.WriteString("<Marker>" + xmlEscape(next) + "</Marker>")
	}
	q.writeResponse(w, action, b.String(), requestID)
}

// awsQueryMaxRecordsBounds answers the MaxRecords range an operation's model
// documents; DescribeGlobalReplicationGroups documents none.
func awsQueryMaxRecordsBounds(action string) (int, int) {
	if action == "DescribeGlobalReplicationGroups" {
		return 1, math.MaxInt32
	}
	return 20, 100
}
