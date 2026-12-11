package azure_cli_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestACR_CacheRuleHydratesFromTheUpstreamRegistry creates the cache rule
// `az acr cache create` writes, pulls a repository it targets from the
// registry's data plane, and reads the cached tag back the way
// `az acr repository show-tags` does.
func TestACR_CacheRuleHydratesFromTheUpstreamRegistry(t *testing.T) {
	t.Parallel()
	const (
		registryName  = "clicachepullregistry"
		upstreamImage = "public.ecr.aws/docker/library/alpine:3.21"
	)
	upstreamRepo, tag, _ := strings.Cut(upstreamImage, ":")
	repo := "cache/" + upstreamRepo[strings.LastIndex(upstreamRepo, "/")+1:]

	regURL := acrURL("registries/" + registryName)
	out := runCLI(t, azRest("PUT", regURL,
		`{"location":"eastus","sku":{"name":"Standard"},"properties":{"adminUserEnabled":true}}`))
	t.Cleanup(func() { runCLI(t, azRest("DELETE", regURL, "")) })
	var registry struct {
		ID         string `json:"id"`
		Properties struct {
			LoginServer string `json:"loginServer"`
		} `json:"properties"`
	}
	parseJSON(t, out, &registry)
	username, passwords := acrCLICredentials(t,
		baseURL+registry.ID+"/listcredentials?api-version="+acrAPIVersion)
	dataPlane := []string{"--headers", "Host=" + registry.Properties.LoginServer,
		"Authorization=" + acrCLIBasic(username, passwords[0])}

	runCLI(t, azRest("PUT", acrURL("registries/"+registryName+"/cacheRules/ecr-public-library"),
		`{"properties":{"sourceRepository":"`+strings.TrimSuffix(upstreamRepo, "alpine")+`*","targetRepository":"cache/*"}}`))

	var manifest struct {
		Layers []struct {
			Digest string `json:"digest"`
		} `json:"layers"`
	}
	parseJSON(t, runCLI(t, azRest("GET", baseURL+"/v2/"+repo+"/manifests/"+tag, "", dataPlane...)), &manifest)
	require.NotEmpty(t, manifest.Layers, "a cached image carries the upstream image's layers")

	var tags struct {
		Tags []struct {
			Name string `json:"name"`
		} `json:"tags"`
	}
	parseJSON(t, runCLI(t, azRest("GET", baseURL+"/acr/v1/"+repo+"/_tags", "", dataPlane...)), &tags)
	var names []string
	for _, entry := range tags.Tags {
		names = append(names, entry.Name)
	}
	assert.Contains(t, names, tag)
}
