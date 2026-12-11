package azure_sdk_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/keyvault/armkeyvault"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
)

// A create over a soft-deleted vault's name is refused in the default mode;
// `createMode: recover` brings the vault back as it stood when deleted, with
// the secrets it held.
func TestKeyVaultMgmt_CreateModeRecoverBringsBackADeletedVault(t *testing.T) {
	t.Parallel()
	rg, name := "kv-recover-rg", uniquename.Alnum("kvrecover")
	ensureKVResourceGroup(t, rg)
	vaults, err := armkeyvault.NewVaultsClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	create := func(mode *armkeyvault.CreateMode, tags map[string]*string) (armkeyvault.VaultsClientCreateOrUpdateResponse, error) {
		poller, err := vaults.BeginCreateOrUpdate(ctx, rg, name, armkeyvault.VaultCreateOrUpdateParameters{
			Location: ptrStr("eastus"),
			Tags:     tags,
			Properties: &armkeyvault.VaultProperties{
				TenantID:   ptrStr(simTenantID),
				SKU:        &armkeyvault.SKU{Family: ptr(armkeyvault.SKUFamilyA), Name: ptr(armkeyvault.SKUNameStandard)},
				CreateMode: mode,
				AccessPolicies: []*armkeyvault.AccessPolicyEntry{{
					TenantID: ptrStr(simTenantID),
					ObjectID: ptrStr(simCallerObjectID),
					Permissions: &armkeyvault.Permissions{
						Secrets: []*armkeyvault.SecretPermissions{ptr(armkeyvault.SecretPermissionsAll)},
					},
				}},
			},
		}, nil)
		if err != nil {
			return armkeyvault.VaultsClientCreateOrUpdateResponse{}, err
		}
		return poller.PollUntilDone(ctx, nil)
	}
	_, err = create(nil, map[string]*string{"team": ptrStr("ops")})
	require.NoError(t, err)

	secrets, err := azsecrets.NewClient(kvVaultURL(name), &clientCredential{}, &azsecrets.ClientOptions{
		ClientOptions:                        kvClientOptions(),
		DisableChallengeResourceVerification: true,
	})
	require.NoError(t, err)
	_, err = secrets.SetSecret(ctx, "kept", azsecrets.SetSecretParameters{Value: stringPtr("through the recovery")}, nil)
	require.NoError(t, err)

	_, err = vaults.Delete(ctx, rg, name, nil)
	require.NoError(t, err)
	deleted, err := vaults.GetDeleted(ctx, name, "eastus", nil)
	require.NoError(t, err)
	require.NotNil(t, deleted.Properties.Tags["team"])
	assert.Equal(t, "ops", *deleted.Properties.Tags["team"], "the deleted vault reports its tags")

	_, err = create(nil, nil)
	var refusal *azcore.ResponseError
	require.True(t, errors.As(err, &refusal), "a default create over a deleted vault's name is refused: %v", err)
	assert.Equal(t, http.StatusConflict, refusal.StatusCode)
	assert.Equal(t, "ConflictError", refusal.ErrorCode)

	recovered, err := create(ptr(armkeyvault.CreateModeRecover), map[string]*string{"team": ptrStr("someone-else")})
	require.NoError(t, err)
	require.NotNil(t, recovered.Tags["team"])
	assert.Equal(t, "ops", *recovered.Tags["team"], "a recovered vault comes back as it stood when deleted")
	t.Cleanup(func() { _, _ = vaults.Delete(ctx, rg, name, nil) })

	got, err := secrets.GetSecret(ctx, "kept", "", nil)
	require.NoError(t, err, "a recovered vault holds the secrets it had")
	assert.Equal(t, "through the recovery", *got.Value)

	_, err = vaults.GetDeleted(ctx, name, "eastus", nil)
	require.Error(t, err, "a recovered vault is no longer deleted")
	_, err = create(ptr(armkeyvault.CreateModeRecover), nil)
	require.Error(t, err, "recover with no deleted vault finds nothing to recover")
}
