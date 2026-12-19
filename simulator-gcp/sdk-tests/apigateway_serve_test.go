package gcp_sdk_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apigateway "google.golang.org/api/apigateway/v1"
	apigatewaybeta "google.golang.org/api/apigateway/v1beta"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"
	pubsub "google.golang.org/api/pubsub/v1"
)

// apigwDocuments is an API config's openapiDocuments carrying one OpenAPI
// document.
func apigwDocuments(document string) []*apigateway.ApigatewayApiConfigOpenApiDocument {
	return []*apigateway.ApigatewayApiConfigOpenApiDocument{{Document: &apigateway.ApigatewayApiConfigFile{
		Path: "openapi.yaml", Contents: base64.StdEncoding.EncodeToString([]byte(document)),
	}}}
}

const apigwHealthDocument = "swagger: \"2.0\"\ninfo: {title: health, version: \"1\"}\npaths:\n  /health:\n    get: {responses: {\"200\": {description: ok}}}\n"

// apigwEcho is a backend that answers with what reached it.
type apigwEcho struct {
	Method        string `json:"method"`
	URI           string `json:"uri"`
	Host          string `json:"host"`
	Authorization string `json:"authorization"`
	Forwarded     string `json:"forwarded"`
	UserInfo      string `json:"userInfo"`
}

func startAPIGatewayEchoBackend(t *testing.T) *httptest.Server {
	t.Helper()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/slow") {
			<-r.Context().Done()
			return
		}
		_ = json.NewEncoder(w).Encode(apigwEcho{
			Method: r.Method, URI: r.RequestURI, Host: r.Host,
			Authorization: r.Header.Get("Authorization"),
			Forwarded:     r.Header.Get("X-Forwarded-Authorization"),
			UserInfo:      r.Header.Get("X-Apigateway-Api-Userinfo"),
		})
	}))
	t.Cleanup(backend.Close)
	return backend
}

// apigwIssuer is a third-party identity provider: an RSA key whose JWK set
// it serves, and the tokens it signs.
type apigwIssuer struct {
	key     *rsa.PrivateKey
	jwksURI string
}

func startAPIGatewayIssuer(t *testing.T) *apigwIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	jwks := map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "k1",
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jwks)
	}))
	t.Cleanup(server.Close)
	return &apigwIssuer{key: key, jwksURI: server.URL + "/.well-known/jwks.json"}
}

func (i *apigwIssuer) sign(t *testing.T, claims map[string]any) string {
	t.Helper()
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": "k1"})
	require.NoError(t, err)
	payload, err := json.Marshal(claims)
	require.NoError(t, err)
	input := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(input))
	signature, err := rsa.SignPKCS1v15(rand.Reader, i.key, crypto.SHA256, digest[:])
	require.NoError(t, err)
	return input + "." + base64.RawURLEncoding.EncodeToString(signature)
}

// deployAPIGatewayConfig creates an API, a config from document and a gateway
// in us-central1 serving it, and returns the gateway.
func deployAPIGatewayConfig(t *testing.T, svc *apigateway.Service, document, serviceAccount string) *apigateway.ApigatewayGateway {
	t.Helper()
	project := "test-project"
	apiID := uniquename.New("sdk-gw-api")
	apiOp, err := svc.Projects.Locations.Apis.Create("projects/"+project+"/locations/global", &apigateway.ApigatewayApi{}).ApiId(apiID).Do()
	require.NoError(t, err)
	awaitAPIGatewayLRO(t, svc, apiOp)
	apiName := "projects/" + project + "/locations/global/apis/" + apiID
	t.Cleanup(func() { _, _ = svc.Projects.Locations.Apis.Delete(apiName).Do() })

	cfgOp, err := svc.Projects.Locations.Apis.Configs.Create(apiName, &apigateway.ApigatewayApiConfig{
		GatewayServiceAccount: serviceAccount,
		OpenapiDocuments:      apigwDocuments(document),
	}).ApiConfigId("v1").Do()
	require.NoError(t, err)
	awaitAPIGatewayLRO(t, svc, cfgOp)
	configName := apiName + "/configs/v1"
	t.Cleanup(func() { _, _ = svc.Projects.Locations.Apis.Configs.Delete(configName).Do() })

	parent := "projects/" + project + "/locations/us-central1"
	gwID := uniquename.New("sdk-gw")
	gwOp, err := svc.Projects.Locations.Gateways.Create(parent, &apigateway.ApigatewayGateway{ApiConfig: configName}).GatewayId(gwID).Do()
	require.NoError(t, err)
	awaitAPIGatewayLRO(t, svc, gwOp)
	gw, err := svc.Projects.Locations.Gateways.Get(parent + "/gateways/" + gwID).Do()
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = svc.Projects.Locations.Gateways.Delete(gw.Name).Do() })
	return gw
}

type apigwAnswer struct {
	status int
	body   string
	echo   apigwEcho
}

// callGateway sends a request to https://<defaultHostname><pathAndQuery>,
// reaching the simulator's front end the way a resolver that maps the
// hostname to it would.
func callGateway(t *testing.T, hostname, method, pathAndQuery string, header http.Header) apigwAnswer {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, baseURL+pathAndQuery, nil)
	require.NoError(t, err)
	req.Host = hostname
	for name, values := range header {
		req.Header[name] = values
	}
	resp, err := rawClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	answer := apigwAnswer{status: resp.StatusCode, body: string(body)}
	_ = json.Unmarshal(body, &answer.echo)
	return answer
}

func idTokenClaims(t *testing.T, authorization string) map[string]any {
	t.Helper()
	token, ok := strings.CutPrefix(authorization, "Bearer ")
	require.True(t, ok, "the backend received %q, not a bearer token", authorization)
	parts := strings.Split(token, ".")
	require.Len(t, parts, 3)
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	var claims map[string]any
	require.NoError(t, json.Unmarshal(payload, &claims))
	return claims
}

// A gateway routes by its config's OpenAPI paths, translates each path as
// its backend's path_translation says, and calls the backend with an ID
// token for the config's service account, the caller's Authorization moved
// to X-Forwarded-Authorization; requests no operation names get ESPv2's
// local replies.
func TestAPIGateway_GatewayServesItsConfig(t *testing.T) {
	t.Parallel()
	backend := startAPIGatewayEchoBackend(t)
	unreachable, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	closedAddress := unreachable.Addr().String()
	require.NoError(t, unreachable.Close())
	document := fmt.Sprintf(`swagger: "2.0"
info: {title: served, version: "1.0.0"}
x-google-backend:
  address: %[1]s/base
paths:
  /items:
    get: {operationId: listItems, responses: {"200": {description: ok}}}
  /hello/{name}:
    get:
      operationId: hello
      x-google-backend: {address: %[1]s/helloGET}
      responses: {"200": {description: ok}}
  /files/{path=**}:
    get:
      operationId: files
      x-google-backend: {address: %[1]s/files, path_translation: APPEND_PATH_TO_ADDRESS, disable_auth: true}
      responses: {"200": {description: ok}}
  /slow:
    get:
      operationId: slow
      x-google-backend: {address: %[1]s/slow, deadline: 1.0}
      responses: {"200": {description: ok}}
  /down:
    get:
      operationId: down
      x-google-backend: {address: "http://%[2]s"}
      responses: {"200": {description: ok}}
`, backend.URL, closedAddress)
	account := "apigw-sdk@test-project.iam.gserviceaccount.com"
	gw := deployAPIGatewayConfig(t, apigatewayService(t), document, account)
	assert.Regexp(t, regexp.MustCompile(`^sdk-gw-[0-9a-z-]+-[0-9a-z]{18}\.uc\.gateway\.dev$`), gw.DefaultHostname)

	answer := callGateway(t, gw.DefaultHostname, http.MethodGet, "/items?page=2", http.Header{"Authorization": {"Bearer caller"}})
	require.Equal(t, http.StatusOK, answer.status, answer.body)
	assert.Equal(t, "/base/items?page=2", answer.echo.URI, "a top-level backend appends the request path to its address")
	assert.Equal(t, "Bearer caller", answer.echo.Forwarded)
	claims := idTokenClaims(t, answer.echo.Authorization)
	assert.Equal(t, backend.URL+"/base", claims["aud"], "the ID token's audience defaults to the backend address")
	assert.Equal(t, account, claims["email"])

	answer = callGateway(t, gw.DefaultHostname, http.MethodGet, "/hello/world/", nil)
	require.Equal(t, http.StatusOK, answer.status, answer.body)
	assert.Equal(t, "/helloGET?name=world", answer.echo.URI, "an operation backend's constant address turns path parameters into query parameters")
	assert.Empty(t, answer.echo.Forwarded)

	answer = callGateway(t, gw.DefaultHostname, http.MethodGet, "/files/a/b%20c.txt", nil)
	require.Equal(t, http.StatusOK, answer.status, answer.body)
	assert.Equal(t, "/files/files/a/b%20c.txt", answer.echo.URI)
	assert.Empty(t, answer.echo.Authorization, "disable_auth sends no ID token")

	answer = callGateway(t, gw.DefaultHostname, http.MethodGet, "/nowhere", nil)
	assert.Equal(t, http.StatusNotFound, answer.status)
	assert.JSONEq(t, `{"code":404,"message":"The current request is not defined by this API."}`, answer.body)

	answer = callGateway(t, gw.DefaultHostname, http.MethodPost, "/items", nil)
	assert.Equal(t, http.StatusMethodNotAllowed, answer.status)
	assert.JSONEq(t, `{"code":405,"message":"The current request is matched to the defined url template \"/items\" but its http method is not allowed"}`, answer.body)

	answer = callGateway(t, gw.DefaultHostname, http.MethodGet, "/slow", nil)
	assert.Equal(t, http.StatusGatewayTimeout, answer.status)
	assert.JSONEq(t, `{"code":504,"message":"upstream request timeout"}`, answer.body)

	answer = callGateway(t, gw.DefaultHostname, http.MethodGet, "/down", nil)
	assert.Equal(t, http.StatusServiceUnavailable, answer.status)
	assert.Contains(t, answer.body, "upstream connect error or disconnect/reset before headers")
}

// An operation that requires a JWT admits a token its provider signed for
// an allowed audience and forwards the payload in X-Apigateway-Api-Userinfo;
// one that requires an API key refuses a caller without one, and every key,
// since no API Keys API issues one here.
func TestAPIGateway_GatewayAuthenticatesCallers(t *testing.T) {
	t.Parallel()
	backend := startAPIGatewayEchoBackend(t)
	issuer := startAPIGatewayIssuer(t)
	document := fmt.Sprintf(`swagger: "2.0"
info: {title: secured, version: "1.0.0"}
x-google-backend: {address: %[1]s, disable_auth: true}
securityDefinitions:
  idp:
    type: oauth2
    authorizationUrl: ""
    flow: implicit
    x-google-issuer: https://idp.example
    x-google-jwks_uri: %[2]s
    x-google-audiences: api-clients
  api_key: {type: apiKey, name: key, in: query}
paths:
  /secure:
    get:
      operationId: secure
      security: [{idp: []}]
      responses: {"200": {description: ok}}
  /keyed:
    get:
      operationId: keyed
      security: [{api_key: []}]
      responses: {"200": {description: ok}}
`, backend.URL, issuer.jwksURI)
	gw := deployAPIGatewayConfig(t, apigatewayService(t), document, "")
	now := time.Now().Unix()
	valid := map[string]any{"iss": "https://idp.example", "aud": "api-clients", "sub": "user-1", "exp": now + 600}

	answer := callGateway(t, gw.DefaultHostname, http.MethodGet, "/secure", nil)
	assert.Equal(t, http.StatusUnauthorized, answer.status)
	assert.JSONEq(t, `{"code":401,"message":"Jwt is missing"}`, answer.body)

	other := map[string]any{"iss": "https://other.example", "aud": "api-clients", "exp": now + 600}
	answer = callGateway(t, gw.DefaultHostname, http.MethodGet, "/secure", http.Header{"Authorization": {"Bearer " + issuer.sign(t, other)}})
	assert.JSONEq(t, `{"code":401,"message":"Jwt issuer is not configured"}`, answer.body)

	wrongAudience := map[string]any{"iss": "https://idp.example", "aud": "someone-else", "exp": now + 600}
	answer = callGateway(t, gw.DefaultHostname, http.MethodGet, "/secure", http.Header{"Authorization": {"Bearer " + issuer.sign(t, wrongAudience)}})
	assert.Equal(t, http.StatusForbidden, answer.status)
	assert.JSONEq(t, `{"code":403,"message":"Audiences in Jwt are not allowed"}`, answer.body)

	expired := map[string]any{"iss": "https://idp.example", "aud": "api-clients", "exp": now - 60}
	answer = callGateway(t, gw.DefaultHostname, http.MethodGet, "/secure", http.Header{"Authorization": {"Bearer " + issuer.sign(t, expired)}})
	assert.JSONEq(t, `{"code":401,"message":"Jwt is expired"}`, answer.body)

	forged := issuer.sign(t, valid)
	forged = forged[:strings.LastIndex(forged, ".")+1] + base64.RawURLEncoding.EncodeToString([]byte("not the signature"))
	answer = callGateway(t, gw.DefaultHostname, http.MethodGet, "/secure", http.Header{"Authorization": {"Bearer " + forged}})
	assert.JSONEq(t, `{"code":401,"message":"Jwt verification fails"}`, answer.body)

	answer = callGateway(t, gw.DefaultHostname, http.MethodGet, "/secure?access_token="+issuer.sign(t, valid), nil)
	require.Equal(t, http.StatusOK, answer.status, answer.body)
	userInfo, err := base64.RawURLEncoding.DecodeString(answer.echo.UserInfo)
	require.NoError(t, err)
	assert.Contains(t, string(userInfo), `"sub":"user-1"`)

	answer = callGateway(t, gw.DefaultHostname, http.MethodGet, "/keyed", nil)
	assert.Equal(t, http.StatusUnauthorized, answer.status)
	assert.JSONEq(t, `{"code":401,"message":"UNAUTHENTICATED: Method doesn't allow unregistered callers (callers without established identity). Please use API Key or other form of API consumer identity to call this API."}`, answer.body)
	answer = callGateway(t, gw.DefaultHostname, http.MethodGet, "/keyed?key=AIzaNotIssued", nil)
	assert.Equal(t, http.StatusBadRequest, answer.status)
	assert.JSONEq(t, `{"code":400,"message":"INVALID_ARGUMENT: API key not valid. Please pass a valid API key."}`, answer.body)
}

// A gateway reaches a private Cloud Run service with an ID token for the
// config's service account, which the service admits once the account holds
// roles/run.invoker on it.
func TestAPIGateway_GatewayInvokesACloudRunService(t *testing.T) {
	t.Parallel()
	client := newServicesClient(t)
	svc := createInvokableServiceIn(t, client, "projects/test-project/locations/us-central1", "gw-backend", echoService())
	account := createServiceAccount(t, "test-project", uniquename.New("sdk-gw-sa"))
	document := fmt.Sprintf(`swagger: "2.0"
info: {title: run, version: "1.0.0"}
x-google-backend: {address: %s}
paths:
  /greet:
    get: {operationId: greet, responses: {"200": {description: ok}}}
`, svc.Uri)
	gw := deployAPIGatewayConfig(t, apigatewayService(t), document, account)

	answer := callGateway(t, gw.DefaultHostname, http.MethodGet, "/greet", nil)
	assert.Equal(t, http.StatusForbidden, answer.status, "the service refuses an account it does not admit: %s", answer.body)

	grantOnService(t, client, svc.Name, "roles/run.invoker", "serviceAccount:"+account, nil)
	answer = callGateway(t, gw.DefaultHostname, http.MethodGet, "/greet", nil)
	require.Equal(t, http.StatusOK, answer.status, answer.body)
	assert.Equal(t, "GET /greet", answer.body)
}

// A config whose document the gateway cannot serve fails: its create
// operation ends in an error and the config stays FAILED.
func TestAPIGateway_ConfigWithAnInvalidDocumentFails(t *testing.T) {
	t.Parallel()
	svc := apigatewayService(t)
	apiID := uniquename.New("sdk-gw-bad")
	apiOp, err := svc.Projects.Locations.Apis.Create("projects/test-project/locations/global", &apigateway.ApigatewayApi{}).ApiId(apiID).Do()
	require.NoError(t, err)
	awaitAPIGatewayLRO(t, svc, apiOp)
	apiName := "projects/test-project/locations/global/apis/" + apiID
	t.Cleanup(func() { _, _ = svc.Projects.Locations.Apis.Delete(apiName).Do() })

	document := "swagger: \"2.0\"\ninfo: {title: bad, version: \"1\"}\npaths:\n  /a/{b}c:\n    get: {responses: {\"200\": {description: ok}}}\n"
	op, err := svc.Projects.Locations.Apis.Configs.Create(apiName, &apigateway.ApigatewayApiConfig{
		OpenapiDocuments: apigwDocuments(document),
	}).ApiConfigId("bad").Do()
	require.NoError(t, err)
	settled := awaitLRO(t, op.Name,
		func() (*apigateway.ApigatewayOperation, error) {
			return svc.Projects.Locations.Operations.Get(op.Name).Do()
		},
		func(o *apigateway.ApigatewayOperation) bool { return o.Done })
	require.NotNil(t, settled.Error)
	assert.Contains(t, settled.Error.Message, "mixes a parameter and literal characters")
	config, err := svc.Projects.Locations.Apis.Configs.Get(apiName + "/configs/bad").Do()
	require.NoError(t, err)
	assert.Equal(t, "FAILED", config.State)
	t.Cleanup(func() { _, _ = svc.Projects.Locations.Apis.Configs.Delete(config.Name).Do() })

	_, err = svc.Projects.Locations.Gateways.Create("projects/test-project/locations/us-central1", &apigateway.ApigatewayGateway{
		ApiConfig: config.Name,
	}).GatewayId(uniquename.New("sdk-gw-bad")).Do()
	require.Error(t, err, "a gateway cannot deploy a FAILED config")
}

// API Gateway v1beta publishes gatewayConfig.backendConfig, the account a
// gateway authenticates to its backends as, which v1 does not; a gateway
// serving a config made over v1beta mints its backend ID tokens for that
// account.
func TestAPIGateway_V1BetaBackendConfigNamesTheBackendAccount(t *testing.T) {
	t.Parallel()
	beta, err := apigatewaybeta.NewService(ctx, option.WithEndpoint(baseURL), option.WithTokenSource(simTokenSource()))
	require.NoError(t, err)
	backend := startAPIGatewayEchoBackend(t)
	account := "apigw-beta@test-project.iam.gserviceaccount.com"
	document := fmt.Sprintf("swagger: \"2.0\"\ninfo: {title: beta, version: \"1\"}\nx-google-backend: {address: %s}\npaths:\n  /who:\n    get: {operationId: who, responses: {\"200\": {description: ok}}}\n", backend.URL)

	apiID := uniquename.New("sdk-gw-beta")
	apiName := "projects/test-project/locations/global/apis/" + apiID
	op, err := beta.Projects.Locations.Apis.Create("projects/test-project/locations/global", &apigatewaybeta.ApigatewayApi{}).ApiId(apiID).Do()
	require.NoError(t, err)
	awaitAPIGatewayBetaLRO(t, beta, op)
	t.Cleanup(func() { _, _ = beta.Projects.Locations.Apis.Delete(apiName).Do() })
	op, err = beta.Projects.Locations.Apis.Configs.Create(apiName, &apigatewaybeta.ApigatewayApiConfig{
		GatewayConfig: &apigatewaybeta.ApigatewayGatewayConfig{BackendConfig: &apigatewaybeta.ApigatewayBackendConfig{GoogleServiceAccount: account}},
		OpenapiDocuments: []*apigatewaybeta.ApigatewayApiConfigOpenApiDocument{{Document: &apigatewaybeta.ApigatewayApiConfigFile{
			Path: "openapi.yaml", Contents: base64.StdEncoding.EncodeToString([]byte(document)),
		}}},
	}).ApiConfigId("v1").Do()
	require.NoError(t, err)
	settled := awaitAPIGatewayBetaLRO(t, beta, op)
	assert.Contains(t, string(settled.Metadata), "google.cloud.apigateway.v1beta.OperationMetadata")
	configName := apiName + "/configs/v1"
	t.Cleanup(func() { _, _ = beta.Projects.Locations.Apis.Configs.Delete(configName).Do() })

	betaConfig, err := beta.Projects.Locations.Apis.Configs.Get(configName).Do()
	require.NoError(t, err)
	require.NotNil(t, betaConfig.GatewayConfig)
	assert.Equal(t, account, betaConfig.GatewayConfig.BackendConfig.GoogleServiceAccount)
	token, err := simTokenSource().Token()
	require.NoError(t, err)
	v1Read, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/"+configName, nil)
	require.NoError(t, err)
	token.SetAuthHeader(v1Read)
	raw, err := rawClient.Do(v1Read)
	require.NoError(t, err)
	defer raw.Body.Close()
	v1Body, err := io.ReadAll(raw.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, raw.StatusCode, string(v1Body))
	assert.Contains(t, string(v1Body), `"name":"`+configName+`"`)
	assert.NotContains(t, string(v1Body), "gatewayConfig", "v1 publishes no gatewayConfig")

	op, err = beta.Projects.Locations.Gateways.Create("projects/test-project/locations/us-central1", &apigatewaybeta.ApigatewayGateway{
		ApiConfig: configName,
	}).GatewayId(apiID).Do()
	require.NoError(t, err)
	awaitAPIGatewayBetaLRO(t, beta, op)
	gw, err := beta.Projects.Locations.Gateways.Get("projects/test-project/locations/us-central1/gateways/" + apiID).Do()
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = beta.Projects.Locations.Gateways.Delete(gw.Name).Do() })

	answer := callGateway(t, gw.DefaultHostname, http.MethodGet, "/who", nil)
	require.Equal(t, http.StatusOK, answer.status, answer.body)
	assert.Equal(t, account, idTokenClaims(t, answer.echo.Authorization)["email"])

	op, err = beta.Projects.Locations.Apis.Patch(apiName, &apigatewaybeta.ApigatewayApi{DisplayName: "renamed api"}).UpdateMask("displayName").Do()
	require.NoError(t, err)
	awaitAPIGatewayBetaLRO(t, beta, op)
	op, err = beta.Projects.Locations.Apis.Configs.Patch(configName, &apigatewaybeta.ApigatewayApiConfig{Labels: map[string]string{"stage": "beta"}}).UpdateMask("labels").Do()
	require.NoError(t, err)
	awaitAPIGatewayBetaLRO(t, beta, op)
	op, err = beta.Projects.Locations.Gateways.Patch(gw.Name, &apigatewaybeta.ApigatewayGateway{DisplayName: "renamed gateway"}).UpdateMask("displayName").Do()
	require.NoError(t, err)
	awaitAPIGatewayBetaLRO(t, beta, op)
	api, err := beta.Projects.Locations.Apis.Get(apiName).Do()
	require.NoError(t, err)
	assert.Equal(t, "renamed api", api.DisplayName)
	patched, err := beta.Projects.Locations.Apis.Configs.Get(configName).Do()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"stage": "beta"}, patched.Labels)
	gw, err = beta.Projects.Locations.Gateways.Get(gw.Name).Do()
	require.NoError(t, err)
	assert.Equal(t, "renamed gateway", gw.DisplayName)

	_, err = beta.Projects.Locations.Operations.Delete(op.Name).Do()
	require.NoError(t, err)
	_, err = beta.Projects.Locations.Operations.Get(op.Name).Do()
	var gone *googleapi.Error
	require.ErrorAs(t, err, &gone)
	assert.Equal(t, http.StatusNotFound, gone.Code, "a deleted operation is gone")
}

func awaitAPIGatewayBetaLRO(t *testing.T, svc *apigatewaybeta.Service, op *apigatewaybeta.ApigatewayOperation) *apigatewaybeta.ApigatewayOperation {
	t.Helper()
	settled := awaitLRO(t, op.Name,
		func() (*apigatewaybeta.ApigatewayOperation, error) {
			return svc.Projects.Locations.Operations.Get(op.Name).Do()
		},
		func(o *apigatewaybeta.ApigatewayOperation) bool { return o.Done })
	require.Nil(t, settled.Error, "operation %s finished with an error", op.Name)
	return settled
}

// An API and an API config each hold an IAM policy of their own, read and
// written through either API version.
func TestAPIGateway_APIAndConfigIAMPolicies(t *testing.T) {
	t.Parallel()
	svc := apigatewayService(t)
	beta, err := apigatewaybeta.NewService(ctx, option.WithEndpoint(baseURL), option.WithTokenSource(simTokenSource()))
	require.NoError(t, err)
	apiID := uniquename.New("sdk-gw-iam")
	apiName := "projects/test-project/locations/global/apis/" + apiID
	op, err := svc.Projects.Locations.Apis.Create("projects/test-project/locations/global", &apigateway.ApigatewayApi{}).ApiId(apiID).Do()
	require.NoError(t, err)
	awaitAPIGatewayLRO(t, svc, op)
	t.Cleanup(func() { _, _ = svc.Projects.Locations.Apis.Delete(apiName).Do() })
	op, err = svc.Projects.Locations.Apis.Configs.Create(apiName, &apigateway.ApigatewayApiConfig{
		OpenapiDocuments: apigwDocuments(apigwHealthDocument),
	}).ApiConfigId("v1").Do()
	require.NoError(t, err)
	awaitAPIGatewayLRO(t, svc, op)
	configName := apiName + "/configs/v1"
	t.Cleanup(func() { _, _ = svc.Projects.Locations.Apis.Configs.Delete(configName).Do() })

	viewer := "serviceAccount:apigw-viewer@test-project.iam.gserviceaccount.com"
	set, err := svc.Projects.Locations.Apis.SetIamPolicy(apiName, &apigateway.ApigatewaySetIamPolicyRequest{Policy: &apigateway.ApigatewayPolicy{
		Bindings: []*apigateway.ApigatewayBinding{{Role: "roles/apigateway.viewer", Members: []string{viewer}}},
	}}).Do()
	require.NoError(t, err)
	require.NotEmpty(t, set.Etag)
	got, err := beta.Projects.Locations.Apis.GetIamPolicy(apiName).Do()
	require.NoError(t, err)
	require.Len(t, got.Bindings, 1)
	assert.Equal(t, []string{viewer}, got.Bindings[0].Members)
	assert.Equal(t, set.Etag, got.Etag)

	configPolicy, err := svc.Projects.Locations.Apis.Configs.GetIamPolicy(configName).Do()
	require.NoError(t, err)
	assert.Empty(t, configPolicy.Bindings, "a config's policy is its own, not its API's")
	_, err = beta.Projects.Locations.Apis.Configs.SetIamPolicy(configName, &apigatewaybeta.ApigatewaySetIamPolicyRequest{Policy: &apigatewaybeta.ApigatewayPolicy{
		Bindings: []*apigatewaybeta.ApigatewayBinding{{Role: "roles/apigateway.viewer", Members: []string{viewer}}},
		Etag:     configPolicy.Etag,
	}}).Do()
	require.NoError(t, err)
	held, err := svc.Projects.Locations.Apis.Configs.TestIamPermissions(configName, &apigateway.ApigatewayTestIamPermissionsRequest{
		Permissions: []string{"apigateway.apiconfigs.get"},
	}).Do()
	require.NoError(t, err)
	assert.Equal(t, []string{"apigateway.apiconfigs.get"}, held.Permissions, "the caller owns the project")
}

// API Gateway's locations are global, where APIs and configs live, and the
// regions that serve gateways.
func TestAPIGateway_Locations(t *testing.T) {
	t.Parallel()
	beta, err := apigatewaybeta.NewService(ctx, option.WithEndpoint(baseURL), option.WithTokenSource(simTokenSource()))
	require.NoError(t, err)
	list, err := beta.Projects.Locations.List("projects/test-project").Do()
	require.NoError(t, err)
	var ids []string
	for _, location := range list.Locations {
		ids = append(ids, location.LocationId)
	}
	assert.Contains(t, ids, "global")
	assert.Contains(t, ids, "us-central1")
	location, err := beta.Projects.Locations.Get("projects/test-project/locations/europe-west1").Do()
	require.NoError(t, err)
	assert.Equal(t, "projects/test-project/locations/europe-west1", location.Name)
}

// A push subscription whose endpoint is a gateway's host delivers through
// the gateway, which Google reaches inside its own network: the backend
// receives the push at the path the gateway translates it to.
func TestAPIGateway_PubSubPushReachesTheGateway(t *testing.T) {
	t.Parallel()
	bodies := make(chan string, 4)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies <- r.Method + " " + r.RequestURI + " " + string(raw)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(backend.Close)
	document := fmt.Sprintf("swagger: \"2.0\"\ninfo: {title: push, version: \"1\"}\nx-google-backend: {address: %s/in, disable_auth: true}\npaths:\n  /push:\n    post: {operationId: push, responses: {\"204\": {description: ok}}}\n", backend.URL)
	gw := deployAPIGatewayConfig(t, apigatewayService(t), document, "")

	svc := pubsubService(t)
	topicName := "projects/test-project/topics/" + uniquename.New("gw-push")
	subName := "projects/test-project/subscriptions/" + uniquename.New("gw-push")
	_, err := svc.Projects.Topics.Create(topicName, &pubsub.Topic{}).Do()
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = svc.Projects.Topics.Delete(topicName).Do() })
	_, err = svc.Projects.Subscriptions.Create(subName, &pubsub.Subscription{
		Topic:      topicName,
		PushConfig: &pubsub.PushConfig{PushEndpoint: "https://" + gw.DefaultHostname + "/push"},
	}).Do()
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = svc.Projects.Subscriptions.Delete(subName).Do() })

	_, err = svc.Projects.Topics.Publish(topicName, &pubsub.PublishRequest{Messages: []*pubsub.PubsubMessage{
		{Data: base64.StdEncoding.EncodeToString([]byte("through the gateway"))},
	}}).Do()
	require.NoError(t, err)
	select {
	case got := <-bodies:
		assert.True(t, strings.HasPrefix(got, "POST /in/push "), got)
		assert.Contains(t, got, base64.StdEncoding.EncodeToString([]byte("through the gateway")))
	case <-time.After(20 * time.Second):
		t.Fatal("the push never reached the backend")
	}
}
