package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	sim "github.com/e6qu/sockerless-cloud/sim"
)

const appconfigSource = "appconfig.amazonaws.com"

type appconfigApplication struct {
	ID          string `json:"Id"`
	Name        string
	Description string
}

type appconfigMonitor struct {
	AlarmArn     string
	AlarmRoleArn string `json:",omitempty"`
}

type appconfigEnvironment struct {
	ApplicationID string `json:"ApplicationId"`
	ID            string `json:"Id"`
	Name          string
	Description   string
	Monitors      []appconfigMonitor
	CreatedAt     time.Time
	// AccessedAt is the last GetLatestConfiguration or GetConfiguration call
	// that named the environment, which deletion protection reads.
	AccessedAt time.Time
}

type appconfigValidator struct {
	Type    string
	Content string
}

type appconfigProfile struct {
	ApplicationID    string `json:"ApplicationId"`
	ID               string `json:"Id"`
	Name             string
	Description      string
	LocationURI      string `json:"LocationUri"`
	RetrievalRoleArn string
	Validators       []appconfigValidator
	Type             string
	KmsKeyIdentifier string
	KmsKeyArn        string
	CreatedAt        time.Time
	AccessedAt       time.Time
	// LatestVersion is the last hosted configuration version number issued,
	// so a deleted version's number is never issued again.
	LatestVersion int32
}

type appconfigHostedVersion struct {
	ApplicationID          string `json:"ApplicationId"`
	ConfigurationProfileID string `json:"ConfigurationProfileId"`
	VersionNumber          int32
	Description            string
	Content                []byte
	ContentType            string
	VersionLabel           string
	KmsKeyArn              string
}

type appconfigStrategy struct {
	ID                          string `json:"Id"`
	Name                        string
	Description                 string
	DeploymentDurationInMinutes int32
	GrowthType                  string
	GrowthFactor                float32
	FinalBakeTimeInMinutes      int32
	ReplicateTo                 string
}

type appconfigAccountSettings struct {
	DeletionProtectionEnabled bool
	ProtectionPeriodInMinutes int32
	VendedMetricsEnabled      bool
}

var (
	appconfigApps         sim.Store[appconfigApplication]
	appconfigEnvs         sim.Store[appconfigEnvironment]
	appconfigProfiles     sim.Store[appconfigProfile]
	appconfigVersions     sim.Store[appconfigHostedVersion]
	appconfigStrategies   sim.Store[appconfigStrategy]
	appconfigDeploys      sim.Store[appconfigDeployment]
	appconfigSessions     sim.Store[appconfigSession]
	appconfigTokens       sim.Store[appconfigToken]
	appconfigTags         sim.Store[map[string]string]
	appconfigSettings     sim.Store[appconfigAccountSettings]
	appconfigExtensions   sim.Store[appconfigExtension]
	appconfigAssociations sim.Store[appconfigAssociation]
	// appconfigMu orders the read-modify-write sequences that span stores:
	// version numbering, deployment numbering and token exchange.
	appconfigMu sync.Mutex
)

const (
	appconfigFeatureFlags = "AWS.AppConfig.FeatureFlags"
	appconfigFreeform     = "AWS.Freeform"
	appconfigHosted       = "hosted"
)

// appconfigPredefinedStrategies are the strategies AWS AppConfig provides in
// every account.
var appconfigPredefinedStrategies = []appconfigStrategy{
	{ID: "AppConfig.Linear20PercentEvery6Minutes", Name: "AppConfig.Linear20PercentEvery6Minutes",
		Description:                 "This strategy deploys the configuration to 20% of all targets every six minutes for a 30 minute deployment. The system monitors for Amazon CloudWatch alarms for 30 minutes. If no alarms are received in this time, the deployment is complete. If an alarm is triggered during this time, AWS AppConfig rolls back the deployment.",
		DeploymentDurationInMinutes: 30, GrowthType: "LINEAR", GrowthFactor: 20, FinalBakeTimeInMinutes: 30, ReplicateTo: "NONE"},
	{ID: "AppConfig.Canary10Percent20Minutes", Name: "AppConfig.Canary10Percent20Minutes",
		Description:                 "This strategy processes the deployment exponentially using a 10% growth factor over 20 minutes. The system monitors for CloudWatch alarms for 10 minutes. If no alarms are received in this time, the deployment is complete. If an alarm is triggered during this time, AWS AppConfig rolls back the deployment.",
		DeploymentDurationInMinutes: 20, GrowthType: "EXPONENTIAL", GrowthFactor: 10, FinalBakeTimeInMinutes: 10, ReplicateTo: "NONE"},
	{ID: "AppConfig.AllAtOnce", Name: "AppConfig.AllAtOnce",
		Description:                 "This strategy deploys the configuration to all targets immediately. The system monitors for CloudWatch alarms for 10 minutes. If no alarms are received in this time, the deployment is complete. If an alarm is triggered during this time, AWS AppConfig rolls back the deployment.",
		DeploymentDurationInMinutes: 0, GrowthType: "LINEAR", GrowthFactor: 100, FinalBakeTimeInMinutes: 10, ReplicateTo: "NONE"},
	{ID: "AppConfig.Linear50PercentEvery30Seconds", Name: "AppConfig.Linear50PercentEvery30Seconds",
		Description:                 "This strategy deploys the configuration to half of all targets every 30 seconds for a one-minute deployment. The system monitors for Amazon CloudWatch alarms for 1 minute. If no alarms are received in this time, the deployment is complete. If an alarm is triggered during this time, AWS AppConfig rolls back the deployment.",
		DeploymentDurationInMinutes: 1, GrowthType: "LINEAR", GrowthFactor: 50, FinalBakeTimeInMinutes: 1, ReplicateTo: "NONE"},
}

func registerAppConfig(srv *sim.Server) {
	appconfigApps = sim.MakeStore[appconfigApplication](srv.DB(), "appconfig_applications")
	appconfigEnvs = sim.MakeStore[appconfigEnvironment](srv.DB(), "appconfig_environments")
	appconfigProfiles = sim.MakeStore[appconfigProfile](srv.DB(), "appconfig_profiles")
	appconfigVersions = sim.MakeStore[appconfigHostedVersion](srv.DB(), "appconfig_hosted_versions")
	appconfigStrategies = sim.MakeStore[appconfigStrategy](srv.DB(), "appconfig_strategies")
	appconfigDeploys = sim.MakeStore[appconfigDeployment](srv.DB(), "appconfig_deployments")
	appconfigSessions = sim.MakeStore[appconfigSession](srv.DB(), "appconfigdata_sessions")
	appconfigTokens = sim.MakeStore[appconfigToken](srv.DB(), "appconfigdata_tokens")
	appconfigTags = sim.MakeStore[map[string]string](srv.DB(), "appconfig_tags")
	appconfigSettings = sim.MakeStore[appconfigAccountSettings](srv.DB(), "appconfig_settings")
	appconfigExtensions = sim.MakeStore[appconfigExtension](srv.DB(), "appconfig_extensions")
	appconfigAssociations = sim.MakeStore[appconfigAssociation](srv.DB(), "appconfig_extension_associations")

	app := cloudTrailRESTResource("AWS::AppConfig::Application", "ApplicationId")
	env := cloudTrailRESTResource("AWS::AppConfig::Environment", "EnvironmentId")
	profile := cloudTrailRESTResource("AWS::AppConfig::ConfigurationProfile", "ConfigurationProfileId")
	strategy := cloudTrailRESTResource("AWS::AppConfig::DeploymentStrategy", "DeploymentStrategyId")
	srv.HandleFunc("POST /applications", cloudTrailRecordedREST("CreateApplication", appconfigSource, nil, handleAppConfigCreateApplication))
	srv.HandleFunc("GET /applications", cloudTrailRecordedREST("ListApplications", appconfigSource, nil, handleAppConfigListApplications))
	srv.HandleFunc("GET /applications/{ApplicationId}", cloudTrailRecordedREST("GetApplication", appconfigSource, app, handleAppConfigGetApplication))
	srv.HandleFunc("PATCH /applications/{ApplicationId}", cloudTrailRecordedREST("UpdateApplication", appconfigSource, app, handleAppConfigUpdateApplication))
	srv.HandleFunc("DELETE /applications/{ApplicationId}", cloudTrailRecordedREST("DeleteApplication", appconfigSource, app, handleAppConfigDeleteApplication))

	srv.HandleFunc("POST /applications/{ApplicationId}/environments", cloudTrailRecordedREST("CreateEnvironment", appconfigSource, app, handleAppConfigCreateEnvironment))
	srv.HandleFunc("GET /applications/{ApplicationId}/environments", cloudTrailRecordedREST("ListEnvironments", appconfigSource, app, handleAppConfigListEnvironments))
	srv.HandleFunc("GET /applications/{ApplicationId}/environments/{EnvironmentId}", cloudTrailRecordedREST("GetEnvironment", appconfigSource, env, handleAppConfigGetEnvironment))
	srv.HandleFunc("PATCH /applications/{ApplicationId}/environments/{EnvironmentId}", cloudTrailRecordedREST("UpdateEnvironment", appconfigSource, env, handleAppConfigUpdateEnvironment))
	srv.HandleFunc("DELETE /applications/{ApplicationId}/environments/{EnvironmentId}", cloudTrailRecordedREST("DeleteEnvironment", appconfigSource, env, handleAppConfigDeleteEnvironment))

	srv.HandleFunc("POST /applications/{ApplicationId}/configurationprofiles", cloudTrailRecordedREST("CreateConfigurationProfile", appconfigSource, app, handleAppConfigCreateProfile))
	srv.HandleFunc("GET /applications/{ApplicationId}/configurationprofiles", cloudTrailRecordedREST("ListConfigurationProfiles", appconfigSource, app, handleAppConfigListProfiles))
	srv.HandleFunc("GET /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}", cloudTrailRecordedREST("GetConfigurationProfile", appconfigSource, profile, handleAppConfigGetProfile))
	srv.HandleFunc("PATCH /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}", cloudTrailRecordedREST("UpdateConfigurationProfile", appconfigSource, profile, handleAppConfigUpdateProfile))
	srv.HandleFunc("DELETE /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}", cloudTrailRecordedREST("DeleteConfigurationProfile", appconfigSource, profile, handleAppConfigDeleteProfile))
	srv.HandleFunc("POST /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}/validators", cloudTrailRecordedREST("ValidateConfiguration", appconfigSource, profile, handleAppConfigValidateConfiguration))

	srv.HandleFunc("POST /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}/hostedconfigurationversions", cloudTrailRecordedREST("CreateHostedConfigurationVersion", appconfigSource, profile, handleAppConfigCreateHostedVersion))
	srv.HandleFunc("GET /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}/hostedconfigurationversions", cloudTrailRecordedREST("ListHostedConfigurationVersions", appconfigSource, profile, handleAppConfigListHostedVersions))
	srv.HandleFunc("GET /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}/hostedconfigurationversions/{VersionNumber}", cloudTrailRecordedREST("GetHostedConfigurationVersion", appconfigSource, profile, handleAppConfigGetHostedVersion))
	srv.HandleFunc("DELETE /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}/hostedconfigurationversions/{VersionNumber}", cloudTrailRecordedREST("DeleteHostedConfigurationVersion", appconfigSource, profile, handleAppConfigDeleteHostedVersion))

	srv.HandleFunc("POST /deploymentstrategies", cloudTrailRecordedREST("CreateDeploymentStrategy", appconfigSource, nil, handleAppConfigCreateStrategy))
	srv.HandleFunc("GET /deploymentstrategies", cloudTrailRecordedREST("ListDeploymentStrategies", appconfigSource, nil, handleAppConfigListStrategies))
	srv.HandleFunc("GET /deploymentstrategies/{DeploymentStrategyId}", cloudTrailRecordedREST("GetDeploymentStrategy", appconfigSource, strategy, handleAppConfigGetStrategy))
	srv.HandleFunc("PATCH /deploymentstrategies/{DeploymentStrategyId}", cloudTrailRecordedREST("UpdateDeploymentStrategy", appconfigSource, strategy, handleAppConfigUpdateStrategy))
	// The API Reference spells DeleteDeploymentStrategy's path "deployementstrategies".
	srv.HandleFunc("DELETE /deployementstrategies/{DeploymentStrategyId}", cloudTrailRecordedREST("DeleteDeploymentStrategy", appconfigSource, strategy, handleAppConfigDeleteStrategy))

	srv.HandleFunc("POST /applications/{ApplicationId}/environments/{EnvironmentId}/deployments", cloudTrailRecordedREST("StartDeployment", appconfigSource, env, handleAppConfigStartDeployment))
	srv.HandleFunc("GET /applications/{ApplicationId}/environments/{EnvironmentId}/deployments", cloudTrailRecordedREST("ListDeployments", appconfigSource, env, handleAppConfigListDeployments))
	srv.HandleFunc("GET /applications/{ApplicationId}/environments/{EnvironmentId}/deployments/{DeploymentNumber}", cloudTrailRecordedREST("GetDeployment", appconfigSource, env, handleAppConfigGetDeployment))
	srv.HandleFunc("DELETE /applications/{ApplicationId}/environments/{EnvironmentId}/deployments/{DeploymentNumber}", cloudTrailRecordedREST("StopDeployment", appconfigSource, env, handleAppConfigStopDeployment))

	srv.HandleFunc("GET /settings", cloudTrailRecordedREST("GetAccountSettings", appconfigSource, nil, handleAppConfigGetAccountSettings))
	srv.HandleFunc("PATCH /settings", cloudTrailRecordedREST("UpdateAccountSettings", appconfigSource, nil, handleAppConfigUpdateAccountSettings))

	srv.HandleFunc("GET /applications/{Application}/environments/{Environment}/configurations/{Configuration}", cloudTrailRecordedREST("GetConfiguration", appconfigSource,
		cloudTrailRESTResource("AWS::AppConfig::Application", "Application"), handleAppConfigGetConfiguration))

	extension := cloudTrailRESTResource("AWS::AppConfig::Extension", "ExtensionIdentifier")
	association := cloudTrailRESTResource("AWS::AppConfig::ExtensionAssociation", "ExtensionAssociationId")
	srv.HandleFunc("POST /extensions", cloudTrailRecordedREST("CreateExtension", appconfigSource, nil, handleAppConfigCreateExtension))
	srv.HandleFunc("GET /extensions", cloudTrailRecordedREST("ListExtensions", appconfigSource, nil, handleAppConfigListExtensions))
	srv.HandleFunc("GET /extensions/{ExtensionIdentifier}", cloudTrailRecordedREST("GetExtension", appconfigSource, extension, handleAppConfigGetExtension))
	srv.HandleFunc("PATCH /extensions/{ExtensionIdentifier}", cloudTrailRecordedREST("UpdateExtension", appconfigSource, extension, handleAppConfigUpdateExtension))
	srv.HandleFunc("DELETE /extensions/{ExtensionIdentifier}", cloudTrailRecordedREST("DeleteExtension", appconfigSource, extension, handleAppConfigDeleteExtension))
	srv.HandleFunc("POST /extensionassociations", cloudTrailRecordedREST("CreateExtensionAssociation", appconfigSource, nil, handleAppConfigCreateAssociation))
	srv.HandleFunc("GET /extensionassociations", cloudTrailRecordedREST("ListExtensionAssociations", appconfigSource, nil, handleAppConfigListAssociations))
	srv.HandleFunc("GET /extensionassociations/{ExtensionAssociationId}", cloudTrailRecordedREST("GetExtensionAssociation", appconfigSource, association, handleAppConfigGetAssociation))
	srv.HandleFunc("PATCH /extensionassociations/{ExtensionAssociationId}", cloudTrailRecordedREST("UpdateExtensionAssociation", appconfigSource, association, handleAppConfigUpdateAssociation))
	srv.HandleFunc("DELETE /extensionassociations/{ExtensionAssociationId}", cloudTrailRecordedREST("DeleteExtensionAssociation", appconfigSource, association, handleAppConfigDeleteAssociation))

	tagsRoute("appconfig", "GET", cloudTrailRecordedREST("ListTagsForResource", appconfigSource, nil, handleAppConfigListTags))
	tagsRoute("appconfig", "POST", cloudTrailRecordedREST("TagResource", appconfigSource, nil, handleAppConfigTagResource))
	tagsRoute("appconfig", "DELETE", cloudTrailRecordedREST("UntagResource", appconfigSource, nil, handleAppConfigUntagResource))

	registerAppConfigData(srv)
	appconfigResumeDeployments()
}

func appconfigError(w http.ResponseWriter, status int, code, msg string) {
	appconfigErrorWith(w, "appconfig", status, code, msg, nil)
}

// appconfigErrorWith writes an error carrying the members past Message that
// the model's error shape declares, such as ResourceNotFoundException's
// ResourceName.
func appconfigErrorWith(w http.ResponseWriter, model string, status int, code, msg string, members map[string]any) {
	body := map[string]any{}
	for k, v := range awsErrorBody(model, code, msg) {
		body[k] = v
	}
	for k, v := range members {
		body[k] = v
	}
	awsWriteJSONErrorBody(w, awsRestJSON1, status, code, body)
}

func appconfigBadRequest(w http.ResponseWriter, msg string) {
	appconfigError(w, http.StatusBadRequest, "BadRequestException", msg)
}

func appconfigNotFound(w http.ResponseWriter, msg, resource string) {
	appconfigErrorWith(w, "appconfig", http.StatusNotFound, "ResourceNotFoundException", msg, map[string]any{"ResourceName": resource})
}

func appconfigWriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func appconfigNewID() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	raw := sim.RandomHex(14)
	out := make([]byte, 7)
	for i := range out {
		v, _ := strconv.ParseUint(raw[2*i:2*i+2], 16, 8)
		out[i] = alphabet[int(v)%len(alphabet)]
	}
	return string(out)
}

func appconfigARN(resource string) string { return awsRegionalARN("appconfig", resource) }

func appconfigAppARN(appID string) string { return appconfigARN("application/" + appID) }

func appconfigEnvARN(appID, envID string) string {
	return appconfigARN("application/" + appID + "/environment/" + envID)
}

func appconfigProfileARN(appID, profileID string) string {
	return appconfigARN("application/" + appID + "/configurationprofile/" + profileID)
}

func appconfigStrategyARN(id string) string { return appconfigARN("deploymentstrategy/" + id) }

func appconfigDeploymentARN(appID, envID string, number int32) string {
	return appconfigARN(fmt.Sprintf("application/%s/environment/%s/deployment/%d", appID, envID, number))
}

func appconfigKey(parts ...string) string { return strings.Join(parts, "/") }

// appconfigReadJSON decodes a request body, answering BadRequestException when
// it cannot.
func appconfigReadJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.ContentLength == 0 && r.Body == http.NoBody {
		return true
	}
	if err := sim.ReadJSON(r, v); err != nil {
		appconfigBadRequest(w, "Unable to parse request body: "+err.Error())
		return false
	}
	return true
}

// appconfigPage pages items sorted by key with the API's max_results (1 to
// 50) and an opaque next_token.
func appconfigPage[T any](w http.ResponseWriter, r *http.Request, items []T, key func(T) string) ([]T, string, bool) {
	slices.SortFunc(items, func(a, b T) int { return strings.Compare(key(a), key(b)) })
	limit := 50
	if raw := r.URL.Query().Get("max_results"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 50 {
			appconfigBadRequest(w, "MaxResults must be between 1 and 50.")
			return nil, "", false
		}
		limit = n
	}
	start := 0
	if token := r.URL.Query().Get("next_token"); token != "" {
		after, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil {
			appconfigBadRequest(w, "The next token is invalid.")
			return nil, "", false
		}
		start = len(items)
		for i, item := range items {
			if key(item) > string(after) {
				start = i
				break
			}
		}
	}
	end := min(start+limit, len(items))
	page := items[start:end]
	next := ""
	if end < len(items) {
		next = base64.RawURLEncoding.EncodeToString([]byte(key(page[len(page)-1])))
	}
	return page, next, true
}

func appconfigWritePage[T any](w http.ResponseWriter, r *http.Request, items []T, key func(T) string, wire func(T) any) {
	page, next, ok := appconfigPage(w, r, items, key)
	if !ok {
		return
	}
	out := make([]any, 0, len(page))
	for _, item := range page {
		out = append(out, wire(item))
	}
	body := map[string]any{"Items": out}
	if next != "" {
		body["NextToken"] = next
	}
	appconfigWriteJSON(w, http.StatusOK, body)
}

func appconfigCheckName(w http.ResponseWriter, field, name string, max int) bool {
	if n := len([]rune(name)); n < 1 || n > max {
		appconfigBadRequest(w, fmt.Sprintf("%s must be between 1 and %d characters.", field, max))
		return false
	}
	return true
}

func appconfigCheckDescription(w http.ResponseWriter, description *string) bool {
	if description != nil && len([]rune(*description)) > 1024 {
		appconfigBadRequest(w, "Description must be at most 1024 characters.")
		return false
	}
	return true
}

func appconfigCheckTags(w http.ResponseWriter, tags map[string]string) bool {
	if len(tags) > 50 {
		appconfigBadRequest(w, "A resource can have at most 50 tags.")
		return false
	}
	for k, v := range tags {
		if len(k) < 1 || len(k) > 128 || len(v) > 256 {
			appconfigBadRequest(w, "Tag keys must be 1 to 128 characters and tag values at most 256 characters.")
			return false
		}
	}
	return true
}

func appconfigPutTags(arn string, tags map[string]string) {
	if len(tags) > 0 {
		appconfigTags.Put(arn, tags)
	}
}

func appconfigLookupApp(w http.ResponseWriter, id string) (appconfigApplication, bool) {
	app, ok := appconfigApps.Get(id)
	if !ok {
		appconfigNotFound(w, fmt.Sprintf("Application %s not found", id), id)
	}
	return app, ok
}

func appconfigLookupEnv(w http.ResponseWriter, appID, envID string) (appconfigEnvironment, bool) {
	if _, ok := appconfigLookupApp(w, appID); !ok {
		return appconfigEnvironment{}, false
	}
	env, ok := appconfigEnvs.Get(appconfigKey(appID, envID))
	if !ok {
		appconfigNotFound(w, fmt.Sprintf("Environment %s not found", envID), envID)
	}
	return env, ok
}

func appconfigLookupProfile(w http.ResponseWriter, appID, profileID string) (appconfigProfile, bool) {
	if _, ok := appconfigLookupApp(w, appID); !ok {
		return appconfigProfile{}, false
	}
	p, ok := appconfigProfiles.Get(appconfigKey(appID, profileID))
	if !ok {
		appconfigNotFound(w, fmt.Sprintf("ConfigurationProfile %s not found", profileID), profileID)
	}
	return p, ok
}

func appconfigLookupStrategy(id string) (appconfigStrategy, bool) {
	for _, s := range appconfigPredefinedStrategies {
		if s.ID == id {
			return s, true
		}
	}
	return appconfigStrategies.Get(id)
}

func handleAppConfigCreateApplication(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string
		Description *string
		Tags        map[string]string
	}
	if !appconfigReadJSON(w, r, &req) || !appconfigCheckName(w, "Name", req.Name, 64) ||
		!appconfigCheckDescription(w, req.Description) || !appconfigCheckTags(w, req.Tags) {
		return
	}
	app := appconfigApplication{ID: appconfigNewID(), Name: req.Name, Description: appconfigString(req.Description)}
	appconfigApps.Put(app.ID, app)
	appconfigPutTags(appconfigAppARN(app.ID), req.Tags)
	appconfigWriteJSON(w, http.StatusCreated, app)
}

func handleAppConfigListApplications(w http.ResponseWriter, r *http.Request) {
	appconfigWritePage(w, r, appconfigApps.List(), func(a appconfigApplication) string { return a.ID },
		func(a appconfigApplication) any { return a })
}

func handleAppConfigGetApplication(w http.ResponseWriter, r *http.Request) {
	if app, ok := appconfigLookupApp(w, r.PathValue("ApplicationId")); ok {
		appconfigWriteJSON(w, http.StatusOK, app)
	}
}

func handleAppConfigUpdateApplication(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        *string
		Description *string
	}
	if !appconfigReadJSON(w, r, &req) || !appconfigCheckDescription(w, req.Description) {
		return
	}
	if req.Name != nil && !appconfigCheckName(w, "Name", *req.Name, 64) {
		return
	}
	id := r.PathValue("ApplicationId")
	var out appconfigApplication
	if !appconfigApps.Update(id, func(a *appconfigApplication) {
		if req.Name != nil {
			a.Name = *req.Name
		}
		if req.Description != nil {
			a.Description = *req.Description
		}
		out = *a
	}) {
		appconfigNotFound(w, fmt.Sprintf("Application %s not found", id), id)
		return
	}
	appconfigWriteJSON(w, http.StatusOK, out)
}

func handleAppConfigDeleteApplication(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("ApplicationId")
	if _, ok := appconfigLookupApp(w, id); !ok {
		return
	}
	prefix := id + "/"
	for _, kv := range appconfigEnvs.ListPrefix(prefix) {
		appconfigDeleteEnvironment(kv.Item)
	}
	for _, kv := range appconfigProfiles.ListPrefix(prefix) {
		appconfigDeleteProfile(kv.Item)
	}
	appconfigApps.Delete(id)
	appconfigTags.Delete(appconfigAppARN(id))
	w.WriteHeader(http.StatusNoContent)
}

func appconfigCheckMonitors(w http.ResponseWriter, monitors []appconfigMonitor) bool {
	if len(monitors) > 5 {
		appconfigBadRequest(w, "An environment can have at most 5 monitors.")
		return false
	}
	for _, m := range monitors {
		if m.AlarmArn == "" || len(m.AlarmArn) > 2048 {
			appconfigBadRequest(w, "Monitor AlarmArn must be between 1 and 2048 characters.")
			return false
		}
	}
	return true
}

func appconfigEnvWire(e appconfigEnvironment) map[string]any {
	monitors := e.Monitors
	if monitors == nil {
		monitors = []appconfigMonitor{}
	}
	return map[string]any{
		"ApplicationId": e.ApplicationID, "Id": e.ID, "Name": e.Name, "Description": e.Description,
		"State": appconfigEnvironmentState(e, time.Now()), "Monitors": monitors,
	}
}

func handleAppConfigCreateEnvironment(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("ApplicationId")
	var req struct {
		Name        string
		Description *string
		Monitors    []appconfigMonitor
		Tags        map[string]string
	}
	if !appconfigReadJSON(w, r, &req) || !appconfigCheckName(w, "Name", req.Name, 64) ||
		!appconfigCheckDescription(w, req.Description) || !appconfigCheckMonitors(w, req.Monitors) || !appconfigCheckTags(w, req.Tags) {
		return
	}
	if _, ok := appconfigLookupApp(w, appID); !ok {
		return
	}
	env := appconfigEnvironment{ApplicationID: appID, ID: appconfigNewID(), Name: req.Name,
		Description: appconfigString(req.Description), Monitors: req.Monitors, CreatedAt: time.Now().UTC()}
	appconfigEnvs.Put(appconfigKey(appID, env.ID), env)
	appconfigPutTags(appconfigEnvARN(appID, env.ID), req.Tags)
	appconfigWriteJSON(w, http.StatusCreated, appconfigEnvWire(env))
}

func handleAppConfigListEnvironments(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("ApplicationId")
	if _, ok := appconfigLookupApp(w, appID); !ok {
		return
	}
	var envs []appconfigEnvironment
	for _, kv := range appconfigEnvs.ListPrefix(appID + "/") {
		envs = append(envs, kv.Item)
	}
	appconfigWritePage(w, r, envs, func(e appconfigEnvironment) string { return e.ID },
		func(e appconfigEnvironment) any { return appconfigEnvWire(e) })
}

func handleAppConfigGetEnvironment(w http.ResponseWriter, r *http.Request) {
	if env, ok := appconfigLookupEnv(w, r.PathValue("ApplicationId"), r.PathValue("EnvironmentId")); ok {
		appconfigWriteJSON(w, http.StatusOK, appconfigEnvWire(env))
	}
}

func handleAppConfigUpdateEnvironment(w http.ResponseWriter, r *http.Request) {
	appID, envID := r.PathValue("ApplicationId"), r.PathValue("EnvironmentId")
	var req struct {
		Name        *string
		Description *string
		Monitors    *[]appconfigMonitor
	}
	if !appconfigReadJSON(w, r, &req) || !appconfigCheckDescription(w, req.Description) {
		return
	}
	if req.Name != nil && !appconfigCheckName(w, "Name", *req.Name, 64) {
		return
	}
	if req.Monitors != nil && !appconfigCheckMonitors(w, *req.Monitors) {
		return
	}
	if _, ok := appconfigLookupEnv(w, appID, envID); !ok {
		return
	}
	var out appconfigEnvironment
	appconfigEnvs.Update(appconfigKey(appID, envID), func(e *appconfigEnvironment) {
		if req.Name != nil {
			e.Name = *req.Name
		}
		if req.Description != nil {
			e.Description = *req.Description
		}
		if req.Monitors != nil {
			e.Monitors = *req.Monitors
		}
		out = *e
	})
	appconfigWriteJSON(w, http.StatusOK, appconfigEnvWire(out))
}

// appconfigProtected reports whether deletion protection keeps a resource
// last accessed at accessed and created at created from being deleted under
// the request's DeletionProtectionCheck.
func appconfigProtected(r *http.Request, created, accessed time.Time) bool {
	check := r.Header.Get("x-amzn-deletion-protection-check")
	settings := appconfigAccount()
	switch check {
	case "BYPASS":
		return false
	case "APPLY":
	default:
		if !settings.DeletionProtectionEnabled || time.Since(created) < time.Hour {
			return false
		}
	}
	window := time.Duration(settings.ProtectionPeriodInMinutes) * time.Minute
	return !accessed.IsZero() && time.Since(accessed) < window
}

func appconfigCheckProtectionHeader(w http.ResponseWriter, r *http.Request) bool {
	switch r.Header.Get("x-amzn-deletion-protection-check") {
	case "", "ACCOUNT_DEFAULT", "APPLY", "BYPASS":
		return true
	}
	appconfigBadRequest(w, "DeletionProtectionCheck must be one of ACCOUNT_DEFAULT, APPLY or BYPASS.")
	return false
}

func handleAppConfigDeleteEnvironment(w http.ResponseWriter, r *http.Request) {
	if !appconfigCheckProtectionHeader(w, r) {
		return
	}
	env, ok := appconfigLookupEnv(w, r.PathValue("ApplicationId"), r.PathValue("EnvironmentId"))
	if !ok {
		return
	}
	if appconfigProtected(r, env.CreatedAt, env.AccessedAt) {
		appconfigBadRequest(w, fmt.Sprintf("Environment %s is actively being used in your application and cannot be deleted.", env.Name))
		return
	}
	if d, ok := appconfigLatestDeployment(env.ApplicationID, env.ID); ok && appconfigDeploymentActive(d, time.Now()) {
		appconfigError(w, http.StatusConflict, "ConflictException", fmt.Sprintf("Environment %s has a deployment in progress and cannot be deleted.", env.Name))
		return
	}
	appconfigDeleteEnvironment(env)
	w.WriteHeader(http.StatusNoContent)
}

func appconfigDeleteEnvironment(env appconfigEnvironment) {
	for _, kv := range appconfigDeploys.ListPrefix(appconfigKey(env.ApplicationID, env.ID) + "/") {
		appconfigDeploys.Delete(kv.ID)
		appconfigTags.Delete(appconfigDeploymentARN(env.ApplicationID, env.ID, kv.Item.DeploymentNumber))
	}
	appconfigEnvs.Delete(appconfigKey(env.ApplicationID, env.ID))
	appconfigTags.Delete(appconfigEnvARN(env.ApplicationID, env.ID))
}

var appconfigProfileTypePattern = regexp.MustCompile(`^[a-zA-Z0-9.\-]+$`)

func appconfigCheckValidators(w http.ResponseWriter, validators []appconfigValidator) bool {
	if len(validators) > 2 {
		appconfigBadRequest(w, "A configuration profile can have at most 2 validators.")
		return false
	}
	for _, v := range validators {
		switch v.Type {
		case "JSON_SCHEMA":
			if _, err := appconfigCompileSchema(v.Content); err != nil {
				appconfigBadRequest(w, "Invalid JSON Schema validator: "+err.Error())
				return false
			}
		case "LAMBDA":
			if v.Content == "" {
				appconfigBadRequest(w, "A LAMBDA validator names a function.")
				return false
			}
		default:
			appconfigBadRequest(w, "Validator Type must be JSON_SCHEMA or LAMBDA.")
			return false
		}
		if len(v.Content) > 32768 {
			appconfigBadRequest(w, "Validator Content must be at most 32768 characters.")
			return false
		}
	}
	return true
}

// appconfigResolveKMS resolves a KMS key identifier to the key's ARN.
func appconfigResolveKMS(w http.ResponseWriter, identifier string) (string, bool) {
	keyID, ok := resolveKMSKey(identifier)
	if !ok {
		appconfigBadRequest(w, fmt.Sprintf("The KMS key %s could not be found.", identifier))
		return "", false
	}
	return kmsKeyArn(keyID), true
}

func appconfigProfileWire(p appconfigProfile) map[string]any {
	validators := p.Validators
	if validators == nil {
		validators = []appconfigValidator{}
	}
	out := map[string]any{
		"ApplicationId": p.ApplicationID, "Id": p.ID, "Name": p.Name, "Description": p.Description,
		"LocationUri": p.LocationURI, "Validators": validators, "Type": p.Type,
	}
	if p.RetrievalRoleArn != "" {
		out["RetrievalRoleArn"] = p.RetrievalRoleArn
	}
	if p.KmsKeyIdentifier != "" {
		out["KmsKeyIdentifier"] = p.KmsKeyIdentifier
		out["KmsKeyArn"] = p.KmsKeyArn
	}
	return out
}

// appconfigCheckLocation accepts the location URIs whose data the simulator
// reads: the hosted store, Amazon S3 objects and Parameter Store parameters.
func appconfigCheckLocation(w http.ResponseWriter, uri, profileType string) bool {
	switch {
	case uri == appconfigHosted:
		return true
	case profileType == appconfigFeatureFlags:
		appconfigBadRequest(w, "Feature flag configuration profiles must use the hosted location.")
		return false
	case strings.HasPrefix(uri, "s3://") && strings.Contains(strings.TrimPrefix(uri, "s3://"), "/"):
		return true
	case strings.HasPrefix(uri, "ssm-parameter://") && len(uri) > len("ssm-parameter://"),
		strings.HasPrefix(uri, "arn:") && strings.Contains(uri, ":ssm:") && strings.Contains(uri, ":parameter/"):
		return true
	}
	appconfigBadRequest(w, fmt.Sprintf("LocationUri %s is not supported.", uri))
	return false
}

func handleAppConfigCreateProfile(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("ApplicationId")
	var req struct {
		Name             string
		Description      *string
		LocationUri      string
		RetrievalRoleArn string
		Validators       []appconfigValidator
		Tags             map[string]string
		Type             string
		KmsKeyIdentifier string
	}
	if !appconfigReadJSON(w, r, &req) || !appconfigCheckName(w, "Name", req.Name, 128) ||
		!appconfigCheckDescription(w, req.Description) || !appconfigCheckTags(w, req.Tags) {
		return
	}
	if req.LocationUri == "" || len(req.LocationUri) > 2048 {
		appconfigBadRequest(w, "LocationUri must be between 1 and 2048 characters.")
		return
	}
	if req.Type == "" {
		req.Type = appconfigFreeform
	}
	if !appconfigProfileTypePattern.MatchString(req.Type) {
		appconfigBadRequest(w, fmt.Sprintf("Type %s is not valid.", req.Type))
		return
	}
	if !appconfigCheckLocation(w, req.LocationUri, req.Type) || !appconfigCheckValidators(w, req.Validators) {
		return
	}
	if req.LocationUri != appconfigHosted && req.RetrievalRoleArn == "" {
		appconfigBadRequest(w, "RetrievalRoleArn is required for configurations outside the AppConfig hosted configuration store.")
		return
	}
	if _, ok := appconfigLookupApp(w, appID); !ok {
		return
	}
	p := appconfigProfile{ApplicationID: appID, ID: appconfigNewID(), Name: req.Name, Description: appconfigString(req.Description),
		LocationURI: req.LocationUri, RetrievalRoleArn: req.RetrievalRoleArn, Validators: req.Validators, Type: req.Type,
		CreatedAt: time.Now().UTC()}
	if req.KmsKeyIdentifier != "" {
		arn, ok := appconfigResolveKMS(w, req.KmsKeyIdentifier)
		if !ok {
			return
		}
		p.KmsKeyIdentifier, p.KmsKeyArn = req.KmsKeyIdentifier, arn
	}
	appconfigProfiles.Put(appconfigKey(appID, p.ID), p)
	appconfigPutTags(appconfigProfileARN(appID, p.ID), req.Tags)
	appconfigWriteJSON(w, http.StatusCreated, appconfigProfileWire(p))
}

func handleAppConfigListProfiles(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("ApplicationId")
	if _, ok := appconfigLookupApp(w, appID); !ok {
		return
	}
	wantType := r.URL.Query().Get("type")
	var profiles []appconfigProfile
	for _, kv := range appconfigProfiles.ListPrefix(appID + "/") {
		if wantType == "" || kv.Item.Type == wantType {
			profiles = append(profiles, kv.Item)
		}
	}
	appconfigWritePage(w, r, profiles, func(p appconfigProfile) string { return p.ID }, func(p appconfigProfile) any {
		types := []string{}
		for _, v := range p.Validators {
			types = append(types, v.Type)
		}
		return map[string]any{"ApplicationId": p.ApplicationID, "Id": p.ID, "Name": p.Name,
			"LocationUri": p.LocationURI, "ValidatorTypes": types, "Type": p.Type}
	})
}

func handleAppConfigGetProfile(w http.ResponseWriter, r *http.Request) {
	if p, ok := appconfigLookupProfile(w, r.PathValue("ApplicationId"), r.PathValue("ConfigurationProfileId")); ok {
		appconfigWriteJSON(w, http.StatusOK, appconfigProfileWire(p))
	}
}

func handleAppConfigUpdateProfile(w http.ResponseWriter, r *http.Request) {
	appID, profileID := r.PathValue("ApplicationId"), r.PathValue("ConfigurationProfileId")
	var req struct {
		Name             *string
		Description      *string
		RetrievalRoleArn *string
		Validators       *[]appconfigValidator
		KmsKeyIdentifier *string
	}
	if !appconfigReadJSON(w, r, &req) || !appconfigCheckDescription(w, req.Description) {
		return
	}
	if req.Name != nil && !appconfigCheckName(w, "Name", *req.Name, 128) {
		return
	}
	if req.Validators != nil && !appconfigCheckValidators(w, *req.Validators) {
		return
	}
	if _, ok := appconfigLookupProfile(w, appID, profileID); !ok {
		return
	}
	kmsArn := ""
	if req.KmsKeyIdentifier != nil && *req.KmsKeyIdentifier != "" {
		arn, ok := appconfigResolveKMS(w, *req.KmsKeyIdentifier)
		if !ok {
			return
		}
		kmsArn = arn
	}
	var out appconfigProfile
	appconfigProfiles.Update(appconfigKey(appID, profileID), func(p *appconfigProfile) {
		if req.Name != nil {
			p.Name = *req.Name
		}
		if req.Description != nil {
			p.Description = *req.Description
		}
		if req.RetrievalRoleArn != nil {
			p.RetrievalRoleArn = *req.RetrievalRoleArn
		}
		if req.Validators != nil {
			p.Validators = *req.Validators
		}
		if req.KmsKeyIdentifier != nil {
			p.KmsKeyIdentifier, p.KmsKeyArn = *req.KmsKeyIdentifier, kmsArn
		}
		out = *p
	})
	appconfigWriteJSON(w, http.StatusOK, appconfigProfileWire(out))
}

func handleAppConfigDeleteProfile(w http.ResponseWriter, r *http.Request) {
	if !appconfigCheckProtectionHeader(w, r) {
		return
	}
	p, ok := appconfigLookupProfile(w, r.PathValue("ApplicationId"), r.PathValue("ConfigurationProfileId"))
	if !ok {
		return
	}
	if appconfigProtected(r, p.CreatedAt, p.AccessedAt) {
		appconfigBadRequest(w, fmt.Sprintf("Configuration profile %s is actively being used in your application and cannot be deleted.", p.Name))
		return
	}
	appconfigDeleteProfile(p)
	w.WriteHeader(http.StatusNoContent)
}

func appconfigDeleteProfile(p appconfigProfile) {
	for _, kv := range appconfigVersions.ListPrefix(appconfigKey(p.ApplicationID, p.ID) + "/") {
		appconfigVersions.Delete(kv.ID)
	}
	appconfigProfiles.Delete(appconfigKey(p.ApplicationID, p.ID))
	appconfigTags.Delete(appconfigProfileARN(p.ApplicationID, p.ID))
}

func appconfigStrategyWire(s appconfigStrategy) map[string]any {
	return map[string]any{
		"Id": s.ID, "Name": s.Name, "Description": s.Description, "DeploymentDurationInMinutes": s.DeploymentDurationInMinutes,
		"GrowthType": s.GrowthType, "GrowthFactor": s.GrowthFactor, "FinalBakeTimeInMinutes": s.FinalBakeTimeInMinutes,
		"ReplicateTo": s.ReplicateTo,
	}
}

func appconfigCheckStrategyFields(w http.ResponseWriter, duration, bake *int32, growth *float32, growthType *string) bool {
	for _, m := range []*int32{duration, bake} {
		if m != nil && (*m < 0 || *m > 1440) {
			appconfigBadRequest(w, "Deployment duration and final bake time must be between 0 and 1440 minutes.")
			return false
		}
	}
	if growth != nil && (*growth < 1 || *growth > 100 || math.IsNaN(float64(*growth))) {
		appconfigBadRequest(w, "GrowthFactor must be between 1 and 100.")
		return false
	}
	if growthType != nil && *growthType != "LINEAR" && *growthType != "EXPONENTIAL" {
		appconfigBadRequest(w, "GrowthType must be LINEAR or EXPONENTIAL.")
		return false
	}
	return true
}

func handleAppConfigCreateStrategy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name                        string
		Description                 *string
		DeploymentDurationInMinutes *int32
		FinalBakeTimeInMinutes      *int32
		GrowthFactor                *float32
		GrowthType                  *string
		ReplicateTo                 *string
		Tags                        map[string]string
	}
	if !appconfigReadJSON(w, r, &req) || !appconfigCheckName(w, "Name", req.Name, 64) ||
		!appconfigCheckDescription(w, req.Description) || !appconfigCheckTags(w, req.Tags) {
		return
	}
	if req.DeploymentDurationInMinutes == nil || req.GrowthFactor == nil {
		appconfigBadRequest(w, "DeploymentDurationInMinutes and GrowthFactor are required.")
		return
	}
	if !appconfigCheckStrategyFields(w, req.DeploymentDurationInMinutes, req.FinalBakeTimeInMinutes, req.GrowthFactor, req.GrowthType) {
		return
	}
	s := appconfigStrategy{ID: appconfigNewID(), Name: req.Name, Description: appconfigString(req.Description),
		DeploymentDurationInMinutes: *req.DeploymentDurationInMinutes, GrowthFactor: *req.GrowthFactor,
		GrowthType: "LINEAR", ReplicateTo: "NONE"}
	if req.FinalBakeTimeInMinutes != nil {
		s.FinalBakeTimeInMinutes = *req.FinalBakeTimeInMinutes
	}
	if req.GrowthType != nil {
		s.GrowthType = *req.GrowthType
	}
	if req.ReplicateTo != nil {
		switch *req.ReplicateTo {
		case "NONE":
		case "SSM_DOCUMENT":
			appconfigBadRequest(w, "ReplicateTo SSM_DOCUMENT is not supported.")
			return
		default:
			appconfigBadRequest(w, "ReplicateTo must be NONE or SSM_DOCUMENT.")
			return
		}
	}
	appconfigStrategies.Put(s.ID, s)
	appconfigPutTags(appconfigStrategyARN(s.ID), req.Tags)
	appconfigWriteJSON(w, http.StatusCreated, appconfigStrategyWire(s))
}

func handleAppConfigListStrategies(w http.ResponseWriter, r *http.Request) {
	all := append(slices.Clone(appconfigPredefinedStrategies), appconfigStrategies.List()...)
	appconfigWritePage(w, r, all, func(s appconfigStrategy) string { return s.ID },
		func(s appconfigStrategy) any { return appconfigStrategyWire(s) })
}

func handleAppConfigGetStrategy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("DeploymentStrategyId")
	s, ok := appconfigLookupStrategy(id)
	if !ok {
		appconfigNotFound(w, fmt.Sprintf("Deployment strategy %s not found", id), id)
		return
	}
	appconfigWriteJSON(w, http.StatusOK, appconfigStrategyWire(s))
}

func appconfigPredefined(id string) bool { return strings.HasPrefix(id, "AppConfig.") }

func handleAppConfigUpdateStrategy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("DeploymentStrategyId")
	var req struct {
		Description                 *string
		DeploymentDurationInMinutes *int32
		FinalBakeTimeInMinutes      *int32
		GrowthFactor                *float32
		GrowthType                  *string
	}
	if !appconfigReadJSON(w, r, &req) || !appconfigCheckDescription(w, req.Description) ||
		!appconfigCheckStrategyFields(w, req.DeploymentDurationInMinutes, req.FinalBakeTimeInMinutes, req.GrowthFactor, req.GrowthType) {
		return
	}
	if appconfigPredefined(id) {
		appconfigBadRequest(w, "Predefined deployment strategies cannot be modified.")
		return
	}
	var out appconfigStrategy
	if !appconfigStrategies.Update(id, func(s *appconfigStrategy) {
		if req.Description != nil {
			s.Description = *req.Description
		}
		if req.DeploymentDurationInMinutes != nil {
			s.DeploymentDurationInMinutes = *req.DeploymentDurationInMinutes
		}
		if req.FinalBakeTimeInMinutes != nil {
			s.FinalBakeTimeInMinutes = *req.FinalBakeTimeInMinutes
		}
		if req.GrowthFactor != nil {
			s.GrowthFactor = *req.GrowthFactor
		}
		if req.GrowthType != nil {
			s.GrowthType = *req.GrowthType
		}
		out = *s
	}) {
		appconfigNotFound(w, fmt.Sprintf("Deployment strategy %s not found", id), id)
		return
	}
	appconfigWriteJSON(w, http.StatusOK, appconfigStrategyWire(out))
}

func handleAppConfigDeleteStrategy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("DeploymentStrategyId")
	if appconfigPredefined(id) {
		appconfigBadRequest(w, "Predefined deployment strategies cannot be deleted.")
		return
	}
	if !appconfigStrategies.Delete(id) {
		appconfigNotFound(w, fmt.Sprintf("Deployment strategy %s not found", id), id)
		return
	}
	appconfigTags.Delete(appconfigStrategyARN(id))
	w.WriteHeader(http.StatusNoContent)
}

func appconfigAccount() appconfigAccountSettings {
	s, ok := appconfigSettings.Get("account")
	if !ok {
		return appconfigAccountSettings{ProtectionPeriodInMinutes: 60}
	}
	return s
}

func appconfigAccountWire(s appconfigAccountSettings) map[string]any {
	return map[string]any{
		"DeletionProtection": map[string]any{"Enabled": s.DeletionProtectionEnabled, "ProtectionPeriodInMinutes": s.ProtectionPeriodInMinutes},
		"VendedMetrics":      map[string]any{"Enabled": s.VendedMetricsEnabled},
	}
}

func handleAppConfigGetAccountSettings(w http.ResponseWriter, _ *http.Request) {
	appconfigWriteJSON(w, http.StatusOK, appconfigAccountWire(appconfigAccount()))
}

func handleAppConfigUpdateAccountSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeletionProtection *struct {
			Enabled                   *bool
			ProtectionPeriodInMinutes *int32
		}
		VendedMetrics *struct{ Enabled *bool }
	}
	if !appconfigReadJSON(w, r, &req) {
		return
	}
	s := appconfigAccount()
	if dp := req.DeletionProtection; dp != nil {
		if dp.ProtectionPeriodInMinutes != nil {
			if *dp.ProtectionPeriodInMinutes < 15 || *dp.ProtectionPeriodInMinutes > 1440 {
				appconfigBadRequest(w, "ProtectionPeriodInMinutes must be between 15 and 1440.")
				return
			}
			s.ProtectionPeriodInMinutes = *dp.ProtectionPeriodInMinutes
		}
		if dp.Enabled != nil {
			s.DeletionProtectionEnabled = *dp.Enabled
		}
	}
	if vm := req.VendedMetrics; vm != nil && vm.Enabled != nil {
		s.VendedMetricsEnabled = *vm.Enabled
	}
	appconfigSettings.Put("account", s)
	appconfigWriteJSON(w, http.StatusOK, appconfigAccountWire(s))
}

// appconfigTaggable reports whether arn names an AWS AppConfig resource that
// exists.
func appconfigTaggable(arn string) bool {
	prefix := appconfigARN("")
	if !strings.HasPrefix(arn, prefix) {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(arn, prefix), "/")
	switch {
	case len(parts) == 2 && parts[0] == "application":
		_, ok := appconfigApps.Get(parts[1])
		return ok
	case len(parts) == 2 && parts[0] == "deploymentstrategy":
		_, ok := appconfigStrategies.Get(parts[1])
		return ok
	case len(parts) == 4 && parts[0] == "application" && parts[2] == "environment":
		_, ok := appconfigEnvs.Get(appconfigKey(parts[1], parts[3]))
		return ok
	case len(parts) == 4 && parts[0] == "application" && parts[2] == "configurationprofile":
		_, ok := appconfigProfiles.Get(appconfigKey(parts[1], parts[3]))
		return ok
	case len(parts) == 3 && parts[0] == "extension":
		n, err := strconv.Atoi(parts[2])
		if err != nil {
			return false
		}
		_, ok := appconfigExtensions.Get(appconfigExtensionKey(parts[1], int32(n)))
		return ok
	case len(parts) == 2 && parts[0] == "extensionassociation":
		_, ok := appconfigAssociations.Get(parts[1])
		return ok
	case len(parts) == 6 && parts[0] == "application" && parts[2] == "environment" && parts[4] == "deployment":
		n, err := strconv.Atoi(parts[5])
		if err != nil {
			return false
		}
		_, ok := appconfigDeploys.Get(appconfigDeploymentKey(parts[1], parts[3], int32(n)))
		return ok
	}
	return false
}

func appconfigTagTarget(w http.ResponseWriter, r *http.Request) (string, bool) {
	arn := r.PathValue("resourceArn")
	if !appconfigTaggable(arn) {
		appconfigNotFound(w, fmt.Sprintf("Resource %s not found", arn), arn)
		return "", false
	}
	return arn, true
}

func handleAppConfigListTags(w http.ResponseWriter, r *http.Request) {
	arn, ok := appconfigTagTarget(w, r)
	if !ok {
		return
	}
	tags, _ := appconfigTags.Get(arn)
	if tags == nil {
		tags = map[string]string{}
	}
	appconfigWriteJSON(w, http.StatusOK, map[string]any{"Tags": tags})
}

func handleAppConfigTagResource(w http.ResponseWriter, r *http.Request) {
	var req struct{ Tags map[string]string }
	if !appconfigReadJSON(w, r, &req) {
		return
	}
	arn, ok := appconfigTagTarget(w, r)
	if !ok {
		return
	}
	tags, _ := appconfigTags.Get(arn)
	merged := map[string]string{}
	for k, v := range tags {
		merged[k] = v
	}
	for k, v := range req.Tags {
		merged[k] = v
	}
	if !appconfigCheckTags(w, merged) {
		return
	}
	appconfigTags.Put(arn, merged)
	w.WriteHeader(http.StatusNoContent)
}

func handleAppConfigUntagResource(w http.ResponseWriter, r *http.Request) {
	arn, ok := appconfigTagTarget(w, r)
	if !ok {
		return
	}
	tags, _ := appconfigTags.Get(arn)
	for _, k := range r.URL.Query()["tagKeys"] {
		delete(tags, k)
	}
	if len(tags) == 0 {
		appconfigTags.Delete(arn)
	} else {
		appconfigTags.Put(arn, tags)
	}
	w.WriteHeader(http.StatusNoContent)
}

func appconfigString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
