package sim

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509/pkix"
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

	run := func(t *testing.T, image string, binds []string, script string) string {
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
	t.Run("a bind over the bundle's directory", func(t *testing.T) {
		own := t.TempDir()
		out := run(t, "mirror.gcr.io/library/alpine:3", []string{own + ":/etc/ssl/certs:ro"}, "ls -A /etc/ssl/certs | wc -l")
		if strings.TrimSpace(out) != "0" {
			t.Fatalf("the workload's own bind holds %s entries, want its own none", out)
		}
	})
}
