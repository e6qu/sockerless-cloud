package aws_sdk_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	cip "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	ciptypes "github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider/types"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A REST API's stage is reached at
// https://<api-id>.execute-api.<region>.amazonaws.com/<stage>; the suite's
// transport resolves the host to the simulator and speaks plain HTTP, the one
// coordinate that differs.

type apigwInvocation struct {
	status int
	header http.Header
	body   string
}

func apigwInvoke(t *testing.T, apiID, method, path, body string, header map[string]string) apigwInvocation {
	t.Helper()
	return apigwDo(t, apigwInvokeRequest(t, apiID, method, path, body, header))
}

func apigwInvokeRequest(t *testing.T, apiID, method, path, body string, header map[string]string) *http.Request {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, method, "http://"+apiID+".execute-api.us-east-1.amazonaws.com"+path, strings.NewReader(body))
	require.NoError(t, err)
	for k, v := range header {
		request.Header.Set(k, v)
	}
	return request
}

func apigwDo(t *testing.T, request *http.Request) apigwInvocation {
	t.Helper()
	response, err := (&http.Client{Transport: simHTTPClient.GetTransport()}).Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	return apigwInvocation{status: response.StatusCode, header: response.Header, body: string(body)}
}

// apigwRestAPI creates a REST API and its resources, keyed by path, each
// created under its parent.
func apigwRestAPI(t *testing.T, c *apigateway.Client, name string, paths ...string) (string, map[string]string) {
	t.Helper()
	api, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{Name: aws.String(uniquename.New(name))})
	require.NoError(t, err)
	apiID := aws.ToString(api.Id)
	t.Cleanup(func() { _, _ = c.DeleteRestApi(ctx, &apigateway.DeleteRestApiInput{RestApiId: aws.String(apiID)}) })
	ids := map[string]string{"/": aws.ToString(api.RootResourceId)}
	for _, path := range paths {
		parent := path[:strings.LastIndex(path, "/")]
		if parent == "" {
			parent = "/"
		}
		res, err := c.CreateResource(ctx, &apigateway.CreateResourceInput{
			RestApiId: aws.String(apiID), ParentId: aws.String(ids[parent]), PathPart: aws.String(path[strings.LastIndex(path, "/")+1:]),
		})
		require.NoError(t, err)
		ids[path] = aws.ToString(res.Id)
	}
	return apiID, ids
}

func apigwDeploy(t *testing.T, c *apigateway.Client, apiID, stage string, variables map[string]string) {
	t.Helper()
	_, err := c.CreateDeployment(ctx, &apigateway.CreateDeploymentInput{
		RestApiId: aws.String(apiID), StageName: aws.String(stage), Variables: variables,
	})
	require.NoError(t, err)
}

// TestAPIGateway_ExecuteMockMappingTemplates covers a deployed MOCK method:
// the request template picks the integration status, the integration
// responses select on it, and the response templates read $input, $context,
// $stageVariables and $util and override a header. A path no resource serves
// and a stage that does not exist get API Gateway's gateway responses, which
// a customized response replaces once a deployment carries it.
func TestAPIGateway_ExecuteMockMappingTemplates(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	apiID, ids := apigwRestAPI(t, c, "execute-mock", "/pets", "/pets/{petId}")
	pet := ids["/pets/{petId}"]

	_, err := c.PutMethod(ctx, &apigateway.PutMethodInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(pet), HttpMethod: aws.String("GET"), AuthorizationType: aws.String("NONE"),
		RequestParameters: map[string]bool{"method.request.path.petId": true, "method.request.querystring.mode": false},
	})
	require.NoError(t, err)
	_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(pet), HttpMethod: aws.String("GET"), Type: apigwtypes.IntegrationTypeMock,
		RequestTemplates: map[string]string{
			"application/json": `#if($input.params('mode') == "missing"){"statusCode": 404}#else{"statusCode": 200}#end`,
		},
	})
	require.NoError(t, err)
	for _, status := range []string{"200", "404"} {
		_, err = c.PutMethodResponse(ctx, &apigateway.PutMethodResponseInput{
			RestApiId: aws.String(apiID), ResourceId: aws.String(pet), HttpMethod: aws.String("GET"), StatusCode: aws.String(status),
			ResponseParameters: map[string]bool{"method.response.header.X-Pet": false, "method.response.header.X-Override": false},
		})
		require.NoError(t, err)
	}
	_, err = c.PutIntegrationResponse(ctx, &apigateway.PutIntegrationResponseInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(pet), HttpMethod: aws.String("GET"), StatusCode: aws.String("200"),
		ResponseParameters: map[string]string{"method.response.header.X-Pet": "method.request.path.petId"},
		ResponseTemplates: map[string]string{"application/json": `#set($context.responseOverride.header.X-Override = "set")
{"id": "$input.params('petId')", "stage": "$context.stage", "greeting": "$stageVariables.greeting", ` +
			`"quoted": "$util.escapeJavaScript('say "hi"')", "method": "$context.httpMethod", "resource": "$context.resourcePath"}`},
	})
	require.NoError(t, err)
	_, err = c.PutIntegrationResponse(ctx, &apigateway.PutIntegrationResponseInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(pet), HttpMethod: aws.String("GET"), StatusCode: aws.String("404"),
		SelectionPattern:  aws.String("404"),
		ResponseTemplates: map[string]string{"application/json": `{"message": "no pet $input.params('petId')"}`},
	})
	require.NoError(t, err)
	apigwDeploy(t, c, apiID, "test", map[string]string{"greeting": "hello"})

	found := apigwInvoke(t, apiID, http.MethodGet, "/test/pets/7", "", nil)
	require.Equal(t, http.StatusOK, found.status, found.body)
	assert.JSONEq(t, `{"id":"7","stage":"test","greeting":"hello","quoted":"say \"hi\"","method":"GET","resource":"/pets/{petId}"}`, found.body)
	assert.Equal(t, "7", found.header.Get("X-Pet"), "the integration response maps the path parameter to the header")
	assert.Equal(t, "set", found.header.Get("X-Override"), "the template overrides the header")
	assert.Equal(t, "application/json", found.header.Get("Content-Type"))
	assert.NotEmpty(t, found.header.Get("x-amzn-RequestId"))
	assert.NotEmpty(t, found.header.Get("x-amz-apigw-id"))

	missing := apigwInvoke(t, apiID, http.MethodGet, "/test/pets/9?mode=missing", "", nil)
	assert.Equal(t, http.StatusNotFound, missing.status)
	assert.JSONEq(t, `{"message":"no pet 9"}`, missing.body)

	nowhere := apigwInvoke(t, apiID, http.MethodGet, "/test/owners", "", nil)
	assert.Equal(t, http.StatusForbidden, nowhere.status)
	assert.JSONEq(t, `{"message":"Missing Authentication Token"}`, nowhere.body)
	wrongVerb := apigwInvoke(t, apiID, http.MethodPost, "/test/pets/7", "{}", nil)
	assert.Equal(t, http.StatusForbidden, wrongVerb.status, "a resource without the method answers as an unknown path")

	noStage := apigwInvoke(t, apiID, http.MethodGet, "/prod/pets/7", "", nil)
	assert.Equal(t, http.StatusForbidden, noStage.status)
	assert.JSONEq(t, `{"message":"Forbidden"}`, noStage.body)

	_, err = c.PutGatewayResponse(ctx, &apigateway.PutGatewayResponseInput{
		RestApiId: aws.String(apiID), ResponseType: apigwtypes.GatewayResponseTypeMissingAuthenticationToken,
		StatusCode:         aws.String("404"),
		ResponseParameters: map[string]string{"gatewayresponse.header.X-Stage": "context.stage"},
		ResponseTemplates:  map[string]string{"application/json": `{"error": $context.error.messageString, "path": "$context.path"}`},
	})
	require.NoError(t, err)
	before := apigwInvoke(t, apiID, http.MethodGet, "/test/owners", "", nil)
	assert.Equal(t, http.StatusForbidden, before.status, "a stage serves its deployment's gateway responses until a new deployment")
	apigwDeploy(t, c, apiID, "test", map[string]string{"greeting": "hello"})
	customized := apigwInvoke(t, apiID, http.MethodGet, "/test/owners", "", nil)
	assert.Equal(t, http.StatusNotFound, customized.status)
	assert.JSONEq(t, `{"error":"Missing Authentication Token","path":"/test/owners"}`, customized.body)
	assert.Equal(t, "test", customized.header.Get("X-Stage"))

	invoked, err := c.TestInvokeMethod(ctx, &apigateway.TestInvokeMethodInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(pet), HttpMethod: aws.String("GET"),
		PathWithQueryString: aws.String("/pets/12"), StageVariables: map[string]string{"greeting": "hi"},
	})
	require.NoError(t, err)
	assert.Equal(t, int32(200), invoked.Status)
	assert.JSONEq(t, `{"id":"12","stage":"test-invoke-stage","greeting":"hi","quoted":"say \"hi\"","method":"GET","resource":"/pets/{petId}"}`,
		aws.ToString(invoked.Body), "TestInvokeMethod runs the API as it is defined now, on test-invoke-stage")
	assert.Equal(t, "12", invoked.Headers["X-Pet"])
	assert.Contains(t, aws.ToString(invoked.Log), "Method completed with status: 200")
	assert.Contains(t, aws.ToString(invoked.Log), `Endpoint request body after transformations: {"statusCode": 200}`)

	notFound, err := c.TestInvokeMethod(ctx, &apigateway.TestInvokeMethodInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(pet), HttpMethod: aws.String("GET"),
		PathWithQueryString: aws.String("/pets/12?mode=missing"),
	})
	require.NoError(t, err)
	assert.Equal(t, int32(404), notFound.Status)
	assert.JSONEq(t, `{"message":"no pet 12"}`, aws.ToString(notFound.Body))
}

// TestAPIGateway_ExecuteHTTPIntegrations covers HTTP and HTTP_PROXY
// integrations: a proxy resource forwards the method request to the endpoint
// and its response back unchanged, a non-proxy integration maps the request
// and the response through templates and parameters, and an endpoint that
// outlasts the integration's timeout gets a 504.
func TestAPIGateway_ExecuteHTTPIntegrations(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	seen := make(chan *http.Request, 4)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/slow" {
			<-r.Context().Done()
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		seen <- r
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Backend", "yes")
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprintf(w, `{"path":%q,"query":%q,"tag":%q,"body":%q}`, r.URL.Path, r.URL.RawQuery, r.Header.Get("X-Tag"), body)
	})}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })
	backend := "http://" + ln.Addr().String()

	c := apigwClient()
	apiID, ids := apigwRestAPI(t, c, "execute-http", "/proxy", "/proxy/{proxy+}", "/orders", "/slow")
	_, err = c.PutMethod(ctx, &apigateway.PutMethodInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(ids["/proxy/{proxy+}"]), HttpMethod: aws.String("ANY"),
		AuthorizationType: aws.String("NONE"), RequestParameters: map[string]bool{"method.request.path.proxy": true},
	})
	require.NoError(t, err)
	_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(ids["/proxy/{proxy+}"]), HttpMethod: aws.String("ANY"),
		Type: apigwtypes.IntegrationTypeHttpProxy, IntegrationHttpMethod: aws.String("ANY"), Uri: aws.String(backend + "/{proxy}"),
		RequestParameters: map[string]string{"integration.request.path.proxy": "method.request.path.proxy"},
	})
	require.NoError(t, err)

	_, err = c.PutMethod(ctx, &apigateway.PutMethodInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(ids["/orders"]), HttpMethod: aws.String("POST"), AuthorizationType: aws.String("NONE"),
	})
	require.NoError(t, err)
	_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(ids["/orders"]), HttpMethod: aws.String("POST"),
		Type: apigwtypes.IntegrationTypeHttp, IntegrationHttpMethod: aws.String("PUT"), Uri: aws.String(backend + "/v1/orders"),
		RequestParameters: map[string]string{
			"integration.request.header.X-Tag":          "'static-tag'",
			"integration.request.querystring.requested": "method.request.body.item",
		},
		RequestTemplates: map[string]string{"application/json": `{"sku": $input.json('$.item'), "count": $input.path('$.count')}`},
	})
	require.NoError(t, err)
	_, err = c.PutMethodResponse(ctx, &apigateway.PutMethodResponseInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(ids["/orders"]), HttpMethod: aws.String("POST"), StatusCode: aws.String("201"),
		ResponseParameters: map[string]bool{"method.response.header.X-Backend": false},
	})
	require.NoError(t, err)
	_, err = c.PutIntegrationResponse(ctx, &apigateway.PutIntegrationResponseInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(ids["/orders"]), HttpMethod: aws.String("POST"), StatusCode: aws.String("201"),
		SelectionPattern:   aws.String("2\\d{2}"),
		ResponseParameters: map[string]string{"method.response.header.X-Backend": "integration.response.header.X-Backend"},
		ResponseTemplates:  map[string]string{"application/json": `{"forwarded": $input.json('$.body'), "tag": "$input.path('$.tag')"}`},
	})
	require.NoError(t, err)

	_, err = c.PutMethod(ctx, &apigateway.PutMethodInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(ids["/slow"]), HttpMethod: aws.String("GET"), AuthorizationType: aws.String("NONE"),
	})
	require.NoError(t, err)
	_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(ids["/slow"]), HttpMethod: aws.String("GET"),
		Type: apigwtypes.IntegrationTypeHttpProxy, IntegrationHttpMethod: aws.String("GET"), Uri: aws.String(backend + "/slow"),
		TimeoutInMillis: aws.Int32(50),
	})
	require.NoError(t, err)
	apigwDeploy(t, c, apiID, "v1", nil)

	proxied := apigwInvoke(t, apiID, http.MethodDelete, "/v1/proxy/a/b?x=1&x=2", "", map[string]string{"X-Tag": "client"})
	require.Equal(t, http.StatusAccepted, proxied.status, proxied.body)
	assert.JSONEq(t, `{"path":"/a/b","query":"x=1&x=2","tag":"client","body":""}`, proxied.body)
	assert.Equal(t, "yes", proxied.header.Get("X-Backend"), "a proxy integration passes the endpoint's headers through")
	assert.Equal(t, http.MethodDelete, (<-seen).Method, "an ANY integration method forwards the caller's verb")

	ordered := apigwInvoke(t, apiID, http.MethodPost, "/v1/orders", `{"item":"widget","count":3}`, map[string]string{"Content-Type": "application/json"})
	require.Equal(t, http.StatusCreated, ordered.status, ordered.body)
	assert.JSONEq(t, `{"forwarded":"{\"sku\": \"widget\", \"count\": 3}","tag":"static-tag"}`, ordered.body)
	assert.Equal(t, "yes", ordered.header.Get("X-Backend"))
	endpoint := <-seen
	assert.Equal(t, http.MethodPut, endpoint.Method)
	assert.Equal(t, "/v1/orders", endpoint.URL.Path)
	assert.Equal(t, "widget", endpoint.URL.Query().Get("requested"))
	assert.Equal(t, "AmazonAPIGateway_"+apiID, endpoint.Header.Get("User-Agent"))

	slow := apigwInvoke(t, apiID, http.MethodGet, "/v1/slow", "", nil)
	assert.Equal(t, http.StatusGatewayTimeout, slow.status)
	assert.JSONEq(t, `{"message":"Endpoint request timed out"}`, slow.body)
}

// TestAPIGateway_ExecuteIAMCognitoAndAPIKeys covers a method that requires
// a request signed for execute-api and authorized as execute-api:Invoke, one
// that requires an Amazon Cognito user pool ID token, and one that requires
// an API key a usage plan grants on the stage, within the plan's quota and
// throttle.
func TestAPIGateway_ExecuteIAMCognitoAndAPIKeys(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	apiID, ids := apigwRestAPI(t, c, "execute-auth", "/signed", "/pool", "/keyed")

	cc := cognitoClient()
	pool, err := cc.CreateUserPool(ctx, &cip.CreateUserPoolInput{PoolName: aws.String(uniquename.New("execute-pool"))})
	require.NoError(t, err)
	poolID := aws.ToString(pool.UserPool.Id)
	t.Cleanup(func() { _, _ = cc.DeleteUserPool(ctx, &cip.DeleteUserPoolInput{UserPoolId: aws.String(poolID)}) })
	appClient, err := cc.CreateUserPoolClient(ctx, &cip.CreateUserPoolClientInput{
		UserPoolId: aws.String(poolID), ClientName: aws.String("api"),
		ExplicitAuthFlows: []ciptypes.ExplicitAuthFlowsType{ciptypes.ExplicitAuthFlowsTypeAllowAdminUserPasswordAuth, ciptypes.ExplicitAuthFlowsTypeAllowRefreshTokenAuth},
	})
	require.NoError(t, err)
	_, err = cc.AdminCreateUser(ctx, &cip.AdminCreateUserInput{
		UserPoolId: aws.String(poolID), Username: aws.String("ivy"), MessageAction: ciptypes.MessageActionTypeSuppress,
	})
	require.NoError(t, err)
	_, err = cc.AdminSetUserPassword(ctx, &cip.AdminSetUserPasswordInput{
		UserPoolId: aws.String(poolID), Username: aws.String("ivy"), Password: aws.String("Ivy-Password-123"), Permanent: true,
	})
	require.NoError(t, err)
	signedIn, err := cc.AdminInitiateAuth(ctx, &cip.AdminInitiateAuthInput{
		UserPoolId: aws.String(poolID), ClientId: appClient.UserPoolClient.ClientId, AuthFlow: ciptypes.AuthFlowTypeAdminUserPasswordAuth,
		AuthParameters: map[string]string{"USERNAME": "ivy", "PASSWORD": "Ivy-Password-123"},
	})
	require.NoError(t, err)
	idToken := aws.ToString(signedIn.AuthenticationResult.IdToken)

	authorizer, err := c.CreateAuthorizer(ctx, &apigateway.CreateAuthorizerInput{
		RestApiId: aws.String(apiID), Name: aws.String("pool"), Type: apigwtypes.AuthorizerTypeCognitoUserPools,
		IdentitySource: aws.String("method.request.header.Authorization"), ProviderARNs: []string{aws.ToString(pool.UserPool.Arn)},
	})
	require.NoError(t, err)

	mock := func(resource, authorization string, authorizerID *string, apiKey bool) {
		_, err := c.PutMethod(ctx, &apigateway.PutMethodInput{
			RestApiId: aws.String(apiID), ResourceId: aws.String(ids[resource]), HttpMethod: aws.String("GET"),
			AuthorizationType: aws.String(authorization), AuthorizerId: authorizerID, ApiKeyRequired: apiKey,
		})
		require.NoError(t, err)
		_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
			RestApiId: aws.String(apiID), ResourceId: aws.String(ids[resource]), HttpMethod: aws.String("GET"),
			Type: apigwtypes.IntegrationTypeMock, RequestTemplates: map[string]string{"application/json": `{"statusCode": 200}`},
		})
		require.NoError(t, err)
		_, err = c.PutMethodResponse(ctx, &apigateway.PutMethodResponseInput{
			RestApiId: aws.String(apiID), ResourceId: aws.String(ids[resource]), HttpMethod: aws.String("GET"), StatusCode: aws.String("200"),
		})
		require.NoError(t, err)
		_, err = c.PutIntegrationResponse(ctx, &apigateway.PutIntegrationResponseInput{
			RestApiId: aws.String(apiID), ResourceId: aws.String(ids[resource]), HttpMethod: aws.String("GET"), StatusCode: aws.String("200"),
			ResponseTemplates: map[string]string{"application/json": `{"user": "$context.identity.userArn", "sub": "$context.authorizer.claims.sub", ` +
				`"name": "$context.authorizer.claims['cognito:username']", "keyId": "$context.identity.apiKeyId"}`},
		})
		require.NoError(t, err)
	}
	mock("/signed", "AWS_IAM", nil, false)
	mock("/pool", "COGNITO_USER_POOLS", authorizer.Id, false)
	mock("/keyed", "NONE", nil, true)
	apigwDeploy(t, c, apiID, "prod", nil)

	key, err := c.CreateApiKey(ctx, &apigateway.CreateApiKeyInput{Name: aws.String(uniquename.New("execute-key")), Enabled: true})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteApiKey(ctx, &apigateway.DeleteApiKeyInput{ApiKey: key.Id}) })
	plan, err := c.CreateUsagePlan(ctx, &apigateway.CreateUsagePlanInput{
		Name: aws.String(uniquename.New("execute-plan")), ApiStages: []apigwtypes.ApiStage{{ApiId: aws.String(apiID), Stage: aws.String("prod")}},
		Quota: &apigwtypes.QuotaSettings{Limit: 2, Period: apigwtypes.QuotaPeriodTypeDay},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteUsagePlan(ctx, &apigateway.DeleteUsagePlanInput{UsagePlanId: plan.Id}) })

	keyed := apigwInvoke(t, apiID, http.MethodGet, "/prod/keyed", "", map[string]string{"x-api-key": aws.ToString(key.Value)})
	assert.Equal(t, http.StatusForbidden, keyed.status, "a key no usage plan holds is refused")
	assert.JSONEq(t, `{"message":"Forbidden"}`, keyed.body)
	_, err = c.CreateUsagePlanKey(ctx, &apigateway.CreateUsagePlanKeyInput{UsagePlanId: plan.Id, KeyId: key.Id, KeyType: aws.String("API_KEY")})
	require.NoError(t, err)
	keyed = apigwInvoke(t, apiID, http.MethodGet, "/prod/keyed", "", map[string]string{"x-api-key": aws.ToString(key.Value)})
	require.Equal(t, http.StatusOK, keyed.status, keyed.body)
	assert.Contains(t, keyed.body, `"keyId": "`+aws.ToString(key.Id)+`"`)
	noKey := apigwInvoke(t, apiID, http.MethodGet, "/prod/keyed", "", nil)
	assert.Equal(t, http.StatusForbidden, noKey.status)
	keyHeader := map[string]string{"x-api-key": aws.ToString(key.Value)}
	require.Equal(t, http.StatusOK, apigwInvoke(t, apiID, http.MethodGet, "/prod/keyed", "", keyHeader).status)
	exceeded := apigwInvoke(t, apiID, http.MethodGet, "/prod/keyed", "", keyHeader)
	assert.Equal(t, http.StatusTooManyRequests, exceeded.status, "the plan's daily quota of 2 is spent")
	assert.JSONEq(t, `{"message":"Limit Exceeded"}`, exceeded.body)
	today := time.Now().UTC().Format("2006-01-02")
	usage, err := c.GetUsage(ctx, &apigateway.GetUsageInput{UsagePlanId: plan.Id, StartDate: aws.String(today), EndDate: aws.String(today)})
	require.NoError(t, err)
	assert.Equal(t, [][]int64{{2, 0}}, usage.Items[aws.ToString(key.Id)], "GetUsage counts the requests the quota admitted")
	_, err = c.UpdateUsage(ctx, &apigateway.UpdateUsageInput{UsagePlanId: plan.Id, KeyId: key.Id,
		PatchOperations: []apigwtypes.PatchOperation{apigwPatch("/remaining", "1")}})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, apigwInvoke(t, apiID, http.MethodGet, "/prod/keyed", "", keyHeader).status, "UpdateUsage grants one more")
	assert.Equal(t, http.StatusTooManyRequests, apigwInvoke(t, apiID, http.MethodGet, "/prod/keyed", "", keyHeader).status)
	usage, err = c.GetUsage(ctx, &apigateway.GetUsageInput{UsagePlanId: plan.Id, StartDate: aws.String(today), EndDate: aws.String(today)})
	require.NoError(t, err)
	assert.Equal(t, [][]int64{{3, 0}}, usage.Items[aws.ToString(key.Id)])

	apigwDeploy(t, c, apiID, "burst", nil)
	throttledKey, err := c.CreateApiKey(ctx, &apigateway.CreateApiKeyInput{Name: aws.String(uniquename.New("execute-burst")), Enabled: true})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteApiKey(ctx, &apigateway.DeleteApiKeyInput{ApiKey: throttledKey.Id}) })
	burstPlan, err := c.CreateUsagePlan(ctx, &apigateway.CreateUsagePlanInput{
		Name:      aws.String(uniquename.New("execute-burst")),
		ApiStages: []apigwtypes.ApiStage{{ApiId: aws.String(apiID), Stage: aws.String("burst")}},
		Throttle:  &apigwtypes.ThrottleSettings{BurstLimit: 1, RateLimit: 0.001},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteUsagePlan(ctx, &apigateway.DeleteUsagePlanInput{UsagePlanId: burstPlan.Id}) })
	_, err = c.CreateUsagePlanKey(ctx, &apigateway.CreateUsagePlanKeyInput{UsagePlanId: burstPlan.Id, KeyId: throttledKey.Id, KeyType: aws.String("API_KEY")})
	require.NoError(t, err)
	burstHeader := map[string]string{"x-api-key": aws.ToString(throttledKey.Value)}
	require.Equal(t, http.StatusOK, apigwInvoke(t, apiID, http.MethodGet, "/burst/keyed", "", burstHeader).status)
	throttled := apigwInvoke(t, apiID, http.MethodGet, "/burst/keyed", "", burstHeader)
	assert.Equal(t, http.StatusTooManyRequests, throttled.status, "a burst of 1 refilling once in 1000 seconds admits one request")
	assert.JSONEq(t, `{"message":"Too Many Requests"}`, throttled.body)

	pooled := apigwInvoke(t, apiID, http.MethodGet, "/prod/pool", "", map[string]string{"Authorization": idToken})
	require.Equal(t, http.StatusOK, pooled.status, pooled.body)
	var claims struct {
		Sub  string `json:"sub"`
		Name string `json:"name"`
	}
	require.NoError(t, json.Unmarshal([]byte(pooled.body), &claims))
	assert.NotEmpty(t, claims.Sub)
	assert.Equal(t, "ivy", claims.Name)
	unauthorized := apigwInvoke(t, apiID, http.MethodGet, "/prod/pool", "", map[string]string{"Authorization": idToken + "x"})
	assert.Equal(t, http.StatusUnauthorized, unauthorized.status)
	assert.JSONEq(t, `{"message":"Unauthorized"}`, unauthorized.body)
	tested, err := c.TestInvokeAuthorizer(ctx, &apigateway.TestInvokeAuthorizerInput{
		RestApiId: aws.String(apiID), AuthorizerId: authorizer.Id, Headers: map[string]string{"Authorization": idToken},
	})
	require.NoError(t, err)
	assert.Equal(t, int32(0), tested.ClientStatus, "TestInvokeAuthorizer reports 0 for a token the pool issued")
	assert.Equal(t, "ivy", tested.Claims["cognito:username"])

	methodARN := "arn:aws:execute-api:us-east-1:123456789012:" + apiID + "/prod/GET/signed"
	akid, secret := restrictedCredential(t, "execute-signed",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"execute-api:Invoke","Resource":"`+methodARN+`"}]}`)
	other, otherSecret := restrictedCredential(t, "execute-other",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"execute-api:Invoke","Resource":"arn:aws:execute-api:us-east-1:123456789012:`+apiID+`/prod/GET/pool"}]}`)
	signed := func(akid, secret string) apigwInvocation {
		request := apigwInvokeRequest(t, apiID, http.MethodGet, "/prod/signed", "", nil)
		sum := sha256.Sum256(nil)
		require.NoError(t, v4.NewSigner().SignHTTP(ctx, aws.Credentials{AccessKeyID: akid, SecretAccessKey: secret},
			request, hex.EncodeToString(sum[:]), "execute-api", "us-east-1", time.Now()))
		return apigwDo(t, request)
	}
	unsigned := apigwInvoke(t, apiID, http.MethodGet, "/prod/signed", "", nil)
	assert.Equal(t, http.StatusForbidden, unsigned.status)
	assert.JSONEq(t, `{"message":"Missing Authentication Token"}`, unsigned.body)
	allowed := signed(akid, secret)
	require.Equal(t, http.StatusOK, allowed.status, allowed.body)
	assert.Contains(t, allowed.body, `:user/execute-signed`)
	refused := signed(other, otherSecret)
	assert.Equal(t, http.StatusForbidden, refused.status)
	assert.Contains(t, refused.body, "is not authorized to perform: execute-api:Invoke on resource: "+methodARN)
}

// apigwFunction creates a function whose every event the test answers: the
// test handler forwards the event to answer and returns what it returns.
func apigwFunction(t *testing.T, answer func(event map[string]any) string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	require.NoError(t, err)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var event map[string]any
		if err := json.NewDecoder(r.Body).Decode(&event); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, answer(event))
	})}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })

	lc := lambdaClient()
	name := uniquename.New("execute-fn")
	created, err := lc.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName:  aws.String(name),
		Role:          aws.String(serviceRole(t, "lambda.amazonaws.com")),
		PackageType:   lambdatypes.PackageTypeImage,
		Code:          &lambdatypes.FunctionCode{ImageUri: aws.String(lambdaHandlerImageName)},
		Architectures: nativeLambdaArchitectures(),
		Timeout:       aws.Int32(30),
		Environment: &lambdatypes.Environment{Variables: map[string]string{
			"INVOCATION_CALLBACK_URL": fmt.Sprintf("http://host.docker.internal:%d/invoke", ln.Addr().(*net.TCPAddr).Port),
		}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = lc.DeleteFunction(ctx, &lambda.DeleteFunctionInput{FunctionName: aws.String(name)}) })
	require.NoError(t, lambda.NewFunctionActiveV2Waiter(lc, func(o *lambda.FunctionActiveV2WaiterOptions) {
		o.MinDelay, o.MaxDelay = waiterMinDelay, waiterMaxDelay
	}).Wait(ctx, &lambda.GetFunctionInput{FunctionName: aws.String(name)}, 2*time.Minute))
	return aws.ToString(created.FunctionArn)
}

// TestAPIGateway_ExecuteLambdaProxyAndAuthorizer covers an AWS_PROXY
// integration behind a TOKEN Lambda authorizer: the authorizer's policy
// admits or refuses the caller, its context reaches the function's proxy
// event, and the function's response becomes the method response. API
// Gateway invokes both only as the function's resource-based policy allows.
func TestAPIGateway_ExecuteLambdaProxyAndAuthorizer(t *testing.T) {
	t.Parallel()
	functionARN := apigwFunction(t, func(event map[string]any) string {
		if event["type"] == "TOKEN" {
			effect := "Deny"
			if event["authorizationToken"] == "allow" {
				effect = "Allow"
			}
			out, _ := json.Marshal(map[string]any{
				"principalId": "user-7",
				"policyDocument": map[string]any{"Version": "2012-10-17", "Statement": []any{map[string]any{
					"Action": "execute-api:Invoke", "Effect": effect, "Resource": event["methodArn"],
				}}},
				"context": map[string]any{"tier": "gold", "level": 3},
			})
			return string(out)
		}
		requestContext, _ := event["requestContext"].(map[string]any)
		echoed, _ := json.Marshal(map[string]any{
			"resource": event["resource"], "path": event["path"], "httpMethod": event["httpMethod"],
			"pathParameters": event["pathParameters"], "queryStringParameters": event["queryStringParameters"],
			"body": event["body"], "stage": requestContext["stage"], "authorizer": requestContext["authorizer"],
		})
		out, _ := json.Marshal(map[string]any{"statusCode": 201, "headers": map[string]string{"X-From": "lambda"}, "body": string(echoed)})
		return string(out)
	})

	c := apigwClient()
	apiID, ids := apigwRestAPI(t, c, "execute-lambda", "/orders", "/orders/{proxy+}")
	invocationURI := "arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/" + functionARN + "/invocations"
	authorizer, err := c.CreateAuthorizer(ctx, &apigateway.CreateAuthorizerInput{
		RestApiId: aws.String(apiID), Name: aws.String("token"), Type: apigwtypes.AuthorizerTypeToken,
		IdentitySource: aws.String("method.request.header.Authorization"), AuthorizerUri: aws.String(invocationURI),
		AuthorizerResultTtlInSeconds: aws.Int32(0),
	})
	require.NoError(t, err)
	_, err = c.PutMethod(ctx, &apigateway.PutMethodInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(ids["/orders/{proxy+}"]), HttpMethod: aws.String("ANY"),
		AuthorizationType: aws.String("CUSTOM"), AuthorizerId: authorizer.Id,
	})
	require.NoError(t, err)
	_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
		RestApiId: aws.String(apiID), ResourceId: aws.String(ids["/orders/{proxy+}"]), HttpMethod: aws.String("ANY"),
		Type: apigwtypes.IntegrationTypeAwsProxy, IntegrationHttpMethod: aws.String("POST"), Uri: aws.String(invocationURI),
	})
	require.NoError(t, err)
	apigwDeploy(t, c, apiID, "live", nil)

	call := func(token string) apigwInvocation {
		header := map[string]string{"Content-Type": "application/json"}
		if token != "" {
			header["Authorization"] = token
		}
		return apigwInvoke(t, apiID, http.MethodPut, "/live/orders/a/b?status=open", `{"n":1}`, header)
	}
	ungranted := call("allow")
	assert.Equal(t, http.StatusInternalServerError, ungranted.status, "the function grants API Gateway nothing yet")

	lc := lambdaClient()
	_, err = lc.AddPermission(ctx, &lambda.AddPermissionInput{
		FunctionName: aws.String(functionARN), StatementId: aws.String("apigateway"), Action: aws.String("lambda:InvokeFunction"),
		Principal: aws.String("apigateway.amazonaws.com"), SourceArn: aws.String("arn:aws:execute-api:us-east-1:123456789012:" + apiID + "/*"),
	})
	require.NoError(t, err)

	noToken := call("")
	assert.Equal(t, http.StatusUnauthorized, noToken.status)
	assert.JSONEq(t, `{"message":"Unauthorized"}`, noToken.body)
	denied := call("deny")
	assert.Equal(t, http.StatusForbidden, denied.status)
	assert.JSONEq(t, `{"message":"User is not authorized to access this resource with an explicit deny in an identity-based policy"}`, denied.body)

	served := call("allow")
	require.Equal(t, http.StatusCreated, served.status, served.body)
	assert.Equal(t, "lambda", served.header.Get("X-From"))
	assert.JSONEq(t, `{"resource":"/orders/{proxy+}","path":"/orders/a/b","httpMethod":"PUT","pathParameters":{"proxy":"a/b"},
		"queryStringParameters":{"status":"open"},"body":"{\"n\":1}","stage":"live",
		"authorizer":{"principalId":"user-7","tier":"gold","level":"3"}}`, served.body)

	tested, err := c.TestInvokeAuthorizer(ctx, &apigateway.TestInvokeAuthorizerInput{
		RestApiId: aws.String(apiID), AuthorizerId: authorizer.Id, Headers: map[string]string{"Authorization": "allow"},
	})
	require.NoError(t, err)
	assert.Equal(t, int32(0), tested.ClientStatus)
	assert.Equal(t, "user-7", aws.ToString(tested.PrincipalId))
	assert.Contains(t, aws.ToString(tested.Policy), `"Effect":"Allow"`)
	assert.Equal(t, []string{"gold"}, tested.Authorization["tier"])
}

// TestAPIGateway_ResourcePolicyTakesEffectAtDeployment changes a REST API's
// resource policy: the stage keeps the policy its deployment froze until the
// API is deployed again, and the new policy's explicit deny then refuses the
// caller in the words that name a resource-based policy.
func TestAPIGateway_ResourcePolicyTakesEffectAtDeployment(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	allow := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"execute-api:Invoke","Resource":"execute-api:/*"}]}`
	apiID := apigwMockAPI(t, c, &apigwtypes.EndpointConfiguration{Types: []apigwtypes.EndpointType{apigwtypes.EndpointTypeRegional}}, allow)
	require.Equal(t, http.StatusOK, apigwInvoke(t, apiID, http.MethodGet, "/prod", "", nil).status)

	deny := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"execute-api:Invoke","Resource":"execute-api:/*"},` +
		`{"Effect":"Deny","Principal":"*","Action":"execute-api:Invoke","Resource":"execute-api:/*/GET/*"}]}`
	_, err := c.UpdateRestApi(ctx, &apigateway.UpdateRestApiInput{RestApiId: aws.String(apiID),
		PatchOperations: []apigwtypes.PatchOperation{{Op: apigwtypes.OpReplace, Path: aws.String("/policy"), Value: aws.String(deny)}}})
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, apigwInvoke(t, apiID, http.MethodGet, "/prod", "", nil).status, "the stage holds its deployment's policy")

	apigwDeploy(t, c, apiID, "prod", nil)
	refused := apigwInvoke(t, apiID, http.MethodGet, "/prod", "", nil)
	assert.Equal(t, http.StatusForbidden, refused.status)
	identity, err := stsClient().GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	require.NoError(t, err)
	assert.JSONEq(t, fmt.Sprintf(`{"Message":"User: anonymous is not authorized to perform: execute-api:Invoke on resource: arn:aws:execute-api:us-east-1:%s:%s/prod/GET/ with an explicit deny in a resource-based policy"}`,
		aws.ToString(identity.Account), apiID), refused.body)
}
