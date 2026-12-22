package sim

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/simca"
)

// A workload container reads its image's CA bundle with the workload roots
// appended, at every bundle path its distribution keeps, through the links
// the image holds between them, on a read-only root filesystem; a bind the
// workload asks for over a bundle's directory keeps its own content.
func TestWorkloadRootsJoinTheImagesBundles(t *testing.T) {
	InitDocker("aws", true, t.TempDir())
	t.Setenv("SIM_DATA_DIR", t.TempDir())
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	root, err := simca.SelfSign(simca.AuthorityTemplate(pkix.Name{CommonName: "workload roots test"}, time.Now().Add(-time.Hour), time.Now().Add(time.Hour)), key)
	if err != nil {
		t.Fatal(err)
	}
	SetWorkloadRoots([]byte(root.PEM()))
	t.Cleanup(func() { SetWorkloadRoots(nil) })
	marker := strings.Split(strings.TrimSpace(root.PEM()), "\n")[1]
	platform := "linux/" + runtime.GOARCH

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := simca.Sign(&x509.Certificate{
		Subject: pkix.Name{CommonName: "localhost"}, DNSNames: []string{"localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, leafKey.Public(), root.Cert, key)
	if err != nil {
		t.Fatal(err)
	}
	leafKeyPEM, err := simca.PrivateKeyPEM(leafKey)
	if err != nil {
		t.Fatal(err)
	}

	runEnv := func(t *testing.T, image string, binds []string, env map[string]string, script string) string {
		t.Helper()
		if err := PullImage(t.Context(), image, platform); err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		var lines []string
		handle, err := StartContainerSyncContext(t.Context(), ContainerConfig{
			Image:        image,
			Architecture: platform,
			Command:      []string{"/bin/sh", "-c", script},
			Binds:        binds,
			Env:          env,
			Name:         "sockerless-sim-roots-test-" + RandomHex(8),
			Timeout:      time.Minute,
			Sandbox:      SandboxProfile{CapDrop: []string{"ALL"}, NoNewPrivileges: true, ReadonlyRootfs: true},
		}, FuncSink(func(line LogLine) {
			mu.Lock()
			lines = append(lines, line.Text)
			mu.Unlock()
		}))
		if err != nil {
			t.Fatal(err)
		}
		result := handle.Wait()
		mu.Lock()
		defer mu.Unlock()
		out := strings.Join(lines, "\n")
		if result.ExitCode != 0 {
			t.Fatalf("exit %d, output:\n%s", result.ExitCode, out)
		}
		return out
	}
	run := func(t *testing.T, image string, binds []string, script string) string {
		t.Helper()
		return runEnv(t, image, binds, nil, script)
	}
	// count prints how many certificates each bundle holds and whether the
	// workload root is among them.
	count := func(paths ...string) string {
		var b strings.Builder
		for _, p := range paths {
			b.WriteString("echo " + p + " $(grep -c 'BEGIN CERTIFICATE' " + p + ") $(grep -c '" + marker + "' " + p + ");")
		}
		return b.String()
	}
	held := func(t *testing.T, out, path string) {
		t.Helper()
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) == 3 && fields[0] == path {
				if fields[1] == "0" || fields[1] == "1" || fields[2] != "1" {
					t.Fatalf("%s holds %s certificates and the workload root %s times", path, fields[1], fields[2])
				}
				return
			}
		}
		t.Fatalf("no count for %s in:\n%s", path, out)
	}

	t.Run("Alpine Linux", func(t *testing.T) {
		out := run(t, "mirror.gcr.io/library/alpine:3", nil, count("/etc/ssl/certs/ca-certificates.crt", "/etc/ssl/cert.pem"))
		held(t, out, "/etc/ssl/certs/ca-certificates.crt")
		held(t, out, "/etc/ssl/cert.pem")
	})
	t.Run("Amazon Linux", func(t *testing.T) {
		out := run(t, "public.ecr.aws/lambda/python:3.12", nil, count("/etc/pki/tls/certs/ca-bundle.crt", "/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem"))
		held(t, out, "/etc/pki/tls/certs/ca-bundle.crt")
		held(t, out, "/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem")
	})
	t.Run("botocore on AWS Lambda's Python runtime", func(t *testing.T) {
		out := run(t, "public.ecr.aws/lambda/python:3.12", nil, `python3 -c "
import ssl, botocore.httpsession
context = ssl.create_default_context(cafile=botocore.httpsession.get_cert_path(True))
print('roots', sum(1 for c in context.get_ca_certs() if ((('commonName', 'workload roots test'),),) == c['subject']))"`)
		if !strings.Contains(out, "roots 1") {
			t.Fatalf("botocore's bundle does not carry the workload root:\n%s", out)
		}
	})
	t.Run("certifi vendored in a bound directory, as function code carries it", func(t *testing.T) {
		code := t.TempDir()
		if err := os.MkdirAll(filepath.Join(code, "certifi"), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, data := range map[string]string{
			"certifi/__init__.py": "import os\ndef where():\n    return os.path.join(os.path.dirname(__file__), 'cacert.pem')\n",
			"certifi/cacert.pem":  "",
		} {
			if err := os.WriteFile(filepath.Join(code, name), []byte(data), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		out := runEnv(t, "public.ecr.aws/lambda/python:3.12", []string{code + ":/var/task:ro"}, map[string]string{"PYTHONPATH": "/var/task"}, `python3 -c "
import ssl, certifi
context = ssl.create_default_context(cafile=certifi.where())
print('roots', len(context.get_ca_certs()))"`)
		if !strings.Contains(out, "roots 1") {
			t.Fatalf("the vendored certifi bundle does not carry the workload root alone:\n%s", out)
		}
		if data, err := os.ReadFile(filepath.Join(code, "certifi", "cacert.pem")); err != nil || len(data) != 0 {
			t.Fatalf("the workload's own file changed: %q, %v", data, err)
		}
	})
	t.Run("Node.js on AWS Lambda's Node.js runtime", func(t *testing.T) {
		out := runEnv(t, "public.ecr.aws/lambda/nodejs:20", nil, map[string]string{"LEAF_CERT": leaf.PEM(), "LEAF_KEY": leafKeyPEM}, `node -e "
const https = require('https');
const server = https.createServer({cert: process.env.LEAF_CERT, key: process.env.LEAF_KEY}, (req, res) => res.end('trusted'));
server.listen(0, '127.0.0.1', () => {
  https.get({host: '127.0.0.1', servername: 'localhost', port: server.address().port, headers: {host: 'localhost'}}, (res) => {
    res.on('data', (d) => console.log(String(d)));
    res.on('end', () => server.close());
  }).on('error', (e) => { console.log(e.message); process.exit(1); });
});"`)
		if !strings.Contains(out, "trusted") {
			t.Fatalf("Node.js refused a certificate the workload root issued:\n%s", out)
		}
	})
	for _, java := range []struct{ name, image string }{
		{"Java's JKS cacerts", "mirror.gcr.io/library/eclipse-temurin:17-jre"},
		{"Java's PKCS #12 cacerts on AWS Lambda's Java runtime", "public.ecr.aws/lambda/java:21"},
	} {
		t.Run(java.name, func(t *testing.T) {
			out := run(t, java.image, nil, "keytool -list -v -cacerts -storepass changeit 2>&1 | grep -A2 '^Alias name: workload-root-'")
			if !strings.Contains(out, "trustedCertEntry") {
				t.Fatalf("keytool lists no trusted workload root:\n%s", out)
			}
		})
	}
	t.Run("a bind over the bundle's directory", func(t *testing.T) {
		own := t.TempDir()
		out := run(t, "mirror.gcr.io/library/alpine:3", []string{own + ":/etc/ssl/certs:ro"}, "ls -A /etc/ssl/certs | wc -l")
		if strings.TrimSpace(out) != "0" {
			t.Fatalf("the workload's own bind holds %s entries, want its own none", out)
		}
	})
}
