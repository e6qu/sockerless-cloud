package gcp_cli_test

import (
	"crypto/sha256"
	"encoding/asn1"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	secpecdsa "github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"github.com/emmansun/gmsm/mldsa"
	"github.com/emmansun/gmsm/slhdsa"
	"github.com/stretchr/testify/require"
)

// gcloud signs with EC_SIGN_SECP256K1_SHA256 over a SHA-256 digest, and with
// the pure ML-DSA and SLH-DSA algorithms over the data itself.
func TestKMSCLISecp256k1AndPostQuantumSigning(t *testing.T) {
	t.Parallel()
	const ring = "cli-kms-pq-sign-ring"
	runCLI(t, gcloudCLI("kms", "keyrings", "create", ring, "--location=global"))
	dir := t.TempDir()
	input := filepath.Join(dir, "message.txt")
	message := []byte("signed through gcloud")
	require.NoError(t, os.WriteFile(input, message, 0o600))

	runCLI(t, gcloudCLI("kms", "keys", "create", "k1", "--keyring="+ring, "--location=global",
		"--purpose=asymmetric-signing", "--default-algorithm=ec-sign-secp256k1-sha256"))
	pubFile := filepath.Join(dir, "k1.pem")
	runCLI(t, gcloudCLI("kms", "keys", "versions", "get-public-key", "1", "--key=k1", "--keyring="+ring,
		"--location=global", "--output-file="+pubFile))
	pemBytes, err := os.ReadFile(pubFile)
	require.NoError(t, err)
	block, _ := pem.Decode(pemBytes)
	require.NotNil(t, block, "gcloud wrote no PEM public key: %s", pemBytes)
	var spki struct {
		Algorithm struct{ Algorithm, Curve asn1.ObjectIdentifier }
		PublicKey asn1.BitString
	}
	_, err = asn1.Unmarshal(block.Bytes, &spki)
	require.NoError(t, err)
	point, err := secp256k1.ParsePubKey(spki.PublicKey.RightAlign())
	require.NoError(t, err)
	sigFile := filepath.Join(dir, "k1.sig")
	runCLI(t, gcloudCLI("kms", "asymmetric-sign", "--version=1", "--key=k1", "--keyring="+ring,
		"--location=global", "--digest-algorithm=sha256", "--input-file="+input, "--signature-file="+sigFile))
	sigBytes, err := os.ReadFile(sigFile)
	require.NoError(t, err)
	sig, err := secpecdsa.ParseDERSignature(sigBytes)
	require.NoError(t, err)
	digest := sha256.Sum256(message)
	require.True(t, sig.Verify(digest[:], point))

	runCLI(t, gcloudCLI("kms", "keys", "create", "ml-dsa", "--keyring="+ring, "--location=global",
		"--purpose=asymmetric-signing", "--default-algorithm=pq-sign-ml-dsa-44"))
	rawFile := filepath.Join(dir, "ml-dsa.raw")
	runCLI(t, gcloudCLI("kms", "keys", "versions", "get-public-key", "1", "--key=ml-dsa", "--keyring="+ring,
		"--location=global", "--public-key-format=nist-pqc", "--output-file="+rawFile))
	raw, err := os.ReadFile(rawFile)
	require.NoError(t, err)
	mlPub, err := mldsa.NewPublicKey44(raw)
	require.NoError(t, err)
	mlSigFile := filepath.Join(dir, "ml-dsa.sig")
	runCLI(t, gcloudCLI("kms", "asymmetric-sign", "--version=1", "--key=ml-dsa", "--keyring="+ring,
		"--location=global", "--input-file="+input, "--signature-file="+mlSigFile))
	mlSig, err := os.ReadFile(mlSigFile)
	require.NoError(t, err)
	require.True(t, mlPub.VerifyWithOptions(mlSig, message, &mldsa.Options{}))

	runCLI(t, gcloudCLI("kms", "keys", "create", "slh-dsa", "--keyring="+ring, "--location=global",
		"--purpose=asymmetric-signing", "--default-algorithm=pq-sign-slh-dsa-sha2-128s"))
	slhRawFile := filepath.Join(dir, "slh-dsa.raw")
	runCLI(t, gcloudCLI("kms", "keys", "versions", "get-public-key", "1", "--key=slh-dsa", "--keyring="+ring,
		"--location=global", "--public-key-format=nist-pqc", "--output-file="+slhRawFile))
	slhRaw, err := os.ReadFile(slhRawFile)
	require.NoError(t, err)
	slhPub, err := slhdsa.NewPublicKey(slhRaw, &slhdsa.SLHDSA128SmallSHA2)
	require.NoError(t, err)
	slhSigFile := filepath.Join(dir, "slh-dsa.sig")
	runCLI(t, gcloudCLI("kms", "asymmetric-sign", "--version=1", "--key=slh-dsa", "--keyring="+ring,
		"--location=global", "--input-file="+input, "--signature-file="+slhSigFile))
	slhSig, err := os.ReadFile(slhSigFile)
	require.NoError(t, err)
	require.True(t, slhPub.VerifyWithOptions(slhSig, message, &slhdsa.Options{}))
}
