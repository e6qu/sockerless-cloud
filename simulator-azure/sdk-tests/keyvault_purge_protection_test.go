package azure_sdk_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/keyvault/armkeyvault"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
)

// A vault's soft-delete settings only ever tighten: purge protection and soft
// delete never turn off, the retention is fixed at creation, and a create that
// leaves soft delete out reads it back on.
func TestKeyVaultMgmt_SoftDeleteSettingsCannotRevert(t *testing.T) {
	t.Parallel()
	rg, name := "kv-irreversible-rg", uniquename.Alnum("kvirrev")
	ensureKVResourceGroup(t, rg)
	vaults, err := armkeyvault.NewVaultsClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	put := func(props armkeyvault.VaultProperties) (armkeyvault.VaultsClientCreateOrUpdateResponse, error) {
		props.TenantID = ptrStr(simTenantID)
		props.SKU = &armkeyvault.SKU{Family: ptr(armkeyvault.SKUFamilyA), Name: ptr(armkeyvault.SKUNameStandard)}
		props.AccessPolicies = []*armkeyvault.AccessPolicyEntry{}
		poller, err := vaults.BeginCreateOrUpdate(ctx, rg, name, armkeyvault.VaultCreateOrUpdateParameters{
			Location: ptrStr("eastus"), Properties: &props,
		}, nil)
		if err != nil {
			return armkeyvault.VaultsClientCreateOrUpdateResponse{}, err
		}
		return poller.PollUntilDone(ctx, nil)
	}

	_, err = put(armkeyvault.VaultProperties{EnableSoftDelete: ptr(false)})
	requireARMError(t, err, http.StatusBadRequest, "BadRequest", `The property "enableSoftDelete" must be set to true.`)
	_, err = put(armkeyvault.VaultProperties{EnablePurgeProtection: ptr(false)})
	requireARMError(t, err, http.StatusBadRequest, "BadRequest",
		`The property "enablePurgeProtection" cannot be set to false. Enabling the purge protection for a vault is an irreversible action.`)

	created, err := put(armkeyvault.VaultProperties{SoftDeleteRetentionInDays: ptr(int32(14))})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = vaults.Delete(ctx, rg, name, nil) })
	require.NotNil(t, created.Properties.EnableSoftDelete)
	assert.True(t, *created.Properties.EnableSoftDelete, "a create that leaves soft delete out turns it on")
	assert.EqualValues(t, 14, *created.Properties.SoftDeleteRetentionInDays)

	_, err = put(armkeyvault.VaultProperties{SoftDeleteRetentionInDays: ptr(int32(30))})
	requireARMError(t, err, http.StatusBadRequest, "BadRequest",
		`The property "softDeleteRetentionInDays" has been set already and it can't be modified.`)
	_, err = put(armkeyvault.VaultProperties{EnableSoftDelete: ptr(false)})
	requireARMError(t, err, http.StatusBadRequest, "BadRequest",
		`The property "enableSoftDelete" can be set to false only for creating new vault. Enabling the 'soft delete' functionality is an irreversible action.`)

	_, err = vaults.Update(ctx, rg, name, armkeyvault.VaultPatchParameters{
		Properties: &armkeyvault.VaultPatchProperties{EnablePurgeProtection: ptr(true)},
	}, nil)
	require.NoError(t, err)
	_, err = vaults.Update(ctx, rg, name, armkeyvault.VaultPatchParameters{
		Properties: &armkeyvault.VaultPatchProperties{EnablePurgeProtection: ptr(false)},
	}, nil)
	requireARMError(t, err, http.StatusBadRequest, "BadRequest",
		`The property "enablePurgeProtection" cannot be set to false. Enabling the purge protection for a vault is an irreversible action.`)

	kept, err := put(armkeyvault.VaultProperties{})
	require.NoError(t, err, "a PUT that names no soft-delete setting keeps the vault's")
	require.NotNil(t, kept.Properties.EnablePurgeProtection)
	assert.True(t, *kept.Properties.EnablePurgeProtection)
	assert.EqualValues(t, 14, *kept.Properties.SoftDeleteRetentionInDays)
}

// Nothing purges a purge-protected vault or the objects deleted from it: Key
// Vault refuses the purge of a deleted secret and of the deleted vault itself.
func TestKeyVaultMgmt_PurgeProtectionRefusesEveryPurge(t *testing.T) {
	t.Parallel()
	rg, name := "kv-purge-protect-rg", uniquename.Alnum("kvprotect")
	ensureKVResourceGroup(t, rg)
	vaults, err := armkeyvault.NewVaultsClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	poller, err := vaults.BeginCreateOrUpdate(ctx, rg, name, armkeyvault.VaultCreateOrUpdateParameters{
		Location: ptrStr("eastus"),
		Properties: &armkeyvault.VaultProperties{
			TenantID:              ptrStr(simTenantID),
			SKU:                   &armkeyvault.SKU{Family: ptr(armkeyvault.SKUFamilyA), Name: ptr(armkeyvault.SKUNameStandard)},
			EnablePurgeProtection: ptr(true),
			AccessPolicies: []*armkeyvault.AccessPolicyEntry{{
				TenantID: ptrStr(simTenantID),
				ObjectID: ptrStr(simCallerObjectID),
				Permissions: &armkeyvault.Permissions{
					Secrets: []*armkeyvault.SecretPermissions{ptr(armkeyvault.SecretPermissionsAll)},
				},
			}},
		},
	}, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	secrets, err := azsecrets.NewClient(kvVaultURL(name), &clientCredential{}, &azsecrets.ClientOptions{
		ClientOptions:                        kvClientOptions(),
		DisableChallengeResourceVerification: true,
	})
	require.NoError(t, err)
	_, err = secrets.SetSecret(ctx, "protected", azsecrets.SetSecretParameters{Value: stringPtr("v")}, nil)
	require.NoError(t, err)
	_, err = secrets.DeleteSecret(ctx, "protected", nil)
	require.NoError(t, err)
	_, err = secrets.PurgeDeletedSecret(ctx, "protected", nil)
	requireARMError(t, err, http.StatusForbidden, "Forbidden",
		"Operation \"purge\" is not allowed because purge protection is enabled for this vault. Key Vault service will automatically purge it after the retention period has passed.\r\nVault: "+name+";location=eastus")
	_, err = secrets.GetDeletedSecret(ctx, "protected", nil)
	require.NoError(t, err, "the refused purge leaves the deleted secret recoverable")

	_, err = vaults.Delete(ctx, rg, name, nil)
	require.NoError(t, err)
	_, err = vaults.BeginPurgeDeleted(ctx, name, "eastus", nil)
	requireARMError(t, err, http.StatusBadRequest, "MethodNotAllowed", "Operation 'DeletedVaultPurge' is not allowed.")
	_, err = vaults.GetDeleted(ctx, name, "eastus", nil)
	require.NoError(t, err, "the refused purge leaves the deleted vault in place")
}

// requireARMError asserts the service refused with this status, code and
// message, which is what a caller reads off a Key Vault refusal.
func requireARMError(t *testing.T, err error, status int, code, message string) {
	t.Helper()
	var refusal *azcore.ResponseError
	require.True(t, errors.As(err, &refusal), "want *azcore.ResponseError, got %T: %v", err, err)
	assert.Equal(t, status, refusal.StatusCode)
	assert.Equal(t, code, refusal.ErrorCode)
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, runtime.UnmarshalAsJSON(refusal.RawResponse, &body))
	assert.Equal(t, message, body.Error.Message)
}
