package aws_sdk_test

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	kmstypes "github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSSMParameter_SecureStringUnderKMS expects a standard SecureString value
// to read back, without WithDecryption, as the AWS KMS ciphertext that KMS
// Decrypt opens under the encryption context PARAMETER_ARN, and with
// WithDecryption as its plaintext, across every read.
func TestSSMParameter_SecureStringUnderKMS(t *testing.T) {
	t.Parallel()
	c, kmsC := ssmClient(), kmsClient()
	key, err := kmsC.CreateKey(ctx, &kms.CreateKeyInput{Description: aws.String("Parameter Store SecureString key")})
	require.NoError(t, err)
	keyARN := aws.ToString(key.KeyMetadata.Arn)
	path := "/" + uniquename.New("sdk-securestring")
	name := path + "/token"
	ssmPut(t, c, &ssm.PutParameterInput{Name: aws.String(name), Type: ssmtypes.ParameterTypeSecureString, Value: aws.String("s3cr3t"), KeyId: aws.String(keyARN)})

	sealed, err := c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name)})
	require.NoError(t, err)
	paramARN := aws.ToString(sealed.Parameter.ARN)
	assert.NotEqual(t, "s3cr3t", aws.ToString(sealed.Parameter.Value), "a read without WithDecryption answers ciphertext")
	blob, err := base64.StdEncoding.DecodeString(aws.ToString(sealed.Parameter.Value))
	require.NoError(t, err)
	opened, err := kmsC.Decrypt(ctx, &kms.DecryptInput{CiphertextBlob: blob, EncryptionContext: map[string]string{"PARAMETER_ARN": paramARN}})
	require.NoError(t, err)
	assert.Equal(t, "s3cr3t", string(opened.Plaintext))
	assert.Equal(t, keyARN, aws.ToString(opened.KeyId))
	_, err = kmsC.Decrypt(ctx, &kms.DecryptInput{CiphertextBlob: blob})
	assert.Error(t, err, "the ciphertext is bound to the PARAMETER_ARN encryption context")

	plain, err := c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name), WithDecryption: aws.Bool(true)})
	require.NoError(t, err)
	assert.Equal(t, "s3cr3t", aws.ToString(plain.Parameter.Value))
	several, err := c.GetParameters(ctx, &ssm.GetParametersInput{Names: []string{name}, WithDecryption: aws.Bool(true)})
	require.NoError(t, err)
	require.Len(t, several.Parameters, 1)
	assert.Equal(t, "s3cr3t", aws.ToString(several.Parameters[0].Value))
	byPath, err := c.GetParametersByPath(ctx, &ssm.GetParametersByPathInput{Path: aws.String(path), WithDecryption: aws.Bool(true)})
	require.NoError(t, err)
	require.Len(t, byPath.Parameters, 1)
	assert.Equal(t, "s3cr3t", aws.ToString(byPath.Parameters[0].Value))
	history, err := c.GetParameterHistory(ctx, &ssm.GetParameterHistoryInput{Name: aws.String(name), WithDecryption: aws.Bool(true)})
	require.NoError(t, err)
	require.Len(t, history.Parameters, 1)
	assert.Equal(t, "s3cr3t", aws.ToString(history.Parameters[0].Value))

	_, err = kmsC.DisableKey(ctx, &kms.DisableKeyInput{KeyId: key.KeyMetadata.KeyId})
	require.NoError(t, err)
	_, err = c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name), WithDecryption: aws.Bool(true)})
	assert.Equal(t, "InvalidKeyId", smErrorCode(t, err), "a disabled key decrypts nothing")
	_, err = c.PutParameter(ctx, &ssm.PutParameterInput{Name: aws.String(name), Value: aws.String("next"), Overwrite: aws.Bool(true), KeyId: aws.String(keyARN)})
	assert.Equal(t, "InvalidKeyId", smErrorCode(t, err), "a disabled key encrypts nothing")
}

// TestSSMParameter_SecureStringDefaultAndAdvanced expects a SecureString
// without a key to be encrypted under the AWS managed key aws/ssm, and an
// advanced SecureString to read back as an AWS Encryption SDK message whose
// header carries the PARAMETER_ARN encryption context and the data key AWS
// KMS wrapped under the parameter's key.
func TestSSMParameter_SecureStringDefaultAndAdvanced(t *testing.T) {
	t.Parallel()
	c, kmsC := ssmClient(), kmsClient()
	name := "/" + uniquename.New("sdk-securestring-advanced")
	ssmPut(t, c, &ssm.PutParameterInput{Name: aws.String(name), Type: ssmtypes.ParameterTypeSecureString, Value: aws.String("standard")})
	sealed, err := c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name)})
	require.NoError(t, err)
	blob, err := base64.StdEncoding.DecodeString(aws.ToString(sealed.Parameter.Value))
	require.NoError(t, err)
	opened, err := kmsC.Decrypt(ctx, &kms.DecryptInput{CiphertextBlob: blob,
		EncryptionContext: map[string]string{"PARAMETER_ARN": aws.ToString(sealed.Parameter.ARN)}})
	require.NoError(t, err)
	managed, err := kmsC.DescribeKey(ctx, &kms.DescribeKeyInput{KeyId: aws.String("alias/aws/ssm")})
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(managed.KeyMetadata.Arn), aws.ToString(opened.KeyId))
	assert.Equal(t, kmstypes.KeyManagerTypeAws, managed.KeyMetadata.KeyManager)

	large := string(bytes.Repeat([]byte("a"), 6000))
	_, err = c.PutParameter(ctx, &ssm.PutParameterInput{Name: aws.String(name), Value: aws.String(large), Overwrite: aws.Bool(true), Tier: ssmtypes.ParameterTierAdvanced})
	require.NoError(t, err)
	sealed, err = c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name)})
	require.NoError(t, err)
	message, err := base64.StdEncoding.DecodeString(aws.ToString(sealed.Parameter.Value))
	require.NoError(t, err)
	require.True(t, bytes.HasPrefix(message, []byte{0x01, 0x80}), "message format version 1, customer authenticated encrypted data")
	assert.Contains(t, string(message), "PARAMETER_ARN")
	assert.Contains(t, string(message), aws.ToString(sealed.Parameter.ARN))
	assert.Contains(t, string(message), "aws-kms")
	assert.Contains(t, string(message), aws.ToString(managed.KeyMetadata.Arn), "the encrypted data key names the KMS key")
	assert.NotContains(t, string(message), large[:64])

	plain, err := c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name), WithDecryption: aws.Bool(true)})
	require.NoError(t, err)
	assert.Equal(t, large, aws.ToString(plain.Parameter.Value))
	first, err := c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name + ":1"), WithDecryption: aws.Bool(true)})
	require.NoError(t, err)
	assert.Equal(t, "standard", aws.ToString(first.Parameter.Value), "the standard version keeps its own ciphertext")
}
