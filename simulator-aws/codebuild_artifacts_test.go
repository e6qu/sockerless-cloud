package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func cbWriteWorkspace(t *testing.T, files ...string) string {
	t.Helper()
	workspace := t.TempDir()
	for _, file := range files {
		p := filepath.Join(workspace, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(file), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return workspace
}

func cbArtifactOutputs(t *testing.T, workspace, buildspec string) []string {
	t.Helper()
	var spec struct {
		Artifacts cbArtifactSpec `yaml:"artifacts"`
	}
	if err := yaml.Unmarshal([]byte(buildspec), &spec); err != nil {
		t.Fatal(err)
	}
	files, err := cbCollectArtifactFiles(workspace, spec.Artifacts)
	if err != nil {
		t.Fatal(err)
	}
	var outputs []string
	for _, file := range files {
		outputs = append(outputs, file.output)
	}
	return outputs
}

// The base-directory examples of the vendored buildspec reference.
func TestCBArtifactBaseDirectory(t *testing.T) {
	workspace := cbWriteWorkspace(t, "my-build-1/my-file-1.txt", "my-build-2/my-file-2.txt",
		"my-build-2/my-subdirectory/my-file-3.txt")
	got := cbArtifactOutputs(t, workspace, "artifacts:\n  files:\n    - '*/my-file-3.txt'\n  base-directory: my-build-2\n")
	if want := []string{"my-subdirectory/my-file-3.txt"}; !slices.Equal(got, want) {
		t.Fatalf("outputs %v, want %v", got, want)
	}
	got = cbArtifactOutputs(t, workspace,
		"artifacts:\n  files:\n    - '**/*'\n  base-directory: 'my-build*'\n  discard-paths: yes\n")
	if want := []string{"my-file-1.txt", "my-file-2.txt", "my-file-3.txt"}; !slices.Equal(got, want) {
		t.Fatalf("outputs %v, want %v", got, want)
	}
}

// exclude-paths are relative to base-directory, with the reference's
// examples for dot files and dot folders.
func TestCBArtifactExcludePaths(t *testing.T) {
	workspace := cbWriteWorkspace(t, "out/app.jar", "out/.env", "out/.cache/blob", "out/lib/util.jar", "src/main.go")
	got := cbArtifactOutputs(t, workspace,
		"artifacts:\n  files:\n    - '**/*'\n  base-directory: out\n  exclude-paths:\n    - '**/.*/**/*'\n    - '**/.*'\n")
	if want := []string{"app.jar", "lib/util.jar"}; !slices.Equal(got, want) {
		t.Fatalf("outputs %v, want %v", got, want)
	}
	got = cbArtifactOutputs(t, workspace, "artifacts:\n  files: src/main.go\n")
	if want := []string{"src/main.go"}; !slices.Equal(got, want) {
		t.Fatalf("a lone files scalar: outputs %v, want %v", got, want)
	}
}

// A symbolic link that leaves the source directory reaches the host's file
// system, so the build refuses to read it.
func TestCBArtifactRefusesALinkOutOfTheWorkspace(t *testing.T) {
	workspace := cbWriteWorkspace(t, "out/app.jar")
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("host"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(workspace, "out", "secret")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("app.jar", filepath.Join(workspace, "out", "latest.jar")); err != nil {
		t.Fatal(err)
	}
	var spec cbArtifactSpec
	spec.Files = cbYAMLList{"out/*.jar"}
	files, err := cbCollectArtifactFiles(workspace, spec)
	if err != nil || len(files) != 2 || string(files[1].data) != "out/app.jar" {
		t.Fatalf("a link within the workspace: files %+v, err %v", files, err)
	}
	spec.Files = cbYAMLList{"**/*"}
	if _, err := cbCollectArtifactFiles(workspace, spec); err == nil || !strings.Contains(err.Error(), "out/secret") {
		t.Fatalf("a link out of the workspace: err %v", err)
	}
}

// The ProjectArtifacts name and path examples of the API reference.
func TestCBArtifactKey(t *testing.T) {
	const buildID = "proj:0b4e0f5c-6a2d-4bfa-9b0a-5f6b1a2c3d4e"
	for _, c := range []struct {
		path, namespace, name, want string
	}{
		{"MyArtifacts", "NONE", "MyArtifact.zip", "MyArtifacts/MyArtifact.zip"},
		{"MyArtifacts", "BUILD_ID", "MyArtifact.zip", "MyArtifacts/0b4e0f5c-6a2d-4bfa-9b0a-5f6b1a2c3d4e/MyArtifact.zip"},
		{"", "NONE", "/", ""},
		{"MyArtifacts", "BUILD_ID", "/", "MyArtifacts/0b4e0f5c-6a2d-4bfa-9b0a-5f6b1a2c3d4e"},
		{"", "", "builds/7/my-artifacts", "builds/7/my-artifacts"},
	} {
		settings := map[string]any{"path": c.path, "namespaceType": c.namespace}
		if got := cbArtifactKey(settings, buildID, c.name); got != c.want {
			t.Errorf("path %q namespace %q name %q: key %q, want %q", c.path, c.namespace, c.name, got, c.want)
		}
	}
}

func TestCBArtifactSpecValidation(t *testing.T) {
	for _, buildspec := range []string{
		"phases:\n  build:\n    commands: [true]\nartifacts:\n  name: x\n",
		"phases:\n  build:\n    commands: [true]\nartifacts:\n  files: ['**/*']\n  secondary-artifacts:\n    extra:\n      name: y\n",
	} {
		if _, _, err := cbBuildspecCommands(buildspec); err == nil {
			t.Errorf("accepted %q", buildspec)
		}
	}
}

// The build's shell evaluates each name after the commands; the simulator
// reads the evaluations back in declaration order.
func TestCBArtifactNames(t *testing.T) {
	spec := &cbArtifactSpec{Name: "app-$AWS_REGION", Files: cbYAMLList{"**/*"}, Secondary: map[string]cbArtifactSpec{
		"docs":  {Name: "docs-$(date +%Y)", Files: cbYAMLList{"docs/*"}},
		"empty": {Files: cbYAMLList{"x"}},
	}}
	script := cbArtifactNameScript(spec, "/codebuild/output/src")
	want := "printf '%s\\n' \"app-$AWS_REGION\" >> /codebuild/output/src/.codebuild-artifact-names\n" +
		"printf '%s\\n' \"docs-$(date +%Y)\" >> /codebuild/output/src/.codebuild-artifact-names\n"
	if script != want {
		t.Fatalf("script %q, want %q", script, want)
	}
	workspace := cbWriteWorkspace(t)
	if err := os.WriteFile(filepath.Join(workspace, cbArtifactNamesFile), []byte("app-us-east-1\ndocs-2026\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	names, err := cbReadArtifactNames(workspace, spec)
	if err != nil || names[""] != "app-us-east-1" || names["docs"] != "docs-2026" || len(names) != 2 {
		t.Fatalf("names %v, err %v", names, err)
	}
	if _, err := os.Stat(filepath.Join(workspace, cbArtifactNamesFile)); !os.IsNotExist(err) {
		t.Fatalf("the names file stayed in the workspace: %v", err)
	}
}
