package azure_cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestACR_CacheRuleRefusesAnUnsupportedUpstream(t *testing.T) {
	t.Parallel()
	regURL := acrURL("registries/clicacherefusals")
	runCLI(t, azRest("PUT", regURL, `{"location":"eastus","sku":{"name":"Basic"},"properties":{}}`))
	t.Cleanup(func() { runCLI(t, azRest("DELETE", regURL, "")) })

	out := runCLIExpectFailure(t, azRest("PUT", acrURL("registries/clicacherefusals/cacheRules/elsewhere"),
		`{"properties":{"sourceRepository":"registry.example.com/team/*","targetRepository":"example/*"}}`))
	assert.Contains(t, out, "BadRequest")
}
