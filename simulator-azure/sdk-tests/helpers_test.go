package azure_sdk_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/baseimage"
	"github.com/e6qu/sockerless-cloud/testutil/simready"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/cloud"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	azruntime "github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/e6qu/sockerless-cloud/testutil/heldports"
	"github.com/e6qu/sockerless-cloud/testutil/scratchimage"
	"github.com/stretchr/testify/require"
)

// simTenantID is the tenant the simulator presents; the token endpoint accepts
// any tenant in the path, and this value matches the identifier the Terraform
// and CLI harnesses use so all three clients acquire tokens from the same
// /{tenant}/oauth2/v2.0/token route.
const simTenantID = "11111111-1111-1111-1111-111111111111"

// simARMBearer is a real, simulator-minted Azure Resource Manager access token
// in "Bearer <jwt>" form, acquired once in TestMain through the OAuth2
// client_credentials grant. Direct HTTP tests — those that build requests by
// hand rather than through an SDK client's credential — send it as their
// Authorization header so the simulator's ARM bearer verification accepts them.
var simARMBearer string

// simKVBearer is the same principal's access token for Azure Key Vault (scope
// https://vault.azure.net/.default) in "Bearer <jwt>" form, which hand-built
// Key Vault data-plane requests send.
var simKVBearer string

// simCallerObjectID is the object ID of the principal the test credential
// signs in as, read from its token's oid claim; a vault grants it data-plane
// access through an access policy or a role assignment naming this ID.
var simCallerObjectID string

var (
	baseURL            string
	simCmd             *exec.Cmd
	binaryPath         string
	evalImageName      string // Docker image containing eval-arithmetic binary
	httpProbeImageName string // Docker image containing localhost probe/server binary
	commandImageName   string // Docker image containing container-command binary
	// servingImageName is container-command with an image CMD that serves
	// "from-image-cmd" on port 80, for a site that sets no startup command.
	servingImageName string
	sbAMQPEndpoint   string
	ctx              = context.Background()
	subscriptionID   = "00000000-0000-0000-0000-000000000001"

	// simAzureDNSAddr is the simulator's DNS front (SIM_AZURE_DNS_LISTEN_ADDR).
	// Tests that dial a resource by its advertised hostname — a PostgreSQL
	// flexible server's fullyQualifiedDomainName — resolve it here, the way a
	// deployment points its resolver at the simulator.
	simAzureDNSAddr string

	// azureFilesDataDir is where the simulator materializes every Azure Files
	// share: <dir>/<account>/<share>. It is the directory a Container Apps
	// workload's Volume{StorageType: AzureFile} bind-mounts, so it is where a
	// file written through the Files data plane has to land.
	azureFilesDataDir string
)

// clientCredential is the client-credentials grant against the simulator's token
// endpoint.
type clientCredential struct{}

// GetToken acquires a real access token from the simulator's token endpoint via
// the client_credentials grant, honoring the resource the SDK asks for. The
// returned token is a genuine RS256 JWT the simulator signed and can verify, so
// SDK-driven requests exercise the real acquire-then-authorize path against the
// ARM plane rather than a static placeholder string.
func (f *clientCredential) GetToken(_ context.Context, opts policy.TokenRequestOptions) (azcore.AccessToken, error) {
	scope := strings.Join(opts.Scopes, " ")
	if scope == "" {
		scope = "https://management.azure.com/.default"
	}
	token, expiry, err := fetchSimAccessToken(scope)
	if err != nil {
		return azcore.AccessToken{}, err
	}
	return azcore.AccessToken{Token: token, ExpiresOn: expiry}, nil
}

// fetchSimAccessToken performs an OAuth2 client_credentials grant against the
// simulator's token endpoint — the same request a real Azure AD service
// principal makes — and returns the minted access token and its expiry.
func fetchSimAccessToken(scope string) (string, time.Time, error) {
	return fetchSimAccessTokenInTenant(simTenantID, scope)
}

// fetchSimAccessTokenInTenant performs the same grant against one tenant's
// token endpoint.
func fetchSimAccessTokenInTenant(tenant, scope string) (string, time.Time, error) {
	form := url.Values{
		"grant_type":    {"client_credentials"},
		"client_id":     {"test-client-id"},
		"client_secret": {"test-client-secret"},
		"scope":         {scope},
	}
	resp, err := http.PostForm(baseURL+"/"+tenant+"/oauth2/v2.0/token", form)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("acquire simulator access token: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("read simulator token response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", time.Time{}, fmt.Errorf("simulator token endpoint returned %d: %s", resp.StatusCode, body)
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", time.Time{}, fmt.Errorf("parse simulator token response: %w", err)
	}
	if out.AccessToken == "" {
		return "", time.Time{}, fmt.Errorf("simulator token response carried no access_token: %s", body)
	}
	return out.AccessToken, time.Now().Add(time.Duration(out.ExpiresIn) * time.Second), nil
}

// jwtStringClaim reads one string claim from a JWT's payload.
func jwtStringClaim(token, name string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("decode token payload: %w", err)
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", fmt.Errorf("parse token payload: %w", err)
	}
	value, _ := claims[name].(string)
	if value == "" {
		return "", fmt.Errorf("token carries no %s claim", name)
	}
	return value, nil
}

func clientOpts() *arm.ClientOptions {
	return &arm.ClientOptions{
		ClientOptions: azcore.ClientOptions{
			Cloud: cloud.Configuration{
				Services: map[cloud.ServiceName]cloud.ServiceConfiguration{
					cloud.ResourceManager: {
						Endpoint: baseURL,
						Audience: "https://management.azure.com/",
					},
				},
			},
			InsecureAllowCredentialWithHTTP: true,
		},
	}
}

// awaitARMOperation drives a long-running operation a hand-built request
// started to completion with azcore's own poller, which follows the
// Azure-AsyncOperation or Location the response names on the cadence its
// Retry-After sets, and returns the operation's result. resp's body must be
// unread.
func awaitARMOperation[T any](t *testing.T, resp *http.Response) T {
	t.Helper()
	client, err := arm.NewClient("sdk-tests", "v0.0.0", &clientCredential{}, clientOpts())
	require.NoError(t, err)
	poller, err := azruntime.NewPoller[T](resp, client.Pipeline(), nil)
	require.NoError(t, err)
	result, err := poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	return result
}

// simShutdownGrace bounds the orderly shutdown SIGTERM starts, in which the
// simulator tears down every network namespace and interface it realized.
const simShutdownGrace = 60 * time.Second

func TestMain(m *testing.M) {
	// A simulator this process starts must not outlive it. The cleanup
	// below stops each one, and a killed `go test` never reaches it — so
	// the simulator watches this pid and exits when it goes. Set here
	// rather than at each start: every one of them inherits os.Environ().
	os.Setenv("SOCKERLESS_PARENT_PID", strconv.Itoa(os.Getpid()))
	// Each suite builds the simulator it runs into a path of its own. The
	// three suites share one working tree, so a single `../simulator-azure`
	// would have one suite's `go build -o` overwrite the binary another is
	// executing the moment they run at the same time.
	binaryPath, _ = filepath.Abs("../.build/sdk-tests/simulator-azure")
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

	// The workload images are tagged for this suite alone. A container image
	// tag is a single global name in the one engine the machine runs, and every
	// cloud's suite builds workloads from the same testdata; sharing one tag
	// makes two suites running at once clobber each other's image mid-run, and
	// the loser's container start fails with "No such image" for a workload its
	// own TestMain built.
	evalDir, _ := filepath.Abs("../../testdata/eval-arithmetic")
	evalImageName = "sockerless-eval-arithmetic:azure-sdk"
	if err := scratchimage.Build(evalImageName, evalDir, "eval-arithmetic", workloadPlatform, ""); err != nil {
		log.Fatal(err)
	}

	probeDir, _ := filepath.Abs("../../testdata/http-localhost-probe")
	httpProbeImageName = "sockerless-http-localhost-probe:azure-sdk"
	if err := scratchimage.Build(httpProbeImageName, probeDir, "http-localhost-probe", workloadPlatform, ""); err != nil {
		log.Fatal(err)
	}

	commandDir, _ := filepath.Abs("../../testdata/container-command")
	commandImageName = "sockerless-container-command:azure-sdk"
	if err := scratchimage.Build(commandImageName, commandDir, "container-command", workloadPlatform, ""); err != nil {
		log.Fatal(err)
	}
	servingImageName = "sockerless-container-command-serving:azure-sdk"
	if err := scratchimage.Build(servingImageName, commandDir, "container-command", workloadPlatform, `["serve", "80", "from-image-cmd"]`); err != nil {
		log.Fatal(err)
	}

	// The flexible-server data plane boots a real engine from this image at
	// first connection. Pulling it inside the timed test made a live registry
	// a flaky dependency of the engine lifecycle; fetching it here, with
	// retries, removes that race.
	if testRunSelects("TestAzurePGFlexibleServer_BackupCapturesDataAndRestoreReturnsToIt") {
		pullImageBeforeRun("mirror.gcr.io/library/postgres:16-alpine")
	}
	// A cache reports Succeeded once its Redis engine answers; every cache
	// the Redis tests create starts one.
	for _, name := range []string{"TestRedis_CacheServesItsHostName", "TestRedis_CreateGetListLifecycle", "TestRedis_KeysAndReboot", "TestRedis_DataActions", "TestRedis_CheckNameAvailability"} {
		if testRunSelects(name) {
			pullImageBeforeRun("mirror.gcr.io/library/redis:6.0-alpine")
			break
		}
	}

	// The App Service platform images the built-in-stack web apps run. The
	// simulator pulls a missing one inside the site's start-time limit, as the
	// platform does; fetching them here keeps a cold registry transfer out of
	// the timed request.
	if testRunSelects("TestSDK_WebApps_NodeStackRunsTheDeployedContent") {
		pullImageBeforeRun("mcr.microsoft.com/appsvc/node:20-lts_20260904.5.tuxprod")
	}
	if testRunSelects("TestSDK_WebApps_PythonStackRunsFromPackage") {
		pullImageBeforeRun("mcr.microsoft.com/appsvc/python:3.12_20260910.5.tuxprod")
	}
	if testRunSelects("TestSDK_FunctionApps_NodeHostRunsTheDeployedFunctions") {
		pullImageBeforeRun(functionsHostNodeImage)
	}

	port, err := heldports.TCP(":0")
	if err != nil {
		log.Fatalf("Failed to hold the simulator's port: %v", err)
	}
	installAzureSDKTestResolver(port)

	amqpPort, err := heldports.TCP(":0")
	if err != nil {
		log.Fatalf("Failed to hold the Service Bus AMQP port: %v", err)
	}
	sbAMQPEndpoint = fmt.Sprintf("127.0.0.1:%d", amqpPort)

	// The simulator serves the DNS front on UDP and TCP at one port.
	dnsPort, err := heldports.TCPUDP("127.0.0.1")
	if err != nil {
		log.Fatalf("Failed to hold the DNS port: %v", err)
	}
	simAzureDNSAddr = fmt.Sprintf("127.0.0.1:%d", dnsPort)

	certDir, err := os.MkdirTemp("", "sockerless-servicebus-amqp-tls-*")
	if err != nil {
		log.Fatalf("Failed to create Service Bus AMQP cert dir: %v", err)
	}
	certPath, keyPath := writeServiceBusAMQPCert(certDir)

	simCmd = exec.Command(binaryPath)
	advertisedEndpoints := fmt.Sprintf(
		`{"storage":{"blob":"http://{account}.blob.shim.localhost:%d/","file":"http://{account}.file.shim.localhost:%d/","queue":"http://{account}.queue.shim.localhost:%d/","table":"http://{account}.table.shim.localhost:%d/","web":"http://{account}.web.shim.localhost:%d/","dfs":"http://{account}.dfs.shim.localhost:%d/"},"keyVault":"https://{vault}.vault.shim.localhost:%d/","serviceBus":"https://{namespace}.servicebus.shim.localhost:%d/","acr":"http://{name}.azurecr.shim.localhost:%d/","appServiceScm":"http://{name}.scm.shim.localhost:%d/"}`,
		port, port, port, port, port, port, port, port, port, port)
	azureFilesDataDir, err = os.MkdirTemp("", "sockerless-sim-azure-files-*")
	if err != nil {
		log.Fatalf("Failed to create Azure Files data dir: %v", err)
	}

	simCmd.Env = append(os.Environ(),
		fmt.Sprintf("SIM_LISTEN_ADDR=:%d", port),
		fmt.Sprintf("SIM_AZURE_FILES_DATA_DIR=%s", azureFilesDataDir),
		fmt.Sprintf("SIM_SERVICEBUS_AMQP_LISTEN_ADDR=:%d", amqpPort),
		fmt.Sprintf("SIM_SERVICEBUS_AMQP_TLS_CERT=%s", certPath),
		fmt.Sprintf("SIM_SERVICEBUS_AMQP_TLS_KEY=%s", keyPath),
		"SIM_AZURE_ARM_EXTERNAL_DATA_PLANE_URLS_JSON="+advertisedEndpoints,
		"SIM_AZURE_DNS_LISTEN_ADDR="+simAzureDNSAddr,
	)
	simCmd.Stdout = os.Stdout
	if err := heldports.Hand(simCmd, port, amqpPort, dnsPort); err != nil {
		log.Fatalf("Failed to hand the simulator its ports: %v", err)
	}
	if err := simready.Start(simCmd, os.Stderr); err != nil {
		simCmd.Process.Kill()
		log.Fatalf("Simulator did not become healthy: %v", err)
	}

	baseURL = fmt.Sprintf("http://127.0.0.1:%d", port)

	token, _, err := fetchSimAccessToken("https://management.azure.com/.default")
	if err != nil {
		simCmd.Process.Kill()
		log.Fatalf("Failed to acquire simulator ARM bearer token: %v", err)
	}
	simARMBearer = "Bearer " + token
	kvToken, _, err := fetchSimAccessToken("https://vault.azure.net/.default")
	if err != nil {
		simCmd.Process.Kill()
		log.Fatalf("Failed to acquire simulator Key Vault bearer token: %v", err)
	}
	simKVBearer = "Bearer " + kvToken
	graphToken, _, err := fetchSimAccessToken("https://graph.microsoft.com/.default")
	if err != nil {
		simCmd.Process.Kill()
		log.Fatalf("Failed to acquire simulator Microsoft Graph bearer token: %v", err)
	}
	simGraphBearer = "Bearer " + graphToken
	http.DefaultClient.Transport = &graphAuthTransport{
		base:   http.DefaultClient.Transport,
		host:   strings.TrimPrefix(baseURL, "http://"),
		bearer: simGraphBearer,
	}
	simCallerObjectID, err = jwtStringClaim(token, "oid")
	if err != nil {
		simCmd.Process.Kill()
		log.Fatalf("Failed to read the caller's object ID: %v", err)
	}

	// The Cosmos DB emulator takes minutes to initialise, so it starts here,
	// alongside the rest of the start-up, and only when -run selects a test
	// that needs it; such a test boots it itself if this did not.
	if cosmosEmulatorSelected() > 0 {
		go warmCosmosEmulator()
	}

	code := m.Run()
	stopCosmosEmulator()
	if err := simready.Stop(simCmd, simShutdownGrace); err != nil {
		log.Printf("stop the simulator: %v", err)
	}
	// os.Exit skips deferred cleanup, so the directories this run created are
	// removed here.
	os.RemoveAll(azureFilesDataDir)
	os.RemoveAll(certDir)
	os.Exit(code)
}

func installAzureSDKTestResolver(simPort int) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err == nil && port == fmt.Sprint(simPort) && simAdvertisedDataPlaneHost(host) {
			address = net.JoinHostPort("127.0.0.1", port)
		}
		return dialer.DialContext(ctx, network, address)
	}
	http.DefaultTransport = transport
	http.DefaultClient.Transport = transport
	os.Setenv("NO_PROXY", mergeNoProxy(os.Getenv("NO_PROXY"), "localhost", "127.0.0.1", "::1", ".localhost", "*.localhost"))
	os.Setenv("no_proxy", mergeNoProxy(os.Getenv("no_proxy"), "localhost", "127.0.0.1", "::1", ".localhost", "*.localhost"))
}

// simAdvertisedDataPlaneHost reports whether a host is one of the per-resource
// data-plane hosts the simulator advertises through
// SIM_AZURE_ARM_EXTERNAL_DATA_PLANE_URLS_JSON. Those hosts are the coordinates
// a client dials — an Event Grid topic endpoint, a container registry's login
// server, a web app's SCM site — and only their resolution differs from the
// real cloud: `.localhost` names do not resolve on every platform, so the test
// dialer sends them to the loopback listener the simulator is on. The request
// itself, host header included, is the one a client sends to the real service.
func simAdvertisedDataPlaneHost(host string) bool {
	for _, suffix := range []string{"eventgrid.localhost", "azurecr.shim.localhost", "scm.shim.localhost"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	// A Cosmos DB account's document endpoint and an API Management service's
	// gateway are their own hosts — the coordinates ARM advertises and a
	// client dials.
	return strings.Contains(host, ".documents.") || strings.Contains(host, ".azure-api.")
}

func mergeNoProxy(existing string, entries ...string) string {
	seen := map[string]bool{}
	var merged []string
	for _, part := range strings.Split(existing, ",") {
		part = strings.TrimSpace(part)
		if part == "" || seen[part] {
			continue
		}
		seen[part] = true
		merged = append(merged, part)
	}
	for _, entry := range entries {
		if entry == "" || seen[entry] {
			continue
		}
		seen[entry] = true
		merged = append(merged, entry)
	}
	return strings.Join(merged, ",")
}

func writeServiceBusAMQPCert(dir string) (string, string) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatalf("generate Service Bus AMQP TLS key: %v", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		log.Fatalf("generate Service Bus AMQP TLS serial: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "servicebus.localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"servicebus.localhost", "*.servicebus.localhost", "localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	certDER, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		log.Fatalf("create Service Bus AMQP TLS cert: %v", err)
	}
	certPath := filepath.Join(dir, "servicebus-amqp-cert.pem")
	keyPath := filepath.Join(dir, "servicebus-amqp-key.pem")
	certFile, err := os.Create(certPath)
	if err != nil {
		log.Fatalf("create Service Bus AMQP TLS cert file: %v", err)
	}
	if err := pem.Encode(certFile, &pem.Block{Type: "CERTIFICATE", Bytes: certDER}); err != nil {
		certFile.Close()
		log.Fatalf("write Service Bus AMQP TLS cert: %v", err)
	}
	if err := certFile.Close(); err != nil {
		log.Fatalf("close Service Bus AMQP TLS cert: %v", err)
	}
	keyFile, err := os.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		log.Fatalf("create Service Bus AMQP TLS key file: %v", err)
	}
	if err := pem.Encode(keyFile, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}); err != nil {
		keyFile.Close()
		log.Fatalf("write Service Bus AMQP TLS key: %v", err)
	}
	if err := keyFile.Close(); err != nil {
		log.Fatalf("close Service Bus AMQP TLS key: %v", err)
	}
	return certPath, keyPath
}

// pullImageBeforeRun fetches a public image before m.Run so a transient
// registry failure surfaces here as a clear pull error, not as a workload
// that "failed to start" inside a timed test.
func pullImageBeforeRun(image string) {
	if err := baseimage.Ensure(image); err != nil {
		log.Fatalf("Failed to pull %s: %v", image, err)
	}
}

// testRunSelects reports whether the -test.run filter (or SHARD_RUN) selects
// the named test and -test.skip leaves it in, so expensive image acquisition runs only when the tests
// that need it will.
func testRunSelects(name string) bool {
	run, skip := os.Getenv("SHARD_RUN"), ""
	for i, arg := range os.Args {
		switch {
		case strings.HasPrefix(arg, "-test.run=") && run == "":
			run = strings.TrimPrefix(arg, "-test.run=")
		case arg == "-test.run" && i+1 < len(os.Args) && run == "":
			run = os.Args[i+1]
		case strings.HasPrefix(arg, "-test.skip="):
			skip = strings.TrimPrefix(arg, "-test.skip=")
		case arg == "-test.skip" && i+1 < len(os.Args):
			skip = os.Args[i+1]
		}
	}
	matches := func(flag, pattern string) bool {
		matched, err := regexp.MatchString(pattern, name)
		if err != nil {
			log.Fatalf("Invalid -test.%s expression %q: %v", flag, pattern, err)
		}
		return matched
	}
	if skip != "" && matches("skip", skip) {
		return false
	}
	return run == "" || matches("run", run)
}
