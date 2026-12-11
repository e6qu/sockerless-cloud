package azure_cli_test

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkcs12 "software.sslmate.com/src/go-pkcs12"
)

// TestKVDataPlane_CertificateManagedSecret_CLI expects az rest to create a
// self-signed certificate whose addressable secret serves the PFX with its
// key, marked managed, and refuses to overwrite it.
func TestKVDataPlane_CertificateManagedSecret_CLI(t *testing.T) {
	t.Parallel()
	vault := "cli-dp-cert-managed"
	createKVVaultCLI(t, vault)

	runCLI(t, kvDataRest("POST", vault, "/certificates/cli-tls/create",
		`{"policy":{"issuer":{"name":"Self"},"key_props":{"kty":"RSA","key_size":2048,"exportable":true},
		"secret_props":{"contentType":"application/x-pkcs12"},"x509_props":{"subject":"CN=cli.contoso.test","validity_months":12}}}`))
	var cert struct {
		Kid string `json:"kid"`
		Sid string `json:"sid"`
		Cer string `json:"cer"`
	}
	parseJSON(t, runCLI(t, kvDataRest("GET", vault, "/certificates/cli-tls", "")), &cert)
	require.NotEmpty(t, cert.Sid)

	var secret struct {
		Value   string `json:"value"`
		Managed bool   `json:"managed"`
		Kid     string `json:"kid"`
	}
	parseJSON(t, runCLI(t, kvDataRest("GET", vault, "/secrets/cli-tls", "")), &secret)
	assert.True(t, secret.Managed)
	assert.Equal(t, cert.Kid, secret.Kid)
	pfx, err := base64.StdEncoding.DecodeString(secret.Value)
	require.NoError(t, err)
	_, leaf, _, err := pkcs12.DecodeChain(pfx, "")
	require.NoError(t, err, "the PFX carries the exportable key")
	assert.Equal(t, "cli.contoso.test", leaf.Subject.CommonName)
	assert.Equal(t, cert.Cer, base64.StdEncoding.EncodeToString(leaf.Raw))

	_, stderr, err := runCLIStreamsResult(kvDataRest("PUT", vault, "/secrets/cli-tls", `{"value":"overwrite"}`))
	require.Error(t, err, "a managed secret is read-only")
	assert.Contains(t, stderr, "Forbidden")
}
