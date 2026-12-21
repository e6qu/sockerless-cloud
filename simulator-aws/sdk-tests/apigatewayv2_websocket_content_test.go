package aws_sdk_test

import (
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	apigwv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayV2_WebSocketContentHandling sends a backend binary data
// through a WebSocket API: the integration's CONVERT_TO_BINARY decodes the
// client's base64 text frame, and the integration response's
// CONVERT_TO_TEXT encodes the backend's binary answer for the route
// response.
func TestAPIGatewayV2_WebSocketContentHandling(t *testing.T) {
	t.Parallel()
	received := make(chan []byte, 1)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	answer := []byte{0x89, 'P', 'N', 'G', 0x00, 0xff}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- body
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(answer)
	})}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })

	c := apigwv2Client()
	apiID := apigwWSAPI(t, c, "ws-binary", `\$default`)
	integration, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeHttp, IntegrationMethod: aws.String("POST"),
		IntegrationUri:          aws.String("http://" + ln.Addr().String() + "/upload"),
		ContentHandlingStrategy: apigwv2types.ContentHandlingStrategyConvertToBinary,
	})
	require.NoError(t, err)
	_, err = c.CreateIntegrationResponse(ctx, &apigatewayv2.CreateIntegrationResponseInput{
		ApiId: aws.String(apiID), IntegrationId: integration.IntegrationId, IntegrationResponseKey: aws.String("$default"),
		ContentHandlingStrategy: apigwv2types.ContentHandlingStrategyConvertToText,
	})
	require.NoError(t, err)
	apigwWSTwoWay(t, c, apiID, apigwv2Route(t, c, apiID, "$default", aws.ToString(integration.IntegrationId), nil))
	apigwWSStage(t, c, apiID, "live")

	conn, _, err := apigwWSDial(t, apigwWSDialer, apigwWSURL(apiID, "live", ""), nil)
	require.NoError(t, err)
	upload := []byte{0x00, 0x01, 0xfe, 0xff, 'z'}
	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(base64.StdEncoding.EncodeToString(upload))))
	reply := apigwWSRead(t, conn)
	assert.Equal(t, upload, <-received, "the backend receives the bytes the text frame encoded")
	assert.Equal(t, base64.StdEncoding.EncodeToString(answer), reply, "the client receives the backend's bytes as base64 text")

	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("not base64!")))
	assert.Contains(t, apigwWSRead(t, conn), `"message":"Internal server error"`, "a frame CONVERT_TO_BINARY cannot decode fails the integration")
}
