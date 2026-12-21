package aws_sdk_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	apigwv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	cip "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	ciptypes "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/types"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An HTTP API's stages are reached at
// https://<api-id>.execute-api.<region>.amazonaws.com/<stage>, the $default
// stage at the root, through the same transport the REST API tests use.

func apigwv2HTTPAPI(t *testing.T, c *apigatewayv2.Client, name string, cors *apigwv2types.Cors) string {
	t.Helper()
	api, err := c.CreateApi(ctx, &apigatewayv2.CreateApiInput{
		Name: aws.String(uniquename.New(name)), ProtocolType: apigwv2types.ProtocolTypeHttp, CorsConfiguration: cors,
	})
	require.NoError(t, err)
	apiID := aws.ToString(api.ApiId)
	t.Cleanup(func() { _, _ = c.DeleteApi(ctx, &apigatewayv2.DeleteApiInput{ApiId: aws.String(apiID)}) })
	return apiID
}

func apigwv2Route(t *testing.T, c *apigatewayv2.Client, apiID, key, integrationID string, configure func(*apigatewayv2.CreateRouteInput)) string {
	t.Helper()
	in := &apigatewayv2.CreateRouteInput{ApiId: aws.String(apiID), RouteKey: aws.String(key), Target: aws.String("integrations/" + integrationID)}
	if configure != nil {
		configure(in)
	}
	rt, err := c.CreateRoute(ctx, in)
	require.NoError(t, err)
	return aws.ToString(rt.RouteId)
}

// apigwv2Backend serves an HTTP proxy integration: it echoes what reached it
// and answers /missing with 404.
func apigwv2Backend(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Backend", "yes")
		w.Header().Set("Access-Control-Allow-Origin", "https://backend.example.com")
		if strings.HasSuffix(r.URL.Path, "/missing") {
			w.WriteHeader(http.StatusNotFound)
		}
		out, _ := json.Marshal(map[string]any{
			"method": r.Method, "path": r.URL.Path, "query": r.URL.RawQuery, "body": string(body),
			"requestId": r.Header.Get("X-Request-Id"), "removed": r.Header.Get("X-Remove-Me"), "sub": r.Header.Get("X-Sub"),
		})
		_, _ = w.Write(out)
	})}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })
	return "http://" + ln.Addr().String()
}

func apigwv2Echo(t *testing.T, inv apigwInvocation) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(inv.body), &out), inv.body)
	return out
}

// TestAPIGatewayV2_ExecuteHTTPProxy covers HTTP proxy integrations on an
// HTTP API: stage selection, route priority with path variables and the
// $default route, request and response parameter mapping, CORS, route
// throttling, deployment snapshots and the execute-api endpoint switch.
func TestAPIGatewayV2_ExecuteHTTPProxy(t *testing.T) {
	t.Parallel()
	backend := apigwv2Backend(t)
	c := apigwv2Client()
	apiID := apigwv2HTTPAPI(t, c, "v2-execute-http", &apigwv2types.Cors{
		AllowOrigins: []string{"https://app.example.com"}, AllowMethods: []string{"GET", "POST"},
		AllowHeaders: []string{"content-type"}, ExposeHeaders: []string{"x-backend"}, MaxAge: aws.Int32(300),
	})
	pets, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeHttpProxy, IntegrationMethod: aws.String("GET"),
		IntegrationUri: aws.String(backend + "/pets/extended/{petId}"), PayloadFormatVersion: aws.String("1.0"),
		RequestParameters: map[string]string{
			"append:header.x-request-id": "$context.requestId",
			"overwrite:querystring.view": "${request.path.petId}-${stageVariables.flavor}",
			"remove:header.x-remove-me":  "",
		},
		ResponseParameters: map[string]map[string]string{
			"200": {"append:header.x-mapped": "$response.header.X-Backend"},
			"404": {"overwrite:statuscode": "410"},
		},
	})
	require.NoError(t, err)
	catchAll, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeHttpProxy, IntegrationMethod: aws.String("ANY"),
		IntegrationUri: aws.String(backend), PayloadFormatVersion: aws.String("1.0"),
	})
	require.NoError(t, err)
	apigwv2Route(t, c, apiID, "GET /pets/{petId}", aws.ToString(pets.IntegrationId), nil)
	defaultRoute := apigwv2Route(t, c, apiID, "$default", aws.ToString(catchAll.IntegrationId), nil)

	_, err = c.CreateRoute(ctx, &apigatewayv2.CreateRouteInput{ApiId: aws.String(apiID), RouteKey: aws.String("GET /pets/{petId}")})
	var conflict *apigwv2types.ConflictException
	require.ErrorAs(t, err, &conflict, "a route key is unique within its API")

	for _, stage := range []struct{ name, flavor string }{{"$default", "blue"}, {"prod", "red"}} {
		_, err = c.CreateStage(ctx, &apigatewayv2.CreateStageInput{
			ApiId: aws.String(apiID), StageName: aws.String(stage.name), AutoDeploy: aws.Bool(true),
			StageVariables: map[string]string{"flavor": stage.flavor},
		})
		require.NoError(t, err)
	}
	frozen, err := c.CreateStage(ctx, &apigatewayv2.CreateStageInput{ApiId: aws.String(apiID), StageName: aws.String("frozen")})
	require.NoError(t, err)
	assert.Empty(t, aws.ToString(frozen.DeploymentId))
	deployment, err := c.CreateDeployment(ctx, &apigatewayv2.CreateDeploymentInput{ApiId: aws.String(apiID), StageName: aws.String("frozen")})
	require.NoError(t, err)
	assert.Equal(t, apigwv2types.DeploymentStatusDeployed, deployment.DeploymentStatus)
	assert.False(t, aws.ToBool(deployment.AutoDeployed))
	auto, err := c.GetStage(ctx, &apigatewayv2.GetStageInput{ApiId: aws.String(apiID), StageName: aws.String("prod")})
	require.NoError(t, err)
	require.NotEmpty(t, aws.ToString(auto.DeploymentId), "a stage that deploys automatically is deployed on creation")
	assert.Contains(t, aws.ToString(auto.LastDeploymentStatusMessage), aws.ToString(auto.DeploymentId))

	served := apigwInvoke(t, apiID, http.MethodGet, "/pets/7", "", map[string]string{"X-Remove-Me": "secret"})
	require.Equal(t, http.StatusOK, served.status, served.body)
	echo := apigwv2Echo(t, served)
	assert.Equal(t, "/pets/extended/7", echo["path"], "the route's path variable fills the integration URI")
	assert.Equal(t, "view=7-blue", echo["query"], "the $default stage's variables reach the mapping")
	assert.Equal(t, served.header.Get("Apigw-Requestid"), echo["requestId"])
	assert.Regexp(t, `^[A-Za-z0-9]{15}=$`, served.header.Get("Apigw-Requestid"))
	assert.Empty(t, echo["removed"])
	assert.Equal(t, "yes", served.header.Get("X-Mapped"), "the 200 response parameters apply")

	prod := apigwv2Echo(t, apigwInvoke(t, apiID, http.MethodGet, "/prod/pets/7", "", nil))
	assert.Equal(t, "view=7-red", prod["query"], "a path's first segment selects its stage")

	caught := apigwInvoke(t, apiID, http.MethodPost, "/store/checkout?x=1", "order", nil)
	require.Equal(t, http.StatusOK, caught.status, caught.body)
	assert.Equal(t, map[string]any{"method": "POST", "path": "/store/checkout", "query": "x=1", "body": "order", "requestId": "", "removed": "", "sub": ""},
		apigwv2Echo(t, caught), "the $default route sends the whole path to its integration")

	gone := apigwInvoke(t, apiID, http.MethodGet, "/pets/missing", "", nil)
	assert.Equal(t, http.StatusGone, gone.status, "the 404 response parameters overwrite the status code")

	preflight := apigwInvoke(t, apiID, http.MethodOptions, "/pets/7", "", map[string]string{
		"Origin": "https://app.example.com", "Access-Control-Request-Method": "GET",
	})
	assert.Equal(t, http.StatusNoContent, preflight.status)
	assert.Equal(t, "https://app.example.com", preflight.header.Get("Access-Control-Allow-Origin"))
	assert.Equal(t, "GET,POST", preflight.header.Get("Access-Control-Allow-Methods"))
	assert.Equal(t, "content-type", preflight.header.Get("Access-Control-Allow-Headers"))
	assert.Equal(t, "300", preflight.header.Get("Access-Control-Max-Age"))
	cross := apigwInvoke(t, apiID, http.MethodGet, "/pets/7", "", map[string]string{"Origin": "https://app.example.com"})
	assert.Equal(t, "https://app.example.com", cross.header.Get("Access-Control-Allow-Origin"), "the API's CORS headers replace the backend's")
	assert.Equal(t, "x-backend", cross.header.Get("Access-Control-Expose-Headers"))
	foreign := apigwInvoke(t, apiID, http.MethodGet, "/pets/7", "", map[string]string{"Origin": "https://evil.example.com"})
	assert.Empty(t, foreign.header.Get("Access-Control-Allow-Origin"))

	_, err = c.UpdateStage(ctx, &apigatewayv2.UpdateStageInput{
		ApiId: aws.String(apiID), StageName: aws.String("prod"),
		RouteSettings: map[string]apigwv2types.RouteSettings{"GET /pets/{petId}": {ThrottlingBurstLimit: aws.Int32(1), ThrottlingRateLimit: aws.Float64(0.001)}},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, apigwInvoke(t, apiID, http.MethodGet, "/prod/pets/1", "", nil).status)
	throttled := apigwInvoke(t, apiID, http.MethodGet, "/prod/pets/1", "", nil)
	assert.Equal(t, http.StatusTooManyRequests, throttled.status, "a burst of 1 refilling once in 1000 seconds admits one request")
	assert.JSONEq(t, `{"message":"Too Many Requests"}`, throttled.body)
	_, err = c.DeleteRouteSettings(ctx, &apigatewayv2.DeleteRouteSettingsInput{ApiId: aws.String(apiID), StageName: aws.String("prod"), RouteKey: aws.String("GET /pets/{petId}")})
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, apigwInvoke(t, apiID, http.MethodGet, "/prod/pets/1", "", nil).status)

	_, err = c.DeleteRoute(ctx, &apigatewayv2.DeleteRouteInput{ApiId: aws.String(apiID), RouteId: aws.String(defaultRoute)})
	require.NoError(t, err)
	missing := apigwInvoke(t, apiID, http.MethodGet, "/store", "", nil)
	assert.Equal(t, http.StatusNotFound, missing.status, "the automatic deployment drops the $default route")
	assert.JSONEq(t, `{"message":"Not Found"}`, missing.body)
	assert.Equal(t, http.StatusOK, apigwInvoke(t, apiID, http.MethodGet, "/frozen/store", "", nil).status,
		"a stage without automatic deployment serves the deployment it names")

	_, err = c.UpdateApi(ctx, &apigatewayv2.UpdateApiInput{ApiId: aws.String(apiID), DisableExecuteApiEndpoint: aws.Bool(true)})
	require.NoError(t, err)
	disabled := apigwInvoke(t, apiID, http.MethodGet, "/pets/7", "", nil)
	assert.Equal(t, http.StatusForbidden, disabled.status)
	assert.Equal(t, http.StatusOK, apigwInvoke(t, apiID, http.MethodGet, "/frozen/pets/7", "", nil).status,
		"the frozen deployment still has the endpoint on")
}

// TestAPIGatewayV2_ExecuteLambdaPayloads covers Lambda proxy integrations
// in payload formats 2.0 and 1.0 behind a Lambda authorizer with simple
// responses: what each event carries, how API Gateway reads the function's
// answer, and that it invokes only as the function's resource policy allows.
func TestAPIGatewayV2_ExecuteLambdaPayloads(t *testing.T) {
	t.Parallel()
	functionARN := apigwFunction(t, func(event map[string]any) string {
		requestContext, _ := event["requestContext"].(map[string]any)
		headers, _ := event["headers"].(map[string]any)
		if event["type"] == "REQUEST" {
			out, _ := json.Marshal(map[string]any{"isAuthorized": headers["authorization"] == "letmein", "context": map[string]any{"tier": "gold", "n": 3}})
			return string(out)
		}
		if event["version"] == "1.0" {
			echoed, _ := json.Marshal(map[string]any{
				"version": event["version"], "resource": event["resource"], "path": event["path"], "httpMethod": event["httpMethod"],
				"pathParameters": event["pathParameters"], "multiValueQueryStringParameters": event["multiValueQueryStringParameters"],
			})
			out, _ := json.Marshal(map[string]any{"statusCode": 200, "body": string(echoed)})
			return string(out)
		}
		if event["rawPath"] == "/plain" {
			return `{"hello":"world"}`
		}
		httpContext, _ := requestContext["http"].(map[string]any)
		echoed, _ := json.Marshal(map[string]any{
			"routeKey": event["routeKey"], "rawPath": event["rawPath"], "rawQueryString": event["rawQueryString"],
			"cookies": event["cookies"], "custom": headers["x-custom"], "queryStringParameters": event["queryStringParameters"],
			"pathParameters": event["pathParameters"], "body": event["body"], "isBase64Encoded": event["isBase64Encoded"],
			"method": httpContext["method"], "stage": requestContext["stage"], "authorizer": requestContext["authorizer"],
		})
		out, _ := json.Marshal(map[string]any{
			"statusCode": 201, "cookies": []string{"session=abc; Path=/"}, "headers": map[string]string{"x-from": "lambda"}, "body": string(echoed),
		})
		return string(out)
	})

	c := apigwv2Client()
	apiID := apigwv2HTTPAPI(t, c, "v2-execute-lambda", nil)
	v2, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeAwsProxy,
		IntegrationUri: aws.String(functionARN), PayloadFormatVersion: aws.String("2.0"),
	})
	require.NoError(t, err)
	v1, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeAwsProxy, IntegrationMethod: aws.String("POST"),
		IntegrationUri:       aws.String("arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/" + functionARN + "/invocations"),
		PayloadFormatVersion: aws.String("1.0"),
	})
	require.NoError(t, err)
	_, err = c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeAwsProxy, IntegrationUri: aws.String(functionARN),
	})
	var badRequest *apigwv2types.BadRequestException
	require.ErrorAs(t, err, &badRequest, "a Lambda proxy integration names its payload format version")

	authorizer, err := c.CreateAuthorizer(ctx, &apigatewayv2.CreateAuthorizerInput{
		ApiId: aws.String(apiID), Name: aws.String("simple"), AuthorizerType: apigwv2types.AuthorizerTypeRequest,
		AuthorizerUri:                  aws.String("arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/" + functionARN + "/invocations"),
		AuthorizerPayloadFormatVersion: aws.String("2.0"), EnableSimpleResponses: aws.Bool(true),
		IdentitySource: []string{"$request.header.Authorization"}, AuthorizerResultTtlInSeconds: aws.Int32(0),
	})
	require.NoError(t, err)
	apigwv2Route(t, c, apiID, "POST /items/{id}", aws.ToString(v2.IntegrationId), func(in *apigatewayv2.CreateRouteInput) {
		in.AuthorizationType, in.AuthorizerId = apigwv2types.AuthorizationTypeCustom, authorizer.AuthorizerId
	})
	apigwv2Route(t, c, apiID, "GET /plain", aws.ToString(v2.IntegrationId), nil)
	apigwv2Route(t, c, apiID, "GET /v1/{proxy+}", aws.ToString(v1.IntegrationId), nil)
	_, err = c.CreateStage(ctx, &apigatewayv2.CreateStageInput{ApiId: aws.String(apiID), StageName: aws.String("$default"), AutoDeploy: aws.Bool(true)})
	require.NoError(t, err)

	ungranted := apigwInvoke(t, apiID, http.MethodGet, "/plain", "", nil)
	assert.Equal(t, http.StatusInternalServerError, ungranted.status, "the function grants API Gateway nothing yet")
	assert.JSONEq(t, `{"message":"Internal Server Error"}`, ungranted.body)
	_, err = lambdaClient().AddPermission(ctx, &lambda.AddPermissionInput{
		FunctionName: aws.String(functionARN), StatementId: aws.String("apigateway"), Action: aws.String("lambda:InvokeFunction"),
		Principal: aws.String("apigateway.amazonaws.com"), SourceArn: aws.String("arn:aws:execute-api:us-east-1:123456789012:" + apiID + "/*"),
	})
	require.NoError(t, err)

	plain := apigwInvoke(t, apiID, http.MethodGet, "/plain", "", nil)
	require.Equal(t, http.StatusOK, plain.status, plain.body)
	assert.Equal(t, "application/json", plain.header.Get("Content-Type"), "an answer without a statusCode is a 200 JSON body")
	assert.JSONEq(t, `{"hello":"world"}`, plain.body)

	call := func(token string) apigwInvocation {
		header := map[string]string{"Content-Type": "application/json", "Cookie": "c1=v1; c2=v2", "X-Custom": "yes"}
		if token != "" {
			header["Authorization"] = token
		}
		return apigwInvoke(t, apiID, http.MethodPost, "/items/42?tag=a&tag=b", `{"n":1}`, header)
	}
	assert.Equal(t, http.StatusUnauthorized, call("").status, "a missing identity source refuses without calling the authorizer")
	refused := call("wrong")
	assert.Equal(t, http.StatusForbidden, refused.status)
	assert.JSONEq(t, `{"message":"Forbidden"}`, refused.body)
	served := call("letmein")
	require.Equal(t, http.StatusCreated, served.status, served.body)
	assert.Equal(t, "lambda", served.header.Get("X-From"))
	assert.Equal(t, []string{"session=abc; Path=/"}, served.header.Values("Set-Cookie"), "each cookie becomes a set-cookie header")
	assert.JSONEq(t, `{"routeKey":"POST /items/{id}","rawPath":"/items/42","rawQueryString":"tag=a&tag=b","cookies":["c1=v1","c2=v2"],
		"custom":"yes","queryStringParameters":{"tag":"a,b"},"pathParameters":{"id":"42"},"body":"{\"n\":1}","isBase64Encoded":false,
		"method":"POST","stage":"$default","authorizer":{"lambda":{"tier":"gold","n":3}}}`, served.body)

	legacy := apigwInvoke(t, apiID, http.MethodGet, "/v1/a/b?x=1", "", nil)
	require.Equal(t, http.StatusOK, legacy.status, legacy.body)
	assert.JSONEq(t, `{"version":"1.0","resource":"/v1/{proxy+}","path":"/v1/a/b","httpMethod":"GET",
		"pathParameters":{"proxy":"a/b"},"multiValueQueryStringParameters":{"x":["1"]}}`, legacy.body)
}

// apigwv2Issuer is an OpenID Connect issuer the JWT authorizer discovers:
// it publishes its key set and signs the tokens the test asks for.
type apigwv2Issuer struct {
	url string
	key *rsa.PrivateKey
}

func newAPIGWv2Issuer(t *testing.T) *apigwv2Issuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	issuer := &apigwv2Issuer{url: "http://" + ln.Addr().String(), key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": issuer.url, "jwks_uri": issuer.url + "/jwks", "authorization_endpoint": issuer.url + "/authorize",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]any{
			"kty": "RSA", "kid": "k1", "use": "sig", "alg": "RS256",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	})
	server := &http.Server{Handler: mux}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })
	return issuer
}

func (i *apigwv2Issuer) token(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "k1", "typ": "JWT"})
	payload, _ := json.Marshal(claims)
	signing := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(signing))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	require.NoError(t, err)
	return signing + "." + base64.RawURLEncoding.EncodeToString(signature)
}

// TestAPIGatewayV2_ExecuteJWTAndIAM covers JWT authorizers — one whose
// issuer API Gateway discovers over OpenID Connect, one an Amazon Cognito
// user pool — and IAM authorization on an HTTP API.
func TestAPIGatewayV2_ExecuteJWTAndIAM(t *testing.T) {
	t.Parallel()
	backend := apigwv2Backend(t)
	issuer := newAPIGWv2Issuer(t)
	c := apigwv2Client()
	apiID := apigwv2HTTPAPI(t, c, "v2-execute-jwt", nil)
	proxy, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeHttpProxy, IntegrationMethod: aws.String("GET"),
		IntegrationUri: aws.String(backend + "/whoami"), PayloadFormatVersion: aws.String("1.0"),
		RequestParameters: map[string]string{"overwrite:header.x-sub": "$context.authorizer.claims.sub"},
	})
	require.NoError(t, err)
	oidc, err := c.CreateAuthorizer(ctx, &apigatewayv2.CreateAuthorizerInput{
		ApiId: aws.String(apiID), Name: aws.String("oidc"), AuthorizerType: apigwv2types.AuthorizerTypeJwt,
		IdentitySource:   []string{"$request.header.Authorization"},
		JwtConfiguration: &apigwv2types.JWTConfiguration{Issuer: aws.String(issuer.url), Audience: []string{"my-app"}},
	})
	require.NoError(t, err)

	cc := cognitoClient()
	pool, err := cc.CreateUserPool(ctx, &cip.CreateUserPoolInput{PoolName: aws.String(uniquename.New("v2-jwt-pool"))})
	require.NoError(t, err)
	poolID := aws.ToString(pool.UserPool.Id)
	t.Cleanup(func() { _, _ = cc.DeleteUserPool(ctx, &cip.DeleteUserPoolInput{UserPoolId: aws.String(poolID)}) })
	appClient, err := cc.CreateUserPoolClient(ctx, &cip.CreateUserPoolClientInput{
		UserPoolId: aws.String(poolID), ClientName: aws.String("api"),
		ExplicitAuthFlows: []ciptypes.ExplicitAuthFlowsType{ciptypes.ExplicitAuthFlowsTypeAllowAdminUserPasswordAuth, ciptypes.ExplicitAuthFlowsTypeAllowRefreshTokenAuth},
	})
	require.NoError(t, err)
	clientID := aws.ToString(appClient.UserPoolClient.ClientId)
	_, err = cc.AdminCreateUser(ctx, &cip.AdminCreateUserInput{UserPoolId: aws.String(poolID), Username: aws.String("rae"), MessageAction: ciptypes.MessageActionTypeSuppress})
	require.NoError(t, err)
	_, err = cc.AdminSetUserPassword(ctx, &cip.AdminSetUserPasswordInput{UserPoolId: aws.String(poolID), Username: aws.String("rae"), Password: aws.String("Rae-Password-123"), Permanent: true})
	require.NoError(t, err)
	signedIn, err := cc.AdminInitiateAuth(ctx, &cip.AdminInitiateAuthInput{
		UserPoolId: aws.String(poolID), ClientId: aws.String(clientID), AuthFlow: ciptypes.AuthFlowTypeAdminUserPasswordAuth,
		AuthParameters: map[string]string{"USERNAME": "rae", "PASSWORD": "Rae-Password-123"},
	})
	require.NoError(t, err)
	cognito, err := c.CreateAuthorizer(ctx, &apigatewayv2.CreateAuthorizerInput{
		ApiId: aws.String(apiID), Name: aws.String("pool"), AuthorizerType: apigwv2types.AuthorizerTypeJwt,
		IdentitySource: []string{"$request.header.Authorization"},
		JwtConfiguration: &apigwv2types.JWTConfiguration{
			Issuer: aws.String("https://cognito-idp.us-east-1.amazonaws.com/" + poolID), Audience: []string{clientID},
		},
	})
	require.NoError(t, err)

	apigwv2Route(t, c, apiID, "GET /me", aws.ToString(proxy.IntegrationId), func(in *apigatewayv2.CreateRouteInput) {
		in.AuthorizationType, in.AuthorizerId, in.AuthorizationScopes = apigwv2types.AuthorizationTypeJwt, oidc.AuthorizerId, []string{"read"}
	})
	apigwv2Route(t, c, apiID, "GET /pool", aws.ToString(proxy.IntegrationId), func(in *apigatewayv2.CreateRouteInput) {
		in.AuthorizationType, in.AuthorizerId = apigwv2types.AuthorizationTypeJwt, cognito.AuthorizerId
	})
	apigwv2Route(t, c, apiID, "GET /signed", aws.ToString(proxy.IntegrationId), func(in *apigatewayv2.CreateRouteInput) {
		in.AuthorizationType = apigwv2types.AuthorizationTypeAwsIam
	})
	_, err = c.CreateStage(ctx, &apigatewayv2.CreateStageInput{ApiId: aws.String(apiID), StageName: aws.String("live"), AutoDeploy: aws.Bool(true)})
	require.NoError(t, err)

	now := time.Now().Unix()
	claims := func(extra map[string]any) map[string]any {
		out := map[string]any{"iss": issuer.url, "sub": "user-1", "exp": now + 300, "iat": now - 10, "scope": "read write"}
		for k, v := range extra {
			if v == nil {
				delete(out, k)
				continue
			}
			out[k] = v
		}
		return out
	}
	bearer := func(token string) map[string]string { return map[string]string{"Authorization": "Bearer " + token} }

	assert.Equal(t, http.StatusUnauthorized, apigwInvoke(t, apiID, http.MethodGet, "/live/me", "", nil).status)
	wrongAudience := apigwInvoke(t, apiID, http.MethodGet, "/live/me", "", bearer(issuer.token(t, issuer.key, claims(map[string]any{"aud": "other"}))))
	assert.Equal(t, http.StatusUnauthorized, wrongAudience.status)
	assert.JSONEq(t, `{"message":"Unauthorized"}`, wrongAudience.body)
	assert.Equal(t, `Bearer scope="" error="invalid_token" error_description="the token does not have a valid audience"`, wrongAudience.header.Get("Www-Authenticate"))
	expired := apigwInvoke(t, apiID, http.MethodGet, "/live/me", "", bearer(issuer.token(t, issuer.key, claims(map[string]any{"aud": "my-app", "exp": now - 5}))))
	assert.Equal(t, http.StatusUnauthorized, expired.status)
	stranger, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	forged := apigwInvoke(t, apiID, http.MethodGet, "/live/me", "", bearer(issuer.token(t, stranger, claims(map[string]any{"aud": "my-app"}))))
	assert.Equal(t, http.StatusUnauthorized, forged.status, "a token the issuer's keys did not sign is refused")
	unscoped := apigwInvoke(t, apiID, http.MethodGet, "/live/me", "", bearer(issuer.token(t, issuer.key, claims(map[string]any{"aud": "my-app", "scope": "write"}))))
	assert.Equal(t, http.StatusForbidden, unscoped.status, "the token grants none of the route's scopes")
	byClientID := apigwInvoke(t, apiID, http.MethodGet, "/live/me", "", bearer(issuer.token(t, issuer.key, claims(map[string]any{"client_id": "my-app"}))))
	require.Equal(t, http.StatusOK, byClientID.status, "client_id stands for an absent aud: %s", byClientID.body)
	assert.Equal(t, "user-1", apigwv2Echo(t, byClientID)["sub"], "the claims reach $context.authorizer.claims")

	pooled := apigwInvoke(t, apiID, http.MethodGet, "/live/pool", "", map[string]string{"Authorization": aws.ToString(signedIn.AuthenticationResult.IdToken)})
	require.Equal(t, http.StatusOK, pooled.status, pooled.body)
	assert.NotEmpty(t, apigwv2Echo(t, pooled)["sub"])
	byAccessToken := apigwInvoke(t, apiID, http.MethodGet, "/live/pool", "", map[string]string{"Authorization": aws.ToString(signedIn.AuthenticationResult.AccessToken)})
	assert.Equal(t, http.StatusOK, byAccessToken.status, "a Cognito access token has client_id and no aud: %s", byAccessToken.body)

	routeARN := "arn:aws:execute-api:us-east-1:123456789012:" + apiID + "/live/GET/signed"
	akid, secret := restrictedCredential(t, "v2-execute-signed",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"execute-api:Invoke","Resource":"`+routeARN+`"}]}`)
	other, otherSecret := restrictedCredential(t, "v2-execute-other",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"execute-api:Invoke","Resource":"arn:aws:execute-api:us-east-1:123456789012:`+apiID+`/live/GET/me"}]}`)
	signed := func(akid, secret string) apigwInvocation {
		request := apigwInvokeRequest(t, apiID, http.MethodGet, "/live/signed", "", nil)
		sum := sha256.Sum256(nil)
		require.NoError(t, v4.NewSigner().SignHTTP(ctx, aws.Credentials{AccessKeyID: akid, SecretAccessKey: secret},
			request, hex.EncodeToString(sum[:]), "execute-api", "us-east-1", time.Now()))
		return apigwDo(t, request)
	}
	assert.Equal(t, http.StatusForbidden, apigwInvoke(t, apiID, http.MethodGet, "/live/signed", "", nil).status)
	assert.Equal(t, http.StatusOK, signed(akid, secret).status)
	refused := signed(other, otherSecret)
	assert.Equal(t, http.StatusForbidden, refused.status)
	assert.JSONEq(t, `{"message":"Forbidden"}`, refused.body)
}

// TestAPIGatewayV2_ExecuteServiceIntegrationAndQuickCreate covers a
// first-class integration sending an Amazon SQS message with mapped
// parameters, and an API made by quick create.
func TestAPIGatewayV2_ExecuteServiceIntegrationAndQuickCreate(t *testing.T) {
	t.Parallel()
	sc := sqsClient()
	queue, err := sc.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String(uniquename.New("v2-execute-queue"))})
	require.NoError(t, err)
	queueURL := aws.ToString(queue.QueueUrl)
	t.Cleanup(func() { _, _ = sc.DeleteQueue(ctx, &sqs.DeleteQueueInput{QueueUrl: aws.String(queueURL)}) })
	role := createServiceRole(t, uniquename.New("v2-sqs"), "apigateway.amazonaws.com", "sqs:SendMessage")

	c := apigwv2Client()
	apiID := apigwv2HTTPAPI(t, c, "v2-execute-sqs", nil)
	_, err = c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeAwsProxy, IntegrationSubtype: aws.String("SQS-SendMessage"),
		PayloadFormatVersion: aws.String("1.0"), CredentialsArn: aws.String(role),
		RequestParameters: map[string]string{"QueueUrl": queueURL},
	})
	var badRequest *apigwv2types.BadRequestException
	require.ErrorAs(t, err, &badRequest, "SQS-SendMessage requires MessageBody")
	send, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeAwsProxy, IntegrationSubtype: aws.String("SQS-SendMessage"),
		PayloadFormatVersion: aws.String("1.0"), CredentialsArn: aws.String(role),
		RequestParameters: map[string]string{"QueueUrl": "$request.header.queue-url", "MessageBody": "$request.body.message", "DelaySeconds": "0"},
	})
	require.NoError(t, err)
	apigwv2Route(t, c, apiID, "POST /send", aws.ToString(send.IntegrationId), nil)
	_, err = c.CreateStage(ctx, &apigatewayv2.CreateStageInput{ApiId: aws.String(apiID), StageName: aws.String("$default"), AutoDeploy: aws.Bool(true)})
	require.NoError(t, err)

	sent := apigwInvoke(t, apiID, http.MethodPost, "/send", `{"message":"hello queue"}`, map[string]string{"queue-url": queueURL, "Content-Type": "application/json"})
	require.Equal(t, http.StatusOK, sent.status, sent.body)
	assert.Contains(t, sent.body, "MessageId")
	received, err := sc.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: aws.String(queueURL), WaitTimeSeconds: 5})
	require.NoError(t, err)
	require.Len(t, received.Messages, 1)
	assert.Equal(t, "hello queue", aws.ToString(received.Messages[0].Body))

	backend := apigwv2Backend(t)
	quick, err := c.CreateApi(ctx, &apigatewayv2.CreateApiInput{
		Name: aws.String(uniquename.New("v2-quick")), ProtocolType: apigwv2types.ProtocolTypeHttp, Target: aws.String(backend),
	})
	require.NoError(t, err)
	quickID := aws.ToString(quick.ApiId)
	t.Cleanup(func() { _, _ = c.DeleteApi(ctx, &apigatewayv2.DeleteApiInput{ApiId: aws.String(quickID)}) })
	stage, err := c.GetStage(ctx, &apigatewayv2.GetStageInput{ApiId: aws.String(quickID), StageName: aws.String("$default")})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(stage.ApiGatewayManaged))
	assert.True(t, aws.ToBool(stage.AutoDeploy))
	routes, err := c.GetRoutes(ctx, &apigatewayv2.GetRoutesInput{ApiId: aws.String(quickID)})
	require.NoError(t, err)
	require.Len(t, routes.Items, 1)
	assert.Equal(t, "$default", aws.ToString(routes.Items[0].RouteKey))
	_, err = c.DeleteStage(ctx, &apigatewayv2.DeleteStageInput{ApiId: aws.String(quickID), StageName: aws.String("$default")})
	require.ErrorAs(t, err, &badRequest, "the quick create stage is managed by API Gateway")
	quickCall := apigwInvoke(t, quickID, http.MethodPut, "/anything/here", "x", nil)
	require.Equal(t, http.StatusOK, quickCall.status, quickCall.body)
	assert.Equal(t, "/anything/here", apigwv2Echo(t, quickCall)["path"])
	assert.Equal(t, "PUT", apigwv2Echo(t, quickCall)["method"])
}
