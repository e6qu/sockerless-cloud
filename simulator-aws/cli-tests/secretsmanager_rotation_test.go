package aws_cli_test

import (
	"archive/zip"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/require"
)

// smCLIRotationFunctionSource is a rotation function in the shape of AWS's
// generic template: createSecret stores a random password as AWSPENDING under
// the token, and finishSecret moves AWSCURRENT to it and reports the token on
// the queue DONE_QUEUE_URL names.
const smCLIRotationFunctionSource = `
import boto3
import os

def handler(event, context):
    sm = boto3.client("secretsmanager")
    arn, token, step = event["SecretId"], event["ClientRequestToken"], event["Step"]
    stages = sm.describe_secret(SecretId=arn)["VersionIdsToStages"]
    if "AWSCURRENT" in stages[token]:
        return
    if step == "createSecret":
        try:
            sm.get_secret_value(SecretId=arn, VersionId=token, VersionStage="AWSPENDING")
        except sm.exceptions.ResourceNotFoundException:
            password = sm.get_random_password(ExcludePunctuation=True)["RandomPassword"]
            sm.put_secret_value(SecretId=arn, ClientRequestToken=token, SecretString=password, VersionStages=["AWSPENDING"])
    elif step == "finishSecret":
        current = [v for v, s in stages.items() if "AWSCURRENT" in s][0]
        sm.update_secret_version_stage(SecretId=arn, VersionStage="AWSCURRENT", MoveToVersionId=token, RemoveFromVersionId=current)
        boto3.client("sqs").send_message(QueueUrl=os.environ["DONE_QUEUE_URL"], MessageBody=token)
`

// smCLIRotationFunction deploys the rotation function, reporting to doneQueue,
// lets Secrets Manager invoke it, and returns its ARN.
func smCLIRotationFunction(t *testing.T, doneQueue string) string {
	t.Helper()
	name := uniquename.New("cli-sm-rotation")
	zipPath := filepath.Join(t.TempDir(), name+".zip")
	f, err := os.Create(zipPath)
	require.NoError(t, err)
	w := zip.NewWriter(f)
	fw, err := w.Create("index.py")
	require.NoError(t, err)
	_, err = fw.Write([]byte(smCLIRotationFunctionSource))
	require.NoError(t, err)
	require.NoError(t, w.Close())
	require.NoError(t, f.Close())

	queue, err := url.Parse(doneQueue)
	require.NoError(t, err)
	sim, err := url.Parse(baseURL)
	require.NoError(t, err)
	queue.Host = "host.docker.internal:" + sim.Port()

	role := cliRoleAllowing(t, "lambda.amazonaws.com", "secretsmanager:DescribeSecret", "secretsmanager:GetSecretValue",
		"secretsmanager:PutSecretValue", "secretsmanager:UpdateSecretVersionStage",
		"secretsmanager:GetRandomPassword", "sqs:SendMessage")
	var created struct {
		FunctionArn string `json:"FunctionArn"`
	}
	parseJSON(t, runCLI(t, awsCLI("lambda", "create-function",
		"--function-name", name,
		"--runtime", "python3.12",
		"--role", role,
		"--handler", "index.handler",
		"--timeout", "30",
		"--zip-file", "fileb://"+zipPath,
		"--environment", `{"Variables":{"AWS_ENDPOINT_URL":"http://host.docker.internal:`+sim.Port()+`","DONE_QUEUE_URL":"`+queue.String()+`"}}`,
		"--output", "json")), &created)
	t.Cleanup(func() { _ = awsCLI("lambda", "delete-function", "--function-name", name).Run() })
	runCLI(t, awsCLI("lambda", "add-permission",
		"--function-name", name,
		"--statement-id", "SecretsManagerRotation",
		"--action", "lambda:InvokeFunction",
		"--principal", "secretsmanager.amazonaws.com"))
	return created.FunctionArn
}

// TestSecretsManagerCLI_RotationServiceEvents expects rotate-secret with
// --no-rotate-immediately to record TestRotationStarted and
// TestRotationSucceeded as AWS Service Events naming the secret.
func TestSecretsManagerCLI_RotationServiceEvents(t *testing.T) {
	t.Parallel()
	name := smCLIName("cli-rotation-events")
	smCLICreate(t, name, "v1")
	runCLI(t, awsCLI("secretsmanager", "rotate-secret",
		"--secret-id", name,
		"--rotation-lambda-arn", smCLIRotationFunction(t, ""),
		"--no-rotate-immediately"))

	var events []string
	parseJSON(t, runCLI(t, awsCLI("cloudtrail", "lookup-events",
		"--lookup-attributes", "AttributeKey=ResourceName,AttributeValue="+name,
		"--query", "Events[?EventSource=='secretsmanager.amazonaws.com' && contains(CloudTrailEvent, 'AwsServiceEvent')].EventName",
		"--output", "json")), &events)
	require.Equal(t, []string{"TestRotationSucceeded", "TestRotationStarted"}, events, "newest first")
}
