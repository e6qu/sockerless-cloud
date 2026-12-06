package azure_cli_test

import (
	"crypto/sha256"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestKVDataPlane_ECKeys_CLI creates a P-256K key through az rest, signs a
// digest with ES256K and verifies the signature through the vault.
func TestKVDataPlane_ECKeys_CLI(t *testing.T) {
	t.Parallel()
	vault := "cli-dp-ec-keys"
	createKVVaultCLI(t, vault)

	out := runCLI(t, kvDataRest("POST", vault, "/keys/cli-ec/create", `{"kty":"EC","crv":"P-256K"}`))
	var created struct {
		Key struct {
			Kid string `json:"kid"`
			Crv string `json:"crv"`
			X   string `json:"x"`
			Y   string `json:"y"`
		} `json:"key"`
	}
	parseJSON(t, out, &created)
	assert.Equal(t, "P-256K", created.Key.Crv)
	x, err := base64.RawURLEncoding.DecodeString(created.Key.X)
	require.NoError(t, err)
	assert.Len(t, x, 32, "x spans secp256k1's field")

	sum := sha256.Sum256([]byte("signed through az"))
	digest := base64.RawURLEncoding.EncodeToString(sum[:])
	out = runCLI(t, kvDataRest("POST", vault, "/keys/cli-ec/sign", `{"alg":"ES256K","value":"`+digest+`"}`))
	var signed struct {
		Value string `json:"value"`
	}
	parseJSON(t, out, &signed)
	sig, err := base64.RawURLEncoding.DecodeString(signed.Value)
	require.NoError(t, err)
	assert.Len(t, sig, 64, "a JWS ES256K signature is r || s")

	out = runCLI(t, kvDataRest("POST", vault, "/keys/cli-ec/verify",
		`{"alg":"ES256K","digest":"`+digest+`","value":"`+signed.Value+`"}`))
	var verified struct {
		Value bool `json:"value"`
	}
	parseJSON(t, out, &verified)
	assert.True(t, verified.Value)

	_, stderr, err := runCLIStreamsResult(kvDataRest("POST", vault, "/keys/cli-ec/sign", `{"alg":"ES256","value":"`+digest+`"}`))
	require.Error(t, err, "ES256 does not sign with a P-256K key")
	assert.Contains(t, stderr, "BadParameter")
}
