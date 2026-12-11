package azure_sdk_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/containers/azcontainerregistry"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/containerregistry/armcontainerregistry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The overview of artifact cache names the rules a cache rule must keep: a
// supported upstream, a target repository the registry does not hold yet.
func TestACR_CacheRuleRefusals(t *testing.T) {
	t.Parallel()
	const (
		rgName       = "acr-cache-refusals-rg"
		registryName = "cacherefusalsregistry"
	)
	ensureRG(t, rgName)
	registriesClient, err := armcontainerregistry.NewRegistriesClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	regPoller, err := registriesClient.BeginCreate(ctx, rgName, registryName, armcontainerregistry.Registry{
		Location: ptrStr("eastus"),
		SKU:      &armcontainerregistry.SKU{Name: ptrSKU(armcontainerregistry.SKUNameBasic)},
	}, nil)
	require.NoError(t, err)
	created, err := regPoller.PollUntilDone(ctx, nil)
	require.NoError(t, err)

	dp := acrDataPlaneClient(t, *created.Properties.LoginServer)
	_, err = dp.UploadManifest(ctx, "pushed/app", "v1",
		azcontainerregistry.ContentTypeApplicationVndDockerDistributionManifestV2JSON,
		nopSeekCloser(strings.NewReader(sampleManifestJSON)), nil)
	require.NoError(t, err)

	rulesClient, err := armcontainerregistry.NewCacheRulesClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	refused := func(name, source, target string) {
		t.Helper()
		_, err := rulesClient.BeginCreate(ctx, rgName, registryName, name, armcontainerregistry.CacheRule{
			Properties: &armcontainerregistry.CacheRuleProperties{
				SourceRepository: ptrStr(source), TargetRepository: ptrStr(target),
			},
		}, nil)
		var respErr *azcore.ResponseError
		require.True(t, errors.As(err, &respErr), "a rule from %s to %s was created: %v", source, target, err)
		assert.Equal(t, http.StatusBadRequest, respErr.StatusCode)
	}
	refused("unsupported", "registry.example.com/team/app", "example/app")
	refused("existing", "ghcr.io/owner/app", "pushed/app")

	poller, err := rulesClient.BeginCreate(ctx, rgName, registryName, "fresh", armcontainerregistry.CacheRule{
		Properties: &armcontainerregistry.CacheRuleProperties{
			SourceRepository: ptrStr("ghcr.io/owner/app"), TargetRepository: ptrStr("ghcr/owner/app"),
		},
	}, nil)
	require.NoError(t, err)
	_, err = poller.PollUntilDone(ctx, nil)
	require.NoError(t, err, "a supported upstream into a repository the registry does not hold is accepted")
}
