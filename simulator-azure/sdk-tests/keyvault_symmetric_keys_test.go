package azure_sdk_test

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An oct-HSM key encrypts and decrypts with AES-GCM and AES-CBC, wraps with
// AES Key Wrap and signs with HMAC; each result checks offline against the
// imported key material, and an algorithm whose size the key does not match
// is refused.
func TestKeyVault_SDK_SymmetricKeyOperations(t *testing.T) {
	t.Parallel()
	vault := "kv-sdk-oct-keys"
	createKVViaARM(t, "kv-sdk-oct-keys-rg", vault)
	client := kvKeysClient(t, vault)

	material, _ := hex.DecodeString("000102030405060708090A0B0C0D0E0F")
	_, err := client.ImportKey(ctx, "aes128", azkeys.ImportKeyParameters{
		Key: &azkeys.JSONWebKey{Kty: to.Ptr(azkeys.KeyTypeOctHSM), K: material},
	}, nil)
	require.NoError(t, err)
	block, err := aes.NewCipher(material)
	require.NoError(t, err)

	cek, _ := hex.DecodeString("00112233445566778899AABBCCDDEEFF")
	wrapped, err := client.WrapKey(ctx, "aes128", "", azkeys.KeyOperationParameters{
		Algorithm: to.Ptr(azkeys.EncryptionAlgorithmA128KW), Value: cek}, nil)
	require.NoError(t, err)
	assert.Equal(t, "1fa68b0a8112b447aef34bd8fb5a7b829d3e862371d2cfe5", hex.EncodeToString(wrapped.Result), "RFC 3394 section 4.1")
	unwrapped, err := client.UnwrapKey(ctx, "aes128", "", azkeys.KeyOperationParameters{
		Algorithm: to.Ptr(azkeys.EncryptionAlgorithmA128KW), Value: wrapped.Result}, nil)
	require.NoError(t, err)
	assert.Equal(t, cek, unwrapped.Result)

	aad := []byte("ledger-2026")
	sealed, err := client.Encrypt(ctx, "aes128", "", azkeys.KeyOperationParameters{
		Algorithm: to.Ptr(azkeys.EncryptionAlgorithmA128GCM), Value: []byte("closed books"),
		AdditionalAuthenticatedData: aad}, nil)
	require.NoError(t, err)
	require.Len(t, sealed.IV, 12, "Key Vault generates the AES-GCM nonce")
	require.Len(t, sealed.AuthenticationTag, 16)
	gcm, err := cipher.NewGCM(block)
	require.NoError(t, err)
	offline, err := gcm.Open(nil, sealed.IV, append(append([]byte(nil), sealed.Result...), sealed.AuthenticationTag...), aad)
	require.NoError(t, err)
	assert.Equal(t, "closed books", string(offline))
	opened, err := client.Decrypt(ctx, "aes128", "", azkeys.KeyOperationParameters{
		Algorithm: to.Ptr(azkeys.EncryptionAlgorithmA128GCM), Value: sealed.Result, IV: sealed.IV,
		AuthenticationTag: sealed.AuthenticationTag, AdditionalAuthenticatedData: aad}, nil)
	require.NoError(t, err)
	assert.Equal(t, "closed books", string(opened.Result))
	_, err = client.Decrypt(ctx, "aes128", "", azkeys.KeyOperationParameters{
		Algorithm: to.Ptr(azkeys.EncryptionAlgorithmA128GCM), Value: sealed.Result, IV: sealed.IV,
		AuthenticationTag: sealed.AuthenticationTag, AdditionalAuthenticatedData: []byte("other")}, nil)
	requireKVErrorCode(t, err, "BadParameter")

	iv := []byte("0123456789ABCDEF")
	cbc, err := client.Encrypt(ctx, "aes128", "", azkeys.KeyOperationParameters{
		Algorithm: to.Ptr(azkeys.EncryptionAlgorithmA128CBCPAD), IV: iv, Value: []byte("plaintext")}, nil)
	require.NoError(t, err)
	assert.Equal(t, iv, cbc.IV)
	plain := make([]byte, len(cbc.Result))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, cbc.Result)
	assert.Equal(t, "plaintext", string(plain[:9]), "PKCS #7 pads the block")
	decrypted, err := client.Decrypt(ctx, "aes128", "", azkeys.KeyOperationParameters{
		Algorithm: to.Ptr(azkeys.EncryptionAlgorithmA128CBCPAD), IV: cbc.IV, Value: cbc.Result}, nil)
	require.NoError(t, err)
	assert.Equal(t, "plaintext", string(decrypted.Result))

	signed, err := client.Sign(ctx, "aes128", "", azkeys.SignParameters{
		Algorithm: to.Ptr(azkeys.SignatureAlgorithmHS256), Value: []byte("message")}, nil)
	require.NoError(t, err)
	mac := hmac.New(sha256.New, material)
	mac.Write([]byte("message"))
	assert.Equal(t, mac.Sum(nil), signed.Result)
	verified, err := client.Verify(ctx, "aes128", "", azkeys.VerifyParameters{
		Algorithm: to.Ptr(azkeys.SignatureAlgorithmHS256), Digest: []byte("message"), Signature: signed.Result}, nil)
	require.NoError(t, err)
	assert.True(t, *verified.Value)
	verified, err = client.Verify(ctx, "aes128", "", azkeys.VerifyParameters{
		Algorithm: to.Ptr(azkeys.SignatureAlgorithmHS256), Digest: []byte("massage"), Signature: signed.Result}, nil)
	require.NoError(t, err)
	assert.False(t, *verified.Value)

	_, err = client.Encrypt(ctx, "aes128", "", azkeys.KeyOperationParameters{
		Algorithm: to.Ptr(azkeys.EncryptionAlgorithmA256GCM), Value: []byte("x")}, nil)
	requireKVErrorCode(t, err, "BadParameter")

	_, err = client.CreateKey(ctx, "aes256", azkeys.CreateKeyParameters{
		Kty: to.Ptr(azkeys.KeyTypeOctHSM), KeySize: to.Ptr[int32](256)}, nil)
	require.NoError(t, err)
	sealed, err = client.Encrypt(ctx, "aes256", "", azkeys.KeyOperationParameters{
		Algorithm: to.Ptr(azkeys.EncryptionAlgorithmA256GCM), Value: []byte("generated")}, nil)
	require.NoError(t, err)
	opened, err = client.Decrypt(ctx, "aes256", "", azkeys.KeyOperationParameters{
		Algorithm: to.Ptr(azkeys.EncryptionAlgorithmA256GCM), Value: sealed.Result, IV: sealed.IV,
		AuthenticationTag: sealed.AuthenticationTag}, nil)
	require.NoError(t, err)
	assert.Equal(t, "generated", string(opened.Result))
}

func requireKVErrorCode(t *testing.T, err error, code string) {
	t.Helper()
	var respErr *azcore.ResponseError
	require.True(t, errors.As(err, &respErr), "want *azcore.ResponseError, got %v", err)
	assert.Equal(t, code, respErr.ErrorCode)
}
