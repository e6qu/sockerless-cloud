package aws_sdk_test

import (
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	iamtypes "github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var apigwLoggingRoleOnce sync.Once

// apigwLoggingRole creates the role set-up-logging has API Gateway write
// CloudWatch Logs with and names it on the account. Every test that sets
// the account's cloudwatchRoleArn sets this one, since the account is the
// Region's.
func apigwLoggingRole(t *testing.T) string {
	t.Helper()
	const arn = "arn:aws:iam::123456789012:role/apigateway-cloudwatch"
	apigwLoggingRoleOnce.Do(func() {
		_, err := iamClient().CreateRole(ctx, &iam.CreateRoleInput{
			RoleName:                 aws.String("apigateway-cloudwatch"),
			AssumeRolePolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"apigateway.amazonaws.com"},"Action":"sts:AssumeRole"}]}`),
		})
		var exists *iamtypes.EntityAlreadyExistsException
		if err != nil && !errors.As(err, &exists) {
			t.Fatal(err)
		}
	})
	_, err := apigwClient().UpdateAccount(ctx, &apigateway.UpdateAccountInput{
		PatchOperations: []apigwtypes.PatchOperation{apigwPatch("/cloudwatchRoleArn", arn)},
	})
	require.NoError(t, err)
	return arn
}

// TestAPIGateway_ExecuteStageObservability covers what a stage records of
// its requests: the access log line in the stage's format, the execution
// log its method settings' loggingLevel and dataTrace turn on, and the
// AWS/ApiGateway metrics, detailed ones by metricsEnabled.
func TestAPIGateway_ExecuteStageObservability(t *testing.T) {
	t.Parallel()
	apigwLoggingRole(t)
	c := apigwClient()
	apiID, ids := apigwRestAPI(t, c, "execute-observe", "/things", "/quiet")
	api, err := c.GetRestApi(ctx, &apigateway.GetRestApiInput{RestApiId: aws.String(apiID)})
	require.NoError(t, err)
	apigwMockMethod(t, c, apiID, ids["/things"], "GET", apigateway.PutMethodInput{}, `{"things": []}`)
	apigwMockMethod(t, c, apiID, ids["/quiet"], "GET", apigateway.PutMethodInput{}, `{"quiet": true}`)
	apigwDeploy(t, c, apiID, "prod", nil)

	logs := cwLogsClient()
	group := uniquename.New("/apigateway/access")
	_, err = logs.CreateLogGroup(ctx, &cloudwatchlogs.CreateLogGroupInput{LogGroupName: aws.String(group)})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = logs.DeleteLogGroup(ctx, &cloudwatchlogs.DeleteLogGroupInput{LogGroupName: aws.String(group)})
	})
	_, err = c.UpdateStage(ctx, &apigateway.UpdateStageInput{
		RestApiId: aws.String(apiID), StageName: aws.String("prod"),
		PatchOperations: []apigwtypes.PatchOperation{
			apigwPatch("/accessLogSettings/destinationArn", "arn:aws:logs:us-east-1:123456789012:log-group:"+group),
			apigwPatch("/accessLogSettings/format", `{"requestId":"$context.requestId","status":"$context.status","path":"$context.resourcePath","error":"$context.error.responseType","length":"$context.responseLength"}`),
			apigwPatch("/*/*/logging/loglevel", "INFO"),
			apigwPatch("/*/*/metrics/enabled", "true"),
			apigwPatch("/~1things/GET/logging/loglevel", "INFO"),
			apigwPatch("/~1things/GET/logging/dataTrace", "true"),
			apigwPatch("/~1things/GET/metrics/enabled", "true"),
			apigwPatch("/~1quiet/GET/logging/loglevel", "ERROR"),
		},
	})
	require.NoError(t, err)

	things := apigwInvoke(t, apiID, http.MethodGet, "/prod/things", "", nil)
	require.Equal(t, http.StatusOK, things.status, things.body)
	thingsID := things.header.Get("X-Amzn-Requestid")
	quiet := apigwInvoke(t, apiID, http.MethodGet, "/prod/quiet", "", nil)
	require.Equal(t, http.StatusOK, quiet.status)
	quietID := quiet.header.Get("X-Amzn-Requestid")
	missing := apigwInvoke(t, apiID, http.MethodGet, "/prod/nowhere", "", nil)
	require.Equal(t, http.StatusForbidden, missing.status)

	events := func(group string) []string {
		t.Helper()
		out, err := logs.FilterLogEvents(ctx, &cloudwatchlogs.FilterLogEventsInput{LogGroupName: aws.String(group)})
		require.NoError(t, err)
		var messages []string
		for _, e := range out.Events {
			messages = append(messages, aws.ToString(e.Message))
		}
		return messages
	}
	access := strings.Join(events(group), "\n")
	assert.Contains(t, access, `{"requestId":"`+thingsID+`","status":"200","path":"/things","error":"-","length":"14"}`)
	assert.Contains(t, access, `"status":"403","path":"-","error":"MISSING_AUTHENTICATION_TOKEN"`)

	execution := strings.Join(events("API-Gateway-Execution-Logs_"+apiID+"/prod"), "\n")
	assert.Contains(t, execution, "("+thingsID+") Method completed with status: 200")
	assert.Contains(t, execution, "("+thingsID+") Method response body after transformations: {\"things\": []}", "dataTrace logs the payloads")
	assert.NotContains(t, execution, "("+quietID+")", "ERROR logs only a request that failed")

	metrics, err := cloudwatchClient().ListMetrics(ctx, &cloudwatch.ListMetricsInput{
		Namespace: aws.String("AWS/ApiGateway"), MetricName: aws.String("Count"),
		Dimensions: []cwtypes.DimensionFilter{{Name: aws.String("ApiName"), Value: api.Name}},
	})
	require.NoError(t, err)
	var shapes []string
	for _, m := range metrics.Metrics {
		var names []string
		for _, d := range m.Dimensions {
			names = append(names, aws.ToString(d.Name)+"="+aws.ToString(d.Value))
		}
		shapes = append(shapes, strings.Join(names, ","))
	}
	name := aws.ToString(api.Name)
	assert.Contains(t, shapes, "ApiName="+name)
	assert.Contains(t, shapes, "ApiName="+name+",Stage=prod")
	assert.Contains(t, shapes, "ApiName="+name+",Method=GET,Resource=/things,Stage=prod", "metricsEnabled publishes the method's detailed metrics")
}
