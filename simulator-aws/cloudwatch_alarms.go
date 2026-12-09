package main

import (
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/fxamacker/cbor/v2"
)

// The Go SDK and Terraform provider use rpc-v2-cbor, the AWS CLI awsJson1.0 or
// the query protocol depending on its botocore version. All three share the
// cwAlarms store and the evaluator.

// A describe evaluates the state against live metric data, as CloudWatch
// continuously re-evaluates.
type CWAlarm struct {
	AlarmName               string                 `json:"AlarmName" cbor:"AlarmName"`
	AlarmArn                string                 `json:"AlarmArn" cbor:"AlarmArn"`
	AlarmDescription        string                 `json:"AlarmDescription,omitempty" cbor:"AlarmDescription,omitempty"`
	Namespace               string                 `json:"Namespace,omitempty" cbor:"Namespace,omitempty"`
	MetricName              string                 `json:"MetricName,omitempty" cbor:"MetricName,omitempty"`
	Dimensions              []CWDimension          `json:"Dimensions,omitempty" cbor:"Dimensions,omitempty"`
	Statistic               string                 `json:"Statistic,omitempty" cbor:"Statistic,omitempty"`
	ExtendedStatistic       string                 `json:"ExtendedStatistic,omitempty" cbor:"ExtendedStatistic,omitempty"`
	Period                  int32                  `json:"Period" cbor:"Period"`
	EvaluationPeriods       int32                  `json:"EvaluationPeriods" cbor:"EvaluationPeriods"`
	DatapointsToAlarm       int32                  `json:"DatapointsToAlarm,omitempty" cbor:"DatapointsToAlarm,omitempty"`
	Threshold               float64                `json:"Threshold" cbor:"Threshold"`
	ComparisonOperator      string                 `json:"ComparisonOperator" cbor:"ComparisonOperator"`
	TreatMissingData        string                 `json:"TreatMissingData,omitempty" cbor:"TreatMissingData,omitempty"`
	Unit                    string                 `json:"Unit,omitempty" cbor:"Unit,omitempty"`
	Metrics                 []CWMetricDataQuery    `json:"Metrics,omitempty" cbor:"Metrics,omitempty"`
	ThresholdMetricId       string                 `json:"ThresholdMetricId,omitempty" cbor:"ThresholdMetricId,omitempty"`
	ActionsEnabled          bool                   `json:"ActionsEnabled" cbor:"ActionsEnabled"`
	AlarmActions            []string               `json:"AlarmActions,omitempty" cbor:"AlarmActions,omitempty"`
	OKActions               []string               `json:"OKActions,omitempty" cbor:"OKActions,omitempty"`
	InsufficientDataActions []string               `json:"InsufficientDataActions,omitempty" cbor:"InsufficientDataActions,omitempty"`
	Tags                    map[string]string      `json:"Tags,omitempty" cbor:"Tags,omitempty"`
	ActionConfiguration     *cwActionConfiguration `json:"ActionConfiguration,omitempty" cbor:"ActionConfiguration,omitempty"`

	EvaluateLowSampleCountPercentile string                 `json:"EvaluateLowSampleCountPercentile,omitempty" cbor:"EvaluateLowSampleCountPercentile,omitempty"`
	EvaluationWindow                 *cwEvaluationWindow    `json:"EvaluationWindow,omitempty" cbor:"EvaluationWindow,omitempty"`
	WarmUpConfiguration              *cwWarmUpConfiguration `json:"WarmUpConfiguration,omitempty" cbor:"WarmUpConfiguration,omitempty"`
	// CreatedTimestamp starts the warm-up, which runs once, from creation.
	CreatedTimestamp              int64 `json:"CreatedTimestamp,omitempty" cbor:"CreatedTimestamp,omitempty"`
	ConfigurationUpdatedTimestamp int64 `json:"ConfigurationUpdatedTimestamp,omitempty" cbor:"ConfigurationUpdatedTimestamp,omitempty"`
	WarmUpEnded                   bool  `json:"WarmUpEnded,omitempty" cbor:"WarmUpEnded,omitempty"`
	// A SetAlarmState, until the evaluator's next pass clears it.
	ManualState       string `json:"-" cbor:"-"`
	ManualStateReason string `json:"-" cbor:"-"`
	// The last state the evaluator dispatched actions for, kept so it detects
	// transitions across ticks.
	StateValue            string `json:"StateValue,omitempty" cbor:"StateValue,omitempty"`
	StateReason           string `json:"StateReason,omitempty" cbor:"StateReason,omitempty"`
	StateUpdatedTimestamp int64  `json:"StateUpdatedTimestamp,omitempty" cbor:"StateUpdatedTimestamp,omitempty"`
}

func cwAlarmByArn(arn string) (CWAlarm, bool) {
	for _, a := range cwAlarms.List() {
		if a.AlarmArn == arn {
			return a, true
		}
	}
	return CWAlarm{}, false
}

type cwTagKV struct {
	Key   string `json:"Key" cbor:"Key"`
	Value string `json:"Value" cbor:"Value"`
}

// PutMetricAlarm sets tags only on creation; a request without tags keeps the
// existing ones.
func cwResolveAlarmTags(reqTags []cwTagKV, alarmName string) map[string]string {
	if len(reqTags) > 0 {
		m := make(map[string]string, len(reqTags))
		for _, t := range reqTags {
			m[t.Key] = t.Value
		}
		return m
	}
	if existing, ok := cwAlarms.Get(alarmName); ok {
		return existing.Tags
	}
	return nil
}

var cwAlarms sim.Store[CWAlarm]

func cwAlarmArn(name string) string {
	return awsRegionalARN("cloudwatch", fmt.Sprintf("alarm:%s", name))
}

func cwAlarmBreaches(v, threshold float64, op string) bool {
	switch op {
	case "GreaterThanThreshold":
		return v > threshold
	case "GreaterThanOrEqualToThreshold":
		return v >= threshold
	case "LessThanThreshold":
		return v < threshold
	case "LessThanOrEqualToThreshold":
		return v <= threshold
	default:
		return false
	}
}

// cwEvaluateAlarmStateAt evaluates "M out of N" over the alarm's evaluation
// range, filling missing periods as TreatMissingData says
// (cloudwatch-alarms-and-missing-data).
func cwEvaluateAlarmStateAt(a CWAlarm, at time.Time) (state, reason string) {
	o := cwAlarmOutcomeAt(a, at)
	return o.state, o.reason
}

func cwAlarmOutcomeAt(a CWAlarm, at time.Time) cwAlarmOutcome {
	if len(a.Metrics) > 0 {
		return cwMetricsAlarmOutcomeAt(a, at)
	}
	period := int64(a.Period)
	if period <= 0 {
		period = 60
	}
	n := int(max(a.EvaluationPeriods, 1))
	count := cwEvaluationRange(n)
	var starts, ends []int64
	if loc, ok := a.wallClock(); ok {
		starts, ends = cwWallClockSlots(at, loc, period, count)
	} else {
		now := at.UTC().Unix()
		aligned := now / period * period
		for i := range count {
			start := aligned - int64(i)*period
			starts, ends = append(starts, start), append(ends, min(start+period, now+1))
		}
	}
	data, _ := cwMetrics.Get(metricsKey(a.Namespace, a.MetricName, a.Dimensions))
	periods, earliest, any := cwSlotPeriods(data, starts, ends, at)
	stat := cwAlarmStatistic(a)
	slots := make([]cwSlot, count)
	samples := 0.0
	for i, p := range periods {
		if p == nil {
			continue
		}
		if i < n {
			samples += p.Count()
		}
		if v, ok := stat.of(p); ok {
			slots[i] = cwSlot{present: true, breaches: cwAlarmBreaches(v, a.Threshold, a.ComparisonOperator)}
		}
	}
	windowFull := any && slots[0].present && earliest <= at.Unix()-int64(n)*period
	if cwWarmingUp(a, at, windowFull) {
		return cwWarmUpOutcome()
	}
	if cwLowSampleCount(a, samples) {
		return cwAlarmOutcome{state: cwStateOrInsufficient(a.StateValue), reason: a.StateReason, warmUpOver: true}
	}
	state, reason := cwAlarmDecision(a, slots, fmt.Sprintf("the threshold (%g)", a.Threshold))
	return cwAlarmOutcome{state: state, reason: reason, warmUpOver: true}
}

// cwAlarmStatistic is the statistic an alarm watches: its ExtendedStatistic
// when it has one, otherwise its Statistic.
func cwAlarmStatistic(a CWAlarm) cwStatistic {
	name := a.ExtendedStatistic
	if name == "" {
		name = a.Statistic
	}
	stat, ok := cwParseStatistic(name)
	if !ok {
		log.Printf("cloudwatch: alarm %s watches %q, which is not a statistic", a.AlarmName, name)
	}
	return stat
}

// cwAlarmPeriods computes the alarm's statistic over each period in [start,
// end); a period whose statistic has no value is missing data.
func cwAlarmPeriods(a CWAlarm, data []CWMetricDatum, start, end, period int64, now time.Time) map[int64]float64 {
	stat := cwAlarmStatistic(a)
	out := map[int64]float64{}
	for k, p := range cwPeriods(data, start, end, period, now) {
		if v, ok := stat.of(p); ok {
			out[k] = v
		}
	}
	return out
}

func cwListAlarms(names []string) []CWAlarm {
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	out := make([]CWAlarm, 0)
	for _, a := range cwAlarms.List() {
		if len(want) > 0 && !want[a.AlarmName] {
			continue
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AlarmName < out[j].AlarmName })
	return out
}

func registerCloudWatchAlarmsJSON(r *AWSRouter) {
	r.Register("GraniteServiceVersion20100801.PutMetricAlarm", handleCWJSONPutMetricAlarm)
	r.Register("GraniteServiceVersion20100801.DescribeAlarms", handleCWJSONDescribeAlarms)
	r.Register("GraniteServiceVersion20100801.DeleteAlarms", handleCWJSONDeleteAlarms)
}

type cwPutMetricAlarmInput struct {
	AlarmName               string                 `json:"AlarmName" cbor:"AlarmName"`
	AlarmDescription        string                 `json:"AlarmDescription" cbor:"AlarmDescription"`
	Namespace               string                 `json:"Namespace" cbor:"Namespace"`
	MetricName              string                 `json:"MetricName" cbor:"MetricName"`
	Dimensions              []CWDimension          `json:"Dimensions" cbor:"Dimensions"`
	Statistic               string                 `json:"Statistic" cbor:"Statistic"`
	ExtendedStatistic       string                 `json:"ExtendedStatistic" cbor:"ExtendedStatistic"`
	Period                  int32                  `json:"Period" cbor:"Period"`
	EvaluationPeriods       int32                  `json:"EvaluationPeriods" cbor:"EvaluationPeriods"`
	DatapointsToAlarm       int32                  `json:"DatapointsToAlarm" cbor:"DatapointsToAlarm"`
	Threshold               float64                `json:"Threshold" cbor:"Threshold"`
	ComparisonOperator      string                 `json:"ComparisonOperator" cbor:"ComparisonOperator"`
	TreatMissingData        string                 `json:"TreatMissingData" cbor:"TreatMissingData"`
	Unit                    string                 `json:"Unit" cbor:"Unit"`
	ActionsEnabled          *bool                  `json:"ActionsEnabled" cbor:"ActionsEnabled"`
	AlarmActions            []string               `json:"AlarmActions" cbor:"AlarmActions"`
	OKActions               []string               `json:"OKActions" cbor:"OKActions"`
	InsufficientDataActions []string               `json:"InsufficientDataActions" cbor:"InsufficientDataActions"`
	Tags                    []cwTagKV              `json:"Tags" cbor:"Tags"`
	ActionConfiguration     *cwActionConfiguration `json:"ActionConfiguration" cbor:"ActionConfiguration"`
	Metrics                 []CWMetricDataQuery    `json:"Metrics" cbor:"Metrics"`
	ThresholdMetricId       string                 `json:"ThresholdMetricId" cbor:"ThresholdMetricId"`

	EvaluateLowSampleCountPercentile string                 `json:"EvaluateLowSampleCountPercentile" cbor:"EvaluateLowSampleCountPercentile"`
	EvaluationWindow                 *cwEvaluationWindow    `json:"EvaluationWindow" cbor:"EvaluationWindow"`
	WarmUpConfiguration              *cwWarmUpConfiguration `json:"WarmUpConfiguration" cbor:"WarmUpConfiguration"`
}

// cwPutMetricAlarm validates and stores an alarm, answering the refusal's code and message, or "" when it stored it.
func cwPutMetricAlarm(req cwPutMetricAlarmInput) (string, string) {
	if req.AlarmName == "" {
		return "MissingParameter", "The parameter AlarmName is required."
	}
	if req.ComparisonOperator == "" {
		return "MissingParameter", "The parameter ComparisonOperator is required."
	}
	if code, msg, ok := cwValidateMetricAlarm(req.MetricName, req.Period, req.EvaluationPeriods, req.Statistic, req.ExtendedStatistic); !ok {
		return code, msg
	}
	if code, msg, ok := cwValidateAlarmMetrics(req.Metrics, req.ThresholdMetricId, req.ComparisonOperator, req.MetricName); !ok {
		return code, msg
	}
	if code, msg, ok := cwValidateActionConfiguration(req.ActionConfiguration); !ok {
		return code, msg
	}
	if code, msg, ok := cwValidateEvaluationSettings(req.EvaluateLowSampleCountPercentile, req.EvaluationWindow, req.WarmUpConfiguration, cwAlarmMetricPeriods(req.Period, req.Metrics)); !ok {
		return code, msg
	}
	actionsEnabled := true
	if req.ActionsEnabled != nil {
		actionsEnabled = *req.ActionsEnabled
	}
	cwStoreMetricAlarm(CWAlarm{
		EvaluateLowSampleCountPercentile: req.EvaluateLowSampleCountPercentile,
		EvaluationWindow:                 req.EvaluationWindow,
		WarmUpConfiguration:              req.WarmUpConfiguration,
		AlarmName:                        req.AlarmName,
		AlarmArn:                         cwAlarmArn(req.AlarmName),
		AlarmDescription:                 req.AlarmDescription,
		Namespace:                        req.Namespace,
		MetricName:                       req.MetricName,
		Dimensions:                       req.Dimensions,
		Statistic:                        req.Statistic,
		ExtendedStatistic:                req.ExtendedStatistic,
		Period:                           req.Period,
		EvaluationPeriods:                req.EvaluationPeriods,
		DatapointsToAlarm:                req.DatapointsToAlarm,
		Threshold:                        req.Threshold,
		ComparisonOperator:               req.ComparisonOperator,
		TreatMissingData:                 req.TreatMissingData,
		Unit:                             req.Unit,
		ActionsEnabled:                   actionsEnabled,
		AlarmActions:                     req.AlarmActions,
		OKActions:                        req.OKActions,
		InsufficientDataActions:          req.InsufficientDataActions,
		Tags:                             cwResolveAlarmTags(req.Tags, req.AlarmName),
		ActionConfiguration:              req.ActionConfiguration,
		Metrics:                          req.Metrics,
		ThresholdMetricId:                req.ThresholdMetricId,
	})
	return "", ""
}

func handleCWJSONPutMetricAlarm(w http.ResponseWriter, r *http.Request) {
	var req cwPutMetricAlarmInput
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}
	if code, msg := cwPutMetricAlarm(req); code != "" {
		AWSError(w, code, msg, http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleCWJSONDescribeAlarms(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AlarmNames []string `json:"AlarmNames"`
		StateValue string   `json:"StateValue"`
		AlarmTypes []string `json:"AlarmTypes"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}
	now := time.Now().UTC()
	resp := map[string]any{}
	if cwWantAlarmType(req.AlarmTypes, "MetricAlarm") {
		out := make([]map[string]any, 0)
		for _, a := range cwListAlarms(req.AlarmNames) {
			if req.StateValue != "" {
				state, _ := cwAlarmEffectiveState(a)
				if req.StateValue != state {
					continue
				}
			}
			out = append(out, cwJSONMetricAlarm(a, now))
		}
		resp["MetricAlarms"] = out
	}
	if cwWantAlarmType(req.AlarmTypes, "CompositeAlarm") {
		comps := make([]map[string]any, 0)
		for _, ca := range cwListCompositeAlarms(req.AlarmNames, req.StateValue) {
			comps = append(comps, cwJSONCompositeAlarm(ca, now))
		}
		resp["CompositeAlarms"] = comps
	}
	if cwWantAlarmType(req.AlarmTypes, "LogAlarm") {
		logs := make([]map[string]any, 0)
		for _, la := range cwListLogAlarms(req.AlarmNames) {
			view := cwJSONLogAlarm(la, now)
			if req.StateValue != "" && view["StateValue"] != req.StateValue {
				continue
			}
			logs = append(logs, view)
		}
		resp["LogAlarms"] = logs
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

func cwJSONCompositeAlarm(ca CWCompositeAlarm, now time.Time) map[string]any {
	state := ca.StateValue
	if state == "" {
		state = "INSUFFICIENT_DATA"
	}
	return map[string]any{
		"AlarmName":               ca.AlarmName,
		"AlarmArn":                ca.AlarmArn,
		"AlarmDescription":        ca.AlarmDescription,
		"AlarmRule":               ca.AlarmRule,
		"ActionsEnabled":          ca.ActionsEnabled,
		"AlarmActions":            ca.AlarmActions,
		"OKActions":               ca.OKActions,
		"InsufficientDataActions": ca.InsufficientDataActions,
		"ActionConfiguration":     ca.ActionConfiguration,
		"StateValue":              state,
		"StateReason":             ca.StateReason,
		"StateReasonData":         ca.StateReasonData,
		"StateUpdatedTimestamp":   float64(cwCompositeStateUpdated(ca, now).Unix()),
	}
}

// When the composite alarm's state last changed: at creation until its first
// evaluation.
func cwCompositeStateUpdated(ca CWCompositeAlarm, now time.Time) time.Time {
	if ca.UpdatedTimestamp > 0 {
		return time.Unix(ca.UpdatedTimestamp, 0).UTC()
	}
	return now
}

func handleCWJSONDeleteAlarms(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AlarmNames []string `json:"AlarmNames"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValue", "invalid request body", http.StatusBadRequest)
		return
	}
	if msg, ok := cwValidateDeleteAlarms(req.AlarmNames); !ok {
		AWSError(w, "ValidationError", msg, http.StatusBadRequest)
		return
	}
	if missing, ok := cwDeleteAlarms(req.AlarmNames); !ok {
		AWSErrorf(w, "ResourceNotFound", http.StatusBadRequest, "Alarm %s does not exist", missing)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func registerCloudWatchAlarmsCBOR(srv *sim.Server) {
	cwCBOR(srv, "PutMetricAlarm", handleCWCBORPutMetricAlarm)
	cwCBOR(srv, "DescribeAlarms", handleCWCBORDescribeAlarms)
	cwCBOR(srv, "DeleteAlarms", handleCWCBORDeleteAlarms)
	cwCBOR(srv, "ListTagsForResource", handleCWCBORListTagsForResource)
	cwCBOR(srv, "TagResource", handleCWCBORTagResource)
	cwCBOR(srv, "UntagResource", handleCWCBORUntagResource)
}

func cwWriteCBOR(w http.ResponseWriter, v any) {
	data, err := cwEncMode.Marshal(v)
	if err != nil {
		AWSError(w, "InternalFailure", "Failed to encode response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/cbor")
	w.Header().Set("Smithy-Protocol", "rpc-v2-cbor")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// The Go SDK rejects a cbor response without `Smithy-Protocol: rpc-v2-cbor`
// and reads the code from `__type` and the message from `message`.
func cwWriteCBORError(w http.ResponseWriter, code, message string, status int) {
	awsCBORWriteError(w, "cloudwatch", code, message, status)
}

func cwWriteCBORErrorf(w http.ResponseWriter, code string, status int, format string, args ...any) {
	cwWriteCBORError(w, code, fmt.Sprintf(format, args...), status)
}

func handleCWCBORPutMetricAlarm(w http.ResponseWriter, r *http.Request) {
	raw, err := cwReadBody(r)
	if err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid request body", http.StatusBadRequest)
		return
	}
	var req cwPutMetricAlarmInput
	if err := cbor.Unmarshal(raw, &req); err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid CBOR request", http.StatusBadRequest)
		return
	}
	if code, msg := cwPutMetricAlarm(req); code != "" {
		cwWriteCBORError(w, code, msg, http.StatusBadRequest)
		return
	}
	cwWriteCBOR(w, map[string]any{})
}

// Terraform's transparent tagging reads alarm tags here.

func handleCWCBORListTagsForResource(w http.ResponseWriter, r *http.Request) {
	raw, err := cwReadBody(r)
	if err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid request body", http.StatusBadRequest)
		return
	}
	var req struct {
		ResourceARN string `cbor:"ResourceARN"`
	}
	if err := cbor.Unmarshal(raw, &req); err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid CBOR request", http.StatusBadRequest)
		return
	}
	current, _, ok := cwResourceTags(req.ResourceARN)
	if !ok {
		cwWriteCBORErrorf(w, "ResourceNotFoundException", http.StatusBadRequest, "Unknown resource %s", req.ResourceARN)
		return
	}
	tags := make([]cwTagKV, 0, len(current))
	for _, k := range cwSortedKeys(current) {
		tags = append(tags, cwTagKV{Key: k, Value: current[k]})
	}
	cwWriteCBOR(w, map[string]any{"Tags": tags})
}

func handleCWCBORTagResource(w http.ResponseWriter, r *http.Request) {
	raw, err := cwReadBody(r)
	if err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid request body", http.StatusBadRequest)
		return
	}
	var req struct {
		ResourceARN string    `cbor:"ResourceARN"`
		Tags        []cwTagKV `cbor:"Tags"`
	}
	if err := cbor.Unmarshal(raw, &req); err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid CBOR request", http.StatusBadRequest)
		return
	}
	current, setter, ok := cwResourceTags(req.ResourceARN)
	if !ok {
		cwWriteCBORErrorf(w, "ResourceNotFoundException", http.StatusBadRequest, "Unknown resource %s", req.ResourceARN)
		return
	}
	merged := map[string]string{}
	for k, v := range current {
		merged[k] = v
	}
	for _, t := range req.Tags {
		merged[t.Key] = t.Value
	}
	setter(merged)
	cwWriteCBOR(w, map[string]any{})
}

func handleCWCBORUntagResource(w http.ResponseWriter, r *http.Request) {
	raw, err := cwReadBody(r)
	if err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid request body", http.StatusBadRequest)
		return
	}
	var req struct {
		ResourceARN string   `cbor:"ResourceARN"`
		TagKeys     []string `cbor:"TagKeys"`
	}
	if err := cbor.Unmarshal(raw, &req); err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid CBOR request", http.StatusBadRequest)
		return
	}
	current, setter, ok := cwResourceTags(req.ResourceARN)
	if !ok {
		cwWriteCBORErrorf(w, "ResourceNotFoundException", http.StatusBadRequest, "Unknown resource %s", req.ResourceARN)
		return
	}
	merged := map[string]string{}
	for k, v := range current {
		merged[k] = v
	}
	for _, k := range req.TagKeys {
		delete(merged, k)
	}
	setter(merged)
	cwWriteCBOR(w, map[string]any{})
}

func cwSortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// time.Time fields ride cwEncMode's tag-1 encoding.
type cborMetricAlarm struct {
	AlarmName               string                 `cbor:"AlarmName"`
	AlarmArn                string                 `cbor:"AlarmArn"`
	AlarmDescription        string                 `cbor:"AlarmDescription,omitempty"`
	Namespace               string                 `cbor:"Namespace"`
	MetricName              string                 `cbor:"MetricName"`
	Dimensions              []CWDimension          `cbor:"Dimensions,omitempty"`
	Statistic               string                 `cbor:"Statistic,omitempty"`
	ExtendedStatistic       string                 `cbor:"ExtendedStatistic,omitempty"`
	Period                  int32                  `cbor:"Period"`
	EvaluationPeriods       int32                  `cbor:"EvaluationPeriods"`
	DatapointsToAlarm       int32                  `cbor:"DatapointsToAlarm,omitempty"`
	Threshold               float64                `cbor:"Threshold"`
	ComparisonOperator      string                 `cbor:"ComparisonOperator"`
	TreatMissingData        string                 `cbor:"TreatMissingData,omitempty"`
	ActionsEnabled          bool                   `cbor:"ActionsEnabled"`
	AlarmActions            []string               `cbor:"AlarmActions,omitempty"`
	OKActions               []string               `cbor:"OKActions,omitempty"`
	InsufficientDataActions []string               `cbor:"InsufficientDataActions,omitempty"`
	ActionConfiguration     *cwActionConfiguration `cbor:"ActionConfiguration,omitempty"`
	Metrics                 []CWMetricDataQuery    `cbor:"Metrics,omitempty"`
	ThresholdMetricId       string                 `cbor:"ThresholdMetricId,omitempty"`
	StateValue              string                 `cbor:"StateValue"`
	StateReason             string                 `cbor:"StateReason,omitempty"`
	StateUpdatedTimestamp   time.Time              `cbor:"StateUpdatedTimestamp"`

	Unit                               string                 `cbor:"Unit,omitempty"`
	AlarmConfigurationUpdatedTimestamp time.Time              `cbor:"AlarmConfigurationUpdatedTimestamp"`
	StateTransitionedTimestamp         time.Time              `cbor:"StateTransitionedTimestamp"`
	EvaluateLowSampleCountPercentile   string                 `cbor:"EvaluateLowSampleCountPercentile,omitempty"`
	EvaluationWindow                   *cwEvaluationWindow    `cbor:"EvaluationWindow,omitempty"`
	WarmUpConfiguration                *cwWarmUpConfiguration `cbor:"WarmUpConfiguration,omitempty"`
	EvaluationState                    string                 `cbor:"EvaluationState,omitempty"`
}

// cwAlarmTimes are when an alarm's configuration and its state last changed;
// a record stored before either was kept reads as now.
func cwAlarmTimes(a CWAlarm, now time.Time) (configured, stateUpdated time.Time) {
	configured, stateUpdated = now, now
	if a.ConfigurationUpdatedTimestamp > 0 {
		configured = time.Unix(a.ConfigurationUpdatedTimestamp, 0).UTC()
	}
	if a.StateUpdatedTimestamp > 0 {
		stateUpdated = time.Unix(a.StateUpdatedTimestamp, 0).UTC()
	}
	return configured, stateUpdated
}

func cborMetricAlarmOf(a CWAlarm, o cwAlarmOutcome, now time.Time) cborMetricAlarm {
	configured, stateUpdated := cwAlarmTimes(a, now)
	state, reason := o.state, o.reason
	return cborMetricAlarm{
		Unit:                               a.Unit,
		AlarmConfigurationUpdatedTimestamp: configured,
		StateTransitionedTimestamp:         stateUpdated,
		EvaluateLowSampleCountPercentile:   a.EvaluateLowSampleCountPercentile,
		EvaluationWindow:                   a.EvaluationWindow,
		WarmUpConfiguration:                a.WarmUpConfiguration,
		EvaluationState:                    o.evaluationState,
		AlarmName:                          a.AlarmName,
		AlarmArn:                           a.AlarmArn,
		AlarmDescription:                   a.AlarmDescription,
		Namespace:                          a.Namespace,
		MetricName:                         a.MetricName,
		Dimensions:                         a.Dimensions,
		Statistic:                          a.Statistic,
		ExtendedStatistic:                  a.ExtendedStatistic,
		Period:                             a.Period,
		EvaluationPeriods:                  a.EvaluationPeriods,
		DatapointsToAlarm:                  a.DatapointsToAlarm,
		Threshold:                          a.Threshold,
		ComparisonOperator:                 a.ComparisonOperator,
		TreatMissingData:                   a.TreatMissingData,
		ActionsEnabled:                     a.ActionsEnabled,
		AlarmActions:                       a.AlarmActions,
		OKActions:                          a.OKActions,
		InsufficientDataActions:            a.InsufficientDataActions,
		ActionConfiguration:                a.ActionConfiguration,
		Metrics:                            a.Metrics,
		ThresholdMetricId:                  a.ThresholdMetricId,
		StateValue:                         state,
		StateReason:                        reason,
		StateUpdatedTimestamp:              stateUpdated,
	}
}

func handleCWCBORDescribeAlarms(w http.ResponseWriter, r *http.Request) {
	raw, err := cwReadBody(r)
	if err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid request body", http.StatusBadRequest)
		return
	}
	var req struct {
		AlarmNames []string `cbor:"AlarmNames"`
		StateValue string   `cbor:"StateValue"`
		AlarmTypes []string `cbor:"AlarmTypes"`
	}
	if err := cbor.Unmarshal(raw, &req); err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid CBOR request", http.StatusBadRequest)
		return
	}
	now := time.Now().UTC()
	resp := map[string]any{}
	if cwWantAlarmType(req.AlarmTypes, "MetricAlarm") {
		alarms := make([]cborMetricAlarm, 0)
		for _, a := range cwListAlarms(req.AlarmNames) {
			o := cwAlarmEffectiveOutcome(a)
			if req.StateValue != "" && req.StateValue != o.state {
				continue
			}
			alarms = append(alarms, cborMetricAlarmOf(a, o, now))
		}
		resp["MetricAlarms"] = alarms
	}
	if cwWantAlarmType(req.AlarmTypes, "CompositeAlarm") {
		comps := make([]cborCompositeAlarm, 0)
		for _, ca := range cwListCompositeAlarms(req.AlarmNames, req.StateValue) {
			comps = append(comps, cborCompositeAlarmOf(ca, now))
		}
		resp["CompositeAlarms"] = comps
	}
	if cwWantAlarmType(req.AlarmTypes, "LogAlarm") {
		logs := make([]cborLogAlarm, 0)
		for _, la := range cwListLogAlarms(req.AlarmNames) {
			view := cborLogAlarmOf(la, now)
			if req.StateValue != "" && req.StateValue != view.StateValue {
				continue
			}
			logs = append(logs, view)
		}
		resp["LogAlarms"] = logs
	}
	cwWriteCBOR(w, resp)
}

// An empty filter means MetricAlarm only, as DescribeAlarms defaults.
func cwWantAlarmType(filter []string, t string) bool {
	if len(filter) == 0 {
		return t == "MetricAlarm"
	}
	for _, f := range filter {
		if f == t {
			return true
		}
	}
	return false
}

func cwListCompositeAlarms(names []string, stateValue string) []CWCompositeAlarm {
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	out := make([]CWCompositeAlarm, 0)
	for _, a := range cwCompositeAlarms.List() {
		if len(want) > 0 && !want[a.AlarmName] {
			continue
		}
		if stateValue != "" && cwStateOrInsufficient(a.StateValue) != stateValue {
			continue
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AlarmName < out[j].AlarmName })
	return out
}

type cborCompositeAlarm struct {
	AlarmName               string                 `cbor:"AlarmName"`
	AlarmArn                string                 `cbor:"AlarmArn"`
	AlarmDescription        string                 `cbor:"AlarmDescription,omitempty"`
	AlarmRule               string                 `cbor:"AlarmRule"`
	ActionsEnabled          bool                   `cbor:"ActionsEnabled"`
	AlarmActions            []string               `cbor:"AlarmActions,omitempty"`
	OKActions               []string               `cbor:"OKActions,omitempty"`
	InsufficientDataActions []string               `cbor:"InsufficientDataActions,omitempty"`
	ActionConfiguration     *cwActionConfiguration `cbor:"ActionConfiguration,omitempty"`
	StateValue              string                 `cbor:"StateValue"`
	StateReason             string                 `cbor:"StateReason,omitempty"`
	StateReasonData         string                 `cbor:"StateReasonData,omitempty"`
	StateUpdatedTimestamp   time.Time              `cbor:"StateUpdatedTimestamp"`
}

func cborCompositeAlarmOf(ca CWCompositeAlarm, now time.Time) cborCompositeAlarm {
	state := ca.StateValue
	if state == "" {
		state = "INSUFFICIENT_DATA"
	}
	return cborCompositeAlarm{
		AlarmName:               ca.AlarmName,
		AlarmArn:                ca.AlarmArn,
		AlarmDescription:        ca.AlarmDescription,
		AlarmRule:               ca.AlarmRule,
		ActionsEnabled:          ca.ActionsEnabled,
		AlarmActions:            ca.AlarmActions,
		OKActions:               ca.OKActions,
		InsufficientDataActions: ca.InsufficientDataActions,
		ActionConfiguration:     ca.ActionConfiguration,
		StateValue:              state,
		StateReason:             ca.StateReason,
		StateReasonData:         ca.StateReasonData,
		StateUpdatedTimestamp:   cwCompositeStateUpdated(ca, now),
	}
}

func handleCWCBORDeleteAlarms(w http.ResponseWriter, r *http.Request) {
	raw, err := cwReadBody(r)
	if err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid request body", http.StatusBadRequest)
		return
	}
	var req struct {
		AlarmNames []string `cbor:"AlarmNames"`
	}
	if err := cbor.Unmarshal(raw, &req); err != nil {
		cwWriteCBORError(w, "InvalidParameterValue", "Invalid CBOR request", http.StatusBadRequest)
		return
	}
	if msg, ok := cwValidateDeleteAlarms(req.AlarmNames); !ok {
		cwWriteCBORError(w, "ValidationError", msg, http.StatusBadRequest)
		return
	}
	if missing, ok := cwDeleteAlarms(req.AlarmNames); !ok {
		cwWriteCBORErrorf(w, "ResourceNotFound", http.StatusBadRequest, "Alarm %s does not exist", missing)
		return
	}
	cwWriteCBOR(w, map[string]any{})
}

// DeleteAlarms accepts metric, composite and log alarms.
func cwAlarmExists(name string) bool {
	if _, ok := cwAlarms.Get(name); ok {
		return true
	}
	if _, ok := cwCompositeAlarms.Get(name); ok {
		return true
	}
	_, ok := cwLogAlarms.Get(name)
	return ok
}

// cwDeleteAlarms deletes every named alarm that exists, as the API reference
// requires when a request also names alarms that do not, and returns the first
// missing name. A deleted alarm's configuration change event carries its last
// configuration.
func cwDeleteAlarms(names []string) (string, bool) {
	now := time.Now().UTC()
	missing := ""
	for _, n := range names {
		if !cwAlarmExists(n) {
			if missing == "" {
				missing = n
			}
			continue
		}
		if a, ok := cwAlarms.Get(n); ok {
			cwAlarms.Delete(n)
			state, _ := cwAlarmEffectiveState(a)
			cwPutAlarmConfigurationChangeEvent(n, a.AlarmArn, "delete",
				cwAlarmEventState{Value: state, Timestamp: cwAlarmEventUnixTime(a.StateUpdatedTimestamp, now)},
				cwMetricAlarmConfigurationDetail(a, now), nil)
		}
		if ca, ok := cwCompositeAlarms.Get(n); ok {
			cwCompositeAlarms.Delete(n)
			cwPutAlarmConfigurationChangeEvent(n, ca.AlarmArn, "delete",
				cwAlarmEventState{Value: cwStateOrInsufficient(ca.StateValue), Timestamp: cwAlarmEventUnixTime(ca.UpdatedTimestamp, now)},
				cwCompositeAlarmConfigurationDetail(ca, now), nil)
		}
		if la, ok := cwLogAlarms.Get(n); ok {
			cwDeleteLogAlarm(n)
			cwPutAlarmConfigurationChangeEvent(n, la.AlarmArn, "delete",
				cwAlarmEventState{Value: cwStateOrInsufficient(la.StateValue), Timestamp: cwAlarmEventUnixTime(la.StateUpdatedTimestamp, now)},
				cwLogAlarmConfigurationDetail(la, now), nil)
		}
	}
	return missing, missing == ""
}

func cwStateOrInsufficient(state string) string {
	if state == "" {
		return "INSUFFICIENT_DATA"
	}
	return state
}

// cwStoreMetricAlarm writes a created or updated metric alarm. A new alarm
// starts in INSUFFICIENT_DATA; an update leaves the state unchanged and
// overwrites the configuration (PutMetricAlarm).
func cwStoreMetricAlarm(a CWAlarm) {
	now := time.Now().UTC()
	existing, exists := cwAlarms.Get(a.AlarmName)
	a.CreatedTimestamp, a.ConfigurationUpdatedTimestamp = now.Unix(), now.Unix()
	a.StateUpdatedTimestamp = now.Unix()
	if exists {
		a.StateValue, a.StateReason, a.StateUpdatedTimestamp = existing.StateValue, existing.StateReason, existing.StateUpdatedTimestamp
		a.ManualState, a.ManualStateReason = existing.ManualState, existing.ManualStateReason
		a.CreatedTimestamp = existing.CreatedTimestamp
		// An update changes a running warm-up but never starts one, and one
		// that ended, or that the update drops, stays over.
		a.WarmUpEnded = existing.WarmUpEnded || existing.WarmUpConfiguration == nil || a.WarmUpConfiguration == nil
	}
	cwAlarms.Put(a.AlarmName, a)
	cwEnsureAlarmAnomalyDetectors(a)
	operation, previous := "create", map[string]any(nil)
	if exists {
		operation, previous = "update", cwMetricAlarmConfigurationDetail(existing, now)
	}
	cwPutAlarmConfigurationChangeEvent(a.AlarmName, a.AlarmArn, operation,
		cwAlarmEventState{Value: cwStateOrInsufficient(a.StateValue), Timestamp: cwAlarmEventUnixTime(a.StateUpdatedTimestamp, now)},
		cwMetricAlarmConfigurationDetail(a, now), previous)
}

func registerCloudWatchAlarmsQuery(r *AWSQueryRouter) {
	r.Register("PutMetricAlarm", handleCWQueryPutMetricAlarm)
	r.Register("DescribeAlarms", handleCWQueryDescribeAlarms)
	r.Register("DeleteAlarms", handleCWQueryDeleteAlarms)
}

func cwQueryTags(r *http.Request) []cwTagKV {
	var tags []cwTagKV
	for i := 1; ; i++ {
		k := r.FormValue(fmt.Sprintf("Tags.member.%d.Key", i))
		if k == "" {
			return tags
		}
		tags = append(tags, cwTagKV{Key: k, Value: r.FormValue(fmt.Sprintf("Tags.member.%d.Value", i))})
	}
}

func cwQueryStringList(r *http.Request, prefix string) []string {
	var out []string
	for i := 1; ; i++ {
		v := r.FormValue(fmt.Sprintf("%s.member.%d", prefix, i))
		if v == "" {
			break
		}
		out = append(out, v)
	}
	return out
}

// EvaluationPeriods is required (minimum 1), and a single-metric alarm needs
// Period; a missing value would otherwise parse to 0.
func cwValidateMetricAlarm(metricName string, period, evalPeriods int32, statistic, extended string) (code, msg string, ok bool) {
	if evalPeriods < 1 {
		return "MissingParameter", "The parameter EvaluationPeriods is required.", false
	}
	if metricName == "" {
		return "", "", true
	}
	if period < 1 {
		return "MissingParameter", "The parameter Period is required.", false
	}
	switch {
	case statistic != "" && extended != "":
		return "InvalidParameterCombination", "Statistic and ExtendedStatistic are mutually exclusive; specify one or the other.", false
	case statistic == "" && extended == "":
		return "MissingParameter", "Either Statistic or ExtendedStatistic must be specified.", false
	case statistic != "" && !cwIsBasicStatistic(statistic):
		return "InvalidParameterValue", fmt.Sprintf("The parameter Statistic contains the value %s, which is not a statistic.", statistic), false
	}
	if extended != "" {
		if stat, ok := cwParseStatistic(extended); !ok || cwIsBasicStatistic(stat.kind) {
			return "InvalidParameterValue", fmt.Sprintf("The parameter ExtendedStatistic contains the value %s, which is not an extended statistic.", extended), false
		}
	}
	return "", "", true
}

func handleCWQueryPutMetricAlarm(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("AlarmName")
	if name == "" {
		cwQueryError(w, "MissingParameter", "The parameter AlarmName is required.")
		return
	}
	if r.FormValue("ComparisonOperator") == "" {
		cwQueryError(w, "MissingParameter", "The parameter ComparisonOperator is required.")
		return
	}
	period, _ := strconv.Atoi(r.FormValue("Period"))
	evalPeriods, _ := strconv.Atoi(r.FormValue("EvaluationPeriods"))
	datapointsToAlarm, _ := strconv.Atoi(r.FormValue("DatapointsToAlarm"))
	if code, msg, ok := cwValidateMetricAlarm(r.FormValue("MetricName"), int32(period), int32(evalPeriods), r.FormValue("Statistic"), r.FormValue("ExtendedStatistic")); !ok {
		cwQueryError(w, code, msg)
		return
	}
	metrics, invalidMetrics := cwQueryMetricDataQueries(r, "Metrics")
	if invalidMetrics != "" {
		cwQueryError(w, "InvalidParameterValue", invalidMetrics)
		return
	}
	if code, msg, ok := cwValidateAlarmMetrics(metrics, r.FormValue("ThresholdMetricId"), r.FormValue("ComparisonOperator"), r.FormValue("MetricName")); !ok {
		cwQueryError(w, code, msg)
		return
	}
	var threshold float64
	if ts := r.FormValue("Threshold"); ts != "" {
		tv, err := strconv.ParseFloat(ts, 64)
		if err != nil {
			cwQueryError(w, "InvalidParameterValue", "The parameter Threshold must be a double.")
			return
		}
		threshold = tv
	}
	actionsEnabled := true
	if v := r.FormValue("ActionsEnabled"); v != "" {
		actionsEnabled = v == "true"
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
	window, warmUp, invalid := cwQueryEvaluationSettings(r)
	if invalid != "" {
		cwQueryError(w, "InvalidParameterValue", invalid)
		return
	}
	lowSample := r.FormValue("EvaluateLowSampleCountPercentile")
	if code, msg, ok := cwValidateEvaluationSettings(lowSample, window, warmUp, cwAlarmMetricPeriods(int32(period), metrics)); !ok {
		cwQueryError(w, code, msg)
		return
	}
	tags := cwQueryTags(r)
	cwStoreMetricAlarm(CWAlarm{
		EvaluateLowSampleCountPercentile: lowSample,
		EvaluationWindow:                 window,
		WarmUpConfiguration:              warmUp,
		AlarmName:                        name,
		AlarmArn:                         cwAlarmArn(name),
		AlarmDescription:                 r.FormValue("AlarmDescription"),
		Namespace:                        r.FormValue("Namespace"),
		MetricName:                       r.FormValue("MetricName"),
		Dimensions:                       cwQueryDimensions(r, "Dimensions"),
		Statistic:                        r.FormValue("Statistic"),
		ExtendedStatistic:                r.FormValue("ExtendedStatistic"),
		Period:                           int32(period),
		EvaluationPeriods:                int32(evalPeriods),
		DatapointsToAlarm:                int32(datapointsToAlarm),
		Threshold:                        threshold,
		ComparisonOperator:               r.FormValue("ComparisonOperator"),
		TreatMissingData:                 r.FormValue("TreatMissingData"),
		Unit:                             r.FormValue("Unit"),
		ActionsEnabled:                   actionsEnabled,
		AlarmActions:                     cwQueryStringList(r, "AlarmActions"),
		OKActions:                        cwQueryStringList(r, "OKActions"),
		InsufficientDataActions:          cwQueryStringList(r, "InsufficientDataActions"),
		Tags:                             cwResolveAlarmTags(tags, name),
		ActionConfiguration:              actionConfiguration,
		Metrics:                          metrics,
		ThresholdMetricId:                r.FormValue("ThresholdMetricId"),
	})
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<PutMetricAlarmResponse %s><ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata></PutMetricAlarmResponse>`,
		cwQueryXmlns, sim.NewUUID())
}

func handleCWQueryDescribeAlarms(w http.ResponseWriter, r *http.Request) {
	names := cwQueryStringList(r, "AlarmNames")
	stateFilter := r.FormValue("StateValue")
	alarmTypes := cwQueryStringList(r, "AlarmTypes")
	now := time.Now().UTC()
	var members strings.Builder
	if cwWantAlarmType(alarmTypes, "MetricAlarm") {
		for _, a := range cwListAlarms(names) {
			o := cwAlarmEffectiveOutcome(a)
			state, reason := o.state, o.reason
			if stateFilter != "" && stateFilter != state {
				continue
			}
			configured, stateUpdated := cwAlarmTimes(a, now)
			members.WriteString("<member>")
			fmt.Fprintf(&members, "<AlarmName>%s</AlarmName><AlarmArn>%s</AlarmArn>", xmlEscape(a.AlarmName), xmlEscape(a.AlarmArn))
			if a.AlarmDescription != "" {
				fmt.Fprintf(&members, "<AlarmDescription>%s</AlarmDescription>", xmlEscape(a.AlarmDescription))
			}
			if a.Namespace != "" {
				fmt.Fprintf(&members, "<Namespace>%s</Namespace><MetricName>%s</MetricName>", xmlEscape(a.Namespace), xmlEscape(a.MetricName))
			}
			members.WriteString("<Dimensions>")
			for _, dim := range a.Dimensions {
				fmt.Fprintf(&members, "<member><Name>%s</Name><Value>%s</Value></member>", xmlEscape(dim.Name), xmlEscape(dim.Value))
			}
			members.WriteString("</Dimensions>")
			if a.ExtendedStatistic != "" {
				fmt.Fprintf(&members, "<ExtendedStatistic>%s</ExtendedStatistic>", xmlEscape(a.ExtendedStatistic))
			} else if a.Statistic != "" {
				fmt.Fprintf(&members, "<Statistic>%s</Statistic>", xmlEscape(a.Statistic))
			}
			fmt.Fprintf(&members, "<Period>%d</Period><EvaluationPeriods>%d</EvaluationPeriods>",
				a.Period, a.EvaluationPeriods)
			if a.DatapointsToAlarm > 0 {
				fmt.Fprintf(&members, "<DatapointsToAlarm>%d</DatapointsToAlarm>", a.DatapointsToAlarm)
			}
			fmt.Fprintf(&members, "<Threshold>%s</Threshold><ComparisonOperator>%s</ComparisonOperator>",
				cwFormatFloat(a.Threshold), xmlEscape(a.ComparisonOperator))
			if a.TreatMissingData != "" {
				fmt.Fprintf(&members, "<TreatMissingData>%s</TreatMissingData>", xmlEscape(a.TreatMissingData))
			}
			fmt.Fprintf(&members, "<ActionsEnabled>%t</ActionsEnabled>", a.ActionsEnabled)
			members.WriteString("<AlarmActions>")
			for _, act := range a.AlarmActions {
				fmt.Fprintf(&members, "<member>%s</member>", xmlEscape(act))
			}
			members.WriteString("</AlarmActions>")
			members.WriteString(cwQueryMemberList("OKActions", a.OKActions))
			members.WriteString(cwQueryMemberList("InsufficientDataActions", a.InsufficientDataActions))
			members.WriteString(cwActionConfigurationXML(a.ActionConfiguration))
			members.WriteString(cwMetricDataQueriesXML("Metrics", a.Metrics))
			if a.ThresholdMetricId != "" {
				fmt.Fprintf(&members, "<ThresholdMetricId>%s</ThresholdMetricId>", xmlEscape(a.ThresholdMetricId))
			}
			if a.Unit != "" {
				fmt.Fprintf(&members, "<Unit>%s</Unit>", xmlEscape(a.Unit))
			}
			members.WriteString(cwEvaluationSettingsXML(a, o.evaluationState))
			fmt.Fprintf(&members, "<AlarmConfigurationUpdatedTimestamp>%s</AlarmConfigurationUpdatedTimestamp>", configured.Format(time.RFC3339))
			fmt.Fprintf(&members, "<StateValue>%s</StateValue><StateReason>%s</StateReason><StateUpdatedTimestamp>%s</StateUpdatedTimestamp><StateTransitionedTimestamp>%s</StateTransitionedTimestamp>",
				state, xmlEscape(reason), stateUpdated.Format(time.RFC3339), stateUpdated.Format(time.RFC3339))
			members.WriteString("</member>")
		}
	}
	var composites strings.Builder
	if cwWantAlarmType(alarmTypes, "CompositeAlarm") {
		for _, ca := range cwListCompositeAlarms(names, stateFilter) {
			state := ca.StateValue
			if state == "" {
				state = "INSUFFICIENT_DATA"
			}
			composites.WriteString("<member>")
			fmt.Fprintf(&composites, "<AlarmName>%s</AlarmName><AlarmArn>%s</AlarmArn>", xmlEscape(ca.AlarmName), xmlEscape(ca.AlarmArn))
			if ca.AlarmDescription != "" {
				fmt.Fprintf(&composites, "<AlarmDescription>%s</AlarmDescription>", xmlEscape(ca.AlarmDescription))
			}
			fmt.Fprintf(&composites, "<AlarmRule>%s</AlarmRule><ActionsEnabled>%t</ActionsEnabled>", xmlEscape(ca.AlarmRule), ca.ActionsEnabled)
			composites.WriteString(cwQueryMemberList("AlarmActions", ca.AlarmActions))
			composites.WriteString(cwQueryMemberList("OKActions", ca.OKActions))
			composites.WriteString(cwQueryMemberList("InsufficientDataActions", ca.InsufficientDataActions))
			composites.WriteString(cwActionConfigurationXML(ca.ActionConfiguration))
			fmt.Fprintf(&composites, "<StateValue>%s</StateValue>", state)
			if ca.StateReason != "" {
				fmt.Fprintf(&composites, "<StateReason>%s</StateReason>", xmlEscape(ca.StateReason))
			}
			if ca.StateReasonData != "" {
				fmt.Fprintf(&composites, "<StateReasonData>%s</StateReasonData>", xmlEscape(ca.StateReasonData))
			}
			fmt.Fprintf(&composites, "<StateUpdatedTimestamp>%s</StateUpdatedTimestamp>", cwCompositeStateUpdated(ca, now).Format(time.RFC3339))
			composites.WriteString("</member>")
		}
	}
	var logAlarms strings.Builder
	if cwWantAlarmType(alarmTypes, "LogAlarm") {
		for _, la := range cwListLogAlarms(names) {
			state, reason, evalState := cwLogAlarmEffectiveState(la)
			if stateFilter != "" && stateFilter != state {
				continue
			}
			logAlarms.WriteString("<member>")
			fmt.Fprintf(&logAlarms, "<AlarmName>%s</AlarmName><AlarmArn>%s</AlarmArn>", xmlEscape(la.AlarmName), xmlEscape(la.AlarmArn))
			if la.AlarmDescription != "" {
				fmt.Fprintf(&logAlarms, "<AlarmDescription>%s</AlarmDescription>", xmlEscape(la.AlarmDescription))
			}
			logAlarms.WriteString("<ScheduledQueryConfiguration>")
			fmt.Fprintf(&logAlarms, "<QueryString>%s</QueryString><QueryARN>%s</QueryARN><ScheduledQueryRoleARN>%s</ScheduledQueryRoleARN><AggregationExpression>%s</AggregationExpression>",
				xmlEscape(la.QueryString), xmlEscape(la.QueryARN), xmlEscape(la.ScheduledQueryRoleARN), xmlEscape(la.AggregationExpression))
			logAlarms.WriteString("<LogGroupIdentifiers>")
			for _, g := range la.LogGroupIdentifiers {
				fmt.Fprintf(&logAlarms, "<member>%s</member>", xmlEscape(g))
			}
			logAlarms.WriteString("</LogGroupIdentifiers>")
			fmt.Fprintf(&logAlarms, "<ScheduleConfiguration><ScheduleExpression>%s</ScheduleExpression><StartTimeOffset>%d</StartTimeOffset><EndTimeOffset>%d</EndTimeOffset></ScheduleConfiguration>",
				xmlEscape(la.ScheduleExpression), la.StartTimeOffset, la.EndTimeOffset)
			logAlarms.WriteString("</ScheduledQueryConfiguration>")
			fmt.Fprintf(&logAlarms, "<QueryResultsToEvaluate>%d</QueryResultsToEvaluate><QueryResultsToAlarm>%d</QueryResultsToAlarm>",
				la.QueryResultsToEvaluate, la.QueryResultsToAlarm)
			fmt.Fprintf(&logAlarms, "<Threshold>%s</Threshold><ComparisonOperator>%s</ComparisonOperator>",
				cwFormatFloat(la.Threshold), xmlEscape(la.ComparisonOperator))
			if la.TreatMissingData != "" {
				fmt.Fprintf(&logAlarms, "<TreatMissingData>%s</TreatMissingData>", xmlEscape(la.TreatMissingData))
			}
			fmt.Fprintf(&logAlarms, "<ActionsEnabled>%t</ActionsEnabled>", la.ActionsEnabled)
			logAlarms.WriteString("<AlarmActions>")
			for _, act := range la.AlarmActions {
				fmt.Fprintf(&logAlarms, "<member>%s</member>", xmlEscape(act))
			}
			logAlarms.WriteString("</AlarmActions>")
			logAlarms.WriteString(cwQueryMemberList("OKActions", la.OKActions))
			logAlarms.WriteString(cwQueryMemberList("InsufficientDataActions", la.InsufficientDataActions))
			logAlarms.WriteString(cwActionConfigurationXML(la.ActionConfiguration))
			if evalState != "" {
				fmt.Fprintf(&logAlarms, "<EvaluationState>%s</EvaluationState>", xmlEscape(evalState))
			}
			fmt.Fprintf(&logAlarms, "<StateValue>%s</StateValue><StateReason>%s</StateReason><StateUpdatedTimestamp>%s</StateUpdatedTimestamp>",
				state, xmlEscape(reason), now.Format(time.RFC3339))
			logAlarms.WriteString("</member>")
		}
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DescribeAlarmsResponse %s><DescribeAlarmsResult><MetricAlarms>%s</MetricAlarms><CompositeAlarms>%s</CompositeAlarms><LogAlarms>%s</LogAlarms></DescribeAlarmsResult><ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata></DescribeAlarmsResponse>`,
		cwQueryXmlns, members.String(), composites.String(), logAlarms.String(), sim.NewUUID())
}

func handleCWQueryDeleteAlarms(w http.ResponseWriter, r *http.Request) {
	names := cwQueryStringList(r, "AlarmNames")
	if msg, ok := cwValidateDeleteAlarms(names); !ok {
		cwQueryError(w, "ValidationError", msg)
		return
	}
	if missing, ok := cwDeleteAlarms(names); !ok {
		cwQueryError(w, "ResourceNotFound", fmt.Sprintf("Alarm %s does not exist", missing))
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DeleteAlarmsResponse %s><ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata></DeleteAlarmsResponse>`,
		cwQueryXmlns, sim.NewUUID())
}
