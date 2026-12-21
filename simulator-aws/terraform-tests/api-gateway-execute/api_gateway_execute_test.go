package apigatewayexecute_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/xray"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayExecuteTerraform applies a REST API whose MOCK method maps
// the request through templates and a stage variable and whose answers the
// stage's cache cluster holds by path parameter, with a customized gateway
// response, and a POST method whose request validator checks the body
// against a model and whose stage method settings throttle it, and a POST
// method that converts a binary payload to text for its HTTP endpoint and
// back, and an IAM-authorized method whose AWS integration invokes a
// function as the signing caller, then calls the stage's invoke_url and
// destroys the stack.
func TestAPIGatewayExecuteTerraform(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	received := make(chan string, 1)
	backend := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- string(body)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write(body)
	})}
	go func() { _ = backend.Serve(ln) }()
	t.Cleanup(func() { _ = backend.Close() })
	t.Setenv("TF_VAR_backend", "http://"+ln.Addr().String())
	handler, err := filepath.Abs("../../../testdata/lambda-runtime-handler")
	require.NoError(t, err)
	tfsim.BuildGoScratchImage(t, "sockerless-lambda-runtime-handler:aws-terraform", handler, "lambda-runtime-handler")
	t.Setenv("TF_VAR_lambda_architecture", map[string]string{"amd64": "x86_64", "arm64": "arm64"}[runtime.GOARCH])

	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")

	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	invokeURL := outputs["invoke_url"].Value
	require.True(t, strings.HasPrefix(invokeURL, "https://"), invokeURL)

	// The invoke URL's host is the API's execute-api name; the simulator is the
	// proxy coordinate that reaches it, over plain HTTP.
	proxy, err := url.Parse(env.BaseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	get := func(path string) (int, http.Header, string) {
		response, err := client.Get(strings.Replace(invokeURL, "https://", "http://", 1) + path)
		require.NoError(t, err)
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		return response.StatusCode, response.Header, string(body)
	}

	var greeting struct {
		Greeting string `json:"greeting"`
		Request  string `json:"request"`
	}
	status, header, body := get("/Ada")
	require.Equal(t, http.StatusOK, status, body)
	require.NoError(t, json.Unmarshal([]byte(body), &greeting))
	require.Equal(t, "Hello, Ada!", greeting.Greeting)
	require.NotEmpty(t, greeting.Request)
	require.Equal(t, "Ada", header.Get("X-Name"))
	_, _, cached := get("/Ada")
	require.Equal(t, body, cached, "the stage cache answers the method its settings cache")
	_, _, other := get("/Bob")
	require.NotEqual(t, body, other, "the path parameter is the method's cache key")
	require.Contains(t, other, "Hello, Bob!")

	status, _, body = get("/a/b")
	require.Equal(t, http.StatusNotFound, status, body)
	require.JSONEq(t, `{"missing":"/live/a/b"}`, body)

	post := func(body string) (int, string) {
		response, err := client.Post(strings.Replace(invokeURL, "https://", "http://", 1)+"/Ada", "application/json", strings.NewReader(body))
		require.NoError(t, err)
		defer response.Body.Close()
		payload, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		return response.StatusCode, string(payload)
	}
	status, body = post(`{"salutation": "Hi"}`)
	require.Equal(t, http.StatusOK, status, body)
	require.JSONEq(t, `{"saved": true}`, body)
	status, body = post(`{"salutation": "Salutations to you"}`)
	require.Equal(t, http.StatusBadRequest, status, "the request validator checks the body against its model")
	require.JSONEq(t, `{"message": "Invalid request body"}`, body)
	status, _ = post(`{"salutation": "Hey"}`)
	require.Equal(t, http.StatusTooManyRequests, status, "the method's stage throttle bursts to 2")

	blob := []byte{0x00, 0xff, 0x10, 0x80}
	response, err := client.Post(strings.Replace(invokeURL, "https://", "http://", 1)+"/blobs", "application/octet-stream", bytes.NewReader(blob))
	require.NoError(t, err)
	payload, err := io.ReadAll(response.Body)
	response.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.StatusCode, string(payload))
	require.Equal(t, base64.StdEncoding.EncodeToString(blob), <-received, "the integration's CONVERT_TO_TEXT encodes the binary request")
	require.Equal(t, blob, payload, "the integration response's CONVERT_TO_BINARY decodes the endpoint's text")

	whoami, err := http.NewRequest(http.MethodGet, strings.Replace(invokeURL, "https://", "http://", 1)+"/whoami", nil)
	require.NoError(t, err)
	sum := sha256.Sum256(nil)
	require.NoError(t, v4.NewSigner().SignHTTP(context.Background(), aws.Credentials{AccessKeyID: "test", SecretAccessKey: "test"},
		whoami, hex.EncodeToString(sum[:]), "execute-api", "us-east-1", time.Now()))
	response, err = client.Do(whoami)
	require.NoError(t, err)
	payload, err = io.ReadAll(response.Body)
	response.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.StatusCode, "the signer's own credentials invoke the function: %s", payload)
	var echoed struct {
		Caller string `json:"caller"`
	}
	require.NoError(t, json.Unmarshal(payload, &echoed), string(payload))
	require.Regexp(t, `^arn:aws:iam::\d{12}:`, echoed.Caller)

	traces := xray.New(xray.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint),
		Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""), HTTPClient: env.Client})
	summaries, err := traces.GetTraceSummaries(context.Background(), &xray.GetTraceSummariesInput{
		StartTime: aws.Time(time.Now().Add(-time.Minute)), EndTime: aws.Time(time.Now().Add(time.Minute)),
		FilterExpression: aws.String(`service(id(name: "tf-execute-echo", type: "AWS::Lambda::Function"))`),
	})
	require.NoError(t, err)
	require.Len(t, summaries.TraceSummaries, 1, "the function's Active tracing samples the stage's undecided request")

	env.Terraform(t, "plan", "-detailed-exitcode")
	env.Terraform(t, "destroy", "-auto-approve")
}
