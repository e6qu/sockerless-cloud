package gcp_cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/baseimage"
	"github.com/e6qu/sockerless-cloud/testutil/gcpbootstrap"
	"github.com/e6qu/sockerless-cloud/testutil/heldports"
	"github.com/e6qu/sockerless-cloud/testutil/loopbacktls"
	"github.com/e6qu/sockerless-cloud/testutil/scratchimage"
	"github.com/e6qu/sockerless-cloud/testutil/simready"
)

var (
	baseURL            string
	grpcAddr           string // host:port of the sim's gRPC server (Bigtable data/admin + Cloud Logging)
	cbtPath            string // absolute path to an installed cbt binary (Bigtable data-plane CLI)
	simCmd             *exec.Cmd
	binaryPath         string
	evalImageName      string
	commandImageName   string
	httpProbeImageName string
	tmpDir             string

	project  = "test-project"
	location = "us-central1"

	// accessToken is the bootstrap service account's access token, which
	// gcloud minted and the suite's raw HTTP calls present; set once in
	// TestMain.
	accessToken string

	// grpcTLS is the certificate the simulator's gRPC port serves, issued in
	// TestMain.
	grpcTLS loopbacktls.Files
)

// activateBootstrapServiceAccount signs gcloud in as the simulator's bootstrap
// service account the way an operator activates a downloaded key: gcloud reads
// the credential file and mints its tokens at the file's token_uri, the
// simulator's token endpoint. It returns the access token gcloud prints, which
// the suite's raw HTTP calls present.
func activateBootstrapServiceAccount() (string, error) {
	keyFile := bootstrapKeyFile()
	if err := gcpbootstrap.WriteCredentialFile(keyFile, baseURL+"/token"); err != nil {
		return "", err
	}
	if out, err := gcloudCLI("auth", "activate-service-account", "--key-file="+keyFile).CombinedOutput(); err != nil {
		return "", fmt.Errorf("gcloud auth activate-service-account: %v\n%s", err, out)
	}
	out, err := gcloudCLI("auth", "print-access-token").Output()
	if err != nil {
		return "", fmt.Errorf("gcloud auth print-access-token: %v", err)
	}
	token := strings.TrimSpace(string(out))
	if token == "" {
		return "", fmt.Errorf("gcloud auth print-access-token printed nothing")
	}
	return token, nil
}

// bootstrapKeyFile is where TestMain writes the bootstrap service account's
// key, the credential gcloud and cbt read.
func bootstrapKeyFile() string {
	return filepath.Join(tmpDir, "bootstrap-key.json")
}

// cliWorkloadImage is the base image this suite runs as a container workload
// and builds from. It is served from mirror.gcr.io, which is a registry CI
// warms from a cached tarball — scripts/base-images-for.sh derives that set by
// scanning these sources for its references — while Docker Hub is not warmed
// and caps anonymous pulls.
const cliWorkloadImage = "mirror.gcr.io/library/alpine:3.20"

// pullWorkloadImage acquires the image before m.Run, with retries, and fails
// the run when it cannot. Fetching it lazily instead leaves the pull to happen
// inside a timed test, where a slow or throttled registry surfaces as a
// workload that never started rather than as a pull error.
func pullWorkloadImage(image string) {
	if err := baseimage.Ensure(image); err != nil {
		log.Fatalf("Failed to pull %s: %v", image, err)
	}
}

// clearAmbientGcloudAuthAndProxy drops the gcloud settings a host environment
// may carry: gcloud prefers CLOUDSDK_AUTH_ACCESS_TOKEN to the activated
// account, and CLOUDSDK_PROXY_* to the HTTP_PROXY the harness sets.
func clearAmbientGcloudAuthAndProxy() {
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name == "CLOUDSDK_AUTH_ACCESS_TOKEN" || strings.HasPrefix(name, "CLOUDSDK_PROXY_") {
			os.Unsetenv(name)
		}
	}
}

func TestMain(m *testing.M) {
	// A simulator this process starts must not outlive it. The cleanup
	// below stops each one, and a killed `go test` never reaches it — so
	// the simulator watches this pid and exits when it goes. Set here
	// rather than at each start: every one of them inherits os.Environ().
	os.Setenv("SOCKERLESS_PARENT_PID", strconv.Itoa(os.Getpid()))
	clearAmbientGcloudAuthAndProxy()
	// Use the host gcloud when present; otherwise install a pinned Google Cloud
	// CLI release into a temp dir so the suite runs unconditionally instead of
	// skipping. Mirrors the AWS cli-tests install-or-fail approach — a required
	// tool is installed by the harness, never skipped when absent.
	gcloudPath, err := exec.LookPath("gcloud")
	if err != nil {
		gcloudPath = installGcloudCLI()
	}
	if out, err := exec.Command(gcloudPath, "version").CombinedOutput(); err != nil {
		log.Fatalf("gcloud CLI is not runnable after setup: %v\n%s", err, out)
	}
	installGcloudComponents(gcloudPath, "alpha", "beta")

	pullWorkloadImage(cliWorkloadImage)
	// Every Memorystore instance and cluster the suite creates runs a real
	// Redis engine: REDIS_7_0 is the instance default and clusters run 7.2.
	pullWorkloadImage("mirror.gcr.io/library/redis:7.0-alpine")
	pullWorkloadImage("mirror.gcr.io/library/redis:7.2-alpine")

	// Build simulator
	// Each suite builds the simulator it runs into a path of its own. The
	// three suites share one working tree, so a single `../simulator-gcp`
	// would have one suite's `go build -o` overwrite the binary another is
	// executing the moment they run at the same time.
	binaryPath, _ = filepath.Abs("../.build/cli-tests/simulator-gcp")
	if err := os.MkdirAll(filepath.Dir(binaryPath), 0o755); err != nil {
		log.Fatalf("Failed to create simulator build dir: %v", err)
	}
	simDir, _ := filepath.Abs("..")
	build := exec.Command("go", "build", "-o", binaryPath, ".")
	build.Dir = simDir
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		log.Fatalf("Failed to build simulator: %v\n%s", err, out)
	}

	workloadPlatform := scratchimage.NativePlatform()

	evalDir, _ := filepath.Abs("../../testdata/eval-arithmetic")
	evalImageName = "sockerless-eval-arithmetic:gcp-cli"
	if err := scratchimage.Build(evalImageName, evalDir, "eval-arithmetic", workloadPlatform, ""); err != nil {
		log.Fatal(err)
	}

	commandDir, _ := filepath.Abs("../../testdata/container-command")
	commandImageName = "sockerless-container-command:gcp-cli"
	if err := scratchimage.Build(commandImageName, commandDir, "container-command", workloadPlatform, ""); err != nil {
		log.Fatal(err)
	}

	probeDir, _ := filepath.Abs("../../testdata/http-localhost-probe")
	httpProbeImageName = "sockerless-http-localhost-probe:gcp-cli"
	if err := scratchimage.Build(httpProbeImageName, probeDir, "http-localhost-probe", workloadPlatform, ""); err != nil {
		log.Fatal(err)
	}

	port, err := heldports.TCP(":0")
	if err != nil {
		log.Fatalf("Failed to hold the HTTP port: %v", err)
	}
	grpcPort, err := heldports.TCP(":0")
	if err != nil {
		log.Fatalf("Failed to hold the gRPC port: %v", err)
	}

	// The gRPC port serves TLS, the only transport Google's client libraries
	// send credentials over, with a certificate from an authority of the
	// suite's own that cbt trusts through -cert-file.
	grpcTLSDir, err := os.MkdirTemp("", "gcp-cli-grpc-tls-*")
	if err != nil {
		log.Fatalf("Failed to create the gRPC certificate directory: %v", err)
	}
	grpcTLS, err = loopbacktls.Write(grpcTLSDir)
	if err != nil {
		log.Fatalf("Failed to issue the gRPC port's certificate: %v", err)
	}

	// Start simulator
	simCmd = exec.Command(binaryPath)
	simCmd.Env = append(os.Environ(),
		fmt.Sprintf("SIM_LISTEN_ADDR=:%d", port),
		fmt.Sprintf("SIM_GCP_GRPC_PORT=%d", grpcPort),
		"SIM_GCP_GRPC_TLS_CERT="+grpcTLS.Cert,
		"SIM_GCP_GRPC_TLS_KEY="+grpcTLS.Key,
	)
	simCmd.Stdout = os.Stdout
	if err := heldports.Hand(simCmd, port, grpcPort); err != nil {
		log.Fatalf("Failed to hand the simulator its ports: %v", err)
	}
	if err := simready.Start(simCmd, os.Stderr); err != nil {
		simCmd.Process.Kill()
		log.Fatalf("Simulator did not become healthy: %v", err)
	}

	baseURL = fmt.Sprintf("http://127.0.0.1:%d", port)
	grpcAddr = fmt.Sprintf("127.0.0.1:%d", grpcPort)

	// Create tmp dir
	tmpDir, _ = filepath.Abs("tmp")
	os.MkdirAll(tmpDir, 0755)

	gateway, gatewayErr := startHTTPSGateway(filepath.Join(tmpDir, "https-gateway"))
	if gatewayErr != nil {
		simCmd.Process.Kill()
		log.Fatalf("Failed to start the HTTPS gateway: %v", gatewayErr)
	}
	suiteGateway = gateway

	var tokenErr error
	accessToken, tokenErr = activateBootstrapServiceAccount()
	if tokenErr != nil {
		suiteGateway.stop()
		simCmd.Process.Kill()
		log.Fatalf("Failed to sign gcloud in as the bootstrap service account: %v", tokenErr)
	}

	// Install the Bigtable data-plane CLI (cbt) into the tmp dir. cbt is the
	// canonical Bigtable data-plane adaptor (gcloud bigtable is admin-only),
	// required by TestBigtableCLI_DataPlane_cbt. Installing it here (rather
	// than skip-if-absent) keeps the test deterministic: every CLI test run
	// exercises the gRPC data plane through a second real adaptor. The
	// `pkg@version` form of go install does not modify this module's go.mod.
	cbtDir := filepath.Join(tmpDir, "bin")
	os.MkdirAll(cbtDir, 0755)
	installCBT(cbtDir)

	// Create the project the suite addresses, as a user does before working in
	// it; gcloud waits on the create operation.
	if out, err := gcloudCLI("projects", "create", project, "--organization="+cliOrganizationID, "--format=json").CombinedOutput(); err != nil {
		suiteGateway.stop()
		simCmd.Process.Kill()
		log.Fatalf("Failed to create project %s: %v\n%s", project, err, out)
	}
	// The tests that impersonate a service account need the Service Account
	// Token Creator role, which no basic role carries, Owner included.
	if out, err := gcloudCLI("organizations", "add-iam-policy-binding", cliOrganizationID,
		"--member=serviceAccount:"+gcpbootstrap.Email, "--role=roles/iam.serviceAccountTokenCreator").CombinedOutput(); err != nil {
		suiteGateway.stop()
		simCmd.Process.Kill()
		log.Fatalf("Failed to grant the bootstrap account the Service Account Token Creator role: %v\n%s", err, out)
	}
	// Enable the APIs the suite drives, as a user does on a new project before
	// using them: gcloud reads a service's state before some commands and
	// offers to enable it, and Service Usage reports a never-enabled service
	// DISABLED. A batch enables at most 20 services.
	for _, batch := range [][]string{
		{"apigateway.googleapis.com", "artifactregistry.googleapis.com", "bigquery.googleapis.com",
			"bigtableadmin.googleapis.com", "cloudbilling.googleapis.com", "cloudbuild.googleapis.com",
			"cloudfunctions.googleapis.com", "cloudkms.googleapis.com", "cloudresourcemanager.googleapis.com",
			"compute.googleapis.com", "dataflow.googleapis.com", "dns.googleapis.com",
			"eventarc.googleapis.com", "firestore.googleapis.com", "iam.googleapis.com",
			"iamcredentials.googleapis.com", "logging.googleapis.com", "pubsub.googleapis.com"},
		{"redis.googleapis.com", "run.googleapis.com", "secretmanager.googleapis.com",
			"spanner.googleapis.com", "sqladmin.googleapis.com", "storage.googleapis.com",
			"vpcaccess.googleapis.com", "cloudscheduler.googleapis.com", "cloudtasks.googleapis.com"},
	} {
		if out, err := gcloudCLI(append([]string{"services", "enable"}, batch...)...).CombinedOutput(); err != nil {
			suiteGateway.stop()
			simCmd.Process.Kill()
			log.Fatalf("Failed to enable the suite's services on %s: %v\n%s", project, err, out)
		}
	}

	code := m.Run()

	suiteGateway.stop()
	simCmd.Process.Kill()
	simCmd.Wait()
	os.RemoveAll(tmpDir)
	os.RemoveAll(grpcTLSDir)
	for _, dir := range provisionedToolDirs {
		os.RemoveAll(dir)
	}
	os.Exit(code)
}

// installCBT builds the Bigtable data-plane CLI (cbt) into binDir and sets
// cbtPath to the resulting executable. cbt is the canonical Bigtable data-plane
// adaptor (gcloud bigtable is admin-only) — installing it here keeps the
// data-plane CLI test unconditional. Fatals on failure (no skip, no fallback):
// the install is a hard requirement, not best-effort.
func installCBT(binDir string) {
	binExe := "cbt"
	if runtime.GOOS == "windows" {
		binExe = "cbt.exe"
	}
	cbtPath = filepath.Join(binDir, binExe)
	// Already installed in a prior run that reused tmp/.
	if _, err := os.Stat(cbtPath); err == nil {
		return
	}
	// v1.13.0 is the last release of cloud.google.com/go/bigtable that still
	// ships cmd/cbt; later versions moved it out of the module.
	//
	// The install reaches the module proxy and the checksum database, and both
	// fail from time to time in a way that has nothing to do with this
	// repository: a run failed with "sum.golang.org/tile/8/0/112: stream
	// error: INTERNAL_ERROR; received from peer" and took the whole pull
	// request red with it. So the fetch is attempted a few times before it is
	// believed. This is not a fallback -- nothing else is installed, nothing is
	// skipped, and a persistent failure still stops the suite -- it only keeps
	// one flaky read of a public server from being reported as a defect here.
	var buf bytes.Buffer
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		buf.Reset()
		install := exec.Command("go", "install", "cloud.google.com/go/bigtable/cmd/cbt@v1.13.0")
		install.Env = append(os.Environ(), "GOBIN="+binDir, "GOWORK=off")
		install.Stdout = &buf
		install.Stderr = &buf
		if err = install.Run(); err == nil {
			break
		}
		log.Printf("go install cbt attempt %d/3 failed: %v\n%s", attempt, err, buf.String())
		if attempt < 3 {
			time.Sleep(time.Duration(attempt) * 5 * time.Second)
		}
	}
	if err != nil {
		log.Fatalf("go install cbt failed (required for Bigtable data-plane CLI test): %v\n%s", err, buf.String())
	}
	if _, err := os.Stat(cbtPath); err != nil {
		log.Fatalf("go install cbt reported success but %s is missing: %v\n%s", cbtPath, err, buf.String())
	}
}

// installGcloudCLI downloads a pinned Google Cloud CLI release, extracts it into
// a temp dir, prepends its bin directory to PATH, and returns the gcloud binary
// path. Called from TestMain when gcloud is absent (a fresh checkout, a CI image
// without it) so the CLI suite runs instead of skipping — the same install-or-
// fail contract the AWS cli-tests use for the aws CLI. Fatals loudly if the
// install itself fails; never a skip, never a fallback.
// provisionedToolDirs are the directories the harness installed tools into,
// which it removes when the suite ends.
var provisionedToolDirs []string

func installGcloudCLI() string {
	// Pinned Google Cloud CLI release. The versioned archive keeps the install
	// deterministic across runs; bump this constant to move to a newer release.
	const version = "590.0.0"

	var arch string
	switch runtime.GOARCH {
	case "amd64":
		arch = "x86_64"
	case "arm64":
		arch = "arm"
	default:
		log.Fatalf("Unsupported architecture for automatic gcloud install: %s", runtime.GOARCH)
	}

	var osName string
	switch runtime.GOOS {
	case "linux", "darwin":
		osName = runtime.GOOS
	default:
		log.Fatalf("Unsupported OS for automatic gcloud install: %s", runtime.GOOS)
	}

	binDir, err := os.MkdirTemp("", "sockerless-gcloud-cli-*")
	if err != nil {
		log.Fatalf("Failed to create gcloud CLI install dir: %v", err)
	}
	provisionedToolDirs = append(provisionedToolDirs, binDir)

	archive := fmt.Sprintf("google-cloud-cli-%s-%s-%s.tar.gz", version, osName, arch)
	dlURL := "https://dl.google.com/dl/cloudsdk/channels/rapid/downloads/" + archive
	tarball := filepath.Join(binDir, archive)
	// curl retries the transfer itself for the same reason the cbt install
	// does: a single failed read of a public download server is not a fact
	// about this repository, and a persistent one still stops the suite.
	if out, err := exec.Command("curl", "-fsSL", "--retry", "3", "--retry-delay", "5",
		"--retry-connrefused", "-o", tarball, dlURL).CombinedOutput(); err != nil {
		log.Fatalf("Failed to download gcloud CLI (%s): %v\n%s", dlURL, err, out)
	}
	if out, err := exec.Command("tar", "-xzf", tarball, "-C", binDir).CombinedOutput(); err != nil {
		log.Fatalf("Failed to extract gcloud CLI: %v\n%s", err, out)
	}

	// The archive extracts to google-cloud-sdk/ with the launcher at bin/gcloud;
	// the bundled Python interpreter makes bin/gcloud runnable without running
	// install.sh.
	gcloudBin := filepath.Join(binDir, "google-cloud-sdk", "bin", "gcloud")
	if _, err := os.Stat(gcloudBin); err != nil {
		log.Fatalf("gcloud binary not found after install at %s: %v", gcloudBin, err)
	}

	// Prepend to PATH so gcloudCLI() picks it up.
	os.Setenv("PATH", filepath.Dir(gcloudBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	return gcloudBin
}

// installGcloudComponents installs the release tracks the suite's commands
// name before any test runs. A gcloud missing one installs it on the first
// command that names it, and that download then runs against a test's
// per-command budget, concurrently with every other parallel test doing the
// same. The component manager records each installed component as
// `.install/<id>.manifest` under the SDK root.
func installGcloudComponents(gcloudPath string, components ...string) {
	out, err := exec.Command(gcloudPath, "info", "--format=value(installation.sdk_root)").Output()
	if err != nil {
		log.Fatalf("gcloud info failed: %v", err)
	}
	sdkRoot := strings.TrimSpace(string(out))
	var missing []string
	for _, c := range components {
		if _, err := os.Stat(filepath.Join(sdkRoot, ".install", c+".manifest")); err != nil {
			missing = append(missing, c)
		}
	}
	if len(missing) == 0 {
		return
	}
	args := append(append([]string{"components", "install"}, missing...), "--quiet")
	if out, err := exec.Command(gcloudPath, args...).CombinedOutput(); err != nil {
		log.Fatalf("Failed to install gcloud components %v: %v\n%s", missing, err, out)
	}
}

// gcloudCLI creates a gcloud command with config isolation and endpoint overrides.
//
// Eventarc and Cloud Build both publish `/v1/projects/{p}/locations/{l}/triggers`,
// and Google tells them apart by host. Their coordinates are therefore their own
// hosts, `eventarc.googleapis.com` and `cloudbuild.googleapis.com`, and gcloud's
// HTTP proxy setting delivers those requests to the simulator with the Host a
// real gcloud sends. The loopback coordinates bypass the proxy: bq, which runs
// with this environment, tunnels every proxied request with CONNECT.
func gcloudCLI(args ...string) *exec.Cmd {
	cmd := exec.Command("gcloud", args...)
	cmd.Env = append(os.Environ(),
		"CLOUDSDK_CONFIG="+filepath.Join(tmpDir, "gcloud-config"),
		"CLOUDSDK_CORE_PROJECT="+project,
		"CLOUDSDK_CORE_DISABLE_PROMPTS=1",
		// gcloud mints at the key file's token_uri, but the token bq asks
		// gcloud for comes from auth/token_host, so both name the simulator.
		"CLOUDSDK_AUTH_TOKEN_HOST="+baseURL+"/token",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_DNS="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_APIGATEWAY="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_API_GATEWAY="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDBUILD="+cloudBuildEndpoint,
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDRESOURCEMANAGER="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDBILLING="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_IAM="+baseURL+"/",
		// gcloud refuses an IAM Service Account Credentials override that is
		// not https, so impersonation reaches the simulator through the
		// gateway. gcloud's sessions trust the gateway's authority through
		// core/custom_ca_certs_file; google-auth mints an impersonated ID
		// token on a session of its own, which reads REQUESTS_CA_BUNDLE.
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_IAMCREDENTIALS="+suiteGateway.origin()+"/",
		"CLOUDSDK_CORE_CUSTOM_CA_CERTS_FILE="+suiteGateway.authorityFile,
		"REQUESTS_CA_BUNDLE="+suiteGateway.authorityFile,
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_PUBSUB="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_LOGGING="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDFUNCTIONS="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_RUN="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_SERVICEUSAGE="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDQUOTAS="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_SECRETMANAGER="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDKMS="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_VPCACCESS="+vpcAccessEndpoint,
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDSCHEDULER="+cloudSchedulerEndpoint,
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_CLOUDTASKS="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_COMPUTE="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_ARTIFACTREGISTRY="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_EVENTARC="+eventarcEndpoint,
		"HTTP_PROXY="+baseURL,
		"NO_PROXY=127.0.0.1,localhost",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_STORAGE="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_BIGQUERY="+baseURL+"/bigquery/v2/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_FIRESTORE="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_REDIS="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_SQL="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_SPANNER="+spannerEndpoint,
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_DATAFLOW="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_BIGTABLE="+baseURL+"/",
		"CLOUDSDK_API_ENDPOINT_OVERRIDES_BIGTABLEADMIN="+baseURL+"/",
	)
	return cmd
}

// The service hosts gcloudCLI reaches through the simulator as its HTTP proxy:
// services that publish one path, which Google tells apart by host.
const (
	eventarcEndpoint   = "http://eventarc.googleapis.com/"
	cloudBuildEndpoint = "http://cloudbuild.googleapis.com/"
	vpcAccessEndpoint  = "http://vpcaccess.googleapis.com/"
	// Cloud Scheduler's jobs.get shares its URI with a Cloud Run Admin v1 verb.
	cloudSchedulerEndpoint = "http://cloudscheduler.googleapis.com/"
	// Cloud SQL Admin publishes Spanner's /v1/projects/{p}/instances paths.
	spannerEndpoint = "http://spanner.googleapis.com/"
)

// gcloudSAActivatedCLI creates a gcloud command bound to an isolated config
// dir and carrying no pre-minted access token, so the credentials stored in
// that config — the service account activated from a minted key file — are
// what authenticate. The simulator coordinates come from the config's own
// properties, which the test sets with the same `gcloud config set` commands
// the GCP console's post-mint CLI panel prints (api_endpoint_overrides/iam
// and auth/token_host) — proving that printed usage verbatim.
func gcloudSAActivatedCLI(configDir string, args ...string) *exec.Cmd {
	cmd := exec.Command("gcloud", args...)
	cmd.Env = append(os.Environ(),
		"CLOUDSDK_CONFIG="+configDir,
		"CLOUDSDK_CORE_PROJECT="+project,
		"CLOUDSDK_CORE_DISABLE_PROMPTS=1",
	)
	return cmd
}

// httpDo performs a direct HTTP request to the simulator REST API.
// Used when gcloud commands don't support endpoint overrides well.
func httpDo(method, url string, body string) (*http.Response, error) {
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		return nil, err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	// The data plane verifies an OAuth2 access token on every request, so these
	// raw HTTP calls present the token gcloud minted for the bootstrap account.
	req.Header.Set("Authorization", "Bearer "+accessToken)
	return http.DefaultClient.Do(req)
}

func httpDoJSON(t *testing.T, method, url, body string) string {
	t.Helper()
	resp, err := httpDo(method, url, body)
	if err != nil {
		t.Fatalf("HTTP request failed: %v", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		t.Fatalf("HTTP %d: %s", resp.StatusCode, string(data))
	}
	return string(data)
}

// runCLI runs a command that must succeed and returns what it wrote to stdout.
//
// gcloud writes its status lines ("Created [URL].", "WARNING: ...") and its
// interpreter's own warnings to stderr, and a caller that parses the result as
// JSON or compares it to a payload must not receive them (BUG-3001). stderr is
// still reported when the command fails.
func runCLI(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()

	const perCmdTimeout = 30 * time.Second

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		t.Fatalf("CLI command failed to start: %v\nCommand: %s", err, strings.Join(cmd.Args, " "))
	}

	// Kill the process if it has not exited within the per-command budget.
	// This prevents a single hanging gcloud call from consuming the whole
	// suite timeout and masking the actual failure in the error message.
	timer := time.AfterFunc(perCmdTimeout, func() {
		_ = cmd.Process.Kill()
	})
	defer timer.Stop()

	if err := cmd.Wait(); err != nil {
		t.Fatalf("CLI command failed: %v\nCommand: %s\nStdout: %s\nStderr: %s",
			err, strings.Join(cmd.Args, " "), stdout.String(), stderr.String())
	}
	return stdout.String()
}

// parseJSON decodes the JSON payload a command wrote to stdout into target.
//
// It used to search the output for the first delimiter from which the rest
// parsed, because gcloud's status text ("Created [URL].") arrived in front of
// the payload. That text is gcloud's stderr, which runCLI no longer returns,
// so the whole output is the payload and anything else in it is a fault to
// report rather than skip.
func parseJSON(t *testing.T, data string, target any) {
	t.Helper()
	if err := json.Unmarshal([]byte(data), target); err != nil {
		t.Fatalf("Failed to parse JSON into %T: %v\nData: %s", target, err, data)
	}
}

// parseDescribedResource decodes the one resource a `gcloud ... describe
// --format=json` printed, whichever way the client rendered it. Some Compute
// Engine collections render a described resource as a one-element list rather
// than as an object, and which ones do has changed between releases: a describe
// that prints an object under Google Cloud SDK 566 prints a one-element list
// under the 2026.08 components CI installs. Both renderings say the same thing,
// that exactly one resource was described. No resource, or more than one, still
// fails — this decodes a single describe rather than leniently parsing whatever
// arrived.
func parseDescribedResource(t *testing.T, data string, target any) {
	t.Helper()
	trimmed := strings.TrimSpace(data)
	if strings.HasPrefix(trimmed, "{") {
		if err := json.Unmarshal([]byte(trimmed), target); err != nil {
			t.Fatalf("Failed to parse described resource into %T: %v\nData: %s", target, err, data)
		}
		return
	}
	var rendered []json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &rendered); err != nil {
		t.Fatalf("Failed to parse describe output as an object or a list: %v\nData: %s", err, data)
	}
	if len(rendered) != 1 {
		t.Fatalf("A describe names one resource, so it renders one; got %d.\nData: %s", len(rendered), data)
	}
	if err := json.Unmarshal(rendered[0], target); err != nil {
		t.Fatalf("Failed to parse described resource into %T: %v\nData: %s", target, err, data)
	}
}

// grantProjectRole binds member to role on the suite's project.
func grantProjectRole(t *testing.T, member, role string) {
	t.Helper()
	addProjectPolicyBinding(t, project, "--member="+member, "--role="+role, "--condition=None", "--format=json")
}

// addProjectPolicyBinding runs `gcloud projects add-iam-policy-binding`,
// which read-modify-writes the project's whole policy and does not retry a
// conflict itself. Parallel tests share the project's policy, so a write can
// meet a stale etag; Cloud IAM's ABORTED answer asks the caller to retry the
// whole read-modify-write with exponential backoff, and this does.
func addProjectPolicyBinding(t *testing.T, projectID string, flags ...string) string {
	t.Helper()
	const attempts = 8
	backoff := 100 * time.Millisecond
	for attempt := 1; ; attempt++ {
		cmd := gcloudCLI(append([]string{"projects", "add-iam-policy-binding", projectID}, flags...)...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Start(); err != nil {
			t.Fatalf("CLI command failed to start: %v\nCommand: %s", err, strings.Join(cmd.Args, " "))
		}
		timer := time.AfterFunc(30*time.Second, func() { _ = cmd.Process.Kill() })
		err := cmd.Wait()
		timer.Stop()
		if err == nil {
			return stdout.String()
		}
		if attempt == attempts || !strings.Contains(stderr.String(), "There were concurrent policy changes") {
			t.Fatalf("CLI command failed: %v\nCommand: %s\nStdout: %s\nStderr: %s",
				err, strings.Join(cmd.Args, " "), stdout.String(), stderr.String())
		}
		time.Sleep(backoff + time.Duration(rand.Int64N(int64(backoff))))
		backoff *= 2
	}
}
