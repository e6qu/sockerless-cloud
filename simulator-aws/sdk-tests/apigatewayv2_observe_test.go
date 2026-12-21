package aws_sdk_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	apigwv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayV2_AccessLogsAndMetrics sends an HTTP API stage's access
// log to a CloudWatch Logs log group in the stage's format and reads the
// stage's AWS/ApiGateway metrics, with detailed metrics on.
func TestAPIGatewayV2_AccessLogsAndMetrics(t *testing.T) {
	t.Parallel()
	backend := apigwv2Backend(t)
	c := apigwv2Client()
	logs := cloudwatchlogs.NewFromConfig(sdkConfig(), func(o *cloudwatchlogs.Options) { o.BaseEndpoint = aws.String(baseURL) })
	metrics := cloudwatch.NewFromConfig(sdkConfig(), func(o *cloudwatch.Options) { o.BaseEndpoint = aws.String(baseURL) })

	group := uniquename.New("/aws/vendedlogs/v2-access")
	_, err := logs.CreateLogGroup(ctx, &cloudwatchlogs.CreateLogGroupInput{LogGroupName: aws.String(group)})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = logs.DeleteLogGroup(ctx, &cloudwatchlogs.DeleteLogGroupInput{LogGroupName: aws.String(group)})
	})
	described, err := logs.DescribeLogGroups(ctx, &cloudwatchlogs.DescribeLogGroupsInput{LogGroupNamePrefix: aws.String(group)})
	require.NoError(t, err)
	require.Len(t, described.LogGroups, 1)
	groupARN := aws.ToString(described.LogGroups[0].Arn)

	apiID := apigwv2HTTPAPI(t, c, "v2-observe", nil)
	pets, err := c.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeHttpProxy, IntegrationMethod: aws.String("GET"),
		IntegrationUri: aws.String(backend + "/pets/{id}"), PayloadFormatVersion: aws.String("1.0"),
	})
	require.NoError(t, err)
	apigwv2Route(t, c, apiID, "GET /pets/{id}", aws.ToString(pets.IntegrationId), nil)
	format := `{"requestId":"$context.requestId","routeKey":"$context.routeKey","status":"$context.status",` +
		`"responseLength":"$context.responseLength","path":"$context.path","error":"$context.error.message",` +
		`"integrationStatus":"$context.integration.status","method":"$context.httpMethod","stage":"$context.stage"}`
	_, err = c.CreateStage(ctx, &apigatewayv2.CreateStageInput{
		ApiId: aws.String(apiID), StageName: aws.String("prod"), AutoDeploy: aws.Bool(true),
		AccessLogSettings:    &apigwv2types.AccessLogSettings{DestinationArn: aws.String(groupARN), Format: aws.String(format)},
		DefaultRouteSettings: &apigwv2types.RouteSettings{DetailedMetricsEnabled: aws.Bool(true)},
	})
	require.NoError(t, err)

	began := time.Now().Add(-time.Minute)
	served := apigwInvoke(t, apiID, http.MethodGet, "/prod/pets/7", "", nil)
	require.Equal(t, http.StatusOK, served.status, served.body)
	missing := apigwInvoke(t, apiID, http.MethodGet, "/prod/nowhere", "", nil)
	require.Equal(t, http.StatusNotFound, missing.status, missing.body)

	events, err := logs.FilterLogEvents(ctx, &cloudwatchlogs.FilterLogEventsInput{LogGroupName: aws.String(group)})
	require.NoError(t, err)
	require.Len(t, events.Events, 2, "API Gateway writes one line a request")
	lines := map[string]map[string]any{}
	for _, event := range events.Events {
		var line map[string]any
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(event.Message)), &line), aws.ToString(event.Message))
		lines[line["requestId"].(string)] = line
	}
	assert.Equal(t, map[string]any{
		"requestId": served.header.Get("Apigw-Requestid"), "routeKey": "GET /pets/{id}", "status": "200",
		"responseLength": strconv.Itoa(len(served.body)), "path": "/prod/pets/7", "error": "-",
		"integrationStatus": "200", "method": "GET", "stage": "prod",
	}, lines[served.header.Get("Apigw-Requestid")])
	assert.Equal(t, map[string]any{
		"requestId": missing.header.Get("Apigw-Requestid"), "routeKey": "-", "status": "404",
		"responseLength": strconv.Itoa(len(missing.body)), "path": "/prod/nowhere", "error": "Not Found",
		"integrationStatus": "-", "method": "GET", "stage": "prod",
	}, lines[missing.header.Get("Apigw-Requestid")])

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
	stage := cwtypes.Dimension{Name: aws.String("Stage"), Value: aws.String("prod")}
	assert.Equal(t, 2.0, sum("Count", api))
	assert.Equal(t, 2.0, sum("Count", api, stage))
	assert.Equal(t, 1.0, sum("4xx", api, stage))
	assert.Equal(t, 0.0, sum("5xx", api, stage))
	assert.Equal(t, 1.0, sum("Count", api, cwtypes.Dimension{Name: aws.String("Method"), Value: aws.String("GET")},
		cwtypes.Dimension{Name: aws.String("Resource"), Value: aws.String("/pets/{id}")}, stage),
		"detailed metrics name the route's method and resource")

	listed, err := metrics.ListMetrics(ctx, &cloudwatch.ListMetricsInput{
		Namespace: aws.String("AWS/ApiGateway"), MetricName: aws.String("IntegrationLatency"),
		Dimensions: []cwtypes.DimensionFilter{{Name: aws.String("ApiId"), Value: aws.String(apiID)}},
	})
	require.NoError(t, err)
	assert.Len(t, listed.Metrics, 3, "only the request that reached its integration reports the integration's latency, under each dimension set")
}
