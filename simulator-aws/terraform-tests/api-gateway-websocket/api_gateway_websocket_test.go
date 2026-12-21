package apigatewaywebsocket_test

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayWebSocketTerraform applies a WebSocket API whose route has a
// route response and a MOCK integration with an integration response, on a
// stage that deploys automatically, and sends the stage's invoke URL a
// message the route answers, which the stage's access log and detailed
// metrics record.
func TestAPIGatewayWebSocketTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	require.True(t, strings.HasPrefix(outputs["api_endpoint"].Value, "wss://"), outputs["api_endpoint"].Value)
	invoke := outputs["invoke_url"].Value
	require.Equal(t, outputs["api_endpoint"].Value+"/prod", invoke)

	// The invoke URL's host is the API's execute-api name; the dialer reaches
	// the simulator for it, over plain HTTP.
	sim, err := url.Parse(env.BaseURL)
	require.NoError(t, err)
	dialer := &websocket.Dialer{HandshakeTimeout: 30 * time.Second, NetDialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, sim.Host)
	}}
	conn, _, err := dialer.Dial(strings.Replace(invoke, "wss://", "ws://", 1), nil)
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"action":"join"}`)))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Minute)))
	_, message, err := conn.ReadMessage()
	require.NoError(t, err)
	require.JSONEq(t, `{"route":"join","stage":"prod","room":"lobby"}`, string(message))

	ctx := context.Background()
	creds := credentials.NewStaticCredentialsProvider("test", "test", "")
	logs := cloudwatchlogs.New(cloudwatchlogs.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), Credentials: creds, HTTPClient: env.Client})
	events, err := logs.FilterLogEvents(ctx, &cloudwatchlogs.FilterLogEventsInput{LogGroupName: aws.String("/aws/apigateway/chat-access")})
	require.NoError(t, err)
	var lines []string
	for _, event := range events.Events {
		var line struct{ EventType, RouteKey string }
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(event.Message)), &line))
		lines = append(lines, line.EventType+" "+line.RouteKey)
	}
	require.Equal(t, []string{"CONNECT $connect", "MESSAGE join"}, lines, "the stage writes an access log line an event in its format")
	metrics := cloudwatch.New(cloudwatch.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), Credentials: creds, HTTPClient: env.Client})
	listed, err := metrics.ListMetrics(ctx, &cloudwatch.ListMetricsInput{
		Namespace: aws.String("AWS/ApiGateway"), MetricName: aws.String("MessageCount"),
		Dimensions: []cwtypes.DimensionFilter{{Name: aws.String("ApiId"), Value: aws.String(outputs["api_id"].Value)}, {Name: aws.String("Resource"), Value: aws.String("join")}},
	})
	require.NoError(t, err)
	require.Len(t, listed.Metrics, 1, "detailed_metrics_enabled publishes the route's detailed metrics")

	env.Terraform(t, "plan", "-detailed-exitcode")
	env.Terraform(t, "destroy", "-auto-approve")
}
