package gcp_cli_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A service deployed with `gcloud run deploy --liveness-probe` loses its
// container to SIGKILL once the probe fails: the request it was serving ends
// with 503 rather than the answer the container gives on SIGTERM, and the next
// request reaches a new instance.
func TestCloudRun_CLI_LivenessProbeReplacesTheInstance(t *testing.T) {
	t.Parallel()
	const service = "cli-svc-liveness"
	runCLI(t, gcloudRegionalRunCLI("run", "deploy", service,
		"--region="+location,
		"--no-allow-unauthenticated",
		"--quiet",
		"--image="+httpProbeImageName,
		"--args=liveness",
		"--port=8080",
		"--liveness-probe=httpGet.path=/healthz,periodSeconds=1,timeoutSeconds=1,failureThreshold=1",
	))
	t.Cleanup(func() {
		runCLI(t, gcloudRegionalRunCLI("run", "services", "delete", service, "--region="+location, "--quiet"))
	})
	var described struct {
		Spec struct {
			Template struct {
				Spec struct {
					Containers []struct {
						LivenessProbe struct {
							FailureThreshold int `json:"failureThreshold"`
							HTTPGet          struct {
								Path string `json:"path"`
							} `json:"httpGet"`
						} `json:"livenessProbe"`
					} `json:"containers"`
				} `json:"spec"`
			} `json:"template"`
		} `json:"spec"`
	}
	parseJSON(t, runCLI(t, gcloudRegionalRunCLI("run", "services", "describe", service, "--region="+location, "--format=json")), &described)
	require.Len(t, described.Spec.Template.Spec.Containers, 1)
	probe := described.Spec.Template.Spec.Containers[0].LivenessProbe
	assert.Equal(t, "/healthz", probe.HTTPGet.Path)
	assert.Equal(t, 1, probe.FailureThreshold)

	var stored struct {
		URI string `json:"uri"`
	}
	parseJSON(t, httpDoJSON(t, "GET", runServiceURL(service), ""), &stored)
	require.NotEmpty(t, stored.URI)
	invoker := cliInvokerEmail(t)
	addServiceInvoker(t, service, "serviceAccount:"+invoker)
	token := cliIDToken(t, invoker, stored.URI)
	status, first := requestService(t, stored.URI, "/id", token)
	require.Equal(t, http.StatusOK, status, "body=%q", first)
	status, body := requestService(t, stored.URI, "/wedge", token)
	assert.Equal(t, http.StatusServiceUnavailable, status, "body=%q", body)
	assert.NotContains(t, body, "terminated", "a failed liveness probe sends SIGKILL, not SIGTERM")
	status, second := requestService(t, stored.URI, "/id", token)
	require.Equal(t, http.StatusOK, status, "body=%q", second)
	assert.NotEqual(t, first, second, "the next request reaches a new instance")
}
