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

// pythonPrefixes are the installation prefixes Python images use: the
// distributions', a source build's, AWS Lambda's and conda's.
var pythonPrefixes = []string{"/usr", "/usr/local", "/var/lang", "/opt/conda"}

// pythonBundles are the bundles Python packages ship and read in place of
// the system's: certifi's, which requests and urllib3 read; botocore's,
// which it reads when certifi is absent; and the copy pip vendors.
var pythonBundles = []string{"certifi/cacert.pem", "botocore/cacert.pem", "pip/_vendor/certifi/cacert.pem"}

// WorkloadTrust is what one workload of an image needs to trust the workload
// roots beside the image's own.
type WorkloadTrust struct {
	// Files are the image's trust stores with the roots added, each laid at
	// the path the image keeps it.
	Files []TrustFile
	// Env sets NODE_EXTRA_CA_CERTS for a Node.js runtime, which reads its
	// compiled-in roots and the file that variable names, never the
	// system's bundle.
	Env map[string]string
}

// TrustFile is one composed trust store.
type TrustFile struct {
	Path     string // in the workload
	HostPath string
	// Bound marks a store inside one of the workload's own binds, which
	// only a bind of its own can lay over.
	Bound bool
}

type composedTrust struct {
	files      []TrustFile
	nodeBundle string
}

var (
	trustLocks = NewKeyedLocks()
	trustMu    sync.Mutex
	trusts     = map[string]composedTrust{}
)

// ComposeWorkloadTrust returns the trust stores and environment a workload
// of imageID with binds and env needs to trust the workload roots, reading
// each image's stores once. A store a bind the workload asked for covers
// stays the workload's own.
func ComposeWorkloadTrust(ctx context.Context, cli *client.Client, imageID string, binds []string, env map[string]string) (WorkloadTrust, error) {
	roots := currentWorkloadRoots()
	if len(roots) == 0 || imageID == "" {
		return WorkloadTrust{}, nil
	}
	nodeExtra, nodeExtraSet := env["NODE_EXTRA_CA_CERTS"]
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%s\x00%t\x00%s\x00%s\x00%s", imageID, nodeExtra, nodeExtraSet, env["PATH"], env["JAVA_HOME"], roots))
	key := hex.EncodeToString(sum[:12])
	unlock := trustLocks.Lock(key)
	defer unlock()
	trustMu.Lock()
	composed, done := trusts[key]
	trustMu.Unlock()
	if !done {
		var err error
		if composed, err = composeTrust(ctx, cli, imageID, key, roots, env); err != nil {
			return WorkloadTrust{}, err
		}
		trustMu.Lock()
		trusts[key] = composed
		trustMu.Unlock()
	}
	var out WorkloadTrust
	for _, f := range composed.files {
		if bindsCover(binds, f.Path) {
			continue
		}
		out.Files = append(out.Files, f)
		if f.Path == composed.nodeBundle {
			out.Env = map[string]string{"NODE_EXTRA_CA_CERTS": f.Path}
		}
	}
	bound, err := composeBoundBundles(binds, nodeExtra, roots)
	if err != nil {
		return WorkloadTrust{}, err
	}
	out.Files = append(out.Files, bound...)
	return out, nil
}

// composeBoundBundles composes the bundles a workload's own binds carry:
// those of the Python packages a directory installs as pip install --target
// lays them out, at its top or under python/ as AWS Lambda layers keep
// them, and the file NODE_EXTRA_CA_CERTS names inside a bind.
func composeBoundBundles(binds []string, nodeExtra string, roots []byte) ([]TrustFile, error) {
	var targets []string
	for _, b := range binds {
		parts := strings.Split(b, ":")
		if len(parts) < 2 || !filepath.IsAbs(parts[0]) {
			continue
		}
		if info, err := os.Stat(parts[0]); err != nil || !info.IsDir() {
			continue
		}
		layouts := []string{"", "python"}
		if libs, err := os.ReadDir(filepath.Join(parts[0], "python", "lib")); err == nil {
			for _, lib := range libs {
				if lib.IsDir() && strings.HasPrefix(lib.Name(), "python3") {
					layouts = append(layouts, path.Join("python/lib", lib.Name(), "site-packages"))
				}
			}
		}
		for _, layout := range layouts {
			for _, pkg := range []string{"certifi", "botocore"} {
				targets = append(targets, path.Join(path.Clean(parts[1]), layout, pkg, "cacert.pem"))
			}
		}
	}
	if path.IsAbs(nodeExtra) && bindsCover(binds, path.Clean(nodeExtra)) {
		targets = append(targets, path.Clean(nodeExtra))
	}
	dir := ScopedDataDir("", "workload-roots", "sockerless-workload-roots")
	var out []TrustFile
	seen := map[string]bool{}
	for _, target := range targets {
		host, ok := boundSource(binds, target)
		if !ok || seen[target] {
			continue
		}
		seen[target] = true
		data, err := os.ReadFile(host)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if len(data) > 0 && data[len(data)-1] != '\n' {
			data = append(data, '\n')
		}
		data = append(data, roots...)
		sum := sha256.Sum256(append([]byte(target+"\x00"), data...))
		composed := filepath.Join(dir, "bound-"+hex.EncodeToString(sum[:12])+".pem")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(composed, data, 0o644); err != nil {
			return nil, err
		}
		out = append(out, TrustFile{Path: target, HostPath: composed, Bound: true})
	}
	return out, nil
}

// boundSource returns the host file a workload path lies at through the
// deepest bind that covers it.
func boundSource(binds []string, target string) (string, bool) {
	var best, host string
	for _, b := range binds {
		parts := strings.Split(b, ":")
		if len(parts) < 2 || !filepath.IsAbs(parts[0]) {
			continue
		}
		at := path.Clean(parts[1])
		if (target == at || strings.HasPrefix(target, at+"/")) && len(at) > len(best) {
			best = at
			host = filepath.Join(parts[0], filepath.FromSlash(strings.TrimPrefix(target, at)))
		}
	}
	return host, best != ""
}

// workloadTrustBinds returns the binds and environment that lay the
// composed trust stores into a workload container.
func workloadTrustBinds(ctx context.Context, cli *client.Client, imageID string, binds []string, env map[string]string) ([]string, map[string]string, error) {
	trust, err := ComposeWorkloadTrust(ctx, cli, imageID, binds, env)
	if err != nil {
		return nil, nil, err
	}
	var out []string
	for _, f := range trust.Files {
		out = append(out, f.HostPath+":"+f.Path+":ro")
	}
	return out, trust.Env, nil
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

func composeTrust(ctx context.Context, cli *client.Client, imageID, key string, roots []byte, workloadEnv map[string]string) (composedTrust, error) {
	inspect, err := cli.ImageInspect(ctx, imageID)
	if err != nil {
		return composedTrust{}, fmt.Errorf("read the image's trust stores: %w", err)
	}
	imageEnv := map[string]string{}
	if inspect.Config != nil {
		for _, kv := range inspect.Config.Env {
			k, v, _ := strings.Cut(kv, "=")
			imageEnv[k] = v
		}
	}
	lookup := func(k string) (string, bool) {
		if v, ok := workloadEnv[k]; ok {
			return v, true
		}
		v, ok := imageEnv[k]
		return v, ok
	}
	created, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{Image: imageID, Cmd: []string{"/trust-bundles"}, Labels: simulatorLabels(nil)},
	})
	if err != nil {
		return composedTrust{}, fmt.Errorf("read the image's trust stores: %w", err)
	}
	defer removeCreated(ctx, cli, created.ID)
	img := imageFiles{ctx: ctx, cli: cli, id: created.ID}
	dir := filepath.Join(ScopedDataDir("", "workload-roots", "sockerless-workload-roots"), key)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return composedTrust{}, err
	}
	var out composedTrust
	seen := map[string]bool{}
	write := func(resolved string, data []byte) error {
		host := filepath.Join(dir, strings.ReplaceAll(strings.TrimPrefix(resolved, "/"), "/", "_"))
		if err := os.WriteFile(host, data, 0o644); err != nil {
			return err
		}
		out.files = append(out.files, TrustFile{Path: resolved, HostPath: host})
		return nil
	}
	addPEM := func(file string) (string, error) {
		resolved, data, ok, err := img.read(file)
		if err != nil || !ok || seen[resolved] {
			return "", err
		}
		seen[resolved] = true
		bundle := append([]byte(nil), data...)
		if len(bundle) > 0 && bundle[len(bundle)-1] != '\n' {
			bundle = append(bundle, '\n')
		}
		return resolved, write(resolved, append(bundle, roots...))
	}

	var systemBundle string
	for _, file := range trustBundleFiles {
		resolved, err := addPEM(file)
		if err != nil {
			return composedTrust{}, err
		}
		if systemBundle == "" {
			systemBundle = resolved
		}
	}
	nodeExtra, nodeExtraSet := lookup("NODE_EXTRA_CA_CERTS")
	if path.IsAbs(nodeExtra) {
		if _, err := addPEM(nodeExtra); err != nil {
			return composedTrust{}, err
		}
	}
	python, err := img.pythonBundles()
	if err != nil {
		return composedTrust{}, err
	}
	for _, file := range python {
		if _, err := addPEM(file); err != nil {
			return composedTrust{}, err
		}
	}
	searchPath, _ := lookup("PATH")
	javaHome, _ := lookup("JAVA_HOME")
	keystores, err := img.javaKeystores(searchPath, javaHome)
	if err != nil {
		return composedTrust{}, err
	}
	for _, file := range keystores {
		resolved, data, ok, err := img.read(file)
		if err != nil {
			return composedTrust{}, err
		}
		if !ok || seen[resolved] {
			continue
		}
		seen[resolved] = true
		store, err := addKeystoreRoots(data, roots)
		if err != nil {
			return composedTrust{}, fmt.Errorf("add the workload roots to %s: %w", resolved, err)
		}
		if err := write(resolved, store); err != nil {
			return composedTrust{}, err
		}
	}
	if !nodeExtraSet && systemBundle != "" {
		node, err := img.onPath(searchPath, "node")
		if err != nil {
			return composedTrust{}, err
		}
		if node != "" {
			out.nodeBundle = systemBundle
		}
	}
	return out, nil
}

// imageFiles reads files of an image through a container created from it
// and never started.
type imageFiles struct {
	ctx context.Context
	cli *client.Client
	id  string
}

// resolve follows symbolic links from p and returns the path they end at
// and its mode; a missing path is not an error.
func (f imageFiles) resolve(p string) (string, os.FileMode, bool, error) {
	for range 8 {
		stat, err := f.cli.ContainerStatPath(f.ctx, f.id, client.ContainerStatPathOptions{Path: p})
		if err != nil {
			if cerrdefs.IsNotFound(err) {
				return "", 0, false, nil
			}
			return "", 0, false, fmt.Errorf("stat %s in the image: %w", p, err)
		}
		if stat.Stat.Mode&os.ModeSymlink == 0 {
			return p, stat.Stat.Mode, true, nil
		}
		target := stat.Stat.LinkTarget
		if !path.IsAbs(target) {
			target = path.Join(path.Dir(p), target)
		}
		p = path.Clean(target)
	}
	return "", 0, false, fmt.Errorf("%s in the image links too deep", p)
}

// read reads the regular file at p, following symbolic links, and reports
// the path it resolved to; a missing file is not an error.
func (f imageFiles) read(p string) (string, []byte, bool, error) {
	resolved, mode, ok, err := f.resolve(p)
	if err != nil || !ok || !mode.IsRegular() {
		return "", nil, false, err
	}
	copied, err := f.cli.CopyFromContainer(f.ctx, f.id, client.CopyFromContainerOptions{SourcePath: resolved})
	if err != nil {
		return "", nil, false, fmt.Errorf("read %s from the image: %w", resolved, err)
	}
	defer copied.Content.Close()
	data, err := firstTarFile(copied.Content)
	if err != nil {
		return "", nil, false, fmt.Errorf("read %s from the image: %w", resolved, err)
	}
	return resolved, data, true, nil
}

// onPath returns where the executable name resolves on searchPath, or "".
func (f imageFiles) onPath(searchPath, name string) (string, error) {
	for _, dir := range strings.Split(searchPath, ":") {
		if !path.IsAbs(dir) {
			continue
		}
		resolved, mode, ok, err := f.resolve(path.Join(dir, name))
		if err != nil {
			return "", err
		}
		if ok && mode.IsRegular() {
			return resolved, nil
		}
	}
	return "", nil
}

// pythonBundles lists the package bundles under each Python installation
// the image carries.
func (f imageFiles) pythonBundles() ([]string, error) {
	var out []string
	for _, prefix := range pythonPrefixes {
		_, mode, ok, err := f.resolve(prefix + "/bin/python3")
		if err != nil {
			return nil, err
		}
		if !ok || !mode.IsRegular() {
			continue
		}
		libs := []string{prefix + "/lib/python3"}
		for minor := range 31 {
			libs = append(libs, fmt.Sprintf("%s/lib/python3.%d", prefix, minor))
		}
		for _, lib := range libs {
			_, mode, ok, err := f.resolve(lib)
			if err != nil {
				return nil, err
			}
			if !ok || !mode.IsDir() {
				continue
			}
			for _, packages := range []string{"site-packages", "dist-packages"} {
				for _, bundle := range pythonBundles {
					out = append(out, path.Join(lib, packages, bundle))
				}
			}
		}
	}
	return out, nil
}

// javaKeystores lists the cacerts keystores of the Java runtime JAVA_HOME
// names and of the one java on searchPath resolves into.
func (f imageFiles) javaKeystores(searchPath, javaHome string) ([]string, error) {
	var homes []string
	if path.IsAbs(javaHome) {
		homes = append(homes, path.Clean(javaHome))
	}
	java, err := f.onPath(searchPath, "java")
	if err != nil {
		return nil, err
	}
	if java != "" {
		homes = append(homes, path.Dir(path.Dir(java)))
	}
	var out []string
	for _, home := range homes {
		out = append(out, home+"/lib/security/cacerts", home+"/jre/lib/security/cacerts")
	}
	return out, nil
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
