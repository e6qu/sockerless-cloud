package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// cbArtifactSpec is a buildspec's artifacts section, or one of its
// secondary-artifacts entries.
type cbArtifactSpec struct {
	Files         cbYAMLList                `yaml:"files"`
	Name          string                    `yaml:"name"`
	DiscardPaths  bool                      `yaml:"discard-paths"`
	BaseDirectory string                    `yaml:"base-directory"`
	ExcludePaths  cbYAMLList                `yaml:"exclude-paths"`
	Secondary     map[string]cbArtifactSpec `yaml:"secondary-artifacts"`
}

// cbYAMLList reads a sequence, or a lone scalar as a one-entry sequence.
type cbYAMLList []string

func (l *cbYAMLList) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		*l = cbYAMLList{node.Value}
		return nil
	}
	var entries []string
	if err := node.Decode(&entries); err != nil {
		return err
	}
	*l = entries
	return nil
}

// The buildspec reference: "The artifacts/files sequence is always required,
// even when there are only secondary artifacts defined."
func (s *cbArtifactSpec) validate() error {
	if s == nil {
		return nil
	}
	if len(s.Files) == 0 {
		return fmt.Errorf("invalid buildspec: artifacts.files is required")
	}
	for id, secondary := range s.Secondary {
		if len(secondary.Files) == 0 {
			return fmt.Errorf("invalid buildspec: artifacts.secondary-artifacts.%s.files is required", id)
		}
	}
	return nil
}

// The build container writes each evaluated artifact name here, one per line,
// after the buildspec's commands; cbUploadBuildArtifacts reads and removes it
// before it collects files.
const cbArtifactNamesFile = ".codebuild-artifact-names"

type cbArtifactDefinition struct {
	identifier string // empty for the primary artifact
	spec       cbArtifactSpec
}

// Primary first, then secondary artifacts by identifier.
func (s *cbArtifactSpec) definitions() []cbArtifactDefinition {
	if s == nil {
		return nil
	}
	definitions := []cbArtifactDefinition{{spec: *s}}
	ids := make([]string, 0, len(s.Secondary))
	for id := range s.Secondary {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		definitions = append(definitions, cbArtifactDefinition{identifier: id, spec: s.Secondary[id]})
	}
	return definitions
}

// A buildspec name "uses the Shell command language", so the build's own shell
// expands it, in the build environment, once the commands have run.
func cbArtifactNameScript(spec *cbArtifactSpec, srcDir string) string {
	var script strings.Builder
	for _, definition := range spec.definitions() {
		if definition.spec.Name == "" {
			continue
		}
		fmt.Fprintf(&script, "printf '%%s\\n' \"%s\" >> %s/%s\n", definition.spec.Name, srcDir, cbArtifactNamesFile)
	}
	return script.String()
}

// cbReadArtifactNames maps each named definition to its evaluated name.
func cbReadArtifactNames(workspace string, spec *cbArtifactSpec) (map[string]string, error) {
	file := filepath.Join(workspace, cbArtifactNamesFile)
	data, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	if err := os.Remove(file); err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	names := map[string]string{}
	for _, definition := range spec.definitions() {
		if definition.spec.Name == "" {
			continue
		}
		if len(lines) == 0 {
			return nil, fmt.Errorf("the build environment evaluated fewer artifact names than the buildspec declares")
		}
		names[definition.identifier], lines = lines[0], lines[1:]
	}
	return names, nil
}

type cbArtifactUpload struct {
	Artifacts          map[string]any
	SecondaryArtifacts []map[string]any
	// Failure fails the UPLOAD_ARTIFACTS phase, and with it the build.
	Failure string
}

// cbUploadBuildArtifacts uploads a succeeded build's artifacts to Amazon S3 as
// its service role and reports where they landed. It reads the workspace, so
// it runs before cbCompleteBuild releases it.
func cbUploadBuildArtifacts(build CBBuild) (cbArtifactUpload, bool) {
	project := build.Project
	upload := cbArtifactUpload{
		Artifacts:          cbBuildArtifacts(project.Artifacts),
		SecondaryArtifacts: cbBuildArtifactsList(project.SecondaryArtifacts),
	}
	var spec *cbArtifactSpec
	if build.BuildPlan != nil {
		spec = build.BuildPlan.Artifacts
	}
	if spec == nil || build.Workspace == "" {
		return upload, false
	}
	names, err := cbReadArtifactNames(build.Workspace, spec)
	if err != nil {
		upload.Failure = err.Error()
		return upload, true
	}
	secondaryIndex := map[string]int{}
	for i, artifact := range project.SecondaryArtifacts {
		secondaryIndex[cbString(artifact["artifactIdentifier"])] = i
	}
	actor := awsActor{Service: "codebuild.amazonaws.com", Source: build.Arn, Role: project.ServiceRole}
	for _, definition := range spec.definitions() {
		settings, reported := project.Artifacts, upload.Artifacts
		if definition.identifier != "" {
			i, ok := secondaryIndex[definition.identifier]
			if !ok {
				upload.Failure = "secondary-artifacts." + definition.identifier +
					" matches no artifactIdentifier of the project's secondaryArtifacts"
				return upload, true
			}
			settings, reported = project.SecondaryArtifacts[i], upload.SecondaryArtifacts[i]
		}
		if !strings.EqualFold(cbString(settings["type"]), "S3") {
			continue
		}
		name := cbString(settings["name"])
		if override, _ := settings["overrideArtifactName"].(bool); override {
			if evaluated, ok := names[definition.identifier]; ok && evaluated != "" {
				name = evaluated
			}
		}
		location, sums, err := cbUploadArtifact(actor, build, settings, name, definition.spec)
		if err != nil {
			upload.Failure = err.Error()
			return upload, true
		}
		reported["location"] = location
		for member, value := range sums {
			reported[member] = value
		}
	}
	return upload, true
}

// ProjectArtifacts.encryptionDisabled "is valid only if your artifacts type is
// Amazon S3. If this is set with another artifacts type, an
// invalidInputException is thrown."
func cbValidateArtifactEncryption(primary map[string]any, secondary []map[string]any) error {
	for _, artifacts := range append([]map[string]any{primary}, secondary...) {
		if disabled, _ := artifacts["encryptionDisabled"].(bool); disabled && !strings.EqualFold(cbString(artifacts["type"]), "S3") {
			return fmt.Errorf("encryptionDisabled is valid only for artifacts of type S3, not %s", cbString(artifacts["type"]))
		}
	}
	return nil
}

// The object key is path, then the build ID when namespaceType is BUILD_ID,
// then name; a name of "/" stores the artifact at that prefix itself.
func cbArtifactKey(settings map[string]any, buildID, name string) string {
	var parts []string
	if p := strings.Trim(cbString(settings["path"]), "/"); p != "" {
		parts = append(parts, p)
	}
	if strings.EqualFold(cbString(settings["namespaceType"]), "BUILD_ID") {
		if _, id, found := strings.Cut(buildID, ":"); found {
			buildID = id
		}
		parts = append(parts, buildID)
	}
	if n := strings.Trim(name, "/"); n != "" {
		parts = append(parts, n)
	}
	return strings.Join(parts, "/")
}

func cbUploadArtifact(actor awsActor, build CBBuild, settings map[string]any, name string, spec cbArtifactSpec) (string, map[string]any, error) {
	bucket := cbString(settings["location"])
	if bucket == "" {
		return "", nil, fmt.Errorf("artifacts.location names no Amazon S3 bucket")
	}
	if name == "" {
		return "", nil, fmt.Errorf("artifacts.name is required for S3 artifacts")
	}
	files, err := cbCollectArtifactFiles(build.Workspace, spec)
	if err != nil {
		return "", nil, err
	}
	if len(files) == 0 {
		return "", nil, fmt.Errorf("no matching artifact paths found")
	}
	key := cbArtifactKey(settings, build.ID, name)
	header := http.Header{"X-Amz-Meta-Codebuild-Buildarn": {build.Arn}}
	if disabled, _ := settings["encryptionDisabled"].(bool); !disabled {
		header.Set("X-Amz-Server-Side-Encryption", "aws:kms")
		if build.EncryptionKey != "" {
			header.Set("X-Amz-Server-Side-Encryption-Aws-Kms-Key-Id", build.EncryptionKey)
		}
	}
	put := func(objectKey string, body []byte) error {
		status, _, response, err := awsCall(context.Background(), actor, "s3", http.MethodPut,
			"/"+bucket+"/"+(&url.URL{Path: objectKey}).EscapedPath(), header.Clone(), body)
		if err != nil {
			return fmt.Errorf("upload s3://%s/%s: %w", bucket, objectKey, err)
		}
		if status >= http.StatusBadRequest {
			code, message := awsXMLError(response)
			return fmt.Errorf("upload s3://%s/%s: %s: %s", bucket, objectKey, code, message)
		}
		return nil
	}
	location := awsARNOf("s3", "", "", bucket)
	if key != "" {
		location += "/" + key
	}
	if !strings.EqualFold(cbString(settings["packaging"]), "ZIP") {
		for _, file := range files {
			objectKey := file.output
			if key != "" {
				objectKey = key + "/" + file.output
			}
			if err := put(objectKey, file.data); err != nil {
				return "", nil, err
			}
		}
		return location, nil, nil
	}
	if key == "" {
		return "", nil, fmt.Errorf("artifacts with ZIP packaging need a name or path that names the ZIP object")
	}
	archive, err := cbZipArtifactFiles(files)
	if err != nil {
		return "", nil, err
	}
	if err := put(key, archive); err != nil {
		return "", nil, err
	}
	sha := sha256.Sum256(archive)
	sum := md5.Sum(archive)
	return location, map[string]any{"sha256sum": hex.EncodeToString(sha[:]), "md5sum": hex.EncodeToString(sum[:])}, nil
}

type cbArtifactFile struct {
	output string
	data   []byte
	mode   fs.FileMode
}

// files and exclude-paths are relative to each base directory, which
// base-directory names or matches among the source's directories; the base
// directory itself is not part of the output path.
func cbCollectArtifactFiles(workspace string, spec cbArtifactSpec) ([]cbArtifactFile, error) {
	roots := []string{workspace}
	if spec.BaseDirectory != "" {
		roots = cbExpandArtifactDirs(workspace, strings.Split(strings.Trim(spec.BaseDirectory, "/"), "/"))
	}
	byOutput := map[string]cbArtifactFile{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if !cbArtifactPathMatches(spec.Files, rel) || cbArtifactPathMatches(spec.ExcludePaths, rel) {
				return nil
			}
			data, mode, err := cbReadWorkspaceFile(workspace, p)
			if err != nil {
				return err
			}
			output := rel
			if spec.DiscardPaths {
				output = path.Base(rel)
			}
			byOutput[output] = cbArtifactFile{output: output, data: data, mode: mode}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	files := make([]cbArtifactFile, 0, len(byOutput))
	for _, file := range byOutput {
		files = append(files, file)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].output < files[j].output })
	return files, nil
}

func cbArtifactPathMatches(patterns []string, rel string) bool {
	for _, pattern := range patterns {
		if cbReportPathMatches(strings.TrimPrefix(pattern, "./"), rel) {
			return true
		}
	}
	return false
}

// cbExpandArtifactDirs returns the directories under dir that segments name,
// each segment a literal name or a glob.
func cbExpandArtifactDirs(dir string, segments []string) []string {
	if len(segments) == 0 {
		return []string{dir}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if ok, err := path.Match(segments[0], entry.Name()); err != nil || !ok {
			continue
		}
		dirs = append(dirs, cbExpandArtifactDirs(filepath.Join(dir, entry.Name()), segments[1:])...)
	}
	return dirs
}

// cbReadWorkspaceFile reads a file the build wrote, following a symbolic link
// only as far as the source directory reaches: the build environment's own
// file system lies outside it, and the host's must stay out of reach.
func cbReadWorkspaceFile(workspace, file string) ([]byte, fs.FileMode, error) {
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return nil, 0, err
	}
	resolved, err := filepath.EvalSymlinks(file)
	if err != nil {
		return nil, 0, fmt.Errorf("read %s: %w", file, err)
	}
	if rel, err := filepath.Rel(root, resolved); err != nil || !filepath.IsLocal(rel) {
		rel, _ := filepath.Rel(workspace, file)
		return nil, 0, fmt.Errorf("%s is a symbolic link out of the source directory", filepath.ToSlash(rel))
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		rel, _ := filepath.Rel(workspace, file)
		return nil, 0, fmt.Errorf("%s is not a regular file", filepath.ToSlash(rel))
	}
	data, err := os.ReadFile(resolved)
	return data, info.Mode().Perm(), err
}

func cbZipArtifactFiles(files []cbArtifactFile) ([]byte, error) {
	var buf bytes.Buffer
	archive := zip.NewWriter(&buf)
	for _, file := range files {
		header := &zip.FileHeader{Name: file.output, Method: zip.Deflate}
		header.SetMode(file.mode)
		w, err := archive.CreateHeader(header)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(file.data); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
