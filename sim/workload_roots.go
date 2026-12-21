package sim

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// A workload on a cloud trusts that cloud's public roots because every
// image's CA bundle carries them. The simulator signs its endpoints under
// roots of its own, which no image carries, so each workload container gets
// the image's own bundle with the cloud's roots appended, bound read-only
// over the bundle's path: the image keeps every root it ships, and a
// read-only root filesystem takes the bind as it takes any other.

var workloadRoots struct {
	sync.RWMutex
	pem []byte
}

// SetWorkloadRoots names the PEM certificates every workload container
// trusts beside its image's own roots; nil trusts the image's alone.
func SetWorkloadRoots(pem []byte) {
	workloadRoots.Lock()
	defer workloadRoots.Unlock()
	workloadRoots.pem = append([]byte(nil), pem...)
}

func currentWorkloadRoots() []byte {
	workloadRoots.RLock()
	defer workloadRoots.RUnlock()
	return workloadRoots.pem
}

// trustBundleFiles are the CA bundle files crypto/x509's root_linux.go
// reads, which OpenSSL-based clients on the same distributions read too.
var trustBundleFiles = []string{
	"/etc/ssl/certs/ca-certificates.crt",
	"/etc/pki/tls/certs/ca-bundle.crt",
	"/etc/ssl/ca-bundle.pem",
	"/etc/pki/tls/cacert.pem",
	"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem",
	"/etc/ssl/cert.pem",
}

var (
	trustBindsLocks = NewKeyedLocks()
	trustBindsMu    sync.Mutex
	trustBinds      = map[string][]string{}
)

// workloadTrustBinds returns the binds that lay the image's bundles, with the
// workload roots appended, over the image's own; it reads each image's
// bundles once.
func workloadTrustBinds(ctx context.Context, cli *client.Client, imageID string, binds []string) ([]string, error) {
	roots := currentWorkloadRoots()
	if len(roots) == 0 || imageID == "" {
		return nil, nil
	}
	sum := sha256.Sum256(append([]byte(imageID+"\x00"), roots...))
	key := hex.EncodeToString(sum[:12])
	unlock := trustBindsLocks.Lock(key)
	defer unlock()
	trustBindsMu.Lock()
	composed, done := trustBinds[key]
	trustBindsMu.Unlock()
	if !done {
		var err error
		if composed, err = composeTrustBundles(ctx, cli, imageID, key, roots); err != nil {
			return nil, err
		}
		trustBindsMu.Lock()
		trustBinds[key] = composed
		trustBindsMu.Unlock()
	}
	var out []string
	for _, b := range composed {
		target := strings.Split(b, ":")[1]
		if !bindsCover(binds, target) {
			out = append(out, b)
		}
	}
	return out, nil
}

// bindsCover reports whether a bind the workload asked for already mounts
// target or a directory above it.
func bindsCover(binds []string, target string) bool {
	for _, b := range binds {
		parts := strings.Split(b, ":")
		if len(parts) < 2 {
			continue
		}
		at := path.Clean(parts[1])
		if target == at || strings.HasPrefix(target, at+"/") {
			return true
		}
	}
	return false
}

func composeTrustBundles(ctx context.Context, cli *client.Client, imageID, key string, roots []byte) ([]string, error) {
	created, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{Image: imageID, Cmd: []string{"/trust-bundles"}, Labels: simulatorLabels(nil)},
	})
	if err != nil {
		return nil, fmt.Errorf("read the image's CA bundles: %w", err)
	}
	defer removeCreated(ctx, cli, created.ID)
	dir := filepath.Join(ScopedDataDir("", "workload-roots", "sockerless-workload-roots"), key)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	var binds []string
	seen := map[string]bool{}
	for _, file := range trustBundleFiles {
		resolved, data, ok, err := readImageFile(ctx, cli, created.ID, file)
		if err != nil {
			return nil, err
		}
		if !ok || seen[resolved] {
			continue
		}
		seen[resolved] = true
		bundle := append([]byte(nil), data...)
		if len(bundle) > 0 && bundle[len(bundle)-1] != '\n' {
			bundle = append(bundle, '\n')
		}
		bundle = append(bundle, roots...)
		host := filepath.Join(dir, strings.ReplaceAll(strings.TrimPrefix(resolved, "/"), "/", "_"))
		if err := os.WriteFile(host, bundle, 0o644); err != nil {
			return nil, err
		}
		binds = append(binds, host+":"+resolved+":ro")
	}
	return binds, nil
}

// readImageFile reads the regular file at p in the created container,
// following symbolic links, and reports the path it resolved to; a missing
// file is not an error.
func readImageFile(ctx context.Context, cli *client.Client, containerID, p string) (string, []byte, bool, error) {
	for range 8 {
		stat, err := cli.ContainerStatPath(ctx, containerID, client.ContainerStatPathOptions{Path: p})
		if err != nil {
			if cerrdefs.IsNotFound(err) {
				return "", nil, false, nil
			}
			return "", nil, false, fmt.Errorf("stat %s in the image: %w", p, err)
		}
		if stat.Stat.Mode&os.ModeSymlink != 0 {
			target := stat.Stat.LinkTarget
			if !path.IsAbs(target) {
				target = path.Join(path.Dir(p), target)
			}
			p = path.Clean(target)
			continue
		}
		if !stat.Stat.Mode.IsRegular() {
			return "", nil, false, nil
		}
		copied, err := cli.CopyFromContainer(ctx, containerID, client.CopyFromContainerOptions{SourcePath: p})
		if err != nil {
			return "", nil, false, fmt.Errorf("read %s from the image: %w", p, err)
		}
		data, err := firstTarFile(copied.Content)
		copied.Content.Close()
		if err != nil {
			return "", nil, false, fmt.Errorf("read %s from the image: %w", p, err)
		}
		return p, data, true, nil
	}
	return "", nil, false, fmt.Errorf("%s in the image links too deep", p)
}

func firstTarFile(r io.Reader) ([]byte, error) {
	tr := tar.NewReader(r)
	for {
		header, err := tr.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, errors.New("the archive holds no file")
			}
			return nil, err
		}
		if header.Typeflag == tar.TypeReg {
			var buf bytes.Buffer
			if _, err := io.Copy(&buf, tr); err != nil {
				return nil, err
			}
			return buf.Bytes(), nil
		}
	}
}
