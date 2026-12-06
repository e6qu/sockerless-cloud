package azure_sdk_test

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	fileshare "github.com/Azure/azure-sdk-for-go/sdk/storage/azfile/share"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
)

func armContainerNames(t *testing.T, client *armstorage.BlobContainersClient, rg, account string, opts *armstorage.BlobContainersClientListOptions) ([]*armstorage.ListContainerItem, int) {
	t.Helper()
	var items []*armstorage.ListContainerItem
	pages := 0
	pager := client.NewListPager(rg, account, opts)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		require.NoError(t, err)
		items = append(items, page.Value...)
		pages++
	}
	return items, pages
}

// A container is one resource on both planes: the data plane's creates,
// metadata and deletes show through the resource provider, the resource
// provider's updates show through the data plane, and the resource provider
// lists what the container delete-retention policy keeps.
func TestStorageARM_ContainersShareOneStateWithTheBlobDataPlane(t *testing.T) {
	t.Parallel()
	rg, account := "sdk-arm-deleted-containers-rg", uniquename.Alnum("sdkarmdelctr")
	createStorageAccountForARM(t, rg, account)
	blobServices, err := armstorage.NewBlobServicesClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	_, err = blobServices.SetServiceProperties(ctx, rg, account, armstorage.BlobServiceProperties{
		BlobServiceProperties: &armstorage.BlobServicePropertiesProperties{
			ContainerDeleteRetentionPolicy: &armstorage.DeleteRetentionPolicy{Enabled: to.Ptr(true), Days: to.Ptr(int32(5))},
		},
	}, nil)
	require.NoError(t, err)
	containers, err := armstorage.NewBlobContainersClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	data := newBlobTestClient(t, account)

	_, err = data.CreateContainer(ctx, "logs-kept", &azblob.CreateContainerOptions{Metadata: map[string]*string{"team": to.Ptr("ops")}})
	require.NoError(t, err)
	_, err = data.UploadBuffer(ctx, "logs-kept", "line.txt", []byte("kept"), nil)
	require.NoError(t, err)
	got, err := containers.Get(ctx, rg, account, "logs-kept", nil)
	require.NoError(t, err, "a container the data plane created is an ARM resource")
	assert.Equal(t, "ops", *got.ContainerProperties.Metadata["team"])
	assert.Equal(t, armstorage.PublicAccessNone, *got.ContainerProperties.PublicAccess)
	assert.Equal(t, armstorage.LeaseStateAvailable, *got.ContainerProperties.LeaseState)

	_, err = containers.Update(ctx, rg, account, "logs-kept", armstorage.BlobContainer{
		ContainerProperties: &armstorage.ContainerProperties{PublicAccess: to.Ptr(armstorage.PublicAccessBlob)},
	}, nil)
	require.NoError(t, err)
	props, err := data.ServiceClient().NewContainerClient("logs-kept").GetProperties(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, props.BlobPublicAccess, "an ARM update sets the data plane's access level")
	assert.Equal(t, container.PublicAccessTypeBlob, *props.BlobPublicAccess)

	leaseID := "0b6e8c4a-2f7d-4d8e-9a51-7c3d2e1f0a9b"
	_, err = containers.Lease(ctx, rg, account, "logs-kept", &armstorage.BlobContainersClientLeaseOptions{
		Parameters: &armstorage.LeaseContainerRequest{Action: to.Ptr(armstorage.LeaseContainerRequestActionAcquire), LeaseDuration: to.Ptr(int32(-1)), ProposedLeaseID: to.Ptr(leaseID)},
	})
	require.NoError(t, err)

	_, err = data.CreateContainer(ctx, "other", nil)
	require.NoError(t, err)
	_, err = containers.Delete(ctx, rg, account, "other", nil)
	require.NoError(t, err)

	live, _ := armContainerNames(t, containers, rg, account, nil)
	require.Len(t, live, 1, "a deleted container is not listed without $include=deleted")
	assert.Equal(t, "logs-kept", *live[0].Name)

	all, _ := armContainerNames(t, containers, rg, account, &armstorage.BlobContainersClientListOptions{Include: to.Ptr(armstorage.ListContainersIncludeDeleted)})
	require.Len(t, all, 2)
	var deleted *armstorage.ListContainerItem
	for _, item := range all {
		if *item.Name == "other" {
			deleted = item
		}
	}
	require.NotNil(t, deleted, "the soft-deleted container is listed under $include=deleted")
	require.NotNil(t, deleted.Properties.Deleted)
	assert.True(t, *deleted.Properties.Deleted)
	require.NotNil(t, deleted.Properties.Version)
	require.NotNil(t, deleted.Properties.DeletedTime)
	assert.WithinDuration(t, time.Now(), *deleted.Properties.DeletedTime, time.Minute)
	require.NotNil(t, deleted.Properties.RemainingRetentionDays)
	assert.Equal(t, int32(5), *deleted.Properties.RemainingRetentionDays)
	assert.True(t, strings.HasSuffix(*deleted.ID, "/blobServices/default/containers/other"), *deleted.ID)

	_, err = data.ServiceClient().RestoreContainer(ctx, "other", *deleted.Properties.Version, nil)
	require.NoError(t, err)
	_, err = containers.Get(ctx, rg, account, "other", nil)
	require.NoError(t, err, "a restored container is an ARM resource again")

	filtered, _ := armContainerNames(t, containers, rg, account, &armstorage.BlobContainersClientListOptions{Filter: to.Ptr("logs")})
	require.Len(t, filtered, 1, "$filter keeps the containers whose names start with it")
	assert.Equal(t, "logs-kept", *filtered[0].Name)
	assert.Equal(t, armstorage.LeaseStateLeased, *filtered[0].Properties.LeaseState, "the ARM list reads the data plane's lease")

	_, err = data.CreateContainer(ctx, "third", nil)
	require.NoError(t, err)
	paged, pages := armContainerNames(t, containers, rg, account, &armstorage.BlobContainersClientListOptions{Maxpagesize: to.Ptr("2")})
	assert.Len(t, paged, 3)
	assert.Equal(t, 2, pages, "$maxpagesize pages the list through nextLink")
}

// A share's ARM list carries its snapshots under $expand=snapshots and the
// shares the share delete-retention policy keeps under $expand=deleted, and
// FileShares_Restore brings a deleted share and its files back.
func TestStorageARM_ListsDeletedSharesAndSnapshotsAndRestores(t *testing.T) {
	t.Parallel()
	rg, account := "sdk-arm-deleted-shares-rg", uniquename.Alnum("sdkarmdelshr")
	createStorageAccountForARM(t, rg, account)
	fileServices, err := armstorage.NewFileServicesClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	_, err = fileServices.SetServiceProperties(ctx, rg, account, armstorage.FileServiceProperties{
		FileServiceProperties: &armstorage.FileServicePropertiesProperties{
			ShareDeleteRetentionPolicy: &armstorage.DeleteRetentionPolicy{Enabled: to.Ptr(true), Days: to.Ptr(int32(7))},
		},
	}, nil)
	require.NoError(t, err)
	shares, err := armstorage.NewFileSharesClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	service := filesSDKService(t, account)

	for _, name := range []string{"kept-share", "snapped-share"} {
		_, err = shares.Create(ctx, rg, account, name, armstorage.FileShare{
			FileShareProperties: &armstorage.FileShareProperties{ShareQuota: to.Ptr(int32(10))},
		}, nil)
		require.NoError(t, err)
	}
	snapshot, err := service.NewShareClient("snapped-share").CreateSnapshot(ctx, nil)
	require.NoError(t, err)
	armSnap, err := shares.Create(ctx, rg, account, "snapped-share", armstorage.FileShare{
		FileShareProperties: &armstorage.FileShareProperties{Metadata: map[string]*string{"taken": to.Ptr("through-arm")}},
	}, &armstorage.FileSharesClientCreateOptions{Expand: to.Ptr("snapshots")})
	require.NoError(t, err)
	require.NotNil(t, armSnap.FileShareProperties.SnapshotTime, "a create under $expand=snapshots takes a snapshot")
	armSnapID := armSnap.FileShareProperties.SnapshotTime.UTC().Format("2006-01-02T15:04:05.0000000Z")
	readBack, err := shares.Get(ctx, rg, account, "snapped-share", &armstorage.FileSharesClientGetOptions{XMSSnapshot: to.Ptr(armSnapID)})
	require.NoError(t, err)
	assert.Equal(t, "through-arm", *readBack.FileShareProperties.Metadata["taken"])

	payload := []byte("survives the share's deletion")
	fileClient := service.NewShareClient("kept-share").NewRootDirectoryClient().NewFileClient("kept.txt")
	_, err = fileClient.Create(ctx, int64(len(payload)), nil)
	require.NoError(t, err)
	require.NoError(t, fileClient.UploadBuffer(ctx, payload, nil))
	_, err = shares.Delete(ctx, rg, account, "kept-share", nil)
	require.NoError(t, err)

	list := func(expand string) []*armstorage.FileShareItem {
		var opts *armstorage.FileSharesClientListOptions
		if expand != "" {
			opts = &armstorage.FileSharesClientListOptions{Expand: to.Ptr(expand)}
		}
		var out []*armstorage.FileShareItem
		pager := shares.NewListPager(rg, account, opts)
		for pager.More() {
			page, err := pager.NextPage(ctx)
			require.NoError(t, err)
			out = append(out, page.Value...)
		}
		return out
	}

	live := list("")
	require.Len(t, live, 1)
	assert.Equal(t, "snapped-share", *live[0].Name)

	var deleted, snapped *armstorage.FileShareItem
	snapshots := 0
	for _, item := range list("deleted,snapshots") {
		switch {
		case item.Properties.Deleted != nil && *item.Properties.Deleted:
			deleted = item
		case item.Properties.SnapshotTime != nil:
			snapshots++
			if item.Properties.SnapshotTime.Format("2006-01-02T15:04:05.0000000Z") != armSnapID {
				snapped = item
			}
		}
	}
	assert.Equal(t, 2, snapshots, "$expand=snapshots lists the data plane's and the resource provider's snapshots")
	require.NotNil(t, snapped, "$expand=snapshots lists the share's snapshot")
	assert.Equal(t, "snapped-share", *snapped.Name)
	want, err := time.Parse(time.RFC3339Nano, *snapshot.Snapshot)
	require.NoError(t, err)
	assert.True(t, want.Equal(*snapped.Properties.SnapshotTime), "snapshotTime %v names the snapshot %v", *snapped.Properties.SnapshotTime, want)

	_, err = shares.Delete(ctx, rg, account, "snapped-share", &armstorage.FileSharesClientDeleteOptions{XMSSnapshot: to.Ptr(armSnapID)})
	require.NoError(t, err)
	_, err = shares.Get(ctx, rg, account, "snapped-share", &armstorage.FileSharesClientGetOptions{XMSSnapshot: to.Ptr(armSnapID)})
	require.Error(t, err, "a deleted snapshot is gone")
	_, err = shares.Get(ctx, rg, account, "snapped-share", nil)
	require.NoError(t, err, "deleting a snapshot through x-ms-snapshot keeps the share")

	require.NotNil(t, deleted, "$expand=deleted lists the soft-deleted share")
	assert.Equal(t, "kept-share", *deleted.Name)
	require.NotNil(t, deleted.Properties.Version)
	require.NotNil(t, deleted.Properties.DeletedTime)
	require.NotNil(t, deleted.Properties.RemainingRetentionDays)
	assert.Equal(t, int32(7), *deleted.Properties.RemainingRetentionDays)
	assert.Equal(t, int32(10), *deleted.Properties.ShareQuota)

	_, err = shares.Restore(ctx, rg, account, "kept-share", armstorage.DeletedShare{
		DeletedShareName: to.Ptr("kept-share"), DeletedShareVersion: deleted.Properties.Version,
	}, nil)
	require.NoError(t, err)
	_, err = shares.Restore(ctx, rg, account, "kept-share", armstorage.DeletedShare{
		DeletedShareName: to.Ptr("kept-share"), DeletedShareVersion: deleted.Properties.Version,
	}, nil)
	require.Error(t, err, "a restored share's deleted version is gone")

	download, err := fileClient.DownloadStream(ctx, nil)
	require.NoError(t, err)
	body, err := io.ReadAll(download.Body)
	require.NoError(t, err)
	require.NoError(t, download.Body.Close())
	assert.Equal(t, payload, body, "FileShares_Restore brings the share's files back")

	_, err = shares.Update(ctx, rg, account, "kept-share", armstorage.FileShare{
		FileShareProperties: &armstorage.FileShareProperties{ShareQuota: to.Ptr(int32(42))},
	}, nil)
	require.NoError(t, err)
	props, err := service.NewShareClient("kept-share").GetProperties(ctx, &fileshare.GetPropertiesOptions{})
	require.NoError(t, err)
	require.NotNil(t, props.Quota)
	assert.Equal(t, int32(42), *props.Quota, "an ARM update sets the data plane's quota")
}
