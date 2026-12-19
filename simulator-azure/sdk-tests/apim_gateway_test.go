package azure_sdk_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/apimanagement/armapimanagement"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
)

// apimEcho is what the backend saw of a forwarded request.
type apimEcho struct {
	Method string              `json:"method"`
	Path   string              `json:"path"`
	Query  string              `json:"query"`
	Header map[string][]string `json:"header"`
	Body   string              `json:"body"`
}

func apimEchoBackend(t *testing.T) *httptest.Server {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Backend", "echo")
		_ = json.NewEncoder(w).Encode(apimEcho{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Header: r.Header, Body: string(body)})
	}))
	t.Cleanup(backend.Close)
	return backend
}

func apimGatewayCall(t *testing.T, method, url, key string, header http.Header, body string) (*http.Response, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	require.NoError(t, err)
	for name, values := range header {
		req.Header[name] = values
	}
	if key != "" {
		req.Header.Set("Ocp-Apim-Subscription-Key", key)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp, b
}

// TestAzureAPIM_GatewayServesPolicies calls a service's gatewayUrl as a
// consumer does: the gateway admits a subscription key, matches the
// operation, runs the global, product, API and operation policies, and
// forwards to the API's backend.
func TestAzureAPIM_GatewayServesPolicies(t *testing.T) {
	t.Parallel()
	rg := uniquename.New("apim-gw-rg")
	ensureRG(t, rg)
	service := uniquename.New("sdk-apim-gw")
	backend := apimEchoBackend(t)
	opts := clientOpts()
	cred := &clientCredential{}

	services, err := armapimanagement.NewServiceClient(subscriptionID, cred, opts)
	require.NoError(t, err)
	poller, err := services.BeginCreateOrUpdate(ctx, rg, service, armapimanagement.ServiceResource{
		Location:   to.Ptr("eastus"),
		SKU:        &armapimanagement.ServiceSKUProperties{Name: to.Ptr(armapimanagement.SKUTypeDeveloper), Capacity: to.Ptr[int32](1)},
		Properties: &armapimanagement.ServiceProperties{PublisherEmail: to.Ptr("owner@contoso.test"), PublisherName: to.Ptr("Contoso")},
	}, nil)
	require.NoError(t, err)
	svc, err := poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	gatewayURL := *svc.Properties.GatewayURL

	namedValues, err := armapimanagement.NewNamedValueClient(subscriptionID, cred, opts)
	require.NoError(t, err)
	nvPoller, err := namedValues.BeginCreateOrUpdate(ctx, rg, service, "greeting", armapimanagement.NamedValueCreateContract{
		Properties: &armapimanagement.NamedValueCreateContractProperties{DisplayName: to.Ptr("greeting"), Value: to.Ptr("hello")},
	}, nil)
	require.NoError(t, err)
	_, err = nvPoller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	apis, err := armapimanagement.NewAPIClient(subscriptionID, cred, opts)
	require.NoError(t, err)
	// Address the first revision as terraform-provider-azurerm does: it is the
	// current one, so it is the API "echo" itself.
	apiPoller, err := apis.BeginCreateOrUpdate(ctx, rg, service, "echo;rev=1", armapimanagement.APICreateOrUpdateParameter{
		Properties: &armapimanagement.APICreateOrUpdateProperties{
			DisplayName:          to.Ptr("Echo"),
			Path:                 to.Ptr("echo"),
			ServiceURL:           to.Ptr(backend.URL + "/base"),
			Protocols:            []*armapimanagement.Protocol{to.Ptr(armapimanagement.ProtocolHTTP), to.Ptr(armapimanagement.ProtocolHTTPS)},
			SubscriptionRequired: to.Ptr(true),
		},
	}, nil)
	require.NoError(t, err)
	_, err = apiPoller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	api, err := apis.Get(ctx, rg, service, "echo", nil)
	require.NoError(t, err)
	assert.Equal(t, "echo", *api.Name)
	assert.Equal(t, "1", *api.Properties.APIRevision)
	assert.True(t, *api.Properties.IsCurrent)

	operations, err := armapimanagement.NewAPIOperationClient(subscriptionID, cred, opts)
	require.NoError(t, err)
	addOperation := func(id, method, template string, params []string, responses []*armapimanagement.ResponseContract) {
		var templateParams []*armapimanagement.ParameterContract
		for _, p := range params {
			templateParams = append(templateParams, &armapimanagement.ParameterContract{Name: to.Ptr(p), Type: to.Ptr("string"), Required: to.Ptr(true)})
		}
		_, err := operations.CreateOrUpdate(ctx, rg, service, "echo", id, armapimanagement.OperationContract{
			Properties: &armapimanagement.OperationContractProperties{
				DisplayName: to.Ptr(id), Method: to.Ptr(method), URLTemplate: to.Ptr(template),
				TemplateParameters: templateParams, Responses: responses,
			},
		}, nil)
		require.NoError(t, err)
	}
	addOperation("get-user", "GET", "/users/{id}", []string{"id"}, nil)
	addOperation("create-item", "POST", "/items", nil, nil)
	addOperation("search", "GET", "/search?term={term}", []string{"term"}, nil)
	addOperation("mocked", "GET", "/mocked", nil, []*armapimanagement.ResponseContract{{
		StatusCode: to.Ptr[int32](200),
		Representations: []*armapimanagement.RepresentationContract{{
			ContentType: to.Ptr("application/json"),
			Examples:    map[string]*armapimanagement.ParameterExampleContract{"default": {Value: map[string]any{"mocked": true}}},
		}},
	}})

	products, err := armapimanagement.NewProductClient(subscriptionID, cred, opts)
	require.NoError(t, err)
	_, err = products.CreateOrUpdate(ctx, rg, service, "starter", armapimanagement.ProductContract{
		Properties: &armapimanagement.ProductContractProperties{
			DisplayName: to.Ptr("Starter"), State: to.Ptr(armapimanagement.ProductStatePublished), SubscriptionRequired: to.Ptr(true),
		},
	}, nil)
	require.NoError(t, err)
	productAPIs, err := armapimanagement.NewProductAPIClient(subscriptionID, cred, opts)
	require.NoError(t, err)
	_, err = productAPIs.CreateOrUpdate(ctx, rg, service, "starter", "echo", nil)
	require.NoError(t, err)

	subscriptions, err := armapimanagement.NewSubscriptionClient(subscriptionID, cred, opts)
	require.NoError(t, err)
	_, err = subscriptions.CreateOrUpdate(ctx, rg, service, "starter-sub", armapimanagement.SubscriptionCreateParameters{
		Properties: &armapimanagement.SubscriptionCreateParameterProperties{DisplayName: to.Ptr("Starter"), Scope: to.Ptr("/products/starter")},
	}, nil)
	require.NoError(t, err)
	secrets, err := subscriptions.ListSecrets(ctx, rg, service, "starter-sub", nil)
	require.NoError(t, err)
	productKey := *secrets.PrimaryKey
	_, err = subscriptions.CreateOrUpdate(ctx, rg, service, "all-apis", armapimanagement.SubscriptionCreateParameters{
		Properties: &armapimanagement.SubscriptionCreateParameterProperties{
			DisplayName: to.Ptr("All APIs"), Scope: to.Ptr("/apis"), PrimaryKey: to.Ptr("all-apis-primary-key-0123456789ab"),
		},
	}, nil)
	require.NoError(t, err)
	allAPIs, err := subscriptions.Get(ctx, rg, service, "all-apis", nil)
	require.NoError(t, err)
	assert.Nil(t, allAPIs.Properties.PrimaryKey, "GET never fills a subscription's keys")
	allSecrets, err := subscriptions.ListSecrets(ctx, rg, service, "all-apis", nil)
	require.NoError(t, err)
	assert.Equal(t, "all-apis-primary-key-0123456789ab", *allSecrets.PrimaryKey)

	rawxml := to.Ptr(armapimanagement.PolicyContentFormatRawxml)
	global, err := armapimanagement.NewPolicyClient(subscriptionID, cred, opts)
	require.NoError(t, err)
	_, err = global.CreateOrUpdate(ctx, rg, service, armapimanagement.PolicyIDNamePolicy, armapimanagement.PolicyContract{
		Properties: &armapimanagement.PolicyContractProperties{Format: rawxml, Value: to.Ptr(`<policies>
  <inbound><set-header name="X-Global" exists-action="override"><value>global</value></set-header></inbound>
  <backend><forward-request /></backend>
  <outbound />
  <on-error><set-header name="ErrorSource" exists-action="override"><value>@(context.LastError.Source + "/" + context.LastError.Reason)</value></set-header></on-error>
</policies>`)},
	}, nil)
	require.NoError(t, err)

	productPolicies, err := armapimanagement.NewProductPolicyClient(subscriptionID, cred, opts)
	require.NoError(t, err)
	_, err = productPolicies.CreateOrUpdate(ctx, rg, service, "starter", armapimanagement.PolicyIDNamePolicy, armapimanagement.PolicyContract{
		Properties: &armapimanagement.PolicyContractProperties{Format: rawxml, Value: to.Ptr(`<policies>
  <inbound><base /><set-header name="X-Product" exists-action="override"><value>@(context.Product.Name)</value></set-header></inbound>
</policies>`)},
	}, nil)
	require.NoError(t, err)

	apiPolicies, err := armapimanagement.NewAPIPolicyClient(subscriptionID, cred, opts)
	require.NoError(t, err)
	apiPolicy := `<policies>
  <inbound>
    <base />
    <set-header name="X-Greeting" exists-action="override"><value>{{greeting}}</value></set-header>
    <set-header name="X-Caller" exists-action="override"><value>@(context.Request.Headers.GetValueOrDefault("User-Agent", "none") + " from " + context.Request.OriginalUrl.Host)</value></set-header>
    <set-query-parameter name="api" exists-action="override"><value>@(context.Api.Name)</value></set-query-parameter>
  </inbound>
  <outbound>
    <base />
    <set-header name="X-Backend-Status" exists-action="override"><value>@(context.Response.StatusCode.ToString())</value></set-header>
  </outbound>
</policies>`
	_, err = apiPolicies.CreateOrUpdate(ctx, rg, service, "echo", armapimanagement.PolicyIDNamePolicy, armapimanagement.PolicyContract{
		Properties: &armapimanagement.PolicyContractProperties{Format: rawxml, Value: to.Ptr(apiPolicy)},
	}, nil)
	require.NoError(t, err)
	rendered, err := apiPolicies.Get(ctx, rg, service, "echo", armapimanagement.PolicyIDNamePolicy, &armapimanagement.APIPolicyClientGetOptions{Format: to.Ptr(armapimanagement.PolicyExportFormatRawxml)})
	require.NoError(t, err)
	assert.Equal(t, apiPolicy, *rendered.Properties.Value)
	asXML, err := apiPolicies.Get(ctx, rg, service, "echo", armapimanagement.PolicyIDNamePolicy, nil)
	require.NoError(t, err)
	assert.Contains(t, *asXML.Properties.Value, `GetValueOrDefault(&quot;User-Agent&quot;, &quot;none&quot;)`)

	opPolicies, err := armapimanagement.NewAPIOperationPolicyClient(subscriptionID, cred, opts)
	require.NoError(t, err)
	setOpPolicy := func(op, value string) {
		_, err := opPolicies.CreateOrUpdate(ctx, rg, service, "echo", op, armapimanagement.PolicyIDNamePolicy, armapimanagement.PolicyContract{
			Properties: &armapimanagement.PolicyContractProperties{Format: rawxml, Value: to.Ptr(value)},
		}, nil)
		require.NoError(t, err)
	}
	setOpPolicy("get-user", `<policies>
  <inbound>
    <base />
    <choose>
      <when condition="@(context.Request.MatchedParameters["id"] == "0")">
        <return-response>
          <set-status code="404" reason="Not Found" />
          <set-header name="Content-Type" exists-action="override"><value>text/plain</value></set-header>
          <set-body>no such user</set-body>
        </return-response>
      </when>
    </choose>
    <rewrite-uri template="/people/{id}" />
  </inbound>
</policies>`)
	setOpPolicy("create-item", `<policies>
  <inbound>
    <base />
    <check-header name="X-Tenant" failed-check-httpcode="403" failed-check-error-message="Tenant not allowed" ignore-case="true">
      <value>contoso</value>
    </check-header>
    <set-body>@{ var body = context.Request.Body.As<string>(); return body.ToUpper(); }</set-body>
  </inbound>
</policies>`)
	setOpPolicy("mocked", `<policies><inbound><base /><mock-response status-code="200" content-type="application/json" /></inbound></policies>`)

	_, err = opPolicies.CreateOrUpdate(ctx, rg, service, "echo", "search", armapimanagement.PolicyIDNamePolicy, armapimanagement.PolicyContract{
		Properties: &armapimanagement.PolicyContractProperties{Format: rawxml, Value: to.Ptr(`<policies><inbound><rate-limit calls="5" renewal-period="60" /></inbound></policies>`)},
	}, nil)
	require.Error(t, err, "the gateway runs no rate-limit, so a document holding one is refused")
	assert.Contains(t, err.Error(), "ValidationError")

	t.Run("missing key", func(t *testing.T) {
		resp, body := apimGatewayCall(t, "GET", gatewayURL+"/echo/users/7", "", nil, "")
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode, string(body))
		assert.JSONEq(t, `{"statusCode":401,"message":"Access denied due to missing subscription key. Make sure to include subscription key when making requests to an API."}`, string(body))
		assert.Equal(t, `AzureApiManagementKey realm="`+gatewayURL+`/echo",name="Ocp-Apim-Subscription-Key",type="header"`, resp.Header.Get("WWW-Authenticate"))
		assert.Equal(t, "authorization/SubscriptionKeyNotFound", resp.Header.Get("ErrorSource"))
	})

	t.Run("invalid key", func(t *testing.T) {
		resp, body := apimGatewayCall(t, "GET", gatewayURL+"/echo/users/7", "not-a-key", nil, "")
		require.Equal(t, http.StatusUnauthorized, resp.StatusCode, string(body))
		assert.Contains(t, string(body), "Access denied due to invalid subscription key.")
		assert.Equal(t, "authorization/SubscriptionKeyInvalid", resp.Header.Get("ErrorSource"))
	})

	t.Run("no operation", func(t *testing.T) {
		resp, body := apimGatewayCall(t, "DELETE", gatewayURL+"/echo/users/7", productKey, nil, "")
		require.Equal(t, http.StatusNotFound, resp.StatusCode, string(body))
		assert.Equal(t, "configuration/OperationNotFound", resp.Header.Get("ErrorSource"))
	})

	t.Run("forwarded through every scope", func(t *testing.T) {
		resp, body := apimGatewayCall(t, "GET", gatewayURL+"/echo/users/7?x=1", productKey, http.Header{"User-Agent": {"sdk-test"}}, "")
		require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
		var echo apimEcho
		require.NoError(t, json.Unmarshal(body, &echo))
		assert.Equal(t, "/base/people/7", echo.Path)
		assert.Equal(t, "x=1&api=Echo", echo.Query)
		h := http.Header(echo.Header)
		assert.Equal(t, "global", h.Get("X-Global"))
		assert.Equal(t, "Starter", h.Get("X-Product"))
		assert.Equal(t, "hello", h.Get("X-Greeting"))
		assert.True(t, strings.HasPrefix(h.Get("X-Caller"), "sdk-test from "+service+".azure-api."), h.Get("X-Caller"))
		assert.NotEmpty(t, h.Get("X-Forwarded-For"))
		assert.Equal(t, "200", resp.Header.Get("X-Backend-Status"))
		assert.Equal(t, "echo", resp.Header.Get("X-Backend"))
	})

	t.Run("all-APIs key skips product policy", func(t *testing.T) {
		resp, body := apimGatewayCall(t, "GET", gatewayURL+"/echo/search?term=go&subscription-key=all-apis-primary-key-0123456789ab", "", nil, "")
		require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
		var echo apimEcho
		require.NoError(t, json.Unmarshal(body, &echo))
		assert.Equal(t, "/base/search", echo.Path)
		assert.Empty(t, http.Header(echo.Header).Get("X-Product"))
		assert.Equal(t, "global", http.Header(echo.Header).Get("X-Global"))
	})

	t.Run("return-response", func(t *testing.T) {
		resp, body := apimGatewayCall(t, "GET", gatewayURL+"/echo/users/0", productKey, nil, "")
		require.Equal(t, http.StatusNotFound, resp.StatusCode)
		assert.Equal(t, "no such user", string(body))
		assert.Empty(t, resp.Header.Get("X-Backend-Status"), "return-response skips outbound")
	})

	t.Run("check-header and set-body", func(t *testing.T) {
		resp, body := apimGatewayCall(t, "POST", gatewayURL+"/echo/items", productKey, nil, "payload")
		require.Equal(t, http.StatusForbidden, resp.StatusCode, string(body))
		assert.JSONEq(t, `{"statusCode":403,"message":"Tenant not allowed"}`, string(body))
		assert.Equal(t, "check-header/HeaderNotFound", resp.Header.Get("ErrorSource"))

		resp, body = apimGatewayCall(t, "POST", gatewayURL+"/echo/items", productKey, http.Header{"X-Tenant": {"Contoso"}}, "payload")
		require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
		var echo apimEcho
		require.NoError(t, json.Unmarshal(body, &echo))
		assert.Equal(t, "POST", echo.Method)
		assert.Equal(t, "PAYLOAD", echo.Body)
	})

	t.Run("mock-response", func(t *testing.T) {
		resp, body := apimGatewayCall(t, "GET", gatewayURL+"/echo/mocked", productKey, nil, "")
		require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
		assert.JSONEq(t, `{"mocked":true}`, string(body))
		assert.Equal(t, "application/json", resp.Header.Get("Content-Type"))
	})
}
