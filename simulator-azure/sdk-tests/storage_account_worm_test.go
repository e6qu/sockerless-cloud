package azure_sdk_test

import (
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An account created with version-level immutability and a default policy
// turns blob versioning on, gives its containers version-level support, and
// stamps each upload with the default; an update can disable the default but
// not the support.
func TestStorageSDK_AccountVersionLevelImmutability(t *testing.T) {
	t.Parallel()
	group, account, containerName := "sdk-account-worm-rg", "sdkaccountworm", "ledger"
	ensureStorageARMResourceGroup(t, group)
	accounts, err := armstorage.NewAccountsClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	poller, err := accounts.BeginCreate(ctx, group, account, armstorage.AccountCreateParameters{
		Kind:     to.Ptr(armstorage.KindStorageV2),
		SKU:      &armstorage.SKU{Name: to.Ptr(armstorage.SKUNameStandardLRS)},
		Location: to.Ptr("eastus"),
		Properties: &armstorage.AccountPropertiesCreateParameters{
			ImmutableStorageWithVersioning: &armstorage.ImmutableStorageAccount{
				Enabled: to.Ptr(true),
				ImmutabilityPolicy: &armstorage.AccountImmutabilityPolicyProperties{
					ImmutabilityPeriodSinceCreationInDays: to.Ptr[int32](2),
					State:                                 to.Ptr(armstorage.AccountImmutabilityPolicyStateUnlocked),
					AllowProtectedAppendWrites:            to.Ptr(false),
				},
			},
		},
	}, nil)
	require.NoError(t, err)
	created, err := poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	vlw := created.Properties.ImmutableStorageWithVersioning
	require.NotNil(t, vlw)
	assert.True(t, *vlw.Enabled)
	assert.EqualValues(t, 2, *vlw.ImmutabilityPolicy.ImmutabilityPeriodSinceCreationInDays)

	services, err := armstorage.NewBlobServicesClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	service, err := services.GetServiceProperties(ctx, group, account, nil)
	require.NoError(t, err)
	require.NotNil(t, service.BlobServiceProperties.BlobServiceProperties.IsVersioningEnabled)
	assert.True(t, *service.BlobServiceProperties.BlobServiceProperties.IsVersioningEnabled)

	client := newBlobTestClient(t, account)
	containerClient := newBlobTestContainer(t, client, containerName)
	containerProps, err := containerClient.GetProperties(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, containerProps.IsImmutableStorageWithVersioningEnabled)
	assert.True(t, *containerProps.IsImmutableStorageWithVersioningEnabled)

	written := time.Now()
	_, err = client.UploadBuffer(ctx, containerName, "2026.csv", []byte("closed"), nil)
	require.NoError(t, err)
	props, err := containerClient.NewBlobClient("2026.csv").GetProperties(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, props.ImmutabilityPolicyExpiresOn, "the upload inherited the account's default policy")
	assert.WithinDuration(t, written.AddDate(0, 0, 2), *props.ImmutabilityPolicyExpiresOn, time.Minute)
	_, err = containerClient.NewBlobClient("2026.csv").Delete(ctx, nil)
	requireBlobErrorCode(t, err, "BlobImmutableDueToPolicy", "delete a version under the account's default policy")

	updated, err := accounts.Update(ctx, group, account, armstorage.AccountUpdateParameters{
		Properties: &armstorage.AccountPropertiesUpdateParameters{
			ImmutableStorageWithVersioning: &armstorage.ImmutableStorageAccount{
				Enabled: to.Ptr(true),
				ImmutabilityPolicy: &armstorage.AccountImmutabilityPolicyProperties{
					ImmutabilityPeriodSinceCreationInDays: to.Ptr[int32](2),
					State:                                 to.Ptr(armstorage.AccountImmutabilityPolicyStateDisabled),
				},
			},
		},
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, armstorage.AccountImmutabilityPolicyStateDisabled,
		*updated.Properties.ImmutableStorageWithVersioning.ImmutabilityPolicy.State)
	_, err = client.UploadBuffer(ctx, containerName, "2027.csv", []byte("open"), nil)
	require.NoError(t, err)
	props, err = containerClient.NewBlobClient("2027.csv").GetProperties(ctx, nil)
	require.NoError(t, err)
	assert.Nil(t, props.ImmutabilityPolicyExpiresOn, "a disabled default policy stamps nothing")
}
