package azure_sdk_test

import (
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/lease"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A blob lease follows the Lease Blob outcome table: a breaking lease takes
// neither a renew nor a change, a broken lease keeps its ID so its holder can
// still release it, and a write naming that ID is told the lease was lost.
func TestStorageSDK_BlobLeaseBreaksAsTheOutcomeTableSays(t *testing.T) {
	t.Parallel()
	account, containerName, blobName := "sdkleasestates", "lease-states", "breaking.txt"
	client := newBlobTestClient(t, account)
	containerClient := newBlobTestContainer(t, client, containerName)
	_, err := client.UploadBuffer(ctx, containerName, blobName, []byte("payload"), nil)
	require.NoError(t, err)
	blobClient := containerClient.NewBlobClient(blobName)

	none, err := lease.NewBlobClient(blobClient, nil)
	require.NoError(t, err)
	_, err = none.ReleaseLease(ctx, nil)
	requireBlobErrorCode(t, err, "LeaseNotPresentWithLeaseOperation", "release a lease that does not exist")
	_, err = none.BreakLease(ctx, nil)
	requireBlobErrorCode(t, err, "LeaseNotPresentWithLeaseOperation", "break a lease that does not exist")

	holder, err := lease.NewBlobClient(blobClient, &lease.BlobClientOptions{LeaseID: to.Ptr("11111111-2222-3333-4444-555555555555")})
	require.NoError(t, err)
	_, err = holder.AcquireLease(ctx, -1, nil)
	require.NoError(t, err)
	_, err = holder.BreakLease(ctx, &lease.BlobBreakOptions{BreakPeriod: to.Ptr(int32(60))})
	require.NoError(t, err)
	_, err = holder.RenewLease(ctx, nil)
	requireBlobErrorCode(t, err, "LeaseIsBrokenAndCannotBeRenewed", "renew a breaking lease")
	_, err = holder.ChangeLease(ctx, "66666666-7777-8888-9999-000000000000", nil)
	requireBlobErrorCode(t, err, "LeaseIsBreakingAndCannotBeChanged", "change a breaking lease")

	_, err = holder.BreakLease(ctx, &lease.BlobBreakOptions{BreakPeriod: to.Ptr(int32(0))})
	require.NoError(t, err)
	props, err := blobClient.GetProperties(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, lease.StateTypeBroken, *props.LeaseState)
	_, err = blobClient.SetMetadata(ctx, map[string]*string{"k": to.Ptr("v")}, &blob.SetMetadataOptions{
		AccessConditions: &blob.AccessConditions{LeaseAccessConditions: &blob.LeaseAccessConditions{LeaseID: holder.LeaseID()}},
	})
	requireBlobErrorCode(t, err, "LeaseLost", "write naming a broken lease")
	_, err = holder.ChangeLease(ctx, "66666666-7777-8888-9999-000000000000", nil)
	requireBlobErrorCode(t, err, "LeaseNotPresentWithLeaseOperation", "change a broken lease")
	_, err = holder.ReleaseLease(ctx, nil)
	require.NoError(t, err, "the holder of a broken lease releases it")
	props, err = blobClient.GetProperties(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, lease.StateTypeAvailable, *props.LeaseState)
}
