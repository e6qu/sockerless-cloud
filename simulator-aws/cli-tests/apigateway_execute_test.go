package aws_cli_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayExecuteCLI defines a MOCK method whose templates read the
// request, runs it with test-invoke-method, deploys it and calls the stage's
// endpoint, and tests a Cognito user pool authorizer with
// test-invoke-authorizer against a token the pool issued.
func TestAPIGatewayExecuteCLI(t *testing.T) {
	t.Parallel()
	var api struct {
		ID             string `json:"id"`
		RootResourceID string `json:"rootResourceId"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-rest-api", "--name", uniquename.New("cli-execute")))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", api.ID)) })
	var res struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-resource", "--rest-api-id", api.ID,
		"--parent-id", api.RootResourceID, "--path-part", "{name}"))), &res))

	runCLI(t, awsCLI("apigateway", "put-method", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--authorization-type", "NONE"))
	runCLI(t, awsCLI("apigateway", "put-integration", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--type", "MOCK", "--request-templates", `{"application/json":"{\"statusCode\": 200}"}`))
	runCLI(t, awsCLI("apigateway", "put-method-response", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--status-code", "200"))
	runCLI(t, awsCLI("apigateway", "put-integration-response", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--status-code", "200", "--response-templates",
		`{"application/json":"{\"hello\": \"$input.params('name')\", \"stage\": \"$context.stage\", \"tag\": \"$stageVariables.tag\"}"}`))

	var invoked struct {
		Status  int               `json:"status"`
		Body    string            `json:"body"`
		Headers map[string]string `json:"headers"`
		Log     string            `json:"log"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "test-invoke-method", "--rest-api-id", api.ID,
		"--resource-id", res.ID, "--http-method", "GET", "--path-with-query-string", "/ada", "--stage-variables", "tag=t1"))), &invoked))
	assert.Equal(t, 200, invoked.Status)
	assert.JSONEq(t, `{"hello":"ada","stage":"test-invoke-stage","tag":"t1"}`, invoked.Body)
	assert.Equal(t, "application/json", invoked.Headers["Content-Type"])
	assert.Contains(t, invoked.Log, "Method completed with status: 200")

	runCLI(t, awsCLI("apigateway", "create-deployment", "--rest-api-id", api.ID, "--stage-name", "beta", "--variables", "tag=b1"))
	proxy, err := url.Parse(baseURL)
	require.NoError(t, err)
	response, err := (&http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}).
		Get("http://" + api.ID + ".execute-api.us-east-1.amazonaws.com/beta/grace")
	require.NoError(t, err)
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.StatusCode, string(body))
	assert.JSONEq(t, `{"hello":"grace","stage":"beta","tag":"b1"}`, string(body))

	var pool struct {
		UserPool struct {
			ID  string `json:"Id"`
			Arn string `json:"Arn"`
		} `json:"UserPool"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("cognito-idp", "create-user-pool", "--pool-name", uniquename.New("cli-execute")))), &pool))
	t.Cleanup(func() { runCLIIgnore(awsCLI("cognito-idp", "delete-user-pool", "--user-pool-id", pool.UserPool.ID)) })
	var client struct {
		UserPoolClient struct {
			ClientID string `json:"ClientId"`
		} `json:"UserPoolClient"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("cognito-idp", "create-user-pool-client", "--user-pool-id", pool.UserPool.ID,
		"--client-name", "api", "--explicit-auth-flows", "ALLOW_ADMIN_USER_PASSWORD_AUTH", "ALLOW_REFRESH_TOKEN_AUTH"))), &client))
	runCLI(t, awsCLI("cognito-idp", "admin-create-user", "--user-pool-id", pool.UserPool.ID, "--username", "lin", "--message-action", "SUPPRESS"))
	runCLI(t, awsCLI("cognito-idp", "admin-set-user-password", "--user-pool-id", pool.UserPool.ID, "--username", "lin",
		"--password", "Lin-Password-123", "--permanent"))
	var signedIn struct {
		AuthenticationResult struct {
			IDToken string `json:"IdToken"`
		} `json:"AuthenticationResult"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("cognito-idp", "admin-initiate-auth", "--user-pool-id", pool.UserPool.ID,
		"--client-id", client.UserPoolClient.ClientID, "--auth-flow", "ADMIN_USER_PASSWORD_AUTH",
		"--auth-parameters", "USERNAME=lin,PASSWORD=Lin-Password-123"))), &signedIn))

	var authorizer struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-authorizer", "--rest-api-id", api.ID,
		"--name", "pool", "--type", "COGNITO_USER_POOLS", "--identity-source", "method.request.header.Authorization",
		"--provider-arns", pool.UserPool.Arn))), &authorizer))
	var tested struct {
		ClientStatus int               `json:"clientStatus"`
		Claims       map[string]string `json:"claims"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "test-invoke-authorizer", "--rest-api-id", api.ID,
		"--authorizer-id", authorizer.ID, "--headers", "Authorization="+signedIn.AuthenticationResult.IDToken))), &tested))
	assert.Equal(t, 0, tested.ClientStatus)
	assert.Equal(t, "lin", tested.Claims["cognito:username"])

	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "test-invoke-authorizer", "--rest-api-id", api.ID,
		"--authorizer-id", authorizer.ID, "--headers", "Authorization=not-a-token"))), &tested))
	assert.Equal(t, 401, tested.ClientStatus)
}
