package azure_sdk_test

import (
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A deleted storage account is listed as deleted, with the resource ID it had,
// until a new account takes its name; the new account starts empty.
func TestStorageARM_DeletedAccountIsListedUntilItsNameIsTaken(t *testing.T) {
	t.Parallel()
	const rg, account = "storagearm-deleted-rg", "storagearmdeleted"
	accounts := createStorageAccountForARM(t, rg, account)
	original, err := accounts.GetProperties(ctx, rg, account, nil)
	require.NoError(t, err)

	containers, err := armstorage.NewBlobContainersClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	_, err = containers.Create(ctx, rg, account, "kept", armstorage.BlobContainer{}, nil)
	require.NoError(t, err)
	queues, err := armstorage.NewQueueClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	_, err = queues.Create(ctx, rg, account, "kept", armstorage.Queue{}, nil)
	require.NoError(t, err)

	_, err = accounts.Delete(ctx, rg, account, nil)
	require.NoError(t, err)

	deleted, err := armstorage.NewDeletedAccountsClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	listed := func() []*armstorage.DeletedAccount {
		var out []*armstorage.DeletedAccount
		pager := deleted.NewListPager(nil)
		for pager.More() {
			page, err := pager.NextPage(ctx)
			require.NoError(t, err)
			for _, d := range page.Value {
				if d.Name != nil && *d.Name == account {
					out = append(out, d)
				}
			}
		}
		return out
	}
	found := listed()
	require.Len(t, found, 1, "the deleted account is listed")
	props := found[0].Properties
	require.NotNil(t, props)
	assert.Equal(t, *original.ID, *props.StorageAccountResourceID)
	assert.Equal(t, "eastus", *props.Location)
	assert.True(t, original.Properties.CreationTime.Equal(mustParseTime(t, *props.CreationTime)),
		"the deleted account keeps its creation time %v; got %s", *original.Properties.CreationTime, *props.CreationTime)
	assert.NotEmpty(t, *props.DeletionTime)
	assert.NotEmpty(t, *props.RestoreReference)

	got, err := deleted.Get(ctx, account, "eastus", nil)
	require.NoError(t, err)
	assert.Equal(t, *original.ID, *got.Properties.StorageAccountResourceID)
	_, err = deleted.Get(ctx, account, "westus", nil)
	require.Error(t, err, "the deleted account is found only in its own location")

	poller, err := accounts.BeginCreate(ctx, rg, account, armstorage.AccountCreateParameters{
		Kind:     to.Ptr(armstorage.KindStorageV2),
		SKU:      &armstorage.SKU{Name: to.Ptr(armstorage.SKUNameStandardLRS)},
		Location: to.Ptr("eastus"),
	}, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, listed(), "a new account with the name ends the deleted one's recovery")
	_, err = deleted.Get(ctx, account, "eastus", nil)
	require.Error(t, err)

	containerPage, err := containers.NewListPager(rg, account, nil).NextPage(ctx)
	require.NoError(t, err)
	assert.Empty(t, containerPage.Value, "the new account holds none of the deleted one's containers")
	queuePage, err := queues.NewListPager(rg, account, nil).NextPage(ctx)
	require.NoError(t, err)
	assert.Empty(t, queuePage.Value, "the new account holds none of the deleted one's queues")
	_, err = queueSDKService(t, account).NewQueueClient("kept").GetProperties(ctx, nil)
	require.Error(t, err, "the Queue service no longer serves the deleted account's queue")
}
