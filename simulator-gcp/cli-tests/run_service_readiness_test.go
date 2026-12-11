package gcp_cli_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A service deployed with `gcloud beta run deploy --readiness-probe` stops
// receiving requests while its readiness probe fails and receives them again
// once it passes twice in a row. The container answers /unready only after
// its second failing probe, which Cloud Run sends once it has acted on the
// first, and counts the probes it passed since.
func TestCloudRun_CLI_ReadinessProbeHoldsTrafficUntilItPasses(t *testing.T) {
	t.Parallel()
	const service = "cli-svc-readiness"
	runCLI(t, gcloudRegionalRunCLI("beta", "run", "deploy", service,
		"--region="+location,
		"--no-allow-unauthenticated",
		"--quiet",
		"--image="+httpProbeImageName,
		"--args=readiness",
		"--port=8080",
		"--max-instances=1",
		"--readiness-probe=httpGet.path=/ready,periodSeconds=1,timeoutSeconds=1,failureThreshold=1",
	))
	t.Cleanup(func() {
		runCLI(t, gcloudRegionalRunCLI("run", "services", "delete", service, "--region="+location, "--quiet"))
	})
	var stored struct {
		URI      string `json:"uri"`
		Template struct {
			Containers []struct {
				ReadinessProbe struct {
					FailureThreshold int `json:"failureThreshold"`
					HTTPGet          struct {
						Path string `json:"path"`
					} `json:"httpGet"`
				} `json:"readinessProbe"`
			} `json:"containers"`
		} `json:"template"`
	}
	parseJSON(t, httpDoJSON(t, "GET", runServiceURL(service), ""), &stored)
	require.NotEmpty(t, stored.URI)
	require.Len(t, stored.Template.Containers, 1)
	assert.Equal(t, "/ready", stored.Template.Containers[0].ReadinessProbe.HTTPGet.Path)
	assert.Equal(t, 1, stored.Template.Containers[0].ReadinessProbe.FailureThreshold)

	var described struct {
		Spec struct {
			Template struct {
				Spec struct {
					Containers []struct {
						ReadinessProbe struct {
							HTTPGet struct {
								Path string `json:"path"`
							} `json:"httpGet"`
						} `json:"readinessProbe"`
					} `json:"containers"`
				} `json:"spec"`
			} `json:"template"`
		} `json:"spec"`
	}
	parseJSON(t, runCLI(t, gcloudRegionalRunCLI("run", "services", "describe", service, "--region="+location, "--format=json")), &described)
	require.Len(t, described.Spec.Template.Spec.Containers, 1)
	assert.Equal(t, "/ready", described.Spec.Template.Spec.Containers[0].ReadinessProbe.HTTPGet.Path)

	invoker := cliInvokerEmail(t)
	addServiceInvoker(t, service, "serviceAccount:"+invoker)
	token := cliIDToken(t, invoker, stored.URI)
	status, body := requestService(t, stored.URI, "/unready", token)
	require.Equal(t, http.StatusOK, status, "body=%q", body)
	status, body = requestService(t, stored.URI, "/after", token)
	require.Equal(t, http.StatusOK, status, "body=%q", body)
	var passes int
	_, err := fmt.Sscanf(body, "passes=%d", &passes)
	require.NoError(t, err, "body=%q", body)
	assert.GreaterOrEqual(t, passes, 2, "the request waits for two passing probes in a row")
}
