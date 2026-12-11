package gcp_cli_test

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A service deployed with `gcloud run deploy --concurrency=1
// --max-instances=2` runs a second instance for a request the first has no
// room for, and makes a third request wait for a place rather than start a
// third instance.
func TestCloudRun_CLI_ServiceScalesOnConcurrency(t *testing.T) {
	t.Parallel()
	const service = "cli-svc-scale"
	runCLI(t, gcloudRegionalRunCLI("run", "deploy", service,
		"--region="+location,
		"--no-allow-unauthenticated",
		"--quiet",
		"--image="+commandImageName,
		"--args=instance-http,8080",
		"--port=8080",
		"--concurrency=1",
		"--max-instances=2",
	))
	t.Cleanup(func() {
		runCLI(t, gcloudRegionalRunCLI("run", "services", "delete", service, "--region="+location, "--quiet"))
	})
	var stored struct {
		URI      string `json:"uri"`
		Template struct {
			MaxInstanceRequestConcurrency int `json:"maxInstanceRequestConcurrency"`
			Scaling                       struct {
				MaxInstanceCount int `json:"maxInstanceCount"`
			} `json:"scaling"`
		} `json:"template"`
	}
	parseJSON(t, httpDoJSON(t, "GET", runServiceURL(service), ""), &stored)
	require.NotEmpty(t, stored.URI)
	assert.Equal(t, 1, stored.Template.MaxInstanceRequestConcurrency)
	assert.Equal(t, 2, stored.Template.Scaling.MaxInstanceCount)
	invoker := cliInvokerEmail(t)
	addServiceInvoker(t, service, "serviceAccount:"+invoker)
	token := cliIDToken(t, invoker, stored.URI)
	u, err := url.Parse(stored.URI)
	require.NoError(t, err)

	type held struct {
		status int
		host   string
		body   string
		err    error
	}
	// hold sends a request the instance answers with its host at once and then
	// holds until the request's context ends.
	hold := func(reqCtx context.Context) held {
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, baseURL+"/?hold=open", nil)
		if err != nil {
			return held{err: err}
		}
		req.Host = u.Host
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return held{err: err}
		}
		if resp.StatusCode != http.StatusOK {
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			return held{status: resp.StatusCode, body: string(body), err: err}
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		line, err := bufio.NewReader(resp.Body).ReadString('\n')
		return held{status: resp.StatusCode, host: strings.TrimSuffix(line, "\n"), err: err}
	}
	holdUntilCleanup := func() held {
		reqCtx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		h := hold(reqCtx)
		require.NoError(t, h.err)
		require.Equal(t, http.StatusOK, h.status, "body=%q", h.body)
		return h
	}

	firstCtx, releaseFirst := context.WithCancel(context.Background())
	t.Cleanup(releaseFirst)
	first := hold(firstCtx)
	require.NoError(t, first.err)
	require.Equal(t, http.StatusOK, first.status, "body=%q", first.body)
	second := holdUntilCleanup()
	assert.NotEqual(t, first.host, second.host, "two requests held at once run on two instances")

	third := make(chan held, 1)
	go func() {
		reqCtx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		third <- hold(reqCtx)
	}()
	releaseFirst()
	waited := <-third
	require.NoError(t, waited.err)
	require.Equal(t, http.StatusOK, waited.status, "a request beyond the instances' room waits for a place: body=%q", waited.body)
	assert.Equal(t, first.host, waited.host, "no instance beyond --max-instances")
}
