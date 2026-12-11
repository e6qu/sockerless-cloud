package azure_cli_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestKVDataPlane_Attributes_CLI expects az rest to read a secret version
// past its exp but not while it is disabled, and an expired key to decrypt
// but refuse to encrypt.
func TestKVDataPlane_Attributes_CLI(t *testing.T) {
	t.Parallel()
	vault := "cli-dp-attributes"
	createKVVaultCLI(t, vault)
	expired := time.Now().Add(-time.Hour).Unix()

	var set struct {
		ID         string `json:"id"`
		Attributes struct {
			Enabled bool `json:"enabled"`
		} `json:"attributes"`
	}
	parseJSON(t, runCLI(t, kvDataRest("PUT", vault, "/secrets/cli-attrs",
		fmt.Sprintf(`{"value":"kept","attributes":{"exp":%d}}`, expired))), &set)
	assert.True(t, set.Attributes.Enabled, "a set that names only exp leaves the secret enabled")
	var read struct {
		Value string `json:"value"`
	}
	parseJSON(t, runCLI(t, kvDataRest("GET", vault, "/secrets/cli-attrs", "")), &read)
	assert.Equal(t, "kept", read.Value, "a get works for an expired secret")

	version := set.ID[strings.LastIndex(set.ID, "/")+1:]
	runCLI(t, kvDataRest("PATCH", vault, "/secrets/cli-attrs/"+version, `{"attributes":{"enabled":false}}`))
	_, stderr, err := runCLIStreamsResult(kvDataRest("GET", vault, "/secrets/cli-attrs/"+version, ""))
	require.Error(t, err, "a disabled secret refuses its read")
	assert.Contains(t, stderr, "Forbidden")
	assert.Contains(t, stderr, "disabled secret")

	runCLI(t, kvDataRest("POST", vault, "/keys/cli-attrs/create", `{"kty":"RSA"}`))
	var encrypted struct {
		Value string `json:"value"`
	}
	parseJSON(t, runCLI(t, kvDataRest("POST", vault, "/keys/cli-attrs/encrypt", `{"alg":"RSA-OAEP-256","value":"c2VjcmV0"}`)), &encrypted)
	runCLI(t, kvDataRest("PATCH", vault, "/keys/cli-attrs/", fmt.Sprintf(`{"attributes":{"exp":%d}}`, expired)))
	_, stderr, err = runCLIStreamsResult(kvDataRest("POST", vault, "/keys/cli-attrs/encrypt", `{"alg":"RSA-OAEP-256","value":"c2VjcmV0"}`))
	require.Error(t, err, "an expired key refuses to encrypt")
	assert.Contains(t, stderr, "expired key")
	var decrypted struct {
		Value string `json:"value"`
	}
	parseJSON(t, runCLI(t, kvDataRest("POST", vault, "/keys/cli-attrs/decrypt",
		`{"alg":"RSA-OAEP-256","value":"`+encrypted.Value+`"}`)), &decrypted)
	assert.Equal(t, "c2VjcmV0", decrypted.Value, "an expired key decrypts")
}
