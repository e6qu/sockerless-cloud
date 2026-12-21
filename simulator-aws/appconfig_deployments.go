package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

type appconfigEvent struct {
	EventType   string
	TriggeredBy string
	Description string
	OccurredAt  time.Time
}

type appconfigDeployment struct {
	ApplicationID               string `json:"ApplicationId"`
	EnvironmentID               string `json:"EnvironmentId"`
	DeploymentStrategyID        string `json:"DeploymentStrategyId"`
	ConfigurationProfileID      string `json:"ConfigurationProfileId"`
	DeploymentNumber            int32
	ConfigurationName           string
	ConfigurationLocationURI    string `json:"ConfigurationLocationUri"`
	ConfigurationVersion        string
	Description                 string
	DeploymentDurationInMinutes int32
	GrowthType                  string
	GrowthFactor                float32
	FinalBakeTimeInMinutes      int32
	StartedAt                   time.Time
	// StoppedAt is when the deployment rolled back, by StopDeployment or by
	// a monitor's alarm; StopTrigger and StopDescription say which.
	StoppedAt       time.Time
	StopTrigger     string
	StopDescription string
	RevertedAt      time.Time
	KmsKeyArn       string
	KmsKeyID        string `json:"KmsKeyIdentifier"`
	VersionLabel    string
	// Content is the configuration data as the deployment read it from its
	// source, which later changes to the source do not reach.
	Content     []byte
	ContentType string
	ProfileType string
	// Applied are the extension associations in force when the deployment
	// started; PreStart the PRE_START_DEPLOYMENT actions StartDeployment ran,
	// and Invoked the actions each later event ran.
	Applied  []appconfigApplied
	PreStart []appconfigActionInvocation
	Invoked  []appconfigInvoked
}

func appconfigDeploymentKey(appID, envID string, number int32) string {
	return fmt.Sprintf("%s/%s/%010d", appID, envID, number)
}

type appconfigStep struct {
	at      time.Duration
	percent float64
}

// appconfigSteps lays out a deployment's growth: linear growth adds the growth
// factor at evenly spaced steps, exponential growth doubles it, G*(2^N), until
// every target has the configuration at the end of the deployment duration.
func appconfigSteps(d appconfigDeployment) []appconfigStep {
	duration := time.Duration(d.DeploymentDurationInMinutes) * time.Minute
	if duration == 0 {
		return []appconfigStep{{0, 100}}
	}
	g := float64(d.GrowthFactor)
	var percents []float64
	if d.GrowthType == "EXPONENTIAL" {
		for p := g; p < 100; p *= 2 {
			percents = append(percents, p)
		}
	} else {
		for k := 1; float64(k)*g < 100; k++ {
			percents = append(percents, float64(k)*g)
		}
	}
	percents = append(percents, 100)
	steps := make([]appconfigStep, len(percents))
	for i, p := range percents {
		steps[i] = appconfigStep{at: duration * time.Duration(i+1) / time.Duration(len(percents)), percent: p}
	}
	return steps
}

type appconfigStatus struct {
	State       string
	Percentage  float64
	Events      []appconfigEvent
	CompletedAt time.Time
}

// appconfigProgress derives a deployment's state as of now from its start,
// its strategy and the moment, if any, it rolled back or reverted.
func appconfigProgress(d appconfigDeployment, now time.Time) appconfigStatus {
	at := now
	if !d.StoppedAt.IsZero() {
		at = d.StoppedAt
	}
	if !d.RevertedAt.IsZero() {
		at = d.RevertedAt
	}
	st := appconfigStatus{State: "DEPLOYING"}
	st.Events = append(st.Events, appconfigEvent{EventType: "DEPLOYMENT_STARTED", TriggeredBy: "USER", Description: "Deployment started", OccurredAt: d.StartedAt})
	elapsed := at.Sub(d.StartedAt)
	for _, s := range appconfigSteps(d) {
		if s.at > elapsed {
			break
		}
		st.Percentage = s.percent
		st.Events = append(st.Events, appconfigEvent{EventType: "PERCENTAGE_UPDATED", TriggeredBy: "APPCONFIG",
			Description: fmt.Sprintf("Configuration available to %.2f%% of clients", s.percent), OccurredAt: d.StartedAt.Add(s.at)})
	}
	duration := time.Duration(d.DeploymentDurationInMinutes) * time.Minute
	bake := time.Duration(d.FinalBakeTimeInMinutes) * time.Minute
	if elapsed >= duration {
		// The bake time starts even when it lasts no time at all.
		st.State = "BAKING"
		st.Events = append(st.Events, appconfigEvent{EventType: "BAKE_TIME_STARTED", TriggeredBy: "APPCONFIG",
			Description: "Deployment bake time started", OccurredAt: d.StartedAt.Add(duration)})
		if elapsed >= duration+bake {
			st.State = "COMPLETE"
			st.CompletedAt = d.StartedAt.Add(duration + bake)
			st.Events = append(st.Events, appconfigEvent{EventType: "DEPLOYMENT_COMPLETED", TriggeredBy: "APPCONFIG", Description: "Deployment completed", OccurredAt: st.CompletedAt})
		}
	}
	switch {
	case !d.StoppedAt.IsZero():
		st.State = "ROLLED_BACK"
		st.CompletedAt = d.StoppedAt
		st.Events = append(st.Events,
			appconfigEvent{EventType: "ROLLBACK_STARTED", TriggeredBy: d.StopTrigger, Description: d.StopDescription, OccurredAt: d.StoppedAt},
			appconfigEvent{EventType: "ROLLBACK_COMPLETED", TriggeredBy: d.StopTrigger, Description: "Rollback completed", OccurredAt: d.StoppedAt})
	case !d.RevertedAt.IsZero():
		st.State = "REVERTED"
		st.Events = append(st.Events, appconfigEvent{EventType: "REVERT_COMPLETED", TriggeredBy: "USER", Description: d.StopDescription, OccurredAt: d.RevertedAt})
	}
	slices.Reverse(st.Events)
	return st
}

func appconfigDeploymentActive(d appconfigDeployment, now time.Time) bool {
	switch appconfigProgress(d, now).State {
	case "DEPLOYING", "BAKING", "VALIDATING", "ROLLING_BACK":
		return true
	}
	return false
}

func appconfigDeployments(appID, envID string) []appconfigDeployment {
	var out []appconfigDeployment
	for _, kv := range appconfigDeploys.ListPrefix(appconfigKey(appID, envID) + "/") {
		out = append(out, kv.Item)
	}
	slices.SortFunc(out, func(a, b appconfigDeployment) int { return int(a.DeploymentNumber - b.DeploymentNumber) })
	return out
}

func appconfigLatestDeployment(appID, envID string) (appconfigDeployment, bool) {
	all := appconfigDeployments(appID, envID)
	if len(all) == 0 {
		return appconfigDeployment{}, false
	}
	return all[len(all)-1], true
}

func appconfigEnvironmentState(e appconfigEnvironment, now time.Time) string {
	d, ok := appconfigLatestDeployment(e.ApplicationID, e.ID)
	if !ok {
		return "READY_FOR_DEPLOYMENT"
	}
	switch appconfigProgress(d, now).State {
	case "DEPLOYING", "BAKING", "VALIDATING":
		return "DEPLOYING"
	case "ROLLING_BACK":
		return "ROLLING_BACK"
	case "ROLLED_BACK":
		return "ROLLED_BACK"
	case "REVERTED":
		return "REVERTED"
	}
	return "READY_FOR_DEPLOYMENT"
}

func appconfigTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

func appconfigDeploymentWire(d appconfigDeployment, now time.Time) map[string]any {
	st := appconfigProgress(d, now)
	events := make([]map[string]any, 0, len(st.Events))
	for _, e := range st.Events {
		invocations := []appconfigActionInvocation{}
		if e.EventType == "DEPLOYMENT_STARTED" {
			invocations = append(invocations, d.PreStart...)
		}
		if i := appconfigInvokedIndex(d, e.EventType, e.OccurredAt); i >= 0 {
			invocations = append(invocations, d.Invoked[i].Invocations...)
		}
		events = append(events, map[string]any{"EventType": e.EventType, "TriggeredBy": e.TriggeredBy,
			"Description": e.Description, "OccurredAt": appconfigTime(e.OccurredAt), "ActionInvocations": invocations})
	}
	applied := make([]appconfigApplied, 0, len(d.Applied))
	for _, a := range d.Applied {
		if a.Parameters == nil {
			a.Parameters = map[string]string{}
		}
		applied = append(applied, a)
	}
	out := map[string]any{
		"ApplicationId": d.ApplicationID, "EnvironmentId": d.EnvironmentID, "DeploymentStrategyId": d.DeploymentStrategyID,
		"ConfigurationProfileId": d.ConfigurationProfileID, "DeploymentNumber": d.DeploymentNumber,
		"ConfigurationName": d.ConfigurationName, "ConfigurationLocationUri": d.ConfigurationLocationURI,
		"ConfigurationVersion": d.ConfigurationVersion, "Description": d.Description,
		"DeploymentDurationInMinutes": d.DeploymentDurationInMinutes, "GrowthType": d.GrowthType, "GrowthFactor": d.GrowthFactor,
		"FinalBakeTimeInMinutes": d.FinalBakeTimeInMinutes, "State": st.State, "EventLog": events,
		"PercentageComplete": st.Percentage, "StartedAt": appconfigTime(d.StartedAt), "AppliedExtensions": applied,
	}
	if t := appconfigTime(st.CompletedAt); t != nil {
		out["CompletedAt"] = t
	}
	if d.KmsKeyArn != "" {
		out["KmsKeyArn"] = d.KmsKeyArn
	}
	if d.KmsKeyID != "" {
		out["KmsKeyIdentifier"] = d.KmsKeyID
	}
	if d.VersionLabel != "" {
		out["VersionLabel"] = d.VersionLabel
	}
	return out
}

// appconfigData is a configuration's data and the version of it a
// deployment reads.
type appconfigData struct {
	Content      []byte
	ContentType  string
	Version      string
	VersionLabel string
	KmsKeyArn    string
}

const appconfigMaxContent = 2 << 20

// appconfigReadSource reads version of p's configuration data from where the
// profile's location URI points, or returns the refusal.
func appconfigReadSource(p appconfigProfile, version string) (appconfigData, string) {
	switch {
	case p.LocationURI == appconfigHosted:
		v, ok := appconfigFindHostedVersion(p, version)
		if !ok {
			return appconfigData{}, fmt.Sprintf("Hosted configuration version %s not found for configuration profile %s.", version, p.ID)
		}
		return appconfigData{Content: v.Content, ContentType: v.ContentType, Version: strconv.Itoa(int(v.VersionNumber)),
			VersionLabel: v.VersionLabel, KmsKeyArn: v.KmsKeyArn}, ""
	case strings.HasPrefix(p.LocationURI, "s3://"):
		bucket, key, _ := strings.Cut(strings.TrimPrefix(p.LocationURI, "s3://"), "/")
		v, ok := s3LookupVersion(s3ObjectKey(bucket, key), version)
		if !ok || v.DeleteMarker {
			return appconfigData{}, fmt.Sprintf("Version %s of S3 object %s not found.", version, p.LocationURI)
		}
		data, err := s3ObjectData(v.Object)
		if err != nil {
			return appconfigData{}, fmt.Sprintf("Unable to read S3 object %s: %v", p.LocationURI, err)
		}
		if len(data) > appconfigMaxContent {
			return appconfigData{}, fmt.Sprintf("Configuration %s exceeds the 2 MB size limit.", p.LocationURI)
		}
		return appconfigData{Content: data, ContentType: v.Object.ContentType, Version: version}, ""
	default:
		name := strings.TrimPrefix(p.LocationURI, "ssm-parameter://")
		param, _, code, msg := ssmSelectParameter(name + ":" + version)
		if code != "" {
			return appconfigData{}, msg
		}
		param, code, msg = ssmReadValue(param, true)
		if code != "" {
			return appconfigData{}, msg
		}
		return appconfigData{Content: []byte(param.Value), ContentType: "text/plain", Version: strconv.FormatInt(param.Version, 10)}, ""
	}
}

func appconfigFindHostedVersion(p appconfigProfile, version string) (appconfigHostedVersion, bool) {
	if n, err := strconv.Atoi(version); err == nil {
		return appconfigVersions.Get(appconfigVersionKey(p.ApplicationID, p.ID, int32(n)))
	}
	for _, kv := range appconfigVersions.ListPrefix(appconfigKey(p.ApplicationID, p.ID) + "/") {
		if kv.Item.VersionLabel == version {
			return kv.Item, true
		}
	}
	return appconfigHostedVersion{}, false
}

func appconfigCompileSchema(content string) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(content))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft4)
	if err := c.AddResource("validator.json", doc); err != nil {
		return nil, err
	}
	return c.Compile("validator.json")
}

// appconfigInvalid is one InvalidConfigurationDetail of a BadRequestException.
type appconfigInvalid struct {
	Constraint string `json:",omitempty"`
	Location   string `json:",omitempty"`
	Reason     string `json:",omitempty"`
	Type       string `json:",omitempty"`
	Value      string `json:",omitempty"`
}

func appconfigSchemaFindings(sch *jsonschema.Schema, content []byte, kind string) []appconfigInvalid {
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(content))
	if err != nil {
		return []appconfigInvalid{{Type: kind, Reason: "Configuration is not valid JSON: " + err.Error()}}
	}
	var ve *jsonschema.ValidationError
	if err := sch.Validate(inst); !errors.As(err, &ve) {
		return nil
	}
	var out []appconfigInvalid
	for _, unit := range ve.BasicOutput().Errors {
		if unit.Error == nil {
			continue
		}
		out = append(out, appconfigInvalid{Type: kind, Constraint: unit.KeywordLocation, Location: unit.InstanceLocation, Reason: unit.Error.String()})
	}
	if len(out) == 0 {
		out = []appconfigInvalid{{Type: kind, Reason: ve.Error()}}
	}
	return out
}

// appconfigRunValidators runs p's validators over data, invoking an AWS
// Lambda validator with the event the AWS AppConfig User Guide documents and
// failing it when the function reports an error.
func appconfigRunValidators(ctx context.Context, p appconfigProfile, data appconfigData) []appconfigInvalid {
	var out []appconfigInvalid
	for _, v := range p.Validators {
		switch v.Type {
		case "JSON_SCHEMA":
			sch, err := appconfigCompileSchema(v.Content)
			if err != nil {
				out = append(out, appconfigInvalid{Type: v.Type, Reason: err.Error()})
				continue
			}
			out = append(out, appconfigSchemaFindings(sch, data.Content, v.Type)...)
		case "LAMBDA":
			if finding, failed := appconfigInvokeValidator(ctx, p, v.Content, data); failed {
				out = append(out, finding)
			}
		}
	}
	return out
}

func appconfigInvokeValidator(ctx context.Context, p appconfigProfile, function string, data appconfigData) (appconfigInvalid, bool) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	event, _ := json.Marshal(map[string]string{
		"applicationId": p.ApplicationID, "configurationProfileId": p.ID, "configurationVersion": data.Version,
		"content": base64.StdEncoding.EncodeToString(data.Content), "uri": p.LocationURI,
	})
	actor := awsActor{Service: appconfigSource, Source: appconfigProfileARN(p.ApplicationID, p.ID)}
	path := "/2015-03-31/functions/" + url.PathEscape(function) + "/invocations"
	status, header, body, err := awsCall(ctx, actor, "lambda", http.MethodPost, path, http.Header{"Content-Type": {"application/json"}}, event)
	switch {
	case err != nil:
		return appconfigInvalid{Type: "LAMBDA", Reason: err.Error()}, true
	case status >= 400:
		return appconfigInvalid{Type: "LAMBDA", Reason: fmt.Sprintf("Lambda validator %s could not be invoked: %s", function, body)}, true
	case header.Get("X-Amz-Function-Error") != "":
		var fnErr struct {
			ErrorMessage string `json:"errorMessage"`
		}
		_ = json.Unmarshal(body, &fnErr)
		return appconfigInvalid{Type: "LAMBDA", Reason: fnErr.ErrorMessage, Value: function}, true
	}
	return appconfigInvalid{}, false
}

func appconfigInvalidConfiguration(w http.ResponseWriter, findings []appconfigInvalid) {
	appconfigErrorWith(w, "appconfig", http.StatusBadRequest, "BadRequestException", "Configuration failed validation.",
		map[string]any{"Reason": "InvalidConfiguration", "Details": map[string]any{"InvalidConfiguration": findings}})
}

func appconfigVersionKey(appID, profileID string, number int32) string {
	return fmt.Sprintf("%s/%s/%010d", appID, profileID, number)
}

func appconfigHostedHeaders(w http.ResponseWriter, v appconfigHostedVersion) {
	h := w.Header()
	h.Set("Application-Id", v.ApplicationID)
	h.Set("Configuration-Profile-Id", v.ConfigurationProfileID)
	h.Set("Version-Number", strconv.Itoa(int(v.VersionNumber)))
	if v.Description != "" {
		h.Set("Description", v.Description)
	}
	h.Set("Content-Type", v.ContentType)
	if v.VersionLabel != "" {
		h.Set("VersionLabel", v.VersionLabel)
	}
	if v.KmsKeyArn != "" {
		h.Set("KmsKeyArn", v.KmsKeyArn)
	}
}

func handleAppConfigCreateHostedVersion(w http.ResponseWriter, r *http.Request) {
	appID, profileID := r.PathValue("ApplicationId"), r.PathValue("ConfigurationProfileId")
	contentType := r.Header.Get("Content-Type")
	if contentType == "" || len(contentType) > 255 {
		appconfigBadRequest(w, "ContentType must be between 1 and 255 characters.")
		return
	}
	description := r.Header.Get("Description")
	if len([]rune(description)) > 1024 {
		appconfigBadRequest(w, "Description must be at most 1024 characters.")
		return
	}
	label := r.Header.Get("VersionLabel")
	if label != "" && (len(label) > 64 || strings.Trim(label, "0123456789") == "") {
		appconfigBadRequest(w, "VersionLabel must be 1 to 64 characters with at least one non-numeric character.")
		return
	}
	content, err := io.ReadAll(io.LimitReader(r.Body, 4<<20+1))
	if err != nil {
		appconfigBadRequest(w, "Unable to read the configuration content.")
		return
	}
	if len(content) > appconfigMaxContent {
		appconfigErrorWith(w, "appconfig", http.StatusRequestEntityTooLarge, "PayloadTooLargeException",
			"The configuration exceeds the hosted configuration size limit.",
			map[string]any{"Measure": "KILOBYTES", "Limit": 2048, "Size": math.Ceil(float64(len(content)) / 1024)})
		return
	}
	p, ok := appconfigLookupProfile(w, appID, profileID)
	if !ok {
		return
	}
	if p.LocationURI != appconfigHosted {
		appconfigBadRequest(w, fmt.Sprintf("Configuration profile %s does not use the AppConfig hosted configuration store.", profileID))
		return
	}
	if p.Type == appconfigFeatureFlags {
		if findings := appconfigSchemaFindings(appconfigFeatureFlagsSchema(), content, "JSON_SCHEMA"); len(findings) > 0 {
			appconfigInvalidConfiguration(w, findings)
			return
		}
	}
	app, _ := appconfigApps.Get(appID)
	previous, hasPrevious := appconfigVersions.Get(appconfigVersionKey(appID, profileID, p.LatestVersion))
	content, _, failed := appconfigPreAction(r.Context(), "PRE_CREATE_HOSTED_CONFIGURATION_VERSION",
		appconfigActionsAt(appconfigAppliedExtensions(appID, "", profileID), "PRE_CREATE_HOSTED_CONFIGURATION_VERSION"), content,
		func(a appconfigAction, content []byte) map[string]any {
			payload := map[string]any{"Parameters": appconfigActionParameters(a, nil), "Type": "PreCreateHostedConfigurationVersion",
				"ContentType": contentType, "ContentVersion": strconv.Itoa(int(p.LatestVersion + 1)), "Content": base64.StdEncoding.EncodeToString(content),
				"Application": appconfigNamed(appID, app.Name), "ConfigurationProfile": appconfigNamed(profileID, p.Name), "Description": description}
			if hasPrevious {
				payload["PreviousContent"] = map[string]any{"ContentType": previous.ContentType,
					"ContentVersion": strconv.Itoa(int(previous.VersionNumber)), "Content": base64.StdEncoding.EncodeToString(previous.Content)}
			}
			return payload
		})
	if failed != nil {
		appconfigExtensionRefusal(w, failed)
		return
	}
	appconfigMu.Lock()
	defer appconfigMu.Unlock()
	p, _ = appconfigProfiles.Get(appconfigKey(appID, profileID))
	if raw := r.Header.Get("Latest-Version-Number"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			appconfigBadRequest(w, "LatestVersionNumber must be an integer.")
			return
		}
		if int32(n) != p.LatestVersion {
			appconfigError(w, http.StatusConflict, "ConflictException",
				fmt.Sprintf("The latest version number of configuration profile %s is %d, not %d.", profileID, p.LatestVersion, n))
			return
		}
	}
	if label != "" {
		if _, taken := appconfigFindHostedVersion(p, label); taken {
			appconfigError(w, http.StatusConflict, "ConflictException", fmt.Sprintf("VersionLabel %s is already in use.", label))
			return
		}
	}
	v := appconfigHostedVersion{ApplicationID: appID, ConfigurationProfileID: profileID, VersionNumber: p.LatestVersion + 1,
		Description: description, Content: content, ContentType: contentType, VersionLabel: label, KmsKeyArn: p.KmsKeyArn}
	appconfigProfiles.Update(appconfigKey(appID, profileID), func(p *appconfigProfile) { p.LatestVersion = v.VersionNumber })
	appconfigVersions.Put(appconfigVersionKey(appID, profileID, v.VersionNumber), v)
	appconfigHostedHeaders(w, v)
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(v.Content)
}

func appconfigLookupHostedVersion(w http.ResponseWriter, r *http.Request) (appconfigHostedVersion, bool) {
	appID, profileID := r.PathValue("ApplicationId"), r.PathValue("ConfigurationProfileId")
	if _, ok := appconfigLookupProfile(w, appID, profileID); !ok {
		return appconfigHostedVersion{}, false
	}
	return appconfigLookupNumbered(w, r, "VersionNumber", "Hosted configuration version", func(n int32) (appconfigHostedVersion, bool) {
		return appconfigVersions.Get(appconfigVersionKey(appID, profileID, n))
	})
}

// appconfigLookupNumbered reads the numbered resource the path parameter
// names, answering BadRequest for a number that does not parse and NotFound
// for one get does not find.
func appconfigLookupNumbered[T any](w http.ResponseWriter, r *http.Request, param, what string, get func(int32) (T, bool)) (T, bool) {
	raw := r.PathValue(param)
	n, err := strconv.Atoi(raw)
	if err != nil {
		appconfigBadRequest(w, param+" must be an integer.")
		var zero T
		return zero, false
	}
	v, ok := get(int32(n))
	if !ok {
		appconfigNotFound(w, fmt.Sprintf("%s %d not found", what, n), raw)
	}
	return v, ok
}

func handleAppConfigGetHostedVersion(w http.ResponseWriter, r *http.Request) {
	v, ok := appconfigLookupHostedVersion(w, r)
	if !ok {
		return
	}
	appconfigHostedHeaders(w, v)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(v.Content)
}

func handleAppConfigDeleteHostedVersion(w http.ResponseWriter, r *http.Request) {
	v, ok := appconfigLookupHostedVersion(w, r)
	if !ok {
		return
	}
	appconfigVersions.Delete(appconfigVersionKey(v.ApplicationID, v.ConfigurationProfileID, v.VersionNumber))
	w.WriteHeader(http.StatusNoContent)
}

func handleAppConfigListHostedVersions(w http.ResponseWriter, r *http.Request) {
	appID, profileID := r.PathValue("ApplicationId"), r.PathValue("ConfigurationProfileId")
	if _, ok := appconfigLookupProfile(w, appID, profileID); !ok {
		return
	}
	label := r.URL.Query().Get("version_label")
	var versions []appconfigHostedVersion
	for _, kv := range appconfigVersions.ListPrefix(appconfigKey(appID, profileID) + "/") {
		if appconfigLabelMatches(label, kv.Item.VersionLabel) {
			versions = append(versions, kv.Item)
		}
	}
	// Newest version first.
	appconfigWritePage(w, r, versions, func(v appconfigHostedVersion) string { return fmt.Sprintf("%010d", math.MaxInt32-v.VersionNumber) },
		func(v appconfigHostedVersion) any {
			out := map[string]any{"ApplicationId": v.ApplicationID, "ConfigurationProfileId": v.ConfigurationProfileID,
				"VersionNumber": v.VersionNumber, "ContentType": v.ContentType}
			if v.Description != "" {
				out["Description"] = v.Description
			}
			if v.VersionLabel != "" {
				out["VersionLabel"] = v.VersionLabel
			}
			if v.KmsKeyArn != "" {
				out["KmsKeyArn"] = v.KmsKeyArn
			}
			return out
		})
}

// appconfigLabelMatches applies ListHostedConfigurationVersions' version_label
// filter, where a trailing asterisk matches a prefix.
func appconfigLabelMatches(filter, label string) bool {
	if filter == "" {
		return true
	}
	if prefix, ok := strings.CutSuffix(filter, "*"); ok {
		return strings.HasPrefix(label, prefix)
	}
	return label == filter
}

func handleAppConfigValidateConfiguration(w http.ResponseWriter, r *http.Request) {
	version := r.URL.Query().Get("configuration_version")
	if version == "" {
		appconfigBadRequest(w, "ConfigurationVersion is required.")
		return
	}
	p, ok := appconfigLookupProfile(w, r.PathValue("ApplicationId"), r.PathValue("ConfigurationProfileId"))
	if !ok {
		return
	}
	data, refusal := appconfigReadSource(p, version)
	if refusal != "" {
		appconfigNotFound(w, refusal, version)
		return
	}
	if findings := appconfigRunValidators(r.Context(), p, data); len(findings) > 0 {
		appconfigInvalidConfiguration(w, findings)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func handleAppConfigStartDeployment(w http.ResponseWriter, r *http.Request) {
	appID, envID := r.PathValue("ApplicationId"), r.PathValue("EnvironmentId")
	var req struct {
		DeploymentStrategyId       string
		ConfigurationProfileId     string
		ConfigurationVersion       string
		Description                *string
		Tags                       map[string]string
		KmsKeyIdentifier           string
		LatestDeploymentNumber     *int32
		DynamicExtensionParameters map[string]string
	}
	if !appconfigReadJSON(w, r, &req) || !appconfigCheckDescription(w, req.Description) || !appconfigCheckTags(w, req.Tags) {
		return
	}
	if req.DeploymentStrategyId == "" || req.ConfigurationProfileId == "" || req.ConfigurationVersion == "" {
		appconfigBadRequest(w, "DeploymentStrategyId, ConfigurationProfileId and ConfigurationVersion are required.")
		return
	}
	env, ok := appconfigLookupEnv(w, appID, envID)
	if !ok {
		return
	}
	p, ok := appconfigLookupProfile(w, appID, req.ConfigurationProfileId)
	if !ok {
		return
	}
	strategy, ok := appconfigLookupStrategy(req.DeploymentStrategyId)
	if !ok {
		appconfigNotFound(w, fmt.Sprintf("Deployment strategy %s not found", req.DeploymentStrategyId), req.DeploymentStrategyId)
		return
	}
	data, refusal := appconfigReadSource(p, req.ConfigurationVersion)
	if refusal != "" {
		appconfigNotFound(w, refusal, req.ConfigurationVersion)
		return
	}
	if findings := appconfigRunValidators(r.Context(), p, data); len(findings) > 0 {
		appconfigInvalidConfiguration(w, findings)
		return
	}
	d := appconfigDeployment{ApplicationID: appID, EnvironmentID: envID, DeploymentStrategyID: strategy.ID,
		ConfigurationProfileID: p.ID, ConfigurationName: p.Name, ConfigurationLocationURI: p.LocationURI,
		ConfigurationVersion: data.Version, Description: appconfigString(req.Description),
		DeploymentDurationInMinutes: strategy.DeploymentDurationInMinutes, GrowthType: strategy.GrowthType,
		GrowthFactor: strategy.GrowthFactor, FinalBakeTimeInMinutes: strategy.FinalBakeTimeInMinutes,
		KmsKeyArn: data.KmsKeyArn, VersionLabel: data.VersionLabel, Content: data.Content, ContentType: data.ContentType,
		ProfileType: p.Type}
	if req.KmsKeyIdentifier != "" {
		arn, ok := appconfigResolveKMS(w, req.KmsKeyIdentifier)
		if !ok {
			return
		}
		d.KmsKeyID, d.KmsKeyArn = req.KmsKeyIdentifier, arn
	}
	app, _ := appconfigApps.Get(appID)
	d.Applied = appconfigAppliedExtensions(appID, envID, p.ID)
	content, invocations, failed := appconfigPreAction(r.Context(), "PRE_START_DEPLOYMENT", appconfigActionsAt(d.Applied, "PRE_START_DEPLOYMENT"), d.Content,
		func(a appconfigAction, content []byte) map[string]any {
			return map[string]any{"Parameters": appconfigActionParameters(a, req.DynamicExtensionParameters), "Type": "PreStartDeployment",
				"ContentType": d.ContentType, "ContentVersion": d.ConfigurationVersion, "Content": base64.StdEncoding.EncodeToString(content),
				"Application": appconfigNamed(appID, app.Name), "Environment": appconfigNamed(envID, env.Name),
				"ConfigurationProfile": appconfigNamed(p.ID, p.Name), "Description": d.Description}
		})
	if failed != nil {
		appconfigExtensionRefusal(w, failed)
		return
	}
	d.Content, d.PreStart = content, invocations
	appconfigMu.Lock()
	defer appconfigMu.Unlock()
	now := time.Now().UTC()
	latest, hasLatest := appconfigLatestDeployment(appID, envID)
	if req.LatestDeploymentNumber != nil && *req.LatestDeploymentNumber != latest.DeploymentNumber {
		appconfigError(w, http.StatusConflict, "ConflictException",
			fmt.Sprintf("The latest deployment number of environment %s is %d, not %d.", env.Name, latest.DeploymentNumber, *req.LatestDeploymentNumber))
		return
	}
	if hasLatest && appconfigDeploymentActive(latest, now) {
		appconfigError(w, http.StatusConflict, "ConflictException",
			fmt.Sprintf("Environment %s currently has a state of %s. The current deployment must finish before a new deployment can be started.",
				env.ID, appconfigEnvironmentState(env, now)))
		return
	}
	d.DeploymentNumber = latest.DeploymentNumber + 1
	d.StartedAt = now
	key := appconfigDeploymentKey(appID, envID, d.DeploymentNumber)
	appconfigDeploys.Put(key, d)
	appconfigPutTags(appconfigDeploymentARN(appID, envID, d.DeploymentNumber), req.Tags)
	if len(d.Applied) > 0 {
		go appconfigOrchestrate(key)
	}
	appconfigWriteJSON(w, http.StatusCreated, appconfigDeploymentWire(d, now))
}

func appconfigLookupDeployment(w http.ResponseWriter, r *http.Request) (appconfigDeployment, bool) {
	appID, envID := r.PathValue("ApplicationId"), r.PathValue("EnvironmentId")
	if _, ok := appconfigLookupEnv(w, appID, envID); !ok {
		return appconfigDeployment{}, false
	}
	return appconfigLookupNumbered(w, r, "DeploymentNumber", "Deployment", func(n int32) (appconfigDeployment, bool) {
		return appconfigDeploys.Get(appconfigDeploymentKey(appID, envID, n))
	})
}

func handleAppConfigGetDeployment(w http.ResponseWriter, r *http.Request) {
	if d, ok := appconfigLookupDeployment(w, r); ok {
		appconfigWriteJSON(w, http.StatusOK, appconfigDeploymentWire(d, time.Now()))
	}
}

func handleAppConfigListDeployments(w http.ResponseWriter, r *http.Request) {
	appID, envID := r.PathValue("ApplicationId"), r.PathValue("EnvironmentId")
	if _, ok := appconfigLookupEnv(w, appID, envID); !ok {
		return
	}
	now := time.Now()
	appconfigWritePage(w, r, appconfigDeployments(appID, envID),
		func(d appconfigDeployment) string { return fmt.Sprintf("%010d", math.MaxInt32-d.DeploymentNumber) },
		func(d appconfigDeployment) any {
			st := appconfigProgress(d, now)
			out := map[string]any{
				"DeploymentNumber": d.DeploymentNumber, "ConfigurationProfileId": d.ConfigurationProfileID,
				"ConfigurationName": d.ConfigurationName, "ConfigurationVersion": d.ConfigurationVersion,
				"DeploymentDurationInMinutes": d.DeploymentDurationInMinutes, "GrowthType": d.GrowthType,
				"GrowthFactor": d.GrowthFactor, "FinalBakeTimeInMinutes": d.FinalBakeTimeInMinutes, "State": st.State,
				"PercentageComplete": st.Percentage, "StartedAt": appconfigTime(d.StartedAt), "Type": "USER",
			}
			if t := appconfigTime(st.CompletedAt); t != nil {
				out["CompletedAt"] = t
			}
			if d.VersionLabel != "" {
				out["VersionLabel"] = d.VersionLabel
			}
			return out
		})
}

const appconfigRevertWindow = 72 * time.Hour

func handleAppConfigStopDeployment(w http.ResponseWriter, r *http.Request) {
	allowRevert := false
	if raw := r.Header.Get("Allow-Revert"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			appconfigBadRequest(w, "AllowRevert must be true or false.")
			return
		}
		allowRevert = v
	}
	appconfigMu.Lock()
	defer appconfigMu.Unlock()
	d, ok := appconfigLookupDeployment(w, r)
	if !ok {
		return
	}
	now := time.Now().UTC()
	st := appconfigProgress(d, now)
	switch {
	case st.State == "DEPLOYING" || st.State == "BAKING":
		d.StoppedAt, d.StopTrigger = now, "USER"
		d.StopDescription = "Rollback initiated by " + awsAccountID()
	case st.State == "COMPLETE" && allowRevert:
		if latest, _ := appconfigLatestDeployment(d.ApplicationID, d.EnvironmentID); latest.DeploymentNumber != d.DeploymentNumber {
			appconfigBadRequest(w, "Only the latest deployment to an environment can be reverted.")
			return
		}
		if now.Sub(st.CompletedAt) > appconfigRevertWindow {
			appconfigBadRequest(w, "A deployment can be reverted only within 72 hours of its completion.")
			return
		}
		d.RevertedAt = now
		d.StopDescription = "Revert initiated by " + awsAccountID()
	default:
		appconfigBadRequest(w, fmt.Sprintf("Deployment %d is %s and cannot be stopped.", d.DeploymentNumber, st.State))
		return
	}
	key := appconfigDeploymentKey(d.ApplicationID, d.EnvironmentID, d.DeploymentNumber)
	appconfigDeploys.Put(key, d)
	appconfigPoke(key)
	appconfigWriteJSON(w, http.StatusAccepted, appconfigDeploymentWire(d, now))
}

// appconfigAlarmTransition rolls back the deployments in progress in every
// environment that monitors the alarm, when the alarm enters ALARM or
// INSUFFICIENT_DATA with its actions enabled.
func appconfigAlarmTransition(alarmName string) {
	if appconfigEnvs == nil {
		return
	}
	alarm, ok := cwAlarms.Get(alarmName)
	if !ok || !alarm.ActionsEnabled {
		return
	}
	state, _ := cwAlarmEffectiveState(alarm)
	if state != "ALARM" && state != "INSUFFICIENT_DATA" {
		return
	}
	appconfigMu.Lock()
	defer appconfigMu.Unlock()
	now := time.Now().UTC()
	for _, env := range appconfigEnvs.List() {
		if !slices.ContainsFunc(env.Monitors, func(m appconfigMonitor) bool { return m.AlarmArn == alarm.AlarmArn }) {
			continue
		}
		d, ok := appconfigLatestDeployment(env.ApplicationID, env.ID)
		if !ok || !appconfigDeploymentActive(d, now) {
			continue
		}
		d.StoppedAt, d.StopTrigger, d.StopDescription = now, "CLOUDWATCH_ALARM", "Rollback initiated by "+alarm.AlarmArn
		key := appconfigDeploymentKey(d.ApplicationID, d.EnvironmentID, d.DeploymentNumber)
		appconfigDeploys.Put(key, d)
		appconfigPoke(key)
	}
}
