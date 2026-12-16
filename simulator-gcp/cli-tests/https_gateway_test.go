package gcp_cli_test

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/e6qu/sockerless-cloud/testutil/httpsgateway"
)

// suiteGateway is the repository's HTTPS gateway in front of the simulator,
// started once in TestMain. Clients that refuse a plain-HTTP coordinate reach
// the simulator through it: gcloud's IAM Service Account Credentials override
// must be an https URL, and a container engine speaks TLS to a registry.
var suiteGateway httpsGateway

type httpsGateway struct {
	process   *exec.Cmd
	port      int
	adminPort int
	// authorityFile holds the PEM of the authority the gateway issues its
	// certificates from, the root a client trusts.
	authorityFile string
	authority     []byte
}

// origin is the gateway's https://localhost site, which forwards to the
// simulator.
func (g httpsGateway) origin() string {
	return fmt.Sprintf("https://localhost:%d", g.port)
}

// startHTTPSGateway runs make/https-gateway/Caddyfile in front of the
// simulator at baseURL, its state under dir.
func startHTTPSGateway(dir string) (httpsGateway, error) {
	caddyBinary := os.Getenv("CADDY")
	if caddyBinary == "" {
		caddyBinary = "caddy"
	}
	resolved, err := exec.LookPath(caddyBinary)
	if err != nil {
		return httpsGateway{}, fmt.Errorf("the repository's HTTPS gateway is Caddy; %q must be executable: %w", caddyBinary, err)
	}
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		return httpsGateway{}, err
	}
	_, simPort, err := net.SplitHostPort(strings.TrimPrefix(baseURL, "http://"))
	if err != nil {
		return httpsGateway{}, fmt.Errorf("read the simulator's port out of %s: %w", baseURL, err)
	}

	// Caddy expects an empty data directory, which a killed run leaves behind.
	if err := os.RemoveAll(dir); err != nil {
		return httpsGateway{}, err
	}
	g := httpsGateway{}
	g.port, g.adminPort, err = httpsgateway.Hold()
	if err != nil {
		return httpsGateway{}, fmt.Errorf("hold the HTTPS gateway's ports: %w", err)
	}
	g.process = exec.Command(resolved, "run",
		"--config", filepath.Join(repoRoot, "make", "https-gateway", "Caddyfile"),
		"--adapter", "caddyfile")
	g.process.Env = append(os.Environ(),
		"XDG_DATA_HOME="+filepath.Join(dir, "data"),
		"XDG_CONFIG_HOME="+filepath.Join(dir, "config"),
		"SOCKERLESS_AWS_SIM_PORT=1",
		"SOCKERLESS_GCP_SIM_PORT="+simPort,
		"SOCKERLESS_AZURE_SIM_PORT=1",
		"SOCKERLESS_HTTPS_GATEWAY_DEFAULT_SIM_PORT="+simPort,
	)
	g.process.Stdout = os.Stdout
	if err := httpsgateway.Hand(g.process, g.port, g.adminPort); err != nil {
		g.stop()
		return httpsGateway{}, err
	}
	if err := httpsgateway.Start(g.process, os.Stderr); err != nil {
		g.stop()
		return httpsGateway{}, fmt.Errorf("start the HTTPS gateway: %w", err)
	}
	g.authorityFile = filepath.Join(dir, "data", "caddy", "pki", "authorities", "local", "root.crt")
	if g.authority, err = os.ReadFile(g.authorityFile); err != nil {
		g.stop()
		return httpsGateway{}, fmt.Errorf("the HTTPS gateway must publish the authority it issues from: %w", err)
	}
	return g, nil
}

func (g httpsGateway) stop() {
	if g.process != nil && g.process.Process != nil {
		_ = g.process.Process.Kill()
		_ = g.process.Wait()
	}
	httpsgateway.Release(g.port, g.adminPort)
}
