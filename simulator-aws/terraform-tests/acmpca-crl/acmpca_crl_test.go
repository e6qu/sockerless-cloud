package acmpca_crl_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// terraform-provider-aws creates a root CA whose revocation configuration
// publishes a CRL into a bucket whose policy admits acm-pca.amazonaws.com,
// activates it, reads the CRL configuration back through
// DescribeCertificateAuthority, and reads the first CRL that activation
// publishes into the bucket.
func TestACMPCACRLTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var raw map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &raw))
	assert.Equal(t, "ACTIVE", raw["status"].Value)
	assert.Equal(t, "tf-acmpca-crl", raw["crl_bucket"].Value)
	assert.Equal(t, "BUCKET_OWNER_FULL_CONTROL", raw["crl_object_acl"].Value)
	assert.Equal(t, "application/pkix-crl", raw["crl_content_type"].Value)

	// -detailed-exitcode exits 2 on a diff: the CRL configuration reads back
	// as it was written.
	env.Terraform(t, "plan", "-detailed-exitcode")
	env.Terraform(t, "destroy", "-auto-approve")
}
