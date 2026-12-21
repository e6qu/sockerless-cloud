package aws_sdk_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/apigatewaymanagementapi"
	apigwmgmttypes "github.com/aws/aws-sdk-go-v2/service/apigatewaymanagementapi/types"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	apigwv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A WebSocket API's stage is reached at
// wss://<api-id>.execute-api.<region>.amazonaws.com/<stage>, and its
// connections at https://<api-id>.execute-api.<region>.amazonaws.com/<stage>/@connections;
// the suite's transport resolves the host to the simulator and speaks plain
// HTTP, the one coordinate that differs.

func apigwWSAPI(t *testing.T, c *apigatewayv2.Client, name, selection string) string {
	t.Helper()
	api, err := c.CreateApi(ctx, &apigatewayv2.CreateApiInput{
		Name: aws.String(uniquename.New(name)), ProtocolType: apigwv2types.ProtocolTypeWebsocket,
		RouteSelectionExpression: aws.String(selection),
	})
	require.NoError(t, err)
	apiID := aws.ToString(api.ApiId)
	t.Cleanup(func() { _, _ = c.DeleteApi(ctx, &apigatewayv2.DeleteApiInput{ApiId: aws.String(apiID)}) })
	return apiID
}

func apigwWSStage(t *testing.T, c *apigatewayv2.Client, apiID, stage string) {
	t.Helper()
	_, err := c.CreateStage(ctx, &apigatewayv2.CreateStageInput{ApiId: aws.String(apiID), StageName: aws.String(stage), AutoDeploy: aws.Bool(true)})
	require.NoError(t, err)
}

func apigwWSTwoWay(t *testing.T, c *apigatewayv2.Client, apiID, routeID string) {
	t.Helper()
	_, err := c.CreateRouteResponse(ctx, &apigatewayv2.CreateRouteResponseInput{
		ApiId: aws.String(apiID), RouteId: aws.String(routeID), RouteResponseKey: aws.String("$default"),
	})
	require.NoError(t, err)
}

func apigwWSURL(apiID, stage, query string) string {
	u := "ws://" + apiID + ".execute-api.us-east-1.amazonaws.com/" + stage
	if query != "" {
		u += "?" + query
	}
	return u
}

var apigwWSDialer = &websocket.Dialer{NetDialContext: simDialContext, HandshakeTimeout: 30 * time.Second}

func apigwWSDial(t *testing.T, dialer *websocket.Dialer, url string, header http.Header) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	conn, resp, err := dialer.DialContext(ctx, url, header)
	if conn != nil {
		t.Cleanup(func() { _ = conn.Close() })
	}
	return conn, resp, err
}

func apigwWSRead(t *testing.T, conn *websocket.Conn) string {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Minute)))
	kind, message, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, websocket.TextMessage, kind)
	return string(message)
}

// apigwWSClosedWith reads until the server closes the connection and returns
// the close code.
func apigwWSClosedWith(t *testing.T, conn *websocket.Conn) int {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Minute)))
	for {
		_, _, err := conn.ReadMessage()
		if err == nil {
			continue
		}
		var closed *websocket.CloseError
		require.ErrorAs(t, err, &closed)
		return closed.Code
	}
}

func apigwManagementClient(apiID, stage string) *apigatewaymanagementapi.Client {
	return apigatewaymanagementapi.NewFromConfig(sdkConfig(), func(o *apigatewaymanagementapi.Options) {
		o.BaseEndpoint = aws.String("http://" + apiID + ".execute-api.us-east-1.amazonaws.com/" + stage)
	})
}

// TestAPIGatewayV2_WebSocketLambdaRoutes covers a WebSocket API whose routes
// all reach one Lambda proxy integration: $connect accepts or refuses the
// opening handshake and picks the subprotocol, the route selection
// expression picks each message's route, a route with a route response
// answers, the function posts to its client through @connections, and
// $disconnect reports how the connection closed.
func TestAPIGatewayV2_WebSocketLambdaRoutes(t *testing.T) {
	t.Parallel()
	events := make(chan map[string]any, 64)
	var apiID string
	functionARN := apigwFunction(t, func(event map[string]any) string {
		rc, _ := event["requestContext"].(map[string]any)
		events <- event
		answer := func(v map[string]any) string { out, _ := json.Marshal(v); return string(out) }
		switch rc["routeKey"] {
		case "$connect":
			query, _ := event["queryStringParameters"].(map[string]any)
			if query["reject"] != nil {
				return answer(map[string]any{"statusCode": 400})
			}
			if strings.Contains(apigwWSHeader(event, "Sec-WebSocket-Protocol"), "chat") {
				return answer(map[string]any{"statusCode": 200, "headers": map[string]string{"Sec-WebSocket-Protocol": "chat"}})
			}
			return answer(map[string]any{"statusCode": 200})
		case "echo":
			return answer(map[string]any{"statusCode": 200, "body": "echo:" + event["body"].(string)})
		case "push":
			connectionID := rc["connectionId"].(string)
			_, err := apigwManagementClient(apiID, rc["stage"].(string)).PostToConnection(ctx, &apigatewaymanagementapi.PostToConnectionInput{
				ConnectionId: aws.String(connectionID), Data: []byte("pushed:" + connectionID),
			})
			if err != nil {
				return answer(map[string]any{"statusCode": 500, "body": err.Error()})
			}
			return answer(map[string]any{"statusCode": 200, "body": "the client never sees this"})
		case "$default":
			return answer(map[string]any{"statusCode": 200, "body": "default:" + event["body"].(string)})
		}
		return answer(map[string]any{"statusCode": 200})
	})

	c := apigwv2Client()
	apiID = apigwWSAPI(t, c, "ws-lambda", "$request.body.action")
	integration, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeAwsProxy, IntegrationMethod: aws.String("POST"),
		IntegrationUri: aws.String("arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/" + functionARN + "/invocations"),
	})
	require.NoError(t, err)
	integrationID := aws.ToString(integration.IntegrationId)
	assert.Equal(t, int32(29000), aws.ToInt32(integration.TimeoutInMillis), "a WebSocket API integration times out after 29 seconds")
	for _, key := range []string{"$connect", "$disconnect", "push"} {
		apigwv2Route(t, c, apiID, key, integrationID, nil)
	}
	apigwWSTwoWay(t, c, apiID, apigwv2Route(t, c, apiID, "echo", integrationID, nil))
	apigwWSTwoWay(t, c, apiID, apigwv2Route(t, c, apiID, "$default", integrationID, nil))
	apigwWSStage(t, c, apiID, "live")

	_, resp, err := apigwWSDial(t, apigwWSDialer, apigwWSURL(apiID, "live", ""), nil)
	require.Error(t, err, "the function grants API Gateway nothing yet")
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)
	_, err = lambdaClient().AddPermission(ctx, &lambda.AddPermissionInput{
		FunctionName: aws.String(functionARN), StatementId: aws.String("apigateway"), Action: aws.String("lambda:InvokeFunction"),
		Principal: aws.String("apigateway.amazonaws.com"), SourceArn: aws.String("arn:aws:execute-api:us-east-1:123456789012:" + apiID + "/*"),
	})
	require.NoError(t, err)

	_, resp, err = apigwWSDial(t, apigwWSDialer, apigwWSURL(apiID, "live", "reject=1"), nil)
	require.Error(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, "a $connect integration answering 400 refuses the connection")
	<-events

	dialer := *apigwWSDialer
	dialer.Subprotocols = []string{"chat"}
	conn, resp, err := apigwWSDial(t, &dialer, apigwWSURL(apiID, "live", "room=7"), nil)
	require.NoError(t, err)
	assert.Equal(t, "chat", resp.Header.Get("Sec-WebSocket-Protocol"), "the $connect integration's header reaches the handshake")
	connect := <-events
	rc := connect["requestContext"].(map[string]any)
	connectionID := rc["connectionId"].(string)
	assert.NotEmpty(t, connectionID)
	assert.Equal(t, "CONNECT", rc["eventType"])
	assert.Equal(t, "IN", rc["messageDirection"])
	assert.Equal(t, "live", rc["stage"])
	assert.Equal(t, apiID, rc["apiId"])
	assert.Equal(t, apiID+".execute-api.us-east-1.amazonaws.com", rc["domainName"])
	assert.Equal(t, rc["requestId"], rc["extendedRequestId"])
	assert.NotEmpty(t, rc["identity"].(map[string]any)["sourceIp"])
	assert.Equal(t, map[string]any{"room": "7"}, connect["queryStringParameters"])
	assert.Equal(t, apiID+".execute-api.us-east-1.amazonaws.com", connect["headers"].(map[string]any)["Host"])
	assert.Equal(t, false, connect["isBase64Encoded"])

	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"action":"echo","n":1}`)))
	assert.Equal(t, `echo:{"action":"echo","n":1}`, apigwWSRead(t, conn))
	message := (<-events)["requestContext"].(map[string]any)
	assert.Equal(t, "MESSAGE", message["eventType"])
	assert.Equal(t, "echo", message["routeKey"])
	assert.NotEmpty(t, message["messageId"])
	assert.Equal(t, connectionID, message["connectionId"])
	assert.Equal(t, rc["connectedAt"], message["connectedAt"])

	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("not json")))
	assert.Equal(t, "default:not json", apigwWSRead(t, conn), "a message that is not JSON takes the $default route")
	<-events
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"action":"unknown"}`)))
	assert.Equal(t, `default:{"action":"unknown"}`, apigwWSRead(t, conn), "a route key no route has takes the $default route")
	<-events

	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"action":"push"}`)))
	assert.Equal(t, "pushed:"+connectionID, apigwWSRead(t, conn), "a route without a route response answers nothing; the @connections post arrives")
	<-events

	mgmt := apigwManagementClient(apiID, "live")
	described, err := mgmt.GetConnection(ctx, &apigatewaymanagementapi.GetConnectionInput{ConnectionId: aws.String(connectionID)})
	require.NoError(t, err)
	require.NotNil(t, described.ConnectedAt)
	assert.Equal(t, int64(rc["connectedAt"].(float64)), described.ConnectedAt.UnixMilli())
	require.NotNil(t, described.LastActiveAt)
	assert.False(t, described.LastActiveAt.Before(*described.ConnectedAt))
	assert.NotEmpty(t, aws.ToString(described.Identity.SourceIp))
	assert.Contains(t, aws.ToString(described.Identity.UserAgent), "Go-http-client")

	_, err = mgmt.DeleteConnection(ctx, &apigatewaymanagementapi.DeleteConnectionInput{ConnectionId: aws.String(connectionID)})
	require.NoError(t, err)
	assert.Equal(t, websocket.CloseNormalClosure, apigwWSClosedWith(t, conn))
	disconnect := (<-events)["requestContext"].(map[string]any)
	assert.Equal(t, "DISCONNECT", disconnect["eventType"])
	assert.Equal(t, "$disconnect", disconnect["routeKey"])
	assert.Equal(t, float64(websocket.CloseNormalClosure), disconnect["disconnectStatusCode"])

	_, err = mgmt.PostToConnection(ctx, &apigatewaymanagementapi.PostToConnectionInput{ConnectionId: aws.String(connectionID), Data: []byte("late")})
	var gone *apigwmgmttypes.GoneException
	require.ErrorAs(t, err, &gone, "a closed connection is gone")

	second, _, err := apigwWSDial(t, apigwWSDialer, apigwWSURL(apiID, "live", ""), nil)
	require.NoError(t, err)
	<-events
	require.NoError(t, second.WriteMessage(websocket.CloseMessage, nil))
	closed := (<-events)["requestContext"].(map[string]any)
	assert.Equal(t, float64(1005), closed["disconnectStatusCode"])
	assert.Equal(t, "Client-side close frame status not set", closed["disconnectReason"])
}

// TestAPIGatewayV2_WebSocketMockRoutesAndLimits covers a MOCK integration's
// templates and integration response, a route key no route matches without
// a $default route, and the frames API Gateway closes a connection for.
func TestAPIGatewayV2_WebSocketMockRoutesAndLimits(t *testing.T) {
	t.Parallel()
	c := apigwv2Client()
	apiID := apigwWSAPI(t, c, "ws-mock", "${request.body.service}/${request.body.action}")
	integration, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeMock,
		TemplateSelectionExpression: aws.String(`\$default`),
		RequestTemplates:            map[string]string{"$default": `{"statusCode": $input.path('$.code')}`},
	})
	require.NoError(t, err)
	integrationID := aws.ToString(integration.IntegrationId)
	for key, template := range map[string]string{
		`/2\d\d/`:  `{"route":"$context.routeKey","connection":"$context.connectionId","stage":"$stageVariables.tier"}`,
		"$default": `{"failed":true}`,
	} {
		_, err := c.CreateIntegrationResponse(ctx, &apigatewayv2.CreateIntegrationResponseInput{
			ApiId: aws.String(apiID), IntegrationId: aws.String(integrationID), IntegrationResponseKey: aws.String(key),
			TemplateSelectionExpression: aws.String("${request.body.room}"),
			ResponseTemplates:           map[string]string{"r1": template, "$default": `{"room":"elsewhere"}`},
		})
		require.NoError(t, err)
	}
	apigwWSTwoWay(t, c, apiID, apigwv2Route(t, c, apiID, "chat/join", integrationID, nil))
	_, err = c.CreateStage(ctx, &apigatewayv2.CreateStageInput{
		ApiId: aws.String(apiID), StageName: aws.String("dev"), AutoDeploy: aws.Bool(true), StageVariables: map[string]string{"tier": "gold"},
	})
	require.NoError(t, err)

	plain := apigwInvoke(t, apiID, http.MethodGet, "/dev", "", nil)
	assert.Equal(t, http.StatusUpgradeRequired, plain.status, "a stage answers only the WebSocket opening handshake")

	conn, _, err := apigwWSDial(t, apigwWSDialer, apigwWSURL(apiID, "dev", ""), nil)
	require.NoError(t, err, "an API without a $connect route accepts every connection")
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"service":"chat","action":"join","room":"r1","code":200}`)))
	var joined map[string]string
	require.NoError(t, json.Unmarshal([]byte(apigwWSRead(t, conn)), &joined))
	assert.Equal(t, "chat/join", joined["route"])
	assert.Equal(t, "gold", joined["stage"])
	connectionID := joined["connection"]
	assert.NotEmpty(t, connectionID)

	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"service":"chat","action":"join","code":500}`)))
	assert.JSONEq(t, `{"room":"elsewhere"}`, apigwWSRead(t, conn), "the response template selection expression reads the message")
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"service":"chat","action":"join","room":"r1","code":500}`)))
	assert.JSONEq(t, `{"failed":true}`, apigwWSRead(t, conn), "a status no pattern matches takes the $default integration response")

	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"service":"chat","action":"leave"}`)))
	var refused map[string]string
	require.NoError(t, json.Unmarshal([]byte(apigwWSRead(t, conn)), &refused))
	assert.Equal(t, "Forbidden", refused["message"], "a route key no route has, without a $default route, is refused")
	assert.Equal(t, connectionID, refused["connectionId"])
	assert.NotEmpty(t, refused["requestId"])

	require.NoError(t, conn.WriteMessage(websocket.BinaryMessage, []byte{1, 2, 3}))
	assert.Equal(t, websocket.CloseUnsupportedData, apigwWSClosedWith(t, conn), "a binary frame closes the connection with 1003")

	big := *apigwWSDialer
	big.WriteBufferSize = 64 * 1024
	conn, _, err = apigwWSDial(t, &big, apigwWSURL(apiID, "dev", ""), nil)
	require.NoError(t, err)
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(strings.Repeat("a", 33*1024))))
	assert.Equal(t, websocket.CloseMessageTooBig, apigwWSClosedWith(t, conn), "a frame over 32 KB closes the connection with 1009")

	small := *apigwWSDialer
	small.WriteBufferSize = 4096
	conn, _, err = apigwWSDial(t, &small, apigwWSURL(apiID, "dev", ""), nil)
	require.NoError(t, err)
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(strings.Repeat("b", 129*1024))))
	assert.Equal(t, websocket.CloseMessageTooBig, apigwWSClosedWith(t, conn), "a message over 128 KB closes the connection with 1009")
}

// TestAPIGatewayV2_WebSocketConnectAuthorization covers $connect behind a
// REQUEST Lambda authorizer, whose policy names the route's ARN ending in
// $connect and whose context reaches every later event, and behind IAM
// authorization of a signed opening handshake and of @connections.
func TestAPIGatewayV2_WebSocketConnectAuthorization(t *testing.T) {
	t.Parallel()
	events := make(chan map[string]any, 16)
	functionARN := apigwFunction(t, func(event map[string]any) string {
		if event["type"] == "REQUEST" {
			headers, _ := event["headers"].(map[string]any)
			effect := "Deny"
			if headers["Auth"] == "letmein" {
				effect = "Allow"
			}
			out, _ := json.Marshal(map[string]any{
				"principalId": "me", "context": map[string]any{"tier": "gold"},
				"policyDocument": map[string]any{"Version": "2012-10-17", "Statement": []map[string]any{{
					"Action": "execute-api:Invoke", "Effect": effect, "Resource": event["methodArn"],
				}}},
			})
			return string(out)
		}
		events <- event
		return `{"statusCode":200,"body":"ok"}`
	})
	_, err := lambdaClient().AddPermission(ctx, &lambda.AddPermissionInput{
		FunctionName: aws.String(functionARN), StatementId: aws.String("apigateway"), Action: aws.String("lambda:InvokeFunction"),
		Principal: aws.String("apigateway.amazonaws.com"), SourceArn: aws.String("arn:aws:execute-api:us-east-1:123456789012:*"),
	})
	require.NoError(t, err)

	c := apigwv2Client()
	apiID := apigwWSAPI(t, c, "ws-authorizer", "$request.body.action")
	authorizer, err := c.CreateAuthorizer(ctx, &apigatewayv2.CreateAuthorizerInput{
		ApiId: aws.String(apiID), Name: aws.String("gate"), AuthorizerType: apigwv2types.AuthorizerTypeRequest,
		AuthorizerUri:  aws.String("arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/" + functionARN + "/invocations"),
		IdentitySource: []string{"route.request.header.Auth"},
	})
	require.NoError(t, err)
	integration, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeAwsProxy,
		IntegrationUri: aws.String("arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/" + functionARN + "/invocations"),
	})
	require.NoError(t, err)
	apigwv2Route(t, c, apiID, "$connect", aws.ToString(integration.IntegrationId), func(in *apigatewayv2.CreateRouteInput) {
		in.AuthorizationType, in.AuthorizerId = apigwv2types.AuthorizationTypeCustom, authorizer.AuthorizerId
	})
	apigwv2Route(t, c, apiID, "$default", aws.ToString(integration.IntegrationId), nil)
	apigwWSStage(t, c, apiID, "prod")

	_, resp, err := apigwWSDial(t, apigwWSDialer, apigwWSURL(apiID, "prod", ""), nil)
	require.Error(t, err)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode, "a missing identity source refuses without calling the authorizer")
	_, resp, err = apigwWSDial(t, apigwWSDialer, apigwWSURL(apiID, "prod", ""), http.Header{"Auth": {"wrong"}})
	require.Error(t, err)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "a policy that denies $connect refuses the connection")
	conn, _, err := apigwWSDial(t, apigwWSDialer, apigwWSURL(apiID, "prod", ""), http.Header{"Auth": {"letmein"}})
	require.NoError(t, err)
	connect := (<-events)["requestContext"].(map[string]any)
	assert.Equal(t, map[string]any{"principalId": "me", "tier": "gold"}, connect["authorizer"])
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("hi")))
	message := (<-events)["requestContext"].(map[string]any)
	assert.Equal(t, map[string]any{"principalId": "me", "tier": "gold"}, message["authorizer"], "the authorizer's answer reaches every event of the connection")

	iamAPI := apigwWSAPI(t, c, "ws-iam", "$request.body.action")
	_, err = c.CreateRoute(ctx, &apigatewayv2.CreateRouteInput{
		ApiId: aws.String(iamAPI), RouteKey: aws.String("$connect"), AuthorizationType: apigwv2types.AuthorizationTypeAwsIam,
	})
	require.NoError(t, err)
	apigwWSStage(t, c, iamAPI, "prod")
	connectARN := "arn:aws:execute-api:us-east-1:123456789012:" + iamAPI + "/prod/$connect"
	akid, secret := restrictedCredential(t, "ws-connect",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"execute-api:Invoke","Resource":"`+connectARN+`"}]}`)
	other, otherSecret := restrictedCredential(t, "ws-elsewhere",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"execute-api:Invoke","Resource":"arn:aws:execute-api:us-east-1:123456789012:`+iamAPI+`/dev/$connect"}]}`)
	signedHeader := func(akid, secret string) http.Header {
		target, err := url.Parse("http://" + iamAPI + ".execute-api.us-east-1.amazonaws.com/prod")
		require.NoError(t, err)
		request := &http.Request{Method: http.MethodGet, URL: target, Host: target.Host, Header: http.Header{}}
		sum := sha256.Sum256(nil)
		require.NoError(t, v4.NewSigner().SignHTTP(ctx, aws.Credentials{AccessKeyID: akid, SecretAccessKey: secret},
			request, hex.EncodeToString(sum[:]), "execute-api", "us-east-1", time.Now()))
		return request.Header
	}
	_, resp, err = apigwWSDial(t, apigwWSDialer, apigwWSURL(iamAPI, "prod", ""), nil)
	require.Error(t, err)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "an unsigned handshake is refused")
	_, resp, err = apigwWSDial(t, apigwWSDialer, apigwWSURL(iamAPI, "prod", ""), signedHeader(other, otherSecret))
	require.Error(t, err)
	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "a caller without execute-api:Invoke on $connect is refused")
	signed, _, err := apigwWSDial(t, apigwWSDialer, apigwWSURL(iamAPI, "prod", ""), signedHeader(akid, secret))
	require.NoError(t, err)

	management := func(akid, secret string) *apigatewaymanagementapi.Client {
		cfg := sdkConfig()
		if akid != "" {
			cfg.Credentials = credentials.NewStaticCredentialsProvider(akid, secret, "")
		}
		return apigatewaymanagementapi.NewFromConfig(cfg, func(o *apigatewaymanagementapi.Options) {
			o.BaseEndpoint = aws.String("http://" + iamAPI + ".execute-api.us-east-1.amazonaws.com/prod")
		})
	}
	unknown := &apigatewaymanagementapi.GetConnectionInput{ConnectionId: aws.String("AAAAAAAAAAAAAAA=")}
	_, err = management(akid, secret).GetConnection(ctx, unknown)
	var forbidden *apigwmgmttypes.ForbiddenException
	require.ErrorAs(t, err, &forbidden, "execute-api:Invoke does not grant execute-api:ManageConnections")
	_, err = management("", "").GetConnection(ctx, unknown)
	var gone *apigwmgmttypes.GoneException
	require.ErrorAs(t, err, &gone, "an unknown connection is gone")
	require.NoError(t, signed.Close())
}

// apigwWSHeader reads a header of a $connect event whatever its case.
func apigwWSHeader(event map[string]any, name string) string {
	headers, _ := event["headers"].(map[string]any)
	for k, v := range headers {
		if strings.EqualFold(k, name) {
			s, _ := v.(string)
			return s
		}
	}
	return ""
}
