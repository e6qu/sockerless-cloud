package aws_cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3API_NotificationFiltersIDsAndReplicationFailures gives one queue a
// configuration without an Id, which Amazon S3 assigns, that hears about
// copies under in/ alone, and one that hears about failed replications of a
// rule with S3 Replication metrics on.
func TestS3API_NotificationFiltersIDsAndReplicationFailures(t *testing.T) {
	t.Parallel()
	source, dest := uniquename.New("cli-notify-source"), uniquename.New("cli-notify-dest")
	for _, bucket := range []string{source, dest} {
		runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
		runCLI(t, awsCLI("s3api", "put-bucket-versioning", "--bucket", bucket, "--versioning-configuration", "Status=Enabled"))
	}
	role := uniquename.New("cli-notify-replication")
	runCLI(t, awsCLI("iam", "create-role", "--role-name", role, "--assume-role-policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"s3.amazonaws.com"},"Action":"sts:AssumeRole"}]}`))
	runCLI(t, awsCLI("iam", "put-role-policy", "--role-name", role, "--policy-name", "replication", "--policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObjectVersionForReplication","s3:GetObjectVersionAcl"],"Resource":"*"}]}`))
	t.Cleanup(func() {
		_ = awsCLI("iam", "delete-role-policy", "--role-name", role, "--policy-name", "replication").Run()
		_ = awsCLI("iam", "delete-role", "--role-name", role).Run()
	})
	runCLI(t, awsCLI("s3api", "put-bucket-replication", "--bucket", source, "--replication-configuration",
		`{"Role":"arn:aws:iam::`+s3ControlCLIAccount+`:role/`+role+`","Rules":[{"ID":"metered","Priority":1,"Status":"Enabled",`+
			`"Filter":{},"DeleteMarkerReplication":{"Status":"Disabled"},`+
			`"Destination":{"Bucket":"arn:aws:s3:::`+dest+`","Metrics":{"Status":"Enabled"}}}]}`))

	queueURL := strings.TrimSpace(runCLI(t, awsCLI("sqs", "create-queue", "--queue-name", uniquename.New("cli-notify-q"),
		"--query", "QueueUrl", "--output", "text")))
	queueARN := strings.TrimSpace(runCLI(t, awsCLI("sqs", "get-queue-attributes", "--queue-url", queueURL,
		"--attribute-names", "QueueArn", "--query", "Attributes.QueueArn", "--output", "text")))
	policy, err := json.Marshal(map[string]string{"Policy": `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
		`"Principal":{"Service":"s3.amazonaws.com"},"Action":"sqs:SendMessage","Resource":"` + queueARN + `",` +
		`"Condition":{"ArnLike":{"aws:SourceArn":"arn:aws:s3:::` + source + `"}}}]}`})
	require.NoError(t, err)
	runCLI(t, awsCLI("sqs", "set-queue-attributes", "--queue-url", queueURL, "--attributes", string(policy)))
	runCLI(t, awsCLI("s3api", "put-bucket-notification-configuration", "--bucket", source, "--notification-configuration",
		`{"QueueConfigurations":[`+
			`{"QueueArn":"`+queueARN+`","Events":["s3:ObjectCreated:Copy"],`+
			`"Filter":{"Key":{"FilterRules":[{"Name":"prefix","Value":"in/"}]}}},`+
			`{"Id":"replication-failures","QueueArn":"`+queueARN+`","Events":["s3:Replication:OperationFailedReplication"]}]}`))
	var stored struct {
		QueueConfigurations []struct {
			Id     string   `json:"Id"`
			Events []string `json:"Events"`
		} `json:"QueueConfigurations"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "get-bucket-notification-configuration", "--bucket", source))), &stored))
	require.Len(t, stored.QueueConfigurations, 2)
	copyID := stored.QueueConfigurations[0].Id
	assert.NotEmpty(t, copyID, "Amazon S3 assigns an Id to a configuration that names none")
	assert.Equal(t, "replication-failures", stored.QueueConfigurations[1].Id)

	local := writeJSONFile(t, "notify-object.json", `{}`)
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", source, "--key", "out.json", "--body", local))
	runCLI(t, awsCLI("s3api", "copy-object", "--bucket", source, "--key", "out/copy.json", "--copy-source", source+"/out.json"))
	runCLI(t, awsCLI("s3api", "copy-object", "--bucket", source, "--key", "in/copy.json", "--copy-source", source+"/out.json"))

	type record struct {
		EventName string `json:"eventName"`
		S3        struct {
			ConfigurationID string `json:"configurationId"`
			Object          struct {
				Key string `json:"key"`
			} `json:"object"`
		} `json:"s3"`
		ReplicationEventData struct {
			FailureReason string `json:"failureReason"`
		} `json:"replicationEventData"`
	}
	copies, failures := []string{}, map[string]string{}
	for len(failures) < 3 || len(copies) == 0 {
		var received struct {
			Messages []struct {
				Body string `json:"Body"`
			} `json:"Messages"`
		}
		require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("sqs", "receive-message", "--queue-url", queueURL,
			"--wait-time-seconds", "20", "--max-number-of-messages", "10"))), &received))
		require.NotEmpty(t, received.Messages, "copies %v, failures %v", copies, failures)
		for _, message := range received.Messages {
			var envelope struct {
				Records []record `json:"Records"`
			}
			if json.Unmarshal([]byte(message.Body), &envelope) != nil || len(envelope.Records) == 0 {
				continue
			}
			rec := envelope.Records[0]
			switch rec.EventName {
			case "ObjectCreated:Copy":
				assert.Equal(t, copyID, rec.S3.ConfigurationID)
				copies = append(copies, rec.S3.Object.Key)
			case "Replication:OperationFailedReplication":
				assert.Equal(t, "replication-failures", rec.S3.ConfigurationID)
				failures[rec.S3.Object.Key] = rec.ReplicationEventData.FailureReason
			}
		}
	}
	assert.Equal(t, []string{"in/copy.json"}, copies, "the prefix filter keeps out/copy.json from the queue")
	assert.Equal(t, map[string]string{"out.json": "DstPutObjectNotPermitted", "out/copy.json": "DstPutObjectNotPermitted",
		"in/copy.json": "DstPutObjectNotPermitted"}, failures)
}
