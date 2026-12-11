package azure_cli_test

import (
	"strings"
	"testing"
)

// `az container exec` opens the container's exec websocket, sends the
// password as its first message, and prints what the command writes on its
// terminal until the session closes.
func TestContainerInstancesCLI_Exec(t *testing.T) {
	t.Parallel()
	env := startAzTLSSimulator(t)
	tagCLILogin(t, env, "sockerless-aci-exec")

	const rg, group = "cli-aci-exec-rg", "cli-aci-exec"
	runCLI(t, env.command("group", "create", "-n", rg, "-l", "eastus", "-o", "json"))
	runCLI(t, env.command("container", "create", "-g", rg, "-n", group,
		"--image", commandImageName, "--os-type", "Linux",
		"--command-line", "/usr/local/bin/container-command hold",
		"--cpu", "1", "--memory", "1", "--restart-policy", "Never", "-o", "json"))
	t.Cleanup(func() { runCLI(t, env.command("container", "delete", "-g", rg, "-n", group, "--yes", "-o", "json")) })

	out := runCLI(t, env.command("container", "exec", "-g", rg, "-n", group,
		"--exec-command", "/usr/local/bin/container-command print aci-cli-exec"))
	if !strings.Contains(out, "aci-cli-exec") {
		t.Fatalf("az container exec printed %q, without the command's output", out)
	}
}
