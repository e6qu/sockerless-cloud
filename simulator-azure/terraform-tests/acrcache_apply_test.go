package azure_tf_test

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestTerraformContainerRegistryCacheRule applies a cache rule and pulls a
// repository it targets from the registry's login server: the registry fetches
// the image from the rule's source and serves the upstream image's layers.
func TestTerraformContainerRegistryCacheRule(t *testing.T) {
	t.Parallel()
	const upstreamImage = "public.ecr.aws/docker/library/alpine:3.21"
	upstreamRepo, tag, _ := strings.Cut(upstreamImage, ":")

	dir := tfWorkspaceFrom(t, mustAbs("acrcache"))
	run := func(name string, args ...string) {
		t.Helper()
		out, err := runTimed(t, name, terraformCmd(dir, args...))
		require.NoError(t, err, "%s failed:\n%s", name, out)
	}
	run("terraform init", "init")
	run("terraform apply", "apply", "-auto-approve")
	run("terraform plan", "plan", "-detailed-exitcode")

	outputs := readOutputs(t, dir)
	require.Equal(t, strings.TrimSuffix(upstreamRepo, "alpine")+"*", outputs.must(t, "source_repo"))
	loginServer := outputs.must(t, "login_server")
	authorization := "Basic " + base64.StdEncoding.EncodeToString(
		[]byte(outputs.must(t, "admin_username")+":"+outputs.must(t, "admin_password")))

	client, err := trustedHTTPClient(caCertFile)
	require.NoError(t, err)
	get := func(path string) []byte {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, "https://"+loginServer+path, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", authorization)
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode, "GET %s: %s", path, body)
		return body
	}

	repo := "cache/" + upstreamRepo[strings.LastIndex(upstreamRepo, "/")+1:]
	var manifest struct {
		Layers []struct {
			Digest string `json:"digest"`
			Size   int64  `json:"size"`
		} `json:"layers"`
	}
	require.NoError(t, json.Unmarshal(get("/v2/"+repo+"/manifests/"+tag), &manifest))
	require.NotEmpty(t, manifest.Layers, "a cached image carries the upstream image's layers")
	for _, layer := range manifest.Layers {
		require.Len(t, get("/v2/"+repo+"/blobs/"+layer.Digest), int(layer.Size), "cached layer %s", layer.Digest)
	}

	run("terraform destroy", "destroy", "-auto-approve")
}
