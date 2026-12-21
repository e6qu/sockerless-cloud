package main

import (
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type appconfigExtensionAction struct {
	Name        string
	Description string `json:",omitempty"`
	URI         string `json:"Uri,omitempty"`
	RoleArn     string `json:",omitempty"`
	// uriParameter names the association parameter an AWS authored
	// extension's action delivers to.
	uriParameter string
}

type appconfigExtensionParameter struct {
	Description string `json:",omitempty"`
	Required    bool
	Dynamic     bool
}

type appconfigExtension struct {
	ID            string `json:"Id"`
	Name          string
	VersionNumber int32
	Description   string
	Actions       map[string][]appconfigExtensionAction
	Parameters    map[string]appconfigExtensionParameter
}

type appconfigAssociation struct {
	ID                     string `json:"Id"`
	ExtensionID            string `json:"ExtensionId"`
	ExtensionVersionNumber int32
	ResourceArn            string
	Parameters             map[string]string
}

// appconfigActionPoints lists the action points in the order a workflow
// reaches them, with the Type its invocation payload carries.
var appconfigActionPoints = map[string]string{
	"PRE_CREATE_HOSTED_CONFIGURATION_VERSION": "PreCreateHostedConfigurationVersion",
	"PRE_START_DEPLOYMENT":                    "PreStartDeployment",
	"AT_DEPLOYMENT_TICK":                      "AtDeploymentTick",
	"ON_DEPLOYMENT_START":                     "OnDeploymentStart",
	"ON_DEPLOYMENT_STEP":                      "OnDeploymentStep",
	"ON_DEPLOYMENT_BAKING":                    "OnDeploymentBaking",
	"ON_DEPLOYMENT_COMPLETE":                  "OnDeploymentComplete",
	"ON_DEPLOYMENT_ROLLED_BACK":               "OnDeploymentRolledBack",
}

func appconfigNotificationActions(uri, parameter string) map[string][]appconfigExtensionAction {
	actions := map[string][]appconfigExtensionAction{}
	for _, point := range []string{"ON_DEPLOYMENT_START", "ON_DEPLOYMENT_COMPLETE", "ON_DEPLOYMENT_ROLLED_BACK"} {
		actions[point] = []appconfigExtensionAction{{Name: appconfigActionPoints[point], URI: uri, uriParameter: parameter}}
	}
	return actions
}

// appconfigAuthoredExtensions are the extensions AWS authors in every
// account and Region, named and described as the AWS CLI's list-extensions
// example records them.
func appconfigAuthoredExtensions() []appconfigExtension {
	notify := " when a deployment of configuration data in AppConfig is started, completed, or rolled back. Can be associated to the following resources in AppConfig: Application, Environment, Configuration Profile."
	return []appconfigExtension{
		{ID: appconfigFeatureFlags, Name: "AppConfig Feature Flags Helper", VersionNumber: 1,
			Description: "Validates AppConfig feature flag data automatically against a JSON schema that includes structure and constraints. Also transforms feature flag data prior to sending to the client. This extension is automatically associated to configuration profiles with type \"AWS.AppConfig.FeatureFlags\"."},
		{ID: "AWS.AppConfig.JiraIntegration", Name: "AppConfig integration with Atlassian Jira", VersionNumber: 1,
			Description: "Exports feature flag data from AWS AppConfig into Jira. The lifecycle of each feature flag in AppConfig is tracked in Jira as an individual issue. Customers can see in Jira when flags are updated, turned on or off. Works in conjunction with the AppConfig app in the Atlassian Marketplace and is automatically associated to configuration profiles configured within that app."},
		{ID: "AWS.AppConfig.DeploymentNotificationsToEventBridge", Name: "AppConfig deployment events to Amazon EventBridge", VersionNumber: 1,
			Description: "Sends events to Amazon EventBridge" + notify,
			Actions:     appconfigNotificationActions(ebBusArn(ebBusName("")), "")},
		{ID: "AWS.AppConfig.DeploymentNotificationsToSqs", Name: "AppConfig deployment events to Amazon SQS", VersionNumber: 1,
			Description: "Sends messages to the configured Amazon SQS queue" + notify,
			Actions:     appconfigNotificationActions("", "queueArn"),
			Parameters:  map[string]appconfigExtensionParameter{"queueArn": {Required: true}}},
		{ID: "AWS.AppConfig.DeploymentNotificationsToSns", Name: "AppConfig deployment events to Amazon SNS", VersionNumber: 1,
			Description: "Sends events to the configured Amazon SNS topic" + notify,
			Actions:     appconfigNotificationActions("", "topicArn"),
			Parameters:  map[string]appconfigExtensionParameter{"topicArn": {Required: true}}},
	}
}

func appconfigAuthored(id string) (appconfigExtension, bool) {
	for _, e := range appconfigAuthoredExtensions() {
		if e.ID == id {
			return e, true
		}
	}
	return appconfigExtension{}, false
}

// An AWS authored extension's ARN names no account.
func appconfigExtensionARN(e appconfigExtension) string {
	if _, ok := appconfigAuthored(e.ID); ok {
		return fmt.Sprintf("arn:aws:appconfig:%s::extension/%s/%d", awsRegion(), e.ID, e.VersionNumber)
	}
	return appconfigARN(fmt.Sprintf("extension/%s/%d", e.ID, e.VersionNumber))
}

func appconfigAssociationARN(id string) string { return appconfigARN("extensionassociation/" + id) }

func appconfigExtensionKey(id string, version int32) string {
	return fmt.Sprintf("%s/%010d", id, version)
}

func appconfigExtensionVersions(id string) []appconfigExtension {
	if e, ok := appconfigAuthored(id); ok {
		return []appconfigExtension{e}
	}
	var out []appconfigExtension
	for _, kv := range appconfigExtensions.ListPrefix(id + "/") {
		out = append(out, kv.Item)
	}
	slices.SortFunc(out, func(a, b appconfigExtension) int { return int(a.VersionNumber - b.VersionNumber) })
	return out
}

var appconfigExtensionARNPattern = regexp.MustCompile(`^arn:aws[a-zA-Z-]*:appconfig:[^:]*:\d*:extension/([^/]+)/(\d+)$`)

// appconfigResolveExtension finds the extension a name, ID or ARN names, at
// version, or at its highest version when version is 0.
func appconfigResolveExtension(identifier string, version int32) (appconfigExtension, bool) {
	id := identifier
	if m := appconfigExtensionARNPattern.FindStringSubmatch(identifier); m != nil {
		n, _ := strconv.Atoi(m[2])
		id, version = m[1], int32(n)
	} else if _, authored := appconfigAuthored(id); !authored && len(appconfigExtensionVersions(id)) == 0 {
		for _, e := range appconfigExtensions.List() {
			if e.Name == identifier {
				id = e.ID
				break
			}
		}
	}
	versions := appconfigExtensionVersions(id)
	if len(versions) == 0 {
		return appconfigExtension{}, false
	}
	if version == 0 {
		return versions[len(versions)-1], true
	}
	for _, e := range versions {
		if e.VersionNumber == version {
			return e, true
		}
	}
	return appconfigExtension{}, false
}

func appconfigExtensionWire(e appconfigExtension) map[string]any {
	out := map[string]any{"Id": e.ID, "Name": e.Name, "VersionNumber": e.VersionNumber, "Arn": appconfigExtensionARN(e)}
	if e.Description != "" {
		out["Description"] = e.Description
	}
	if len(e.Actions) > 0 {
		out["Actions"] = e.Actions
	}
	if len(e.Parameters) > 0 {
		out["Parameters"] = e.Parameters
	}
	return out
}

func appconfigExtensionSummary(e appconfigExtension) any {
	out := map[string]any{"Id": e.ID, "Name": e.Name, "VersionNumber": e.VersionNumber, "Arn": appconfigExtensionARN(e)}
	if e.Description != "" {
		out["Description"] = e.Description
	}
	return out
}

var appconfigExtensionNamePattern = regexp.MustCompile(`^[^/#:\n]{1,64}$`)

// appconfigCheckActions refuses actions outside the model's bounds: one to
// five action points, one action at each, and a URI AWS AppConfig can call.
func appconfigCheckActions(w http.ResponseWriter, actions map[string][]appconfigExtensionAction) bool {
	if len(actions) < 1 || len(actions) > 5 {
		appconfigBadRequest(w, "An extension defines actions at 1 to 5 action points.")
		return false
	}
	for point, list := range actions {
		if _, ok := appconfigActionPoints[point]; !ok {
			appconfigBadRequest(w, fmt.Sprintf("%s is not an action point.", point))
			return false
		}
		if len(list) != 1 {
			appconfigBadRequest(w, fmt.Sprintf("Action point %s takes exactly one action.", point))
			return false
		}
		a := list[0]
		if !appconfigCheckName(w, "Action name", a.Name, 64) || !appconfigCheckDescription(w, &a.Description) {
			return false
		}
		if refusal := appconfigCheckActionURI(a.URI); refusal != "" {
			appconfigBadRequest(w, refusal)
			return false
		}
		if a.RoleArn != "" && !awsIsARNOf(a.RoleArn, "iam") {
			appconfigBadRequest(w, fmt.Sprintf("RoleArn %s is not an IAM role ARN.", a.RoleArn))
			return false
		}
	}
	return true
}

// appconfigCheckActionURI accepts the targets the Action shape names: a
// Lambda function, an Amazon SQS queue, an Amazon SNS topic or the default
// event bus.
func appconfigCheckActionURI(uri string) string {
	switch {
	case uri == "" || len(uri) > 2048:
		return "Uri must be between 1 and 2048 characters."
	case awsIsARNOf(uri, "lambda"), awsIsARNOf(uri, "sqs"), awsIsARNOf(uri, "sns"):
		return ""
	case awsIsARNOf(uri, "events"):
		if uri != ebBusArn(ebBusName("")) {
			return "An extension supports only the Amazon EventBridge default event bus."
		}
		return ""
	}
	return fmt.Sprintf("Uri %s names neither a Lambda function, an Amazon SQS queue, an Amazon SNS topic nor the default event bus.", uri)
}

func appconfigCheckParameters(w http.ResponseWriter, params map[string]appconfigExtensionParameter) bool {
	if len(params) > 10 {
		appconfigBadRequest(w, "An extension takes at most 10 parameters.")
		return false
	}
	for name, p := range params {
		if !appconfigExtensionNamePattern.MatchString(name) {
			appconfigBadRequest(w, fmt.Sprintf("Parameter name %s is not valid.", name))
			return false
		}
		if p.Required && p.Dynamic {
			appconfigBadRequest(w, fmt.Sprintf("Dynamic parameter %s cannot be required.", name))
			return false
		}
		if !appconfigCheckDescription(w, &p.Description) {
			return false
		}
	}
	return true
}

func handleAppConfigCreateExtension(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        string
		Description *string
		Actions     map[string][]appconfigExtensionAction
		Parameters  map[string]appconfigExtensionParameter
		Tags        map[string]string
	}
	if !appconfigReadJSON(w, r, &req) || !appconfigCheckDescription(w, req.Description) || !appconfigCheckTags(w, req.Tags) {
		return
	}
	if !appconfigExtensionNamePattern.MatchString(req.Name) {
		appconfigBadRequest(w, "Name must be 1 to 64 characters without /, #, : or a newline.")
		return
	}
	if !appconfigCheckActions(w, req.Actions) || !appconfigCheckParameters(w, req.Parameters) {
		return
	}
	appconfigMu.Lock()
	defer appconfigMu.Unlock()
	var latest appconfigExtension
	for _, e := range appconfigExtensions.List() {
		if e.Name == req.Name && e.VersionNumber > latest.VersionNumber {
			latest = e
		}
	}
	e := appconfigExtension{ID: appconfigNewID(), Name: req.Name, VersionNumber: 1, Description: appconfigString(req.Description),
		Actions: req.Actions, Parameters: req.Parameters}
	raw := r.Header.Get("Latest-Version-Number")
	switch {
	case latest.ID != "" && raw == "":
		appconfigError(w, http.StatusConflict, "ConflictException", fmt.Sprintf("An extension named %s already exists.", req.Name))
		return
	case raw != "":
		n, err := strconv.Atoi(raw)
		if err != nil {
			appconfigBadRequest(w, "LatestVersionNumber must be an integer.")
			return
		}
		if int32(n) != latest.VersionNumber {
			appconfigError(w, http.StatusConflict, "ConflictException",
				fmt.Sprintf("The latest version number of extension %s is %d, not %d.", req.Name, latest.VersionNumber, n))
			return
		}
		if latest.ID != "" {
			e.ID, e.VersionNumber = latest.ID, latest.VersionNumber+1
		}
	}
	appconfigExtensions.Put(appconfigExtensionKey(e.ID, e.VersionNumber), e)
	appconfigPutTags(appconfigExtensionARN(e), req.Tags)
	appconfigWriteJSON(w, http.StatusCreated, appconfigExtensionWire(e))
}

func appconfigVersionQuery(w http.ResponseWriter, r *http.Request, param string) (int32, bool) {
	raw := r.URL.Query().Get(param)
	if raw == "" {
		return 0, true
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		appconfigBadRequest(w, fmt.Sprintf("%s must be a positive integer.", param))
		return 0, false
	}
	return int32(n), true
}

func appconfigLookupExtension(w http.ResponseWriter, identifier string, version int32) (appconfigExtension, bool) {
	e, ok := appconfigResolveExtension(identifier, version)
	if !ok {
		appconfigNotFound(w, fmt.Sprintf("Extension %s not found", identifier), identifier)
	}
	return e, ok
}

func handleAppConfigGetExtension(w http.ResponseWriter, r *http.Request) {
	version, ok := appconfigVersionQuery(w, r, "version_number")
	if !ok {
		return
	}
	if e, ok := appconfigLookupExtension(w, r.PathValue("ExtensionIdentifier"), version); ok {
		appconfigWriteJSON(w, http.StatusOK, appconfigExtensionWire(e))
	}
}

func handleAppConfigListExtensions(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	latest := map[string]appconfigExtension{}
	for _, e := range appconfigExtensions.List() {
		if cur, ok := latest[e.ID]; !ok || e.VersionNumber > cur.VersionNumber {
			latest[e.ID] = e
		}
	}
	items := appconfigAuthoredExtensions()
	for _, e := range latest {
		items = append(items, e)
	}
	items = slices.DeleteFunc(items, func(e appconfigExtension) bool { return name != "" && e.Name != name })
	slices.SortStableFunc(items, func(a, b appconfigExtension) int { return strings.Compare(a.ID, b.ID) })
	appconfigWritePage(w, r, items, func(e appconfigExtension) string { return e.ID }, appconfigExtensionSummary)
}

func handleAppConfigUpdateExtension(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Description   *string
		Actions       map[string][]appconfigExtensionAction
		Parameters    map[string]appconfigExtensionParameter
		VersionNumber int32
	}
	if !appconfigReadJSON(w, r, &req) || !appconfigCheckDescription(w, req.Description) {
		return
	}
	if req.Actions != nil && !appconfigCheckActions(w, req.Actions) || req.Parameters != nil && !appconfigCheckParameters(w, req.Parameters) {
		return
	}
	appconfigMu.Lock()
	defer appconfigMu.Unlock()
	e, ok := appconfigLookupExtension(w, r.PathValue("ExtensionIdentifier"), req.VersionNumber)
	if !ok {
		return
	}
	if _, authored := appconfigAuthored(e.ID); authored {
		appconfigBadRequest(w, fmt.Sprintf("Extension %s is authored by AWS and cannot be changed.", e.ID))
		return
	}
	if req.Description != nil {
		e.Description = *req.Description
	}
	if req.Actions != nil {
		e.Actions = req.Actions
	}
	if req.Parameters != nil {
		e.Parameters = req.Parameters
	}
	appconfigExtensions.Put(appconfigExtensionKey(e.ID, e.VersionNumber), e)
	appconfigWriteJSON(w, http.StatusOK, appconfigExtensionWire(e))
}

func handleAppConfigDeleteExtension(w http.ResponseWriter, r *http.Request) {
	version, ok := appconfigVersionQuery(w, r, "version")
	if !ok {
		return
	}
	appconfigMu.Lock()
	defer appconfigMu.Unlock()
	e, ok := appconfigLookupExtension(w, r.PathValue("ExtensionIdentifier"), version)
	if !ok {
		return
	}
	if _, authored := appconfigAuthored(e.ID); authored {
		appconfigBadRequest(w, fmt.Sprintf("Extension %s is authored by AWS and cannot be deleted.", e.ID))
		return
	}
	appconfigExtensions.Delete(appconfigExtensionKey(e.ID, e.VersionNumber))
	appconfigTags.Delete(appconfigExtensionARN(e))
	w.WriteHeader(http.StatusNoContent)
}

// appconfigResourceExists reports whether an ARN names an application, an
// environment or a configuration profile, the resources an extension
// associates with.
func appconfigResourceExists(arn string) bool {
	parts := strings.Split(strings.TrimPrefix(arn, appconfigARN("")), "/")
	if !strings.HasPrefix(arn, appconfigARN("")) || parts[0] != "application" {
		return false
	}
	switch {
	case len(parts) == 2:
		_, ok := appconfigApps.Get(parts[1])
		return ok
	case len(parts) == 4 && parts[2] == "environment":
		_, ok := appconfigEnvs.Get(appconfigKey(parts[1], parts[3]))
		return ok
	case len(parts) == 4 && parts[2] == "configurationprofile":
		_, ok := appconfigProfiles.Get(appconfigKey(parts[1], parts[3]))
		return ok
	}
	return false
}

// appconfigCheckAssociationParameters holds an association's values to the
// extension's parameters: each a declared one, every required one present.
func appconfigCheckAssociationParameters(w http.ResponseWriter, e appconfigExtension, values map[string]string) bool {
	if len(values) > 10 {
		appconfigBadRequest(w, "An extension association takes at most 10 parameters.")
		return false
	}
	for name, value := range values {
		if _, ok := e.Parameters[name]; !ok {
			appconfigBadRequest(w, fmt.Sprintf("Extension %s defines no parameter %s.", e.Name, name))
			return false
		}
		if value == "" || len(value) > 2048 {
			appconfigBadRequest(w, fmt.Sprintf("The value of parameter %s must be between 1 and 2048 characters.", name))
			return false
		}
	}
	for _, name := range slices.Sorted(maps.Keys(e.Parameters)) {
		if _, given := values[name]; e.Parameters[name].Required && !given {
			appconfigBadRequest(w, fmt.Sprintf("Required parameter %s of extension %s has no value.", name, e.Name))
			return false
		}
	}
	return true
}

func appconfigAssociationWire(a appconfigAssociation) map[string]any {
	e, _ := appconfigResolveExtension(a.ExtensionID, a.ExtensionVersionNumber)
	params := a.Parameters
	if params == nil {
		params = map[string]string{}
	}
	return map[string]any{"Id": a.ID, "ExtensionArn": appconfigExtensionARN(e), "ResourceArn": a.ResourceArn,
		"Arn": appconfigAssociationARN(a.ID), "Parameters": params, "ExtensionVersionNumber": a.ExtensionVersionNumber}
}

func handleAppConfigCreateAssociation(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ExtensionIdentifier    string
		ExtensionVersionNumber int32
		ResourceIdentifier     string
		Parameters             map[string]string
		Tags                   map[string]string
	}
	if !appconfigReadJSON(w, r, &req) || !appconfigCheckTags(w, req.Tags) {
		return
	}
	if req.ExtensionIdentifier == "" || req.ResourceIdentifier == "" {
		appconfigBadRequest(w, "ExtensionIdentifier and ResourceIdentifier are required.")
		return
	}
	appconfigMu.Lock()
	defer appconfigMu.Unlock()
	e, ok := appconfigLookupExtension(w, req.ExtensionIdentifier, req.ExtensionVersionNumber)
	if !ok {
		return
	}
	if !appconfigResourceExists(req.ResourceIdentifier) {
		appconfigNotFound(w, fmt.Sprintf("Resource %s not found", req.ResourceIdentifier), req.ResourceIdentifier)
		return
	}
	if !appconfigCheckAssociationParameters(w, e, req.Parameters) {
		return
	}
	a := appconfigAssociation{ID: appconfigNewID(), ExtensionID: e.ID, ExtensionVersionNumber: e.VersionNumber,
		ResourceArn: req.ResourceIdentifier, Parameters: req.Parameters}
	appconfigAssociations.Put(a.ID, a)
	appconfigPutTags(appconfigAssociationARN(a.ID), req.Tags)
	appconfigWriteJSON(w, http.StatusCreated, appconfigAssociationWire(a))
}

func appconfigLookupAssociation(w http.ResponseWriter, id string) (appconfigAssociation, bool) {
	a, ok := appconfigAssociations.Get(id)
	if !ok {
		appconfigNotFound(w, fmt.Sprintf("Extension association %s not found", id), id)
	}
	return a, ok
}

func handleAppConfigGetAssociation(w http.ResponseWriter, r *http.Request) {
	if a, ok := appconfigLookupAssociation(w, r.PathValue("ExtensionAssociationId")); ok {
		appconfigWriteJSON(w, http.StatusOK, appconfigAssociationWire(a))
	}
}

func handleAppConfigListAssociations(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	version, ok := appconfigVersionQuery(w, r, "extension_version_number")
	if !ok {
		return
	}
	extensionID := ""
	if identifier := q.Get("extension_identifier"); identifier != "" {
		e, ok := appconfigResolveExtension(identifier, version)
		if !ok {
			appconfigWriteJSON(w, http.StatusOK, map[string]any{"Items": []any{}})
			return
		}
		extensionID = e.ID
	}
	resource := q.Get("resource_identifier")
	items := slices.DeleteFunc(appconfigAssociations.List(), func(a appconfigAssociation) bool {
		return resource != "" && a.ResourceArn != resource || extensionID != "" && a.ExtensionID != extensionID ||
			version != 0 && a.ExtensionVersionNumber != version
	})
	slices.SortFunc(items, func(a, b appconfigAssociation) int { return strings.Compare(a.ID, b.ID) })
	appconfigWritePage(w, r, items, func(a appconfigAssociation) string { return a.ID }, func(a appconfigAssociation) any {
		wire := appconfigAssociationWire(a)
		return map[string]any{"Id": a.ID, "ExtensionArn": wire["ExtensionArn"], "ResourceArn": a.ResourceArn}
	})
}

func handleAppConfigUpdateAssociation(w http.ResponseWriter, r *http.Request) {
	var req struct{ Parameters map[string]string }
	if !appconfigReadJSON(w, r, &req) {
		return
	}
	appconfigMu.Lock()
	defer appconfigMu.Unlock()
	a, ok := appconfigLookupAssociation(w, r.PathValue("ExtensionAssociationId"))
	if !ok {
		return
	}
	if req.Parameters != nil {
		e, _ := appconfigResolveExtension(a.ExtensionID, a.ExtensionVersionNumber)
		if !appconfigCheckAssociationParameters(w, e, req.Parameters) {
			return
		}
		a.Parameters = req.Parameters
	}
	appconfigAssociations.Put(a.ID, a)
	appconfigWriteJSON(w, http.StatusOK, appconfigAssociationWire(a))
}

func handleAppConfigDeleteAssociation(w http.ResponseWriter, r *http.Request) {
	appconfigMu.Lock()
	defer appconfigMu.Unlock()
	a, ok := appconfigLookupAssociation(w, r.PathValue("ExtensionAssociationId"))
	if !ok {
		return
	}
	appconfigAssociations.Delete(a.ID)
	appconfigTags.Delete(appconfigAssociationARN(a.ID))
	w.WriteHeader(http.StatusNoContent)
}
