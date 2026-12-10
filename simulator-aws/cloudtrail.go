package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/audit"
	"github.com/e6qu/sockerless-cloud/sim/kvstore"
)

type CloudTrailTrail struct {
	Name             string
	S3BucketName     string
	S3KeyPrefix      string
	ARN              string
	HomeRegion       string
	Logging          bool
	CreatedAt        string
	Tags             []EC2Tag
	EventSelectors   []map[string]any
	InsightSelectors []map[string]any

	SnsTopicName               string `json:",omitempty"`
	IncludeGlobalServiceEvents bool
	IsMultiRegionTrail         bool   `json:",omitempty"`
	LogFileValidationEnabled   bool   `json:",omitempty"`
	CloudWatchLogsLogGroupArn  string `json:",omitempty"`
	CloudWatchLogsRoleArn      string `json:",omitempty"`
	KmsKeyId                   string `json:",omitempty"`
	IsOrganizationTrail        bool   `json:",omitempty"`
	// RecursiveLoggingDisabled is false for the default, RecursiveLogging true.
	RecursiveLoggingDisabled bool `json:",omitempty"`
}

// Store delivery apart from the trail: it changes on every request, and
// writing the trail each time would invalidate the trail index.
type CloudTrailDelivery struct {
	LatestDelivery string
	// LatestDeliveryError is empty when the attempt succeeded.
	LatestDeliveryAttempt             string `json:",omitempty"`
	LatestDeliveryError               string `json:",omitempty"`
	LatestNotification                string `json:",omitempty"`
	LatestNotificationError           string `json:",omitempty"`
	LatestCloudWatchLogsDelivery      string `json:",omitempty"`
	LatestCloudWatchLogsDeliveryError string `json:",omitempty"`
	LatestDigestDelivery              string `json:",omitempty"`
	LatestDigestDeliveryError         string `json:",omitempty"`
	// Digest is the open digest period of the trail's own account while log
	// file integrity validation runs, and MemberDigests each member account's
	// of an organization trail.
	Digest        *cloudTrailDigestChain            `json:",omitempty"`
	MemberDigests map[string]*cloudTrailDigestChain `json:",omitempty"`
}

// A channel routes events from a partner or custom Source into event data
// stores.
type CloudTrailChannel struct {
	ARN          string
	Name         string
	Source       string
	Destinations []map[string]any
	Tags         []EC2Tag
}

type CloudTrailEvent struct {
	EventId      string
	EventName    string
	EventSource  string
	EventTime    string
	Username     string
	AccessKeyId  string
	ReadOnly     bool
	InvokedBy    string
	Resources    []CloudTrailResource
	ErrorCode    string
	ErrorMessage string
	// EventType is AwsServiceEvent for an event a service publishes on its
	// own, with ServiceEventDetails; empty records an AwsApiCall.
	EventType           string         `json:",omitempty"`
	ServiceEventDetails map[string]any `json:",omitempty"`
	// RecipientAccountId is the account whose event history holds the event,
	// empty for the simulator's own account.
	RecipientAccountId string `json:",omitempty"`
	// SharedEventID ties the copies of an event CloudTrail delivers to more
	// than one account.
	SharedEventID string `json:",omitempty"`
	// Elements says the recorder read the call's RequestParameters and
	// ResponseElements, either of which stays empty for a null.
	Elements          bool            `json:",omitempty"`
	RequestParameters json.RawMessage `json:",omitempty"`
	ResponseElements  json.RawMessage `json:",omitempty"`
	// Seq breaks ties among events sharing a second-granularity EventTime so
	// LookupEvents pages newest-first deterministically. It never reaches the
	// wire.
	Seq int64
}

func (ev CloudTrailEvent) account() string {
	if ev.RecipientAccountId != "" {
		return ev.RecipientAccountId
	}
	return awsAccountID()
}

var cloudTrailSeq int64

// Never fall below the clock in nanoseconds, so a restart needs no scan to
// resume above earlier sequences.
func cloudTrailNextSeq() int64 {
	for {
		last := atomic.LoadInt64(&cloudTrailSeq)
		next := max(last+1, time.Now().UnixNano())
		if atomic.CompareAndSwapInt64(&cloudTrailSeq, last, next) {
			return next
		}
	}
}

const cloudTrailHistoryRetention = 90 * 24 * time.Hour

func cloudTrailSweepHistory(now time.Time) int {
	return cloudTrailEvents.Prune(func(event CloudTrailEvent) bool {
		return !cloudTrailInHistory(event, now)
	})
}

func cloudTrailInHistory(event CloudTrailEvent, now time.Time) bool {
	at, err := time.Parse(time.RFC3339, event.EventTime)
	return err == nil && !at.Before(now.Add(-cloudTrailHistoryRetention))
}

type CloudTrailResource struct {
	ResourceName string
	ResourceType string
}

var (
	cloudTrailTrails     sim.Store[CloudTrailTrail]
	cloudTrailDeliveries sim.Store[CloudTrailDelivery]
	cloudTrailEvents     sim.Store[CloudTrailEvent]
	cloudTrailChannels   sim.Store[CloudTrailChannel]
)

func registerCloudTrail(r *AWSRouter, srv *sim.Server) {
	cloudTrailTrails = sim.MakeStore[CloudTrailTrail](srv.DB(), "cloudtrail_trails")
	cloudTrailDeliveries = sim.MakeStore[CloudTrailDelivery](srv.DB(), "cloudtrail_deliveries")
	cloudTrailEvents = sim.MakeStore[CloudTrailEvent](srv.DB(), "cloudtrail_events")
	cloudTrailChannels = sim.MakeStore[CloudTrailChannel](srv.DB(), "cloudtrail_channels")
	registerCloudTrailDigests(srv)
	kvstore.StartSweeper(srv, "CloudTrail event history retention", storeSweepInterval, func(now time.Time) { cloudTrailSweepHistory(now) })

	for _, op := range []string{
		"CreateTrail", "DescribeTrails", "GetTrail", "UpdateTrail", "GetTrailStatus",
		"StartLogging", "StopLogging", "LookupEvents", "DeleteTrail", "ListTrails",
		"AddTags", "RemoveTags", "ListTags", "PutEventSelectors", "GetEventSelectors",
		"PutInsightSelectors", "GetInsightSelectors",
		"CreateChannel", "GetChannel", "ListChannels", "DeleteChannel",
	} {
		handler := handleCloudTrail(op)
		r.Register("CloudTrail_20131101."+op, handler)
		r.Register("com.amazonaws.cloudtrail.v20131101.CloudTrail_20131101."+op, handler)
	}
}

func handleCloudTrail(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch op {
		case "CreateTrail":
			handleCloudTrailCreateTrail(w, r)
		case "DescribeTrails":
			handleCloudTrailDescribeTrails(w, r)
		case "GetTrail":
			handleCloudTrailGetTrail(w, r)
		case "UpdateTrail":
			handleCloudTrailUpdateTrail(w, r)
		case "GetTrailStatus":
			handleCloudTrailGetTrailStatus(w, r)
		case "StartLogging":
			handleCloudTrailStartLogging(w, r)
		case "StopLogging":
			handleCloudTrailStopLogging(w, r)
		case "LookupEvents":
			handleCloudTrailLookupEvents(w, r)
		case "DeleteTrail":
			handleCloudTrailDeleteTrail(w, r)
		case "ListTrails":
			handleCloudTrailListTrails(w, r)
		case "PutInsightSelectors":
			handleCloudTrailPutInsightSelectors(w, r)
		case "GetInsightSelectors":
			handleCloudTrailGetInsightSelectors(w, r)
		case "CreateChannel":
			handleCloudTrailCreateChannel(w, r)
		case "GetChannel":
			handleCloudTrailGetChannel(w, r)
		case "ListChannels":
			handleCloudTrailListChannels(w, r)
		case "DeleteChannel":
			handleCloudTrailDeleteChannel(w, r)
		case "AddTags":
			handleCloudTrailAddTags(w, r)
		case "RemoveTags":
			handleCloudTrailRemoveTags(w, r)
		case "ListTags":
			handleCloudTrailListTags(w, r)
		case "PutEventSelectors":
			handleCloudTrailPutEventSelectors(w, r)
		case "GetEventSelectors":
			handleCloudTrailGetEventSelectors(w, r)
		default:
			cloudTrailError(w, "UnsupportedOperationException", "unsupported CloudTrail operation", http.StatusBadRequest)
		}
	}
}

func handleCloudTrailCreateTrail(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name         string
		S3BucketName string
		S3KeyPrefix  string
		TagsList     []EC2Tag
		cloudTrailTrailSettings
	}
	if !readAWSJSON(w, r, &req) {
		return
	}
	if req.Name == "" || req.S3BucketName == "" {
		cloudTrailError(w, "InvalidParameterException", "Name and S3BucketName are required", http.StatusBadRequest)
		return
	}
	account := iamRequestAccount(r)
	if _, exists := cloudTrailTrails.Get(cloudTrailTrailKey(account, req.Name)); exists {
		cloudTrailError(w, "TrailAlreadyExistsException", "Trail "+req.Name+" already exists for customer: "+account, http.StatusBadRequest)
		return
	}
	trail := CloudTrailTrail{
		Name:                       req.Name,
		S3BucketName:               req.S3BucketName,
		S3KeyPrefix:                strings.Trim(req.S3KeyPrefix, "/"),
		ARN:                        cloudTrailARN(account, req.Name),
		HomeRegion:                 awsRegion(),
		CreatedAt:                  time.Now().UTC().Format(time.RFC3339),
		Tags:                       req.TagsList,
		IncludeGlobalServiceEvents: true,
	}
	if code, message, status := req.apply(&trail); code != "" {
		cloudTrailError(w, code, message, status)
		return
	}
	if code, message, status := cloudTrailOrganizationProblem(trail); code != "" {
		cloudTrailError(w, code, message, status)
		return
	}
	if code, message, status := cloudTrailDeliveryProblem(trail); code != "" {
		cloudTrailError(w, code, message, status)
		return
	}
	cloudTrailTrails.Put(trail.key(), trail)
	resp := cloudTrailSummary(trail)
	delete(resp, "HomeRegion")
	delete(resp, "HasCustomEventSelectors")
	delete(resp, "HasInsightSelectors")
	writeAWSJSON(w, http.StatusOK, resp)
}

func handleCloudTrailDescribeTrails(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TrailNameList []string
	}
	if !readAWSJSON(w, r, &req) {
		return
	}
	trails := make([]map[string]any, 0)
	if len(req.TrailNameList) > 0 {
		for _, name := range req.TrailNameList {
			if trail, ok := findCloudTrail(r, name); ok {
				trails = append(trails, cloudTrailSummary(trail))
			}
		}
	} else {
		for _, trail := range cloudTrailTrailsOf(iamRequestAccount(r)) {
			trails = append(trails, cloudTrailSummary(trail))
		}
	}
	writeAWSJSON(w, http.StatusOK, map[string]any{"trailList": trails})
}

func handleCloudTrailGetTrail(w http.ResponseWriter, r *http.Request) {
	trail, ok := cloudTrailTrailFromJSON(w, r)
	if !ok {
		return
	}
	writeAWSJSON(w, http.StatusOK, map[string]any{"Trail": cloudTrailSummary(trail)})
}

func handleCloudTrailUpdateTrail(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name         string
		S3BucketName string
		S3KeyPrefix  *string
		cloudTrailTrailSettings
	}
	if !readAWSJSON(w, r, &req) {
		return
	}
	trail, ok := findCloudTrail(r, req.Name)
	if !ok {
		cloudTrailError(w, "TrailNotFoundException", "Trail not found", http.StatusNotFound)
		return
	}
	if cloudTrailRefuseMember(w, r, trail) {
		return
	}
	if req.S3BucketName != "" {
		trail.S3BucketName = req.S3BucketName
	}
	if req.S3KeyPrefix != nil {
		trail.S3KeyPrefix = strings.Trim(*req.S3KeyPrefix, "/")
	}
	if code, message, status := req.apply(&trail); code != "" {
		cloudTrailError(w, code, message, status)
		return
	}
	if code, message, status := cloudTrailOrganizationProblem(trail); code != "" {
		cloudTrailError(w, code, message, status)
		return
	}
	if code, message, status := cloudTrailDeliveryProblem(trail); code != "" {
		cloudTrailError(w, code, message, status)
		return
	}
	cloudTrailTrails.Put(trail.key(), trail)
	cloudTrailOpenDigestChain(trail)
	// UpdateTrailResponse has no HomeRegion member.
	resp := cloudTrailSummary(trail)
	delete(resp, "HomeRegion")
	delete(resp, "HasCustomEventSelectors")
	delete(resp, "HasInsightSelectors")
	writeAWSJSON(w, http.StatusOK, resp)
}

func handleCloudTrailGetTrailStatus(w http.ResponseWriter, r *http.Request) {
	trail, ok := cloudTrailTrailFromJSON(w, r)
	if !ok {
		return
	}
	resp := map[string]any{"IsLogging": trail.Logging}
	if delivery, ok := cloudTrailDeliveries.Get(trail.key()); ok {
		attempt := delivery.LatestDeliveryAttempt
		if attempt == "" {
			attempt = delivery.LatestDelivery
		}
		if attempt != "" {
			resp["LatestDeliveryAttemptTime"] = attempt
		}
		if delivery.LatestDelivery != "" {
			resp["LatestDeliveryTime"] = cloudTrailEpochSeconds(delivery.LatestDelivery)
			resp["LatestDeliveryAttemptSucceeded"] = delivery.LatestDelivery
		}
		if delivery.LatestDeliveryError != "" {
			resp["LatestDeliveryError"] = delivery.LatestDeliveryError
		}
		if delivery.LatestNotification != "" {
			resp["LatestNotificationTime"] = cloudTrailEpochSeconds(delivery.LatestNotification)
		}
		if delivery.LatestNotificationError != "" {
			resp["LatestNotificationError"] = delivery.LatestNotificationError
		}
		if delivery.LatestCloudWatchLogsDelivery != "" {
			resp["LatestCloudWatchLogsDeliveryTime"] = cloudTrailEpochSeconds(delivery.LatestCloudWatchLogsDelivery)
		}
		if delivery.LatestCloudWatchLogsDeliveryError != "" {
			resp["LatestCloudWatchLogsDeliveryError"] = delivery.LatestCloudWatchLogsDeliveryError
		}
		if delivery.LatestDigestDelivery != "" {
			resp["LatestDigestDeliveryTime"] = cloudTrailEpochSeconds(delivery.LatestDigestDelivery)
		}
		if delivery.LatestDigestDeliveryError != "" {
			resp["LatestDigestDeliveryError"] = delivery.LatestDigestDeliveryError
		}
	}
	writeAWSJSON(w, http.StatusOK, resp)
}

func handleCloudTrailStartLogging(w http.ResponseWriter, r *http.Request) {
	trail, ok := cloudTrailTrailFromJSON(w, r)
	if !ok || cloudTrailRefuseMember(w, r, trail) {
		return
	}
	trail.Logging = true
	cloudTrailTrails.Put(trail.key(), trail)
	cloudTrailOpenDigestChain(trail)
	writeAWSJSON(w, http.StatusOK, map[string]any{})
}

func handleCloudTrailStopLogging(w http.ResponseWriter, r *http.Request) {
	trail, ok := cloudTrailTrailFromJSON(w, r)
	if !ok || cloudTrailRefuseMember(w, r, trail) {
		return
	}
	// cloudtrail-digest-file-structure has the final digest cover the events
	// "up to and including the StopLogging event", so the trail logs its own
	// StopLogging before it stops.
	key := trail.key()
	cloudTrailAfterRecord(r, func() {
		trail, ok := cloudTrailTrails.Get(key)
		if !ok || !trail.Logging {
			return
		}
		trail.Logging = false
		cloudTrailTrails.Put(key, trail)
		cloudTrailFinishDigestChain(trail)
	})
	writeAWSJSON(w, http.StatusOK, map[string]any{})
}

func handleCloudTrailLookupEvents(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LookupAttributes []cloudTrailLookupAttribute
		MaxResults       int
		NextToken        string
		StartTime        *float64
		EndTime          *float64
	}
	if !readAWSJSON(w, r, &req) {
		return
	}
	for _, attr := range req.LookupAttributes {
		if !cloudTrailValidLookupKeys[attr.AttributeKey] {
			cloudTrailError(w, "InvalidLookupAttributesException",
				"Invalid lookup attribute key: "+attr.AttributeKey, http.StatusBadRequest)
			return
		}
	}
	// The cursor resumes within the ordered list, so an event recorded between
	// pages is neither duplicated nor skipped.
	now := time.Now()
	account := iamRequestAccount(r)
	history := cloudTrailEvents.Filter(func(event CloudTrailEvent) bool {
		return event.account() == account && cloudTrailInHistory(event, now)
	})
	matched := cloudTrailMatchedOrdered(history, req.LookupAttributes)
	// The window is inclusive, as in LookupEvents.
	matched = cloudTrailFilterTimeWindow(matched, req.StartTime, req.EndTime)
	pageSize := req.MaxResults
	if pageSize <= 0 || pageSize > 50 {
		pageSize = 50
	}

	start := 0
	if req.NextToken != "" {
		if curTime, curSeq, ok := cloudTrailDecodeToken(req.NextToken); ok {
			start = len(matched)
			for i, ev := range matched {
				if cloudTrailAfterCursor(ev, curTime, curSeq) {
					start = i
					break
				}
			}
		}
	}
	end := start + pageSize
	if end > len(matched) {
		end = len(matched)
	}

	page := make([]map[string]any, 0, end-start)
	for _, ev := range matched[start:end] {
		page = append(page, cloudTrailEventJSON(ev))
	}
	resp := map[string]any{"Events": page}
	if end < len(matched) && end > start {
		resp["NextToken"] = cloudTrailEncodeToken(matched[end-1])
	}
	writeAWSJSON(w, http.StatusOK, resp)
}

type cloudTrailLookupAttribute struct {
	AttributeKey   string
	AttributeValue string
}

// Order by descending (EventTime, Seq), a unique total order pagination
// cursors resume against. Match before sorting and parse each EventTime once:
// every page re-reads the whole history.
func cloudTrailMatchedOrdered(events []CloudTrailEvent, attrs []cloudTrailLookupAttribute) []CloudTrailEvent {
	type timed struct {
		event  CloudTrailEvent
		at     time.Time
		parsed bool
	}
	matched := make([]timed, 0, len(events))
	for _, ev := range events {
		if cloudTrailEventMatches(ev, attrs) {
			at, err := time.Parse(time.RFC3339, ev.EventTime)
			matched = append(matched, timed{event: ev, at: at, parsed: err == nil})
		}
	}
	sort.SliceStable(matched, func(i, j int) bool {
		left, right := matched[i], matched[j]
		if left.parsed && right.parsed && !left.at.Equal(right.at) {
			return left.at.After(right.at)
		}
		if left.event.EventTime != right.event.EventTime {
			return left.event.EventTime > right.event.EventTime
		}
		// Same second: newest record first.
		return left.event.Seq > right.event.Seq
	})
	ordered := make([]CloudTrailEvent, len(matched))
	for i, m := range matched {
		ordered[i] = m.event
	}
	return ordered
}

// Either bound may be nil; bounds arrive as epoch seconds.
func cloudTrailFilterTimeWindow(events []CloudTrailEvent, start, end *float64) []CloudTrailEvent {
	if start == nil && end == nil {
		return events
	}
	out := make([]CloudTrailEvent, 0, len(events))
	for _, ev := range events {
		t, err := time.Parse(time.RFC3339, ev.EventTime)
		if err != nil {
			continue
		}
		secs := float64(t.Unix())
		if start != nil && secs < *start {
			continue
		}
		if end != nil && secs > *end {
			continue
		}
		out = append(out, ev)
	}
	return out
}

// NextToken names the last-returned event by (EventTime, Seq). Events
// recorded mid-pagination sort before the cursor, so none is revisited or
// skipped.
func cloudTrailEncodeToken(ev CloudTrailEvent) string {
	return base64.RawURLEncoding.EncodeToString([]byte(ev.EventTime + "\x00" + strconv.FormatInt(ev.Seq, 10)))
}

func cloudTrailDecodeToken(token string) (eventTime string, seq int64, ok bool) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return "", 0, false
	}
	parts := strings.SplitN(string(raw), "\x00", 2)
	if len(parts) != 2 {
		return "", 0, false
	}
	seq, err = strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return "", 0, false
	}
	return parts[0], seq, true
}

func cloudTrailAfterCursor(ev CloudTrailEvent, curTime string, curSeq int64) bool {
	if ev.EventTime != curTime {
		return ev.EventTime < curTime
	}
	return ev.Seq < curSeq
}

func handleCloudTrailDeleteTrail(w http.ResponseWriter, r *http.Request) {
	trail, ok := cloudTrailTrailFromJSON(w, r)
	if !ok || cloudTrailRefuseMember(w, r, trail) {
		return
	}
	cloudTrailTrails.Delete(trail.key())
	cloudTrailCloseDigestChains(trail)
	writeAWSJSON(w, http.StatusOK, map[string]any{})
}

func handleCloudTrailListTrails(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NextToken string
	}
	if !readAWSJSON(w, r, &req) {
		return
	}
	trails := make([]map[string]any, 0)
	for _, trail := range cloudTrailTrailsOf(iamRequestAccount(r)) {
		trails = append(trails, map[string]any{
			"TrailARN":   trail.ARN,
			"Name":       trail.Name,
			"HomeRegion": trail.HomeRegion,
		})
	}
	writeAWSJSON(w, http.StatusOK, map[string]any{"Trails": trails})
}

func handleCloudTrailPutInsightSelectors(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TrailName        string
		InsightSelectors []map[string]any
	}
	if !readAWSJSON(w, r, &req) {
		return
	}
	trail, ok := findCloudTrail(r, req.TrailName)
	if !ok {
		cloudTrailError(w, "TrailNotFoundException", "Trail not found", http.StatusNotFound)
		return
	}
	if cloudTrailRefuseMember(w, r, trail) {
		return
	}
	for _, sel := range req.InsightSelectors {
		insightType, _ := sel["InsightType"].(string)
		if insightType != "ApiCallRateInsight" && insightType != "ApiErrorRateInsight" {
			cloudTrailError(w, "InvalidInsightSelectorsException",
				"Invalid InsightType: "+insightType, http.StatusBadRequest)
			return
		}
	}
	trail.InsightSelectors = req.InsightSelectors
	cloudTrailTrails.Put(trail.key(), trail)
	writeAWSJSON(w, http.StatusOK, map[string]any{
		"TrailARN":         trail.ARN,
		"InsightSelectors": trail.InsightSelectors,
	})
}

func handleCloudTrailGetInsightSelectors(w http.ResponseWriter, r *http.Request) {
	trail, ok := cloudTrailTrailByTrailName(w, r)
	if !ok {
		return
	}
	resp := map[string]any{"TrailARN": trail.ARN}
	if len(trail.InsightSelectors) > 0 {
		resp["InsightSelectors"] = trail.InsightSelectors
	}
	writeAWSJSON(w, http.StatusOK, resp)
}

func handleCloudTrailCreateChannel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name         string
		Source       string
		Destinations []map[string]any
		Tags         []EC2Tag
	}
	if !readAWSJSON(w, r, &req) {
		return
	}
	if req.Name == "" || req.Source == "" || len(req.Destinations) == 0 {
		cloudTrailError(w, "InvalidParameterException",
			"Name, Source, and Destinations are required", http.StatusBadRequest)
		return
	}
	for _, ch := range cloudTrailChannels.List() {
		if ch.Name == req.Name {
			cloudTrailError(w, "ChannelAlreadyExistsException",
				"A channel with the specified name already exists", http.StatusBadRequest)
			return
		}
	}
	channel := CloudTrailChannel{
		ARN:          cloudTrailChannelARN(sim.NewUUID()),
		Name:         req.Name,
		Source:       req.Source,
		Destinations: req.Destinations,
		Tags:         req.Tags,
	}
	cloudTrailChannels.Put(channel.ARN, channel)
	resp := map[string]any{
		"ChannelArn":   channel.ARN,
		"Name":         channel.Name,
		"Source":       channel.Source,
		"Destinations": channel.Destinations,
	}
	if len(channel.Tags) > 0 {
		resp["Tags"] = channel.Tags
	}
	writeAWSJSON(w, http.StatusOK, resp)
}

func handleCloudTrailGetChannel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Channel string
	}
	if !readAWSJSON(w, r, &req) {
		return
	}
	channel, ok := findCloudTrailChannel(req.Channel)
	if !ok {
		cloudTrailError(w, "ChannelNotFoundException", "Channel not found", http.StatusNotFound)
		return
	}
	writeAWSJSON(w, http.StatusOK, map[string]any{
		"ChannelArn":   channel.ARN,
		"Name":         channel.Name,
		"Source":       channel.Source,
		"Destinations": channel.Destinations,
		"SourceConfig": map[string]any{"ApplyToAllRegions": true},
	})
}

func handleCloudTrailListChannels(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MaxResults int
		NextToken  string
	}
	if !readAWSJSON(w, r, &req) {
		return
	}
	channels := make([]map[string]any, 0)
	for _, ch := range cloudTrailChannels.List() {
		channels = append(channels, map[string]any{
			"ChannelArn": ch.ARN,
			"Name":       ch.Name,
		})
	}
	writeAWSJSON(w, http.StatusOK, map[string]any{"Channels": channels})
}

func handleCloudTrailDeleteChannel(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Channel string
	}
	if !readAWSJSON(w, r, &req) {
		return
	}
	channel, ok := findCloudTrailChannel(req.Channel)
	if !ok {
		cloudTrailError(w, "ChannelNotFoundException", "Channel not found", http.StatusNotFound)
		return
	}
	cloudTrailChannels.Delete(channel.ARN)
	writeAWSJSON(w, http.StatusOK, map[string]any{})
}

func findCloudTrailChannel(nameOrARN string) (CloudTrailChannel, bool) {
	if ch, ok := cloudTrailChannels.Get(nameOrARN); ok {
		return ch, true
	}
	for _, ch := range cloudTrailChannels.List() {
		if ch.Name == nameOrARN {
			return ch, true
		}
	}
	return CloudTrailChannel{}, false
}

func cloudTrailChannelARN(id string) string {
	return awsRegionalARN("cloudtrail", fmt.Sprintf("channel/%s", id))
}

func handleCloudTrailAddTags(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceId string
		TagsList   []EC2Tag
	}
	if !readAWSJSON(w, r, &req) {
		return
	}
	trail, ok := findCloudTrail(r, req.ResourceId)
	if !ok {
		cloudTrailError(w, "TrailNotFoundException", "Trail not found", http.StatusNotFound)
		return
	}
	if cloudTrailRefuseMember(w, r, trail) {
		return
	}
	trail.Tags = awsMergeTags(trail.Tags, req.TagsList)
	cloudTrailTrails.Put(trail.key(), trail)
	writeAWSJSON(w, http.StatusOK, map[string]any{})
}

func handleCloudTrailRemoveTags(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceId string
		TagsList   []EC2Tag
	}
	if !readAWSJSON(w, r, &req) {
		return
	}
	trail, ok := findCloudTrail(r, req.ResourceId)
	if !ok {
		cloudTrailError(w, "TrailNotFoundException", "Trail not found", http.StatusNotFound)
		return
	}
	if cloudTrailRefuseMember(w, r, trail) {
		return
	}
	remove := map[string]bool{}
	for _, tag := range req.TagsList {
		remove[tag.Key] = true
	}
	trail.Tags = awsRemoveTags(trail.Tags, remove)
	cloudTrailTrails.Put(trail.key(), trail)
	writeAWSJSON(w, http.StatusOK, map[string]any{})
}

func handleCloudTrailListTags(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceIdList []string
	}
	if !readAWSJSON(w, r, &req) {
		return
	}
	var out []map[string]any
	for _, resourceID := range req.ResourceIdList {
		trail, ok := findCloudTrail(r, resourceID)
		if !ok {
			continue
		}
		out = append(out, map[string]any{
			"ResourceId": trail.ARN,
			"TagsList":   trail.Tags,
		})
	}
	writeAWSJSON(w, http.StatusOK, map[string]any{"ResourceTagList": out})
}

func handleCloudTrailPutEventSelectors(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TrailName      string
		EventSelectors []map[string]any
	}
	if !readAWSJSON(w, r, &req) {
		return
	}
	trail, ok := findCloudTrail(r, req.TrailName)
	if !ok {
		cloudTrailError(w, "TrailNotFoundException", "Trail not found", http.StatusNotFound)
		return
	}
	if cloudTrailRefuseMember(w, r, trail) {
		return
	}
	trail.EventSelectors = req.EventSelectors
	cloudTrailTrails.Put(trail.key(), trail)
	writeAWSJSON(w, http.StatusOK, map[string]any{
		"TrailARN":       trail.ARN,
		"EventSelectors": trail.EventSelectors,
	})
}

func handleCloudTrailGetEventSelectors(w http.ResponseWriter, r *http.Request) {
	trail, ok := cloudTrailTrailByTrailName(w, r)
	if !ok {
		return
	}
	writeAWSJSON(w, http.StatusOK, map[string]any{
		"TrailARN":       trail.ARN,
		"EventSelectors": trail.EventSelectors,
	})
}

// The selector operations key the trail by TrailName, not Name.
func cloudTrailTrailByTrailName(w http.ResponseWriter, r *http.Request) (CloudTrailTrail, bool) {
	var req struct {
		TrailName string
	}
	if !readAWSJSON(w, r, &req) {
		return CloudTrailTrail{}, false
	}
	trail, ok := findCloudTrail(r, req.TrailName)
	if !ok {
		cloudTrailError(w, "TrailNotFoundException", "Trail not found", http.StatusNotFound)
		return CloudTrailTrail{}, false
	}
	return trail, true
}

func cloudTrailTrailFromJSON(w http.ResponseWriter, r *http.Request) (CloudTrailTrail, bool) {
	var req struct {
		Name string
	}
	if !readAWSJSON(w, r, &req) {
		return CloudTrailTrail{}, false
	}
	trail, ok := findCloudTrail(r, req.Name)
	if !ok {
		cloudTrailError(w, "TrailNotFoundException", "Trail not found", http.StatusNotFound)
		return CloudTrailTrail{}, false
	}
	return trail, true
}

// findCloudTrail finds the trail nameOrARN names among the caller's
// account's trails.
func findCloudTrail(r *http.Request, nameOrARN string) (CloudTrailTrail, bool) {
	account := iamRequestAccount(r)
	if trail, ok := cloudTrailTrails.Get(cloudTrailTrailKey(account, nameOrARN)); ok {
		return trail, true
	}
	for _, trail := range cloudTrailTrailsOf(account) {
		if trail.ARN == nameOrARN || trail.Name == nameOrARN {
			return trail, true
		}
	}
	return CloudTrailTrail{}, false
}

// cloudTrailTrailsOf lists the trails account sees: its own and the
// organization trails of the organization it belongs to, which
// cloudtrail-creating-trail-organization shows in every member account.
func cloudTrailTrailsOf(account string) []CloudTrailTrail {
	return cloudTrailTrails.Filter(func(trail CloudTrailTrail) bool {
		return trail.account() == account || trail.coversAccount(account)
	})
}

// coversAccount reports whether trail is an organization trail of the
// organization account belongs to.
func (trail CloudTrailTrail) coversAccount(account string) bool {
	return trail.IsOrganizationTrail && iamIsManagementAccount(trail.account()) && iamOrganizationMember(account)
}

// cloudTrailRefuseMember refuses a member account's change to an
// organization trail: cloudtrail-creating-trail-organization leaves those to
// the management account.
func cloudTrailRefuseMember(w http.ResponseWriter, r *http.Request, trail CloudTrailTrail) bool {
	if trail.account() == iamRequestAccount(r) {
		return false
	}
	cloudTrailError(w, "NotOrganizationMasterAccountException",
		"The request must be made from the management account of the organization that owns trail "+trail.ARN+".", http.StatusBadRequest)
	return true
}

// cloudTrailOrganizationProblem refuses an organization trail the
// organization cannot have, in the order
// cloudtrail-organization-trail-prepare lists the requirements: an
// organization the caller manages, all features, trusted access for
// CloudTrail and the management account's AWSServiceRoleForOrganizations.
func cloudTrailOrganizationProblem(trail CloudTrailTrail) (code, message string, status int) {
	if !trail.IsOrganizationTrail {
		return "", "", 0
	}
	account := trail.account()
	o, ok := orgOrg.Get(orgSingletonKey)
	if !ok || !iamOrganizationMember(account) {
		return "OrganizationsNotInUseException", "This account is not a member of an organization.", http.StatusNotFound
	}
	if o.MasterAccountId != account {
		return "NotOrganizationMasterAccountException", "This account is not the management account of an organization.", http.StatusBadRequest
	}
	if o.FeatureSet != "ALL" {
		return "OrganizationNotInAllFeaturesModeException", "This organization is not in all features mode.", http.StatusBadRequest
	}
	if _, ok := orgServiceAccess.Get("cloudtrail.amazonaws.com"); !ok {
		return "CloudTrailAccessNotEnabledException", "Trusted access for CloudTrail is not enabled in AWS Organizations.", http.StatusBadRequest
	}
	if _, ok := iamRolesIn(account).Get("AWSServiceRoleForOrganizations"); !ok {
		return "NoManagementAccountSLRExistsException", "The management account does not have the service-linked role AWSServiceRoleForOrganizations.", http.StatusForbidden
	}
	return "", "", 0
}

// cloudTrailTrailKey keys a trail by its name within the simulator's own
// account and by account and name in a member account: a trail's name is
// unique only within its account and Region.
func cloudTrailTrailKey(account, name string) string {
	if account == awsAccountID() {
		return name
	}
	return account + "/" + name
}

func (trail CloudTrailTrail) key() string {
	return cloudTrailTrailKey(trail.account(), trail.Name)
}

// account reads the trail's account out of its ARN,
// arn:aws:cloudtrail:<region>:<account>:trail/<name>.
func (trail CloudTrailTrail) account() string {
	if parts := strings.SplitN(trail.ARN, ":", 6); len(parts) == 6 && parts[4] != "" {
		return parts[4]
	}
	return awsAccountID()
}

// cloudTrailSummary is the trail as the Trail shape describes it; CreateTrail
// and UpdateTrail answer the same members but HomeRegion and the selector
// flags.
func cloudTrailSummary(trail CloudTrailTrail) map[string]any {
	resp := map[string]any{
		"Name":                       trail.Name,
		"S3BucketName":               trail.S3BucketName,
		"TrailARN":                   trail.ARN,
		"HomeRegion":                 trail.HomeRegion,
		"IncludeGlobalServiceEvents": trail.IncludeGlobalServiceEvents,
		"IsMultiRegionTrail":         trail.IsMultiRegionTrail,
		"LogFileValidationEnabled":   trail.LogFileValidationEnabled,
		"IsOrganizationTrail":        trail.IsOrganizationTrail,
		"HasCustomEventSelectors":    len(trail.EventSelectors) > 0,
		"HasInsightSelectors":        len(trail.InsightSelectors) > 0,
		"RecursiveLogging":           !trail.RecursiveLoggingDisabled,
	}
	optional := map[string]string{
		"S3KeyPrefix": trail.S3KeyPrefix, "KmsKeyId": trail.KmsKeyId,
		"CloudWatchLogsLogGroupArn": trail.CloudWatchLogsLogGroupArn, "CloudWatchLogsRoleArn": trail.CloudWatchLogsRoleArn,
	}
	for name, value := range optional {
		if value != "" {
			resp[name] = value
		}
	}
	if trail.SnsTopicName != "" {
		resp["SnsTopicName"] = trail.SnsTopicName
		resp["SnsTopicARN"] = cloudTrailTopicARN(trail)
	}
	return resp
}

func cloudTrailARN(account, name string) string {
	return awsARNOf("cloudtrail", awsRegion(), account, fmt.Sprintf("trail/%s", name))
}

type cloudTrailAfterRecordKey struct{}

// cloudTrailRecording gives r a slot for the work its handler runs once the
// recorder has recorded the call's own event; run does that work.
func cloudTrailRecording(r *http.Request) (recorded *http.Request, run func()) {
	var after []func()
	recorded = r.WithContext(context.WithValue(r.Context(), cloudTrailAfterRecordKey{}, &after))
	return recorded, func() {
		for _, f := range after {
			f()
		}
	}
}

// cloudTrailAfterRecord runs f once r's event is recorded, or at once for a
// request no recorder watches.
func cloudTrailAfterRecord(r *http.Request, f func()) {
	if after, ok := r.Context().Value(cloudTrailAfterRecordKey{}).(*[]func()); ok {
		*after = append(*after, f)
		return
	}
	f()
}

// The handler has consumed r.Body, so reqBody carries the buffered payload
// for extracting resources[]. A call IAM refused (permitted false) records its
// errorCode with null parameters, as the AccessDenied record of
// lambda-logging-using-cloudtrail shows.
func cloudTrailRecordAPICall(srv *sim.Server, r *http.Request, permitted bool, reqBody []byte, status int, respHeaders http.Header, respBody []byte) {
	if cloudTrailEvents == nil || status >= 500 {
		return
	}
	eventName := awsRequestOperationName(r)
	if eventName == "" {
		return
	}
	source, ok := awsEventSource(r)
	errorCode, errorMessage := cloudTrailErrorFields(status, respHeaders, respBody)
	if ok {
		awsUsageRecordCall(source, eventName, errorCode, cloudTrailAccessKeyID(r) != "")
	}
	// CloudTrail does not log its own LookupEvents, which would grow the trail
	// under a paginating reader.
	if eventName == "LookupEvents" {
		return
	}
	if !ok {
		// An unmapped event source is a gap in awsEventSourceByTargetPrefix or
		// awsEventSourceByQueryVersion; log it rather than record a made-up source.
		logger := srv.Logger()
		logger.Warn().
			Str("event", eventName).
			Str("x-amz-target", r.Header.Get("X-Amz-Target")).
			Str("version", r.FormValue("Version")).
			Msg("cloudtrail: no eventSource mapping for service slice; event not recorded")
		return
	}
	if !cloudTrailShouldRecord(r, source, eventName) {
		return
	}
	request, response, elements := cloudTrailJSONElements(r, eventName, reqBody, status, respBody)
	if !elements {
		request, response, elements = cloudTrailQueryElements(r, eventName, reqBody, status, respBody)
	}
	readOnly := cloudTrailReadOnly(eventName)
	if readOnly {
		response = nil
	}
	if !permitted {
		request, response = nil, nil
	}
	request, response = cloudTrailElementLimit(request), cloudTrailElementLimit(response)
	cloudTrailRecordInAccounts(CloudTrailEvent{
		Elements:           elements,
		RequestParameters:  request,
		ResponseElements:   response,
		EventName:          eventName,
		EventSource:        source,
		AccessKeyId:        cloudTrailAccessKeyID(r),
		InvokedBy:          cloudTrailInvokedBy(r),
		ReadOnly:           readOnly,
		Resources:          cloudTrailResources(source, eventName, reqBody, r),
		ErrorCode:          errorCode,
		ErrorMessage:       errorMessage,
		RecipientAccountId: iamRequestAccount(r),
	}, reqBody)
}

// cloudTrailRecordInAccounts records ev in the caller's account and, for an
// event CloudTrail also delivers to another account, a copy there under one
// sharedEventID.
func cloudTrailRecordInAccounts(ev CloudTrailEvent, reqBody []byte) {
	others := cloudTrailAlsoDeliveredTo(ev, reqBody)
	if len(others) > 0 {
		ev.SharedEventID = sim.NewUUID()
	}
	cloudTrailRecord(ev)
	for _, account := range others {
		copied := ev
		copied.RecipientAccountId = account
		cloudTrailRecord(copied)
	}
}

// cloudTrailAlsoDeliveredTo lists the accounts beside the caller's that
// receive ev: organizations-cloudtrail.md.gz has CloudTrail deliver an
// invitation's AcceptHandshake to both the invited account and the
// organization's management account.
func cloudTrailAlsoDeliveredTo(ev CloudTrailEvent, reqBody []byte) []string {
	if ev.EventSource != "organizations.amazonaws.com" || ev.ErrorCode != "" {
		return nil
	}
	if ev.EventName == "AcceptHandshake" {
		return orgInvitationEventRecipients(ev.account(), reqBody)
	}
	return nil
}

type cloudTrailRESTEventNameFunc func(*http.Request, []byte) string
type cloudTrailRESTResourceFunc func(*http.Request, []byte) []CloudTrailResource

// The service-conformance gate reads this registry to measure REST services'
// operation coverage. Dynamic registrations are not captured.
var restRegisteredOps = map[string]map[string]bool{}

func restRegisterOp(source, op string) {
	if restRegisteredOps[source] == nil {
		restRegisteredOps[source] = map[string]bool{}
	}
	restRegisteredOps[source][op] = true
}

func cloudTrailRecordedREST(eventName, source string, resources cloudTrailRESTResourceFunc, handler http.HandlerFunc) http.HandlerFunc {
	restRegisterOp(source, eventName)
	return cloudTrailRecordedRESTDynamic(func(*http.Request, []byte) string { return eventName }, source, resources, handler)
}

func cloudTrailRecordedRESTDynamic(eventName cloudTrailRESTEventNameFunc, source string, resources cloudTrailRESTResourceFunc, handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := audit.CaptureBody(r, 0)
		// CloudTrail records no request the front end could not authenticate.
		if !awsRESTAuthenticate(w, r, source, body) {
			return
		}
		if source == "s3.amazonaws.com" {
			if _, serr := sigv4VerifyS3(r, nil); serr != nil {
				sigv4WriteS3Error(w, r, serr)
				return
			}
		}
		rec := &audit.Recorder{ResponseWriter: w, KeepBody: true}
		permitted := iamEnforceRESTRoute(rec, r, source)
		if permitted {
			handler(rec, r)
		}
		if cloudTrailEvents == nil || rec.Status() >= 500 {
			return
		}
		name := eventName(r, body)
		if name == "" {
			return
		}
		errorCode, errorMessage := cloudTrailErrorFields(rec.Status(), rec.Header(), rec.Body())
		awsUsageRecordCall(source, name, errorCode, cloudTrailAccessKeyID(r) != "")
		operation := name
		name = cloudTrailEventName(source, operation)
		if !cloudTrailShouldRecord(r, source, name) {
			return
		}
		ev := CloudTrailEvent{
			EventName:          name,
			EventSource:        source,
			AccessKeyId:        cloudTrailAccessKeyID(r),
			InvokedBy:          cloudTrailInvokedBy(r),
			ReadOnly:           cloudTrailReadOnly(name),
			ErrorCode:          errorCode,
			ErrorMessage:       errorMessage,
			RecipientAccountId: iamRequestAccount(r),
		}
		// The AccessDenied record of lambda-logging-using-cloudtrail carries
		// null parameters: a call IAM refused never reached the service.
		if _, read := cloudTrailRESTModelBySource[source]; read && !permitted {
			ev.Elements = true
		} else if read {
			var request, response json.RawMessage
			request, response, ev.Elements = cloudTrailRESTElements(r, source, operation, body, rec.Status(), rec.Header(), rec.Body())
			if ev.ReadOnly {
				response = nil
			}
			ev.RequestParameters, ev.ResponseElements = cloudTrailElementLimit(request), cloudTrailElementLimit(response)
		}
		if resources != nil {
			ev.Resources = resources(r, body)
		}
		cloudTrailRecordInAccounts(ev, body)
	}
}

func cloudTrailRESTResource(resourceType string, params ...string) cloudTrailRESTResourceFunc {
	return func(r *http.Request, _ []byte) []CloudTrailResource {
		for _, param := range params {
			if value := r.PathValue(param); value != "" {
				return []CloudTrailResource{{ResourceType: resourceType, ResourceName: cloudTrailShortName(value)}}
			}
		}
		return nil
	}
}

func cloudTrailErrorFields(status int, headers http.Header, body []byte) (string, string) {
	if status < 400 {
		return "", ""
	}
	code, _, _ := strings.Cut(headers.Get("X-Amzn-Query-Error"), ";")
	if code == "" {
		code = cleanCloudTrailErrorCode(headers.Get("X-Amzn-Errortype"))
	}
	var msg string
	if len(body) > 0 {
		var raw map[string]any
		if json.Unmarshal(body, &raw) == nil {
			if code == "" {
				code = cleanCloudTrailErrorCode(firstString(raw, "__type", "code", "Code"))
			}
			msg = firstString(raw, "message", "Message")
		}
		if code == "" || msg == "" {
			xmlCode, xmlMsg := cloudTrailXMLErrorFields(body)
			if code == "" {
				code = xmlCode
			}
			if msg == "" {
				msg = xmlMsg
			}
		}
	}
	return code, msg
}

func firstString(raw map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := raw[key].(string); ok {
			return value
		}
	}
	return ""
}

func cleanCloudTrailErrorCode(code string) string {
	code = strings.TrimSpace(code)
	if code == "" {
		return ""
	}
	if i := strings.Index(code, ":"); i >= 0 {
		code = code[:i]
	}
	if i := strings.LastIndex(code, "#"); i >= 0 {
		code = code[i+1:]
	}
	return code
}

func cloudTrailXMLErrorFields(body []byte) (string, string) {
	var envelope struct {
		Error struct {
			Code    string `xml:"Code"`
			Message string `xml:"Message"`
		} `xml:"Error"`
	}
	if err := xml.Unmarshal(body, &envelope); err == nil && (envelope.Error.Code != "" || envelope.Error.Message != "") {
		return envelope.Error.Code, envelope.Error.Message
	}
	var direct struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	if err := xml.Unmarshal(body, &direct); err == nil {
		return direct.Code, direct.Message
	}
	return "", ""
}

// Every recording path funnels through here so events share one shape.
func cloudTrailRecord(ev CloudTrailEvent) {
	if cloudTrailEvents == nil {
		return
	}
	ev.EventId = sim.NewUUID()
	ev.EventTime = time.Now().UTC().Format(time.RFC3339)
	ev.Seq = cloudTrailNextSeq()
	if ev.Username == "" && ev.InvokedBy == "" {
		ev.Username = "sockerless"
	}
	cloudTrailEvents.Put(ev.EventId, ev)
	cloudTrailDeliverEvent(ev)
	cloudTrailLakeIngest(ev)
}

// cloudTrailRecordServiceEvent records an event source publishes on its own,
// as the AwsServiceEvent entries of organizations-cloudtrail.md.gz show it.
func cloudTrailRecordServiceEvent(source, name string, details map[string]any) {
	cloudTrailRecord(CloudTrailEvent{EventName: name, EventSource: source, InvokedBy: source,
		EventType: "AwsServiceEvent", ServiceEventDetails: details})
}

// Empty for an unsigned request; CloudTrail omits AccessKeyId for anonymous
// and service-invoked calls too.
func cloudTrailAccessKeyID(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	i := strings.Index(auth, "Credential=")
	if i < 0 {
		return ""
	}
	cred := auth[i+len("Credential="):]
	if j := strings.IndexAny(cred, "/,"); j >= 0 {
		return cred[:j]
	}
	return cred
}

// AWS sets its own readOnly flag by the operation's verb.
func cloudTrailReadOnly(eventName string) bool {
	for _, p := range []string{
		"Describe", "Get", "List", "Lookup", "BatchGet", "Search", "Scan",
		"Query", "View", "Estimate", "Filter", "Head", "Check", "Validate",
	} {
		if strings.HasPrefix(eventName, p) {
			return true
		}
	}
	return false
}

// CloudTrail never returns data events from LookupEvents, so the recorder
// skips the operations each service declares as data events through
// cloudTrailDeclareDataEvents; everything else is a management event.
var cloudTrailDataEventOps = map[string]map[string]bool{}

// cloudTrailUnloggedOps are the operations a service's guide leaves off the
// actions CloudTrail logs for it.
var cloudTrailUnloggedOps = map[string]map[string]bool{}

func cloudTrailDeclareUnlogged(source string, ops ...string) {
	m := cloudTrailUnloggedOps[source]
	if m == nil {
		m = map[string]bool{}
		cloudTrailUnloggedOps[source] = m
	}
	for _, op := range ops {
		m[op] = true
	}
}

// Call it from a service's register function, beside its r.Register calls.
func cloudTrailDeclareDataEvents(source string, ops ...string) {
	m := cloudTrailDataEventOps[source]
	if m == nil {
		m = map[string]bool{}
		cloudTrailDataEventOps[source] = m
	}
	for _, op := range ops {
		m[op] = true
	}
}

func cloudTrailIsDataEvent(source, eventName string) bool {
	return cloudTrailDataEventOps[source][eventName]
}

// LookupEvents serves only authenticated management events, so an
// unauthenticated request such as a bare healthcheck `GET /` records nothing.
func cloudTrailShouldRecord(r *http.Request, source, eventName string) bool {
	if cloudTrailAccessKeyID(r) == "" {
		return false
	}
	return !cloudTrailIsDataEvent(source, eventName) && !cloudTrailUnloggedOps[source][eventName]
}

func awsRequestOperationName(r *http.Request) string {
	if target := r.Header.Get("X-Amz-Target"); target != "" {
		if idx := strings.LastIndex(target, "."); idx >= 0 {
			return target[idx+1:]
		}
		return target
	}
	if err := r.ParseForm(); err == nil {
		return r.FormValue("Action")
	}
	return ""
}

// Every prefix is distinct past the point sibling services diverge, so order
// does not matter.
var awsEventSourceByTargetPrefix = []struct{ prefix, source string }{
	{"com.amazonaws.cloudtrail", "cloudtrail.amazonaws.com"},
	{"CloudTrail_", "cloudtrail.amazonaws.com"},
	{"AmazonEC2ContainerServiceV", "ecs.amazonaws.com"},
	{"AmazonEC2ContainerRegistry", "ecr.amazonaws.com"},
	{"AmazonSQS", "sqs.amazonaws.com"},
	{"AmazonSSM", "ssm.amazonaws.com"},
	{"AWSBudgetServiceGateway", "budgets.amazonaws.com"},
	{"AWSOrganizationsV", "organizations.amazonaws.com"},
	{"AnyScaleFrontendService", "application-autoscaling.amazonaws.com"},
	{"AWSEvents", "events.amazonaws.com"},
	{"AWSGlue", "glue.amazonaws.com"},
	{"AWSStepFunctions", "states.amazonaws.com"},
	{"AWSWAF_", "wafv2.amazonaws.com"},
	{"CertificateManager", "acm.amazonaws.com"},
	{"ACMPrivateCA", "acm-pca.amazonaws.com"},
	{"CodeBuild_", "codebuild.amazonaws.com"},
	{"DynamoDB_", "dynamodb.amazonaws.com"},
	{"DynamoDBStreams_", "dynamodbstreams.amazonaws.com"},
	{"Firehose_", "firehose.amazonaws.com"},
	{"GraniteServiceVersion", "monitoring.amazonaws.com"},
	{"Kinesis_", "kinesis.amazonaws.com"},
	{"Logs_", "logs.amazonaws.com"},
	{"Route53AutoNaming", "servicediscovery.amazonaws.com"},
	{"TrentService", "kms.amazonaws.com"},
	{"secretsmanager", "secretsmanager.amazonaws.com"},
	{"AWSCognitoIdentityProviderService", "cognito-idp.amazonaws.com"},
	{"ServiceQuotasV20190624", "servicequotas.amazonaws.com"},
	{"PerformanceInsightsv20180227", "pi.amazonaws.com"},
}

// The SDK sends a Version unique per query-protocol service.
var awsEventSourceByQueryVersion = map[string]string{
	"2016-11-15": "ec2.amazonaws.com",
	"2011-01-01": "autoscaling.amazonaws.com",
	"2010-08-01": "monitoring.amazonaws.com",
	"2010-03-31": "sns.amazonaws.com",
	"2015-12-01": "elasticloadbalancing.amazonaws.com",
	"2014-10-31": "rds.amazonaws.com",
	"2010-05-08": "iam.amazonaws.com",
	"2011-06-15": "sts.amazonaws.com",
	"2015-02-02": "elasticache.amazonaws.com",
}

// Never guess: a wrong source silently breaks LookupEvents filtering, so an
// unmapped service returns ok=false.
func awsEventSource(r *http.Request) (string, bool) {
	if target := r.Header.Get("X-Amz-Target"); target != "" {
		for _, m := range awsEventSourceByTargetPrefix {
			if strings.HasPrefix(target, m.prefix) {
				return m.source, true
			}
		}
		return "", false
	}
	if src, ok := awsEventSourceByQueryVersion[r.FormValue("Version")]; ok {
		return src, true
	}
	return "", false
}

// The index rebuilds only when a trail is created, started, stopped or
// deleted.
var cloudTrailLoggingTrails sim.GenerationIndex[CloudTrailTrail]

func cloudTrailLoggingTrailKeys(trail CloudTrailTrail) []string {
	if !trail.Logging {
		return nil
	}
	return []string{"logging"}
}

func cloudTrailDeliverEvent(event CloudTrailEvent) {
	for _, trail := range cloudTrailLoggingTrails.LookupAll(cloudTrailTrails, "logging", cloudTrailLoggingTrailKeys) {
		if trail.account() != event.account() && !trail.coversAccount(event.account()) || !cloudTrailTrailReceives(trail, event) {
			continue
		}
		if _, ok := s3Buckets_.Get(trail.S3BucketName); !ok {
			continue
		}
		key, raw, err := cloudTrailDeliverTo(trail, event)
		if err == nil {
			cloudTrailRecordDigestLogFile(trail, event.account(), key, raw, event.EventTime)
		}
		cloudTrailDeliveries.Upsert(trail.key(), func(delivery *CloudTrailDelivery) {
			delivery.LatestDeliveryAttempt = event.EventTime
			delivery.LatestDeliveryError = ""
			if err != nil {
				delivery.LatestDeliveryError = err.Error()
				return
			}
			delivery.LatestDelivery = event.EventTime
		})
		if err == nil && trail.SnsTopicName != "" {
			notifyErr := cloudTrailNotify(trail, key)
			cloudTrailDeliveries.Upsert(trail.key(), func(delivery *CloudTrailDelivery) {
				delivery.LatestNotificationError = ""
				if notifyErr != nil {
					delivery.LatestNotificationError = notifyErr.Error()
					return
				}
				delivery.LatestNotification = event.EventTime
			})
		}
		if trail.CloudWatchLogsLogGroupArn != "" {
			logsErr := cloudTrailSendToLogs(trail, event)
			cloudTrailDeliveries.Upsert(trail.key(), func(delivery *CloudTrailDelivery) {
				delivery.LatestCloudWatchLogsDeliveryError = ""
				if logsErr != nil {
					delivery.LatestCloudWatchLogsDeliveryError = logsErr.Error()
					return
				}
				delivery.LatestCloudWatchLogsDelivery = event.EventTime
			})
		}
	}
}

// cloudTrailLogBody returns a log file's content and its gzip encoding.
func cloudTrailLogBody(event CloudTrailEvent) ([]byte, []byte, error) {
	payload := map[string]any{"Records": []map[string]any{cloudTrailEventRecord(event)}}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, err
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		_ = gz.Close()
		return nil, nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, nil, err
	}
	return raw, buf.Bytes(), nil
}

// Attributes AND together. An unsupported key never gets here
// (cloudTrailValidateLookupAttributes rejects it) and would match nothing.
func cloudTrailEventMatches(ev CloudTrailEvent, attrs []cloudTrailLookupAttribute) bool {
	for _, attr := range attrs {
		switch attr.AttributeKey {
		case "EventId":
			if ev.EventId != attr.AttributeValue {
				return false
			}
		case "EventName":
			if ev.EventName != attr.AttributeValue {
				return false
			}
		case "EventSource":
			if ev.EventSource != attr.AttributeValue {
				return false
			}
		case "Username":
			if ev.Username != attr.AttributeValue {
				return false
			}
		case "AccessKeyId":
			if ev.AccessKeyId != attr.AttributeValue {
				return false
			}
		case "ReadOnly":
			if (strings.EqualFold(attr.AttributeValue, "true")) != ev.ReadOnly {
				return false
			}
		case "ResourceName":
			if !cloudTrailHasResource(ev, func(r CloudTrailResource) bool {
				return r.ResourceName == attr.AttributeValue
			}) {
				return false
			}
		case "ResourceType":
			if !cloudTrailHasResource(ev, func(r CloudTrailResource) bool {
				return r.ResourceType == attr.AttributeValue
			}) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func cloudTrailHasResource(ev CloudTrailEvent, pred func(CloudTrailResource) bool) bool {
	for _, r := range ev.Resources {
		if pred(r) {
			return true
		}
	}
	return false
}

// Any other key is an InvalidLookupAttributesException.
var cloudTrailValidLookupKeys = map[string]bool{
	"EventId": true, "EventName": true, "ReadOnly": true, "Username": true,
	"ResourceType": true, "ResourceName": true, "EventSource": true, "AccessKeyId": true,
}

func cloudTrailEventJSON(ev CloudTrailEvent) map[string]any {
	resources := make([]map[string]any, 0, len(ev.Resources))
	for _, res := range ev.Resources {
		resources = append(resources, map[string]any{
			"ResourceType": res.ResourceType,
			"ResourceName": res.ResourceName,
		})
	}
	out := map[string]any{
		"EventId":     ev.EventId,
		"EventName":   ev.EventName,
		"EventSource": ev.EventSource,
		"EventTime":   cloudTrailEpochSeconds(ev.EventTime),
		"Username":    ev.Username,
		// Event.ReadOnly is a string on the wire.
		"ReadOnly":        strconv.FormatBool(ev.ReadOnly),
		"Resources":       resources,
		"CloudTrailEvent": cloudTrailEventRecordJSON(ev),
	}
	if ev.AccessKeyId != "" {
		out["AccessKeyId"] = ev.AccessKeyId
	}
	return out
}

// CloudTrail records the in-process caller as invokedBy and source address.
func cloudTrailInvokedBy(r *http.Request) string {
	if caller, ok := sim.CallerOf(r.Context()); ok && sim.InProcess(r) {
		return caller.Service
	}
	return ""
}

func cloudTrailEventRecordJSON(ev CloudTrailEvent) string {
	raw, _ := json.Marshal(cloudTrailEventRecord(ev))
	return string(raw)
}

func cloudTrailEventRecord(ev CloudTrailEvent) map[string]any {
	identity := map[string]any{}
	if cred, ok := iamTempCreds.Get(ev.AccessKeyId); ok && ev.AccessKeyId != "" && cred.RoleName != "" {
		// Record a role session as the assumed role, with the holding service when a
		// service made the call.
		identity["type"] = "AssumedRole"
		identity["arn"] = cred.PrincipalArn
		identity["accessKeyId"] = ev.AccessKeyId
		sessionAccount := iamArnAccount(cred.PrincipalArn)
		identity["accountId"] = sessionAccount
		if role, ok := iamRolesIn(sessionAccount).Get(cred.RoleName); ok {
			sessionContext := map[string]any{"sessionIssuer": map[string]any{
				"type": "Role", "arn": role.Arn, "principalId": role.RoleId, "userName": role.RoleName, "accountId": sessionAccount,
			}}
			if cred.SourceIdentity != "" {
				sessionContext["sourceIdentity"] = cred.SourceIdentity
			}
			identity["sessionContext"] = sessionContext
		}
		if ev.InvokedBy != "" {
			identity["invokedBy"] = ev.InvokedBy
		}
	} else if ev.InvokedBy != "" {
		identity["type"] = "AWSService"
		identity["invokedBy"] = ev.InvokedBy
	} else {
		identity["type"] = "IAMUser"
		identity["userName"] = ev.Username
		if ev.AccessKeyId != "" {
			identity["accessKeyId"] = ev.AccessKeyId
		}
	}
	resources := make([]map[string]any, 0, len(ev.Resources))
	for _, res := range ev.Resources {
		resources = append(resources, map[string]any{
			"resourceType": res.ResourceType,
			"resourceName": res.ResourceName,
		})
	}
	rec := map[string]any{
		"eventVersion":       "1.08",
		"userIdentity":       identity,
		"eventTime":          ev.EventTime,
		"eventSource":        ev.EventSource,
		"eventName":          ev.EventName,
		"awsRegion":          cloudTrailEventRegion(ev),
		"eventID":            ev.EventId,
		"eventType":          "AwsApiCall",
		"readOnly":           ev.ReadOnly,
		"resources":          resources,
		"recipientAccountId": ev.account(),
	}
	if ev.SharedEventID != "" {
		rec["sharedEventID"] = ev.SharedEventID
	}
	if ev.Elements {
		rec["requestParameters"] = cloudTrailRawOrNull(ev.RequestParameters)
		rec["responseElements"] = cloudTrailRawOrNull(ev.ResponseElements)
	}
	if ev.InvokedBy != "" {
		rec["sourceIPAddress"] = ev.InvokedBy
	}
	if ev.EventType == "AwsServiceEvent" {
		rec["userIdentity"] = map[string]any{"accountId": ev.account(), "invokedBy": ev.InvokedBy}
		rec["eventType"] = ev.EventType
		rec["userAgent"] = ev.InvokedBy
		rec["requestParameters"] = nil
		rec["responseElements"] = nil
		rec["managementEvent"] = true
		rec["serviceEventDetails"] = ev.ServiceEventDetails
	}
	// CloudTrail records a failed call's errorCode and errorMessage at the top
	// level.
	if ev.ErrorCode != "" {
		rec["errorCode"] = ev.ErrorCode
	}
	if ev.ErrorMessage != "" {
		rec["errorMessage"] = ev.ErrorMessage
	}
	return rec
}

func cloudTrailRawOrNull(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return raw
}

func cloudTrailEpochSeconds(value string) float64 {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return 0
	}
	return float64(t.UnixNano()) / float64(time.Second)
}

func readAWSJSON(w http.ResponseWriter, r *http.Request, out any) bool {
	if err := sim.ReadJSON(r, out); err != nil {
		cloudTrailError(w, "InvalidRequestException", "invalid JSON request: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func writeAWSJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func cloudTrailError(w http.ResponseWriter, code, message string, status int) {
	awsWriteError(w, awsErrorEnvelope{Protocol: awsJSON11, Model: "cloudtrail"}, status, code, message, "")
}
