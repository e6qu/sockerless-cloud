package aws_sdk_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kms"
	kmstypes "github.com/aws/aws-sdk-go-v2/service/kms/types"
	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	secpecdsa "github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"github.com/emmansun/gmsm/sm2"
	"github.com/emmansun/gmsm/smx509"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestKMS_SM2SignVerify signs with an SM2 key and checks each signature
// offline the way kms-offline-operations.md.gz describes: a RAW message under
// the default distinguishing ID 1234567812345678, and a DIGEST the caller
// computed under an ID of its own.
func TestKMS_SM2SignVerify(t *testing.T) {
	t.Parallel()
	c := kmsClient()
	created, err := c.CreateKey(ctx, &kms.CreateKeyInput{
		KeySpec:  kmstypes.KeySpecSm2,
		KeyUsage: kmstypes.KeyUsageTypeSignVerify,
	})
	require.NoError(t, err)
	keyID := created.KeyMetadata.KeyId
	assert.Equal(t, []kmstypes.SigningAlgorithmSpec{kmstypes.SigningAlgorithmSpecSm2dsa}, created.KeyMetadata.SigningAlgorithms)

	pub, err := c.GetPublicKey(ctx, &kms.GetPublicKeyInput{KeyId: keyID})
	require.NoError(t, err)
	assert.Equal(t, kmstypes.KeySpecSm2, pub.KeySpec)
	parsed, err := smx509.ParsePKIXPublicKey(pub.PublicKey)
	require.NoError(t, err)
	sm2Pub, ok := parsed.(*ecdsa.PublicKey)
	require.True(t, ok, "the public key is an SM2 EC key, got %T", parsed)
	require.True(t, sm2.IsSM2PublicKey(sm2Pub), "the public key lies on sm2p256v1")

	message := []byte("sign me with SM2DSA")
	raw, err := c.Sign(ctx, &kms.SignInput{KeyId: keyID, Message: message,
		MessageType: kmstypes.MessageTypeRaw, SigningAlgorithm: kmstypes.SigningAlgorithmSpecSm2dsa})
	require.NoError(t, err)
	assert.True(t, sm2.VerifyASN1WithSM2(sm2Pub, []byte("1234567812345678"), message, raw.Signature),
		"KMS hashes a RAW message under the default distinguishing ID")

	ownID := []byte("alice@example.com")
	digest, err := sm2.CalculateSM2Hash(sm2Pub, message, ownID)
	require.NoError(t, err)
	signed, err := c.Sign(ctx, &kms.SignInput{KeyId: keyID, Message: digest,
		MessageType: kmstypes.MessageTypeDigest, SigningAlgorithm: kmstypes.SigningAlgorithmSpecSm2dsa})
	require.NoError(t, err)
	assert.True(t, sm2.VerifyASN1WithSM2(sm2Pub, ownID, message, signed.Signature),
		"KMS signs a DIGEST computed under the caller's distinguishing ID as given")

	verified, err := c.Verify(ctx, &kms.VerifyInput{KeyId: keyID, Message: message, Signature: raw.Signature,
		MessageType: kmstypes.MessageTypeRaw, SigningAlgorithm: kmstypes.SigningAlgorithmSpecSm2dsa})
	require.NoError(t, err)
	assert.True(t, verified.SignatureValid)

	_, err = c.Verify(ctx, &kms.VerifyInput{KeyId: keyID, Message: []byte("another message"), Signature: raw.Signature,
		MessageType: kmstypes.MessageTypeRaw, SigningAlgorithm: kmstypes.SigningAlgorithmSpecSm2dsa})
	var invalid *kmstypes.KMSInvalidSignatureException
	require.ErrorAs(t, err, &invalid)
}

// TestKMS_SM2EncryptDecrypt encrypts offline with SM2PKE into the ASN.1 form
// kms-offline-operations.md.gz requires and decrypts in KMS, and round-trips
// a KMS ciphertext.
func TestKMS_SM2EncryptDecrypt(t *testing.T) {
	t.Parallel()
	c := kmsClient()
	created, err := c.CreateKey(ctx, &kms.CreateKeyInput{
		KeySpec:  kmstypes.KeySpecSm2,
		KeyUsage: kmstypes.KeyUsageTypeEncryptDecrypt,
	})
	require.NoError(t, err)
	keyID := created.KeyMetadata.KeyId
	assert.Equal(t, []kmstypes.EncryptionAlgorithmSpec{kmstypes.EncryptionAlgorithmSpecSm2pke}, created.KeyMetadata.EncryptionAlgorithms)

	pub, err := c.GetPublicKey(ctx, &kms.GetPublicKeyInput{KeyId: keyID})
	require.NoError(t, err)
	parsed, err := smx509.ParsePKIXPublicKey(pub.PublicKey)
	require.NoError(t, err)
	plaintext := []byte("encrypted offline under SM2PKE")
	offline, err := sm2.EncryptASN1(rand.Reader, parsed.(*ecdsa.PublicKey), plaintext)
	require.NoError(t, err)

	decrypted, err := c.Decrypt(ctx, &kms.DecryptInput{KeyId: keyID, CiphertextBlob: offline,
		EncryptionAlgorithm: kmstypes.EncryptionAlgorithmSpecSm2pke})
	require.NoError(t, err)
	assert.Equal(t, plaintext, decrypted.Plaintext)
	assert.Equal(t, kmstypes.EncryptionAlgorithmSpecSm2pke, decrypted.EncryptionAlgorithm)
	assert.Nil(t, decrypted.KeyMaterialId, "only a symmetric key reports its key material")

	encrypted, err := c.Encrypt(ctx, &kms.EncryptInput{KeyId: keyID, Plaintext: plaintext,
		EncryptionAlgorithm: kmstypes.EncryptionAlgorithmSpecSm2pke})
	require.NoError(t, err)
	var structure struct {
		X, Y       asn1.RawValue
		Hash       []byte
		Ciphertext []byte
	}
	rest, err := asn1.Unmarshal(encrypted.CiphertextBlob, &structure)
	require.NoError(t, err, "KMS returns SM2PKE ciphertext in its ASN.1 form")
	assert.Empty(t, rest)
	assert.Len(t, structure.Hash, 32, "the C3 member is an SM3 hash")
	roundTrip, err := c.Decrypt(ctx, &kms.DecryptInput{KeyId: keyID, CiphertextBlob: encrypted.CiphertextBlob,
		EncryptionAlgorithm: kmstypes.EncryptionAlgorithmSpecSm2pke})
	require.NoError(t, err)
	assert.Equal(t, plaintext, roundTrip.Plaintext)

	_, err = c.Decrypt(ctx, &kms.DecryptInput{CiphertextBlob: encrypted.CiphertextBlob,
		EncryptionAlgorithm: kmstypes.EncryptionAlgorithmSpecSm2pke})
	requireAWSErrorCode(t, err, "InvalidCiphertextException")
}

// TestKMS_SM2AndSecp256k1KeyAgreement runs ECDH on SM2 and secp256k1 keys
// against peers generated with independent libraries.
func TestKMS_SM2AndSecp256k1KeyAgreement(t *testing.T) {
	t.Parallel()
	c := kmsClient()

	sm2Key, err := c.CreateKey(ctx, &kms.CreateKeyInput{
		KeySpec: kmstypes.KeySpecSm2, KeyUsage: kmstypes.KeyUsageTypeKeyAgreement})
	require.NoError(t, err)
	sm2Pub, err := c.GetPublicKey(ctx, &kms.GetPublicKeyInput{KeyId: sm2Key.KeyMetadata.KeyId})
	require.NoError(t, err)
	assert.Equal(t, []kmstypes.KeyAgreementAlgorithmSpec{kmstypes.KeyAgreementAlgorithmSpecEcdh}, sm2Pub.KeyAgreementAlgorithms)
	parsed, err := smx509.ParsePKIXPublicKey(sm2Pub.PublicKey)
	require.NoError(t, err)
	kmsECDH, err := sm2.PublicKeyToECDH(parsed.(*ecdsa.PublicKey))
	require.NoError(t, err)
	peer, err := sm2.GenerateKey(rand.Reader)
	require.NoError(t, err)
	peerDER, err := smx509.MarshalPKIXPublicKey(&peer.PublicKey)
	require.NoError(t, err)
	derived, err := c.DeriveSharedSecret(ctx, &kms.DeriveSharedSecretInput{KeyId: sm2Key.KeyMetadata.KeyId,
		KeyAgreementAlgorithm: kmstypes.KeyAgreementAlgorithmSpecEcdh, PublicKey: peerDER})
	require.NoError(t, err)
	peerECDH, err := peer.ECDH()
	require.NoError(t, err)
	expected, err := peerECDH.ECDH(kmsECDH)
	require.NoError(t, err)
	assert.Equal(t, expected, derived.SharedSecret)

	k1Key, err := c.CreateKey(ctx, &kms.CreateKeyInput{
		KeySpec: kmstypes.KeySpecEccSecgP256k1, KeyUsage: kmstypes.KeyUsageTypeKeyAgreement})
	require.NoError(t, err)
	k1Pub, err := c.GetPublicKey(ctx, &kms.GetPublicKeyInput{KeyId: k1Key.KeyMetadata.KeyId})
	require.NoError(t, err)
	kmsPoint := secp256k1PublicKey(t, k1Pub.PublicKey)
	peerK1, err := secp256k1.GeneratePrivateKey()
	require.NoError(t, err)
	derived, err = c.DeriveSharedSecret(ctx, &kms.DeriveSharedSecretInput{KeyId: k1Key.KeyMetadata.KeyId,
		KeyAgreementAlgorithm: kmstypes.KeyAgreementAlgorithmSpecEcdh, PublicKey: secp256k1SPKI(t, peerK1.PubKey())})
	require.NoError(t, err)
	assert.Equal(t, secp256k1.GenerateSharedSecret(peerK1, kmsPoint), derived.SharedSecret)

	_, err = c.DeriveSharedSecret(ctx, &kms.DeriveSharedSecretInput{KeyId: k1Key.KeyMetadata.KeyId,
		KeyAgreementAlgorithm: kmstypes.KeyAgreementAlgorithmSpecEcdh, PublicKey: peerDER})
	requireAWSErrorCode(t, err, "ValidationException")
}

// TestKMS_Secp256k1SignVerify checks that an ECC_SECG_P256K1 key lies on
// secp256k1 (OID 1.3.132.0.10) and that its ECDSA_SHA_256 signatures verify
// offline.
func TestKMS_Secp256k1SignVerify(t *testing.T) {
	t.Parallel()
	c := kmsClient()
	created, err := c.CreateKey(ctx, &kms.CreateKeyInput{
		KeySpec:  kmstypes.KeySpecEccSecgP256k1,
		KeyUsage: kmstypes.KeyUsageTypeSignVerify,
	})
	require.NoError(t, err)
	keyID := created.KeyMetadata.KeyId

	pub, err := c.GetPublicKey(ctx, &kms.GetPublicKeyInput{KeyId: keyID})
	require.NoError(t, err)
	point := secp256k1PublicKey(t, pub.PublicKey)

	message := []byte("sign me on secp256k1")
	signed, err := c.Sign(ctx, &kms.SignInput{KeyId: keyID, Message: message,
		MessageType: kmstypes.MessageTypeRaw, SigningAlgorithm: kmstypes.SigningAlgorithmSpecEcdsaSha256})
	require.NoError(t, err)
	sig, err := secpecdsa.ParseDERSignature(signed.Signature)
	require.NoError(t, err)
	digest := sha256.Sum256(message)
	assert.True(t, sig.Verify(digest[:], point))

	pair, err := c.GenerateDataKeyPair(ctx, &kms.GenerateDataKeyPairInput{KeyId: aws.String(kmsSymmetricKey(t, c)),
		KeyPairSpec: kmstypes.DataKeyPairSpecEccSecgP256k1})
	require.NoError(t, err)
	pairPoint := secp256k1PublicKey(t, pair.PublicKey)
	var info struct {
		Version    int
		Algorithm  struct{ Algorithm, Curve asn1.ObjectIdentifier }
		PrivateKey []byte
	}
	_, err = asn1.Unmarshal(pair.PrivateKeyPlaintext, &info)
	require.NoError(t, err)
	assert.True(t, info.Algorithm.Curve.Equal(asn1.ObjectIdentifier{1, 3, 132, 0, 10}))
	var inner struct {
		Version    int
		PrivateKey []byte
	}
	_, err = asn1.Unmarshal(info.PrivateKey, &inner)
	require.NoError(t, err)
	assert.True(t, secp256k1.PrivKeyFromBytes(inner.PrivateKey).PubKey().IsEqual(pairPoint),
		"the data key pair's private key matches its public key")

	smPair, err := c.GenerateDataKeyPair(ctx, &kms.GenerateDataKeyPairInput{KeyId: aws.String(kmsSymmetricKey(t, c)),
		KeyPairSpec: kmstypes.DataKeyPairSpecSm2})
	require.NoError(t, err)
	smPriv, err := smx509.ParsePKCS8PrivateKey(smPair.PrivateKeyPlaintext)
	require.NoError(t, err)
	_, isSM2 := smPriv.(*sm2.PrivateKey)
	assert.True(t, isSM2, "an SM2 data key pair's private key is an SM2 key, got %T", smPriv)
}

// TestKMS_RSAEncryptDecrypt encrypts offline with RSAES_OAEP_SHA_256 and
// decrypts in KMS, and round-trips RSAES_OAEP_SHA_1 through KMS.
func TestKMS_RSAEncryptDecrypt(t *testing.T) {
	t.Parallel()
	c := kmsClient()
	created, err := c.CreateKey(ctx, &kms.CreateKeyInput{
		KeySpec:  kmstypes.KeySpecRsa2048,
		KeyUsage: kmstypes.KeyUsageTypeEncryptDecrypt,
	})
	require.NoError(t, err)
	keyID := created.KeyMetadata.KeyId

	pub, err := c.GetPublicKey(ctx, &kms.GetPublicKeyInput{KeyId: keyID})
	require.NoError(t, err)
	parsed, err := x509.ParsePKIXPublicKey(pub.PublicKey)
	require.NoError(t, err)
	plaintext := []byte("encrypted offline under RSAES_OAEP_SHA_256")
	offline, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, parsed.(*rsa.PublicKey), plaintext, nil)
	require.NoError(t, err)
	decrypted, err := c.Decrypt(ctx, &kms.DecryptInput{KeyId: keyID, CiphertextBlob: offline,
		EncryptionAlgorithm: kmstypes.EncryptionAlgorithmSpecRsaesOaepSha256})
	require.NoError(t, err)
	assert.Equal(t, plaintext, decrypted.Plaintext)

	encrypted, err := c.Encrypt(ctx, &kms.EncryptInput{KeyId: keyID, Plaintext: plaintext,
		EncryptionAlgorithm: kmstypes.EncryptionAlgorithmSpecRsaesOaepSha1})
	require.NoError(t, err)
	assert.Equal(t, kmstypes.EncryptionAlgorithmSpecRsaesOaepSha1, encrypted.EncryptionAlgorithm)
	assert.Len(t, encrypted.CiphertextBlob, 256, "RSA ciphertext is as long as the modulus")

	_, err = c.Decrypt(ctx, &kms.DecryptInput{KeyId: keyID, CiphertextBlob: encrypted.CiphertextBlob,
		EncryptionAlgorithm: kmstypes.EncryptionAlgorithmSpecRsaesOaepSha256})
	requireAWSErrorCode(t, err, "InvalidCiphertextException")

	_, err = c.Encrypt(ctx, &kms.EncryptInput{KeyId: keyID, Plaintext: plaintext})
	requireAWSErrorCode(t, err, "InvalidKeyUsageException")

	_, err = c.Encrypt(ctx, &kms.EncryptInput{KeyId: keyID, Plaintext: bytes.Repeat([]byte{1}, 215),
		EncryptionAlgorithm: kmstypes.EncryptionAlgorithmSpecRsaesOaepSha1})
	requireAWSErrorCode(t, err, "ValidationException")
}

// TestKMS_EncryptionContext binds an encryption context into symmetric
// ciphertext: decryption needs the same context, an exact case-sensitive
// match, or fails with InvalidCiphertextException.
func TestKMS_EncryptionContext(t *testing.T) {
	t.Parallel()
	c := kmsClient()
	keyID := kmsSymmetricKey(t, c)
	described, err := c.DescribeKey(ctx, &kms.DescribeKeyInput{KeyId: aws.String(keyID)})
	require.NoError(t, err)
	assert.Equal(t, []kmstypes.EncryptionAlgorithmSpec{kmstypes.EncryptionAlgorithmSpecSymmetricDefault},
		described.KeyMetadata.EncryptionAlgorithms)

	context := map[string]string{"Department": "10103.0", "Purpose": "test"}
	encrypted, err := c.Encrypt(ctx, &kms.EncryptInput{KeyId: aws.String(keyID), Plaintext: []byte("bound"),
		EncryptionContext: context})
	require.NoError(t, err)
	assert.Equal(t, kmstypes.EncryptionAlgorithmSpecSymmetricDefault, encrypted.EncryptionAlgorithm)

	decrypted, err := c.Decrypt(ctx, &kms.DecryptInput{CiphertextBlob: encrypted.CiphertextBlob,
		EncryptionContext: map[string]string{"Purpose": "test", "Department": "10103.0"}})
	require.NoError(t, err)
	assert.Equal(t, []byte("bound"), decrypted.Plaintext)
	assert.Equal(t, kmstypes.EncryptionAlgorithmSpecSymmetricDefault, decrypted.EncryptionAlgorithm)
	require.NotNil(t, decrypted.KeyMaterialId)
	assert.Len(t, *decrypted.KeyMaterialId, 64)

	for _, wrong := range []map[string]string{
		nil,
		{"Department": "10103.0"},
		{"Department": "10103.0", "Purpose": "Test"},
		{"Department": "10103.0", "Purpose": "test", "Extra": "x"},
	} {
		_, err = c.Decrypt(ctx, &kms.DecryptInput{CiphertextBlob: encrypted.CiphertextBlob, EncryptionContext: wrong})
		requireAWSErrorCode(t, err, "InvalidCiphertextException")
	}

	dataKey, err := c.GenerateDataKey(ctx, &kms.GenerateDataKeyInput{KeyId: aws.String(keyID),
		KeySpec: kmstypes.DataKeySpecAes256, EncryptionContext: context})
	require.NoError(t, err)
	assert.Equal(t, decrypted.KeyMaterialId, dataKey.KeyMaterialId)
	_, err = c.Decrypt(ctx, &kms.DecryptInput{CiphertextBlob: dataKey.CiphertextBlob})
	requireAWSErrorCode(t, err, "InvalidCiphertextException")
	unwrapped, err := c.Decrypt(ctx, &kms.DecryptInput{CiphertextBlob: dataKey.CiphertextBlob, EncryptionContext: context})
	require.NoError(t, err)
	assert.Equal(t, dataKey.Plaintext, unwrapped.Plaintext)

	destID := kmsSymmetricKey(t, c)
	destContext := map[string]string{"Stage": "re-encrypted"}
	_, err = c.ReEncrypt(ctx, &kms.ReEncryptInput{CiphertextBlob: encrypted.CiphertextBlob,
		DestinationKeyId: aws.String(destID)})
	requireAWSErrorCode(t, err, "InvalidCiphertextException")
	reEncrypted, err := c.ReEncrypt(ctx, &kms.ReEncryptInput{CiphertextBlob: encrypted.CiphertextBlob,
		SourceEncryptionContext: context, DestinationKeyId: aws.String(destID), DestinationEncryptionContext: destContext})
	require.NoError(t, err)
	assert.Equal(t, kmstypes.EncryptionAlgorithmSpecSymmetricDefault, reEncrypted.SourceEncryptionAlgorithm)
	assert.Equal(t, kmstypes.EncryptionAlgorithmSpecSymmetricDefault, reEncrypted.DestinationEncryptionAlgorithm)
	assert.NotNil(t, reEncrypted.SourceKeyMaterialId)
	assert.NotNil(t, reEncrypted.DestinationKeyMaterialId)
	final, err := c.Decrypt(ctx, &kms.DecryptInput{CiphertextBlob: reEncrypted.CiphertextBlob,
		EncryptionContext: destContext, KeyId: aws.String(destID)})
	require.NoError(t, err)
	assert.Equal(t, []byte("bound"), final.Plaintext)
}

func kmsSymmetricKey(t *testing.T, c *kms.Client) string {
	t.Helper()
	created, err := c.CreateKey(ctx, &kms.CreateKeyInput{})
	require.NoError(t, err)
	return *created.KeyMetadata.KeyId
}

func secp256k1PublicKey(t *testing.T, der []byte) *secp256k1.PublicKey {
	t.Helper()
	var spki struct {
		Algorithm struct{ Algorithm, Curve asn1.ObjectIdentifier }
		PublicKey asn1.BitString
	}
	_, err := asn1.Unmarshal(der, &spki)
	require.NoError(t, err)
	require.True(t, spki.Algorithm.Algorithm.Equal(asn1.ObjectIdentifier{1, 2, 840, 10045, 2, 1}), "id-ecPublicKey")
	require.True(t, spki.Algorithm.Curve.Equal(asn1.ObjectIdentifier{1, 3, 132, 0, 10}), "named curve secp256k1")
	point, err := secp256k1.ParsePubKey(spki.PublicKey.RightAlign())
	require.NoError(t, err)
	return point
}

func secp256k1SPKI(t *testing.T, pub *secp256k1.PublicKey) []byte {
	t.Helper()
	point := pub.SerializeUncompressed()
	der, err := asn1.Marshal(struct {
		Algorithm struct{ Algorithm, Curve asn1.ObjectIdentifier }
		PublicKey asn1.BitString
	}{
		Algorithm: struct{ Algorithm, Curve asn1.ObjectIdentifier }{
			asn1.ObjectIdentifier{1, 2, 840, 10045, 2, 1}, asn1.ObjectIdentifier{1, 3, 132, 0, 10}},
		PublicKey: asn1.BitString{Bytes: point, BitLength: 8 * len(point)},
	})
	require.NoError(t, err)
	return der
}
