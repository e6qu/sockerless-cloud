package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// xrayTrace holds the documents X-Ray received for one trace: segments by id,
// and the subsegments sent on their own, which xray-api-segmentdocuments
// says join the segment or subsegment their parent_id names.
type xrayTrace struct {
	ID          string
	Segments    map[string]string
	Subsegments map[string]string
	Updated     time.Time
	Revision    int
}

var (
	xrayTraceIDPattern   = regexp.MustCompile(`^1-[0-9a-f]{8}-[0-9a-f]{24}$`)
	xraySegmentIDPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

// xrayDocument is the part of a segment document X-Ray reads.
type xrayDocument struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	TraceID     string   `json:"trace_id"`
	ParentID    string   `json:"parent_id"`
	Type        string   `json:"type"`
	StartTime   *float64 `json:"start_time"`
	EndTime     *float64 `json:"end_time"`
	InProgress  bool     `json:"in_progress"`
	Origin      string   `json:"origin"`
	User        string   `json:"user"`
	ResourceARN string   `json:"resource_arn"`
	Namespace   string   `json:"namespace"`
	Inferred    bool     `json:"inferred"`
	Error       bool     `json:"error"`
	Fault       bool     `json:"fault"`
	Throttle    bool     `json:"throttle"`
	HTTP        struct {
		Request struct {
			URL       string `json:"url"`
			Method    string `json:"method"`
			UserAgent string `json:"user_agent"`
			ClientIP  string `json:"client_ip"`
			Traced    bool   `json:"traced"`
		} `json:"request"`
		Response struct {
			Status int `json:"status"`
		} `json:"response"`
	} `json:"http"`
	AWS struct {
		AccountID string `json:"account_id"`
		EC2       struct {
			AvailabilityZone string `json:"availability_zone"`
			InstanceID       string `json:"instance_id"`
		} `json:"ec2"`
		APIGateway struct {
			AccountID string `json:"account_id"`
		} `json:"api_gateway"`
	} `json:"aws"`
	Annotations map[string]any    `json:"annotations"`
	Subsegments []json.RawMessage `json:"subsegments"`
}

// xrayAnnotationValue is the AnnotationValue union.
type xrayAnnotationValue struct {
	String *string
	Number *float64
	Bool   *bool
}

func (v xrayAnnotationValue) wire() map[string]any {
	switch {
	case v.String != nil:
		return map[string]any{"StringValue": *v.String}
	case v.Number != nil:
		return map[string]any{"NumberValue": *v.Number}
	default:
		return map[string]any{"BooleanValue": *v.Bool}
	}
}

func (v xrayAnnotationValue) key() string {
	b, _ := json.Marshal(v.wire())
	return string(b)
}

func xrayAnnotationOf(raw any) (xrayAnnotationValue, bool) {
	switch t := raw.(type) {
	case string:
		return xrayAnnotationValue{String: &t}, true
	case float64:
		return xrayAnnotationValue{Number: &t}, true
	case json.Number:
		f, err := t.Float64()
		return xrayAnnotationValue{Number: &f}, err == nil
	case bool:
		return xrayAnnotationValue{Bool: &t}, true
	}
	return xrayAnnotationValue{}, false
}

// xrayCheckDocument reports why X-Ray refuses a segment document.
func xrayCheckDocument(raw string) (xrayDocument, string) {
	var doc xrayDocument
	if len(raw) > xrayMaxSegmentDocument {
		return doc, fmt.Sprintf("Segment document exceeds %d bytes", xrayMaxSegmentDocument)
	}
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return doc, "Invalid segment document: " + err.Error()
	}
	switch {
	case !xraySegmentIDPattern.MatchString(doc.ID):
		return doc, "Segment id must be 16 hexadecimal digits"
	case !xrayTraceIDPattern.MatchString(doc.TraceID):
		return doc, "Invalid trace id"
	case doc.Name == "":
		return doc, "Segment name is required"
	case doc.Type != "subsegment" && len([]rune(doc.Name)) > 200:
		return doc, "Segment name exceeds 200 characters"
	case doc.StartTime == nil:
		return doc, "start_time is required"
	case doc.EndTime == nil && !doc.InProgress:
		return doc, "end_time or in_progress is required"
	case doc.Type == "subsegment" && doc.ParentID == "":
		return doc, "An independent subsegment requires parent_id"
	case doc.Type != "" && doc.Type != "subsegment":
		return doc, "type must be subsegment"
	}
	if err := xrayCheckAnnotations(doc.Annotations); err != "" {
		return doc, err
	}
	return doc, ""
}

func xrayCheckAnnotations(annotations map[string]any) string {
	for k, v := range annotations {
		if _, ok := xrayAnnotationOf(v); !ok {
			return fmt.Sprintf("Annotation %s must be a string, number or boolean", k)
		}
	}
	return ""
}

// xrayIngestLimiter holds PutTraceSegments to the segments per second
// gr-quotas-xray allows.
var xrayIngestLimiter = struct {
	sync.Mutex
	second int64
	count  int
}{}

func xrayAdmitSegments(n int, now time.Time) bool {
	xrayIngestLimiter.Lock()
	defer xrayIngestLimiter.Unlock()
	if xrayIngestLimiter.second != now.Unix() {
		xrayIngestLimiter.second, xrayIngestLimiter.count = now.Unix(), 0
	}
	if xrayIngestLimiter.count+n > xraySegmentsPerSecond {
		return false
	}
	xrayIngestLimiter.count += n
	return true
}

type xrayUnprocessed struct {
	ID        string `json:"Id,omitempty"`
	ErrorCode string
	Message   string
}

// xrayIngest stores the documents and returns the ones X-Ray refused. A
// complete document replaces an in-progress one with the same id; an
// in-progress one never replaces a complete one.
func xrayIngest(documents []string, now time.Time) []xrayUnprocessed {
	unprocessed := []xrayUnprocessed{}
	for _, raw := range documents {
		doc, problem := xrayCheckDocument(raw)
		if problem != "" {
			unprocessed = append(unprocessed, xrayUnprocessed{ID: doc.ID, ErrorCode: "InvalidSegment", Message: problem})
			continue
		}
		xrayTraces.Upsert(doc.TraceID, func(t *xrayTrace) {
			t.ID = doc.TraceID
			if t.Segments == nil {
				t.Segments, t.Subsegments = map[string]string{}, map[string]string{}
			}
			into := t.Segments
			if doc.Type == "subsegment" {
				into = t.Subsegments
			}
			if prev, ok := into[doc.ID]; ok && doc.InProgress {
				var old xrayDocument
				if json.Unmarshal([]byte(prev), &old) == nil && !old.InProgress {
					return
				}
			}
			into[doc.ID] = raw
			t.Updated = now
			t.Revision++
		})
	}
	return unprocessed
}

func handleXRayPutTraceSegments(w http.ResponseWriter, r *http.Request) {
	var req struct{ TraceSegmentDocuments []string }
	if !xrayReadJSON(w, r, &req) {
		return
	}
	if req.TraceSegmentDocuments == nil {
		xrayInvalid(w, "TraceSegmentDocuments is required.")
		return
	}
	now := time.Now()
	if !xrayAdmitSegments(len(req.TraceSegmentDocuments), now) {
		xrayError(w, http.StatusTooManyRequests, "ThrottledException", "Rate exceeded")
		return
	}
	xrayWriteJSON(w, map[string]any{"UnprocessedTraceSegments": xrayIngest(req.TraceSegmentDocuments, now)})
}

// xrayAssembled is a trace as BatchGetTraces returns it: each segment with
// its independent subsegments joined in, then the inferred segments X-Ray
// derives from subsegments that call downstream services.
type xrayAssembled struct {
	id       string
	segments []xrayAssembledSegment
}

type xrayAssembledSegment struct {
	id       string
	document string
	parsed   xrayDocument
	// subsegmentIDs is every subsegment id at any depth.
	subsegmentIDs []string
	// annotations aggregates the segment's and its subsegments'.
	annotations map[string]xrayAnnotationValue
}

func xrayDecode(raw string) (map[string]any, error) {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	return m, dec.Decode(&m)
}

// xrayAttach places sub under the segment or subsegment named parent within
// node, replacing any subsegment with the same id.
func xrayAttach(node map[string]any, parent string, sub map[string]any) bool {
	if node["id"] == parent {
		subs, _ := node["subsegments"].([]any)
		for i, s := range subs {
			if m, ok := s.(map[string]any); ok && m["id"] == sub["id"] {
				subs[i] = sub
				node["subsegments"] = subs
				return true
			}
		}
		node["subsegments"] = append(subs, sub)
		return true
	}
	subs, _ := node["subsegments"].([]any)
	for _, s := range subs {
		if m, ok := s.(map[string]any); ok && xrayAttach(m, parent, sub) {
			return true
		}
	}
	return false
}

// xrayWalk visits node's subsegments at every depth.
func xrayWalk(node map[string]any, visit func(map[string]any)) {
	subs, _ := node["subsegments"].([]any)
	for _, s := range subs {
		if m, ok := s.(map[string]any); ok {
			visit(m)
			xrayWalk(m, visit)
		}
	}
}

func xrayMarshal(m map[string]any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(m)
	return strings.TrimSuffix(b.String(), "\n")
}

// xrayInferredID gives an inferred segment the same id on every read.
func xrayInferredID(traceID, subsegmentID string) string {
	sum := sha256.Sum256([]byte(traceID + "/" + subsegmentID))
	return hex.EncodeToString(sum[:8])
}

func xrayAssemble(t xrayTrace) xrayAssembled {
	out := xrayAssembled{id: t.ID}
	nodes := map[string]map[string]any{}
	for _, id := range apigwSortedKeys(t.Segments) {
		if m, err := xrayDecode(t.Segments[id]); err == nil {
			nodes[id] = m
		}
	}
	// A subsegment may name another independent subsegment as its parent, so
	// join them until a pass joins none.
	pending := map[string]map[string]any{}
	for id, raw := range t.Subsegments {
		if m, err := xrayDecode(raw); err == nil {
			delete(m, "type")
			delete(m, "trace_id")
			pending[id] = m
		}
	}
	for joined := true; joined && len(pending) > 0; {
		joined = false
		for _, id := range apigwSortedKeys(pending) {
			sub := pending[id]
			parent, _ := sub["parent_id"].(string)
			delete(sub, "parent_id")
			for _, segID := range apigwSortedKeys(nodes) {
				if xrayAttach(nodes[segID], parent, sub) {
					delete(pending, id)
					joined = true
					break
				}
			}
			if _, still := pending[id]; still {
				sub["parent_id"] = parent
			}
		}
	}

	downstream := map[string]bool{}
	for _, m := range nodes {
		if p, ok := m["parent_id"].(string); ok {
			downstream[p] = true
		}
	}
	inferred := map[string]map[string]any{}
	for _, segID := range apigwSortedKeys(nodes) {
		xrayWalk(nodes[segID], func(sub map[string]any) {
			ns, _ := sub["namespace"].(string)
			subID, _ := sub["id"].(string)
			if (ns != "aws" && ns != "remote") || downstream[subID] {
				return
			}
			if httpBlock, ok := sub["http"].(map[string]any); ok {
				if req, ok := httpBlock["request"].(map[string]any); ok && req["traced"] == true {
					return
				}
			}
			id := xrayInferredID(t.ID, subID)
			seg := map[string]any{
				"id": id, "name": sub["name"], "trace_id": t.ID,
				"parent_id": subID, "inferred": true,
			}
			for _, k := range []string{"start_time", "end_time", "in_progress", "http", "aws", "error", "fault", "throttle", "cause"} {
				if v, ok := sub[k]; ok {
					seg[k] = v
				}
			}
			inferred[id] = seg
		})
	}
	for id, seg := range inferred {
		nodes[id] = seg
	}

	for _, id := range apigwSortedKeys(nodes) {
		m := nodes[id]
		doc := xrayMarshal(m)
		s := xrayAssembledSegment{id: id, document: doc, annotations: map[string]xrayAnnotationValue{}}
		_ = json.Unmarshal([]byte(doc), &s.parsed)
		collect := func(node map[string]any) {
			if a, ok := node["annotations"].(map[string]any); ok {
				for k, v := range a {
					if val, ok := xrayAnnotationOf(v); ok {
						s.annotations[k] = val
					}
				}
			}
		}
		collect(m)
		xrayWalk(m, func(sub map[string]any) {
			if subID, ok := sub["id"].(string); ok {
				s.subsegmentIDs = append(s.subsegmentIDs, subID)
			}
			collect(sub)
		})
		out.segments = append(out.segments, s)
	}
	return out
}

// xrayTraceView is what filter expressions and trace summaries read.
type xrayTraceView struct {
	id          string
	root        *xraySegmentView
	segments    []*xraySegmentView
	start, end  float64
	duration    float64
	partial     bool
	hasThrottle bool
	annotations map[string][]xrayAnnotationOwner
}

type xrayAnnotationOwner struct {
	value   xrayAnnotationValue
	service *xraySegmentView
}

type xraySegmentView struct {
	name, origin, user, accountID             string
	url, method, userAgent, clientIP          string
	availabilityZone, instanceID, resourceARN string
	status                                    int
	fault, error, throttle                    bool
	inProgress, inferred                      bool
	start, end                                float64
	annotations                               map[string]xrayAnnotationValue
	caller                                    *xraySegmentView
}

func xrayView(a xrayAssembled) *xrayTraceView {
	v := &xrayTraceView{id: a.id, start: math.Inf(1), annotations: map[string][]xrayAnnotationOwner{}}
	bySubsegment := map[string]*xraySegmentView{}
	parents := map[*xraySegmentView]string{}
	for _, s := range a.segments {
		d := s.parsed
		sv := &xraySegmentView{
			name: d.Name, origin: d.Origin, user: d.User, resourceARN: d.ResourceARN,
			url: d.HTTP.Request.URL, method: d.HTTP.Request.Method, userAgent: d.HTTP.Request.UserAgent,
			clientIP: d.HTTP.Request.ClientIP, status: d.HTTP.Response.Status,
			availabilityZone: d.AWS.EC2.AvailabilityZone, instanceID: d.AWS.EC2.InstanceID,
			accountID: d.AWS.AccountID, inProgress: d.InProgress, inferred: d.Inferred,
			annotations: s.annotations,
		}
		if sv.accountID == "" {
			sv.accountID = d.AWS.APIGateway.AccountID
		}
		sv.fault = d.Fault || sv.status >= 500
		sv.throttle = d.Throttle || sv.status == http.StatusTooManyRequests
		sv.error = d.Error || (sv.status >= 400 && sv.status < 500)
		if d.StartTime != nil {
			sv.start = *d.StartTime
		}
		if d.EndTime != nil {
			sv.end = *d.EndTime
		}
		v.start = min(v.start, sv.start)
		v.end = max(v.end, sv.end)
		v.partial = v.partial || sv.inProgress
		v.hasThrottle = v.hasThrottle || sv.throttle
		for _, id := range s.subsegmentIDs {
			bySubsegment[id] = sv
		}
		parents[sv] = d.ParentID
		v.segments = append(v.segments, sv)
	}
	for _, sv := range v.segments {
		if p := parents[sv]; p != "" {
			sv.caller = bySubsegment[p]
		}
		if sv.caller == nil && (v.root == nil || sv.start < v.root.start) {
			v.root = sv
		}
	}
	if v.start > v.end {
		v.start = v.end
	}
	v.duration = v.end - v.start
	indexed := map[string]bool{}
	for _, sv := range v.segments {
		for _, k := range apigwSortedKeys(sv.annotations) {
			if !indexed[k] && len(indexed) == xrayMaxIndexedAnnotation {
				continue
			}
			indexed[k] = true
			v.annotations[k] = append(v.annotations[k], xrayAnnotationOwner{value: sv.annotations[k], service: sv})
		}
	}
	for _, sv := range v.segments {
		for k := range sv.annotations {
			if !indexed[k] {
				delete(sv.annotations, k)
			}
		}
	}
	return v
}

// xrayTraceTime is the start time a trace ID records.
func xrayTraceTime(id string) time.Time {
	secs, _ := strconv.ParseInt(id[2:10], 16, 64)
	return time.Unix(secs, 0)
}

func xrayLive(t xrayTrace, now time.Time) bool { return now.Sub(t.Updated) < xrayRetention }

func handleXRayBatchGetTraces(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TraceIds  []string
		NextToken *string
	}
	if !xrayReadJSON(w, r, &req) {
		return
	}
	if req.TraceIds == nil {
		xrayInvalid(w, "TraceIds is required.")
		return
	}
	now := time.Now()
	traces := []map[string]any{}
	unprocessed := []string{}
	for _, id := range req.TraceIds {
		t, ok := xrayTraces.Get(id)
		if !ok || !xrayLive(t, now) {
			unprocessed = append(unprocessed, id)
			continue
		}
		a := xrayAssemble(t)
		segments := make([]map[string]any, 0, len(a.segments))
		for _, s := range a.segments {
			segments = append(segments, map[string]any{"Id": s.id, "Document": s.document})
		}
		traces = append(traces, map[string]any{
			"Id": id, "Duration": xrayView(a).duration, "LimitExceeded": false, "Segments": segments,
		})
	}
	page, next, ok := xrayPage(w, traces, req.NextToken, 5)
	if !ok {
		return
	}
	out := map[string]any{"Traces": page, "UnprocessedTraceIds": unprocessed}
	if next != "" {
		out["NextToken"] = next
	}
	xrayWriteJSON(w, out)
}

func xrayServiceID(s *xraySegmentView) map[string]any {
	id := map[string]any{"Name": s.name, "Names": []string{s.name}}
	if s.accountID != "" {
		id["AccountId"] = s.accountID
	}
	if s.origin != "" {
		id["Type"] = s.origin
	}
	return id
}

func xrayServiceIDs(services []*xraySegmentView) []map[string]any {
	seen := map[string]bool{}
	out := []map[string]any{}
	for _, s := range services {
		key := s.name + "\x00" + s.origin + "\x00" + s.accountID
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, xrayServiceID(s))
	}
	return out
}

func xraySummary(v *xrayTraceView, revision int) map[string]any {
	root := v.root
	summary := map[string]any{
		"Id": v.id, "StartTime": v.start, "Duration": v.duration,
		"HasFault": root.fault, "HasError": root.error, "HasThrottle": v.hasThrottle, "IsPartial": v.partial,
		"ResponseTime": root.end - root.start, "Revision": revision,
		"EntryPoint": xrayServiceID(root), "ServiceIds": xrayServiceIDs(v.segments),
	}
	httpInfo := map[string]any{}
	for k, val := range map[string]string{"HttpURL": root.url, "HttpMethod": root.method, "UserAgent": root.userAgent, "ClientIp": root.clientIP} {
		if val != "" {
			httpInfo[k] = val
		}
	}
	if root.status != 0 {
		httpInfo["HttpStatus"] = root.status
	}
	summary["Http"] = httpInfo
	annotations := map[string]any{}
	for k, owners := range v.annotations {
		byValue := map[string][]*xraySegmentView{}
		values := map[string]xrayAnnotationValue{}
		for _, o := range owners {
			key := o.value.key()
			byValue[key] = append(byValue[key], o.service)
			values[key] = o.value
		}
		list := []map[string]any{}
		for _, key := range apigwSortedKeys(byValue) {
			list = append(list, map[string]any{"AnnotationValue": values[key].wire(), "ServiceIds": xrayServiceIDs(byValue[key])})
		}
		annotations[k] = list
	}
	summary["Annotations"] = annotations
	users := map[string][]*xraySegmentView{}
	var resourceARNs, instanceIDs, zones []map[string]any
	seen := map[string]bool{}
	for _, s := range v.segments {
		if s.user != "" {
			users[s.user] = append(users[s.user], s)
		}
		for _, item := range []struct{ kind, field, value string }{
			{"arn", "ARN", s.resourceARN}, {"instance", "Id", s.instanceID}, {"zone", "Name", s.availabilityZone},
		} {
			if item.value == "" || seen[item.kind+item.value] {
				continue
			}
			seen[item.kind+item.value] = true
			entry := map[string]any{item.field: item.value}
			switch item.kind {
			case "arn":
				resourceARNs = append(resourceARNs, entry)
			case "instance":
				instanceIDs = append(instanceIDs, entry)
			default:
				zones = append(zones, entry)
			}
		}
	}
	userList := []map[string]any{}
	for _, name := range apigwSortedKeys(users) {
		userList = append(userList, map[string]any{"UserName": name, "ServiceIds": xrayServiceIDs(users[name])})
	}
	summary["Users"] = userList
	summary["ResourceARNs"] = append([]map[string]any{}, resourceARNs...)
	summary["InstanceIds"] = append([]map[string]any{}, instanceIDs...)
	summary["AvailabilityZones"] = append([]map[string]any{}, zones...)
	return summary
}

// xraySampledOut reports whether a FixedRate sampling strategy leaves the
// trace out: the trace ID's hash places each trace on the same side of the
// rate on every call.
func xraySampledOut(id string, rate float64) bool {
	h := fnv.New64a()
	_, _ = h.Write([]byte(id))
	return float64(h.Sum64())/float64(math.MaxUint64) >= rate
}

const xraySummaryPageSize = 100

func handleXRayGetTraceSummaries(w http.ResponseWriter, r *http.Request) {
	var req struct {
		StartTime        *float64
		EndTime          *float64
		TimeRangeType    string
		Sampling         *bool
		SamplingStrategy *struct {
			Name  string
			Value *float64
		}
		FilterExpression string
		NextToken        *string
	}
	if !xrayReadJSON(w, r, &req) {
		return
	}
	if req.StartTime == nil || req.EndTime == nil {
		xrayInvalid(w, "StartTime and EndTime are required.")
		return
	}
	if *req.EndTime < *req.StartTime {
		xrayInvalid(w, "EndTime must not be before StartTime.")
		return
	}
	rangeType := req.TimeRangeType
	if rangeType == "" {
		rangeType = "TraceId"
	}
	if rangeType != "TraceId" && rangeType != "Event" && rangeType != "Service" {
		xrayInvalid(w, "TimeRangeType must be TraceId, Event or Service.")
		return
	}
	filter, err := xrayParseFilter(req.FilterExpression, xrayGroupExpression)
	if err != nil {
		xrayInvalid(w, "Invalid filter expression: %v", err)
		return
	}
	rate := 1.0
	if req.Sampling != nil && *req.Sampling {
		if req.SamplingStrategy == nil || req.SamplingStrategy.Value == nil {
			xrayInvalid(w, "Sampling requires a SamplingStrategy with a Value.")
			return
		}
		if req.SamplingStrategy.Name != "FixedRate" {
			xrayInvalid(w, "SamplingStrategy %s is not supported.", req.SamplingStrategy.Name)
			return
		}
		rate = *req.SamplingStrategy.Value
	}
	now := time.Now()
	xrayTraces.Prune(func(t xrayTrace) bool { return !xrayLive(t, now) })
	from, to := xrayFromEpoch(*req.StartTime), xrayFromEpoch(*req.EndTime)
	type match struct {
		at      time.Time
		id      string
		summary map[string]any
	}
	var matches []match
	processed := 0
	for _, t := range xrayTraces.List() {
		a := xrayAssemble(t)
		v := xrayView(a)
		if v.root == nil {
			continue
		}
		var at time.Time
		inRange := false
		switch rangeType {
		case "TraceId":
			at = xrayTraceTime(t.ID)
			inRange = !at.Before(from) && !at.After(to)
		case "Event":
			at = t.Updated
			inRange = !at.Before(from) && !at.After(to)
		case "Service":
			for _, s := range v.segments {
				end := xrayFromEpoch(s.end)
				if s.end != 0 && !end.Before(from) && !end.After(to) {
					inRange = true
					if end.After(at) {
						at = end
					}
				}
			}
		}
		if !inRange {
			continue
		}
		processed++
		if xraySampledOut(t.ID, rate) || !xrayEval(filter, xrayFilterContext{trace: v}) {
			continue
		}
		matches = append(matches, match{at: at, id: t.ID, summary: xraySummary(v, t.Revision)})
	}
	slices.SortFunc(matches, func(a, b match) int {
		if c := b.at.Compare(a.at); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})
	page, next, ok := xrayPage(w, matches, req.NextToken, xraySummaryPageSize)
	if !ok {
		return
	}
	summaries := make([]map[string]any, 0, len(page))
	approximate := *req.EndTime
	for _, m := range page {
		summaries = append(summaries, m.summary)
		approximate = min(approximate, xrayEpoch(m.at))
	}
	out := map[string]any{"TraceSummaries": summaries, "ApproximateTime": approximate, "TracesProcessedCount": processed}
	if next != "" {
		out["NextToken"] = next
	}
	xrayWriteJSON(w, out)
}
