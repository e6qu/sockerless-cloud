package aws_sdk_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func kmsAccountOf(t *testing.T, keyArn string) string {
	t.Helper()
	parts := strings.Split(keyArn, ":")
	require.Len(t, parts, 6)
	return parts[4]
}

// TestKMS_AWSManagedKeyPolicy: the AWS managed key aws/s3 lets every principal
// of the account use it through Amazon S3 and view it, but nobody may use it
// directly, change its key policy, disable it or schedule its deletion.
func TestKMS_AWSManagedKeyPolicy(t *testing.T) {
	t.Parallel()
	bucket := s3SSEBucket(t, "managed-key-policy")
	_, err := s3Client().PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("k"),
		Body: strings.NewReader("v"), ServerSideEncryption: s3types.ServerSideEncryptionAwsKms})
	require.NoError(t, err)

	c := kmsClient()
	managed, err := c.DescribeKey(ctx, &kms.DescribeKeyInput{KeyId: aws.String("alias/aws/s3")})
	require.NoError(t, err, "the account may view an AWS managed key")
	keyArn := aws.ToString(managed.KeyMetadata.Arn)
	policyOut, err := c.GetKeyPolicy(ctx, &kms.GetKeyPolicyInput{KeyId: aws.String(keyArn)})
	require.NoError(t, err)
	var policy struct {
		Statement []struct {
			Principal map[string]string
			Action    []string
			Condition map[string]map[string]string
		}
	}
	require.NoError(t, json.Unmarshal([]byte(aws.ToString(policyOut.Policy)), &policy))
	require.NotEmpty(t, policy.Statement)
	via := policy.Statement[0]
	assert.Equal(t, "*", via.Principal["AWS"])
	assert.Equal(t, map[string]string{
		"kms:CallerAccount": kmsAccountOf(t, keyArn),
		"kms:ViaService":    "s3.us-east-1.amazonaws.com",
	}, via.Condition["StringEquals"])
	assert.Contains(t, via.Action, "kms:GenerateDataKey*")

	_, err = c.Encrypt(ctx, &kms.EncryptInput{KeyId: aws.String("alias/aws/s3"), Plaintext: []byte("direct")})
	require.Error(t, err, "an AWS managed key is not for direct use")
	assert.Equal(t, "AccessDeniedException", errCodeOf(err))
	_, err = c.PutKeyPolicy(ctx, &kms.PutKeyPolicyInput{KeyId: aws.String(keyArn), Policy: policyOut.Policy})
	require.Error(t, err)
	assert.Equal(t, "AccessDeniedException", errCodeOf(err))
	_, err = c.DisableKey(ctx, &kms.DisableKeyInput{KeyId: aws.String(keyArn)})
	require.Error(t, err)
	assert.Equal(t, "AccessDeniedException", errCodeOf(err))
	_, err = c.ScheduleKeyDeletion(ctx, &kms.ScheduleKeyDeletionInput{KeyId: aws.String(keyArn)})
	require.Error(t, err)
	assert.Equal(t, "AccessDeniedException", errCodeOf(err))
}

// TestKMS_KeyPolicyMustEnableIAMPolicies: an identity policy allowing
// kms:Encrypt grants nothing on a key whose key policy neither names the
// caller nor enables IAM policies for the action, and grants it once the key
// policy does.
func TestKMS_KeyPolicyMustEnableIAMPolicies(t *testing.T) {
	t.Parallel()
	c := kmsClient()
	created, err := c.CreateKey(ctx, &kms.CreateKeyInput{Description: aws.String("key policy first")})
	require.NoError(t, err)
	keyArn := aws.ToString(created.KeyMetadata.Arn)
	root := "arn:aws:iam::" + kmsAccountOf(t, keyArn) + ":root"

	akid, secret := restrictedCredential(t, "kms-identity-only",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"kms:Encrypt","Resource":"*"}]}`)
	user := kms.NewFromConfig(keyConfig(akid, secret), func(o *kms.Options) { o.BaseEndpoint = aws.String(baseURL) })
	_, err = user.Encrypt(ctx, &kms.EncryptInput{KeyId: aws.String(keyArn), Plaintext: []byte("x")})
	require.NoError(t, err, "the default key policy enables IAM policies")

	managementOnly := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"` + root +
		`"},"Action":["kms:PutKeyPolicy","kms:GetKeyPolicy","kms:DescribeKey"],"Resource":"*"}]}`
	_, err = c.PutKeyPolicy(ctx, &kms.PutKeyPolicyInput{KeyId: aws.String(keyArn), Policy: aws.String(managementOnly)})
	require.NoError(t, err)
	_, err = user.Encrypt(ctx, &kms.EncryptInput{KeyId: aws.String(keyArn), Plaintext: []byte("x")})
	require.Error(t, err, "the key policy no longer enables IAM policies for kms:Encrypt")
	assert.Equal(t, "AccessDeniedException", errCodeOf(err))
}

// TestKMS_PolicyLockoutSafetyCheck: CreateKey and PutKeyPolicy refuse a key
// policy that would leave the caller unable to call PutKeyPolicy later,
// unless the request sets BypassPolicyLockoutSafetyCheck.
func TestKMS_PolicyLockoutSafetyCheck(t *testing.T) {
	t.Parallel()
	c := kmsClient()
	lockout := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::111122223333:root"},"Action":"kms:*","Resource":"*"}]}`
	_, err := c.CreateKey(ctx, &kms.CreateKeyInput{Policy: aws.String(lockout)})
	require.Error(t, err)
	assert.Equal(t, "MalformedPolicyDocumentException", errCodeOf(err))

	bypassed, err := c.CreateKey(ctx, &kms.CreateKeyInput{Policy: aws.String(lockout), BypassPolicyLockoutSafetyCheck: true})
	require.NoError(t, err)
	_, err = c.DescribeKey(ctx, &kms.DescribeKeyInput{KeyId: bypassed.KeyMetadata.KeyId})
	require.Error(t, err, "the account can no longer reach the key")
	assert.Equal(t, "AccessDeniedException", errCodeOf(err))

	managed, err := c.CreateKey(ctx, &kms.CreateKeyInput{Description: aws.String("lockout check")})
	require.NoError(t, err)
	_, err = c.PutKeyPolicy(ctx, &kms.PutKeyPolicyInput{KeyId: managed.KeyMetadata.KeyId, Policy: aws.String(lockout)})
	require.Error(t, err)
	assert.Equal(t, "MalformedPolicyDocumentException", errCodeOf(err))
}
