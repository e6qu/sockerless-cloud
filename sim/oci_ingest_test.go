package sim

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"
)

func TestOCIUpstreamReference(t *testing.T) {
	for _, c := range []struct{ host, path, ref, want string }{
		{"registry-1.docker.io", "library/alpine", "3.21", "docker.io/library/alpine:3.21"},
		{"https://public.ecr.aws/", "docker/library/alpine", "latest", "public.ecr.aws/docker/library/alpine:latest"},
		{"quay.io", "app/x", "sha256:" + fmt.Sprintf("%064x", 1), "quay.io/app/x@sha256:" + fmt.Sprintf("%064x", 1)},
	} {
		if got := OCIUpstreamReference(c.host, c.path, c.ref); got != c.want {
			t.Errorf("OCIUpstreamReference(%q, %q, %q) = %q, want %q", c.host, c.path, c.ref, got, c.want)
		}
	}
}

// A `docker save` archive ingests as an OCI image whose blobs the registry
// serves under their digests and whose manifest it serves under the reference.
func TestOCIIngestImageSave(t *testing.T) {
	config := []byte(`{"architecture":"amd64","os":"linux","rootfs":{"type":"layers","diff_ids":[]}}`)
	layer := []byte("layer-bytes")
	var archive bytes.Buffer
	w := tar.NewWriter(&archive)
	add := func(name string, data []byte) {
		if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	add("cfg.json", config)
	add("layer/layer.tar", layer)
	add("manifest.json", []byte(`[{"Config":"cfg.json","RepoTags":["x:1"],"Layers":["layer/layer.tar"]}]`))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	reg := &OCIRegistry{Manifests: MakeStore[OCIManifest](nil, "m"), Blobs: MakeStore[OCIBlob](nil, "b")}
	data, err := reg.ingestImageSave("", "cache/x", "1", &archive)
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		MediaType string                    `json:"mediaType"`
		Config    struct{ Digest string }   `json:"config"`
		Layers    []struct{ Digest string } `json:"layers"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	digest := func(b []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(b)) }
	if manifest.Config.Digest != digest(config) || len(manifest.Layers) != 1 || manifest.Layers[0].Digest != digest(layer) {
		t.Fatalf("manifest %s", data)
	}
	if got, ok := reg.GetBlob("", "cache/x", digest(layer)); !ok || !bytes.Equal(got, layer) {
		t.Fatal("the layer is not served under its digest")
	}
	if m, ok := reg.GetManifest("", "cache/x", "1"); !ok || !bytes.Equal(m.Data, data) {
		t.Fatal("the manifest is not served under its reference")
	}
}
