package aws_sdk_test

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	apigwv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGateway_CallerCredentials covers integrations whose credentials are
// arn:aws:iam::*:user/*: a REST API method, an HTTP API route and a
// WebSocket API route invoke a function that grants API Gateway nothing, as
// the IAM user or assumed-role session that signed the request, so the
// caller's own policy decides whether the function runs.
func TestAPIGateway_CallerCredentials(t *testing.T) {
	t.Parallel()
	functionARN := apigwFunction(t, func(map[string]any) string {
		return `{"statusCode":200,"body":"as the caller"}`
	})
	invocationURI := "arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/" + functionARN + "/invocations"
	invokes := `{"Version":"2012-10-17","Statement":[
		{"Effect":"Allow","Action":"execute-api:Invoke","Resource":"arn:aws:execute-api:us-east-1:123456789012:*"},
		{"Effect":"Allow","Action":"lambda:InvokeFunction","Resource":"` + functionARN + `"}]}`
	userKey, userSecret := restrictedCredential(t, "caller-invokes", invokes)
	outsiderKey, outsiderSecret := restrictedCredential(t, "caller-outsider",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"execute-api:Invoke","Resource":"arn:aws:execute-api:us-east-1:123456789012:*"}]}`)
	session := apigwAssumedSession(t, invokes)
	callers := map[string]aws.Credentials{
		"user":    {AccessKeyID: userKey, SecretAccessKey: userSecret},
		"session": session,
	}
	outsider := aws.Credentials{AccessKeyID: outsiderKey, SecretAccessKey: outsiderSecret}
	sign := func(request *http.Request, credentials aws.Credentials) *http.Request {
		sum := sha256.Sum256(nil)
		require.NoError(t, v4.NewSigner().SignHTTP(ctx, credentials, request, hex.EncodeToString(sum[:]), "execute-api", "us-east-1", time.Now()))
		return request
	}

	rest := apigwClient()
	restID, ids := apigwRestAPI(t, rest, "caller-credentials", "/who")
	_, err := rest.PutMethod(ctx, &apigateway.PutMethodInput{
		RestApiId: aws.String(restID), ResourceId: aws.String(ids["/who"]), HttpMethod: aws.String("GET"), AuthorizationType: aws.String("AWS_IAM"),
	})
	require.NoError(t, err)
	_, err = rest.PutIntegration(ctx, &apigateway.PutIntegrationInput{
		RestApiId: aws.String(restID), ResourceId: aws.String(ids["/who"]), HttpMethod: aws.String("GET"),
		Type: apigwtypes.IntegrationTypeAwsProxy, IntegrationHttpMethod: aws.String("POST"), Uri: aws.String(invocationURI),
		Credentials: aws.String("arn:aws:iam::*:user/*"),
	})
	require.NoError(t, err)
	apigwDeploy(t, rest, restID, "prod", nil)

	v2 := apigwv2Client()
	httpID := apigwv2HTTPAPI(t, v2, "caller-credentials", nil)
	integration, err := v2.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(httpID), IntegrationType: apigwv2types.IntegrationTypeAwsProxy, IntegrationUri: aws.String(functionARN),
		PayloadFormatVersion: aws.String("2.0"), CredentialsArn: aws.String("arn:aws:iam::*:user/*"),
	})
	require.NoError(t, err)
	apigwv2Route(t, v2, httpID, "GET /who", aws.ToString(integration.IntegrationId), func(in *apigatewayv2.CreateRouteInput) {
		in.AuthorizationType = apigwv2types.AuthorizationTypeAwsIam
	})
	_, err = v2.CreateStage(ctx, &apigatewayv2.CreateStageInput{ApiId: aws.String(httpID), StageName: aws.String("$default"), AutoDeploy: aws.Bool(true)})
	require.NoError(t, err)

	wsID := apigwWSAPI(t, v2, "caller-credentials", "$request.body.action")
	wsIntegration, err := v2.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(wsID), IntegrationType: apigwv2types.IntegrationTypeAwsProxy, IntegrationUri: aws.String(invocationURI),
		CredentialsArn: aws.String("arn:aws:iam::*:user/*"),
	})
	require.NoError(t, err)
	_, err = v2.CreateRoute(ctx, &apigatewayv2.CreateRouteInput{
		ApiId: aws.String(wsID), RouteKey: aws.String("$connect"), AuthorizationType: apigwv2types.AuthorizationTypeAwsIam,
	})
	require.NoError(t, err)
	apigwWSTwoWay(t, v2, wsID, apigwv2Route(t, v2, wsID, "$default", aws.ToString(wsIntegration.IntegrationId), nil))
	apigwWSStage(t, v2, wsID, "prod")
	wsMessage := func(credentials aws.Credentials) string {
		target, err := url.Parse("http://" + wsID + ".execute-api.us-east-1.amazonaws.com/prod")
		require.NoError(t, err)
		handshake := sign(&http.Request{Method: http.MethodGet, URL: target, Host: target.Host, Header: http.Header{}}, credentials)
		conn, _, err := apigwWSDial(t, apigwWSDialer, apigwWSURL(wsID, "prod", ""), handshake.Header)
		require.NoError(t, err)
		defer conn.Close()
		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("who")))
		return apigwWSRead(t, conn)
	}

	for name, credentials := range callers {
		served := apigwDo(t, sign(apigwInvokeRequest(t, restID, http.MethodGet, "/prod/who", "", nil), credentials))
		assert.Equal(t, http.StatusOK, served.status, "REST API as the %s: %s", name, served.body)
		assert.Equal(t, "as the caller", served.body)
		served = apigwDo(t, sign(apigwInvokeRequest(t, httpID, http.MethodGet, "/who", "", nil), credentials))
		assert.Equal(t, http.StatusOK, served.status, "HTTP API as the %s: %s", name, served.body)
		assert.Equal(t, "as the caller", served.body)
		assert.Equal(t, "as the caller", wsMessage(credentials), "WebSocket API as the %s", name)
	}

	refused := apigwDo(t, sign(apigwInvokeRequest(t, restID, http.MethodGet, "/prod/who", "", nil), outsider))
	assert.Equal(t, http.StatusInternalServerError, refused.status, "a caller without lambda:InvokeFunction")
	assert.JSONEq(t, `{"message": "Internal server error"}`, refused.body)
	refused = apigwDo(t, sign(apigwInvokeRequest(t, httpID, http.MethodGet, "/who", "", nil), outsider))
	assert.Equal(t, http.StatusInternalServerError, refused.status, "a caller without lambda:InvokeFunction")
	assert.Contains(t, wsMessage(outsider), "Internal server error", "a caller without lambda:InvokeFunction")
}

// apigwAssumedSession assumes a role that holds policy and returns the
// session's temporary credentials.
func apigwAssumedSession(t *testing.T, policy string) aws.Credentials {
	t.Helper()
	admin := iamClient()
	name := uniquename.New("caller-session")
	role, err := admin.CreateRole(ctx, &iam.CreateRoleInput{
		RoleName:                 aws.String(name),
		AssumeRolePolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::123456789012:root"},"Action":"sts:AssumeRole"}]}`),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = admin.DeleteRole(ctx, &iam.DeleteRoleInput{RoleName: aws.String(name)}) })
	_, err = admin.PutRolePolicy(ctx, &iam.PutRolePolicyInput{RoleName: aws.String(name), PolicyName: aws.String("invokes"), PolicyDocument: aws.String(policy)})
	require.NoError(t, err)
	assumed, err := stsClient().AssumeRole(ctx, &sts.AssumeRoleInput{RoleArn: role.Role.Arn, RoleSessionName: aws.String("caller")})
	require.NoError(t, err)
	return aws.Credentials{
		AccessKeyID: aws.ToString(assumed.Credentials.AccessKeyId), SecretAccessKey: aws.ToString(assumed.Credentials.SecretAccessKey),
		SessionToken: aws.ToString(assumed.Credentials.SessionToken),
	}
}
