package aws_cli_test

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLogsDataProtectionFindingsSSEKMSCLI: findings CloudWatch Logs reports
// to a bucket whose default encryption names a customer managed key arrive
// encrypted under it, once the key policy carries the statement for
// delivery.logs.amazonaws.com that logs-delivery-s3 prescribes.
func TestLogsDataProtectionFindingsSSEKMSCLI(t *testing.T) {
	t.Parallel()
	policy := `{"Version":"2012-10-17","Statement":[
		{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::123456789012:root"},"Action":"kms:*","Resource":"*"},
		{"Effect":"Allow","Principal":{"Service":["delivery.logs.amazonaws.com"]},
		 "Action":["kms:Encrypt","kms:Decrypt","kms:ReEncrypt*","kms:GenerateDataKey*","kms:DescribeKey"],"Resource":"*",
		 "Condition":{"StringEquals":{"aws:SourceAccount":["123456789012"]},"ArnLike":{"aws:SourceArn":["arn:aws:logs:us-east-1:123456789012:*"]}}}]}`
	var key struct {
		KeyMetadata struct {
			Arn string `json:"Arn"`
		} `json:"KeyMetadata"`
	}
	parseJSON(t, runCLI(t, awsCLI("kms", "create-key", "--description", "cli logs findings", "--policy", policy, "--output", "json")), &key)
	bucket := uniquename.New("cli-logs-findings-kms")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	runCLI(t, awsCLI("s3api", "put-bucket-encryption", "--bucket", bucket, "--server-side-encryption-configuration",
		`{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"aws:kms","KMSMasterKeyID":"`+key.KeyMetadata.Arn+`"}}]}`))

	group, stream := "/cli/data-protection-findings-kms", "s"
	cliLogGroup(t, group, stream)
	list := fmt.Sprintf("%q", "arn:aws:dataprotection::aws:data-identifier/EmailAddress")
	document := `{"Name":"cli-findings-kms","Version":"2021-06-01","Statement":[` +
		`{"Sid":"audit","DataIdentifier":[` + list + `],"Operation":{"Audit":{"FindingsDestination":{"S3":{"Bucket":"` + bucket + `"}}}}},` +
		`{"Sid":"redact","DataIdentifier":[` + list + `],"Operation":{"Deidentify":{"MaskConfig":{}}}}]}`
	runCLI(t, awsCLI("logs", "put-data-protection-policy", "--log-group-identifier", group, "--policy-document", document))
	runCLI(t, awsCLI("logs", "put-log-events", "--log-group-name", group, "--log-stream-name", stream,
		"--log-events", cliLogEvents(t, [2]any{time.Now().UnixMilli(), "mail ana@example.org"})))

	var listed struct {
		Contents []struct {
			Key string `json:"Key"`
		} `json:"Contents"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "list-objects-v2", "--bucket", bucket,
		"--prefix", "AWSLogs/123456789012/", "--output", "json"))), &listed))
	require.Len(t, listed.Contents, 1)
	var head struct {
		ServerSideEncryption string `json:"ServerSideEncryption"`
		SSEKMSKeyID          string `json:"SSEKMSKeyId"`
	}
	parseJSON(t, runCLI(t, awsCLI("s3api", "head-object", "--bucket", bucket, "--key", listed.Contents[0].Key, "--output", "json")), &head)
	assert.Equal(t, "aws:kms", head.ServerSideEncryption)
	assert.Equal(t, key.KeyMetadata.Arn, head.SSEKMSKeyID)
}
