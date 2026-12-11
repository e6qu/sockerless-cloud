package azure_tf_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestTerraformStorageAccountDeleteTakesItsPrivateEndpoints destroys a storage
// account whose blob private endpoint Terraform no longer tracks; the endpoint
// cannot be imported afterwards, because deleting the account removed it, as
// storage-account-recover describes.
func TestTerraformStorageAccountDeleteTakesItsPrivateEndpoints(t *testing.T) {
	dir := tfWorkspaceFrom(t, mustAbs("sapedelete"))
	out, err := runTimed(t, "terraform init", terraformCmd(dir, "init"))
	require.NoError(t, err, "terraform init failed:\n%s", out)
	t.Cleanup(func() { _, _ = runTimed(t, "terraform destroy", terraformCmd(dir, "destroy", "-auto-approve")) })

	out, err = runTimed(t, "terraform apply", terraformCmd(dir, "apply", "-auto-approve"))
	require.NoError(t, err, "terraform apply failed:\n%s", out)
	endpointID := readOutputs(t, dir).must(t, "private_endpoint_id")

	out, err = runTimed(t, "terraform state rm", terraformCmd(dir, "state", "rm", "azurerm_private_endpoint.left_behind"))
	require.NoError(t, err, "terraform state rm failed:\n%s", out)

	out, err = runTimed(t, "terraform destroy", terraformCmd(dir, "destroy", "-auto-approve", "-target=azurerm_storage_account.sapedelete"))
	require.NoError(t, err, "terraform destroy failed:\n%s", out)
	require.Contains(t, string(out), "Destroy complete! Resources: 1 destroyed.")

	out, err = runTimed(t, "terraform import", terraformCmd(dir, "import", "azurerm_private_endpoint.left_behind", endpointID))
	require.Error(t, err, "importing %s after its storage account's delete succeeded:\n%s", endpointID, out)
	require.True(t, strings.Contains(string(out), "Cannot import non-existent remote object"),
		"importing %s after its storage account's delete failed for another reason:\n%s", endpointID, out)
}
