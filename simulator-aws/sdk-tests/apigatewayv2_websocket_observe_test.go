package aws_sdk_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigatewaymanagementapi"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	apigwv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayV2_WebSocketStageObservability covers what a WebSocket
// stage records of its connections: one access log line an event in the
// stage's format, and the AWS/ApiGateway connection and message metrics,
// detailed ones by detailedMetricsEnabled.
func TestAPIGatewayV2_WebSocketStageObservability(t *testing.T) {
	t.Parallel()
	apigwLoggingRole(t)
	c := apigwv2Client()
	logs := cwLogsClient()
	group := uniquename.New("/apigateway/ws-access")
	_, err := logs.CreateLogGroup(ctx, &cloudwatchlogs.CreateLogGroupInput{LogGroupName: aws.String(group)})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = logs.DeleteLogGroup(ctx, &cloudwatchlogs.DeleteLogGroupInput{LogGroupName: aws.String(group)})
	})

	apiID := apigwWSAPI(t, c, "ws-observe", "$request.body.action")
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
		ResponseTemplates:           map[string]string{"$default": `{"pong":"$context.connectionId"}`},
	})
	require.NoError(t, err)
	apigwv2Route(t, c, apiID, "$connect", integrationID, nil)
	apigwv2Route(t, c, apiID, "$disconnect", integrationID, nil)
	apigwWSTwoWay(t, c, apiID, apigwv2Route(t, c, apiID, "ping", integrationID, nil))
	format := `{"requestId":"$context.requestId","eventType":"$context.eventType","routeKey":"$context.routeKey",` +
		`"status":"$context.status","connectionId":"$context.connectionId","error":"$context.error.message","stage":"$context.stage"}`
	_, err = c.CreateStage(ctx, &apigatewayv2.CreateStageInput{
		ApiId: aws.String(apiID), StageName: aws.String("live"), AutoDeploy: aws.Bool(true),
		AccessLogSettings: &apigwv2types.AccessLogSettings{
			DestinationArn: aws.String("arn:aws:logs:us-east-1:123456789012:log-group:" + group), Format: aws.String(format),
		},
		DefaultRouteSettings: &apigwv2types.RouteSettings{DetailedMetricsEnabled: aws.Bool(true)},
	})
	require.NoError(t, err)

	began := time.Now().Add(-time.Minute)
	conn, _, err := apigwWSDial(t, apigwWSDialer, apigwWSURL(apiID, "live", ""), nil)
	require.NoError(t, err)
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"action":"ping"}`)))
	var pong map[string]string
	require.NoError(t, json.Unmarshal([]byte(apigwWSRead(t, conn)), &pong))
	connectionID := pong["pong"]
	require.NotEmpty(t, connectionID)
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"action":"nowhere"}`)))
	var refused map[string]string
	require.NoError(t, json.Unmarshal([]byte(apigwWSRead(t, conn)), &refused))
	require.Equal(t, "Forbidden", refused["message"])
	_, err = apigwManagementClient(apiID, "live").PostToConnection(ctx, &apigatewaymanagementapi.PostToConnectionInput{
		ConnectionId: aws.String(connectionID), Data: []byte(`{"note":"from the backend"}`),
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"note":"from the backend"}`, apigwWSRead(t, conn))
	require.NoError(t, conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")))
	assert.Equal(t, websocket.CloseNormalClosure, apigwWSClosedWith(t, conn))

	lines := map[string]map[string]any{}
	// CloudWatch Logs offers no call that waits for a line, and $disconnect
	// runs after the client has seen the close, so read the group until its
	// line arrives.
	require.Eventually(t, func() bool {
		out, err := logs.FilterLogEvents(ctx, &cloudwatchlogs.FilterLogEventsInput{LogGroupName: aws.String(group)})
		if err != nil {
			return false
		}
		for _, e := range out.Events {
			var line map[string]any
			if json.Unmarshal([]byte(aws.ToString(e.Message)), &line) != nil {
				return false
			}
			lines[fmt.Sprint(line["eventType"], " ", line["routeKey"])] = line
		}
		return lines["DISCONNECT $disconnect"] != nil
	}, 30*time.Second, 200*time.Millisecond, "the $disconnect event's line never arrived")
	assert.Len(t, lines, 4, "API Gateway writes one line an event: %v", lines)
	for key, line := range map[string]map[string]any{
		"CONNECT $connect":       {"status": "200", "error": "-"},
		"MESSAGE ping":           {"status": "200", "error": "-"},
		"MESSAGE nowhere":        {"status": "403", "error": "Forbidden"},
		"DISCONNECT $disconnect": {"status": "200", "error": "-"},
	} {
		require.Contains(t, lines, key)
		assert.Equal(t, connectionID, lines[key]["connectionId"], key)
		assert.Equal(t, "live", lines[key]["stage"], key)
		assert.Equal(t, line["status"], lines[key]["status"], key)
		assert.Equal(t, line["error"], lines[key]["error"], key)
	}
	assert.Equal(t, refused["requestId"], lines["MESSAGE nowhere"]["requestId"], "the refusal names the event's request ID")

	metrics := cloudwatchClient()
	sum := func(name string, dimensions ...cwtypes.Dimension) float64 {
		t.Helper()
		out, err := metrics.GetMetricData(ctx, &cloudwatch.GetMetricDataInput{
			StartTime: aws.Time(began), EndTime: aws.Time(time.Now().Add(time.Minute)),
			MetricDataQueries: []cwtypes.MetricDataQuery{{Id: aws.String("m"), MetricStat: &cwtypes.MetricStat{
				Metric: &cwtypes.Metric{Namespace: aws.String("AWS/ApiGateway"), MetricName: aws.String(name), Dimensions: dimensions},
				Period: aws.Int32(60), Stat: aws.String("Sum"),
			}}},
		})
		require.NoError(t, err)
		total := 0.0
		for _, result := range out.MetricDataResults {
			for _, v := range result.Values {
				total += v
			}
		}
		return total
	}
	api := cwtypes.Dimension{Name: aws.String("ApiId"), Value: aws.String(apiID)}
	stage := cwtypes.Dimension{Name: aws.String("Stage"), Value: aws.String("live")}
	assert.Equal(t, 1.0, sum("ConnectCount", api, stage))
	assert.Equal(t, 5.0, sum("MessageCount", api, stage), "two messages in, the route's answer, the refusal and the callback out")
	assert.Equal(t, 1.0, sum("ClientError", api, stage))
	assert.Equal(t, 0.0, sum("IntegrationError", api, stage))
	assert.Equal(t, 0.0, sum("ExecutionError", api, stage))
	assert.Equal(t, 2.0, sum("MessageCount", api, cwtypes.Dimension{Name: aws.String("Method"), Value: aws.String("ping")},
		cwtypes.Dimension{Name: aws.String("Resource"), Value: aws.String("ping")}, stage),
		"detailed metrics name the route")
	listed, err := metrics.ListMetrics(ctx, &cloudwatch.ListMetricsInput{
		Namespace: aws.String("AWS/ApiGateway"), MetricName: aws.String("IntegrationLatency"),
		Dimensions: []cwtypes.DimensionFilter{{Name: aws.String("ApiId"), Value: aws.String(apiID)}},
	})
	require.NoError(t, err)
	assert.Empty(t, listed.Metrics, "a mock integration reports no integration latency")
}
