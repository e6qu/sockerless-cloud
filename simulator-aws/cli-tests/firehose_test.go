package aws_cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFirehoseCLI_DeliveryStreamWritesS3(t *testing.T) {
	t.Parallel()
	const (
		name   = "cli-firehose-stream"
		bucket = "cli-firehose-bucket"
		role   = "cli-firehose-delivery"
	)
	createdRole := runCLI(t, awsCLI("iam", "create-role",
		"--role-name", role,
		"--assume-role-policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"firehose.amazonaws.com"},"Action":"sts:AssumeRole"}]}`,
		"--output", "json"))
	var roleOutput struct {
		Role struct {
			ARN string `json:"Arn"`
		} `json:"Role"`
	}
	parseJSON(t, createdRole, &roleOutput)
	require.NotEmpty(t, roleOutput.Role.ARN)
	runCLI(t, awsCLI("iam", "put-role-policy",
		"--role-name", role,
		"--policy-name", "delivery",
		"--policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetBucketLocation","s3:ListBucket","s3:PutObject"],"Resource":"*"}]}`))
	t.Cleanup(func() {
		runCLI(t, awsCLI("iam", "delete-role-policy", "--role-name", role, "--policy-name", "delivery"))
		runCLI(t, awsCLI("iam", "delete-role", "--role-name", role))
	})
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	t.Cleanup(func() {
		objects := runCLI(t, awsCLI("s3api", "list-objects-v2", "--bucket", bucket, "--output", "json"))
		var listed struct {
			Contents []struct {
				Key string `json:"Key"`
			} `json:"Contents"`
		}
		parseJSON(t, objects, &listed)
		for _, object := range listed.Contents {
			runCLI(t, awsCLI("s3api", "delete-object", "--bucket", bucket, "--key", object.Key))
		}
		runCLI(t, awsCLI("s3api", "delete-bucket", "--bucket", bucket))
	})

	destination := `{"RoleARN":"` + roleOutput.Role.ARN + `","BucketARN":"arn:aws:s3:::` +
		bucket + `","Prefix":"cli/","BufferingHints":{"SizeInMBs":1,"IntervalInSeconds":0}}`
	created := runCLI(t, awsCLI("firehose", "create-delivery-stream",
		"--delivery-stream-name", name,
		"--extended-s3-destination-configuration", destination,
		"--tags", "Key=environment,Value=cli",
		"--output", "json"))
	var stream struct {
		DeliveryStreamARN string `json:"DeliveryStreamARN"`
	}
	parseJSON(t, created, &stream)
	require.NotEmpty(t, stream.DeliveryStreamARN)
	t.Cleanup(func() {
		runCLI(t, awsCLI("firehose", "delete-delivery-stream",
			"--delivery-stream-name", name, "--allow-force-delete"))
	})

	described := runCLI(t, awsCLI("firehose", "describe-delivery-stream",
		"--delivery-stream-name", name, "--output", "json"))
	assert.Contains(t, described, `"DeliveryStreamStatus": "ACTIVE"`)
	assert.Contains(t, runCLI(t, awsCLI("firehose", "list-delivery-streams", "--output", "json")), name)
	assert.Contains(t, runCLI(t, awsCLI("firehose", "list-tags-for-delivery-stream",
		"--delivery-stream-name", name, "--output", "json")), "environment")

	runCLI(t, awsCLI("firehose", "tag-delivery-stream", "--delivery-stream-name", name,
		"--tags", "Key=owner,Value=platform"))
	runCLI(t, awsCLI("firehose", "untag-delivery-stream", "--delivery-stream-name", name,
		"--tag-keys", "environment"))
	runCLI(t, awsCLI("firehose", "put-record", "--delivery-stream-name", name,
		"--record", `Data=ZnJvbS1jbGkK`, "--output", "json"))

	objects := runCLI(t, awsCLI("s3api", "list-objects-v2",
		"--bucket", bucket, "--prefix", "cli/", "--output", "json"))
	var listed struct {
		Contents []struct {
			Key string `json:"Key"`
		} `json:"Contents"`
	}
	parseJSON(t, objects, &listed)
	require.Len(t, listed.Contents, 1)
	output := filepath.Join(t.TempDir(), "record")
	runCLI(t, awsCLI("s3api", "get-object", "--bucket", bucket, "--key", listed.Contents[0].Key, output))
	data, err := os.ReadFile(output)
	require.NoError(t, err)
	assert.Equal(t, "from-cli\n", string(data))

	// A role that cannot write leaves the record buffered: put-record still
	// succeeds, and Firehose delivers once the role can write again.
	queueURL := strings.TrimSpace(runCLI(t, awsCLI("sqs", "create-queue", "--queue-name", "cli-firehose-retry-q",
		"--query", "QueueUrl", "--output", "text")))
	t.Cleanup(func() { runCLI(t, awsCLI("sqs", "delete-queue", "--queue-url", queueURL)) })
	queueARN := strings.TrimSpace(runCLI(t, awsCLI("sqs", "get-queue-attributes", "--queue-url", queueURL,
		"--attribute-names", "QueueArn", "--query", "Attributes.QueueArn", "--output", "text")))
	queuePolicy, err := json.Marshal(map[string]string{"Policy": `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
		`"Principal":{"Service":"s3.amazonaws.com"},"Action":"sqs:SendMessage","Resource":"` + queueARN + `",` +
		`"Condition":{"ArnLike":{"aws:SourceArn":"arn:aws:s3:::` + bucket + `"}}}]}`})
	require.NoError(t, err)
	runCLI(t, awsCLI("sqs", "set-queue-attributes", "--queue-url", queueURL, "--attributes", string(queuePolicy)))
	runCLI(t, awsCLI("s3api", "put-bucket-notification-configuration", "--bucket", bucket,
		"--notification-configuration", `{"QueueConfigurations":[{"QueueArn":"`+queueARN+`","Events":["s3:ObjectCreated:*"]}]}`))
	receive := func() string {
		return runCLI(t, awsCLI("sqs", "receive-message", "--queue-url", queueURL, "--wait-time-seconds", "20",
			"--query", "Messages[0].Body", "--output", "text"))
	}
	require.Contains(t, receive(), "s3:TestEvent")

	deliveryPolicy := func(actions string) {
		runCLI(t, awsCLI("iam", "put-role-policy", "--role-name", role, "--policy-name", "delivery", "--policy-document",
			`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":[`+actions+`],"Resource":"*"}]}`))
	}
	deliveryPolicy(`"s3:GetBucketLocation","s3:ListBucket"`)
	runCLI(t, awsCLI("firehose", "put-record", "--delivery-stream-name", name,
		"--record", `Data=aGVsZAo=`, "--output", "json"))
	out := runCLIExpectError(t, awsCLI("firehose", "delete-delivery-stream", "--delivery-stream-name", name))
	assert.Contains(t, out, "ResourceInUseException", "the stream still holds the record")

	deliveryPolicy(`"s3:GetBucketLocation","s3:ListBucket","s3:PutObject"`)
	event := receive()
	require.Contains(t, event, "ObjectCreated", "Firehose delivers the held record once the role can write")
	var notified struct {
		Records []struct {
			S3 struct {
				Object struct {
					Key string `json:"key"`
				} `json:"object"`
			} `json:"s3"`
		} `json:"Records"`
	}
	parseJSON(t, event, &notified)
	require.Len(t, notified.Records, 1)
	runCLI(t, awsCLI("s3api", "get-object", "--bucket", bucket, "--key", notified.Records[0].S3.Object.Key, output))
	data, err = os.ReadFile(output)
	require.NoError(t, err)
	assert.Equal(t, "held\n", string(data))
}
