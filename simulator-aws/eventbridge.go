package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
)

// Amazon EventBridge speaks AWS-JSON with X-Amz-Target: AWSEvents.<Operation>.

type EBRule struct {
	Name               string            `json:"Name"`
	Arn                string            `json:"Arn"`
	EventBusName       string            `json:"EventBusName,omitempty"`
	EventPattern       string            `json:"EventPattern,omitempty"`
	ScheduleExpression string            `json:"ScheduleExpression,omitempty"`
	State              string            `json:"State"`
	Description        string            `json:"Description,omitempty"`
	RoleArn            string            `json:"RoleArn,omitempty"`
	Tags               map[string]string `json:"-"`
	CreatedAt          int64             `json:"-"`
}

type EBEventBus struct {
	Name             string            `json:"Name"`
	Arn              string            `json:"Arn"`
	Description      string            `json:"Description,omitempty"`
	KmsKeyIdentifier string            `json:"KmsKeyIdentifier,omitempty"`
	DeadLetterConfig json.RawMessage   `json:"DeadLetterConfig,omitempty"`
	Policy           string            `json:"Policy,omitempty"`
	CreationTime     int64             `json:"CreationTime,omitempty"`
	LastModifiedTime int64             `json:"LastModifiedTime,omitempty"`
	Tags             map[string]string `json:"-"`
}

type EBTarget struct {
	ID        string `json:"Id"`
	Arn       string `json:"Arn"`
	RoleArn   string `json:"RoleArn,omitempty"`
	Input     string `json:"Input,omitempty"`
	InputPath string `json:"InputPath,omitempty"`
	// Stored raw so ListTargetsByRule returns what PutTargets received, which
	// aws_cloudwatch_event_target reads back.
	EcsParameters               json.RawMessage `json:"EcsParameters,omitempty"`
	InputTransformer            json.RawMessage `json:"InputTransformer,omitempty"`
	RetryPolicy                 json.RawMessage `json:"RetryPolicy,omitempty"`
	DeadLetterConfig            json.RawMessage `json:"DeadLetterConfig,omitempty"`
	SqsParameters               json.RawMessage `json:"SqsParameters,omitempty"`
	HttpParameters              json.RawMessage `json:"HttpParameters,omitempty"`
	BatchParameters             json.RawMessage `json:"BatchParameters,omitempty"`
	RunCommandParameters        json.RawMessage `json:"RunCommandParameters,omitempty"`
	KinesisParameters           json.RawMessage `json:"KinesisParameters,omitempty"`
	RedshiftDataParameters      json.RawMessage `json:"RedshiftDataParameters,omitempty"`
	SageMakerPipelineParameters json.RawMessage `json:"SageMakerPipelineParameters,omitempty"`
	AppSyncParameters           json.RawMessage `json:"AppSyncParameters,omitempty"`
}

type EBEventRecord struct {
	ID         string   `json:"id"`
	Source     string   `json:"source"`
	DetailType string   `json:"detail-type"`
	Detail     string   `json:"detail,omitempty"`
	Time       int64    `json:"time"`
	Resources  []string `json:"resources,omitempty"`
	ReplayName string   `json:"replay-name,omitempty"`
}

type EBArchive struct {
	ArchiveName      string `json:"ArchiveName"`
	ArchiveArn       string `json:"ArchiveArn"`
	EventSourceArn   string `json:"EventSourceArn"`
	Description      string `json:"Description,omitempty"`
	EventPattern     string `json:"EventPattern,omitempty"`
	RetentionDays    *int32 `json:"RetentionDays,omitempty"`
	State            string `json:"State"`
	StateReason      string `json:"StateReason,omitempty"`
	CreationTime     int64  `json:"CreationTime,omitempty"`
	EventCount       int64  `json:"EventCount"`
	SizeBytes        int64  `json:"SizeBytes"`
	KmsKeyIdentifier string `json:"KmsKeyIdentifier,omitempty"`
	OldestEventTime  int64  `json:"OldestEventTime,omitempty"`
}

type EBReplay struct {
	ReplayName            string         `json:"ReplayName"`
	ReplayArn             string         `json:"ReplayArn"`
	Description           string         `json:"Description,omitempty"`
	EventSourceArn        string         `json:"EventSourceArn"`
	EventStartTime        int64          `json:"EventStartTime,omitempty"`
	EventEndTime          int64          `json:"EventEndTime,omitempty"`
	EventLastReplayedTime int64          `json:"EventLastReplayedTime,omitempty"`
	ReplayStartTime       int64          `json:"ReplayStartTime,omitempty"`
	ReplayEndTime         int64          `json:"ReplayEndTime,omitempty"`
	State                 string         `json:"State"`
	StateReason           string         `json:"StateReason,omitempty"`
	Destination           map[string]any `json:"Destination,omitempty"`
}

var (
	ebBuses    sim.Store[EBEventBus]
	ebRules    sim.Store[EBRule]
	ebTargets  sim.Store[[]EBTarget]
	ebEvents   sim.Store[[]EBEventRecord]
	ebArchives sim.Store[EBArchive]
	ebReplays  sim.Store[EBReplay]
	// Keyed by archive, the event's time and its ID, so an archive's events
	// list in time order.
	ebArchivedEvents sim.PrefixStore[EBEventRecord]
)

func registerEventBridge(r *AWSRouter, srv *sim.Server) {
	ebBuses = sim.MakeStore[EBEventBus](srv.DB(), "eventbridge_buses")
	ebRules = sim.MakeStore[EBRule](srv.DB(), "eventbridge_rules")
	ebTargets = sim.MakeStore[[]EBTarget](srv.DB(), "eventbridge_targets")
	ebEvents = sim.MakeStore[[]EBEventRecord](srv.DB(), "eventbridge_events")
	ebArchives = sim.MakeStore[EBArchive](srv.DB(), "eventbridge_archives")
	ebReplays = sim.MakeStore[EBReplay](srv.DB(), "eventbridge_replays")
	ebArchivedEvents = sim.MakeStore[EBEventRecord](srv.DB(), "eventbridge_archived_events")

	r.Register("AWSEvents.CreateEventBus", handleEBCreateEventBus)
	r.Register("AWSEvents.DescribeEventBus", handleEBDescribeEventBus)
	r.Register("AWSEvents.ListEventBuses", handleEBListEventBuses)
	r.Register("AWSEvents.DeleteEventBus", handleEBDeleteEventBus)
	r.Register("AWSEvents.PutPermission", handleEBPutPermission)
	r.Register("AWSEvents.RemovePermission", handleEBRemovePermission)
	r.Register("AWSEvents.PutRule", handleEBPutRule)
	r.Register("AWSEvents.DescribeRule", handleEBDescribeRule)
	r.Register("AWSEvents.ListRules", handleEBListRules)
	r.Register("AWSEvents.ListRuleNamesByTarget", handleEBListRuleNamesByTarget)
	r.Register("AWSEvents.TestEventPattern", handleEBTestEventPattern)
	r.Register("AWSEvents.UpdateEventBus", handleEBUpdateEventBus)
	r.Register("AWSEvents.DeleteRule", handleEBDeleteRule)
	r.Register("AWSEvents.EnableRule", handleEBEnableRule)
	r.Register("AWSEvents.DisableRule", handleEBDisableRule)
	r.Register("AWSEvents.PutTargets", handleEBPutTargets)
	r.Register("AWSEvents.ListTargetsByRule", handleEBListTargetsByRule)
	r.Register("AWSEvents.RemoveTargets", handleEBRemoveTargets)
	r.Register("AWSEvents.PutEvents", handleEBPutEvents)
	r.Register("AWSEvents.TagResource", handleEBTagResource)
	r.Register("AWSEvents.UntagResource", handleEBUntagResource)
	r.Register("AWSEvents.ListTagsForResource", handleEBListTagsForResource)
	r.Register("AWSEvents.CreateArchive", handleEBCreateArchive)
	r.Register("AWSEvents.DescribeArchive", handleEBDescribeArchive)
	r.Register("AWSEvents.ListArchives", handleEBListArchives)
	r.Register("AWSEvents.DeleteArchive", handleEBDeleteArchive)
	r.Register("AWSEvents.StartReplay", handleEBStartReplay)
	r.Register("AWSEvents.DescribeReplay", handleEBDescribeReplay)
	r.Register("AWSEvents.ListReplays", handleEBListReplays)
	r.Register("AWSEvents.UpdateArchive", handleEBUpdateArchive)
	r.Register("AWSEvents.CancelReplay", handleEBCancelReplay)

	registerEventBridgeConnectivity(r, srv)
	registerEventBridgeDelivery(srv)

	for _, replay := range ebReplays.List() {
		switch replay.State {
		case "STARTING", "RUNNING", "CANCELLING":
			name := replay.ReplayName
			bg.Go(func() { ebRunReplay(name) })
		}
	}
}

func ebRuleArn(name string) string {
	return fmt.Sprintf("arn:aws:events:%s:%s:rule/%s", awsRegion(), awsAccountID(), name)
}

func ebRuleArnForBus(bus, name string) string {
	if ebBusName(bus) == "default" {
		return ebRuleArn(name)
	}
	return fmt.Sprintf("arn:aws:events:%s:%s:rule/%s/%s", awsRegion(), awsAccountID(), ebBusName(bus), name)
}

func ebBusArn(name string) string {
	return fmt.Sprintf("arn:aws:events:%s:%s:event-bus/%s", awsRegion(), awsAccountID(), ebBusName(name))
}

func ebArchiveArn(name string) string {
	return fmt.Sprintf("arn:aws:events:%s:%s:archive/%s", awsRegion(), awsAccountID(), name)
}

func ebReplayArn(name string) string {
	return fmt.Sprintf("arn:aws:events:%s:%s:replay/%s", awsRegion(), awsAccountID(), name)
}

// Accepts a name or an ARN.
func ebBusName(name string) string {
	if name == "" {
		return "default"
	}
	if strings.HasPrefix(name, "arn:") {
		if i := strings.Index(name, ":event-bus/"); i >= 0 {
			return name[i+len(":event-bus/"):]
		}
	}
	return name
}

func ebRuleKey(bus, name string) string {
	return ebBusName(bus) + "/" + name
}

func ebDefaultBus() EBEventBus {
	now := time.Now().Unix()
	return EBEventBus{
		Name:             "default",
		Arn:              ebBusArn("default"),
		CreationTime:     now,
		LastModifiedTime: now,
	}
}

func ebGetBus(name string) (EBEventBus, bool) {
	busName := ebBusName(name)
	if busName == "default" {
		if bus, ok := ebBuses.Get("default"); ok {
			return bus, true
		}
		bus := ebDefaultBus()
		ebBuses.Put("default", bus)
		return bus, true
	}
	return ebBuses.Get(busName)
}

func ebPutBus(bus EBEventBus) {
	if bus.Name == "" {
		bus.Name = "default"
	}
	if bus.Arn == "" {
		bus.Arn = ebBusArn(bus.Name)
	}
	now := time.Now().Unix()
	if bus.CreationTime == 0 {
		bus.CreationTime = now
	}
	bus.LastModifiedTime = now
	ebBuses.Put(bus.Name, bus)
}

func writeEBJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func handleEBCreateEventBus(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name             string                        `json:"Name"`
		Description      string                        `json:"Description"`
		KmsKeyIdentifier string                        `json:"KmsKeyIdentifier"`
		Tags             []struct{ Key, Value string } `json:"Tags"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Name == "" || req.Name == "default" {
		AWSError(w, "ValidationException", "custom event bus name is required", http.StatusBadRequest)
		return
	}
	if _, ok := ebBuses.Get(req.Name); ok {
		AWSError(w, "ResourceAlreadyExistsException", "Event bus already exists", http.StatusConflict)
		return
	}
	tags := map[string]string{}
	for _, tag := range req.Tags {
		tags[tag.Key] = tag.Value
	}
	bus := EBEventBus{
		Name:             req.Name,
		Arn:              ebBusArn(req.Name),
		Description:      req.Description,
		KmsKeyIdentifier: req.KmsKeyIdentifier,
		Tags:             tags,
	}
	ebPutBus(bus)
	writeEBJSON(w, http.StatusOK, map[string]any{
		"EventBusArn":      bus.Arn,
		"Description":      req.Description,
		"KmsKeyIdentifier": req.KmsKeyIdentifier,
	})
}

func handleEBDescribeEventBus(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"Name"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	bus, ok := ebGetBus(req.Name)
	if !ok {
		AWSError(w, "ResourceNotFoundException", "Event bus does not exist", http.StatusNotFound)
		return
	}
	writeEBJSON(w, http.StatusOK, bus)
}

func handleEBListEventBuses(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NamePrefix string `json:"NamePrefix"`
		Limit      int    `json:"Limit"`
		NextToken  string `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	_, _ = ebGetBus("default")
	buses := make([]EBEventBus, 0)
	for _, bus := range ebBuses.List() {
		if req.NamePrefix != "" && !strings.HasPrefix(bus.Name, req.NamePrefix) {
			continue
		}
		buses = append(buses, bus)
	}
	page, next, pageOK := awsKeyPage(w, ebBadToken, buses, func(it EBEventBus) string { return it.Name }, req.NextToken, req.Limit, 0)
	if !pageOK {
		return
	}
	out := map[string]any{"EventBuses": page}
	if next != "" {
		out["NextToken"] = next
	}
	writeEBJSON(w, http.StatusOK, out)
}

func handleEBDeleteEventBus(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"Name"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Name == "" || req.Name == "default" {
		AWSError(w, "ValidationException", "default event bus cannot be deleted", http.StatusBadRequest)
		return
	}
	if !ebBuses.Delete(req.Name) {
		AWSError(w, "ResourceNotFoundException", "Event bus does not exist", http.StatusNotFound)
		return
	}
	for _, rule := range ebRules.List() {
		if rule.EventBusName == req.Name {
			key := ebRuleKey(rule.EventBusName, rule.Name)
			ebRules.Delete(key)
			ebTargets.Delete(key)
		}
	}
	writeEBJSON(w, http.StatusOK, map[string]any{})
}

func handleEBPutPermission(w http.ResponseWriter, r *http.Request) {
	var req struct {
		EventBusName string         `json:"EventBusName"`
		StatementID  string         `json:"StatementId"`
		Action       string         `json:"Action"`
		Principal    string         `json:"Principal"`
		Policy       string         `json:"Policy"`
		Condition    map[string]any `json:"Condition"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	bus, ok := ebGetBus(req.EventBusName)
	if !ok {
		AWSError(w, "ResourceNotFoundException", "Event bus does not exist", http.StatusNotFound)
		return
	}
	if req.Policy != "" {
		var doc map[string]any
		if err := json.Unmarshal([]byte(req.Policy), &doc); err != nil {
			AWSError(w, "ValidationException", "Policy is not valid JSON: "+err.Error(), http.StatusBadRequest)
			return
		}
		bus.Policy = req.Policy
		ebPutBus(bus)
		writeEBJSON(w, http.StatusOK, map[string]any{})
		return
	}
	if req.StatementID == "" || req.Action == "" || req.Principal == "" {
		AWSError(w, "ValidationException", "StatementId, Action, and Principal are required", http.StatusBadRequest)
		return
	}
	policy, err := ebPolicyDocument(bus.Policy)
	if err != nil {
		AWSError(w, "InternalException", "Stored resource policy is not valid JSON: "+err.Error(), http.StatusInternalServerError)
		return
	}
	statements := ebPolicyStatements(policy)
	statement := map[string]any{
		"Sid":       req.StatementID,
		"Effect":    "Allow",
		"Principal": map[string]any{"AWS": req.Principal},
		"Action":    req.Action,
		"Resource":  bus.Arn,
	}
	if req.Condition != nil {
		statement["Condition"] = req.Condition
	}
	replaced := false
	for i, existing := range statements {
		if existing["Sid"] == req.StatementID {
			statements[i] = statement
			replaced = true
			break
		}
	}
	if !replaced {
		statements = append(statements, statement)
	}
	policy["Statement"] = statements
	body, _ := json.Marshal(policy)
	bus.Policy = string(body)
	ebPutBus(bus)
	writeEBJSON(w, http.StatusOK, map[string]any{})
}

func handleEBRemovePermission(w http.ResponseWriter, r *http.Request) {
	var req struct {
		EventBusName         string `json:"EventBusName"`
		StatementID          string `json:"StatementId"`
		RemoveAllPermissions bool   `json:"RemoveAllPermissions"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	bus, ok := ebGetBus(req.EventBusName)
	if !ok {
		AWSError(w, "ResourceNotFoundException", "Event bus does not exist", http.StatusNotFound)
		return
	}
	if req.RemoveAllPermissions {
		bus.Policy = ""
		ebPutBus(bus)
		writeEBJSON(w, http.StatusOK, map[string]any{})
		return
	}
	policy, err := ebPolicyDocument(bus.Policy)
	if err != nil {
		AWSError(w, "InternalException", "Stored resource policy is not valid JSON: "+err.Error(), http.StatusInternalServerError)
		return
	}
	filtered := make([]map[string]any, 0)
	for _, statement := range ebPolicyStatements(policy) {
		if statement["Sid"] != req.StatementID {
			filtered = append(filtered, statement)
		}
	}
	if len(filtered) == 0 {
		bus.Policy = ""
	} else {
		policy["Statement"] = filtered
		body, _ := json.Marshal(policy)
		bus.Policy = string(body)
	}
	ebPutBus(bus)
	writeEBJSON(w, http.StatusOK, map[string]any{})
}

func ebPolicyDocument(raw string) (map[string]any, error) {
	policy := map[string]any{
		"Version":   "2012-10-17",
		"Statement": []map[string]any{},
	}
	if raw == "" {
		return policy, nil
	}
	if err := json.Unmarshal([]byte(raw), &policy); err != nil {
		return nil, err
	}
	if _, ok := policy["Statement"]; !ok {
		policy["Statement"] = []map[string]any{}
	}
	return policy, nil
}

func ebPolicyStatements(policy map[string]any) []map[string]any {
	raw, ok := policy["Statement"]
	if !ok {
		return []map[string]any{}
	}
	switch v := raw.(type) {
	case []map[string]any:
		return v
	case []any:
		out := make([]map[string]any, 0, len(v))
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	case map[string]any:
		return []map[string]any{v}
	default:
		return []map[string]any{}
	}
}

func handleEBPutRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name               string                        `json:"Name"`
		EventBusName       string                        `json:"EventBusName"`
		EventPattern       string                        `json:"EventPattern"`
		ScheduleExpression string                        `json:"ScheduleExpression"`
		State              string                        `json:"State"`
		Description        string                        `json:"Description"`
		RoleArn            string                        `json:"RoleArn"`
		Tags               []struct{ Key, Value string } `json:"Tags"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Name == "" {
		AWSError(w, "ValidationException", "Name is required", http.StatusBadRequest)
		return
	}
	if req.EventPattern != "" {
		if err := ebValidateEventPattern(req.EventPattern); err != nil {
			AWSError(w, "InvalidEventPatternException", "Event pattern is not valid. Reason: "+err.Error(), http.StatusBadRequest)
			return
		}
	}
	if _, ok := ebGetBus(req.EventBusName); !ok {
		AWSError(w, "ResourceNotFoundException", "Event bus does not exist", http.StatusNotFound)
		return
	}
	if problem := ebRuleScheduleProblem(req.ScheduleExpression, req.EventPattern, req.EventBusName); problem != "" {
		AWSError(w, "ValidationException", problem, http.StatusBadRequest)
		return
	}
	state := req.State
	if state == "" {
		state = "ENABLED"
	}
	key := ebRuleKey(req.EventBusName, req.Name)
	rule := EBRule{
		Name:               req.Name,
		Arn:                ebRuleArnForBus(req.EventBusName, req.Name),
		EventBusName:       ebBusName(req.EventBusName),
		EventPattern:       req.EventPattern,
		ScheduleExpression: req.ScheduleExpression,
		State:              state,
		Description:        req.Description,
		RoleArn:            req.RoleArn,
		CreatedAt:          time.Now().Unix(),
	}
	if existing, ok := ebRules.Get(key); ok {
		rule.Tags = existing.Tags
		rule.CreatedAt = existing.CreatedAt
	}
	if len(req.Tags) > 0 {
		rule.Tags = map[string]string{}
		for _, tag := range req.Tags {
			rule.Tags[tag.Key] = tag.Value
		}
	}
	ebRules.Put(key, rule)
	writeEBJSON(w, http.StatusOK, map[string]string{"RuleArn": rule.Arn})
}

func handleEBDescribeRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name         string `json:"Name"`
		EventBusName string `json:"EventBusName"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	rule, ok := ebRules.Get(ebRuleKey(req.EventBusName, req.Name))
	if !ok {
		AWSError(w, "ResourceNotFoundException", "Rule does not exist", http.StatusNotFound)
		return
	}
	writeEBJSON(w, http.StatusOK, rule)
}

func handleEBListRules(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NamePrefix   string `json:"NamePrefix"`
		EventBusName string `json:"EventBusName"`
		Limit        int    `json:"Limit"`
		NextToken    string `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	bus := ebBusName(req.EventBusName)
	rules := make([]EBRule, 0)
	for _, rule := range ebRules.List() {
		if rule.EventBusName != bus {
			continue
		}
		if req.NamePrefix != "" && !strings.HasPrefix(rule.Name, req.NamePrefix) {
			continue
		}
		rules = append(rules, rule)
	}
	page, next, pageOK := awsKeyPage(w, ebBadToken, rules, func(it EBRule) string { return it.Name }, req.NextToken, req.Limit, 0)
	if !pageOK {
		return
	}
	out := map[string]any{"Rules": page}
	if next != "" {
		out["NextToken"] = next
	}
	writeEBJSON(w, http.StatusOK, out)
}

// A rule with several targets sharing the ARN is reported once.
func handleEBListRuleNamesByTarget(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TargetArn    string `json:"TargetArn"`
		EventBusName string `json:"EventBusName"`
		Limit        int    `json:"Limit"`
		NextToken    string `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.TargetArn == "" {
		AWSError(w, "ValidationException", "TargetArn is required", http.StatusBadRequest)
		return
	}
	bus := ebBusName(req.EventBusName)
	names := make([]string, 0)
	for _, rule := range ebRules.List() {
		if rule.EventBusName != bus {
			continue
		}
		targets, _ := ebTargets.Get(ebRuleKey(rule.EventBusName, rule.Name))
		for _, target := range targets {
			if target.Arn == req.TargetArn {
				names = append(names, rule.Name)
				break
			}
		}
	}
	page, next, pageOK := awsKeyPage(w, ebBadToken, names, func(it string) string { return it }, req.NextToken, req.Limit, 0)
	if !pageOK {
		return
	}
	out := map[string]any{"RuleNames": page}
	if next != "" {
		out["NextToken"] = next
	}
	writeEBJSON(w, http.StatusOK, out)
}

// Uses the same evaluator as PutEvents delivery, so true means a rule would
// fire. A malformed pattern is an InvalidEventPatternException.
func handleEBTestEventPattern(w http.ResponseWriter, r *http.Request) {
	var req struct {
		EventPattern string `json:"EventPattern"`
		Event        string `json:"Event"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.EventPattern == "" {
		AWSError(w, "ValidationException", "EventPattern is required", http.StatusBadRequest)
		return
	}
	if req.Event == "" {
		AWSError(w, "ValidationException", "Event is required", http.StatusBadRequest)
		return
	}
	if err := ebValidateEventPattern(req.EventPattern); err != nil {
		AWSError(w, "InvalidEventPatternException", "Event pattern is not valid. Reason: "+err.Error(), http.StatusBadRequest)
		return
	}
	var event map[string]any
	if err := json.Unmarshal([]byte(req.Event), &event); err != nil {
		AWSError(w, "InvalidEventPatternException", "Event is not valid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	result := ebEventPatternMatches(req.EventPattern, event)
	writeEBJSON(w, http.StatusOK, map[string]any{"Result": result})
}

func ebValidateEventPattern(patternJSON string) error {
	_, err := awsParsePattern(ebPatternDialect, patternJSON)
	return err
}

// Description, KmsKeyIdentifier and DeadLetterConfig are mutable.
func handleEBUpdateEventBus(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name             string          `json:"Name"`
		Description      *string         `json:"Description"`
		KmsKeyIdentifier *string         `json:"KmsKeyIdentifier"`
		DeadLetterConfig json.RawMessage `json:"DeadLetterConfig"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	bus, ok := ebGetBus(req.Name)
	if !ok {
		AWSError(w, "ResourceNotFoundException", "Event bus does not exist", http.StatusNotFound)
		return
	}
	if req.Description != nil {
		bus.Description = *req.Description
	}
	if req.KmsKeyIdentifier != nil {
		bus.KmsKeyIdentifier = *req.KmsKeyIdentifier
	}
	if len(req.DeadLetterConfig) > 0 {
		bus.DeadLetterConfig = req.DeadLetterConfig
	}
	ebPutBus(bus)
	out := map[string]any{
		"Arn":  bus.Arn,
		"Name": bus.Name,
	}
	if bus.Description != "" {
		out["Description"] = bus.Description
	}
	if bus.KmsKeyIdentifier != "" {
		out["KmsKeyIdentifier"] = bus.KmsKeyIdentifier
	}
	if len(bus.DeadLetterConfig) > 0 {
		out["DeadLetterConfig"] = bus.DeadLetterConfig
	}
	writeEBJSON(w, http.StatusOK, out)
}

func handleEBDeleteRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name         string `json:"Name"`
		EventBusName string `json:"EventBusName"`
		Force        bool   `json:"Force"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	key := ebRuleKey(req.EventBusName, req.Name)
	if _, ok := ebRules.Get(key); !ok {
		AWSError(w, "ResourceNotFoundException", "Rule does not exist", http.StatusNotFound)
		return
	}
	if targets, ok := ebTargets.Get(key); ok && len(targets) > 0 && !req.Force {
		AWSError(w, "ConcurrentModificationException", "Rule has targets", http.StatusConflict)
		return
	}
	ebRules.Delete(key)
	ebTargets.Delete(key)
	writeEBJSON(w, http.StatusOK, map[string]any{})
}

func handleEBEnableRule(w http.ResponseWriter, r *http.Request)  { ebSetRuleState(w, r, "ENABLED") }
func handleEBDisableRule(w http.ResponseWriter, r *http.Request) { ebSetRuleState(w, r, "DISABLED") }

func ebSetRuleState(w http.ResponseWriter, r *http.Request, state string) {
	var req struct {
		Name         string `json:"Name"`
		EventBusName string `json:"EventBusName"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	key := ebRuleKey(req.EventBusName, req.Name)
	if !ebRules.Update(key, func(rule *EBRule) { rule.State = state }) {
		AWSError(w, "ResourceNotFoundException", "Rule does not exist", http.StatusNotFound)
		return
	}
	writeEBJSON(w, http.StatusOK, map[string]any{})
}

func handleEBPutTargets(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Rule         string     `json:"Rule"`
		EventBusName string     `json:"EventBusName"`
		Targets      []EBTarget `json:"Targets"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	key := ebRuleKey(req.EventBusName, req.Rule)
	if _, ok := ebRules.Get(key); !ok {
		AWSError(w, "ResourceNotFoundException", "Rule does not exist", http.StatusNotFound)
		return
	}
	existing, _ := ebTargets.Get(key)
	byID := map[string]EBTarget{}
	for _, target := range existing {
		byID[target.ID] = target
	}
	for _, target := range req.Targets {
		if target.ID == "" || target.Arn == "" {
			writeEBJSON(w, http.StatusOK, map[string]any{
				"FailedEntryCount": 1,
				"FailedEntries": []map[string]string{{
					"TargetId":     target.ID,
					"ErrorCode":    "ValidationException",
					"ErrorMessage": "Target Id and Arn are required",
				}},
			})
			return
		}
		byID[target.ID] = target
	}
	out := make([]EBTarget, 0, len(byID))
	for _, target := range byID {
		out = append(out, target)
	}
	ebTargets.Put(key, out)
	writeEBJSON(w, http.StatusOK, map[string]any{"FailedEntryCount": 0, "FailedEntries": []any{}})
}

func handleEBListTargetsByRule(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Rule         string `json:"Rule"`
		EventBusName string `json:"EventBusName"`
		Limit        int    `json:"Limit"`
		NextToken    string `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	key := ebRuleKey(req.EventBusName, req.Rule)
	if _, ok := ebRules.Get(key); !ok {
		AWSError(w, "ResourceNotFoundException", "Rule does not exist", http.StatusNotFound)
		return
	}
	targets, _ := ebTargets.Get(key)
	if targets == nil {
		targets = []EBTarget{}
	}
	page, next, pageOK := awsKeyPage(w, ebBadToken, targets, func(it EBTarget) string { return it.ID }, req.NextToken, req.Limit, 0)
	if !pageOK {
		return
	}
	out := map[string]any{"Targets": page}
	if next != "" {
		out["NextToken"] = next
	}
	writeEBJSON(w, http.StatusOK, out)
}

func handleEBRemoveTargets(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Rule         string   `json:"Rule"`
		EventBusName string   `json:"EventBusName"`
		Ids          []string `json:"Ids"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	key := ebRuleKey(req.EventBusName, req.Rule)
	targets, _ := ebTargets.Get(key)
	remove := map[string]bool{}
	for _, id := range req.Ids {
		remove[id] = true
	}
	out := targets[:0]
	for _, target := range targets {
		if !remove[target.ID] {
			out = append(out, target)
		}
	}
	ebTargets.Put(key, out)
	writeEBJSON(w, http.StatusOK, map[string]any{"FailedEntryCount": 0, "FailedEntries": []any{}})
}

func handleEBPutEvents(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Entries []struct {
			Source       string   `json:"Source"`
			DetailType   string   `json:"DetailType"`
			Detail       string   `json:"Detail"`
			EventBusName string   `json:"EventBusName"`
			Resources    []string `json:"Resources"`
			Time         float64  `json:"Time"`
		} `json:"Entries"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	entries := make([]map[string]string, 0, len(req.Entries))
	failed := 0
	for _, entry := range req.Entries {
		// A Detail that is not a JSON object fails only its own entry, with
		// MalformedDetail.
		if entry.Detail != "" {
			var detailObj any
			if err := json.Unmarshal([]byte(entry.Detail), &detailObj); err != nil {
				failed++
				entries = append(entries, map[string]string{
					"ErrorCode":    "MalformedDetail",
					"ErrorMessage": "Detail is malformed.",
				})
				continue
			}
		}
		bus := ebBusName(entry.EventBusName)
		if _, ok := ebGetBus(bus); !ok {
			failed++
			entries = append(entries, map[string]string{
				"ErrorCode":    "ResourceNotFoundException",
				"ErrorMessage": "Event bus does not exist",
			})
			continue
		}
		at := time.Now()
		if entry.Time > 0 {
			at = time.Unix(int64(entry.Time), 0)
		}
		eventID := ebAcceptEvent(bus, entry.Source, entry.DetailType, entry.Detail, entry.Resources, at)
		entries = append(entries, map[string]string{"EventId": eventID})
	}
	writeEBJSON(w, http.StatusOK, map[string]any{"FailedEntryCount": failed, "Entries": entries})
}

// Archives the event and delivers it to the bus's matching rules.
func ebAcceptEvent(bus, source, detailType, detail string, resources []string, at time.Time) string {
	record := EBEventRecord{
		ID:         sim.NewUUID(),
		Source:     source,
		DetailType: detailType,
		Detail:     detail,
		Time:       at.Unix(),
		Resources:  resources,
	}
	events, _ := ebEvents.Get(bus)
	events = append(events, record)
	ebEvents.Put(bus, events)
	ebBus.Publish(bus, record)
	return record.ID
}

// An AWS service's event on the default bus.
func ebPutServiceEvent(source, detailType, detail string, resources []string) {
	ebAcceptEvent(ebBusName(""), source, detailType, detail, resources, time.Now())
}

// An archive keeps its events indefinitely unless RetentionDays bounds it, and
// a replayed event, which carries replay-name, never reaches an archive: the
// rule EventBridge manages for each archive matches only events without it.
func archiveEBEvent(bus string, record EBEventRecord) {
	if record.ReplayName != "" {
		return
	}
	sourceArn := ebBusArn(bus)
	for _, archive := range ebArchives.List() {
		if archive.EventSourceArn != sourceArn || archive.State != "ENABLED" {
			continue
		}
		if archive.EventPattern != "" && !ebEventPatternMatches(archive.EventPattern, ebBuildEvent(record)) {
			continue
		}
		ebArchivedEvents.Put(ebArchivedEventKey(archive.ArchiveName, record), record)
		ebArchives.Update(archive.ArchiveName, func(a *EBArchive) {
			a.EventCount++
			a.SizeBytes += int64(len(record.Detail))
			if a.OldestEventTime == 0 || record.Time < a.OldestEventTime {
				a.OldestEventTime = record.Time
			}
		})
		ebPruneArchive(archive.ArchiveName)
	}
}

func ebArchivedEventKey(archive string, record EBEventRecord) string {
	return fmt.Sprintf("%s/%020d/%s", archive, record.Time, record.ID)
}

func ebArchiveEvents(archive string) []sim.Keyed[EBEventRecord] {
	return ebArchivedEvents.ListPrefix(archive + "/")
}

// ebPruneArchive drops the events an archive's RetentionDays has aged out.
func ebPruneArchive(name string) {
	archive, ok := ebArchives.Get(name)
	if !ok || archive.RetentionDays == nil || *archive.RetentionDays <= 0 {
		return
	}
	cutoff := time.Now().Unix() - int64(*archive.RetentionDays)*86400
	if archive.OldestEventTime == 0 || archive.OldestEventTime >= cutoff {
		return
	}
	var count, size, oldest int64
	for _, kept := range ebArchiveEvents(name) {
		if kept.Item.Time < cutoff {
			ebArchivedEvents.Delete(kept.ID)
			continue
		}
		count++
		size += int64(len(kept.Item.Detail))
		if oldest == 0 || kept.Item.Time < oldest {
			oldest = kept.Item.Time
		}
	}
	ebArchives.Update(name, func(a *EBArchive) {
		a.EventCount, a.SizeBytes, a.OldestEventTime = count, size, oldest
	})
}

// The event object patterns match and InputPath / InputTransformer resolve
// against. PutEvents has already rejected a non-JSON Detail.
func ebBuildEvent(record EBEventRecord) map[string]any {
	var detailObj any
	if record.Detail != "" {
		_ = json.Unmarshal([]byte(record.Detail), &detailObj)
	}
	resources := make([]any, 0, len(record.Resources))
	for _, r := range record.Resources {
		resources = append(resources, r)
	}
	event := map[string]any{
		"version":     "0",
		"id":          record.ID,
		"detail-type": record.DetailType,
		"source":      record.Source,
		"account":     awsAccountID(),
		"time":        time.Unix(record.Time, 0).UTC().Format(time.RFC3339),
		"region":      awsRegion(),
		"resources":   resources,
		"detail":      detailObj,
	}
	if record.ReplayName != "" {
		event["replay-name"] = record.ReplayName
	}
	return event
}

// Simple paths such as $.a.b and $.a[0].b.
func ebJSONPath(root any, path string) (any, bool) {
	if !strings.HasPrefix(path, "$") {
		return nil, false
	}
	cur := root
	rest := strings.TrimPrefix(path, "$")
	for rest != "" {
		switch {
		case strings.HasPrefix(rest, "."):
			rest = rest[1:]
			i := strings.IndexAny(rest, ".[")
			key := rest
			if i >= 0 {
				key, rest = rest[:i], rest[i:]
			} else {
				rest = ""
			}
			m, ok := cur.(map[string]any)
			if !ok {
				return nil, false
			}
			if cur, ok = m[key]; !ok {
				return nil, false
			}
		case strings.HasPrefix(rest, "["):
			j := strings.Index(rest, "]")
			if j < 0 {
				return nil, false
			}
			idx, err := strconv.Atoi(rest[1:j])
			rest = rest[j+1:]
			arr, ok := cur.([]any)
			if err != nil || !ok || idx < 0 || idx >= len(arr) {
				return nil, false
			}
			cur = arr[idx]
		default:
			return nil, false
		}
	}
	return cur, true
}

// Input, InputPath and InputTransformer are mutually exclusive.
func ebApplyInput(target EBTarget, record EBEventRecord) string {
	if target.Input != "" {
		return target.Input
	}
	if target.InputPath == "" && len(target.InputTransformer) == 0 {
		event, _ := json.Marshal(ebBuildEvent(record))
		return string(event)
	}
	event := ebBuildEvent(record)
	if target.InputPath != "" {
		if v, ok := ebJSONPath(event, target.InputPath); ok {
			raw, _ := json.Marshal(v)
			return string(raw)
		}
		return "null"
	}
	var it struct {
		InputPathsMap map[string]string `json:"InputPathsMap"`
		InputTemplate string            `json:"InputTemplate"`
	}
	if json.Unmarshal(target.InputTransformer, &it) != nil || it.InputTemplate == "" {
		return record.Detail
	}
	out := it.InputTemplate
	for varName, jp := range it.InputPathsMap {
		val := ""
		if v, ok := ebJSONPath(event, jp); ok {
			if s, isStr := v.(string); isStr {
				val = s // Unquoted: AWS inserts a string into "<var>" bare.
			} else {
				raw, _ := json.Marshal(v)
				val = string(raw)
			}
		}
		out = strings.ReplaceAll(out, "<"+varName+">", val)
	}
	return out
}

// The pattern was validated when PutRule or CreateArchive stored it.
func ebEventPatternMatches(patternJSON string, event map[string]any) bool {
	pattern, err := awsParsePattern(ebPatternDialect, patternJSON)
	if err != nil {
		return false
	}
	return awsPatternMatches(pattern, event)
}

// lambdaFunctions is keyed by unqualified name, so drop any qualifier.
func ebLambdaNameFromARN(arn string) string {
	const marker = ":function:"
	i := strings.Index(arn, marker)
	if i < 0 {
		return ""
	}
	name := arn[i+len(marker):]
	if j := strings.Index(name, ":"); j >= 0 {
		name = name[:j]
	}
	return name
}

func handleEBCreateArchive(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ArchiveName      string `json:"ArchiveName"`
		EventSourceArn   string `json:"EventSourceArn"`
		Description      string `json:"Description"`
		EventPattern     string `json:"EventPattern"`
		RetentionDays    *int32 `json:"RetentionDays"`
		KmsKeyIdentifier string `json:"KmsKeyIdentifier"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.ArchiveName == "" || req.EventSourceArn == "" {
		AWSError(w, "ValidationException", "ArchiveName and EventSourceArn are required", http.StatusBadRequest)
		return
	}
	if req.EventPattern != "" {
		if err := ebValidateEventPattern(req.EventPattern); err != nil {
			AWSError(w, "InvalidEventPatternException", "Event pattern is not valid. Reason: "+err.Error(), http.StatusBadRequest)
			return
		}
	}
	if _, ok := ebArchives.Get(req.ArchiveName); ok {
		AWSError(w, "ResourceAlreadyExistsException", "Archive already exists", http.StatusConflict)
		return
	}
	if _, ok := ebBusByARN(req.EventSourceArn); !ok {
		AWSError(w, "ResourceNotFoundException", "Event source bus does not exist", http.StatusNotFound)
		return
	}
	now := time.Now().Unix()
	archive := EBArchive{
		ArchiveName:      req.ArchiveName,
		ArchiveArn:       ebArchiveArn(req.ArchiveName),
		EventSourceArn:   req.EventSourceArn,
		Description:      req.Description,
		EventPattern:     req.EventPattern,
		RetentionDays:    req.RetentionDays,
		State:            "ENABLED",
		CreationTime:     now,
		KmsKeyIdentifier: req.KmsKeyIdentifier,
	}
	ebArchives.Put(archive.ArchiveName, archive)
	writeEBJSON(w, http.StatusOK, map[string]any{
		"ArchiveArn":   archive.ArchiveArn,
		"CreationTime": archive.CreationTime,
		"State":        archive.State,
	})
}

func handleEBDescribeArchive(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ArchiveName string `json:"ArchiveName"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	ebPruneArchive(req.ArchiveName)
	archive, ok := ebArchives.Get(req.ArchiveName)
	if !ok {
		AWSError(w, "ResourceNotFoundException", "Archive does not exist", http.StatusNotFound)
		return
	}
	out := ebArchiveSummary(archive)
	out["ArchiveArn"] = archive.ArchiveArn
	for k, v := range map[string]string{
		"Description":      archive.Description,
		"EventPattern":     archive.EventPattern,
		"KmsKeyIdentifier": archive.KmsKeyIdentifier,
	} {
		if v != "" {
			out[k] = v
		}
	}
	writeEBJSON(w, http.StatusOK, out)
}

func handleEBListArchives(w http.ResponseWriter, r *http.Request) {
	ebListBySource(w, r, "Archives", ebArchives.List(), func(a EBArchive) (string, string, string) {
		return a.ArchiveName, a.EventSourceArn, a.State
	}, ebArchiveSummary)
}

// ArchiveArn, Description, EventPattern and KmsKeyIdentifier are
// describe-only.
func ebArchiveSummary(a EBArchive) map[string]any {
	out := map[string]any{
		"ArchiveName":    a.ArchiveName,
		"EventSourceArn": a.EventSourceArn,
		"State":          a.State,
		"EventCount":     a.EventCount,
		"SizeBytes":      a.SizeBytes,
	}
	if a.StateReason != "" {
		out["StateReason"] = a.StateReason
	}
	if a.RetentionDays != nil {
		out["RetentionDays"] = *a.RetentionDays
	}
	if a.CreationTime != 0 {
		out["CreationTime"] = a.CreationTime
	}
	return out
}

func handleEBDeleteArchive(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ArchiveName string `json:"ArchiveName"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if !ebArchives.Delete(req.ArchiveName) {
		AWSError(w, "ResourceNotFoundException", "Archive does not exist", http.StatusNotFound)
		return
	}
	for _, event := range ebArchiveEvents(req.ArchiveName) {
		ebArchivedEvents.Delete(event.ID)
	}
	writeEBJSON(w, http.StatusOK, map[string]any{})
}

// Pointers leave absent fields unchanged; a malformed EventPattern is an
// InvalidEventPatternException, as in CreateArchive.
func handleEBUpdateArchive(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ArchiveName      string  `json:"ArchiveName"`
		Description      *string `json:"Description"`
		EventPattern     *string `json:"EventPattern"`
		RetentionDays    *int32  `json:"RetentionDays"`
		KmsKeyIdentifier *string `json:"KmsKeyIdentifier"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.ArchiveName == "" {
		AWSError(w, "ValidationException", "ArchiveName is required", http.StatusBadRequest)
		return
	}
	if req.EventPattern != nil && *req.EventPattern != "" {
		if err := ebValidateEventPattern(*req.EventPattern); err != nil {
			AWSError(w, "InvalidEventPatternException", "Event pattern is not valid. Reason: "+err.Error(), http.StatusBadRequest)
			return
		}
	}
	archive, ok := ebArchives.Get(req.ArchiveName)
	if !ok {
		AWSError(w, "ResourceNotFoundException", "Archive does not exist", http.StatusNotFound)
		return
	}
	if req.Description != nil {
		archive.Description = *req.Description
	}
	if req.EventPattern != nil {
		archive.EventPattern = *req.EventPattern
	}
	if req.RetentionDays != nil {
		archive.RetentionDays = req.RetentionDays
	}
	if req.KmsKeyIdentifier != nil {
		archive.KmsKeyIdentifier = *req.KmsKeyIdentifier
	}
	ebArchives.Put(archive.ArchiveName, archive)
	out := map[string]any{
		"ArchiveArn":   archive.ArchiveArn,
		"CreationTime": archive.CreationTime,
		"State":        archive.State,
	}
	if archive.StateReason != "" {
		out["StateReason"] = archive.StateReason
	}
	writeEBJSON(w, http.StatusOK, out)
}

func handleEBStartReplay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ReplayName     string          `json:"ReplayName"`
		Description    string          `json:"Description"`
		EventSourceArn string          `json:"EventSourceArn"`
		EventStartTime json.RawMessage `json:"EventStartTime"`
		EventEndTime   json.RawMessage `json:"EventEndTime"`
		Destination    map[string]any  `json:"Destination"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.ReplayName == "" || req.EventSourceArn == "" || req.Destination == nil {
		AWSError(w, "ValidationException", "ReplayName, EventSourceArn, and Destination are required", http.StatusBadRequest)
		return
	}
	archive, ok := ebArchiveByARN(req.EventSourceArn)
	if !ok {
		AWSError(w, "ResourceNotFoundException", "Archive does not exist", http.StatusNotFound)
		return
	}
	startTime, err := ebParseJSONTime(req.EventStartTime)
	if err != nil {
		AWSError(w, "ValidationException", "EventStartTime is invalid", http.StatusBadRequest)
		return
	}
	endTime, err := ebParseJSONTime(req.EventEndTime)
	if err != nil {
		AWSError(w, "ValidationException", "EventEndTime is invalid", http.StatusBadRequest)
		return
	}
	if arn, _ := req.Destination["Arn"].(string); arn != archive.EventSourceArn {
		AWSError(w, "ValidationException", "Parameter Destination.Arn is not valid. Reason: Cross event bus replay is not permitted.", http.StatusBadRequest)
		return
	}
	ebPruneReplays()
	if _, ok := ebReplays.Get(req.ReplayName); ok {
		AWSError(w, "ResourceAlreadyExistsException", fmt.Sprintf("Replay %s already exists.", req.ReplayName), http.StatusBadRequest)
		return
	}
	if len(ebReplays.Filter(ebReplayActive)) >= ebMaxActiveReplays {
		AWSError(w, "LimitExceededException", "The requested resource exceeds the maximum number allowed.", http.StatusBadRequest)
		return
	}
	replay := EBReplay{
		ReplayName:      req.ReplayName,
		ReplayArn:       ebReplayArn(req.ReplayName),
		Description:     req.Description,
		EventSourceArn:  req.EventSourceArn,
		EventStartTime:  startTime,
		EventEndTime:    endTime,
		ReplayStartTime: time.Now().Unix(),
		State:           "STARTING",
		Destination:     req.Destination,
	}
	ebReplays.Put(replay.ReplayName, replay)
	bg.Go(func() { ebRunReplay(replay.ReplayName) })
	writeEBJSON(w, http.StatusOK, map[string]any{
		"ReplayArn":       replay.ReplayArn,
		"ReplayStartTime": replay.ReplayStartTime,
		"State":           replay.State,
	})
}

func handleEBDescribeReplay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ReplayName string `json:"ReplayName"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	ebPruneReplays()
	replay, ok := ebReplays.Get(req.ReplayName)
	if !ok {
		AWSError(w, "ResourceNotFoundException", "Replay does not exist", http.StatusNotFound)
		return
	}
	writeEBJSON(w, http.StatusOK, replay)
}

func handleEBListReplays(w http.ResponseWriter, r *http.Request) {
	ebPruneReplays()
	ebListBySource(w, r, "Replays", ebReplays.List(), func(rp EBReplay) (string, string, string) {
		return rp.ReplayName, rp.EventSourceArn, rp.State
	}, ebReplaySummary)
}

// ListArchives and ListReplays filter by the same three members and page the
// same way.
func ebListBySource[T any](w http.ResponseWriter, r *http.Request, member string, items []T,
	fields func(T) (name, source, state string), summary func(T) map[string]any) {
	var req struct {
		EventSourceArn string `json:"EventSourceArn"`
		NamePrefix     string `json:"NamePrefix"`
		State          string `json:"State"`
		Limit          int    `json:"Limit"`
		NextToken      string `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	matched := make([]T, 0, len(items))
	for _, item := range items {
		name, source, state := fields(item)
		if req.EventSourceArn != "" && source != req.EventSourceArn ||
			req.NamePrefix != "" && !strings.HasPrefix(name, req.NamePrefix) ||
			req.State != "" && state != req.State {
			continue
		}
		matched = append(matched, item)
	}
	nameOf := func(item T) string {
		name, _, _ := fields(item)
		return name
	}
	page, next, ok := awsKeyPage(w, ebBadToken, matched, nameOf, req.NextToken, req.Limit, 0)
	if !ok {
		return
	}
	summaries := make([]map[string]any, 0, len(page))
	for _, item := range page {
		summaries = append(summaries, summary(item))
	}
	out := map[string]any{member: summaries}
	if next != "" {
		out["NextToken"] = next
	}
	writeEBJSON(w, http.StatusOK, out)
}

// A STARTING or RUNNING replay moves to CANCELLING, and to CANCELLED once
// ebRunReplay stops at its next minute. Any other state is an
// IllegalStatusException.
func handleEBCancelReplay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ReplayName string `json:"ReplayName"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	var replay EBReplay
	cancelled := false
	if !ebReplays.Update(req.ReplayName, func(rp *EBReplay) {
		if rp.State == "STARTING" || rp.State == "RUNNING" {
			rp.State = "CANCELLING"
			cancelled = true
		}
		replay = *rp
	}) {
		AWSError(w, "ResourceNotFoundException", "Replay does not exist", http.StatusNotFound)
		return
	}
	if !cancelled {
		AWSError(w, "IllegalStatusException",
			fmt.Sprintf("Replay %s is not in a state from which it can be cancelled.", replay.ReplayName),
			http.StatusBadRequest)
		return
	}
	writeEBJSON(w, http.StatusOK, map[string]any{
		"ReplayArn": replay.ReplayArn,
		"State":     replay.State,
	})
}

// ReplayArn and Description are describe-only.
func ebReplaySummary(rp EBReplay) map[string]any {
	out := map[string]any{
		"ReplayName":     rp.ReplayName,
		"EventSourceArn": rp.EventSourceArn,
		"State":          rp.State,
	}
	if rp.StateReason != "" {
		out["StateReason"] = rp.StateReason
	}
	for k, v := range map[string]int64{
		"EventStartTime":        rp.EventStartTime,
		"EventEndTime":          rp.EventEndTime,
		"EventLastReplayedTime": rp.EventLastReplayedTime,
		"ReplayStartTime":       rp.ReplayStartTime,
		"ReplayEndTime":         rp.ReplayEndTime,
	} {
		if v != 0 {
			out[k] = v
		}
	}
	return out
}

func ebParseJSONTime(raw json.RawMessage) (int64, error) {
	var seconds float64
	if err := json.Unmarshal(raw, &seconds); err == nil {
		return int64(seconds), nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return 0, err
	}
	parsed, err := time.Parse(time.RFC3339, text)
	if err != nil {
		return 0, err
	}
	return parsed.Unix(), nil
}

func ebBusByARN(arn string) (EBEventBus, bool) {
	for _, bus := range ebBuses.List() {
		if bus.Arn == arn {
			return bus, true
		}
	}
	if arn == ebBusArn("default") {
		return ebGetBus("default")
	}
	return EBEventBus{}, false
}

func ebArchiveByARN(arn string) (EBArchive, bool) {
	for _, archive := range ebArchives.List() {
		if archive.ArchiveArn == arn {
			return archive, true
		}
	}
	return EBArchive{}, false
}

// eventbridge-archive.md.gz sets ten active replays per account and Region
// and deletes a replay 90 days on.
const (
	ebMaxActiveReplays = 10
	ebReplayLifetime   = 90 * 24 * time.Hour
)

func ebReplayActive(r EBReplay) bool {
	return r.State == "STARTING" || r.State == "RUNNING" || r.State == "CANCELLING"
}

func ebPruneReplays() {
	cutoff := time.Now().Add(-ebReplayLifetime).Unix()
	ebReplays.Prune(func(r EBReplay) bool { return !ebReplayActive(r) && r.ReplayStartTime < cutoff })
}

// ebRunReplay sends an archive's events back to its event bus by the time in
// each event, one minute of event time after another, each carrying the
// replay's name in replay-name and EventLastReplayedTime following the last
// minute sent. It stops at the next minute once CancelReplay asks, and a
// replay a restart interrupted resumes after the last minute it sent.
func ebRunReplay(name string) {
	replay, ok := ebReplays.Get(name)
	if !ok {
		return
	}
	archive, archiveOK := ebArchiveByARN(replay.EventSourceArn)
	bus, busOK := ebBusByARN(archive.EventSourceArn)
	if !archiveOK || !busOK {
		ebFinishReplay(name, "FAILED", "The archive or its event bus no longer exists.")
		return
	}
	if !ebReplayAdvance(name, func(r *EBReplay) { r.State = "RUNNING" }) {
		return
	}
	resumeAfter := int64(-1)
	if replay.EventLastReplayedTime != 0 {
		resumeAfter = replay.EventLastReplayedTime / 60
	}
	var events []EBEventRecord
	for _, kept := range ebArchiveEvents(archive.ArchiveName) {
		event := kept.Item
		if event.Time >= replay.EventStartTime && event.Time <= replay.EventEndTime && event.Time/60 > resumeAfter {
			events = append(events, event)
		}
	}
	only := ebReplayFilter(replay.Destination)
	for len(events) > 0 {
		minute := events[0].Time / 60
		n := 1
		for n < len(events) && events[n].Time/60 == minute {
			n++
		}
		batch := make([]EBEventRecord, n)
		for i, event := range events[:n] {
			event.ReplayName = name
			batch[i] = event
		}
		events = events[n:]
		ebBus.Replay(bus.Name, batch, only)
		last := batch[n-1].Time
		if !ebReplayAdvance(name, func(r *EBReplay) { r.EventLastReplayedTime = last }) {
			return
		}
	}
	ebFinishReplay(name, "COMPLETED", "")
}

// The rules FilterArns names, or every rule of the bus.
func ebReplayFilter(destination map[string]any) func(ebRoute) bool {
	rules := map[string]bool{}
	filterArns, _ := destination["FilterArns"].([]any)
	for _, filterArn := range filterArns {
		if s, ok := filterArn.(string); ok {
			rules[s] = true
		}
	}
	if len(rules) == 0 {
		return nil
	}
	return func(route ebRoute) bool { return rules[route.Rule.Arn] }
}

// ebReplayAdvance applies change to a replay still under way and reports
// whether it goes on; a replay CancelReplay asked to stop ends CANCELLED.
func ebReplayAdvance(name string, change func(*EBReplay)) bool {
	going := false
	ebReplays.Update(name, func(r *EBReplay) {
		switch r.State {
		case "STARTING", "RUNNING":
			change(r)
			going = true
		case "CANCELLING":
			r.State = "CANCELLED"
			r.ReplayEndTime = time.Now().Unix()
		}
	})
	return going
}

func ebFinishReplay(name, state, reason string) {
	ebReplays.Update(name, func(r *EBReplay) {
		if r.State == "CANCELLING" {
			state, reason = "CANCELLED", ""
		}
		r.State = state
		r.StateReason = reason
		r.ReplayEndTime = time.Now().Unix()
	})
}

func handleEBTagResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceARN string                        `json:"ResourceARN"`
		Tags        []struct{ Key, Value string } `json:"Tags"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if ebBusByARNUpdate(req.ResourceARN, func(bus *EBEventBus) {
		if bus.Tags == nil {
			bus.Tags = map[string]string{}
		}
		for _, tag := range req.Tags {
			bus.Tags[tag.Key] = tag.Value
		}
	}) {
		writeEBJSON(w, http.StatusOK, map[string]any{})
		return
	}
	if !ebRuleByARNUpdate(req.ResourceARN, func(rule *EBRule) {
		if rule.Tags == nil {
			rule.Tags = map[string]string{}
		}
		for _, tag := range req.Tags {
			rule.Tags[tag.Key] = tag.Value
		}
	}) {
		AWSError(w, "ResourceNotFoundException", "Resource does not exist", http.StatusNotFound)
		return
	}
	writeEBJSON(w, http.StatusOK, map[string]any{})
}

func handleEBUntagResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceARN string   `json:"ResourceARN"`
		TagKeys     []string `json:"TagKeys"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if ebBusByARNUpdate(req.ResourceARN, func(bus *EBEventBus) {
		for _, key := range req.TagKeys {
			delete(bus.Tags, key)
		}
	}) {
		writeEBJSON(w, http.StatusOK, map[string]any{})
		return
	}
	if !ebRuleByARNUpdate(req.ResourceARN, func(rule *EBRule) {
		for _, key := range req.TagKeys {
			delete(rule.Tags, key)
		}
	}) {
		AWSError(w, "ResourceNotFoundException", "Resource does not exist", http.StatusNotFound)
		return
	}
	writeEBJSON(w, http.StatusOK, map[string]any{})
}

func handleEBListTagsForResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceARN string `json:"ResourceARN"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	for _, bus := range ebBuses.List() {
		if bus.Arn != req.ResourceARN {
			continue
		}
		writeEBJSON(w, http.StatusOK, map[string]any{"Tags": ebTagsList(bus.Tags)})
		return
	}
	for _, rule := range ebRules.List() {
		if rule.Arn != req.ResourceARN {
			continue
		}
		writeEBJSON(w, http.StatusOK, map[string]any{"Tags": ebTagsList(rule.Tags)})
		return
	}
	AWSError(w, "ResourceNotFoundException", "Resource does not exist", http.StatusNotFound)
}

func ebTagsList(tags map[string]string) []map[string]string {
	out := make([]map[string]string, 0, len(tags))
	for k, v := range tags {
		out = append(out, map[string]string{"Key": k, "Value": v})
	}
	return out
}

func ebRuleByARNUpdate(arn string, fn func(*EBRule)) bool {
	for _, rule := range ebRules.List() {
		if rule.Arn == arn {
			return ebRules.Update(ebRuleKey(rule.EventBusName, rule.Name), fn)
		}
	}
	return false
}

func ebBusByARNUpdate(arn string, fn func(*EBEventBus)) bool {
	for _, bus := range ebBuses.List() {
		if bus.Arn == arn {
			fn(&bus)
			ebPutBus(bus)
			return true
		}
	}
	return false
}
