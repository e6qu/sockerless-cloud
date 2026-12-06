package azure_sdk_test

import (
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/bloberror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An archived blob is offline: Download refuses it, Set Blob Tier starts a
// rehydration that Get Blob Properties reports with its priority, the
// priority can only rise, and a copy to an online tier starts as a pending
// copy of an archived blob.
func TestStorageSDK_ArchivedBlobRehydrates(t *testing.T) {
	t.Parallel()
	account, containerName := "sdkarchiveacct", "archive"
	client := newBlobTestClient(t, account)
	containerClient := newBlobTestContainer(t, client, containerName)
	_, err := client.UploadBuffer(ctx, containerName, "ledger.csv", []byte("2026,closed"), nil)
	require.NoError(t, err)
	ledger := containerClient.NewBlobClient("ledger.csv")

	_, err = ledger.SetTier(ctx, blob.AccessTierArchive, nil)
	require.NoError(t, err)
	_, err = ledger.DownloadStream(ctx, nil)
	require.Error(t, err)
	assert.True(t, bloberror.HasCode(err, bloberror.BlobArchived), "Get Blob of an archived blob: %v", err)
	_, err = ledger.SetMetadata(ctx, map[string]*string{"k": to.Ptr("v")}, nil)
	assert.True(t, bloberror.HasCode(err, bloberror.BlobArchived), "Set Blob Metadata of an archived blob: %v", err)

	_, err = ledger.SetTier(ctx, blob.AccessTierHot, &blob.SetTierOptions{RehydratePriority: to.Ptr(blob.RehydratePriorityStandard)})
	require.NoError(t, err)
	props, err := ledger.GetProperties(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, string(blob.AccessTierArchive), *props.AccessTier, "a rehydrating blob stays archived")
	assert.Equal(t, "rehydrate-pending-to-hot", *props.ArchiveStatus)
	assert.Equal(t, "Standard", *props.RehydratePriority)

	_, err = ledger.SetTier(ctx, blob.AccessTierCool, nil)
	assert.True(t, bloberror.HasCode(err, bloberror.BlobBeingRehydrated), "another tier during a rehydration: %v", err)
	_, err = ledger.SetTier(ctx, blob.AccessTierHot, &blob.SetTierOptions{RehydratePriority: to.Ptr(blob.RehydratePriorityHigh)})
	require.NoError(t, err)
	props, err = ledger.GetProperties(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, "High", *props.RehydratePriority)

	copied := containerClient.NewBlobClient("ledger-copy.csv")
	started, err := copied.StartCopyFromURL(ctx, ledger.URL(), &blob.StartCopyFromURLOptions{
		Tier: to.Ptr(blob.AccessTierCool), RehydratePriority: to.Ptr(blob.RehydratePriorityHigh)})
	require.NoError(t, err)
	assert.Equal(t, blob.CopyStatusTypePending, *started.CopyStatus)
	copyProps, err := copied.GetProperties(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, "rehydrate-pending-to-cool", *copyProps.ArchiveStatus)
	assert.Equal(t, blob.CopyStatusTypePending, *copyProps.CopyStatus)
}
