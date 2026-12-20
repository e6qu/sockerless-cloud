package apigatewaywebsocket_test

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayWebSocketTerraform applies a WebSocket API whose route has a
// route response and a MOCK integration with an integration response, on a
// stage that deploys automatically, and sends the stage's invoke URL a
// message the route answers.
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

	env.Terraform(t, "plan", "-detailed-exitcode")
	env.Terraform(t, "destroy", "-auto-approve")
}
