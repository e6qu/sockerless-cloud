package aws_cli_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFirehoseCLI_S3DestinationEncryptionConfiguration: a stream whose S3
// destination names an AWS KMS key in its EncryptionConfiguration describes
// it and delivers SSE-KMS objects under it as the stream's role.
func TestFirehoseCLI_S3DestinationEncryptionConfiguration(t *testing.T) {
	t.Parallel()
	name := uniquename.New("cli-firehose-sse")
	bucket := uniquename.New("cli-firehose-sse")
	role := uniquename.New("cli-firehose-sse-role")
	var key struct {
		KeyMetadata struct {
			Arn string `json:"Arn"`
		} `json:"KeyMetadata"`
	}
	parseJSON(t, runCLI(t, awsCLI("kms", "create-key", "--description", "firehose sse cli")), &key)
	keyArn := key.KeyMetadata.Arn

	var created struct {
		Role struct {
			Arn string `json:"Arn"`
		} `json:"Role"`
	}
	parseJSON(t, runCLI(t, awsCLI("iam", "create-role", "--role-name", role, "--assume-role-policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"firehose.amazonaws.com"},"Action":"sts:AssumeRole"}]}`)), &created)
	runCLI(t, awsCLI("iam", "put-role-policy", "--role-name", role, "--policy-name", "delivery", "--policy-document",
		`{"Version":"2012-10-17","Statement":[`+
			`{"Effect":"Allow","Action":["s3:GetBucketLocation","s3:ListBucket","s3:PutObject"],"Resource":"*"},`+
			`{"Effect":"Allow","Action":["kms:GenerateDataKey","kms:Decrypt"],"Resource":"`+keyArn+`",`+
			`"Condition":{"StringEquals":{"kms:ViaService":"s3.us-east-1.amazonaws.com"}}}]}`))
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))

	destination := `{"RoleARN":"` + created.Role.Arn + `","BucketARN":"arn:aws:s3:::` + bucket +
		`","BufferingHints":{"SizeInMBs":1,"IntervalInSeconds":0},` +
		`"EncryptionConfiguration":{"KMSEncryptionConfig":{"AWSKMSKeyARN":"` + keyArn + `"}}}`
	runCLI(t, awsCLI("firehose", "create-delivery-stream", "--delivery-stream-name", name,
		"--extended-s3-destination-configuration", destination))
	t.Cleanup(func() {
		runCLI(t, awsCLI("firehose", "delete-delivery-stream", "--delivery-stream-name", name, "--allow-force-delete"))
	})
	described := runCLI(t, awsCLI("firehose", "describe-delivery-stream", "--delivery-stream-name", name,
		"--query", "DeliveryStreamDescription.Destinations[0].ExtendedS3DestinationDescription.EncryptionConfiguration"))
	var encryption struct {
		KMSEncryptionConfig struct {
			AWSKMSKeyARN string `json:"AWSKMSKeyARN"`
		} `json:"KMSEncryptionConfig"`
	}
	require.NoError(t, json.Unmarshal([]byte(described), &encryption))
	assert.Equal(t, keyArn, encryption.KMSEncryptionConfig.AWSKMSKeyARN)

	runCLI(t, awsCLI("firehose", "put-record", "--delivery-stream-name", name, "--record", `Data=c2VhbGVkCg==`))
	var listed struct {
		Contents []struct {
			Key string `json:"Key"`
		} `json:"Contents"`
	}
	parseJSON(t, runCLI(t, awsCLI("s3api", "list-objects-v2", "--bucket", bucket)), &listed)
	require.Len(t, listed.Contents, 1)
	var head struct {
		ServerSideEncryption string `json:"ServerSideEncryption"`
		SSEKMSKeyID          string `json:"SSEKMSKeyId"`
	}
	parseJSON(t, runCLI(t, awsCLI("s3api", "head-object", "--bucket", bucket, "--key", listed.Contents[0].Key)), &head)
	assert.Equal(t, "aws:kms", head.ServerSideEncryption)
	assert.Equal(t, keyArn, head.SSEKMSKeyID)
}
