package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/gateway"
	"github.com/e6qu/sockerless-cloud/sim/oidcfed"
)

// The authorize stage of an HTTP API request: the route's authorization
// type — a JWT authorizer, a Lambda authorizer or IAM — decides whether the
// request reaches the integration.

func apigwv2Unauthorized(header http.Header) error {
	return &gateway.Refusal{Status: http.StatusUnauthorized, Message: "Unauthorized", Header: header}
}

func apigwv2Forbidden() error {
	return apigwv2Refusal(http.StatusForbidden, "Forbidden")
}

func apigwv2Authorize(ctx context.Context, r *http.Request, x *apigwv2Execution) error {
	switch x.route.AuthorizationType {
	case "JWT":
		return apigwv2AuthorizeJWT(ctx, x)
	case "CUSTOM":
		return apigwv2AuthorizeLambda(ctx, x)
	case "AWS_IAM":
		return apigwv2AuthorizeIAM(r, x)
	}
	return nil
}

// apigwv2ValidateAuthorizer checks an HTTP API authorizer: a JWT authorizer
// needs an issuer and one header or query string identity source; a Lambda
// authorizer needs a function URI and a payload format, simple responses
// only with 2.0, and an identity source when it caches.
func apigwv2ValidateAuthorizer(api APIGWv2Api, a APIGWv2Authorizer) string {
	if api.ProtocolType != "HTTP" {
		return ""
	}
	if a.AuthorizerResultTtlInSeconds < 0 || a.AuthorizerResultTtlInSeconds > 3600 {
		return "AuthorizerResultTtlInSeconds must be between 0 and 3600"
	}
	switch a.AuthorizerType {
	case "JWT":
		if a.JwtConfiguration == nil || a.JwtConfiguration.Issuer == "" {
			return "JwtConfiguration.Issuer is required for a JWT authorizer"
		}
		if len(a.IdentitySource) != 1 || !strings.HasPrefix(a.IdentitySource[0], "$request.header.") && !strings.HasPrefix(a.IdentitySource[0], "$request.querystring.") {
			return "A JWT authorizer takes one identity source, a $request.header or $request.querystring selection expression"
		}
	case "REQUEST":
		if _, err := apigwv2LambdaPath(a.AuthorizerUri); err != nil {
			return fmt.Sprintf("Invalid authorizer URI %s", a.AuthorizerUri)
		}
		switch a.AuthorizerPayloadFormatVersion {
		case "1.0", "2.0":
		default:
			return "AuthorizerPayloadFormatVersion must be 1.0 or 2.0"
		}
		if a.EnableSimpleResponses && a.AuthorizerPayloadFormatVersion != "2.0" {
			return "Simple responses are supported only for authorizer payload format version 2.0"
		}
		if a.AuthorizerResultTtlInSeconds > 0 && len(a.IdentitySource) == 0 {
			return "An authorizer that caches its results needs at least one identity source"
		}
		for _, source := range a.IdentitySource {
			if !apigwv2IsSelection(source) || strings.HasPrefix(source, "$response.") {
				return fmt.Sprintf("Invalid identity source %s", source)
			}
		}
	default:
		return fmt.Sprintf("Invalid authorizer type %s for an HTTP API", a.AuthorizerType)
	}
	return ""
}

var apigwv2JWTVerifiers = oidcfed.New()

// apigwv2InvalidToken is the 401 a JWT authorizer answers a token it
// rejects with, saying why in the www-authenticate header.
func apigwv2InvalidToken(description string) error {
	return apigwv2Unauthorized(http.Header{"Www-Authenticate": {
		fmt.Sprintf(`Bearer scope="" error="invalid_token" error_description=%q`, description),
	}})
}

// apigwv2AuthorizeJWT validates the route's JSON Web Token: an RSA
// signature from the issuer's key set, the issuer, an audience (aud, or
// client_id when aud is absent) the authorizer lists, a token that has not
// expired and is valid already, and one of the route's scopes.
func apigwv2AuthorizeJWT(ctx context.Context, x *apigwv2Execution) error {
	a, ok := x.deployed.Authorizers[x.route.AuthorizerId]
	if !ok || a.JwtConfiguration == nil {
		return apigwv2InternalError(errors.New("the route's authorizer does not exist"))
	}
	token, ok := apigwv2Select(x, a.IdentitySource[0], nil)
	if !ok || token == "" {
		return apigwv2Unauthorized(nil)
	}
	if len(token) > 7 && strings.EqualFold(token[:7], "bearer ") {
		token = strings.TrimSpace(token[7:])
	}
	claims, alg, err := apigwv2UnverifiedJWT(token)
	if err != nil {
		return apigwv2InvalidToken("the token is malformed")
	}
	if !strings.HasPrefix(alg, "RS") {
		return apigwv2InvalidToken(fmt.Sprintf("signing method %s is invalid", alg))
	}
	issuer := a.JwtConfiguration.Issuer
	if iss, _ := claims["iss"].(string); strings.TrimSuffix(iss, "/") != strings.TrimSuffix(issuer, "/") {
		return apigwv2InvalidToken("the token does not have a valid issuer")
	}
	now := float64(time.Now().Unix())
	if exp, ok := claims["exp"].(float64); !ok || now >= exp {
		return apigwv2InvalidToken("the token has expired")
	}
	if nbf, ok := claims["nbf"].(float64); ok && now < nbf {
		return apigwv2InvalidToken("the token is not valid yet")
	}
	if iat, ok := claims["iat"].(float64); ok && now < iat {
		return apigwv2InvalidToken("the token was issued in the future")
	}
	audiences := apigwv2ClaimList(claims["aud"])
	if _, hasAud := claims["aud"]; !hasAud {
		audiences = apigwv2ClaimList(claims["client_id"])
	}
	if !oidcfed.AudienceIntersects(audiences, a.JwtConfiguration.Audience) {
		return apigwv2InvalidToken("the token does not have a valid audience")
	}
	if err := apigwv2VerifySignature(ctx, issuer, token); err != nil {
		x.authorizerError = err.Error()
		return apigwv2InvalidToken("the token has an invalid signature")
	}
	scopes := strings.Fields(apigwv2ClaimString(claims["scope"]))
	if _, ok := claims["scope"]; !ok {
		scopes = apigwv2ClaimList(claims["scp"])
		if s, ok := claims["scp"].(string); ok {
			scopes = strings.Fields(s)
		}
	}
	if len(x.route.AuthorizationScopes) > 0 && !apigwGrantsAScope(scopes, x.route.AuthorizationScopes) {
		return apigwv2Refusal(http.StatusForbidden, "Forbidden")
	}
	x.jwtClaims, x.jwtScopes = claims, scopes
	return nil
}

func apigwv2ClaimList(v any) []string {
	switch t := v.(type) {
	case string:
		return []string{t}
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// apigwv2UnverifiedJWT reads a token's claims and signing algorithm.
func apigwv2UnverifiedJWT(token string) (map[string]any, string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, "", errors.New("not a JWT")
	}
	var header struct {
		Alg string `json:"alg"`
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || json.Unmarshal(raw, &header) != nil {
		return nil, "", errors.New("unreadable header")
	}
	raw, err = base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, "", err
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, "", err
	}
	return claims, header.Alg, nil
}

// apigwv2VerifySignature checks a token's signature against its issuer's
// keys: an Amazon Cognito user pool of this account holds them itself; any
// other issuer publishes them through OpenID Connect discovery.
func apigwv2VerifySignature(ctx context.Context, issuer, token string) error {
	prefix := "https://" + cognitoIssuerHost() + "/"
	if poolID, ok := strings.CutPrefix(strings.TrimSuffix(issuer, "/"), prefix); ok {
		pool, ok := cognitoPools.Get(poolID)
		if !ok {
			return fmt.Errorf("user pool %s does not exist", poolID)
		}
		_, err := cognitoVerify(pool, token)
		return err
	}
	verifier, err := apigwv2JWTVerifiers.Verifier(ctx, strings.TrimSuffix(issuer, "/"))
	if err != nil {
		return fmt.Errorf("the issuer's keys could not be fetched: %w", err)
	}
	_, err = verifier.Verify(ctx, token)
	return err
}

type apigwv2AuthorizerResult struct {
	authorized         bool
	principalID        string
	context            map[string]any
	usageIdentifierKey string
	expires            time.Time
}

var (
	apigwv2AuthorizerCacheMu sync.Mutex
	apigwv2AuthorizerCache   = map[string]apigwv2AuthorizerResult{}
)

// apigwv2AuthorizeLambda runs the route's Lambda authorizer, or reuses its
// cached answer for the same identity sources. A missing identity source is
// 401 without calling the function.
func apigwv2AuthorizeLambda(ctx context.Context, x *apigwv2Execution) error {
	a, ok := x.deployed.Authorizers[x.route.AuthorizerId]
	if !ok {
		return apigwv2InternalError(errors.New("the route's authorizer does not exist"))
	}
	identity := make([]string, 0, len(a.IdentitySource))
	for _, source := range a.IdentitySource {
		v, ok := apigwv2Select(x, source, nil)
		if !ok || v == "" {
			return apigwv2Unauthorized(nil)
		}
		identity = append(identity, v)
	}
	ttl := time.Duration(a.AuthorizerResultTtlInSeconds) * time.Second
	cacheKey := x.apiID() + "/" + a.AuthorizerId + "/" + strings.Join(identity, "\x00")
	var result apigwv2AuthorizerResult
	cached := false
	if ttl > 0 {
		apigwv2AuthorizerCacheMu.Lock()
		result, cached = apigwv2AuthorizerCache[cacheKey]
		apigwv2AuthorizerCacheMu.Unlock()
		cached = cached && time.Now().Before(result.expires)
	}
	if !cached {
		var err error
		if result, err = apigwv2InvokeAuthorizer(ctx, x, a, identity); err != nil {
			return err
		}
		if ttl > 0 {
			result.expires = time.Now().Add(ttl)
			apigwv2AuthorizerCacheMu.Lock()
			apigwv2AuthorizerCache[cacheKey] = result
			apigwv2AuthorizerCacheMu.Unlock()
		}
	}
	if !result.authorized {
		return apigwv2Forbidden()
	}
	x.principalID, x.lambdaContext = result.principalID, result.context
	if x.lambdaContext == nil {
		x.lambdaContext = map[string]any{}
	}
	return nil
}

// apigwv2ResetAuthorizerCache drops a stage's cached authorizer answers.
func apigwv2ResetAuthorizerCache(apiID string) {
	apigwv2AuthorizerCacheMu.Lock()
	defer apigwv2AuthorizerCacheMu.Unlock()
	for key := range apigwv2AuthorizerCache {
		if strings.HasPrefix(key, apiID+"/") {
			delete(apigwv2AuthorizerCache, key)
		}
	}
}

func apigwv2AuthorizerEvent(x *apigwv2Execution, a APIGWv2Authorizer, identity []string) map[string]any {
	if a.AuthorizerPayloadFormatVersion == "2.0" {
		event := apigwv2EventV2(x)
		delete(event, "body")
		delete(event, "isBase64Encoded")
		event["type"] = "REQUEST"
		event["routeArn"] = x.routeARN()
		event["identitySource"] = identity
		return event
	}
	event := apigwv2EventV1(x)
	delete(event, "body")
	delete(event, "isBase64Encoded")
	joined := strings.Join(identity, ",")
	event["type"] = "REQUEST"
	event["methodArn"] = x.routeARN()
	event["identitySource"] = joined
	event["authorizationToken"] = joined
	return event
}

// apigwv2InvokeAuthorizer calls the authorizer's function and reads its
// answer: {"isAuthorized": ...} for simple responses, an IAM policy
// otherwise. A function that cannot be called or answers in any other
// shape is a 500; one that fails with "Unauthorized" is a 401.
func apigwv2InvokeAuthorizer(ctx context.Context, x *apigwv2Execution, a APIGWv2Authorizer, identity []string) (apigwv2AuthorizerResult, error) {
	path, err := apigwv2LambdaPath(a.AuthorizerUri)
	if err != nil {
		return apigwv2AuthorizerResult{}, apigwv2InternalError(err)
	}
	actor := awsActor{Service: "apigateway.amazonaws.com", Source: awsRegionalARN("execute-api", x.apiID()+"/authorizers/"+a.AuthorizerId), Role: a.AuthorizerCredentialsArn}
	payload, err := json.Marshal(apigwv2AuthorizerEvent(x, a, identity))
	if err != nil {
		return apigwv2AuthorizerResult{}, apigwv2InternalError(err)
	}
	x.logf("Invoking authorizer %s", a.AuthorizerId)
	status, header, body, err := awsCall(ctx, actor, "lambda", http.MethodPost, path, http.Header{"Content-Type": {"application/json"}}, payload)
	if err != nil || status >= 400 {
		x.authorizerError = apigwCallFailure(status, body, err)
		return apigwv2AuthorizerResult{}, apigwv2InternalError(errors.New(x.authorizerError))
	}
	if header.Get("X-Amz-Function-Error") != "" {
		var fnErr struct {
			ErrorMessage string `json:"errorMessage"`
		}
		_ = json.Unmarshal(body, &fnErr)
		if fnErr.ErrorMessage == "Unauthorized" {
			return apigwv2AuthorizerResult{}, apigwv2Unauthorized(nil)
		}
		x.authorizerError = string(body)
		return apigwv2AuthorizerResult{}, apigwv2InternalError(errors.New(x.authorizerError))
	}
	invalid := func() (apigwv2AuthorizerResult, error) {
		x.authorizerError = "The response from the Lambda authorizer is invalid: " + string(body)
		return apigwv2AuthorizerResult{}, apigwv2InternalError(errors.New(x.authorizerError))
	}
	var out struct {
		IsAuthorized   *bool           `json:"isAuthorized"`
		PrincipalID    any             `json:"principalId"`
		PolicyDocument json.RawMessage `json:"policyDocument"`
		Context        map[string]any  `json:"context"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return invalid()
	}
	if a.AuthorizerPayloadFormatVersion == "1.0" {
		for k, v := range out.Context {
			switch v.(type) {
			case map[string]any, []any:
				return invalid()
			}
			if k == "claims" {
				return invalid()
			}
		}
	}
	if a.EnableSimpleResponses {
		if out.IsAuthorized == nil {
			return invalid()
		}
		return apigwv2AuthorizerResult{authorized: *out.IsAuthorized, context: out.Context}, nil
	}
	if out.PrincipalID == nil || len(out.PolicyDocument) == 0 || string(out.PolicyDocument) == "null" {
		return invalid()
	}
	policy := string(out.PolicyDocument)
	if strings.HasPrefix(policy, `"`) {
		_ = json.Unmarshal(out.PolicyDocument, &policy)
	}
	decision := apigwPolicyDecision(policy, x.routeARN())
	return apigwv2AuthorizerResult{
		authorized:  decision == "allowed",
		principalID: fmt.Sprint(out.PrincipalID),
		context:     out.Context,
	}, nil
}

// apigwv2AuthorizeIAM verifies the request's Signature Version 4 signature
// and the caller's IAM permission to execute-api:Invoke the route.
func apigwv2AuthorizeIAM(r *http.Request, x *apigwv2Execution) error {
	if x.caller.accessKeyID == "" {
		return apigwv2Forbidden()
	}
	result, sigErr := sigv4Verify(r, x.body)
	if sigErr != nil {
		return apigwv2Refusal(http.StatusForbidden, sigErr.message)
	}
	if result == sigv4NoCredential {
		return apigwv2Forbidden()
	}
	x.caller.verified = true
	caller := lambdaURLCallerFor(x.caller.accessKeyID)
	denial, allowed, registered := iamAuthorizeDenial(r, "execute-api:Invoke", x.routeARN(), nil)
	if !registered {
		return apigwv2Refusal(http.StatusForbidden, "The security token included in the request is invalid.")
	}
	if denial.Explicit || !allowed {
		return apigwv2Forbidden()
	}
	x.iam = &caller
	return nil
}
