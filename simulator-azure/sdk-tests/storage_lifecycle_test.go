package azure_sdk_test

import (
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Access time tracking reports its read-only members, stamps a blob's last
// access time on write and read, and a lifecycle policy built on it round
// trips with its access-time condition and enableAutoTierToHotFromCool.
func TestStorageSDK_LifecyclePolicyOnAccessTimeTracking(t *testing.T) {
	t.Parallel()
	account, containerName, blobName := "sdklifecycleacct", "tracked", "report.csv"
	client := newBlobTestClient(t, account)
	accounts, err := armstorage.NewAccountsClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	group := blobTestAccountResourceGroup(t, accounts, account)

	services, err := armstorage.NewBlobServicesClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	_, err = services.SetServiceProperties(ctx, group, account, armstorage.BlobServiceProperties{
		BlobServiceProperties: &armstorage.BlobServicePropertiesProperties{
			LastAccessTimeTrackingPolicy: &armstorage.LastAccessTimeTrackingPolicy{Enable: to.Ptr(true)},
		},
	}, nil)
	require.NoError(t, err)
	got, err := services.GetServiceProperties(ctx, group, account, nil)
	require.NoError(t, err)
	tracking := got.BlobServiceProperties.BlobServiceProperties.LastAccessTimeTrackingPolicy
	require.NotNil(t, tracking)
	assert.True(t, *tracking.Enable)
	assert.Equal(t, armstorage.NameAccessTimeTracking, *tracking.Name)
	assert.EqualValues(t, 1, *tracking.TrackingGranularityInDays)
	assert.Equal(t, []*string{to.Ptr("blockBlob")}, tracking.BlobType)

	policies, err := armstorage.NewManagementPoliciesClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	_, err = policies.CreateOrUpdate(ctx, group, account, armstorage.ManagementPolicyNameDefault, armstorage.ManagementPolicy{
		Properties: &armstorage.ManagementPolicyProperties{Policy: &armstorage.ManagementPolicySchema{
			Rules: []*armstorage.ManagementPolicyRule{{
				Name: to.Ptr("cool-idle"),
				Type: to.Ptr(armstorage.RuleTypeLifecycle),
				Definition: &armstorage.ManagementPolicyDefinition{
					Filters: &armstorage.ManagementPolicyFilter{
						BlobTypes:   []*string{to.Ptr("blockBlob")},
						PrefixMatch: []*string{to.Ptr(containerName + "/")},
					},
					Actions: &armstorage.ManagementPolicyAction{BaseBlob: &armstorage.ManagementPolicyBaseBlob{
						EnableAutoTierToHotFromCool: to.Ptr(true),
						TierToCool:                  &armstorage.DateAfterModification{DaysAfterLastAccessTimeGreaterThan: to.Ptr(float32(30))},
					}},
				},
			}},
		}},
	}, nil)
	require.NoError(t, err)
	policy, err := policies.Get(ctx, group, account, armstorage.ManagementPolicyNameDefault, nil)
	require.NoError(t, err)
	require.NotNil(t, policy.Properties.LastModifiedTime)
	base := policy.Properties.Policy.Rules[0].Definition.Actions.BaseBlob
	assert.True(t, *base.EnableAutoTierToHotFromCool)
	assert.EqualValues(t, 30, *base.TierToCool.DaysAfterLastAccessTimeGreaterThan)

	containerClient := newBlobTestContainer(t, client, containerName)
	_, err = client.UploadBuffer(ctx, containerName, blobName, []byte("a,b"), nil)
	require.NoError(t, err)
	blobClient := containerClient.NewBlobClient(blobName)
	assert.Equal(t, "a,b", readBlob(t, blobClient))
	props, err := blobClient.GetProperties(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, props.LastAccessed, "Get Blob Properties reports the last access time")

	pager := containerClient.NewListBlobsFlatPager(nil)
	page, err := pager.NextPage(ctx)
	require.NoError(t, err)
	require.Len(t, page.Segment.BlobItems, 1)
	require.NotNil(t, page.Segment.BlobItems[0].Properties.LastAccessedOn, "List Blobs reports the last access time")

	_, err = policies.Delete(ctx, group, account, armstorage.ManagementPolicyNameDefault, nil)
	require.NoError(t, err)
}
