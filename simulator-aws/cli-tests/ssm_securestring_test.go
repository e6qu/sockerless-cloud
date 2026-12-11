package aws_cli_test

import (
	"encoding/base64"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSSMCLI_SecureStringUnderKMS expects aws ssm get-parameter to answer a
// SecureString's KMS ciphertext, which aws kms decrypt opens under the
// PARAMETER_ARN encryption context, and its plaintext with --with-decryption.
func TestSSMCLI_SecureStringUnderKMS(t *testing.T) {
	t.Parallel()
	name := "/" + uniquename.New("cli-securestring")
	t.Cleanup(func() { _ = awsCLI("ssm", "delete-parameter", "--name", name).Run() })
	runCLI(t, awsCLI("ssm", "put-parameter", "--name", name, "--type", "SecureString", "--value", "hunter2", "--output", "json"))

	var got struct {
		Parameter struct {
			Value string `json:"Value"`
			ARN   string `json:"ARN"`
		} `json:"Parameter"`
	}
	parseJSON(t, runCLI(t, awsCLI("ssm", "get-parameter", "--name", name, "--output", "json")), &got)
	require.NotEqual(t, "hunter2", got.Parameter.Value)

	var decrypted struct {
		Plaintext string `json:"Plaintext"`
	}
	parseJSON(t, runCLI(t, awsCLI("kms", "decrypt", "--ciphertext-blob", got.Parameter.Value,
		"--encryption-context", "PARAMETER_ARN="+got.Parameter.ARN, "--output", "json")), &decrypted)
	plaintext, err := base64.StdEncoding.DecodeString(decrypted.Plaintext)
	require.NoError(t, err)
	assert.Equal(t, "hunter2", string(plaintext))

	parseJSON(t, runCLI(t, awsCLI("ssm", "get-parameter", "--name", name, "--with-decryption", "--output", "json")), &got)
	assert.Equal(t, "hunter2", got.Parameter.Value)
}
