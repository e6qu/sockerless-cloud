package gcp_sdk_test

import (
	"crypto/sha256"
	"encoding/asn1"
	"encoding/pem"
	"math/big"
	"testing"

	"cloud.google.com/go/kms/apiv1/kmspb"
	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	secpecdsa "github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"github.com/emmansun/gmsm/mldsa"
	"github.com/emmansun/gmsm/slhdsa"
	"github.com/emmansun/gmsm/smx509"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
)

// TestCloudKMS_GRPC_Secp256k1SignsLowS signs with EC_SIGN_SECP256K1_SHA256 and
// checks each signature offline on secp256k1, in the low-S form
// kms-algorithms.md.gz states Cloud KMS produces.
func TestCloudKMS_GRPC_Secp256k1SignsLowS(t *testing.T) {
	t.Parallel()
	c := newKMSGRPCClient(t)
	ringName := kmsKeyRingForTest(t, c, "grpc-secp256k1")
	key := kmsCreateKeyWithAlgorithm(t, c, ringName, "k1", kmspb.CryptoKey_ASYMMETRIC_SIGN, kmspb.CryptoKeyVersion_EC_SIGN_SECP256K1_SHA256, false)
	versionName := key.GetName() + "/cryptoKeyVersions/1"

	pub, err := c.GetPublicKey(ctx, &kmspb.GetPublicKeyRequest{Name: versionName})
	require.NoError(t, err)
	require.Equal(t, kmspb.CryptoKeyVersion_EC_SIGN_SECP256K1_SHA256, pub.GetAlgorithm())
	block, _ := pem.Decode([]byte(pub.GetPem()))
	require.NotNil(t, block)
	var spki struct {
		Algorithm struct{ Algorithm, Curve asn1.ObjectIdentifier }
		PublicKey asn1.BitString
	}
	_, err = asn1.Unmarshal(block.Bytes, &spki)
	require.NoError(t, err)
	require.True(t, spki.Algorithm.Curve.Equal(asn1.ObjectIdentifier{1, 3, 132, 0, 10}), "named curve secp256k1")
	point, err := secp256k1.ParsePubKey(spki.PublicKey.RightAlign())
	require.NoError(t, err)

	halfOrder := new(big.Int).Rsh(secp256k1.S256().Params().N, 1)
	for i := range 16 {
		message := []byte{byte(i), 'k', '1'}
		digest := sha256.Sum256(message)
		signed, err := c.AsymmetricSign(ctx, &kmspb.AsymmetricSignRequest{Name: versionName,
			Digest: &kmspb.Digest{Digest: &kmspb.Digest_Sha256{Sha256: digest[:]}}})
		require.NoError(t, err)
		sig, err := secpecdsa.ParseDERSignature(signed.GetSignature())
		require.NoError(t, err)
		require.True(t, sig.Verify(digest[:], point))
		var values struct{ R, S *big.Int }
		_, err = asn1.Unmarshal(signed.GetSignature(), &values)
		require.NoError(t, err)
		require.LessOrEqual(t, values.S.Cmp(halfOrder), 0, "signature %d is not in the low-S form", i)
	}
}

// TestCloudKMS_GRPC_PostQuantumSigning signs with the pure ML-DSA and SLH-DSA
// algorithms, which take data, and verifies offline against the public key in
// each format kms-retrieve-public-key.md.gz allows.
func TestCloudKMS_GRPC_PostQuantumSigning(t *testing.T) {
	t.Parallel()
	c := newKMSGRPCClient(t)
	ringName := kmsKeyRingForTest(t, c, "grpc-pq-sign")
	message := []byte("signed by a post-quantum key")

	mlKey := kmsCreateKeyWithAlgorithm(t, c, ringName, "ml-dsa-65", kmspb.CryptoKey_ASYMMETRIC_SIGN, kmspb.CryptoKeyVersion_PQ_SIGN_ML_DSA_65, false)
	mlVersion := mlKey.GetName() + "/cryptoKeyVersions/1"
	raw, err := c.GetPublicKey(ctx, &kmspb.GetPublicKeyRequest{Name: mlVersion, PublicKeyFormat: kmspb.PublicKey_NIST_PQC})
	require.NoError(t, err)
	require.Equal(t, kmspb.PublicKey_NIST_PQC, raw.GetPublicKeyFormat())
	mlPub, err := mldsa.NewPublicKey65(raw.GetPublicKey().GetData())
	require.NoError(t, err, "NIST_PQC is the FIPS 204 public key encoding")
	pemKey, err := c.GetPublicKey(ctx, &kmspb.GetPublicKeyRequest{Name: mlVersion})
	require.NoError(t, err)
	block, _ := pem.Decode([]byte(pemKey.GetPem()))
	require.NotNil(t, block, "an ML-DSA key also exports as PEM")
	parsed, err := smx509.ParsePKIXPublicKey(block.Bytes)
	require.NoError(t, err)
	require.True(t, mlPub.Equal(parsed), "the PEM key is the NIST_PQC key under id-ml-dsa-65, got %T", parsed)

	signed, err := c.AsymmetricSign(ctx, &kmspb.AsymmetricSignRequest{Name: mlVersion, Data: message})
	require.NoError(t, err)
	require.True(t, mlPub.VerifyWithOptions(signed.GetSignature(), message, &mldsa.Options{}))
	require.False(t, mlPub.VerifyWithOptions(signed.GetSignature(), []byte("another message"), &mldsa.Options{}))
	digest := sha256.Sum256(message)
	_, err = c.AsymmetricSign(ctx, &kmspb.AsymmetricSignRequest{Name: mlVersion,
		Digest: &kmspb.Digest{Digest: &kmspb.Digest_Sha256{Sha256: digest[:]}}})
	requireGRPCCode(t, err, codes.InvalidArgument)

	slhKey := kmsCreateKeyWithAlgorithm(t, c, ringName, "slh-dsa", kmspb.CryptoKey_ASYMMETRIC_SIGN, kmspb.CryptoKeyVersion_PQ_SIGN_SLH_DSA_SHA2_128S, false)
	slhVersion := slhKey.GetName() + "/cryptoKeyVersions/1"
	_, err = c.GetPublicKey(ctx, &kmspb.GetPublicKeyRequest{Name: slhVersion})
	requireGRPCCode(t, err, codes.InvalidArgument)
	_, err = c.GetPublicKey(ctx, &kmspb.GetPublicKeyRequest{Name: slhVersion, PublicKeyFormat: kmspb.PublicKey_DER})
	requireGRPCCode(t, err, codes.InvalidArgument)
	slhRaw, err := c.GetPublicKey(ctx, &kmspb.GetPublicKeyRequest{Name: slhVersion, PublicKeyFormat: kmspb.PublicKey_NIST_PQC})
	require.NoError(t, err)
	require.Len(t, slhRaw.GetPublicKey().GetData(), 32, "PK.seed || PK.root for SLH-DSA-SHA2-128s")
	slhPub, err := slhdsa.NewPublicKey(slhRaw.GetPublicKey().GetData(), &slhdsa.SLHDSA128SmallSHA2)
	require.NoError(t, err)
	signed, err = c.AsymmetricSign(ctx, &kmspb.AsymmetricSignRequest{Name: slhVersion, Data: message})
	require.NoError(t, err)
	require.True(t, slhPub.VerifyWithOptions(signed.GetSignature(), message, &slhdsa.Options{}))

	_, err = c.CreateCryptoKey(ctx, &kmspb.CreateCryptoKeyRequest{Parent: ringName, CryptoKeyId: "external-mu",
		CryptoKey: &kmspb.CryptoKey{Purpose: kmspb.CryptoKey_ASYMMETRIC_SIGN,
			VersionTemplate: &kmspb.CryptoKeyVersionTemplate{Algorithm: kmspb.CryptoKeyVersion_PQ_SIGN_ML_DSA_65_EXTERNAL_MU}}})
	requireGRPCCode(t, err, codes.Unimplemented)
}
