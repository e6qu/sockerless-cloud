package apigatewaystage_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/xray"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayStageTerraform applies a REST API stage with stage variables,
// X-Ray tracing under a sampling rule and a group of the stack's own, a cache cluster, CloudWatch Logs access logging and tags,
// a client certificate, a documentation part and the documentation version
// the stage publishes and exports, a model a method response names, plus method settings
// for every method, and a usage plan with a method throttle on the stage and a
// quota, then checks a second plan is empty, calls the stage and reads its
// access log, execution log and detailed metrics, changes the plan's quota
// and method throttle in place, and destroys the stack.
func TestAPIGatewayStageTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")

	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	apiID := outputs["api_id"].Value
	require.Regexp(t, regexp.MustCompile(`^[a-z0-9]{10}$`), apiID)
	require.Regexp(t, regexp.MustCompile(`^[a-z0-9]{10}$`), outputs["root_resource_id"].Value)
	require.Regexp(t, regexp.MustCompile(`^[a-z0-9]{6}$`), outputs["model_id"].Value, "the AWS CLI's examples record six-character model and deployment IDs")
	require.Regexp(t, regexp.MustCompile(`^[a-z0-9]{6}$`), outputs["deployment_id"].Value)
	require.Equal(t, "arn:aws:apigateway:us-east-1::/restapis/"+apiID+"/stages/prod", outputs["stage_arn"].Value)
	require.Equal(t, "https://"+apiID+".execute-api.us-east-1.amazonaws.com/prod", outputs["invoke_url"].Value)
	require.Equal(t, "Lists the orders.", outputs["exported_get_description"].Value, "the stage's export carries its documentation version's method description")

	block, _ := pem.Decode([]byte(outputs["client_certificate_pem"].Value))
	require.NotNil(t, block, "pem_encoded_certificate is PEM")
	cert, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	require.Equal(t, outputs["client_certificate_id"].Value, cert.Subject.CommonName)

	env.Terraform(t, "plan", "-detailed-exitcode")

	proxy, err := url.Parse(env.BaseURL)
	require.NoError(t, err)
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxy)}}
	response, err := client.Get(strings.Replace(outputs["invoke_url"].Value, "https://", "http://", 1) + "/")
	require.NoError(t, err)
	response.Body.Close()
	requestID := response.Header.Get("X-Amzn-Requestid")
	require.NotEmpty(t, requestID)

	ctx := context.Background()
	creds := credentials.NewStaticCredentialsProvider("test", "test", "")
	logs := cloudwatchlogs.New(cloudwatchlogs.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), Credentials: creds, HTTPClient: env.Client})
	messages := func(group string) []string {
		t.Helper()
		events, err := logs.FilterLogEvents(ctx, &cloudwatchlogs.FilterLogEventsInput{LogGroupName: aws.String(group)})
		require.NoError(t, err)
		var lines []string
		for _, event := range events.Events {
			lines = append(lines, aws.ToString(event.Message))
		}
		return lines
	}
	require.Equal(t, []string{`{"requestId":"` + requestID + `"}`}, messages("/aws/apigateway/orders-access"), "the stage writes its access log in its format")
	require.Contains(t, messages("API-Gateway-Execution-Logs_"+apiID+"/prod"), fmt.Sprintf("(%s) Method completed with status: %d", requestID, response.StatusCode),
		"the */* method setting's INFO level writes the execution log")
	metrics := cloudwatch.New(cloudwatch.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), Credentials: creds, HTTPClient: env.Client})
	listed, err := metrics.ListMetrics(ctx, &cloudwatch.ListMetricsInput{
		Namespace: aws.String("AWS/ApiGateway"), MetricName: aws.String("Latency"),
		Dimensions: []cwtypes.DimensionFilter{{Name: aws.String("ApiName"), Value: aws.String("orders")}, {Name: aws.String("Resource"), Value: aws.String("/")}},
	})
	require.NoError(t, err)
	require.Len(t, listed.Metrics, 1, "metrics_enabled publishes the method's detailed metrics")

	require.Equal(t, "arn:aws:xray:us-east-1:123456789012:sampling-rule/tf-orders", outputs["sampling_rule_arn"].Value)
	traces := xray.New(xray.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), Credentials: creds, HTTPClient: env.Client})
	summaries, err := traces.GetTraceSummaries(ctx, &xray.GetTraceSummariesInput{
		StartTime: aws.Time(time.Now().Add(-time.Hour)), EndTime: aws.Time(time.Now().Add(time.Minute)),
		FilterExpression: aws.String(`group.name = "tf-orders" AND annotation[aws:api_id] = "` + apiID + `"`),
	})
	require.NoError(t, err)
	require.Len(t, summaries.TraceSummaries, 1, "the stack's sampling rule samples the call, and its group selects the trace")
	require.Equal(t, "orders/prod", aws.ToString(summaries.TraceSummaries[0].EntryPoint.Name))

	planID := outputs["usage_plan_id"].Value
	changed := []string{"-var", "quota_limit=7000", "-var", "method_rate_limit=8"}
	env.Terraform(t, append([]string{"apply", "-auto-approve"}, changed...)...)
	env.Terraform(t, append([]string{"plan", "-detailed-exitcode"}, changed...)...)
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	require.Equal(t, planID, outputs["usage_plan_id"].Value, "the quota and throttle change in place")

	env.Terraform(t, append([]string{"destroy", "-auto-approve"}, changed...)...)
}
