package azure_sdk_test

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azcertificates"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func patchKVViaARM(t *testing.T, rg, vault, body string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPatch,
		baseURL+"/subscriptions/"+subscriptionID+"/resourceGroups/"+rg+
			"/providers/Microsoft.KeyVault/vaults/"+vault+"?api-version=2024-04-01-preview",
		strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Authorization", simARMBearer)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, "ARM vault update must succeed")
}

// Every secret, key and certificate reports the recovery level and the
// recoverable days its vault holds now: its softDeleteRetentionInDays, and
// Purgeable only while purge protection is off.
func TestKeyVault_SDK_RecoveryAttributesFollowTheVault(t *testing.T) {
	t.Parallel()
	rg, vault := "kv-sdk-recovery-rg", "kv-sdk-recovery"
	createKVViaARMWith(t, rg, vault, map[string]any{"softDeleteRetentionInDays": 30})

	secrets, err := azsecrets.NewClient(kvVaultURL(vault), &clientCredential{},
		&azsecrets.ClientOptions{ClientOptions: kvClientOptions(), DisableChallengeResourceVerification: true})
	require.NoError(t, err)
	keys, err := azkeys.NewClient(kvVaultURL(vault), &clientCredential{},
		&azkeys.ClientOptions{ClientOptions: kvClientOptions(), DisableChallengeResourceVerification: true})
	require.NoError(t, err)
	certs, err := azcertificates.NewClient(kvVaultURL(vault), &clientCredential{},
		&azcertificates.ClientOptions{ClientOptions: kvClientOptions(), DisableChallengeResourceVerification: true})
	require.NoError(t, err)

	assertLevel := func(level *string, days *int32, wantLevel string, wantDays int32) {
		t.Helper()
		require.NotNil(t, level)
		assert.Equal(t, wantLevel, *level)
		require.NotNil(t, days)
		assert.Equal(t, wantDays, *days)
	}

	secret, err := secrets.SetSecret(ctx, "retained", azsecrets.SetSecretParameters{Value: stringPtr("v")}, nil)
	require.NoError(t, err)
	assertLevel(secret.Attributes.RecoveryLevel, secret.Attributes.RecoverableDays, "CustomizedRecoverable+Purgeable", 30)
	key, err := keys.CreateKey(ctx, "retained", azkeys.CreateKeyParameters{Kty: keyTypePtr(azkeys.KeyTypeRSA)}, nil)
	require.NoError(t, err)
	assertLevel(key.Attributes.RecoveryLevel, key.Attributes.RecoverableDays, "CustomizedRecoverable+Purgeable", 30)
	cert, err := certs.ImportCertificate(ctx, "retained", azcertificates.ImportCertificateParameters{
		Base64EncodedCertificate: stringPtr(base64.StdEncoding.EncodeToString(testCertificateDER(t, "retained.sockerless.local"))),
		CertificatePolicy:        selfSignedCertPolicy(),
	}, nil)
	require.NoError(t, err)
	assertLevel(cert.Attributes.RecoveryLevel, cert.Attributes.RecoverableDays, "CustomizedRecoverable+Purgeable", 30)

	patchKVViaARM(t, rg, vault, `{"properties":{"enablePurgeProtection":true}}`)

	got, err := secrets.GetSecret(ctx, "retained", "", nil)
	require.NoError(t, err)
	assertLevel(got.Attributes.RecoveryLevel, got.Attributes.RecoverableDays, "CustomizedRecoverable", 30)
	gotKey, err := keys.GetKey(ctx, "retained", "", nil)
	require.NoError(t, err)
	assertLevel(gotKey.Attributes.RecoveryLevel, gotKey.Attributes.RecoverableDays, "CustomizedRecoverable", 30)
	gotCert, err := certs.GetCertificate(ctx, "retained", "", nil)
	require.NoError(t, err)
	assertLevel(gotCert.Attributes.RecoveryLevel, gotCert.Attributes.RecoverableDays, "CustomizedRecoverable", 30)

	pager := secrets.NewListSecretPropertiesPager(nil)
	var listed bool
	for pager.More() {
		page, err := pager.NextPage(ctx)
		require.NoError(t, err)
		for _, item := range page.Value {
			if item.ID != nil && item.ID.Name() == "retained" {
				listed = true
				assertLevel(item.Attributes.RecoveryLevel, item.Attributes.RecoverableDays, "CustomizedRecoverable", 30)
			}
		}
	}
	require.True(t, listed, "ListSecretProperties must include the secret")

	_, err = secrets.DeleteSecret(ctx, "retained", nil)
	require.NoError(t, err)
	deleted, err := secrets.GetDeletedSecret(ctx, "retained", nil)
	require.NoError(t, err)
	assertLevel(deleted.Attributes.RecoveryLevel, deleted.Attributes.RecoverableDays, "CustomizedRecoverable", 30)
}
