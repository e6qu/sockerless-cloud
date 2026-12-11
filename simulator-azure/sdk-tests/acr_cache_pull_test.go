package azure_sdk_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/containerregistry/armcontainerregistry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestACR_CacheRuleHydratesFromTheUpstreamRegistry pulls an image through a
// wildcard cache rule: the first pull of a repository the rule targets makes
// the registry fetch the image from the rule's source and serve its content.
func TestACR_CacheRuleHydratesFromTheUpstreamRegistry(t *testing.T) {
	t.Parallel()
	const upstreamImage = "public.ecr.aws/docker/library/alpine:3.21"
	upstreamRepo, tag, _ := strings.Cut(upstreamImage, ":")
	repo := "cache/" + upstreamRepo[strings.LastIndex(upstreamRepo, "/")+1:]

	fixture := newACRRegistryFixture(t, "acr-cache-pull-rg", "acrcachepullregistry",
		&armcontainerregistry.RegistryProperties{AdminUserEnabled: to.Ptr(true)})
	auth := fixture.basic(fixture.passwords[0])

	rules, err := armcontainerregistry.NewCacheRulesClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	poller, err := rules.BeginCreate(ctx, fixture.resourceGroup, fixture.name, "ecr-public-library", armcontainerregistry.CacheRule{
		Properties: &armcontainerregistry.CacheRuleProperties{
			SourceRepository: to.Ptr(strings.TrimSuffix(upstreamRepo, "alpine") + "*"),
			TargetRepository: to.Ptr("cache/*"),
		},
	}, nil)
	require.NoError(t, err)
	created, err := poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, created.Properties.CreationDate, "the registry stamps creationDate")

	// Wildcard rules whose targets include one another overlap, and the
	// registry refuses the second.
	_, err = rules.BeginCreate(ctx, fixture.resourceGroup, fixture.name, "overlapping", armcontainerregistry.CacheRule{
		Properties: &armcontainerregistry.CacheRuleProperties{
			SourceRepository: to.Ptr("public.ecr.aws/docker/*"),
			TargetRepository: to.Ptr("cache/library/*"),
		},
	}, nil)
	var refused *azcore.ResponseError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, http.StatusBadRequest, refused.StatusCode)

	resp := acrDo(t, http.MethodGet, fixture.endpoint()+"/v2/"+repo+"/manifests/"+tag, nil, "", auth)
	manifestBody, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "pull through the cache rule: %s", manifestBody)

	var manifest struct {
		Config struct {
			Digest string `json:"digest"`
		} `json:"config"`
		Layers []struct {
			Digest string `json:"digest"`
			Size   int64  `json:"size"`
		} `json:"layers"`
	}
	require.NoError(t, json.Unmarshal(manifestBody, &manifest))
	require.NotEmpty(t, manifest.Layers, "a cached image carries the upstream image's layers")
	for _, layer := range manifest.Layers {
		blob := acrDo(t, http.MethodGet, fixture.endpoint()+"/v2/"+repo+"/blobs/"+layer.Digest, nil, "", auth)
		data, err := io.ReadAll(blob.Body)
		blob.Body.Close()
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, blob.StatusCode, "cached layer %s", layer.Digest)
		require.Equal(t, layer.Size, int64(len(data)), "cached layer %s is truncated", layer.Digest)
	}

	config := acrDo(t, http.MethodGet, fixture.endpoint()+"/v2/"+repo+"/blobs/"+manifest.Config.Digest, nil, "", auth)
	configData, err := io.ReadAll(config.Body)
	config.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, config.StatusCode)
	var imageConfig struct {
		OS     string `json:"os"`
		RootFS struct {
			DiffIDs []string `json:"diff_ids"`
		} `json:"rootfs"`
	}
	require.NoError(t, json.Unmarshal(configData, &imageConfig))
	assert.Equal(t, "linux", imageConfig.OS)
	assert.Len(t, imageConfig.RootFS.DiffIDs, len(manifest.Layers))

	tags := acrDo(t, http.MethodGet, fixture.endpoint()+"/acr/v1/"+repo+"/_tags", nil, "", auth)
	tagsBody, err := io.ReadAll(tags.Body)
	tags.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, tags.StatusCode, "%s", tagsBody)
	assert.Contains(t, string(tagsBody), `"`+tag+`"`, "the cached image keeps the tag it was pulled by")

	// A repository outside every rule's target is not fetched from anywhere.
	miss := acrDo(t, http.MethodGet, fixture.endpoint()+"/v2/uncached/alpine/manifests/"+tag, nil, "", auth)
	miss.Body.Close()
	assert.Equal(t, http.StatusNotFound, miss.StatusCode)
}
