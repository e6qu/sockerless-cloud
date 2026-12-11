package azure_sdk_test

import (
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azfile/lease"
	fileservice "github.com/Azure/azure-sdk-for-go/sdk/storage/azfile/service"
	fileshare "github.com/Azure/azure-sdk-for-go/sdk/storage/azfile/share"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A share lease moves through the states the Lease Share outcome table lays
// out: a break with a period leaves it breaking, a second break can only
// shorten it, and a broken lease no longer locks the share or accepts a renew.
func TestFilesSDK_ShareLeaseBreaksAsTheOutcomeTableSays(t *testing.T) {
	t.Parallel()
	const account, share = "sdkfileleasestates", "sdk-lease-states"
	serviceClient := filesSDKService(t, account)
	_, err := serviceClient.CreateShare(ctx, share, nil)
	require.NoError(t, err)
	shareClient := serviceClient.NewShareClient(share)

	holder, err := lease.NewShareClient(shareClient, nil)
	require.NoError(t, err)
	_, err = holder.Acquire(ctx, -1, nil)
	require.NoError(t, err)
	props, err := shareClient.GetProperties(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, lease.StateTypeLeased, *props.LeaseState)
	assert.Equal(t, lease.DurationTypeInfinite, *props.LeaseDuration)

	broken, err := holder.Break(ctx, &lease.ShareBreakOptions{BreakPeriod: to.Ptr(int32(60))})
	require.NoError(t, err)
	require.EqualValues(t, 60, *broken.LeaseTime, "an infinite lease breaks after the period asked for")
	props, err = shareClient.GetProperties(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, lease.StateTypeBreaking, *props.LeaseState)
	assert.Equal(t, lease.StatusTypeLocked, *props.LeaseStatus)

	rival, err := lease.NewShareClient(shareClient, nil)
	require.NoError(t, err)
	_, err = rival.Acquire(ctx, -1, nil)
	requireBlobErrorCode(t, err, "LeaseIsBreakingAndCannotBeAcquired", "acquire a breaking lease")
	_, err = holder.Change(ctx, "11111111-2222-3333-4444-555555555555", nil)
	requireBlobErrorCode(t, err, "LeaseIsBreakingAndCannotBeChanged", "change a breaking lease")

	broken, err = holder.Break(ctx, &lease.ShareBreakOptions{BreakPeriod: to.Ptr(int32(0))})
	require.NoError(t, err)
	require.EqualValues(t, 0, *broken.LeaseTime)
	props, err = shareClient.GetProperties(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, lease.StateTypeBroken, *props.LeaseState)
	assert.Equal(t, lease.StatusTypeUnlocked, *props.LeaseStatus)
	assert.Nil(t, props.LeaseDuration, "a share that is not locked reports no lease duration")

	_, err = holder.Renew(ctx, nil)
	requireBlobErrorCode(t, err, "LeaseIsBrokenAndCannotBeRenewed", "renew a broken lease")
	_, err = shareClient.SetMetadata(ctx, &fileshare.SetMetadataOptions{Metadata: map[string]*string{"stage": to.Ptr("broken")}})
	require.NoError(t, err, "a broken lease no longer locks the share")
	_, err = shareClient.SetMetadata(ctx, &fileshare.SetMetadataOptions{
		Metadata:              map[string]*string{"stage": to.Ptr("stale")},
		LeaseAccessConditions: &fileshare.LeaseAccessConditions{LeaseID: holder.LeaseID()},
	})
	requireBlobErrorCode(t, err, "LeaseLostWithFileShareOperation", "write under a broken lease's ID")

	_, err = rival.Acquire(ctx, -1, nil)
	require.NoError(t, err, "a broken lease gives way to a new acquisition")
	_, err = holder.Release(ctx, nil)
	requireBlobErrorCode(t, err, "LeaseIdMismatchWithFileShareLeaseOperation", "release another holder's lease")
	_, err = rival.Release(ctx, nil)
	require.NoError(t, err)
	_, err = rival.Release(ctx, nil)
	requireBlobErrorCode(t, err, "LeaseNotPresentWithFileShareLeaseOperation", "release a released lease")
}

// Delete Share refuses a share that has snapshots unless x-ms-delete-snapshots
// says to take them, and `include` refuses while a snapshot holds a lease.
func TestFilesSDK_DeleteShareHonoursItsSnapshotsAndTheirLeases(t *testing.T) {
	t.Parallel()
	const account, share = "sdkfilesnapdelete", "sdk-snapshot-delete"
	serviceClient := filesSDKService(t, account)
	_, err := serviceClient.CreateShare(ctx, share, nil)
	require.NoError(t, err)
	shareClient := serviceClient.NewShareClient(share)
	snap, err := shareClient.CreateSnapshot(ctx, nil)
	require.NoError(t, err)
	snapshotClient, err := shareClient.WithSnapshot(*snap.Snapshot)
	require.NoError(t, err)

	snapshotLease, err := lease.NewShareClient(snapshotClient, nil)
	require.NoError(t, err)
	_, err = snapshotLease.Acquire(ctx, -1, nil)
	require.NoError(t, err)
	snapProps, err := snapshotClient.GetProperties(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, lease.StateTypeLeased, *snapProps.LeaseState, "the snapshot holds its own lease")
	baseProps, err := shareClient.GetProperties(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, lease.StateTypeAvailable, *baseProps.LeaseState, "a snapshot's lease leaves the share unleased")

	pager := serviceClient.NewListSharesPager(&fileservice.ListSharesOptions{
		Include: fileservice.ListSharesInclude{Snapshots: true},
		Prefix:  to.Ptr(share),
	})
	var listedSnapshotLease string
	for pager.More() {
		page, err := pager.NextPage(ctx)
		require.NoError(t, err)
		for _, item := range page.Shares {
			if item.Snapshot != nil && *item.Snapshot == *snap.Snapshot {
				listedSnapshotLease = string(*item.Properties.LeaseState)
			}
		}
	}
	assert.Equal(t, "leased", listedSnapshotLease, "List Shares reports the snapshot's lease")

	_, err = shareClient.Delete(ctx, nil)
	requireBlobErrorCode(t, err, "ShareHasSnapshots", "delete a share that has snapshots")
	_, err = shareClient.Delete(ctx, &fileshare.DeleteOptions{DeleteSnapshots: to.Ptr(fileshare.DeleteSnapshotsOptionTypeInclude)})
	requireBlobErrorCode(t, err, "DeleteShareWhenSnapshotLeased", "delete a share whose snapshot is leased")
	_, err = snapshotClient.Delete(ctx, nil)
	requireBlobErrorCode(t, err, "LeaseIdMissingWithFileShareOperation", "delete a leased snapshot without its lease ID")

	_, err = shareClient.Delete(ctx, &fileshare.DeleteOptions{DeleteSnapshots: to.Ptr(fileshare.DeleteSnapshotsOptionTypeIncludeLeased)})
	require.NoError(t, err, "include-leased takes leased snapshots with the share")
	_, err = shareClient.GetProperties(ctx, nil)
	requireBlobErrorCode(t, err, "ShareNotFound", "read a deleted share")
}

// FileShares_Lease leases the share the Files data plane serves, so the data
// plane enforces a lease taken through the resource provider and both report
// it; FileShares_Delete takes snapshots by its `$include` option.
func TestStorageARM_ShareLeaseIsTheDataPlaneLease(t *testing.T) {
	t.Parallel()
	const rg, account, share = "sdk-arm-share-lease-rg", "sdkarmsharelease", "arm-leased-share"
	createStorageAccountForARM(t, rg, account)
	shares, err := armstorage.NewFileSharesClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	_, err = shares.Create(ctx, rg, account, share, armstorage.FileShare{
		FileShareProperties: &armstorage.FileShareProperties{ShareQuota: to.Ptr(int32(5))},
	}, nil)
	require.NoError(t, err)

	acquired, err := shares.Lease(ctx, rg, account, share, &armstorage.FileSharesClientLeaseOptions{
		Parameters: &armstorage.LeaseShareRequest{
			Action:        to.Ptr(armstorage.LeaseShareActionAcquire),
			LeaseDuration: to.Ptr(int32(-1)),
		},
	})
	require.NoError(t, err)
	require.NotNil(t, acquired.LeaseID)

	got, err := shares.Get(ctx, rg, account, share, nil)
	require.NoError(t, err)
	assert.Equal(t, armstorage.LeaseStateLeased, *got.FileShareProperties.LeaseState)
	assert.Equal(t, armstorage.LeaseStatusLocked, *got.FileShareProperties.LeaseStatus)
	assert.Equal(t, armstorage.LeaseDurationInfinite, *got.FileShareProperties.LeaseDuration)

	shareClient := filesSDKService(t, account).NewShareClient(share)
	_, err = shareClient.SetMetadata(ctx, &fileshare.SetMetadataOptions{Metadata: map[string]*string{"k": to.Ptr("v")}})
	requireBlobErrorCode(t, err, "LeaseIdMissingWithFileShareOperation", "write the share the resource provider leased")
	_, err = shareClient.SetMetadata(ctx, &fileshare.SetMetadataOptions{
		Metadata:              map[string]*string{"k": to.Ptr("v")},
		LeaseAccessConditions: &fileshare.LeaseAccessConditions{LeaseID: acquired.LeaseID},
	})
	require.NoError(t, err, "the resource provider's lease ID admits the write")

	_, err = shares.Delete(ctx, rg, account, share, nil)
	requireBlobErrorCode(t, err, "LeaseIdMissingWithFileShareOperation", "delete a leased share through the resource provider")

	brokenLease, err := shares.Lease(ctx, rg, account, share, &armstorage.FileSharesClientLeaseOptions{
		Parameters: &armstorage.LeaseShareRequest{Action: to.Ptr(armstorage.LeaseShareActionBreak), BreakPeriod: to.Ptr(int32(0))},
	})
	require.NoError(t, err)
	require.NotNil(t, brokenLease.LeaseTimeSeconds)
	assert.Equal(t, "0", *brokenLease.LeaseTimeSeconds)
	got, err = shares.Get(ctx, rg, account, share, nil)
	require.NoError(t, err)
	assert.Equal(t, armstorage.LeaseStateBroken, *got.FileShareProperties.LeaseState)
	assert.Equal(t, armstorage.LeaseStatusUnlocked, *got.FileShareProperties.LeaseStatus)

	snapshot, err := shares.Create(ctx, rg, account, share, armstorage.FileShare{}, &armstorage.FileSharesClientCreateOptions{Expand: to.Ptr("snapshots")})
	require.NoError(t, err)
	snapshotID := snapshot.FileShareProperties.SnapshotTime.UTC().Format("2006-01-02T15:04:05.0000000Z")
	_, err = shares.Lease(ctx, rg, account, share, &armstorage.FileSharesClientLeaseOptions{
		XMSSnapshot: &snapshotID,
		Parameters: &armstorage.LeaseShareRequest{
			Action:        to.Ptr(armstorage.LeaseShareActionAcquire),
			LeaseDuration: to.Ptr(int32(-1)),
		},
	})
	require.NoError(t, err)
	snapProps, err := shareClient.GetProperties(ctx, &fileshare.GetPropertiesOptions{ShareSnapshot: &snapshotID})
	require.NoError(t, err)
	assert.Equal(t, lease.StateTypeLeased, *snapProps.LeaseState, "the resource provider leased the snapshot the data plane serves")

	_, err = shares.Delete(ctx, rg, account, share, &armstorage.FileSharesClientDeleteOptions{Include: to.Ptr("none")})
	requireBlobErrorCode(t, err, "ShareHasSnapshots", "delete with $include=none while the share has snapshots")
	_, err = shares.Delete(ctx, rg, account, share, nil)
	requireBlobErrorCode(t, err, "DeleteShareWhenSnapshotLeased", "delete with the default $include while a snapshot is leased")
	_, err = shares.Delete(ctx, rg, account, share, &armstorage.FileSharesClientDeleteOptions{Include: to.Ptr("leased-snapshots")})
	require.NoError(t, err)
	_, err = shares.Get(ctx, rg, account, share, nil)
	require.Error(t, err, "the share is gone")
}
