package aws_cli_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func smCLIName(prefix string) string {
	return prefix + "-" + strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "-")
}

func smCLICreate(t *testing.T, name, value string) {
	t.Helper()
	runCLI(t, awsCLI("secretsmanager", "create-secret",
		"--name", name,
		"--secret-string", value,
		"--output", "json"))
	t.Cleanup(func() {
		_ = awsCLI("secretsmanager", "delete-secret",
			"--secret-id", name,
			"--force-delete-without-recovery").Run()
	})
}

func TestSecretsManagerCLI_ResourcePolicy(t *testing.T) {
	t.Parallel()
	name := smCLIName("cli-rp")
	smCLICreate(t, name, "v1")

	const policy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::123456789012:root"},"Action":"secretsmanager:GetSecretValue","Resource":"*"}]}`

	putOut := runCLI(t, awsCLI("secretsmanager", "put-resource-policy",
		"--secret-id", name,
		"--resource-policy", policy,
		"--output", "json"))
	var put struct {
		ARN  string `json:"ARN"`
		Name string `json:"Name"`
	}
	parseJSON(t, putOut, &put)
	assert.Equal(t, name, put.Name)

	getOut := runCLI(t, awsCLI("secretsmanager", "get-resource-policy",
		"--secret-id", name,
		"--output", "json"))
	var get struct {
		ResourcePolicy string `json:"ResourcePolicy"`
	}
	parseJSON(t, getOut, &get)
	assert.JSONEq(t, policy, get.ResourcePolicy)

	delOut := runCLI(t, awsCLI("secretsmanager", "delete-resource-policy",
		"--secret-id", name,
		"--output", "json"))
	var del struct {
		Name string `json:"Name"`
	}
	parseJSON(t, delOut, &del)
	assert.Equal(t, name, del.Name)
}

func TestSecretsManagerCLI_ValidateResourcePolicy(t *testing.T) {
	t.Parallel()
	name := smCLIName("cli-vrp")
	smCLICreate(t, name, "v1")

	out := runCLI(t, awsCLI("secretsmanager", "validate-resource-policy",
		"--secret-id", name,
		"--resource-policy", `{"Version":"2012-10-17","Statement":[]}`,
		"--output", "json"))
	var res struct {
		PolicyValidationPassed bool `json:"PolicyValidationPassed"`
		ValidationErrors       []struct {
			CheckName string `json:"CheckName"`
		} `json:"ValidationErrors"`
	}
	parseJSON(t, out, &res)
	assert.True(t, res.PolicyValidationPassed)
	assert.Empty(t, res.ValidationErrors)
}

func TestSecretsManagerCLI_DeleteRestore(t *testing.T) {
	t.Parallel()
	name := smCLIName("cli-restore")
	smCLICreate(t, name, "v1")

	out := runCLIExpectError(t, awsCLI("secretsmanager", "delete-secret",
		"--secret-id", name, "--recovery-window-in-days", "31"))
	assert.Contains(t, out, "InvalidParameterException", "the recovery window runs 7 to 30 days")

	delOut := runCLI(t, awsCLI("secretsmanager", "delete-secret",
		"--secret-id", name,
		"--recovery-window-in-days", "7",
		"--output", "json"))
	var del struct {
		Name         string `json:"Name"`
		DeletionDate string `json:"DeletionDate"`
	}
	parseJSON(t, delOut, &del)
	assert.Equal(t, name, del.Name)
	assert.NotEmpty(t, del.DeletionDate)

	require.Error(t, awsCLI("secretsmanager", "get-secret-value", "--secret-id", name).Run())

	restOut := runCLI(t, awsCLI("secretsmanager", "restore-secret",
		"--secret-id", name,
		"--output", "json"))
	var rest struct {
		Name string `json:"Name"`
	}
	parseJSON(t, restOut, &rest)
	assert.Equal(t, name, rest.Name)

	getOut := runCLI(t, awsCLI("secretsmanager", "get-secret-value",
		"--secret-id", name,
		"--output", "json"))
	var get struct {
		SecretString string `json:"SecretString"`
	}
	parseJSON(t, getOut, &get)
	assert.Equal(t, "v1", get.SecretString)
}

// TestSecretsManagerCLI_RotateAndCancel expects rotate-secret to run the
// rotation function's steps, so the function's new value becomes AWSCURRENT
// under the request's token, and cancel-rotate-secret to turn rotation off.
func TestSecretsManagerCLI_RotateAndCancel(t *testing.T) {
	t.Parallel()
	name := smCLIName("cli-rotate")
	smCLICreate(t, name, "v1")

	var queue struct {
		QueueUrl string `json:"QueueUrl"`
	}
	queueName := smCLIName("cli-rotated")
	parseJSON(t, runCLI(t, awsCLI("sqs", "create-queue", "--queue-name", queueName, "--output", "json")), &queue)
	t.Cleanup(func() { _ = awsCLI("sqs", "delete-queue", "--queue-url", queue.QueueUrl).Run() })
	function := smCLIRotationFunction(t, queue.QueueUrl)

	token := "55555555-5555-4555-8555-555555555555"
	rotOut := runCLI(t, awsCLI("secretsmanager", "rotate-secret",
		"--secret-id", name,
		"--client-request-token", token,
		"--rotation-lambda-arn", function,
		"--rotation-rules", `{"AutomaticallyAfterDays":30}`,
		"--output", "json"))
	var rot struct {
		Name      string `json:"Name"`
		VersionId string `json:"VersionId"`
	}
	parseJSON(t, rotOut, &rot)
	assert.Equal(t, name, rot.Name)
	assert.Equal(t, token, rot.VersionId)

	var received struct {
		Messages []struct {
			Body string `json:"Body"`
		} `json:"Messages"`
	}
	parseJSON(t, runCLI(t, awsCLI("sqs", "receive-message", "--queue-url", queue.QueueUrl,
		"--wait-time-seconds", "20", "--output", "json")), &received)
	require.Len(t, received.Messages, 1, "finishSecret ran")
	assert.Equal(t, token, received.Messages[0].Body)

	var current struct {
		VersionId    string `json:"VersionId"`
		SecretString string `json:"SecretString"`
	}
	parseJSON(t, runCLI(t, awsCLI("secretsmanager", "get-secret-value", "--secret-id", name, "--output", "json")), &current)
	assert.Equal(t, token, current.VersionId)
	assert.NotEqual(t, "v1", current.SecretString)

	descOut := runCLI(t, awsCLI("secretsmanager", "describe-secret",
		"--secret-id", name,
		"--output", "json"))
	var desc struct {
		RotationEnabled   bool   `json:"RotationEnabled"`
		RotationLambdaARN string `json:"RotationLambdaARN"`
	}
	parseJSON(t, descOut, &desc)
	assert.True(t, desc.RotationEnabled)
	assert.Equal(t, function, desc.RotationLambdaARN)

	cancelOut := runCLI(t, awsCLI("secretsmanager", "cancel-rotate-secret",
		"--secret-id", name,
		"--output", "json"))
	var cancel struct {
		Name string `json:"Name"`
	}
	parseJSON(t, cancelOut, &cancel)
	assert.Equal(t, name, cancel.Name)
	parseJSON(t, runCLI(t, awsCLI("secretsmanager", "describe-secret", "--secret-id", name, "--output", "json")), &desc)
	assert.False(t, desc.RotationEnabled)
}

func TestSecretsManagerCLI_BatchGetSecretValue(t *testing.T) {
	t.Parallel()
	n1 := smCLIName("cli-batch1")
	n2 := smCLIName("cli-batch2")
	smCLICreate(t, n1, "one")
	smCLICreate(t, n2, "two")

	out := runCLI(t, awsCLI("secretsmanager", "batch-get-secret-value",
		"--secret-id-list", n1, n2,
		"--output", "json"))
	var res struct {
		SecretValues []struct {
			Name         string `json:"Name"`
			SecretString string `json:"SecretString"`
		} `json:"SecretValues"`
	}
	parseJSON(t, out, &res)
	values := map[string]string{}
	for _, sv := range res.SecretValues {
		values[sv.Name] = sv.SecretString
	}
	assert.Equal(t, "one", values[n1])
	assert.Equal(t, "two", values[n2])
}

func TestSecretsManagerCLI_UpdateSecretVersionStage(t *testing.T) {
	t.Parallel()
	name := smCLIName("cli-stage")
	smCLICreate(t, name, "v1")

	v1Out := runCLI(t, awsCLI("secretsmanager", "get-secret-value",
		"--secret-id", name, "--output", "json"))
	var v1 struct {
		VersionId string `json:"VersionId"`
	}
	parseJSON(t, v1Out, &v1)

	putOut := runCLI(t, awsCLI("secretsmanager", "put-secret-value",
		"--secret-id", name, "--secret-string", "v2", "--output", "json"))
	var put struct {
		VersionId string `json:"VersionId"`
	}
	parseJSON(t, putOut, &put)

	updOut := runCLI(t, awsCLI("secretsmanager", "update-secret-version-stage",
		"--secret-id", name,
		"--version-stage", "AWSCURRENT",
		"--remove-from-version-id", put.VersionId,
		"--move-to-version-id", v1.VersionId,
		"--output", "json"))
	var upd struct {
		Name string `json:"Name"`
	}
	parseJSON(t, updOut, &upd)
	assert.Equal(t, name, upd.Name)

	curOut := runCLI(t, awsCLI("secretsmanager", "get-secret-value",
		"--secret-id", name, "--version-stage", "AWSCURRENT", "--output", "json"))
	var cur struct {
		SecretString string `json:"SecretString"`
	}
	parseJSON(t, curOut, &cur)
	assert.Equal(t, "v1", cur.SecretString)
}

func TestSecretsManagerCLI_Replication(t *testing.T) {
	t.Parallel()
	name := smCLIName("cli-replica")
	smCLICreate(t, name, "v1")

	repOut := runCLI(t, awsCLI("secretsmanager", "replicate-secret-to-regions",
		"--secret-id", name,
		"--add-replica-regions", "Region=us-west-2", "Region=eu-west-1",
		"--output", "json"))
	var rep struct {
		ReplicationStatus []struct {
			Region string `json:"Region"`
			Status string `json:"Status"`
		} `json:"ReplicationStatus"`
	}
	parseJSON(t, repOut, &rep)
	require.Len(t, rep.ReplicationStatus, 2)

	westGet := awsCLI("secretsmanager", "get-secret-value",
		"--secret-id", name, "--output", "json")
	westGet.Env = append(westGet.Env, "AWS_DEFAULT_REGION=us-west-2")
	westOut := runCLI(t, westGet)
	var westValue struct {
		ARN          string `json:"ARN"`
		SecretString string `json:"SecretString"`
	}
	parseJSON(t, westOut, &westValue)
	assert.Contains(t, westValue.ARN, ":secretsmanager:us-west-2:")
	assert.Equal(t, "v1", westValue.SecretString)

	rmOut := runCLI(t, awsCLI("secretsmanager", "remove-regions-from-replication",
		"--secret-id", name,
		"--remove-replica-regions", "us-west-2",
		"--output", "json"))
	var rm struct {
		ReplicationStatus []struct {
			Region string `json:"Region"`
		} `json:"ReplicationStatus"`
	}
	parseJSON(t, rmOut, &rm)
	require.Len(t, rm.ReplicationStatus, 1)
	assert.Equal(t, "eu-west-1", rm.ReplicationStatus[0].Region)

	stopCmd := awsCLI("secretsmanager", "stop-replication-to-replica",
		"--secret-id", name,
		"--output", "json")
	stopCmd.Env = append(stopCmd.Env, "AWS_DEFAULT_REGION=eu-west-1")
	stopOut := runCLI(t, stopCmd)
	var stop struct {
		ARN string `json:"ARN"`
	}
	parseJSON(t, stopOut, &stop)
	assert.Contains(t, stop.ARN, ":secret:"+name+"-")
	assert.Contains(t, stop.ARN, ":secretsmanager:eu-west-1:")
}

// TestSecretsManagerCLI_RotationWindow expects rotate-secret to store a rate()
// schedule and its Duration, and to refuse a rotation more often than every
// four hours.
func TestSecretsManagerCLI_RotationWindow(t *testing.T) {
	t.Parallel()
	name := smCLIName("cli-rotation-window")
	smCLICreate(t, name, "v1")
	var queue struct {
		QueueUrl string `json:"QueueUrl"`
	}
	parseJSON(t, runCLI(t, awsCLI("sqs", "create-queue", "--queue-name", smCLIName("cli-window"), "--output", "json")), &queue)
	t.Cleanup(func() { _ = awsCLI("sqs", "delete-queue", "--queue-url", queue.QueueUrl).Run() })
	function := smCLIRotationFunction(t, queue.QueueUrl)

	out, err := awsCLI("secretsmanager", "rotate-secret", "--secret-id", name, "--rotation-lambda-arn", function,
		"--no-rotate-immediately", "--rotation-rules", `{"ScheduleExpression":"rate(2 hours)"}`).CombinedOutput()
	require.Error(t, err, string(out))
	assert.Contains(t, string(out), "InvalidParameterException")

	runCLI(t, awsCLI("secretsmanager", "rotate-secret", "--secret-id", name, "--rotation-lambda-arn", function,
		"--no-rotate-immediately", "--rotation-rules", `{"ScheduleExpression":"rate(4 hours)","Duration":"3h"}`, "--output", "json"))
	var desc struct {
		RotationRules struct {
			ScheduleExpression string `json:"ScheduleExpression"`
			Duration           string `json:"Duration"`
		} `json:"RotationRules"`
		NextRotationDate string `json:"NextRotationDate"`
	}
	parseJSON(t, runCLI(t, awsCLI("secretsmanager", "describe-secret", "--secret-id", name, "--output", "json")), &desc)
	assert.Equal(t, "rate(4 hours)", desc.RotationRules.ScheduleExpression)
	assert.Equal(t, "3h", desc.RotationRules.Duration)
	closes, err := time.Parse(time.RFC3339, desc.NextRotationDate)
	require.NoError(t, err)
	closes = closes.UTC()
	assert.Equal(t, 3, closes.Hour()%4, "a four-hour window from midnight closes three hours after it opens: %v", closes)
}
