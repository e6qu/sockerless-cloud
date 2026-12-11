package azure_cli_test

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestKVDataPlane_SymmetricKeys_CLI creates an oct-HSM key through az rest,
// seals and opens a value with A256GCM, wraps a key with A256KW, and signs and
// verifies with HS256.
func TestKVDataPlane_SymmetricKeys_CLI(t *testing.T) {
	t.Parallel()
	vault := "cli-dp-oct-keys"
	createKVVaultCLI(t, vault)

	runCLI(t, kvDataRest("POST", vault, "/keys/cli-aes/create", `{"kty":"oct-HSM","key_size":256}`))

	plain := base64.RawURLEncoding.EncodeToString([]byte("sealed through az"))
	var sealed struct {
		Value string `json:"value"`
		IV    string `json:"iv"`
		Tag   string `json:"tag"`
	}
	parseJSON(t, runCLI(t, kvDataRest("POST", vault, "/keys/cli-aes/encrypt", `{"alg":"A256GCM","value":"`+plain+`"}`)), &sealed)
	require.NotEmpty(t, sealed.IV, "Key Vault answers the AES-GCM nonce it chose")
	require.NotEmpty(t, sealed.Tag)
	var opened struct {
		Value string `json:"value"`
	}
	parseJSON(t, runCLI(t, kvDataRest("POST", vault, "/keys/cli-aes/decrypt",
		`{"alg":"A256GCM","value":"`+sealed.Value+`","iv":"`+sealed.IV+`","tag":"`+sealed.Tag+`"}`)), &opened)
	assert.Equal(t, plain, opened.Value)

	cek := base64.RawURLEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	var wrapped struct {
		Value string `json:"value"`
	}
	parseJSON(t, runCLI(t, kvDataRest("POST", vault, "/keys/cli-aes/wrapkey", `{"alg":"A256KW","value":"`+cek+`"}`)), &wrapped)
	raw, err := base64.RawURLEncoding.DecodeString(wrapped.Value)
	require.NoError(t, err)
	assert.Len(t, raw, 40, "AES Key Wrap adds one 64-bit block")
	var unwrapped struct {
		Value string `json:"value"`
	}
	parseJSON(t, runCLI(t, kvDataRest("POST", vault, "/keys/cli-aes/unwrapkey", `{"alg":"A256KW","value":"`+wrapped.Value+`"}`)), &unwrapped)
	assert.Equal(t, cek, unwrapped.Value)

	message := base64.RawURLEncoding.EncodeToString([]byte("message"))
	var signed struct {
		Value string `json:"value"`
	}
	parseJSON(t, runCLI(t, kvDataRest("POST", vault, "/keys/cli-aes/sign", `{"alg":"HS256","value":"`+message+`"}`)), &signed)
	var verified struct {
		Value bool `json:"value"`
	}
	parseJSON(t, runCLI(t, kvDataRest("POST", vault, "/keys/cli-aes/verify",
		`{"alg":"HS256","digest":"`+message+`","value":"`+signed.Value+`"}`)), &verified)
	assert.True(t, verified.Value)

	_, stderr, err := runCLIStreamsResult(kvDataRest("POST", vault, "/keys/cli-aes/encrypt", `{"alg":"A128GCM","value":"`+plain+`"}`))
	require.Error(t, err, "A128GCM does not encrypt with a 256-bit key")
	assert.Contains(t, stderr, "BadParameter")
}
