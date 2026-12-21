package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"sort"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/fxamacker/cbor/v2"
)

// Every operation is served on awsJson1.0 (current AWS CLI), rpc-v2-cbor (the
// Go SDK) and the query protocol (older AWS CLI) over shared stores.

type CWCompositeAlarm struct {
	AlarmName               string                 `json:"AlarmName"`
	AlarmArn                string                 `json:"AlarmArn"`
	AlarmDescription        string                 `json:"AlarmDescription,omitempty"`
	AlarmRule               string                 `json:"AlarmRule"`
	ActionsEnabled          bool                   `json:"ActionsEnabled"`
	AlarmActions            []string               `json:"AlarmActions,omitempty"`
	OKActions               []string               `json:"OKActions,omitempty"`
	InsufficientDataActions []string               `json:"InsufficientDataActions,omitempty"`
	StateValue              string                 `json:"StateValue,omitempty"`
	StateReason             string                 `json:"StateReason,omitempty"`
	StateReasonData         string                 `json:"StateReasonData,omitempty"`
	UpdatedTimestamp        int64                  `json:"-"`
	Tags                    map[string]string      `json:"Tags,omitempty"`
	ActionConfiguration     *cwActionConfiguration `json:"ActionConfiguration,omitempty"`
	// The children's states at the last evaluation; the child transitions since
	// then; a SetAlarmState that holds until a child changes state; and an update
	// the next evaluation answers for.
	ChildStates      map[string]string   `json:"ChildStates,omitempty"`
	ChildTransitions []cwChildTransition `json:"ChildTransitions,omitempty"`
	Held             bool                `json:"Held,omitempty"`
	Updated          bool                `json:"Updated,omitempty"`
}

type cwChildTransition struct {
	Name  string    `json:"Name"`
	State string    `json:"State"`
	At    time.Time `json:"At"`
}

// Stored newest-last; describe orders by ScanBy.
type CWAlarmHistoryItem struct {
	AlarmName       string `json:"AlarmName"`
	AlarmType       string `json:"AlarmType"`
	Timestamp       int64  `json:"Timestamp"`
	HistoryItemType string `json:"HistoryItemType"`
	HistorySummary  string `json:"HistorySummary"`
	HistoryData     string `json:"HistoryData"`
}

var (
	cwCompositeAlarms sim.Store[CWCompositeAlarm]
	cwAlarmHistory    sim.Store[[]CWAlarmHistoryItem]
)

func cwRecordAlarmHistory(name, alarmType, itemType, summary, data string) {
	item := CWAlarmHistoryItem{
		AlarmName:       name,
		AlarmType:       alarmType,
		Timestamp:       time.Now().UTC().Unix(),
		HistoryItemType: itemType,
		HistorySummary:  summary,
		HistoryData:     data,
	}
	cwAlarmHistory.Upsert(name, func(h *[]CWAlarmHistoryItem) {
		*h = append(*h, item)
	})
}

func cwCompositeAlarmByArn(arn string) (CWCompositeAlarm, bool) {
	for _, a := range cwCompositeAlarms.List() {
		if a.AlarmArn == arn {
			return a, true
		}
	}
	return CWCompositeAlarm{}, false
}

// Unknown names are ignored, as in CloudWatch.
func cwSetAlarmActionsEnabled(names []string, enabled bool) {
	for _, n := range names {
		if cwAlarms.Update(n, func(a *CWAlarm) { a.ActionsEnabled = enabled }) {
			cwRecordAlarmHistory(n, "MetricAlarm", "ConfigurationUpdate", "Alarm action state updated", "")
			continue
		}
		if cwCompositeAlarms.Update(n, func(a *CWCompositeAlarm) { a.ActionsEnabled = enabled }) {
			cwRecordAlarmHistory(n, "CompositeAlarm", "ConfigurationUpdate", "Alarm action state updated", "")
		}
	}
}

// SetAlarmState invokes the new state's actions when the state changes. A
// metric alarm returns to its actual state at its next evaluation; a composite
// alarm holds the state until a child changes state or its configuration is
// updated.
func cwSetAlarmState(name, state, reason, reasonData string) bool {
	var prev string
	var before CWAlarm
	if cwAlarms.Update(name, func(a *CWAlarm) {
		prev, _ = cwAlarmEffectiveState(*a)
		before = *a
		a.ManualState = state
		a.ManualStateReason = reason
		a.StateValue = state
		a.StateReason = reason
		a.StateUpdatedTimestamp = time.Now().UTC().Unix()
	}) {
		cwRecordAlarmHistory(name, "MetricAlarm", "StateUpdate", fmt.Sprintf("Alarm updated from %s to %s", prev, state), reasonData)
		if prev != state {
			cwMetricAlarmTransition(before, prev, state, reason, time.Now()).run()
		}
		ecsRequestServiceReconcileForAlarm(name)
		appconfigAlarmTransition(name)
		return true
	}
	if cwSetLogAlarmState(name, state, reason, reasonData) {
		return true
	}
	var composite CWCompositeAlarm
	if cwCompositeAlarms.Update(name, func(a *CWCompositeAlarm) {
		composite = *a
		prev = a.StateValue
		if prev == "" {
			prev = "INSUFFICIENT_DATA"
		}
		now := time.Now().UTC()
		a.StateValue = state
		a.StateReason = reason
		a.StateReasonData = reasonData
		a.UpdatedTimestamp = now.Unix()
		a.Held, a.ChildTransitions = true, nil
	}) {
		cwRecordAlarmHistory(name, "CompositeAlarm", "StateUpdate", fmt.Sprintf("Alarm updated from %s to %s", prev, state), reasonData)
		if prev != state {
			cwCompositeAlarmTransition(composite, prev, state, reason, reasonData, nil, time.Now()).run()
		}
		return true
	}
	return false
}

// Supplied dimensions must match exactly.
func cwAlarmsForMetric(namespace, metricName string, dims []CWDimension) []CWAlarm {
	out := make([]CWAlarm, 0)
	for _, a := range cwAlarms.List() {
		if a.Namespace != namespace || a.MetricName != metricName {
			continue
		}
		if len(dims) > 0 && metricsKey("", "", a.Dimensions) != metricsKey("", "", dims) {
			continue
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AlarmName < out[j].AlarmName })
	return out
}

// TIMESTAMP_DESCENDING is the default.
func cwAlarmHistoryFor(name, itemType, scanBy string) []CWAlarmHistoryItem {
	var items []CWAlarmHistoryItem
	collect := func(h []CWAlarmHistoryItem) {
		for _, it := range h {
			if itemType != "" && it.HistoryItemType != itemType {
				continue
			}
			items = append(items, it)
		}
	}
	if name != "" {
		if h, ok := cwAlarmHistory.Get(name); ok {
			collect(h)
		}
	} else {
		for _, h := range cwAlarmHistory.List() {
			collect(h)
		}
	}
	desc := scanBy != "TimestampAscending"
	sort.Slice(items, func(i, j int) bool {
		if desc {
			return items[i].Timestamp > items[j].Timestamp
		}
		return items[i].Timestamp < items[j].Timestamp
	})
	return items
}

func registerCloudWatchAlarmOpsJSON(r *AWSRouter) {
	r.Register("GraniteServiceVersion20100801.EnableAlarmActions", handleCWJSONEnableAlarmActions)
	r.Register("GraniteServiceVersion20100801.DisableAlarmActions", handleCWJSONDisableAlarmActions)
	r.Register("GraniteServiceVersion20100801.SetAlarmState", handleCWJSONSetAlarmState)
	r.Register("GraniteServiceVersion20100801.DescribeAlarmHistory", handleCWJSONDescribeAlarmHistory)
	r.Register("GraniteServiceVersion20100801.DescribeAlarmsForMetric", handleCWJSONDescribeAlarmsForMetric)
	r.Register("GraniteServiceVersion20100801.PutCompositeAlarm", handleCWJSONPutCompositeAlarm)
}

func handleCWJSONEnableAlarmActions(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AlarmNames []string `json:"AlarmNames"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}
	cwSetAlarmActionsEnabled(req.AlarmNames, true)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleCWJSONDisableAlarmActions(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AlarmNames []string `json:"AlarmNames"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}
	cwSetAlarmActionsEnabled(req.AlarmNames, false)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleCWJSONSetAlarmState(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AlarmName       string `json:"AlarmName"`
		StateValue      string `json:"StateValue"`
		StateReason     string `json:"StateReason"`
		StateReasonData string `json:"StateReasonData"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}
	if req.AlarmName == "" || req.StateValue == "" || req.StateReason == "" {
		AWSError(w, "MissingParameter", "AlarmName, StateValue and StateReason are required.", http.StatusBadRequest)
		return
	}
	if !cwSetAlarmState(req.AlarmName, req.StateValue, req.StateReason, req.StateReasonData) {
		AWSErrorf(w, "ResourceNotFound", http.StatusBadRequest, "Alarm %s does not exist", req.AlarmName)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleCWJSONDescribeAlarmHistory(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AlarmName       string `json:"AlarmName"`
		HistoryItemType string `json:"HistoryItemType"`
		ScanBy          string `json:"ScanBy"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}
	items := cwAlarmHistoryFor(req.AlarmName, req.HistoryItemType, req.ScanBy)
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		out = append(out, map[string]any{
			"AlarmName":       it.AlarmName,
			"AlarmType":       it.AlarmType,
			"Timestamp":       float64(it.Timestamp),
			"HistoryItemType": it.HistoryItemType,
			"HistorySummary":  it.HistorySummary,
			"HistoryData":     it.HistoryData,
		})
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"AlarmHistoryItems": out})
}

func handleCWJSONDescribeAlarmsForMetric(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Namespace  string        `json:"Namespace"`
		MetricName string        `json:"MetricName"`
		Dimensions []CWDimension `json:"Dimensions"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}
	if req.Namespace == "" || req.MetricName == "" {
		AWSError(w, "MissingParameter", "Namespace and MetricName are required.", http.StatusBadRequest)
		return
	}
	now := time.Now().UTC()
	out := make([]map[string]any, 0)
	for _, a := range cwAlarmsForMetric(req.Namespace, req.MetricName, req.Dimensions) {
		out = append(out, cwJSONMetricAlarm(a, now))
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"MetricAlarms": out})
}

func handleCWJSONPutCompositeAlarm(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AlarmName               string                 `json:"AlarmName"`
		AlarmRule               string                 `json:"AlarmRule"`
		AlarmDescription        string                 `json:"AlarmDescription"`
		ActionsEnabled          *bool                  `json:"ActionsEnabled"`
		AlarmActions            []string               `json:"AlarmActions"`
		OKActions               []string               `json:"OKActions"`
		InsufficientDataActions []string               `json:"InsufficientDataActions"`
		Tags                    []cwTagKV              `json:"Tags"`
		ActionConfiguration     *cwActionConfiguration `json:"ActionConfiguration"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}
	if req.AlarmName == "" {
		AWSError(w, "MissingParameter", "The parameter AlarmName is required.", http.StatusBadRequest)
		return
	}
	if req.AlarmRule == "" {
		AWSError(w, "MissingParameter", "The parameter AlarmRule is required.", http.StatusBadRequest)
		return
	}
	if code, msg, ok := cwValidateActionConfiguration(req.ActionConfiguration); !ok {
		AWSError(w, code, msg, http.StatusBadRequest)
		return
	}
	if msg, ok := cwValidateAlarmRule(req.AlarmRule); !ok {
		AWSError(w, "ValidationError", msg, http.StatusBadRequest)
		return
	}
	cwPutCompositeAlarm(req.AlarmName, req.AlarmRule, req.AlarmDescription, req.ActionsEnabled,
		req.AlarmActions, req.OKActions, req.InsufficientDataActions, req.Tags, req.ActionConfiguration)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func cwJSONMetricAlarm(a CWAlarm, now time.Time) map[string]any {
	o := cwAlarmEffectiveOutcome(a)
	state, reason := o.state, o.reason
	configured, stateUpdated := cwAlarmTimes(a, now)
	dims := make([]map[string]string, 0, len(a.Dimensions))
	for _, d := range a.Dimensions {
		dims = append(dims, map[string]string{"Name": d.Name, "Value": d.Value})
	}
	entry := map[string]any{
		"AlarmName":                          a.AlarmName,
		"AlarmArn":                           a.AlarmArn,
		"AlarmDescription":                   a.AlarmDescription,
		"Dimensions":                         dims,
		"Period":                             a.Period,
		"EvaluationPeriods":                  a.EvaluationPeriods,
		"Threshold":                          cwJSONStat(a.Threshold),
		"ComparisonOperator":                 a.ComparisonOperator,
		"TreatMissingData":                   a.TreatMissingData,
		"ActionsEnabled":                     a.ActionsEnabled,
		"AlarmActions":                       a.AlarmActions,
		"OKActions":                          a.OKActions,
		"InsufficientDataActions":            a.InsufficientDataActions,
		"ActionConfiguration":                a.ActionConfiguration,
		"Metrics":                            a.Metrics,
		"StateValue":                         state,
		"StateReason":                        reason,
		"StateUpdatedTimestamp":              float64(stateUpdated.Unix()),
		"StateTransitionedTimestamp":         float64(stateUpdated.Unix()),
		"AlarmConfigurationUpdatedTimestamp": float64(configured.Unix()),
	}
	if a.Unit != "" {
		entry["Unit"] = a.Unit
	}
	if a.EvaluateLowSampleCountPercentile != "" {
		entry["EvaluateLowSampleCountPercentile"] = a.EvaluateLowSampleCountPercentile
	}
	if a.EvaluationWindow != nil {
		entry["EvaluationWindow"] = a.EvaluationWindow
	}
	if a.WarmUpConfiguration != nil {
		entry["WarmUpConfiguration"] = a.WarmUpConfiguration
	}
	if o.evaluationState != "" {
		entry["EvaluationState"] = o.evaluationState
	}
	if a.DatapointsToAlarm > 0 {
		entry["DatapointsToAlarm"] = a.DatapointsToAlarm
	}
	if a.ExtendedStatistic != "" {
		entry["ExtendedStatistic"] = a.ExtendedStatistic
	} else if a.Statistic != "" {
		entry["Statistic"] = a.Statistic
	}
	if a.ThresholdMetricId != "" {
		entry["ThresholdMetricId"] = a.ThresholdMetricId
	}
	if a.Namespace != "" {
		entry["Namespace"] = a.Namespace
		entry["MetricName"] = a.MetricName
	}
	return entry
}

func cwPutCompositeAlarm(name, rule, desc string, actionsEnabled *bool, alarmActions, okActions, idActions []string, tags []cwTagKV, ac *cwActionConfiguration) {
	enabled := true
	if actionsEnabled != nil {
		enabled = *actionsEnabled
	}
	existing, exists := cwCompositeAlarms.Get(name)
	ca := CWCompositeAlarm{
		AlarmName:               name,
		AlarmArn:                cwAlarmArn(name),
		AlarmRule:               rule,
		AlarmDescription:        desc,
		ActionsEnabled:          enabled,
		AlarmActions:            alarmActions,
		OKActions:               okActions,
		InsufficientDataActions: idActions,
		ActionConfiguration:     ac,
		UpdatedTimestamp:        time.Now().UTC().Unix(),
	}
	if exists {
		ca.StateValue = existing.StateValue
		ca.StateReason = existing.StateReason
		ca.StateReasonData = existing.StateReasonData
		ca.UpdatedTimestamp = existing.UpdatedTimestamp
		ca.ChildStates = existing.ChildStates
		ca.Updated = true
	}
	if len(tags) > 0 {
		ca.Tags = map[string]string{}
		for _, t := range tags {
			ca.Tags[t.Key] = t.Value
		}
	} else if exists {
		ca.Tags = existing.Tags
	}
	cwCompositeAlarms.Put(name, ca)
	cwRecordAlarmHistory(name, "CompositeAlarm", "ConfigurationUpdate", "Composite alarm updated", "")
	now := time.Now().UTC()
	operation, previous := "create", map[string]any(nil)
	if exists {
		operation, previous = "update", cwCompositeAlarmConfigurationDetail(existing, now)
	}
	cwPutAlarmConfigurationChangeEvent(name, ca.AlarmArn, operation,
		cwAlarmEventState{Value: cwStateOrInsufficient(ca.StateValue), Timestamp: cwAlarmEventUnixTime(ca.UpdatedTimestamp, now)},
		cwCompositeAlarmConfigurationDetail(ca, now), previous)
}

// A SetAlarmState shows until the evaluator's next pass. Otherwise a read
// derives the state through the same cwAlarmOutcomeAt the evaluator uses;
// only the evaluator records it, since the recorded state exists to detect
// transitions for dispatch.
func cwAlarmEffectiveState(a CWAlarm) (state, reason string) {
	o := cwAlarmEffectiveOutcome(a)
	return o.state, o.reason
}

func cwAlarmEffectiveOutcome(a CWAlarm) cwAlarmOutcome {
	if a.ManualState != "" {
		return cwAlarmOutcome{state: a.ManualState, reason: a.ManualStateReason}
	}
	return cwAlarmOutcomeAt(a, time.Now())
}

func registerCloudWatchAlarmOpsCBOR(srv *sim.Server) {
	cwCBOR(srv, "EnableAlarmActions", handleCWCBOREnableAlarmActions)
	cwCBOR(srv, "DisableAlarmActions", handleCWCBORDisableAlarmActions)
	cwCBOR(srv, "SetAlarmState", handleCWCBORSetAlarmState)
	cwCBOR(srv, "DescribeAlarmHistory", handleCWCBORDescribeAlarmHistory)
	cwCBOR(srv, "DescribeAlarmsForMetric", handleCWCBORDescribeAlarmsForMetric)
	cwCBOR(srv, "PutCompositeAlarm", handleCWCBORPutCompositeAlarm)
}

// Mount under GraniteServiceVersion20100801 with CloudTrail recording.
func cwCBOR(srv *sim.Server, op string, h http.HandlerFunc) {
	cwCBORRecordRoute(srv, op)
	srv.HandleFunc("POST /service/GraniteServiceVersion20100801/operation/"+op,
		cloudTrailRecordedREST(op, "monitoring.amazonaws.com", nil, cloudWatchCBORAuthorized(op, h)))
}

// RPCv2-CBOR routes by path, so the operation name comes from the route.
func cloudWatchCBORAuthorized(op string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
			_ = r.Body.Close()
			r.Body = io.NopCloser(bytes.NewReader(body))
		}

		// Unsigned in-process requests pass through; signed SDK and CLI requests are
		// authenticated and authorized as on the query-protocol route.
		if iamAccessKeyIDFromRequest(r) != "" {
			if _, serr := sigv4Verify(r, body); serr != nil {
				jsonCode, _ := sigv4ErrorCodes(serr.kind)
				cwWriteCBORError(w, jsonCode, serr.message, http.StatusForbidden)
				return
			}
			for _, target := range cloudWatchCBORTargets(r, op) {
				denial, allowed, registered := iamAuthorizeDenial(r, target.action, target.resource, target.context)
				if registered && !allowed {
					cwWriteCBORError(w, "AccessDenied", denial.message(), http.StatusForbidden)
					return
				}
			}
		}
		h(w, r)
	}
}

// cloudwatch:TagResource is also required when a create carries tags.
func cloudWatchCBORTargets(r *http.Request, op string) []iamAuthorizationTarget {
	region := iamRequestedRegion(r)
	if region == "" {
		region = awsRegion()
	}
	resources := iamDerivedResourceARNs(r, "cloudwatch", op, region, awsAccountID())
	if len(resources) == 0 {
		resources = []string{"*"}
	}
	targets := make([]iamAuthorizationTarget, 0, len(resources))
	for _, resource := range resources {
		targets = append(targets, iamAuthorizationTarget{action: "cloudwatch:" + op, resource: resource})
	}
	targets = append(targets, iamTagOnCreateTargets(r, "cloudwatch", op, resources)...)
	return append(targets, iamCloudWatchTagsPropagationTargets(r, op, resources)...)
}

func cwReadCBOR(w http.ResponseWriter, r *http.Request, v any) bool {
	raw, err := cwReadBody(r)
	if err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid request body", http.StatusBadRequest)
		return false
	}
	if err := cbor.Unmarshal(raw, v); err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid CBOR request", http.StatusBadRequest)
		return false
	}
	return true
}

func handleCWCBOREnableAlarmActions(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AlarmNames []string `cbor:"AlarmNames"`
	}
	if !cwReadCBOR(w, r, &req) {
		return
	}
	cwSetAlarmActionsEnabled(req.AlarmNames, true)
	cwWriteCBOR(w, map[string]any{})
}

func handleCWCBORDisableAlarmActions(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AlarmNames []string `cbor:"AlarmNames"`
	}
	if !cwReadCBOR(w, r, &req) {
		return
	}
	cwSetAlarmActionsEnabled(req.AlarmNames, false)
	cwWriteCBOR(w, map[string]any{})
}

func handleCWCBORSetAlarmState(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AlarmName       string `cbor:"AlarmName"`
		StateValue      string `cbor:"StateValue"`
		StateReason     string `cbor:"StateReason"`
		StateReasonData string `cbor:"StateReasonData"`
	}
	if !cwReadCBOR(w, r, &req) {
		return
	}
	if req.AlarmName == "" || req.StateValue == "" || req.StateReason == "" {
		cwWriteCBORError(w, "MissingParameter", "AlarmName, StateValue and StateReason are required.", http.StatusBadRequest)
		return
	}
	if !cwSetAlarmState(req.AlarmName, req.StateValue, req.StateReason, req.StateReasonData) {
		cwWriteCBORErrorf(w, "ResourceNotFound", http.StatusBadRequest, "Alarm %s does not exist", req.AlarmName)
		return
	}
	cwWriteCBOR(w, map[string]any{})
}

type cborAlarmHistoryItem struct {
	AlarmName       string    `cbor:"AlarmName"`
	AlarmType       string    `cbor:"AlarmType"`
	Timestamp       time.Time `cbor:"Timestamp"`
	HistoryItemType string    `cbor:"HistoryItemType"`
	HistorySummary  string    `cbor:"HistorySummary"`
	HistoryData     string    `cbor:"HistoryData"`
}

func handleCWCBORDescribeAlarmHistory(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AlarmName       string `cbor:"AlarmName"`
		HistoryItemType string `cbor:"HistoryItemType"`
		ScanBy          string `cbor:"ScanBy"`
	}
	if !cwReadCBOR(w, r, &req) {
		return
	}
	items := cwAlarmHistoryFor(req.AlarmName, req.HistoryItemType, req.ScanBy)
	out := make([]cborAlarmHistoryItem, 0, len(items))
	for _, it := range items {
		out = append(out, cborAlarmHistoryItem{
			AlarmName:       it.AlarmName,
			AlarmType:       it.AlarmType,
			Timestamp:       time.Unix(it.Timestamp, 0).UTC(),
			HistoryItemType: it.HistoryItemType,
			HistorySummary:  it.HistorySummary,
			HistoryData:     it.HistoryData,
		})
	}
	cwWriteCBOR(w, map[string]any{"AlarmHistoryItems": out})
}

func handleCWCBORDescribeAlarmsForMetric(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Namespace  string        `cbor:"Namespace"`
		MetricName string        `cbor:"MetricName"`
		Dimensions []CWDimension `cbor:"Dimensions"`
	}
	if !cwReadCBOR(w, r, &req) {
		return
	}
	if req.Namespace == "" || req.MetricName == "" {
		cwWriteCBORError(w, "MissingParameter", "Namespace and MetricName are required.", http.StatusBadRequest)
		return
	}
	now := time.Now().UTC()
	alarms := make([]cborMetricAlarm, 0)
	for _, a := range cwAlarmsForMetric(req.Namespace, req.MetricName, req.Dimensions) {
		alarms = append(alarms, cborMetricAlarmOf(a, cwAlarmEffectiveOutcome(a), now))
	}
	cwWriteCBOR(w, map[string]any{"MetricAlarms": alarms})
}

func handleCWCBORPutCompositeAlarm(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AlarmName               string                 `cbor:"AlarmName"`
		AlarmRule               string                 `cbor:"AlarmRule"`
		AlarmDescription        string                 `cbor:"AlarmDescription"`
		ActionsEnabled          *bool                  `cbor:"ActionsEnabled"`
		AlarmActions            []string               `cbor:"AlarmActions"`
		OKActions               []string               `cbor:"OKActions"`
		InsufficientDataActions []string               `cbor:"InsufficientDataActions"`
		Tags                    []cwTagKV              `cbor:"Tags"`
		ActionConfiguration     *cwActionConfiguration `cbor:"ActionConfiguration"`
	}
	if !cwReadCBOR(w, r, &req) {
		return
	}
	if req.AlarmName == "" {
		cwWriteCBORError(w, "MissingParameter", "The parameter AlarmName is required.", http.StatusBadRequest)
		return
	}
	if req.AlarmRule == "" {
		cwWriteCBORError(w, "MissingParameter", "The parameter AlarmRule is required.", http.StatusBadRequest)
		return
	}
	if code, msg, ok := cwValidateActionConfiguration(req.ActionConfiguration); !ok {
		cwWriteCBORError(w, code, msg, http.StatusBadRequest)
		return
	}
	if msg, ok := cwValidateAlarmRule(req.AlarmRule); !ok {
		cwWriteCBORError(w, "ValidationError", msg, http.StatusBadRequest)
		return
	}
	cwPutCompositeAlarm(req.AlarmName, req.AlarmRule, req.AlarmDescription, req.ActionsEnabled,
		req.AlarmActions, req.OKActions, req.InsufficientDataActions, req.Tags, req.ActionConfiguration)
	cwWriteCBOR(w, map[string]any{})
}

func registerCloudWatchAlarmOpsQuery(r *AWSQueryRouter) {
	r.Register("EnableAlarmActions", handleCWQueryEnableAlarmActions)
	r.Register("DisableAlarmActions", handleCWQueryDisableAlarmActions)
	r.Register("SetAlarmState", handleCWQuerySetAlarmState)
	r.Register("DescribeAlarmHistory", handleCWQueryDescribeAlarmHistory)
	r.Register("DescribeAlarmsForMetric", handleCWQueryDescribeAlarmsForMetric)
	r.Register("PutCompositeAlarm", handleCWQueryPutCompositeAlarm)
}

func handleCWQueryEnableAlarmActions(w http.ResponseWriter, r *http.Request) {
	cwSetAlarmActionsEnabled(cwQueryStringList(r, "AlarmNames"), true)
	cwQueryEmptyResponse(w, "EnableAlarmActions")
}

func handleCWQueryDisableAlarmActions(w http.ResponseWriter, r *http.Request) {
	cwSetAlarmActionsEnabled(cwQueryStringList(r, "AlarmNames"), false)
	cwQueryEmptyResponse(w, "DisableAlarmActions")
}

func handleCWQuerySetAlarmState(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("AlarmName")
	state := r.FormValue("StateValue")
	reason := r.FormValue("StateReason")
	if name == "" || state == "" || reason == "" {
		cwQueryError(w, "MissingParameter", "AlarmName, StateValue and StateReason are required.")
		return
	}
	if !cwSetAlarmState(name, state, reason, r.FormValue("StateReasonData")) {
		cwQueryError(w, "ResourceNotFound", "Alarm "+name+" does not exist")
		return
	}
	cwQueryEmptyResponse(w, "SetAlarmState")
}

func handleCWQueryDescribeAlarmHistory(w http.ResponseWriter, r *http.Request) {
	items := cwAlarmHistoryFor(r.FormValue("AlarmName"), r.FormValue("HistoryItemType"), r.FormValue("ScanBy"))
	var members []byte
	for _, it := range items {
		members = append(members, []byte("<member>")...)
		members = cwQueryAppendf(members, "<AlarmName>%s</AlarmName><AlarmType>%s</AlarmType>", xmlEscape(it.AlarmName), xmlEscape(it.AlarmType))
		members = cwQueryAppendf(members, "<Timestamp>%s</Timestamp>", time.Unix(it.Timestamp, 0).UTC().Format(time.RFC3339))
		members = cwQueryAppendf(members, "<HistoryItemType>%s</HistoryItemType><HistorySummary>%s</HistorySummary>",
			xmlEscape(it.HistoryItemType), xmlEscape(it.HistorySummary))
		if it.HistoryData != "" {
			members = cwQueryAppendf(members, "<HistoryData>%s</HistoryData>", xmlEscape(it.HistoryData))
		}
		members = append(members, []byte("</member>")...)
	}
	cwQueryResult(w, "DescribeAlarmHistory", "<AlarmHistoryItems>"+string(members)+"</AlarmHistoryItems>")
}

func handleCWQueryDescribeAlarmsForMetric(w http.ResponseWriter, r *http.Request) {
	ns := r.FormValue("Namespace")
	mn := r.FormValue("MetricName")
	if ns == "" || mn == "" {
		cwQueryError(w, "MissingParameter", "Namespace and MetricName are required.")
		return
	}
	now := time.Now().UTC()
	members := cwQueryMetricAlarmsXML(cwAlarmsForMetric(ns, mn, cwQueryDimensions(r, "Dimensions")), now)
	cwQueryResult(w, "DescribeAlarmsForMetric", "<MetricAlarms>"+members+"</MetricAlarms>")
}

func handleCWQueryPutCompositeAlarm(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("AlarmName")
	rule := r.FormValue("AlarmRule")
	if name == "" {
		cwQueryError(w, "MissingParameter", "The parameter AlarmName is required.")
		return
	}
	if rule == "" {
		cwQueryError(w, "MissingParameter", "The parameter AlarmRule is required.")
		return
	}
	var enabled *bool
	if v := r.FormValue("ActionsEnabled"); v != "" {
		b := v == "true"
		enabled = &b
	}
	actionConfiguration, invalid := cwQueryActionConfiguration(r)
	if invalid != "" {
		cwQueryError(w, "InvalidParameterValue", invalid)
		return
	}
	if code, msg, ok := cwValidateActionConfiguration(actionConfiguration); !ok {
		cwQueryError(w, code, msg)
		return
	}
	if msg, ok := cwValidateAlarmRule(rule); !ok {
		cwQueryError(w, "ValidationError", msg)
		return
	}
	cwPutCompositeAlarm(name, rule, r.FormValue("AlarmDescription"), enabled,
		cwQueryStringList(r, "AlarmActions"), cwQueryStringList(r, "OKActions"),
		cwQueryStringList(r, "InsufficientDataActions"), cwQueryTags(r), actionConfiguration)
	cwQueryEmptyResponse(w, "PutCompositeAlarm")
}
