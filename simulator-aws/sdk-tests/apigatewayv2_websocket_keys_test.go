package aws_sdk_test

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	apigwv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayV2_WebSocketAPIKeysAndModels covers a $connect route that
// requires an API key, which a usage plan covering the stage meters against
// its quota, and a route whose model selection expression picks the model a
// message must match before it reaches the integration.
func TestAPIGatewayV2_WebSocketAPIKeysAndModels(t *testing.T) {
	t.Parallel()
	c := apigwv2Client()
	apiID := apigwWSAPI(t, c, "ws-keys", "$request.body.action")
	_, err := c.CreateModel(ctx, &apigatewayv2.CreateModelInput{
		ApiId: aws.String(apiID), Name: aws.String("Book"), ContentType: aws.String("application/json"),
		Schema: aws.String(`{"$schema":"http://json-schema.org/draft-04/schema#","type":"object","required":["title"],"properties":{"title":{"type":"string"}}}`),
	})
	require.NoError(t, err)
	integration, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeMock,
		TemplateSelectionExpression: aws.String(`\$default`),
		RequestTemplates:            map[string]string{"$default": `{"statusCode": 200}`},
	})
	require.NoError(t, err)
	integrationID := aws.ToString(integration.IntegrationId)
	_, err = c.CreateIntegrationResponse(ctx, &apigatewayv2.CreateIntegrationResponseInput{
		ApiId: aws.String(apiID), IntegrationId: aws.String(integrationID), IntegrationResponseKey: aws.String("$default"),
		TemplateSelectionExpression: aws.String(`\$default`),
		ResponseTemplates:           map[string]string{"$default": `{"ordered":true,"key":"$context.identity.apiKeyId"}`},
	})
	require.NoError(t, err)
	apigwv2Route(t, c, apiID, "$connect", integrationID, func(in *apigatewayv2.CreateRouteInput) { in.ApiKeyRequired = aws.Bool(true) })
	apigwWSTwoWay(t, c, apiID, apigwv2Route(t, c, apiID, "order", integrationID, func(in *apigatewayv2.CreateRouteInput) {
		in.ModelSelectionExpression = aws.String("${request.body.kind}")
		in.RequestModels = map[string]string{"book": "Book"}
	}))
	apigwWSStage(t, c, apiID, "live")

	rest := apigwClient()
	key, err := rest.CreateApiKey(ctx, &apigateway.CreateApiKeyInput{Name: aws.String(uniquename.New("ws-key")), Enabled: true})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = rest.DeleteApiKey(ctx, &apigateway.DeleteApiKeyInput{ApiKey: key.Id}) })
	plan, err := rest.CreateUsagePlan(ctx, &apigateway.CreateUsagePlanInput{
		Name: aws.String(uniquename.New("ws-plan")), ApiStages: []apigwtypes.ApiStage{{ApiId: aws.String(apiID), Stage: aws.String("live")}},
		Quota: &apigwtypes.QuotaSettings{Limit: 2, Period: apigwtypes.QuotaPeriodTypeDay},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = rest.DeleteUsagePlan(ctx, &apigateway.DeleteUsagePlanInput{UsagePlanId: plan.Id}) })

	url := apigwWSURL(apiID, "live", "")
	keyed := http.Header{"X-Api-Key": {aws.ToString(key.Value)}}
	refused := func(header http.Header) (int, string) {
		t.Helper()
		_, resp, err := apigwWSDial(t, apigwWSDialer, url, header)
		require.ErrorIs(t, err, websocket.ErrBadHandshake)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(body)
	}
	status, body := refused(nil)
	assert.Equal(t, http.StatusForbidden, status, "a $connect route that requires an API key refuses a client without one")
	assert.JSONEq(t, `{"message":"Forbidden"}`, body)
	status, _ = refused(keyed)
	assert.Equal(t, http.StatusForbidden, status, "a key no usage plan holds is refused")
	_, err = rest.CreateUsagePlanKey(ctx, &apigateway.CreateUsagePlanKeyInput{UsagePlanId: plan.Id, KeyId: key.Id, KeyType: aws.String("API_KEY")})
	require.NoError(t, err)

	conn, _, err := apigwWSDial(t, apigwWSDialer, url, keyed)
	require.NoError(t, err)
	send := func(message string) map[string]any {
		t.Helper()
		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(message)))
		var reply map[string]any
		require.NoError(t, json.Unmarshal([]byte(apigwWSRead(t, conn)), &reply))
		return reply
	}
	assert.Equal(t, map[string]any{"ordered": true, "key": aws.ToString(key.Id)}, send(`{"action":"order","kind":"book","title":"Dune"}`))
	invalid := send(`{"action":"order","kind":"book"}`)
	assert.Equal(t, "Bad request body", invalid["message"], "a message that breaks the selected model never reaches the integration")
	assert.NotEmpty(t, invalid["connectionId"])
	assert.NotEmpty(t, invalid["messageId"])
	assert.Equal(t, map[string]any{"ordered": true, "key": aws.ToString(key.Id)}, send(`{"action":"order","kind":"toy"}`),
		"a key no model is named for, without a $default model, is not validated")

	second, _, err := apigwWSDial(t, apigwWSDialer, url, keyed)
	require.NoError(t, err)
	require.NoError(t, second.Close())
	status, body = refused(keyed)
	assert.Equal(t, http.StatusTooManyRequests, status, "the plan's daily quota of 2 connections is spent")
	assert.JSONEq(t, `{"message":"Limit Exceeded"}`, body)
	today := time.Now().UTC().Format("2006-01-02")
	usage, err := rest.GetUsage(ctx, &apigateway.GetUsageInput{UsagePlanId: plan.Id, StartDate: aws.String(today), EndDate: aws.String(today)})
	require.NoError(t, err)
	assert.Equal(t, [][]int64{{2, 0}}, usage.Items[aws.ToString(key.Id)], "GetUsage counts the connections the quota admitted")
}
