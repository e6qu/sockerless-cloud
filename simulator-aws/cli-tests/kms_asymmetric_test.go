package aws_cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestKMSCLI_SM2AndSecp256k1Signing signs with SM2DSA and with ECDSA_SHA_256 on
// an ECC_SECG_P256K1 key and verifies each through `aws kms verify`.
func TestKMSCLI_SM2AndSecp256k1Signing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ spec, algorithm string }{
		{"SM2", "SM2DSA"},
		{"ECC_SECG_P256K1", "ECDSA_SHA_256"},
	} {
		keyId := kmsCLICreateKey(t, "--key-spec", tc.spec, "--key-usage", "SIGN_VERIFY")
		var pub struct {
			KeySpec           string   `json:"KeySpec"`
			SigningAlgorithms []string `json:"SigningAlgorithms"`
		}
		parseJSON(t, runCLI(t, awsCLI("kms", "get-public-key", "--key-id", keyId, "--output", "json")), &pub)
		assert.Equal(t, tc.spec, pub.KeySpec)
		assert.Equal(t, []string{tc.algorithm}, pub.SigningAlgorithms)

		var signed struct {
			Signature string `json:"Signature"`
		}
		parseJSON(t, runCLI(t, awsCLI("kms", "sign", "--key-id", keyId,
			"--message", b64(tc.spec+" message"), "--message-type", "RAW",
			"--signing-algorithm", tc.algorithm, "--output", "json")), &signed)
		var verified struct {
			SignatureValid bool `json:"SignatureValid"`
		}
		parseJSON(t, runCLI(t, awsCLI("kms", "verify", "--key-id", keyId,
			"--message", b64(tc.spec+" message"), "--message-type", "RAW",
			"--signature", signed.Signature,
			"--signing-algorithm", tc.algorithm, "--output", "json")), &verified)
		assert.True(t, verified.SignatureValid, tc.spec)

		out := runCLIExpectError(t, awsCLI("kms", "verify", "--key-id", keyId,
			"--message", b64("another message"), "--message-type", "RAW",
			"--signature", signed.Signature, "--signing-algorithm", tc.algorithm))
		assert.Contains(t, out, "KMSInvalidSignatureException", tc.spec)
	}
}

// TestKMSCLI_AsymmetricEncryptDecrypt round-trips SM2PKE and
// RSAES_OAEP_SHA_256 through `aws kms encrypt` and `aws kms decrypt`, which
// needs the key and algorithm because asymmetric ciphertext carries neither.
func TestKMSCLI_AsymmetricEncryptDecrypt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ spec, algorithm string }{
		{"SM2", "SM2PKE"},
		{"RSA_2048", "RSAES_OAEP_SHA_256"},
	} {
		keyId := kmsCLICreateKey(t, "--key-spec", tc.spec, "--key-usage", "ENCRYPT_DECRYPT")
		var encrypted struct {
			CiphertextBlob      string `json:"CiphertextBlob"`
			EncryptionAlgorithm string `json:"EncryptionAlgorithm"`
		}
		parseJSON(t, runCLI(t, awsCLI("kms", "encrypt", "--key-id", keyId,
			"--plaintext", b64("asymmetric secret"), "--encryption-algorithm", tc.algorithm,
			"--output", "json")), &encrypted)
		assert.Equal(t, tc.algorithm, encrypted.EncryptionAlgorithm)

		var decrypted struct {
			Plaintext           string `json:"Plaintext"`
			EncryptionAlgorithm string `json:"EncryptionAlgorithm"`
		}
		parseJSON(t, runCLI(t, awsCLI("kms", "decrypt", "--key-id", keyId,
			"--ciphertext-blob", encrypted.CiphertextBlob, "--encryption-algorithm", tc.algorithm,
			"--output", "json")), &decrypted)
		assert.Equal(t, b64("asymmetric secret"), decrypted.Plaintext, tc.spec)
		assert.Equal(t, tc.algorithm, decrypted.EncryptionAlgorithm)

		out := runCLIExpectError(t, awsCLI("kms", "encrypt", "--key-id", keyId,
			"--plaintext", b64("asymmetric secret")))
		assert.Contains(t, out, "InvalidKeyUsageException", tc.spec)
	}

	var pair struct {
		KeyPairSpec              string `json:"KeyPairSpec"`
		PrivateKeyCiphertextBlob string `json:"PrivateKeyCiphertextBlob"`
	}
	parseJSON(t, runCLI(t, awsCLI("kms", "generate-data-key-pair", "--key-id", kmsCLICreateKey(t),
		"--key-pair-spec", "SM2", "--output", "json")), &pair)
	assert.Equal(t, "SM2", pair.KeyPairSpec)
	require.NotEmpty(t, pair.PrivateKeyCiphertextBlob)
}

// TestKMSCLI_EncryptionContext binds `--encryption-context` into the
// ciphertext; `aws kms decrypt` without the same context fails.
func TestKMSCLI_EncryptionContext(t *testing.T) {
	t.Parallel()
	keyId := kmsCLICreateKey(t)
	var encrypted struct {
		CiphertextBlob string `json:"CiphertextBlob"`
	}
	parseJSON(t, runCLI(t, awsCLI("kms", "encrypt", "--key-id", keyId,
		"--plaintext", b64("bound secret"), "--encryption-context", "Purpose=cli,Stage=test",
		"--output", "json")), &encrypted)

	out := runCLIExpectError(t, awsCLI("kms", "decrypt", "--ciphertext-blob", encrypted.CiphertextBlob))
	assert.Contains(t, out, "InvalidCiphertextException")
	out = runCLIExpectError(t, awsCLI("kms", "decrypt", "--ciphertext-blob", encrypted.CiphertextBlob,
		"--encryption-context", "Purpose=cli,Stage=Test"))
	assert.Contains(t, out, "InvalidCiphertextException")

	var decrypted struct {
		Plaintext           string `json:"Plaintext"`
		EncryptionAlgorithm string `json:"EncryptionAlgorithm"`
		KeyMaterialId       string `json:"KeyMaterialId"`
	}
	parseJSON(t, runCLI(t, awsCLI("kms", "decrypt", "--ciphertext-blob", encrypted.CiphertextBlob,
		"--encryption-context", "Stage=test,Purpose=cli", "--output", "json")), &decrypted)
	assert.Equal(t, b64("bound secret"), decrypted.Plaintext)
	assert.Equal(t, "SYMMETRIC_DEFAULT", decrypted.EncryptionAlgorithm)
	assert.Len(t, decrypted.KeyMaterialId, 64)
}
