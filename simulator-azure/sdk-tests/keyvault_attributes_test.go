package azure_sdk_test

import (
	"crypto/sha256"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestKeyVault_SDK_SecretVersionAttributes expects a secret version to keep
// the attributes an update omits, refuse its read while disabled whatever its
// window, serve a read outside its nbf/exp window, and hold at most 25 KB.
func TestKeyVault_SDK_SecretVersionAttributes(t *testing.T) {
	t.Parallel()
	vault := "kv-sdk-secret-attrs"
	createKVViaARM(t, "kv-sdk-secret-attrs-rg", vault)
	client := kvSecretsClient(t, vault)

	expired := time.Now().Add(-time.Hour)
	first, err := client.SetSecret(ctx, "attrs", azsecrets.SetSecretParameters{
		Value:            to.Ptr("v1"),
		SecretAttributes: &azsecrets.SecretAttributes{Expires: &expired},
	}, nil)
	require.NoError(t, err)
	assert.True(t, *first.Attributes.Enabled, "a set that names only exp leaves the version enabled")
	read, err := client.GetSecret(ctx, "attrs", "", nil)
	require.NoError(t, err, "a get works for an expired secret")
	assert.Equal(t, "v1", *read.Value)

	version := first.ID.Version()
	_, err = client.UpdateSecretProperties(ctx, "attrs", version, azsecrets.UpdateSecretPropertiesParameters{
		SecretAttributes: &azsecrets.SecretAttributes{Enabled: to.Ptr(false)},
	}, nil)
	require.NoError(t, err)
	_, err = client.GetSecret(ctx, "attrs", version, nil)
	requireKVRefused(t, err, "SecretDisabled", "disabled secret")
	_, err = client.GetSecret(ctx, "attrs", "", nil)
	requireKVRefused(t, err, "SecretDisabled", "disabled secret")

	updated, err := client.UpdateSecretProperties(ctx, "attrs", version, azsecrets.UpdateSecretPropertiesParameters{
		Tags: map[string]*string{"stage": to.Ptr("retired")},
	}, nil)
	require.NoError(t, err)
	assert.False(t, *updated.Attributes.Enabled, "an update that names only tags keeps the version disabled")
	assert.Equal(t, expired.Unix(), updated.Attributes.Expires.Unix())

	second, err := client.SetSecret(ctx, "attrs", azsecrets.SetSecretParameters{Value: to.Ptr("v2")}, nil)
	require.NoError(t, err)
	read, err = client.GetSecret(ctx, "attrs", "", nil)
	require.NoError(t, err, "the new version is enabled")
	assert.Equal(t, second.ID.Version(), read.ID.Version())

	_, err = client.SetSecret(ctx, "attrs", azsecrets.SetSecretParameters{Value: to.Ptr(strings.Repeat("x", 25*1024))}, nil)
	require.NoError(t, err, "a secret holds 25 KB")
	_, err = client.SetSecret(ctx, "attrs", azsecrets.SetSecretParameters{Value: to.Ptr(strings.Repeat("x", 25*1024+1))}, nil)
	var respErr *azcore.ResponseError
	require.True(t, errors.As(err, &respErr), "want *azcore.ResponseError, got %T: %v", err, err)
	assert.Equal(t, http.StatusBadRequest, respErr.StatusCode)
	assert.Equal(t, "BadParameter", respErr.ErrorCode)
}

// TestKeyVault_SDK_KeyAttributesGateOperations expects a disabled key to
// serve no cryptographic operation, and a key outside its nbf/exp window to
// serve decrypt, unwrap and verify but refuse encrypt, wrap and sign.
func TestKeyVault_SDK_KeyAttributesGateOperations(t *testing.T) {
	t.Parallel()
	vault := "kv-sdk-key-attrs"
	createKVViaARM(t, "kv-sdk-key-attrs-rg", vault)
	client := kvKeysClient(t, vault)
	oaep := encryptionAlgPtr(azkeys.EncryptionAlgorithmRSAOAEP256)
	digest := sha256.Sum256([]byte("payload"))

	created, err := client.CreateKey(ctx, "gated", azkeys.CreateKeyParameters{Kty: keyTypePtr(azkeys.KeyTypeRSA)}, nil)
	require.NoError(t, err)
	version := created.Key.KID.Version()
	encrypted, err := client.Encrypt(ctx, "gated", version, azkeys.KeyOperationParameters{Algorithm: oaep, Value: []byte("secret")}, nil)
	require.NoError(t, err)
	wrapped, err := client.WrapKey(ctx, "gated", version, azkeys.KeyOperationParameters{Algorithm: oaep, Value: []byte("dek")}, nil)
	require.NoError(t, err)
	signed, err := client.Sign(ctx, "gated", version, azkeys.SignParameters{Algorithm: signatureAlgPtr(azkeys.SignatureAlgorithmRS256), Value: digest[:]}, nil)
	require.NoError(t, err)

	expired := time.Now().Add(-time.Minute)
	updated, err := client.UpdateKey(ctx, "gated", version, azkeys.UpdateKeyParameters{KeyAttributes: &azkeys.KeyAttributes{Expires: &expired}}, nil)
	require.NoError(t, err)
	assert.True(t, *updated.Attributes.Enabled, "an update that names only exp leaves the key enabled")

	_, err = client.Encrypt(ctx, "gated", version, azkeys.KeyOperationParameters{Algorithm: oaep, Value: []byte("more")}, nil)
	requireKVRefused(t, err, "KeyExpired", "expired key")
	_, err = client.WrapKey(ctx, "gated", version, azkeys.KeyOperationParameters{Algorithm: oaep, Value: []byte("dek")}, nil)
	requireKVRefused(t, err, "KeyExpired", "expired key")
	_, err = client.Sign(ctx, "gated", version, azkeys.SignParameters{Algorithm: signatureAlgPtr(azkeys.SignatureAlgorithmRS256), Value: digest[:]}, nil)
	requireKVRefused(t, err, "KeyExpired", "expired key")
	decrypted, err := client.Decrypt(ctx, "gated", version, azkeys.KeyOperationParameters{Algorithm: oaep, Value: encrypted.Result}, nil)
	require.NoError(t, err, "an expired key decrypts")
	assert.Equal(t, []byte("secret"), decrypted.Result)
	_, err = client.UnwrapKey(ctx, "gated", version, azkeys.KeyOperationParameters{Algorithm: oaep, Value: wrapped.Result}, nil)
	require.NoError(t, err, "an expired key unwraps")
	verified, err := client.Verify(ctx, "gated", version, azkeys.VerifyParameters{
		Algorithm: signatureAlgPtr(azkeys.SignatureAlgorithmRS256), Digest: digest[:], Signature: signed.Result,
	}, nil)
	require.NoError(t, err, "an expired key verifies")
	assert.True(t, *verified.Value)

	notYet := time.Now().Add(time.Hour)
	_, err = client.CreateKey(ctx, "future", azkeys.CreateKeyParameters{
		Kty: keyTypePtr(azkeys.KeyTypeRSA), KeyAttributes: &azkeys.KeyAttributes{NotBefore: &notYet},
	}, nil)
	require.NoError(t, err)
	_, err = client.Encrypt(ctx, "future", "", azkeys.KeyOperationParameters{Algorithm: oaep, Value: []byte("early")}, nil)
	requireKVRefused(t, err, "KeyNotYetValid", "not yet valid")

	_, err = client.UpdateKey(ctx, "gated", version, azkeys.UpdateKeyParameters{KeyAttributes: &azkeys.KeyAttributes{Enabled: to.Ptr(false)}}, nil)
	require.NoError(t, err)
	_, err = client.Decrypt(ctx, "gated", version, azkeys.KeyOperationParameters{Algorithm: oaep, Value: encrypted.Result}, nil)
	requireKVRefused(t, err, "KeyDisabled", "disabled key")
}
