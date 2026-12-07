package sim

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// OCIUpstreamReference names an image on an upstream registry: host and path
// joined, then a tag as `:tag` or a digest as `@sha256:…`.
func OCIUpstreamReference(host, path, reference string) string {
	host = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(host, "https://"), "http://"), "/")
	switch host {
	case "registry-1.docker.io", "index.docker.io", "":
		host = "docker.io"
	}
	if strings.HasPrefix(reference, "sha256:") {
		return host + "/" + path + "@" + reference
	}
	return host + "/" + path + ":" + reference
}

// IngestEngineImage fetches source through the container engine, as the
// engine's own pull would with its mirrors and credentials, and stores it in
// repo under reference the way a push of the same image would: config and
// layers as blobs, then an OCI image manifest. It returns the manifest. A
// cloud's cache (Amazon ECR pull through cache, Artifact Registry remote
// repositories, Azure Container Registry cache rules) calls it on a miss.
func (reg *OCIRegistry) IngestEngineImage(ctx context.Context, scope, repo, reference, source string) ([]byte, error) {
	if err := RequireContainerRuntime("caching " + source + " from its upstream registry"); err != nil {
		return nil, err
	}
	if err := PullImage(ctx, source, ""); err != nil {
		return nil, fmt.Errorf("fetch %s from the upstream registry: %w", source, err)
	}
	saved, err := DockerClient().ImageSave(ctx, []string{source})
	if err != nil {
		return nil, fmt.Errorf("read %s back from the engine: %w", source, err)
	}
	defer func() { _ = saved.Close() }()
	return reg.ingestImageSave(scope, repo, reference, saved)
}

func (reg *OCIRegistry) ingestImageSave(scope, repo, reference string, saved io.Reader) ([]byte, error) {
	files, err := readImageSave(saved)
	if err != nil {
		return nil, err
	}
	var entries []struct {
		Config string   `json:"Config"`
		Layers []string `json:"Layers"`
	}
	if err := json.Unmarshal(files["manifest.json"], &entries); err != nil {
		return nil, fmt.Errorf("decode the engine's image manifest: %w", err)
	}
	if len(entries) == 0 {
		return nil, errors.New("the engine's image export lists no image")
	}
	image := entries[0]
	config, ok := files[image.Config]
	if !ok {
		return nil, fmt.Errorf("image config %q is missing from the engine's export", image.Config)
	}

	type descriptor struct {
		MediaType string `json:"mediaType"`
		Size      int64  `json:"size"`
		Digest    string `json:"digest"`
	}
	put := func(mediaType string, data []byte) descriptor {
		digest := fmt.Sprintf("sha256:%x", sha256.Sum256(data))
		reg.PutBlob(scope, repo, digest, mediaType, data)
		return descriptor{MediaType: mediaType, Size: int64(len(data)), Digest: digest}
	}
	// The engine's config is byte-compatible with the OCI image config; label
	// it so, since `docker build` refuses a FROM image mixing OCI and Docker
	// media types.
	manifest := struct {
		SchemaVersion int          `json:"schemaVersion"`
		MediaType     string       `json:"mediaType"`
		Config        descriptor   `json:"config"`
		Layers        []descriptor `json:"layers"`
	}{
		SchemaVersion: 2,
		MediaType:     "application/vnd.oci.image.manifest.v1+json",
		Config:        put("application/vnd.oci.image.config.v1+json", config),
		Layers:        []descriptor{},
	}
	for _, path := range image.Layers {
		data, ok := files[path]
		if !ok {
			return nil, fmt.Errorf("image layer %q is missing from the engine's export", path)
		}
		manifest.Layers = append(manifest.Layers, put("application/vnd.oci.image.layer.v1.tar", data))
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		return nil, fmt.Errorf("encode the cached image's manifest: %w", err)
	}
	reg.PutManifest(scope, repo, reference, manifest.MediaType, data)
	return data, nil
}

// readImageSave returns every file of a `docker save` archive by name.
func readImageSave(r io.Reader) (map[string][]byte, error) {
	reader := tar.NewReader(r)
	files := map[string][]byte{}
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read the engine's image export: %w", err)
		}
		if header.Typeflag == tar.TypeDir {
			continue
		}
		var buf bytes.Buffer
		if _, err := io.Copy(&buf, reader); err != nil {
			return nil, fmt.Errorf("read %q from the engine's image export: %w", header.Name, err)
		}
		files[header.Name] = buf.Bytes()
	}
	if _, ok := files["manifest.json"]; !ok {
		return nil, errors.New("the engine's image export carries no manifest.json")
	}
	return files, nil
}
