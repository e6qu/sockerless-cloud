package appconfig_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/appconfigdata"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestAppConfigTerraform applies an AWS AppConfig application whose hosted
// configuration deploys at once, and an HTTP API whose
// AppConfig-GetConfiguration integration serves it; it reads the
// configuration through the API and through a configuration session, then
// destroys the stack.
func TestAppConfigTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")

	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	require.Equal(t, "COMPLETE", outputs["deployment_state"].Value)

	proxy, err := url.Parse(env.BaseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	request, err := http.NewRequest(http.MethodGet, strings.Replace(outputs["api_endpoint"].Value, "https://", "http://", 1)+"/config", nil)
	require.NoError(t, err)
	request.Header.Set("client-id", "edge-1")
	response, err := client.Do(request)
	require.NoError(t, err)
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.StatusCode, string(body))
	require.JSONEq(t, `{"theme":"dark"}`, string(body))

	ctx := context.Background()
	data := appconfigdata.New(appconfigdata.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint),
		Credentials: credentials.NewStaticCredentialsProvider("test", "test", ""), HTTPClient: env.Client})
	session, err := data.StartConfigurationSession(ctx, &appconfigdata.StartConfigurationSessionInput{
		ApplicationIdentifier: aws.String(outputs["application_id"].Value), EnvironmentIdentifier: aws.String("live"),
		ConfigurationProfileIdentifier: aws.String("settings")})
	require.NoError(t, err)
	latest, err := data.GetLatestConfiguration(ctx, &appconfigdata.GetLatestConfigurationInput{ConfigurationToken: session.InitialConfigurationToken})
	require.NoError(t, err)
	require.JSONEq(t, `{"theme":"dark"}`, string(latest.Configuration))

	env.Terraform(t, "plan", "-detailed-exitcode")
	env.Terraform(t, "destroy", "-auto-approve")
}
