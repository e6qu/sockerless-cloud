package azure_sdk_test

import (
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setBlobVersioning sets an account's blob versioning, and its blob soft delete
// retention when days is positive, through the ARM blob service resource.
func setBlobVersioning(t *testing.T, account string, versioning bool, days int32) {
	t.Helper()
	accounts, err := armstorage.NewAccountsClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	group := blobTestAccountResourceGroup(t, accounts, account)
	require.NotEmpty(t, group)
	services, err := armstorage.NewBlobServicesClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	props := &armstorage.BlobServicePropertiesProperties{IsVersioningEnabled: to.Ptr(versioning)}
	if days > 0 {
		props.DeleteRetentionPolicy = &armstorage.DeleteRetentionPolicy{Enabled: to.Ptr(true), Days: to.Ptr(days)}
	}
	_, err = services.SetServiceProperties(ctx, group, account, armstorage.BlobServiceProperties{BlobServiceProperties: props}, nil)
	require.NoError(t, err)
}

func readBlob(t *testing.T, client *blob.Client) string {
	t.Helper()
	download, err := client.DownloadStream(ctx, nil)
	require.NoError(t, err)
	body, err := io.ReadAll(download.Body)
	require.NoError(t, err)
	require.NoError(t, download.Body.Close())
	return string(body)
}

// listBlobVersions lists a container's blobs with the given include set and
// returns each item's version ID, with "*" appended to the current version's.
func listBlobVersions(t *testing.T, containerClient *container.Client, include container.ListBlobsInclude) []string {
	t.Helper()
	var out []string
	pager := containerClient.NewListBlobsFlatPager(&container.ListBlobsFlatOptions{Include: include})
	for pager.More() {
		page, err := pager.NextPage(ctx)
		require.NoError(t, err)
		for _, item := range page.Segment.BlobItems {
			if item.Snapshot != nil && *item.Snapshot != "" {
				out = append(out, "snapshot")
				continue
			}
			id := ""
			if item.VersionID != nil {
				id = *item.VersionID
			}
			if item.IsCurrentVersion != nil && *item.IsCurrentVersion {
				id += "*"
			}
			if item.Deleted != nil && *item.Deleted {
				id += " deleted"
			}
			out = append(out, id)
		}
	}
	return out
}

// With versioning on, every write that replaces a blob's contents or metadata
// keeps what it replaced as a previous version, a delete leaves only previous
// versions, and copying a previous version over the blob promotes it.
func TestStorageSDK_BlobVersioningKeepsEveryWrite(t *testing.T) {
	t.Parallel()
	account, containerName, blobName := "sdkversionsacct", "versioned-container", "history.txt"
	client := newBlobTestClient(t, account)
	setBlobVersioning(t, account, true, 0)
	containerClient := newBlobTestContainer(t, client, containerName)
	blobClient := containerClient.NewBlobClient(blobName)

	first, err := client.UploadBuffer(ctx, containerName, blobName, []byte("v1"), nil)
	require.NoError(t, err)
	require.NotNil(t, first.VersionID, "Put Blob answers with the version it created")
	second, err := client.UploadBuffer(ctx, containerName, blobName, []byte("v2"), nil)
	require.NoError(t, err)
	require.NotNil(t, second.VersionID)
	assert.Greater(t, *second.VersionID, *first.VersionID, "a version ID is the time of the write")
	third, err := blobClient.SetMetadata(ctx, map[string]*string{"stage": to.Ptr("three")}, nil)
	require.NoError(t, err)
	require.NotNil(t, third.VersionID, "Set Blob Metadata creates a version")

	current, err := blobClient.GetProperties(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, third.VersionID, current.VersionID)
	require.NotNil(t, current.IsCurrentVersion)
	assert.True(t, *current.IsCurrentVersion)

	oldest, err := blobClient.WithVersionID(*first.VersionID)
	require.NoError(t, err)
	assert.Equal(t, "v1", readBlob(t, oldest), "a previous version keeps the bytes it held")
	oldProps, err := oldest.GetProperties(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, first.VersionID, oldProps.VersionID)
	assert.Nil(t, oldProps.IsCurrentVersion, "only the current version reports itself current")
	assert.Empty(t, oldProps.Metadata)

	// Set Blob HTTP Headers does not create a version.
	_, err = blobClient.SetHTTPHeaders(ctx, blob.HTTPHeaders{BlobContentType: to.Ptr("text/plain")}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{*first.VersionID, *second.VersionID, *third.VersionID + "*"},
		listBlobVersions(t, containerClient, container.ListBlobsInclude{Versions: true}))
	assert.Equal(t, []string{*third.VersionID + "*"},
		listBlobVersions(t, containerClient, container.ListBlobsInclude{}),
		"a listing that does not ask for versions shows the current version alone")

	// A snapshot of a versioned blob makes a new current version too.
	snapshot, err := blobClient.CreateSnapshot(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, snapshot.VersionID)
	assert.Greater(t, *snapshot.VersionID, *third.VersionID)
	assert.Equal(t, []string{*first.VersionID, *second.VersionID, *third.VersionID, *snapshot.VersionID + "*", "snapshot"},
		listBlobVersions(t, containerClient, container.ListBlobsInclude{Versions: true, Snapshots: true}))

	// Delete Blob turns the current version into a previous one.
	_, err = blobClient.Delete(ctx, &blob.DeleteOptions{DeleteSnapshots: to.Ptr(blob.DeleteSnapshotsOptionTypeInclude)})
	require.NoError(t, err)
	_, err = blobClient.GetProperties(ctx, nil)
	requireBlobStatus(t, err, http.StatusNotFound, "the deleted blob has no current version")
	assert.Empty(t, listBlobVersions(t, containerClient, container.ListBlobsInclude{}))
	assert.Equal(t, []string{*first.VersionID, *second.VersionID, *third.VersionID, *snapshot.VersionID},
		listBlobVersions(t, containerClient, container.ListBlobsInclude{Versions: true}))

	// Copying a previous version over the blob restores it as the current one.
	middle, err := blobClient.WithVersionID(*second.VersionID)
	require.NoError(t, err)
	promoted, err := blobClient.CopyFromURL(ctx, middle.URL(), nil)
	require.NoError(t, err)
	require.NotNil(t, promoted.VersionID)
	assert.Equal(t, "v2", readBlob(t, blobClient))

	// A previous version takes its own tier, and Delete Blob with its ID
	// removes it without touching the current version.
	_, err = middle.SetTier(ctx, blob.AccessTierCool, nil)
	require.NoError(t, err)
	middleProps, err := middle.GetProperties(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, string(blob.AccessTierCool), *middleProps.AccessTier)
	currentProps, err := blobClient.GetProperties(ctx, nil)
	require.NoError(t, err)
	assert.NotEqual(t, string(blob.AccessTierCool), *currentProps.AccessTier)
	_, err = oldest.Delete(ctx, nil)
	require.NoError(t, err)
	_, err = oldest.GetProperties(ctx, nil)
	requireBlobStatus(t, err, http.StatusNotFound, "the deleted version is gone")
	assert.Equal(t, "v2", readBlob(t, blobClient))

	// With versioning off, a write overwrites the current version without
	// keeping it and creates no version; the previous versions stay readable.
	setBlobVersioning(t, account, false, 0)
	unversioned, err := client.UploadBuffer(ctx, containerName, blobName, []byte("v3"), nil)
	require.NoError(t, err)
	assert.Nil(t, unversioned.VersionID)
	afterOff, err := blobClient.GetProperties(ctx, nil)
	require.NoError(t, err)
	assert.Nil(t, afterOff.VersionID, "a blob written with versioning off is not a version")
	assert.Equal(t, []string{*second.VersionID, *third.VersionID, *snapshot.VersionID, ""},
		listBlobVersions(t, containerClient, container.ListBlobsInclude{Versions: true}))
	assert.Equal(t, "v2", readBlob(t, middle))
}

// With soft delete on too, an overwrite keeps the prior state as a version
// rather than a soft-deleted snapshot, deleting the current version does not
// soft-delete it, and deleting a previous version soft-deletes it until
// Undelete Blob restores it, without making it current.
func TestStorageSDK_BlobVersioningWithSoftDelete(t *testing.T) {
	t.Parallel()
	account, containerName, blobName := "sdkversionsoftacct", "versioned-soft-container", "kept.txt"
	client := newBlobTestClient(t, account)
	setBlobVersioning(t, account, true, 3)
	containerClient := newBlobTestContainer(t, client, containerName)
	blobClient := containerClient.NewBlobClient(blobName)

	first, err := client.UploadBuffer(ctx, containerName, blobName, []byte("v1"), nil)
	require.NoError(t, err)
	second, err := client.UploadBuffer(ctx, containerName, blobName, []byte("v2"), nil)
	require.NoError(t, err)
	everything := container.ListBlobsInclude{Versions: true, Snapshots: true, Deleted: true}
	assert.Equal(t, []string{*first.VersionID, *second.VersionID + "*"}, listBlobVersions(t, containerClient, everything),
		"the overwrite made a version and no soft-deleted snapshot")

	_, err = blobClient.Delete(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{*first.VersionID, *second.VersionID}, listBlobVersions(t, containerClient, everything),
		"the deleted current version is a previous version, not a soft-deleted blob")

	oldest, err := blobClient.WithVersionID(*first.VersionID)
	require.NoError(t, err)
	_, err = oldest.Delete(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{*first.VersionID + " deleted", *second.VersionID}, listBlobVersions(t, containerClient, everything))
	_, err = oldest.GetProperties(ctx, nil)
	requireBlobStatus(t, err, http.StatusNotFound, "a soft-deleted version reads as absent")

	_, err = blobClient.Undelete(ctx, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{*first.VersionID, *second.VersionID}, listBlobVersions(t, containerClient, everything))
	assert.Equal(t, "v1", readBlob(t, oldest))
	_, err = blobClient.GetProperties(ctx, nil)
	requireBlobStatus(t, err, http.StatusNotFound, "Undelete Blob makes no version current")
}

// A version SAS signs the version it addresses, a snapshot SAS the snapshot,
// and deleting a version through a SAS takes the delete-version permission.
func TestStorageSDK_BlobVersionAndSnapshotSAS(t *testing.T) {
	t.Parallel()
	account, containerName, blobName := "sdkversionsasacct", "versioned-sas-container", "signed.txt"
	client := newBlobTestClient(t, account)
	setBlobVersioning(t, account, true, 0)
	containerClient := newBlobTestContainer(t, client, containerName)
	blobClient := containerClient.NewBlobClient(blobName)
	first, err := client.UploadBuffer(ctx, containerName, blobName, []byte("v1"), nil)
	require.NoError(t, err)
	snapshot, err := blobClient.CreateSnapshot(ctx, nil)
	require.NoError(t, err)
	_, err = client.UploadBuffer(ctx, containerName, blobName, []byte("v2"), nil)
	require.NoError(t, err)

	signed := func(target *blob.Client, permissions sas.BlobPermissions) *blob.Client {
		t.Helper()
		url, err := target.GetSASURL(permissions, time.Now().Add(time.Hour), nil)
		require.NoError(t, err)
		anonymous, err := blob.NewClientWithNoCredential(url, &blob.ClientOptions{ClientOptions: storageSDKOptions()})
		require.NoError(t, err)
		return anonymous
	}
	version, err := blobClient.WithVersionID(*first.VersionID)
	require.NoError(t, err)
	assert.Equal(t, "v1", readBlob(t, signed(version, sas.BlobPermissions{Read: true})))
	snapClient, err := blobClient.WithSnapshot(*snapshot.Snapshot)
	require.NoError(t, err)
	assert.Equal(t, "v1", readBlob(t, signed(snapClient, sas.BlobPermissions{Read: true})))

	_, err = signed(version, sas.BlobPermissions{Delete: true}).Delete(ctx, nil)
	requireBlobStatus(t, err, http.StatusForbidden, "delete a version without the delete-version permission")
	_, err = signed(version, sas.BlobPermissions{DeletePreviousVersion: true}).Delete(ctx, nil)
	require.NoError(t, err)
	_, err = version.GetProperties(ctx, nil)
	requireBlobStatus(t, err, http.StatusNotFound, "the version deleted through the SAS is gone")
}
