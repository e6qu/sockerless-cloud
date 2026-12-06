package azure_tf_test

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestTerraformKeyVaultRecoversASoftDeletedVault destroys a purge-protected
// vault, which leaves it soft-deleted, then applies again: azurerm finds the
// soft-deleted vault and recreates it with `createMode: recover`, which a
// create in the default mode over the deleted vault's name could not do, and
// the vault comes back with its purge protection and retention.
func TestTerraformKeyVaultRecoversASoftDeletedVault(t *testing.T) {
	dir := tfWorkspaceFrom(t, mustAbs("kvrecover"))
	run := func(name string, args ...string) {
		t.Helper()
		out, err := runTimed(t, name, terraformCmd(dir, args...))
		require.NoError(t, err, "%s failed:\n%s", name, out)
	}
	run("terraform init", "init")
	run("terraform apply", "apply", "-auto-approve")
	first := readOutputs(t, dir)
	run("terraform destroy", "destroy", "-auto-approve")

	run("terraform apply after the destroy", "apply", "-auto-approve")
	second := readOutputs(t, dir)
	require.Equal(t, first.must(t, "vault_id"), second.must(t, "vault_id"))
	require.Equal(t, "true", second.must(t, "purge_protection"))
	require.Equal(t, "7", second.must(t, "soft_delete_retention_days"))
	run("terraform plan", "plan", "-detailed-exitcode")
	run("terraform destroy", "destroy", "-auto-approve")
}
