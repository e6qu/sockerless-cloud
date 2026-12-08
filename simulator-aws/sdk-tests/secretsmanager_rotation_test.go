package aws_sdk_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	cttypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	smtypes "github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// smRotationFunctionSource is a rotation function in the shape of AWS's
// generic template: createSecret stores a random password as AWSPENDING under
// the token, finishSecret moves AWSCURRENT to it and reports the token on the
// queue DONE_QUEUE_URL names, and setSecret fails when FAIL_SET_SECRET is set.
const smRotationFunctionSource = `
import boto3
import os

def handler(event, context):
    sm = boto3.client("secretsmanager")
    arn, token, step = event["SecretId"], event["ClientRequestToken"], event["Step"]
    stages = sm.describe_secret(SecretId=arn)["VersionIdsToStages"]
    if token not in stages:
        raise ValueError("version %s has no stage" % token)
    if "AWSCURRENT" in stages[token]:
        return
    if "AWSPENDING" not in stages[token]:
        raise ValueError("version %s is not AWSPENDING" % token)
    if step == "createSecret":
        try:
            sm.get_secret_value(SecretId=arn, VersionId=token, VersionStage="AWSPENDING")
        except sm.exceptions.ResourceNotFoundException:
            password = sm.get_random_password(ExcludePunctuation=True)["RandomPassword"]
            sm.put_secret_value(SecretId=arn, ClientRequestToken=token, SecretString=password, VersionStages=["AWSPENDING"])
    elif step == "setSecret":
        if os.environ.get("FAIL_SET_SECRET"):
            raise RuntimeError("the service refused the new credential")
    elif step == "testSecret":
        pass
    elif step == "finishSecret":
        current = [v for v, s in stages.items() if "AWSCURRENT" in s][0]
        sm.update_secret_version_stage(SecretId=arn, VersionStage="AWSCURRENT", MoveToVersionId=token, RemoveFromVersionId=current)
        if os.environ.get("DONE_QUEUE_URL"):
            boto3.client("sqs").send_message(QueueUrl=os.environ["DONE_QUEUE_URL"], MessageBody=token)
    else:
        raise ValueError("unknown step %s" % step)
`

// smRotationFunction deploys the rotation function with env and, when admit
// is set, lets Secrets Manager invoke it. It returns the function's ARN.
func smRotationFunction(t *testing.T, env map[string]string, admit bool) string {
	t.Helper()
	lambdaAPI := lambdaClient()
	name := uniquename.New("sm-rotation")
	vars := map[string]string{"AWS_ENDPOINT_URL": fmt.Sprintf("http://host.docker.internal:%d", simPort)}
	for k, v := range env {
		vars[k] = v
	}
	fn, err := lambdaAPI.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName: aws.String(name),
		Role: aws.String(lambdaRole(t, "secretsmanager:DescribeSecret", "secretsmanager:GetSecretValue",
			"secretsmanager:PutSecretValue", "secretsmanager:UpdateSecretVersionStage",
			"secretsmanager:GetRandomPassword", "sqs:SendMessage")),
		Runtime:     lambdatypes.RuntimePython312,
		Handler:     aws.String("index.handler"),
		Timeout:     aws.Int32(30),
		Code:        &lambdatypes.FunctionCode{ZipFile: lambdaPythonSourceZip(t, smRotationFunctionSource)},
		Environment: &lambdatypes.Environment{Variables: vars},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = lambdaAPI.DeleteFunction(ctx, &lambda.DeleteFunctionInput{FunctionName: aws.String(name)})
	})
	if admit {
		_, err = lambdaAPI.AddPermission(ctx, &lambda.AddPermissionInput{
			FunctionName: aws.String(name),
			StatementId:  aws.String("SecretsManagerRotation"),
			Action:       aws.String("lambda:InvokeFunction"),
			Principal:    aws.String("secretsmanager.amazonaws.com"),
		})
		require.NoError(t, err)
	}
	return aws.ToString(fn.FunctionArn)
}

// TestSecretsManager_RotateSecretRunsTheRotationFunction expects RotateSecret
// to stage AWSPENDING under its token and invoke the function's four steps,
// so the function's new password becomes AWSCURRENT and the old value
// AWSPREVIOUS.
func TestSecretsManager_RotateSecretRunsTheRotationFunction(t *testing.T) {
	t.Parallel()
	c := smClient()
	queueAPI := sqsClient()
	queue, err := queueAPI.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String(uniquename.New("sm-rotated"))})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = queueAPI.DeleteQueue(ctx, &sqs.DeleteQueueInput{QueueUrl: queue.QueueUrl}) })
	containerQueueURL := strings.Replace(aws.ToString(queue.QueueUrl), baseURL,
		fmt.Sprintf("http://host.docker.internal:%d", simPort), 1)
	function := smRotationFunction(t, map[string]string{"DONE_QUEUE_URL": containerQueueURL}, true)

	name := uniquename.New("sm-rotate")
	smCreate(t, c, name, "original")
	original, err := c.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(name)})
	require.NoError(t, err)

	token := "44444444-4444-4444-8444-444444444444"
	rotated, err := c.RotateSecret(ctx, &secretsmanager.RotateSecretInput{
		SecretId:           aws.String(name),
		ClientRequestToken: aws.String(token),
		RotationLambdaARN:  aws.String(function),
		RotationRules:      &smtypes.RotationRulesType{AutomaticallyAfterDays: aws.Int64(30)},
	})
	require.NoError(t, err)
	assert.Equal(t, token, aws.ToString(rotated.VersionId))

	received, err := queueAPI.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
		QueueUrl: queue.QueueUrl, MaxNumberOfMessages: 1, WaitTimeSeconds: 20,
	})
	require.NoError(t, err)
	require.Len(t, received.Messages, 1, "finishSecret ran")
	assert.Equal(t, token, aws.ToString(received.Messages[0].Body))

	current, err := c.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(name)})
	require.NoError(t, err)
	assert.Equal(t, token, aws.ToString(current.VersionId))
	assert.NotEqual(t, "original", aws.ToString(current.SecretString))
	assert.Len(t, aws.ToString(current.SecretString), 32, "GetRandomPassword's default length")

	described, err := c.DescribeSecret(ctx, &secretsmanager.DescribeSecretInput{SecretId: aws.String(name)})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(described.RotationEnabled))
	assert.Equal(t, function, aws.ToString(described.RotationLambdaARN))
	assert.Equal(t, []string{"AWSPREVIOUS"}, described.VersionIdsToStages[aws.ToString(original.VersionId)])
	assert.ElementsMatch(t, []string{"AWSCURRENT", "AWSPENDING"}, described.VersionIdsToStages[token])
}

// TestSecretsManager_RotateSecretRefusals expects a rotation to need a
// function, a function whose policy admits Secrets Manager, and no other
// rotation in progress: a rotation whose setSecret step failed leaves its
// AWSPENDING version, which refuses the next.
func TestSecretsManager_RotateSecretRefusals(t *testing.T) {
	t.Parallel()
	c := smClient()
	name := uniquename.New("sm-rotate-refused")
	smCreate(t, c, name, "original")

	_, err := c.RotateSecret(ctx, &secretsmanager.RotateSecretInput{SecretId: aws.String(name)})
	assert.Equal(t, "InvalidRequestException", smErrorCode(t, err), "no rotation function")

	_, err = c.RotateSecret(ctx, &secretsmanager.RotateSecretInput{
		SecretId: aws.String(name), RotationLambdaARN: aws.String(smRotationFunction(t, nil, false)),
	})
	assert.Equal(t, "AccessDeniedException", smErrorCode(t, err), "the function's policy does not admit Secrets Manager")
	assert.Len(t, smStages(t, c, name), 1, "a refused rotation stages no version")

	failing := smRotationFunction(t, map[string]string{"FAIL_SET_SECRET": "1"}, true)
	first, err := c.RotateSecret(ctx, &secretsmanager.RotateSecretInput{
		SecretId: aws.String(name), RotationLambdaARN: aws.String(failing),
	})
	require.NoError(t, err)
	pending, err := c.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{
		SecretId: aws.String(name), VersionStage: aws.String("AWSPENDING"),
	})
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(first.VersionId), aws.ToString(pending.VersionId), "createSecret filled the staged version")

	_, err = c.RotateSecret(ctx, &secretsmanager.RotateSecretInput{SecretId: aws.String(name)})
	assert.Equal(t, "InvalidRequestException", smErrorCode(t, err), "a previous rotation isn't complete")
	current, err := c.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(name)})
	require.NoError(t, err)
	assert.Equal(t, "original", aws.ToString(current.SecretString))
}

// TestSecretsManager_RotationWindow expects a cron() ScheduleExpression and a
// Duration to set the rotation window, so NextRotationDate is the end of the
// next window, the latest the rotation occurs, and RotateSecret to refuse
// rules the rotation schedule page rules out.
func TestSecretsManager_RotationWindow(t *testing.T) {
	t.Parallel()
	c := smClient()
	name := uniquename.New("sm-rotation-window")
	smCreate(t, c, name, "original")
	function := smRotationFunction(t, nil, true)

	for _, refused := range []*smtypes.RotationRulesType{
		{AutomaticallyAfterDays: aws.Int64(30), ScheduleExpression: aws.String("rate(10 days)")},
		{ScheduleExpression: aws.String("rate(2 hours)")},
		{ScheduleExpression: aws.String("cron(30 10 * * ? *)")},
		{ScheduleExpression: aws.String("cron(0 22 * * ? *)"), Duration: aws.String("4h")},
	} {
		_, err := c.RotateSecret(ctx, &secretsmanager.RotateSecretInput{
			SecretId: aws.String(name), RotationLambdaARN: aws.String(function), RotateImmediately: aws.Bool(false), RotationRules: refused,
		})
		assert.Equal(t, "InvalidParameterException", smErrorCode(t, err), "%s %s", aws.ToString(refused.ScheduleExpression), aws.ToString(refused.Duration))
	}

	closes := func(at time.Time) time.Time {
		at = at.UTC()
		opens := time.Date(at.Year(), at.Month(), at.Day(), 10, 0, 0, 0, time.UTC)
		if !opens.After(at) {
			opens = opens.AddDate(0, 0, 1)
		}
		return opens.Add(2 * time.Hour)
	}
	before := closes(time.Now())
	_, err := c.RotateSecret(ctx, &secretsmanager.RotateSecretInput{
		SecretId: aws.String(name), RotationLambdaARN: aws.String(function), RotateImmediately: aws.Bool(false),
		RotationRules: &smtypes.RotationRulesType{ScheduleExpression: aws.String("cron(0 10 * * ? *)"), Duration: aws.String("2h")},
	})
	require.NoError(t, err)
	after := closes(time.Now())
	described, err := c.DescribeSecret(ctx, &secretsmanager.DescribeSecretInput{SecretId: aws.String(name)})
	require.NoError(t, err)
	require.NotNil(t, described.RotationRules)
	assert.Equal(t, "cron(0 10 * * ? *)", aws.ToString(described.RotationRules.ScheduleExpression))
	assert.Equal(t, "2h", aws.ToString(described.RotationRules.Duration))
	require.NotNil(t, described.NextRotationDate)
	next := described.NextRotationDate.UTC()
	assert.True(t, next.Equal(before) || next.Equal(after), "NextRotationDate %v, want the next 10:00 UTC window to close at 12:00 (%v)", next, after)
}

// TestSecretsManager_RotationServiceEvents expects a rotation that only tests
// the function, RotateImmediately false, to record TestRotationStarted and
// TestRotationSucceeded as AWS Service Events naming the secret.
func TestSecretsManager_RotationServiceEvents(t *testing.T) {
	t.Parallel()
	c := smClient()
	name := uniquename.New("sm-rotation-events")
	smCreate(t, c, name, "original")

	_, err := c.RotateSecret(ctx, &secretsmanager.RotateSecretInput{
		SecretId:          aws.String(name),
		RotationLambdaARN: aws.String(smRotationFunction(t, nil, true)),
		RotateImmediately: aws.Bool(false),
	})
	require.NoError(t, err)

	var service []string
	for _, event := range ctLookup(t, cloudTrailClient(), cttypes.LookupAttributeKeyResourceName, name) {
		var record struct {
			EventType string `json:"eventType"`
		}
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(event.CloudTrailEvent)), &record))
		if record.EventType == "AwsServiceEvent" {
			assert.Equal(t, "secretsmanager.amazonaws.com", aws.ToString(event.EventSource))
			service = append(service, aws.ToString(event.EventName))
		}
	}
	assert.Equal(t, []string{"TestRotationSucceeded", "TestRotationStarted"}, service, "newest first")
}
