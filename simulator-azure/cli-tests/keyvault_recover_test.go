package azure_cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// `az keyvault delete` leaves the vault soft-deleted; `az keyvault create`
// over its name is refused, and `az keyvault recover` brings it back with its
// secrets and its tags.
func TestKeyVaultCLI_RecoverASoftDeletedVault(t *testing.T) {
	t.Parallel()
	env := startAzLoginSimulator(t)
	tagCLILogin(t, env, "sockerless-kv-recover")

	rg, vault := "cli-kv-recover-rg", "clikvrecover"
	runCLI(t, env.command("group", "create", "-n", rg, "-l", "eastus", "-o", "json"))
	runCLI(t, env.command("keyvault", "create", "-n", vault, "-g", rg, "-l", "eastus",
		"--sku", "standard", "--enable-rbac-authorization", "false", "--tags", "team=ops", "-o", "json"))
	runCLI(t, kvMoveDataPlane(env, vault, "PUT", "/secrets/kept", `{"value":"through the recovery"}`))

	runCLI(t, env.command("keyvault", "delete", "-n", vault, "-g", rg))
	var deleted struct {
		Properties struct {
			Tags map[string]string `json:"tags"`
		} `json:"properties"`
	}
	parseJSON(t, runCLI(t, env.command("keyvault", "show-deleted", "-n", vault, "-o", "json")), &deleted)
	assert.Equal(t, "ops", deleted.Properties.Tags["team"])

	failure := runStorageCLIExpectFailure(t, env.command("keyvault", "create", "-n", vault, "-g", rg, "-l", "eastus",
		"--sku", "standard", "-o", "json"))
	assert.Contains(t, failure, "already exists in deleted state")

	runCLI(t, env.command("keyvault", "recover", "-n", vault, "-g", rg, "-o", "json"))
	var shown struct {
		Tags map[string]string `json:"tags"`
	}
	parseJSON(t, runCLI(t, env.command("keyvault", "show", "-n", vault, "-g", rg, "-o", "json")), &shown)
	assert.Equal(t, "ops", shown.Tags["team"], "the recovered vault keeps the tags it had")
	var secret struct {
		Value string `json:"value"`
	}
	parseJSON(t, runCLI(t, kvMoveDataPlane(env, vault, "GET", "/secrets/kept", "")), &secret)
	assert.Equal(t, "through the recovery", secret.Value, "the recovered vault keeps its secrets")
}
