package aws_sdk_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	apigwv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// apigwv2LoggingPolicy grants what http-api-logging requires of a user who
// turns on an HTTP API stage's access logging, beside apigateway:*.
const apigwv2LoggingPolicy = `{"Version":"2012-10-17","Statement":[
	{"Effect":"Allow","Action":"apigateway:*","Resource":"*"},
	{"Effect":"Allow","Action":["logs:CreateLogDelivery","logs:PutResourcePolicy","logs:UpdateLogDelivery","logs:DeleteLogDelivery",
		"logs:CreateLogGroup","logs:DescribeResourcePolicies","logs:GetLogDelivery","logs:ListLogDeliveries"],"Resource":"*"}]}`

// TestAPIGatewayV2_AccessLogPermissions covers the log delivery permissions
// a user needs to turn on an HTTP API stage's access logging: CreateStage
// and UpdateStage refuse a user without them, and a stage without access
// logging needs none.
func TestAPIGatewayV2_AccessLogPermissions(t *testing.T) {
	t.Parallel()
	as := func(akid, secret string) *apigatewayv2.Client {
		cfg := sdkConfig()
		cfg.Credentials = credentials.NewStaticCredentialsProvider(akid, secret, "")
		return apigatewayv2.NewFromConfig(cfg, func(o *apigatewayv2.Options) { o.BaseEndpoint = aws.String(baseURL) })
	}
	gatewayOnly := as(restrictedCredential(t, "v2-logging-none", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"apigateway:*","Resource":"*"}]}`))
	logger := as(restrictedCredential(t, "v2-logging-all", apigwv2LoggingPolicy))
	apiID := apigwv2HTTPAPI(t, apigwv2Client(), "v2-logging-permissions", nil)
	logs := &apigwv2types.AccessLogSettings{
		DestinationArn: aws.String("arn:aws:logs:us-east-1:123456789012:log-group:v2-logging-permissions"),
		Format:         aws.String(`{"requestId":"$context.requestId"}`),
	}

	_, err := gatewayOnly.CreateStage(ctx, &apigatewayv2.CreateStageInput{ApiId: aws.String(apiID), StageName: aws.String("logged"), AccessLogSettings: logs})
	var badRequest *apigwv2types.BadRequestException
	require.ErrorAs(t, err, &badRequest, "a user without the log delivery permissions")
	assert.Equal(t, "Insufficient permissions to enable logging", aws.ToString(badRequest.Message))
	_, err = gatewayOnly.CreateStage(ctx, &apigatewayv2.CreateStageInput{ApiId: aws.String(apiID), StageName: aws.String("quiet")})
	require.NoError(t, err, "a stage without access logging needs no log delivery permission")
	_, err = gatewayOnly.UpdateStage(ctx, &apigatewayv2.UpdateStageInput{ApiId: aws.String(apiID), StageName: aws.String("quiet"), AccessLogSettings: logs})
	require.ErrorAs(t, err, &badRequest, "turning logging on later needs the same permissions")

	_, err = logger.CreateStage(ctx, &apigatewayv2.CreateStageInput{ApiId: aws.String(apiID), StageName: aws.String("logged"), AccessLogSettings: logs})
	require.NoError(t, err)
	_, err = logger.UpdateStage(ctx, &apigatewayv2.UpdateStageInput{ApiId: aws.String(apiID), StageName: aws.String("quiet"), AccessLogSettings: logs})
	require.NoError(t, err)
}
