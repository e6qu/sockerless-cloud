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
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestAppConfigTerraform applies an AWS AppConfig application whose hosted
// configuration deploys at once, with a custom extension and the AWS
// authored Amazon SQS notification extension associated, and an HTTP API
// whose AppConfig-GetConfiguration integration serves it; it reads the
// extensions' notices off a queue it creates outside the stack and the configuration through the API
// and through a configuration session, then destroys the stack.
func TestAppConfigTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	ctx := context.Background()
	creds := credentials.NewStaticCredentialsProvider("test", "test", "")
	queue := sqs.New(sqs.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), Credentials: creds, HTTPClient: env.Client})
	created, err := queue.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String("tf-appconfig-deployments")})
	require.NoError(t, err)
	attributes, err := queue.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{QueueUrl: created.QueueUrl,
		AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn}})
	require.NoError(t, err)
	queueARN := attributes.Attributes[string(sqstypes.QueueAttributeNameQueueArn)]
	account := strings.Split(queueARN, ":")[4]
	_, err = queue.SetQueueAttributes(ctx, &sqs.SetQueueAttributesInput{QueueUrl: created.QueueUrl, Attributes: map[string]string{
		"Policy": `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"appconfig.amazonaws.com"},` +
			`"Action":"sqs:SendMessage","Resource":"` + queueARN + `","Condition":{"StringEquals":{"aws:SourceAccount":"` + account + `"}}}]}`,
	}})
	require.NoError(t, err)
	t.Setenv("TF_VAR_queue_arn", queueARN)
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")

	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	require.Equal(t, "COMPLETE", outputs["deployment_state"].Value)
	require.Equal(t, "1", outputs["extension_version"].Value)

	notices := map[string][]map[string]string{}
	for received := 0; received < 3; {
		out, err := queue.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: created.QueueUrl, WaitTimeSeconds: 20, MaxNumberOfMessages: 10})
		require.NoError(t, err)
		require.NotEmpty(t, out.Messages, "the queue received %d of 3 deployment notices", received)
		for _, m := range out.Messages {
			var body struct {
				Type       string
				Parameters map[string]string
			}
			require.NoError(t, json.Unmarshal([]byte(aws.ToString(m.Body)), &body))
			notices[body.Type] = append(notices[body.Type], body.Parameters)
			received++
		}
	}
	require.Len(t, notices["OnDeploymentStart"], 1, "the authored extension notices the start")
	require.ElementsMatch(t, []map[string]string{{"OWNER": "web"}, {"queueArn": queueARN}},
		notices["OnDeploymentComplete"], "both extensions notice the completion")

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

	data := appconfigdata.New(appconfigdata.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint),
		Credentials: creds, HTTPClient: env.Client})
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
