package azure_sdk_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/blockblob"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// blobContainersFor returns the resource-provider client and resource group
// of a data-plane test account.
func blobContainersFor(t *testing.T, account string) (*armstorage.BlobContainersClient, string) {
	t.Helper()
	accounts, err := armstorage.NewAccountsClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	group := blobTestAccountResourceGroup(t, accounts, account)
	require.NotEmpty(t, group)
	containers, err := armstorage.NewBlobContainersClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	return containers, group
}

func setDefaultImmutabilityPolicy(t *testing.T, containers *armstorage.BlobContainersClient, group, account, name string, days int32) {
	t.Helper()
	_, err := containers.CreateOrUpdateImmutabilityPolicy(ctx, group, account, name,
		&armstorage.BlobContainersClientCreateOrUpdateImmutabilityPolicyOptions{
			Parameters: &armstorage.ImmutabilityPolicy{Properties: &armstorage.ImmutabilityPolicyProperty{
				ImmutabilityPeriodSinceCreationInDays: to.Ptr(days),
			}},
		})
	require.NoError(t, err)
}

// A container created with version-level immutability support stamps every
// version a write creates with its default policy. An overwrite still
// succeeds and keeps the protected state as a previous version, which keeps
// its policy; a delete or a metadata write of a protected version is refused,
// and so is a delete of a version under legal hold.
func TestStorageSDK_VersionLevelImmutability(t *testing.T) {
	t.Parallel()
	account, containerName := "sdkvlwacct", "vlw-container"
	client := newBlobTestClient(t, account)
	setBlobVersioning(t, account, true, 0)
	containers, group := blobContainersFor(t, account)
	created, err := containers.Create(ctx, group, account, containerName, armstorage.BlobContainer{
		ContainerProperties: &armstorage.ContainerProperties{
			ImmutableStorageWithVersioning: &armstorage.ImmutableStorageWithVersioning{Enabled: to.Ptr(true)},
		},
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, created.ContainerProperties.ImmutableStorageWithVersioning)
	assert.True(t, *created.ContainerProperties.ImmutableStorageWithVersioning.Enabled)
	require.NotNil(t, created.ContainerProperties.ImmutableStorageWithVersioning.TimeStamp)
	setDefaultImmutabilityPolicy(t, containers, group, account, containerName, 1)
	containerClient := client.ServiceClient().NewContainerClient(containerName)
	containerProps, err := containerClient.GetProperties(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, containerProps.IsImmutableStorageWithVersioningEnabled)
	assert.True(t, *containerProps.IsImmutableStorageWithVersioningEnabled)
	require.NotNil(t, containerProps.HasImmutabilityPolicy)
	assert.True(t, *containerProps.HasImmutabilityPolicy)

	_, err = client.UploadBuffer(ctx, containerName, "ledger.txt", []byte("first"), nil)
	require.NoError(t, err)
	ledger := containerClient.NewBlobClient("ledger.txt")
	props, err := ledger.GetProperties(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, props.ImmutabilityPolicyExpiresOn, "the new version inherits the container's default policy")
	assert.WithinDuration(t, time.Now().Add(24*time.Hour), *props.ImmutabilityPolicyExpiresOn, time.Hour)
	require.NotNil(t, props.ImmutabilityPolicyMode)
	assert.Equal(t, blob.ImmutabilityPolicyModeUnlocked, *props.ImmutabilityPolicyMode)
	firstVersion := *props.VersionID

	_, err = client.UploadBuffer(ctx, containerName, "ledger.txt", []byte("second"), nil)
	require.NoError(t, err, "an overwrite makes a new version rather than changing the protected one")
	versions := listBlobVersions(t, containerClient, container.ListBlobsInclude{Versions: true})
	require.Len(t, versions, 2)
	previous, err := ledger.WithVersionID(firstVersion)
	require.NoError(t, err)
	assert.Equal(t, "first", readBlob(t, previous))
	prevProps, err := previous.GetProperties(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, prevProps.ImmutabilityPolicyExpiresOn, "the previous version keeps its policy")

	_, err = previous.Delete(ctx, nil)
	requireBlobErrorCode(t, err, "BlobImmutableDueToPolicy", "delete a previous version under its policy")
	_, err = ledger.Delete(ctx, nil)
	requireBlobErrorCode(t, err, "BlobImmutableDueToPolicy", "delete the current version under its policy")
	_, err = ledger.SetMetadata(ctx, map[string]*string{"k": to.Ptr("v")}, nil)
	requireBlobErrorCode(t, err, "BlobImmutableDueToPolicy", "write the metadata of a protected version")

	_, err = previous.DeleteImmutabilityPolicy(ctx, nil)
	require.NoError(t, err, "an unlocked policy on a previous version can be deleted")
	_, err = previous.SetLegalHold(ctx, true, nil)
	require.NoError(t, err)
	_, err = previous.Delete(ctx, nil)
	requireBlobErrorCode(t, err, "BlobImmutableDueToPolicy", "delete a previous version under legal hold")
	_, err = previous.SetLegalHold(ctx, false, nil)
	require.NoError(t, err)
	_, err = previous.Delete(ctx, nil)
	require.NoError(t, err, "a version without policy or hold deletes")

	until := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	_, err = containerClient.NewBlockBlobClient("custom.txt").Upload(ctx, readerOf([]byte("held")), &blockblob.UploadOptions{
		ImmutabilityPolicyExpiryTime: &until,
		ImmutabilityPolicyMode:       to.Ptr(blob.ImmutabilityPolicySettingLocked),
		LegalHold:                    to.Ptr(true),
	})
	require.NoError(t, err)
	custom, err := containerClient.NewBlobClient("custom.txt").GetProperties(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, custom.ImmutabilityPolicyExpiresOn, "an upload's own policy overrides the default")
	assert.True(t, until.Equal(*custom.ImmutabilityPolicyExpiresOn))
	assert.Equal(t, blob.ImmutabilityPolicyModeLocked, *custom.ImmutabilityPolicyMode)
	require.NotNil(t, custom.LegalHold)
	assert.True(t, *custom.LegalHold)
	_, err = containerClient.NewBlobClient("custom.txt").DeleteImmutabilityPolicy(ctx, nil)
	requireBlobErrorCode(t, err, "BlobImmutableDueToPolicy", "delete a locked policy")
}

// A container under a container-level WORM policy protects each blob for the
// policy's interval since the blob's creation: a new blob can be written, but
// not overwritten, deleted or given new metadata.
func TestStorageSDK_ContainerLevelImmutability(t *testing.T) {
	t.Parallel()
	account, containerName := "sdkclwacct", "clw-container"
	client := newBlobTestClient(t, account)
	containers, group := blobContainersFor(t, account)
	_, err := containers.Create(ctx, group, account, containerName, armstorage.BlobContainer{
		ContainerProperties: &armstorage.ContainerProperties{},
	}, nil)
	require.NoError(t, err)
	setDefaultImmutabilityPolicy(t, containers, group, account, containerName, 1)
	containerClient := client.ServiceClient().NewContainerClient(containerName)
	containerProps, err := containerClient.GetProperties(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, containerProps.HasImmutabilityPolicy)
	assert.True(t, *containerProps.HasImmutabilityPolicy)
	assert.Nil(t, containerProps.IsImmutableStorageWithVersioningEnabled)

	_, err = client.UploadBuffer(ctx, containerName, "record.txt", []byte("kept"), nil)
	require.NoError(t, err, "the policy lets a new blob be written")
	record := containerClient.NewBlobClient("record.txt")
	_, err = client.UploadBuffer(ctx, containerName, "record.txt", []byte("replaced"), nil)
	requireBlobErrorCode(t, err, "BlobImmutableDueToPolicy", "overwrite a blob under a container-level policy")
	_, err = record.Delete(ctx, nil)
	requireBlobErrorCode(t, err, "BlobImmutableDueToPolicy", "delete a blob under a container-level policy")
	_, err = record.SetMetadata(ctx, map[string]*string{"k": to.Ptr("v")}, nil)
	requireBlobErrorCode(t, err, "BlobImmutableDueToPolicy", "write the metadata of a blob under a container-level policy")
	assert.Equal(t, "kept", readBlob(t, record))
}

// The object-level WORM migration refuses a container without a
// container-level policy, and otherwise turns the policy into the container's
// default version-level policy, stamping the blobs it already holds.
func TestStorageSDK_ObjectLevelWormMigration(t *testing.T) {
	t.Parallel()
	account, containerName := "sdkwormmigrate", "legacy-worm"
	client := newBlobTestClient(t, account)
	setBlobVersioning(t, account, true, 0)
	containers, group := blobContainersFor(t, account)
	_, err := containers.Create(ctx, group, account, containerName, armstorage.BlobContainer{
		ContainerProperties: &armstorage.ContainerProperties{},
	}, nil)
	require.NoError(t, err)
	_, err = client.UploadBuffer(ctx, containerName, "existing.txt", []byte("before"), nil)
	require.NoError(t, err)

	poller, err := containers.BeginObjectLevelWorm(ctx, group, account, containerName, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, nil)
	requireARMError(t, err, http.StatusOK, "ContainerOperationFailure",
		"The container "+containerName+" must have an immutability policy set as a default policy "+
			"before initiating container migration to support object level immutability with versioning.")

	setDefaultImmutabilityPolicy(t, containers, group, account, containerName, 2)
	poller, err = containers.BeginObjectLevelWorm(ctx, group, account, containerName, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	migrated, err := containers.Get(ctx, group, account, containerName, nil)
	require.NoError(t, err)
	vlw := migrated.ContainerProperties.ImmutableStorageWithVersioning
	require.NotNil(t, vlw)
	assert.True(t, *vlw.Enabled)
	require.NotNil(t, vlw.MigrationState)
	assert.Equal(t, armstorage.MigrationStateCompleted, *vlw.MigrationState)

	containerClient := client.ServiceClient().NewContainerClient(containerName)
	existing := containerClient.NewBlobClient("existing.txt")
	props, err := existing.GetProperties(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, props.ImmutabilityPolicyExpiresOn, "the migration stamps the blobs the container held")
	require.NotNil(t, props.CreationTime)
	assert.WithinDuration(t, props.CreationTime.AddDate(0, 0, 2), *props.ImmutabilityPolicyExpiresOn, time.Second)
	_, err = client.UploadBuffer(ctx, containerName, "existing.txt", []byte("after"), nil)
	require.NoError(t, err, "after the migration an overwrite makes a new version")
	assert.Equal(t, "after", readBlob(t, existing))
}
