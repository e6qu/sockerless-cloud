package apigatewaywebsocket_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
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

// TestAPIGatewayWebSocketTerraform applies a WebSocket API whose $connect
// route requires a usage plan's API key, whose join route validates its
// messages against a model and answers through a MOCK integration, and whose
// $default route converts binary through an HTTP integration, on a stage
// that deploys automatically, and sends the stage's invoke URL messages the
// routes answer, which the stage's access log and detailed metrics record.
func TestAPIGatewayWebSocketTerraform(t *testing.T) {
	received := make(chan []byte, 1)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	backend := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- body
		_, _ = w.Write([]byte{0xbe, 0xef})
	})}
	go func() { _ = backend.Serve(ln) }()
	t.Cleanup(func() { _ = backend.Close() })
	t.Setenv("TF_VAR_backend", "http://"+ln.Addr().String())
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
	stage := strings.Replace(invoke, "wss://", "ws://", 1)
	_, refused, err := dialer.Dial(stage, nil)
	require.ErrorIs(t, err, websocket.ErrBadHandshake)
	require.Equal(t, http.StatusForbidden, refused.StatusCode, "api_key_required refuses a client without the usage plan's key")
	conn, _, err := dialer.Dial(stage, http.Header{"X-Api-Key": {outputs["api_key"].Value}})
	require.NoError(t, err)
	defer conn.Close()
	send := func(message string) string {
		t.Helper()
		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(message)))
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Minute)))
		_, reply, err := conn.ReadMessage()
		require.NoError(t, err)
		return string(reply)
	}
	require.Contains(t, send(`{"action":"join"}`), `"message":"Bad request body"`, "the join model requires a nick")
	require.JSONEq(t, `{"route":"join","stage":"prod","room":"lobby"}`, send(`{"action":"join","nick":"ada"}`))
	require.Equal(t, base64.StdEncoding.EncodeToString([]byte{0xbe, 0xef}), send(base64.StdEncoding.EncodeToString([]byte{0x07})),
		"the $default route's integration converts the text frame to binary and the backend's answer back to text")
	require.Equal(t, []byte{0x07}, <-received)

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
	require.ElementsMatch(t, []string{"CONNECT $connect", "CONNECT $connect", "MESSAGE join", "MESSAGE join", "MESSAGE $default"}, lines,
		"the stage writes an access log line an event, the refused connection's too, in its format")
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
