package aws_sdk_test

import (
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLogs_DataProtectionFindingsTakeTheBucketsKMSKey: CloudWatch Logs writes
// findings reports into a bucket as delivery.logs.amazonaws.com through
// PutObject, so a bucket whose default encryption names a customer managed
// key receives them encrypted under it once the key policy carries the
// statement logs-delivery-s3 prescribes, and receives nothing while it does
// not.
func TestLogs_DataProtectionFindingsTakeTheBucketsKMSKey(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		delivery bool
	}{{"admitted", true}, {"refused", false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			statements := `{"Sid":"Enable IAM User Permissions","Effect":"Allow","Principal":{"AWS":"arn:aws:iam::123456789012:root"},"Action":"kms:*","Resource":"*"}`
			if tc.delivery {
				statements += `,{"Sid":"Allow Logs Delivery to use the key","Effect":"Allow","Principal":{"Service":["delivery.logs.amazonaws.com"]},
					"Action":["kms:Encrypt","kms:Decrypt","kms:ReEncrypt*","kms:GenerateDataKey*","kms:DescribeKey"],"Resource":"*",
					"Condition":{"StringEquals":{"aws:SourceAccount":["123456789012"]},"ArnLike":{"aws:SourceArn":["arn:aws:logs:us-east-1:123456789012:*"]}}}`
			}
			key, err := kmsClient().CreateKey(ctx, &kms.CreateKeyInput{
				Description: aws.String("logs findings " + tc.name),
				Policy:      aws.String(`{"Version":"2012-10-17","Statement":[` + statements + `]}`),
			})
			require.NoError(t, err)
			keyArn := aws.ToString(key.KeyMetadata.Arn)
			bucket := s3SSEBucket(t, "logs-findings-"+tc.name)
			s3c := s3Client()
			_, err = s3c.PutBucketEncryption(ctx, &s3.PutBucketEncryptionInput{
				Bucket: aws.String(bucket),
				ServerSideEncryptionConfiguration: &s3types.ServerSideEncryptionConfiguration{Rules: []s3types.ServerSideEncryptionRule{{
					ApplyServerSideEncryptionByDefault: &s3types.ServerSideEncryptionByDefault{
						SSEAlgorithm: s3types.ServerSideEncryptionAwsKms, KMSMasterKeyID: aws.String(keyArn),
					},
				}}},
			})
			require.NoError(t, err)

			cw := cwLogsClient()
			group := "/test/data-protection-s3-kms-" + tc.name
			newPolicyLogGroup(t, cw, group, "app")
			doc := dataProtectionDocument(fmt.Sprintf(`"S3":{"Bucket":%q}`, bucket), "EmailAddress")
			_, err = cw.PutDataProtectionPolicy(ctx, &cloudwatchlogs.PutDataProtectionPolicyInput{
				LogGroupIdentifier: aws.String(group), PolicyDocument: aws.String(doc),
			})
			require.NoError(t, err)
			putMessages(t, cw, group, "app", "mail jane.doe@example.com")

			listed, err := s3c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket), Prefix: aws.String("AWSLogs/123456789012/")})
			require.NoError(t, err)
			if !tc.delivery {
				assert.Empty(t, listed.Contents, "the key policy does not let delivery.logs.amazonaws.com generate a data key")
				return
			}
			require.Len(t, listed.Contents, 1)
			head, err := s3c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: listed.Contents[0].Key})
			require.NoError(t, err)
			assert.Equal(t, s3types.ServerSideEncryptionAwsKms, head.ServerSideEncryption)
			assert.Equal(t, keyArn, aws.ToString(head.SSEKMSKeyId))
		})
	}
}
