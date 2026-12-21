package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/gateway"
)

// The authorize stage of an execute-api request: the method's authorization
// type (AWS_IAM, a Lambda authorizer or an Amazon Cognito user pool), the
// API's resource policy, the method's API key requirement with its usage
// plan's throttles, the stage's and the account's throttles, and the request
// validator's checks, in that order.

func apigwAuthorize(ctx context.Context, r *http.Request, x *apigwExecution) error {
	if x.sourceVpce != "" {
		if err := apigwEndpointPolicy(r, x); err != nil {
			return err
		}
	}
	identityAllows := false
	switch x.method.AuthorizationType {
	case "AWS_IAM":
		allowed, err := apigwAuthorizeIAM(r, x)
		if err != nil {
			return err
		}
		identityAllows = allowed
	case "CUSTOM":
		if err := apigwAuthorizeLambda(ctx, x); err != nil {
			return err
		}
	case "COGNITO_USER_POOLS":
		if err := apigwAuthorizeCognito(x); err != nil {
			return err
		}
	}
	if err := apigwResourcePolicy(r, x, identityAllows); err != nil {
		return err
	}
	if err := apigwRequireAPIKey(x); err != nil {
		return err
	}
	if err := apigwThrottle(x, time.Now()); err != nil {
		return err
	}
	return apigwValidateRequest(x)
}

// apigwThrottle applies the stage's per-method throttle and then the
// account's, the order api-gateway-request-throttling gives after a usage
// plan's.
func apigwThrottle(x *apigwExecution, now time.Time) error {
	throttled := &gateway.Refusal{Kind: "THROTTLED", Status: http.StatusTooManyRequests, Message: "Too Many Requests"}
	if throttle := apigwStageThrottle(x.settings, x.resourcePath, x.method.HttpMethod); throttle != nil {
		apigwUsageMu.Lock()
		admitted := apigwTakeToken("stage/"+x.api.Id+"/"+x.stage+"/"+x.resourcePath+"/"+x.method.HttpMethod, throttle, now)
		apigwUsageMu.Unlock()
		if !admitted {
			return throttled
		}
	}
	if !apigwAccountAdmitAt(now) {
		return throttled
	}
	return nil
}

// apigwStageThrottle is the throttle a stage sets on a method: the method's
// own setting, else the stage's */* default. Each method keeps its own
// bucket either way.
func apigwStageThrottle(settings map[string]APIGWMethodSetting, resourcePath, httpMethod string) *APIGWThrottleSettings {
	throttle := func(m APIGWMethodSetting) *APIGWThrottleSettings {
		if m.ThrottlingRateLimit > 0 || m.ThrottlingBurstLimit > 0 {
			return &APIGWThrottleSettings{RateLimit: m.ThrottlingRateLimit, BurstLimit: m.ThrottlingBurstLimit}
		}
		return nil
	}
	want := strings.TrimPrefix(resourcePath, "/") + "/" + httpMethod
	for key, m := range settings {
		if apigwMethodSettingPath(key) == want {
			if t := throttle(m); t != nil {
				return t
			}
		}
	}
	return throttle(settings["*/*"])
}

// apigwMethodSettingPath reads a method setting's key as the method it names:
// the AWS CLI escapes the resource path's slashes as ~1 (~1pets/GET), the
// Terraform provider sends it without its leading slash (pets/GET).
func apigwMethodSettingPath(key string) string {
	return strings.TrimPrefix(strings.ReplaceAll(key, "~1", "/"), "/")
}

func apigwAccessDenied(message string) error {
	return &gateway.Refusal{Kind: "ACCESS_DENIED", Status: http.StatusForbidden, Message: message}
}

func apigwUnauthorized() error {
	return &gateway.Refusal{Kind: "UNAUTHORIZED", Status: http.StatusUnauthorized, Message: "Unauthorized"}
}

// apigwAuthorizeIAM verifies the request's Signature Version 4 signature
// and evaluates the caller's identity policies for execute-api:Invoke on
// the method. allowed false leaves the decision to the resource policy.
func apigwAuthorizeIAM(r *http.Request, x *apigwExecution) (allowed bool, err error) {
	if x.caller.accessKeyID == "" {
		return false, &gateway.Refusal{Kind: "MISSING_AUTHENTICATION_TOKEN", Status: http.StatusForbidden, Message: "Missing Authentication Token"}
	}
	result, sigErr := sigv4Verify(r, x.body)
	if sigErr != nil {
		switch sigErr.kind {
		case sigErrExpiredToken:
			return false, &gateway.Refusal{Kind: "EXPIRED_TOKEN", Status: http.StatusForbidden, Message: sigErr.message}
		default:
			return false, &gateway.Refusal{Kind: "INVALID_SIGNATURE", Status: http.StatusForbidden, Message: sigErr.message}
		}
	}
	if result == sigv4NoCredential {
		return false, &gateway.Refusal{Kind: "MISSING_AUTHENTICATION_TOKEN", Status: http.StatusForbidden, Message: "Missing Authentication Token"}
	}
	x.caller.verified = true
	caller := lambdaURLCallerFor(x.caller.accessKeyID)
	x.identity = map[string]any{
		"accessKey": caller.AccessKey,
		"accountId": caller.AccountID,
		"caller":    caller.CallerID,
		"user":      caller.UserID,
		"userArn":   caller.UserArn,
	}
	denial, allowed, registered := iamAuthorizeDenial(r, "execute-api:Invoke", x.methodARN(), nil)
	if !registered {
		return false, &gateway.Refusal{Kind: "INVALID_SIGNATURE", Status: http.StatusForbidden, Message: "The security token included in the request is invalid."}
	}
	if denial.Explicit {
		return false, apigwAccessDenied(fmt.Sprintf("User: %s is not authorized to perform: execute-api:Invoke on resource: %s with an explicit deny", caller.UserArn, x.methodARN()))
	}
	return allowed, nil
}

// apigwResourcePolicy evaluates the API's resource policy for the caller: an
// explicit deny refuses any caller; otherwise an AWS_IAM caller needs an
// allow from its identity policies or the resource policy, and any other
// caller needs the resource policy's allow when the API has one.
func apigwResourcePolicy(r *http.Request, x *apigwExecution, identityAllows bool) error {
	principal := "anonymous"
	if arn, ok := x.identity["userArn"].(string); ok && arn != "" {
		principal = arn
	}
	// A stage holds the policy its deployment froze: a policy change takes
	// effect at the next deployment.
	policy := x.deployed.Api.Policy
	if strings.TrimSpace(policy) == "" {
		if apigwPrivate(x.api) || x.method.AuthorizationType == "AWS_IAM" && !identityAllows {
			return apigwAccessDenied(fmt.Sprintf("User: %s is not authorized to perform: execute-api:Invoke on resource: %s", principal, x.methodARN()))
		}
		return nil
	}
	doc, err := parseIAMPolicy(apigwExpandPolicy(policy, x.api.Id))
	if err != nil {
		return apigwAccessDenied(fmt.Sprintf("User: %s is not authorized to perform: execute-api:Invoke on resource: %s", principal, x.methodARN()))
	}
	ctx := apigwConditionContext(r, x, principal)
	decision, _ := iamEvalDecisionForPrincipal([]iamPolicyDoc{doc}, "execute-api:Invoke", x.methodARN(), principal, ctx)
	switch {
	case decision == "explicitDeny":
		return apigwAccessDenied(fmt.Sprintf("User: %s is not authorized to perform: execute-api:Invoke on resource: %s with an explicit deny in a resource-based policy", principal, x.methodARN()))
	case decision == "allowed", identityAllows:
		return nil
	}
	return apigwAccessDenied(fmt.Sprintf("User: %s is not authorized to perform: execute-api:Invoke on resource: %s", principal, x.methodARN()))
}

// apigwExpandPolicy writes out the execute-api:/ shorthand a resource policy
// may name its API's methods by.
func apigwExpandPolicy(policy, apiID string) string {
	return strings.ReplaceAll(policy, `"execute-api:/`, `"`+awsRegionalARN("execute-api", apiID+"/"))
}

func apigwAuthorizerByID(x *apigwExecution, id string) (APIGWAuthorizer, bool) {
	for _, a := range x.deployed.Authorizers {
		if a.Id == id {
			return a, true
		}
	}
	return APIGWAuthorizer{}, false
}

// apigwAuthorizerResult is what a Lambda authorizer answered for one
// identity, which API Gateway caches for the authorizer's TTL.
type apigwAuthorizerResult struct {
	PrincipalID        string
	Policy             string
	Context            map[string]string
	UsageIdentifierKey string
	expires            time.Time
}

var (
	apigwAuthorizerCacheMu sync.Mutex
	apigwAuthorizerCache   = map[string]apigwAuthorizerResult{}
)

// apigwDefaultAuthorizerTTL is the result TTL of an authorizer that names
// none, five minutes.
const apigwDefaultAuthorizerTTL = 300

func apigwAuthorizerTTL(a APIGWAuthorizer) time.Duration {
	if a.AuthorizerResultTtlInSeconds == nil {
		return apigwDefaultAuthorizerTTL * time.Second
	}
	return time.Duration(*a.AuthorizerResultTtlInSeconds) * time.Second
}

// apigwAuthorizeLambda runs the method's Lambda authorizer, or reuses its
// cached answer for the same identity, and evaluates the policy it
// returned for the method.
func apigwAuthorizeLambda(ctx context.Context, x *apigwExecution) error {
	a, ok := apigwAuthorizerByID(x, x.method.AuthorizerId)
	if !ok {
		return &gateway.Refusal{Kind: "AUTHORIZER_CONFIGURATION_ERROR", Status: http.StatusInternalServerError}
	}
	identity, ok := apigwAuthorizerIdentity(x, a)
	if !ok {
		return apigwUnauthorized()
	}
	ttl := apigwAuthorizerTTL(a)
	cacheKey := x.api.Id + "/" + x.stage + "/" + a.Id + "/" + strings.Join(identity, "\x00")
	var result apigwAuthorizerResult
	cached := false
	if ttl > 0 && len(identity) > 0 {
		apigwAuthorizerCacheMu.Lock()
		result, cached = apigwAuthorizerCache[cacheKey]
		apigwAuthorizerCacheMu.Unlock()
		cached = cached && time.Now().Before(result.expires)
	}
	if cached {
		x.logf("Using cached authorizer result for %s", a.Name)
	} else {
		var err error
		if result, err = apigwInvokeLambdaAuthorizer(ctx, x, a); err != nil {
			return err
		}
		if ttl > 0 && len(identity) > 0 {
			result.expires = time.Now().Add(ttl)
			apigwAuthorizerCacheMu.Lock()
			apigwAuthorizerCache[cacheKey] = result
			apigwAuthorizerCacheMu.Unlock()
		}
	}
	x.authorizer = map[string]any{"principalId": result.PrincipalID}
	for k, v := range result.Context {
		x.authorizer[k] = v
	}
	x.usageIdentifierKey = result.UsageIdentifierKey
	switch apigwPolicyDecision(result.Policy, x.methodARN()) {
	case "allowed":
		return nil
	case "explicitDeny":
		return apigwAccessDenied("User is not authorized to access this resource with an explicit deny in an identity-based policy")
	}
	return apigwAccessDenied("User is not authorized to access this resource")
}

func apigwPolicyDecision(policy, methodARN string) string {
	doc, err := parseIAMPolicy(policy)
	if err != nil {
		return "implicitDeny"
	}
	decision, _ := iamEvalDecision([]iamPolicyDoc{doc}, "execute-api:Invoke", methodARN, map[string][]string{})
	return decision
}

// apigwAuthorizerIdentity reads the identity sources of an authorizer. A
// TOKEN authorizer reads one header and checks it against the identity
// validation expression; a REQUEST authorizer reads every source it names.
// false means a source is missing or the token does not match, which API
// Gateway answers with 401 without calling the function.
func apigwAuthorizerIdentity(x *apigwExecution, a APIGWAuthorizer) ([]string, bool) {
	var values []string
	for _, source := range strings.Split(a.IdentitySource, ",") {
		source = strings.TrimSpace(source)
		if source == "" {
			continue
		}
		value, ok := apigwIdentityValue(x, source)
		if !ok || value == "" {
			return nil, false
		}
		values = append(values, value)
	}
	if a.Type == "TOKEN" {
		if len(values) != 1 {
			return nil, false
		}
		if a.IdentityValidationExpression != "" {
			re, err := regexp.Compile("^(?:" + a.IdentityValidationExpression + ")$")
			if err != nil || !re.MatchString(values[0]) {
				return nil, false
			}
		}
	}
	return values, true
}

func apigwIdentityValue(x *apigwExecution, source string) (string, bool) {
	switch {
	case strings.HasPrefix(source, "stageVariables."):
		v, ok := x.stageVars[strings.TrimPrefix(source, "stageVariables.")]
		return v, ok
	case strings.HasPrefix(source, "context."):
		return apigwContextValue(x, strings.TrimPrefix(source, "context."))
	}
	return apigwMethodRequestValue(x, source)
}

// apigwAuthorizerEvent is the input a Lambda authorizer receives: the token
// and method ARN for a TOKEN authorizer, the request's parameters and
// context for a REQUEST one.
func apigwAuthorizerEvent(x *apigwExecution, a APIGWAuthorizer) map[string]any {
	if a.Type == "TOKEN" {
		token, _ := apigwIdentityValue(x, strings.TrimSpace(a.IdentitySource))
		return map[string]any{"type": "TOKEN", "authorizationToken": token, "methodArn": x.methodARN()}
	}
	event := apigwProxyEvent(x)
	event["type"] = "REQUEST"
	event["methodArn"] = x.methodARN()
	delete(event, "body")
	delete(event, "isBase64Encoded")
	return event
}

func apigwInvokeLambdaAuthorizer(ctx context.Context, x *apigwExecution, a APIGWAuthorizer) (apigwAuthorizerResult, error) {
	configError := &gateway.Refusal{Kind: "AUTHORIZER_CONFIGURATION_ERROR", Status: http.StatusInternalServerError}
	target, err := apigwParseServiceURI(a.AuthorizerUri)
	if err != nil || target.service != "lambda" || target.action != "" {
		x.logf("Execution failed due to configuration error: Invalid authorizer URI %s", a.AuthorizerUri)
		return apigwAuthorizerResult{}, configError
	}
	actor := awsActor{Service: "apigateway.amazonaws.com", Source: awsRegionalARN("execute-api", x.api.Id+"/authorizers/"+a.Id), Role: a.AuthorizerCredentials}
	payload, _ := json.Marshal(apigwAuthorizerEvent(x, a))
	x.logf("Starting authorizer: %s for request: %s", a.Id, x.requestID)
	began := time.Now()
	status, header, body, err := awsCall(ctx, actor, "lambda", http.MethodPost, target.path, http.Header{"Content-Type": {"application/json"}}, payload)
	x.logf("Authorizer latency: %d ms", time.Since(began).Milliseconds())
	if err != nil || status >= 400 {
		x.logf("Execution failed due to configuration error: Authorizer error: %s", apigwCallFailure(status, body, err))
		return apigwAuthorizerResult{}, configError
	}
	if header.Get("X-Amz-Function-Error") != "" {
		var fnErr struct {
			ErrorMessage string `json:"errorMessage"`
		}
		_ = json.Unmarshal(body, &fnErr)
		if fnErr.ErrorMessage == "Unauthorized" {
			x.logf("Unauthorized request: %s", x.requestID)
			return apigwAuthorizerResult{}, apigwUnauthorized()
		}
		x.logf("Execution failed due to configuration error: Authorizer error: %s", body)
		return apigwAuthorizerResult{}, configError
	}
	var out struct {
		PrincipalID        any             `json:"principalId"`
		PolicyDocument     json.RawMessage `json:"policyDocument"`
		Context            map[string]any  `json:"context"`
		UsageIdentifierKey string          `json:"usageIdentifierKey"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.PrincipalID == nil || len(out.PolicyDocument) == 0 || string(out.PolicyDocument) == "null" {
		x.logf("Execution failed due to configuration error: Invalid JSON in response: %s", body)
		return apigwAuthorizerResult{}, configError
	}
	result := apigwAuthorizerResult{PrincipalID: fmt.Sprint(out.PrincipalID), Policy: string(out.PolicyDocument), UsageIdentifierKey: out.UsageIdentifierKey, Context: map[string]string{}}
	for k, v := range out.Context {
		switch v.(type) {
		case map[string]any, []any:
			x.logf("Execution failed due to configuration error: Invalid context value for key %s", k)
			return apigwAuthorizerResult{}, configError
		case nil:
			result.Context[k] = "null"
		default:
			result.Context[k] = fmt.Sprint(v)
		}
	}
	x.logf("Authorizer result: principalId %s", result.PrincipalID)
	return result, nil
}

func apigwCallFailure(status int, body []byte, err error) string {
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("status %d: %s", status, body)
}

// apigwAuthorizeCognito verifies an Amazon Cognito user pool token against
// the pools the authorizer names. A method with authorization scopes needs
// an access token granting one of them; one without needs an ID token.
func apigwAuthorizeCognito(x *apigwExecution) error {
	a, ok := apigwAuthorizerByID(x, x.method.AuthorizerId)
	if !ok {
		return &gateway.Refusal{Kind: "AUTHORIZER_CONFIGURATION_ERROR", Status: http.StatusInternalServerError}
	}
	source := strings.TrimSpace(a.IdentitySource)
	if source == "" {
		source = "method.request.header.Authorization"
	}
	token, ok := apigwIdentityValue(x, source)
	if !ok || token == "" {
		return apigwUnauthorized()
	}
	unverified, err := cognitoUnverifiedClaims(token)
	if err != nil {
		return apigwUnauthorized()
	}
	iss, _ := unverified["iss"].(string)
	var pool CognitoUserPool
	found := false
	for _, arn := range a.ProviderARNs {
		if p, ok := cognitoPools.Get(arn[strings.LastIndex(arn, "/")+1:]); ok && p.Arn == arn && cognitoIssuer(p.Id) == iss {
			pool, found = p, true
			break
		}
	}
	if !found {
		return apigwUnauthorized()
	}
	claims, err := cognitoVerify(pool, token)
	if err != nil {
		return apigwUnauthorized()
	}
	use, _ := claims["token_use"].(string)
	if len(x.method.AuthorizationScopes) > 0 {
		granted, _ := claims["scope"].(string)
		if use != "access" || !apigwGrantsAScope(strings.Fields(granted), x.method.AuthorizationScopes) {
			return apigwUnauthorized()
		}
	} else if use != "id" {
		return apigwUnauthorized()
	}
	stringified := map[string]any{}
	for k, v := range claims {
		switch t := v.(type) {
		case string:
			stringified[k] = t
		case float64:
			stringified[k] = strconv.FormatFloat(t, 'f', -1, 64)
		default:
			b, _ := json.Marshal(v)
			stringified[k] = string(b)
		}
	}
	x.authorizer = map[string]any{"claims": stringified}
	return nil
}

func apigwGrantsAScope(granted, wanted []string) bool {
	for _, w := range wanted {
		for _, g := range granted {
			if g == w {
				return true
			}
		}
	}
	return false
}

// apigwRequireAPIKey checks the API key of a method that requires one: an
// enabled key, from the x-api-key header or the Lambda authorizer's usage
// identifier key, in a usage plan that covers the API's stage.
func apigwRequireAPIKey(x *apigwExecution) error {
	if !x.method.ApiKeyRequired || x.testInvoke {
		return nil
	}
	forbidden := &gateway.Refusal{Kind: "INVALID_API_KEY", Status: http.StatusForbidden, Message: "Forbidden"}
	value := x.header.Get("x-api-key")
	if x.api.ApiKeySource == "AUTHORIZER" {
		value = x.usageIdentifierKey
	}
	if value == "" {
		return forbidden
	}
	key, ok := apigwKeysByValue.Lookup(apigwApiKeys, value, func(k APIGWApiKey) []string { return []string{k.Value} })
	if !ok || !key.Enabled {
		return forbidden
	}
	stageKey := x.api.Id + "/" + x.stage
	for _, up := range apigwPlansByStage.LookupAll(apigwUsagePlans, stageKey, apigwPlanStages) {
		if _, ok := apigwUsagePlanKeys.Get(up.Id + "/" + key.Id); !ok {
			continue
		}
		for _, stage := range up.ApiStages {
			if stage.ApiId+"/"+stage.Stage == stageKey {
				x.apiKey = &key
				return apigwMeter(x, up, stage, key.Id)
			}
		}
	}
	return forbidden
}

var (
	apigwKeysByValue  sim.GenerationIndex[APIGWApiKey]
	apigwPlansByStage sim.GenerationIndex[APIGWUsagePlan]
	apigwUsageMu      sync.Mutex
)

func apigwPlanStages(up APIGWUsagePlan) []string {
	keys := make([]string, 0, len(up.ApiStages))
	for _, stage := range up.ApiStages {
		keys = append(keys, stage.ApiId+"/"+stage.Stage)
	}
	return keys
}

// apigwMeter admits a request against the usage plan's quota and its plan
// and method throttles, and counts it toward the key's usage.
func apigwMeter(x *apigwExecution, up APIGWUsagePlan, stage APIGWApiStage, keyID string) error {
	if refusal := apigwMeterKey(up, stage, keyID, x.resourcePath+"/"+x.httpMethod); refusal != nil {
		return refusal
	}
	return nil
}

// apigwMeterKey admits a request of a key against the usage plan's quota,
// its plan throttle and the stage's throttle of the method, if it names
// one, and counts the request toward the key's usage.
func apigwMeterKey(up APIGWUsagePlan, stage APIGWApiStage, keyID, method string) *gateway.Refusal {
	apigwUsageMu.Lock()
	defer apigwUsageMu.Unlock()
	now := time.Now()
	today := now.UTC().Truncate(24 * time.Hour)
	planKey := up.Id + "/" + keyID
	if up.Quota != nil && apigwQuotaRemaining(up, keyID, today) <= 0 {
		return &gateway.Refusal{Kind: "QUOTA_EXCEEDED", Status: http.StatusTooManyRequests, Message: "Limit Exceeded"}
	}
	methodThrottle, hasMethod := stage.Throttle[method]
	if !apigwTakeToken(planKey, up.Throttle, now) || (hasMethod && !apigwTakeToken(planKey+"/"+method, &methodThrottle, now)) {
		return &gateway.Refusal{Kind: "THROTTLED", Status: http.StatusTooManyRequests, Message: "Too Many Requests"}
	}
	countKey := planKey + "/" + today.Format(apigwUsageDay)
	count, _ := apigwUsageCounts.Get(countKey)
	count.Used++
	apigwUsageCounts.Put(countKey, count)
	return nil
}

// apigwAccountBurstRegions are the Regions whose account throttle bursts to
// 1,250 requests rather than 5,000, per gr-quotas-apigateway; the burst has
// no quota code and cannot be raised.
var apigwAccountBurstRegions = map[string]bool{
	"af-south-1": true, "ap-east-2": true, "ap-south-2": true, "ap-southeast-3": true, "ap-southeast-4": true,
	"ap-southeast-5": true, "ap-southeast-6": true, "ap-southeast-7": true, "ca-west-1": true,
	"eu-central-2": true, "eu-south-1": true, "eu-south-2": true, "il-central-1": true, "mx-central-1": true,
}

// apigwAccountAdmit spends a token of the account's throttle in the
// Region, which every REST and HTTP API of the account shares: its rate is
// the Throttle rate quota, L-8A5B8E43.
func apigwAccountAdmit() bool {
	return apigwAccountAdmitAt(time.Now())
}

func apigwAccountAdmitAt(now time.Time) bool {
	region := awsRegion()
	burst := 5000
	if apigwAccountBurstRegions[region] {
		burst = 1250
	}
	throttle := APIGWThrottleSettings{BurstLimit: burst, RateLimit: float64(sqRegionQuotaLimit(region, "apigateway", "L-8A5B8E43"))}
	apigwUsageMu.Lock()
	defer apigwUsageMu.Unlock()
	return apigwTakeToken("account/"+awsAccountID()+"/"+region, &throttle, now)
}

// apigwBucket is a token bucket: it holds up to the burst limit and refills
// at the rate limit, one token a request.
type apigwBucket struct {
	tokens float64
	at     time.Time
}

var apigwBuckets = map[string]*apigwBucket{}

// apigwTakeToken spends a token from the bucket the throttle settings
// describe; a change of settings starts a full bucket.
func apigwTakeToken(id string, throttle *APIGWThrottleSettings, now time.Time) bool {
	if throttle == nil || (throttle.RateLimit == 0 && throttle.BurstLimit == 0) {
		return true
	}
	burst := float64(throttle.BurstLimit)
	key := fmt.Sprintf("%s|%g|%d", id, throttle.RateLimit, throttle.BurstLimit)
	b, ok := apigwBuckets[key]
	if !ok {
		b = &apigwBucket{tokens: burst, at: now}
		apigwBuckets[key] = b
	}
	b.tokens = min(burst, b.tokens+now.Sub(b.at).Seconds()*throttle.RateLimit)
	b.at = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// apigwValidateRequest applies the method's request validator: its
// required request parameters, then its body against the request model.
func apigwValidateRequest(x *apigwExecution) error {
	if x.method.RequestValidatorId == "" {
		return nil
	}
	var validator APIGWRequestValidator
	for _, v := range x.deployed.Validators {
		if v.Id == x.method.RequestValidatorId {
			validator = v
		}
	}
	if validator.ValidateRequestParameters {
		if err := apigwValidateParameters(x); err != nil {
			return err
		}
	}
	if validator.ValidateRequestBody {
		return apigwValidateBody(x)
	}
	return nil
}

// apigwValidateParameters refuses a request missing a required request
// parameter, or sending it blank.
func apigwValidateParameters(x *apigwExecution) error {
	var missing []string
	for _, param := range apigwSortedKeys(x.method.RequestParameters) {
		if !x.method.RequestParameters[param] {
			continue
		}
		if value, ok := apigwMethodRequestValue(x, param); !ok || value == "" {
			missing = append(missing, param[strings.LastIndex(param, ".")+1:])
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return &gateway.Refusal{Kind: "BAD_REQUEST_PARAMETERS", Status: http.StatusBadRequest,
			Message: "Missing required request parameters: [" + strings.Join(missing, ", ") + "]"}
	}
	return nil
}

// apigwServiceTarget is an AWS integration or authorizer URI,
// arn:aws:apigateway:<region>:<service>:path/<path> or
// arn:aws:apigateway:<region>:<service>:action/<action>&<params>.
type apigwServiceTarget struct {
	service string
	path    string // the service API's path, with a leading slash
	action  string
	params  url.Values
}

func apigwParseServiceURI(uri string) (apigwServiceTarget, error) {
	parts := strings.SplitN(uri, ":", 6)
	if len(parts) != 6 || parts[0] != "arn" || parts[2] != "apigateway" {
		return apigwServiceTarget{}, fmt.Errorf("%q is not an API Gateway service URI", uri)
	}
	service := parts[4]
	if i := strings.LastIndex(service, "."); i >= 0 {
		service = service[i+1:]
	}
	kind, rest, ok := strings.Cut(parts[5], "/")
	if !ok {
		return apigwServiceTarget{}, fmt.Errorf("%q names neither a path nor an action", uri)
	}
	switch kind {
	case "path":
		return apigwServiceTarget{service: service, path: "/" + rest}, nil
	case "action":
		action, query, _ := strings.Cut(rest, "&")
		params, err := url.ParseQuery(query)
		if err != nil {
			return apigwServiceTarget{}, err
		}
		return apigwServiceTarget{service: service, action: action, params: params}, nil
	}
	return apigwServiceTarget{}, fmt.Errorf("%q names neither a path nor an action", uri)
}
