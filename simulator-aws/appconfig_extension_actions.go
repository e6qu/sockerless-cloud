package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// appconfigApplied is an extension association a workflow applies, fixed
// when the workflow starts.
type appconfigApplied struct {
	ExtensionID            string `json:"ExtensionId"`
	ExtensionAssociationID string `json:"ExtensionAssociationId"`
	VersionNumber          int32
	Parameters             map[string]string
}

type appconfigActionInvocation struct {
	ExtensionIdentifier string
	ActionName          string
	URI                 string `json:"Uri"`
	RoleArn             string `json:",omitempty"`
	ErrorMessage        string `json:",omitempty"`
	ErrorCode           string `json:",omitempty"`
	InvocationID        string `json:"InvocationId"`
}

// appconfigInvoked records the actions a deployment event ran, so each
// event's actions run once and its log entry reports them.
type appconfigInvoked struct {
	EventType   string
	OccurredAt  time.Time
	Invocations []appconfigActionInvocation
}

// appconfigAppliedExtensions lists the associations on the application, the
// environment when envID names one, and the configuration profile.
func appconfigAppliedExtensions(appID, envID, profileID string) []appconfigApplied {
	resources := []string{appconfigAppARN(appID), appconfigProfileARN(appID, profileID)}
	if envID != "" {
		resources = append(resources, appconfigEnvARN(appID, envID))
	}
	var out []appconfigApplied
	for _, a := range appconfigAssociations.List() {
		if slices.Contains(resources, a.ResourceArn) {
			out = append(out, appconfigApplied{ExtensionID: a.ExtensionID, ExtensionAssociationID: a.ID,
				VersionNumber: a.ExtensionVersionNumber, Parameters: a.Parameters})
		}
	}
	slices.SortFunc(out, func(a, b appconfigApplied) int {
		return strings.Compare(a.ExtensionAssociationID, b.ExtensionAssociationID)
	})
	return out
}

// appconfigAction is one action an applied association runs at a point.
type appconfigAction struct {
	applied   appconfigApplied
	extension appconfigExtension
	action    appconfigExtensionAction
	uri       string
}

func appconfigActionsAt(applied []appconfigApplied, point string) []appconfigAction {
	var out []appconfigAction
	for _, a := range applied {
		e, ok := appconfigResolveExtension(a.ExtensionID, a.VersionNumber)
		if !ok {
			continue
		}
		for _, action := range e.Actions[point] {
			uri := action.URI
			if action.uriParameter != "" {
				uri = a.Parameters[action.uriParameter]
			}
			out = append(out, appconfigAction{applied: a, extension: e, action: action, uri: uri})
		}
	}
	return out
}

// appconfigDynamicKey splits a DynamicExtensionParameters key into the
// extension it addresses and the parameter.
var appconfigDynamicKey = regexp.MustCompile(`^([^#\n]{1,96})#([^/#\n]{1,64})$`)

func appconfigActionParameters(a appconfigAction, dynamic map[string]string) map[string]string {
	params := map[string]string{}
	for k, v := range a.applied.Parameters {
		params[k] = v
	}
	for key, value := range dynamic {
		m := appconfigDynamicKey.FindStringSubmatch(key)
		if m == nil || m[1] != a.extension.Name && m[1] != a.extension.ID {
			continue
		}
		if p, ok := a.extension.Parameters[m[2]]; ok && p.Dynamic {
			params[m[2]] = value
		}
	}
	return params
}

// appconfigActionReply is what a synchronous action's Lambda function
// returns: new content, a deployment directive, or an error.
type appconfigActionReply struct {
	Content     *string
	Directive   string
	Description string
	Error       string
	Message     string
}

type appconfigActionResult struct {
	invocation appconfigActionInvocation
	reply      appconfigActionReply
	failed     bool
}

// appconfigInvoke runs one action: a Lambda function synchronously at a
// PRE_* or AT_* point and through InvokeAsync at an ON_* one, a message to
// an Amazon SQS queue or Amazon SNS topic, or an event on the default bus.
// AWS AppConfig calls as the action's role when it names one, and as itself
// under the target's resource policy otherwise.
func appconfigInvoke(ctx context.Context, a appconfigAction, point string, payload map[string]any) appconfigActionResult {
	invocationID := appconfigNewID()
	payload["InvocationId"] = invocationID
	res := appconfigActionResult{invocation: appconfigActionInvocation{ExtensionIdentifier: a.extension.ID, ActionName: a.action.Name,
		URI: a.uri, RoleArn: a.action.RoleArn, InvocationID: invocationID}}
	body, _ := json.Marshal(payload)
	actor := awsActor{Service: appconfigSource, Source: appconfigAssociationARN(a.applied.ExtensionAssociationID), Role: a.action.RoleArn}
	var (
		status int
		header http.Header
		reply  []byte
		err    error
	)
	synchronous := !strings.HasPrefix(point, "ON_")
	switch {
	case awsIsARNOf(a.uri, "lambda") && synchronous:
		status, header, reply, err = awsCall(ctx, actor, "lambda", http.MethodPost, "/2015-03-31/functions/"+url.PathEscape(a.uri)+"/invocations",
			http.Header{"Content-Type": {"application/json"}}, body)
	case awsIsARNOf(a.uri, "lambda"):
		status, header, reply, err = awsCall(ctx, actor, "lambda", http.MethodPost, "/2014-11-13/functions/"+url.PathEscape(a.uri)+"/invoke-async/",
			http.Header{"Content-Type": {"application/json"}}, body)
	case awsIsARNOf(a.uri, "sqs"):
		queue := a.uri[strings.LastIndex(a.uri, ":")+1:]
		status, header, reply, err = awsCallJSON(ctx, actor, "sqs", "AmazonSQS.SendMessage", "application/x-amz-json-1.0",
			map[string]any{"QueueUrl": sqsQueueURL(queue), "MessageBody": string(body)})
	case awsIsARNOf(a.uri, "sns"):
		status, header, reply, err = awsCallQuery(ctx, actor, "sns", "Publish", "2010-03-31", url.Values{"TopicArn": {a.uri}, "Message": {string(body)},
			"MessageAttributes.entry.1.Name": {"MessageType"}, "MessageAttributes.entry.1.Value.DataType": {"String"},
			"MessageAttributes.entry.1.Value.StringValue": {appconfigActionPoints[point]}})
	case awsIsARNOf(a.uri, "events"):
		ebPutServiceEvent("aws.appconfig", appconfigDetailType(appconfigActionPoints[point]), string(body),
			[]string{appconfigAssociationARN(a.applied.ExtensionAssociationID)})
		status = http.StatusOK
	default:
		err = fmt.Errorf("the action Uri %q names no target AWS AppConfig can call", a.uri)
	}
	switch {
	case err != nil:
		res.failed = true
		res.invocation.ErrorCode, res.invocation.ErrorMessage = "InvocationFailed", err.Error()
		if callErr, ok := err.(*awsCallError); ok {
			res.invocation.ErrorCode, res.invocation.ErrorMessage = callErr.Code, callErr.Message
		}
	case status >= 400:
		res.failed = true
		code, message := awsJSONError(header, reply)
		res.invocation.ErrorCode, res.invocation.ErrorMessage = code, message
	case header.Get("X-Amz-Function-Error") != "":
		res.failed = true
		var fnErr struct {
			ErrorType    string `json:"errorType"`
			ErrorMessage string `json:"errorMessage"`
		}
		_ = json.Unmarshal(reply, &fnErr)
		res.invocation.ErrorCode, res.invocation.ErrorMessage = fnErr.ErrorType, fnErr.ErrorMessage
	case synchronous && awsIsARNOf(a.uri, "lambda") && len(reply) > 0:
		_ = json.Unmarshal(reply, &res.reply)
		if res.reply.Error != "" {
			res.failed = true
			res.invocation.ErrorCode, res.invocation.ErrorMessage = res.reply.Error, res.reply.Message
		}
	}
	return res
}

// appconfigDetailType spells a payload Type as an event's detail-type:
// OnDeploymentComplete becomes "On Deployment Complete".
func appconfigDetailType(kind string) string {
	var b strings.Builder
	for i, c := range kind {
		if i > 0 && c >= 'A' && c <= 'Z' {
			b.WriteByte(' ')
		}
		b.WriteRune(c)
	}
	return b.String()
}

func appconfigNamed(id, name string) map[string]any { return map[string]any{"Id": id, "Name": name} }

// appconfigPreAction runs a PRE_* point's actions in turn, each on the
// content the previous one returned, and returns the final content, or the
// refusal of the first action that failed.
func appconfigPreAction(ctx context.Context, point string, actions []appconfigAction, content []byte, payload func(appconfigAction, []byte) map[string]any) ([]byte, []appconfigActionInvocation, *appconfigActionResult) {
	var invocations []appconfigActionInvocation
	for _, a := range actions {
		res := appconfigInvoke(ctx, a, point, payload(a, content))
		invocations = append(invocations, res.invocation)
		if res.failed {
			return nil, invocations, &res
		}
		if res.reply.Content != nil {
			decoded, err := base64.StdEncoding.DecodeString(*res.reply.Content)
			if err != nil {
				res.failed = true
				res.invocation.ErrorCode, res.invocation.ErrorMessage = "InvalidContent", "The extension returned Content that is not base64."
				return nil, invocations, &res
			}
			content = decoded
		}
	}
	return content, invocations, nil
}

// appconfigExtensionRefusal answers a PRE_* action's failure with the
// BadRequestException whose InvalidConfiguration detail carries the
// Lambda function's error.
func appconfigExtensionRefusal(w http.ResponseWriter, res *appconfigActionResult) {
	detail := appconfigInvalid{Type: "EXTENSION", Reason: res.invocation.ErrorMessage, Value: res.invocation.ErrorCode}
	appconfigErrorWith(w, "appconfig", http.StatusBadRequest, "BadRequestException",
		fmt.Sprintf("Extension %s action %s failed: %s", res.invocation.ExtensionIdentifier, res.invocation.ActionName, res.invocation.ErrorMessage),
		map[string]any{"Reason": "InvalidConfiguration", "Details": map[string]any{"InvalidConfiguration": []appconfigInvalid{detail}}})
}

func appconfigEventPayload(d appconfigDeployment, kind string, params map[string]string) map[string]any {
	app, _ := appconfigApps.Get(d.ApplicationID)
	env, _ := appconfigEnvs.Get(appconfigKey(d.ApplicationID, d.EnvironmentID))
	return map[string]any{"Parameters": params, "Type": kind,
		"Application": appconfigNamed(d.ApplicationID, app.Name), "Environment": appconfigNamed(d.EnvironmentID, env.Name),
		"ConfigurationProfile": appconfigNamed(d.ConfigurationProfileID, d.ConfigurationName),
		"DeploymentNumber":     d.DeploymentNumber, "Description": d.Description, "ConfigurationVersion": d.ConfigurationVersion}
}

// appconfigEventPoints maps the deployment events to the action points
// reached with them.
var appconfigEventPoints = map[string][]string{
	"DEPLOYMENT_STARTED":   {"ON_DEPLOYMENT_START"},
	"PERCENTAGE_UPDATED":   {"AT_DEPLOYMENT_TICK", "ON_DEPLOYMENT_STEP"},
	"BAKE_TIME_STARTED":    {"ON_DEPLOYMENT_BAKING"},
	"DEPLOYMENT_COMPLETED": {"ON_DEPLOYMENT_COMPLETE"},
	"ROLLBACK_COMPLETED":   {"ON_DEPLOYMENT_ROLLED_BACK"},
}

func appconfigInvokedIndex(d appconfigDeployment, eventType string, at time.Time) int {
	return slices.IndexFunc(d.Invoked, func(i appconfigInvoked) bool { return i.EventType == eventType && i.OccurredAt.Equal(at) })
}

var (
	appconfigWakeMu sync.Mutex
	appconfigWake   = map[string]chan struct{}{}
)

// appconfigPoke wakes a deployment's orchestration after a stop or rollback
// changed its course.
func appconfigPoke(key string) {
	appconfigWakeMu.Lock()
	defer appconfigWakeMu.Unlock()
	if ch, ok := appconfigWake[key]; ok {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// appconfigOrchestrate runs a deployment's extension actions as its events
// occur: at each event it runs the points reached with it, an AT_* action
// that fails or answers ROLL_BACK rolls the deployment back, and it sleeps
// until the strategy's next step, the bake time or a stop.
func appconfigOrchestrate(key string) {
	wake := make(chan struct{}, 1)
	appconfigWakeMu.Lock()
	if _, running := appconfigWake[key]; running {
		appconfigWakeMu.Unlock()
		return
	}
	appconfigWake[key] = wake
	appconfigWakeMu.Unlock()
	defer func() {
		appconfigWakeMu.Lock()
		delete(appconfigWake, key)
		appconfigWakeMu.Unlock()
	}()
	for {
		d, ok := appconfigDeploys.Get(key)
		if !ok {
			return
		}
		now := time.Now().UTC()
		st := appconfigProgress(d, now)
		events := slices.Clone(st.Events)
		slices.Reverse(events)
		rolledBack := false
		for _, e := range events {
			points, ok := appconfigEventPoints[e.EventType]
			if !ok || appconfigInvokedIndex(d, e.EventType, e.OccurredAt) >= 0 {
				continue
			}
			invocations, rollback := appconfigRunEvent(d, e, points, st)
			appconfigMu.Lock()
			d, _ = appconfigDeploys.Get(key)
			d.Invoked = append(d.Invoked, appconfigInvoked{EventType: e.EventType, OccurredAt: e.OccurredAt, Invocations: invocations})
			if rollback != "" && appconfigDeploymentActive(d, time.Now()) {
				d.StoppedAt, d.StopTrigger, d.StopDescription = time.Now().UTC(), "APPCONFIG", rollback
				rolledBack = true
			}
			appconfigDeploys.Put(key, d)
			appconfigMu.Unlock()
			if rolledBack {
				break
			}
		}
		if rolledBack {
			continue
		}
		next, pending := appconfigNextEvent(d, now)
		if !pending {
			return
		}
		timer := time.NewTimer(time.Until(next))
		select {
		case <-timer.C:
		case <-wake:
			timer.Stop()
		}
	}
}

func appconfigRunEvent(d appconfigDeployment, e appconfigEvent, points []string, st appconfigStatus) ([]appconfigActionInvocation, string) {
	var invocations []appconfigActionInvocation
	rollback := ""
	for _, point := range points {
		kind := appconfigActionPoints[point]
		for _, a := range appconfigActionsAt(d.Applied, point) {
			payload := appconfigEventPayload(d, kind, appconfigActionParameters(a, nil))
			if point == "AT_DEPLOYMENT_TICK" {
				payload["DeploymentState"] = st.State
				payload["PercentageComplete"] = fmt.Sprintf("%.1f", st.Percentage)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			res := appconfigInvoke(ctx, a, point, payload)
			cancel()
			invocations = append(invocations, res.invocation)
			if point == "AT_DEPLOYMENT_TICK" && rollback == "" {
				switch {
				case res.failed:
					rollback = fmt.Sprintf("Rollback initiated by extension %s: %s", a.extension.ID, res.invocation.ErrorMessage)
				case res.reply.Directive == "ROLL_BACK":
					rollback = res.reply.Description
					if rollback == "" {
						rollback = "Rollback initiated by extension " + a.extension.ID
					}
				}
			}
		}
	}
	return invocations, rollback
}

// appconfigNextEvent is when the deployment's next event that reaches an
// action point occurs, if one remains.
func appconfigNextEvent(d appconfigDeployment, now time.Time) (time.Time, bool) {
	st := appconfigProgress(d, now)
	switch st.State {
	case "COMPLETE", "ROLLED_BACK", "REVERTED":
		return time.Time{}, false
	}
	duration := time.Duration(d.DeploymentDurationInMinutes) * time.Minute
	for _, s := range appconfigSteps(d) {
		if at := d.StartedAt.Add(s.at); at.After(now) {
			return at, true
		}
	}
	if at := d.StartedAt.Add(duration); at.After(now) {
		return at, true
	}
	return d.StartedAt.Add(duration + time.Duration(d.FinalBakeTimeInMinutes)*time.Minute), true
}

// appconfigOrchestrated reports whether every event of a deployment that
// reaches an action point has run its actions and none remains to come.
func appconfigOrchestrated(d appconfigDeployment, now time.Time) bool {
	if appconfigDeploymentActive(d, now) {
		return false
	}
	for _, e := range appconfigProgress(d, now).Events {
		if _, ok := appconfigEventPoints[e.EventType]; ok && appconfigInvokedIndex(d, e.EventType, e.OccurredAt) < 0 {
			return false
		}
	}
	return true
}

// appconfigResumeDeployments restarts the orchestration of every deployment
// with extensions applied whose events have not all run.
func appconfigResumeDeployments() {
	now := time.Now().UTC()
	for _, kv := range appconfigDeploys.ListPrefix("") {
		if len(kv.Item.Applied) > 0 && !appconfigOrchestrated(kv.Item, now) {
			go appconfigOrchestrate(kv.ID)
		}
	}
}
