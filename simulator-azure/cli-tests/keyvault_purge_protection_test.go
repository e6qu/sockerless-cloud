package azure_cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// `az keyvault update` cannot turn purge protection off or move the retention,
// and with purge protection on neither `az keyvault purge` nor a deleted
// secret's purge goes through.
func TestKeyVaultCLI_PurgeProtectionHoldsAndRefusesPurges(t *testing.T) {
	t.Parallel()
	env := startAzLoginSimulator(t)
	tagCLILogin(t, env, "sockerless-kv-purge-protection")

	rg, vault := "cli-kv-protect-rg", "clikvprotect"
	runCLI(t, env.command("group", "create", "-n", rg, "-l", "eastus", "-o", "json"))
	var created struct {
		Properties struct {
			EnableSoftDelete          bool `json:"enableSoftDelete"`
			EnablePurgeProtection     bool `json:"enablePurgeProtection"`
			SoftDeleteRetentionInDays int  `json:"softDeleteRetentionInDays"`
		} `json:"properties"`
	}
	parseJSON(t, runCLI(t, env.command("keyvault", "create", "-n", vault, "-g", rg, "-l", "eastus",
		"--sku", "standard", "--enable-rbac-authorization", "false",
		"--enable-purge-protection", "true", "--retention-days", "10", "-o", "json")), &created)
	assert.True(t, created.Properties.EnableSoftDelete)
	assert.True(t, created.Properties.EnablePurgeProtection)
	assert.Equal(t, 10, created.Properties.SoftDeleteRetentionInDays)

	failure := runStorageCLIExpectFailure(t, env.command("keyvault", "update", "-n", vault, "-g", rg,
		"--enable-purge-protection", "false", "-o", "json"))
	assert.Contains(t, failure, "Enabling the purge protection for a vault is an irreversible action.")
	failure = runStorageCLIExpectFailure(t, env.command("keyvault", "update", "-n", vault, "-g", rg,
		"--retention-days", "30", "-o", "json"))
	assert.Contains(t, failure, "has been set already and it can't be modified.")

	runCLI(t, kvMoveDataPlane(env, vault, "PUT", "/secrets/protected", `{"value":"kept until the retention ends"}`))
	runCLI(t, kvMoveDataPlane(env, vault, "DELETE", "/secrets/protected", ""))
	failure = runStorageCLIExpectFailure(t, kvMoveDataPlane(env, vault, "DELETE", "/deletedsecrets/protected", ""))
	assert.Contains(t, failure, "purge protection is enabled for this vault")
	runCLI(t, kvMoveDataPlane(env, vault, "GET", "/deletedsecrets/protected", ""))

	runCLI(t, env.command("keyvault", "delete", "-n", vault, "-g", rg))
	failure = runStorageCLIExpectFailure(t, env.command("keyvault", "purge", "-n", vault, "-l", "eastus"))
	assert.Contains(t, failure, "Operation 'DeletedVaultPurge' is not allowed.")
	runCLI(t, env.command("keyvault", "show-deleted", "-n", vault, "-o", "json"))
}
