package networkinterface_test

import (
	"encoding/json"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/require"
)

// TestNetworkInterfaceTerraform applies the fck-nat floating interface, an
// aws_network_interface with source_dest_check off, then destroys it. Beside it, two
// Reachability Analyzer analyses between a client and a server interface find
// the port the server's security group admits, with the reply's path back and
// through the main route table an analysis must traverse, and name the port
// it refuses.
func TestNetworkInterfaceTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")

	outputs := readOutputs(t, env)
	require.Contains(t, outputs.must(t, "eni_id"), "eni-")
	require.Equal(t, "false", outputs.must(t, "source_dest_check"),
		"aws_network_interface source_dest_check=false must round-trip")
	require.Equal(t, "true", outputs.must(t, "https_path_found"))
	require.Equal(t, outputs.must(t, "server_eni_id"), outputs.must(t, "https_last_hop"))
	require.Equal(t, outputs.must(t, "server_eni_id"), outputs.must(t, "https_return_first_hop"))
	require.Equal(t, outputs.must(t, "client_eni_id"), outputs.must(t, "https_return_last_hop"))
	require.Equal(t, "true", outputs.must(t, "https_through_main_found"))
	require.Equal(t, "false", outputs.must(t, "ssh_path_found"))
	require.Equal(t, "ENI_SG_RULES_MISMATCH", outputs.must(t, "ssh_explanation"))

	env.Terraform(t, "destroy", "-auto-approve")
}

type tfOutputs map[string]struct {
	Value any `json:"value"`
}

func (o tfOutputs) must(t *testing.T, key string) string {
	t.Helper()
	v, ok := o[key]
	require.True(t, ok, "output %q missing from terraform state", key)
	switch s := v.Value.(type) {
	case string:
		require.NotEmpty(t, s, "output %q is empty", key)
		return s
	case bool:
		if s {
			return "true"
		}
		return "false"
	default:
		require.Failf(t, "unexpected output type", "output %q is %T", key, v.Value)
		return ""
	}
}

func readOutputs(t *testing.T, env *tfsim.Env) tfOutputs {
	t.Helper()
	var outputs tfOutputs
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	return outputs
}
