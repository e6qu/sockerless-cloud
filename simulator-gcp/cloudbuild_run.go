package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/archive"
	"github.com/e6qu/sockerless-cloud/sim/buildrun"
	"github.com/e6qu/sockerless-cloud/sim/workload"
)

// cloudBuildWorkspace is where Cloud Build mounts the build's source in every
// step's container.
const cloudBuildWorkspace = "/workspace"

// cloudBuildWorkerDiskBytes is the disk of a default-pool Cloud Build worker,
// which bounds how far a source archive can expand.
const cloudBuildWorkerDiskBytes = 100 << 30

// cloudBuildScriptDir holds the files a step's script runs from.
const cloudBuildScriptDir = "/.cloudbuild/scripts"

// cbMaxAllowedExitCode is the largest code allowExitCodes takes.
const cbMaxAllowedExitCode = 255

var cbVolumeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

var errCBStepTimedOut = errors.New("step timed out")

// cbStepDeps is the step graph waitFor declares
// (cloudbuild-step-order.md.gz): a step waits for the steps it names, for
// nothing when it names only "-", and for every earlier step when it names
// none.
func cbStepDeps(steps []*BuildStep) [][]int {
	ids := map[string]int{}
	deps := make([][]int, len(steps))
	for i, step := range steps {
		var waitFor []string
		if step != nil {
			waitFor = step.WaitFor
		}
		switch {
		case len(waitFor) == 0:
			for j := range i {
				deps[i] = append(deps[i], j)
			}
		case slices.Equal(waitFor, []string{"-"}):
		default:
			for _, id := range waitFor {
				deps[i] = append(deps[i], ids[id])
			}
		}
		if step != nil && step.ID != "" {
			ids[step.ID] = i
		}
	}
	return deps
}

func cbDuration(field, value string) (time.Duration, error) {
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 || !strings.HasSuffix(value, "s") {
		return 0, apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT", "%s %q is not a positive duration in seconds", field, value)
	}
	return d, nil
}

// cbCheckSteps holds a build's steps to the rules of the Build schema and the
// build configuration pages.
func cbCheckSteps(b Build) error {
	ids := map[string]bool{}
	volumeUse := map[string]int{}
	for i, step := range b.Steps {
		if step == nil {
			continue
		}
		if step.Name == "" {
			return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT", "build step %d must specify a name", i)
		}
		for _, id := range step.WaitFor {
			if id == "-" {
				if len(step.WaitFor) > 1 {
					return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT",
						"build step %d waits for \"-\" and other steps; \"-\" stands alone", i)
				}
				continue
			}
			if !ids[id] {
				return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT",
					"build step %d waits for %q, which no earlier step declares as its id", i, id)
			}
		}
		if step.ID != "" {
			if ids[step.ID] {
				return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT", "build step id %q is used more than once", step.ID)
			}
			ids[step.ID] = true
		}
		if step.Script != "" && (len(step.Args) > 0 || step.Entrypoint != "") {
			return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT",
				"build step %d specifies script together with args or entrypoint", i)
		}
		if step.Timeout != "" {
			if _, err := cbDuration(fmt.Sprintf("build step %d timeout", i), step.Timeout); err != nil {
				return err
			}
		}
		for _, code := range step.AllowExitCodes {
			if code < 0 || code > cbMaxAllowedExitCode {
				return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT",
					"build step %d allows exit code %d; allowExitCodes takes 0 to %d", i, code, cbMaxAllowedExitCode)
			}
		}
		paths := map[string]bool{}
		for _, v := range step.Volumes {
			if err := cbCheckVolume(fmt.Sprintf("build step %d", i), v, paths); err != nil {
				return err
			}
			volumeUse[v.Name]++
		}
	}
	global := map[string]bool{}
	for _, v := range cbOptionVolumes(b) {
		if err := cbCheckVolume("options", v, map[string]bool{}); err != nil {
			return err
		}
		global[v.Name] = true
	}
	for name, uses := range volumeUse {
		if global[name] {
			return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT",
				"volume %q is declared both by the build's options and by a step", name)
		}
		if uses < 2 {
			return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT",
				"volume %q is used by only one build step; a named volume is shared by at least two", name)
		}
	}
	return nil
}

func cbCheckVolume(owner string, v BuildVolume, paths map[string]bool) error {
	switch {
	case !cbVolumeName.MatchString(v.Name):
		return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT", "%s volume name %q is not a valid Docker volume name", owner, v.Name)
	case !path.IsAbs(v.Path):
		return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT", "%s volume %q path %q is not absolute", owner, v.Name, v.Path)
	case path.Clean(v.Path) == cloudBuildWorkspace || strings.HasPrefix(path.Clean(v.Path), cloudBuildWorkspace+"/"):
		return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT", "%s volume %q path %q is reserved for the workspace", owner, v.Name, v.Path)
	case paths[path.Clean(v.Path)]:
		return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT", "%s mounts two volumes at %q", owner, v.Path)
	}
	paths[path.Clean(v.Path)] = true
	return nil
}

func cbOptionVolumes(b Build) []BuildVolume {
	raw, _ := cbOption(b, "volumes")
	items, _ := raw.([]any)
	var out []BuildVolume
	for _, item := range items {
		m, _ := item.(map[string]any)
		name, _ := m["name"].(string)
		p, _ := m["path"].(string)
		out = append(out, BuildVolume{Name: name, Path: p})
	}
	return out
}

func cbOptionStrings(b Build, name string) []string {
	raw, _ := cbOption(b, name)
	items, _ := raw.([]any)
	var out []string
	for _, item := range items {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// cbAdmitBuild refuses, before a build is queued, what CreateBuild refuses:
// invalid secrets, steps or substitutions. A trigger's builds take their
// substitutions loosely, so only their steps are checked.
func cbAdmitBuild(b Build) error {
	if err := cbValidateSecretEnv(b); err != nil {
		return err
	}
	if err := cbCheckSteps(b); err != nil {
		return err
	}
	if b.Timeout != "" {
		if _, err := cbDuration("timeout", b.Timeout); err != nil {
			return err
		}
	}
	if cbTriggered(b) {
		return nil
	}
	if err := cbCheckSubstitutionKeys(b); err != nil {
		return err
	}
	if _, _, err := cbSubstitutedBuild(b); err != nil {
		return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT", "invalid build: %v", err)
	}
	return nil
}

// cbStepFailure is a step whose failure fails its build.
type cbStepFailure struct {
	index    int
	name     string
	exitCode int
	timedOut bool
	err      error
}

func (f *cbStepFailure) Error() string {
	switch {
	case f.timedOut:
		return fmt.Sprintf("build step %d %q failed: step timed out", f.index, f.name)
	case f.exitCode != 0:
		return fmt.Sprintf("build step %d %q failed: step exited with non-zero status: %d", f.index, f.name, f.exitCode)
	}
	return fmt.Sprintf("build step %d %q failed: %v", f.index, f.name, f.err)
}

// cbFailureAllowed: allowExitCodes, when set, decides alone; otherwise
// allowFailure tolerates any failure.
func cbFailureAllowed(step *BuildStep, exitCode int, timedOut bool) bool {
	if len(step.AllowExitCodes) > 0 {
		return !timedOut && exitCode != 0 && slices.Contains(step.AllowExitCodes, int32(exitCode))
	}
	return step.AllowFailure
}

// cbRun is one build's execution: its steps with their substitutions applied,
// the workspace and volumes they share, and what it pushed.
type cbRun struct {
	build        Build
	subs         *cbSubstituter
	workDir      string
	scriptDir    string
	volumePrefix string
	dockerEnv    []string
	secrets      map[string]string

	mu         sync.Mutex
	pushed     []string
	stepImages []string
}

// executeBuild downloads the build's source from Cloud Storage, extracts it,
// resolves secretEnv through Secret Manager, runs the steps as their waitFor
// orders them and pushes the build's images, returning the final record with
// status and finishTime set.
func executeBuild(ctx context.Context, b Build) Build {
	b.StartTime = time.Now().UTC().Format(time.RFC3339)
	b.Status = "WORKING"
	// Cloud Build moves a build QUEUED → WORKING before its first step runs,
	// which tells a client the build is live and cancellable. Never overwrite a
	// cancel that already landed.
	cbBuilds.Update(b.ID, func(stored *Build) {
		if stored.Status == "QUEUED" {
			stored.Status = "WORKING"
			stored.StartTime = b.StartTime
			for _, step := range stored.Steps {
				if step != nil {
					step.Status = "QUEUED"
				}
			}
		}
	})

	fail := func(kind, msg string) Build {
		b.Status = "FAILURE"
		b.StatusDetail = msg
		if kind != "" {
			b.FailureInfo = &FailureInfo{Type: kind, Detail: msg}
		}
		b.FinishTime = time.Now().UTC().Format(time.RFC3339)
		return b
	}

	expanded, subs, err := cbSubstitutedBuild(b)
	if err != nil {
		return fail("", fmt.Sprintf("invalid build: %v", err))
	}
	workDir, err := os.MkdirTemp("", "sim-cloudbuild-*")
	if err != nil {
		return fail("", fmt.Sprintf("tempdir: %v", err))
	}
	defer os.RemoveAll(workDir)
	scriptDir, err := os.MkdirTemp("", "sim-cloudbuild-scripts-*")
	if err != nil {
		return fail("", fmt.Sprintf("tempdir: %v", err))
	}
	defer os.RemoveAll(scriptDir)

	if b.Source != nil && b.Source.StorageSource != nil {
		data, err := GCSObjectBytes(b.Source.StorageSource.Bucket, b.Source.StorageSource.Object)
		if err != nil {
			return fail("FETCH_SOURCE_FAILED", fmt.Sprintf("fetch source object %s in bucket %s: %v",
				b.Source.StorageSource.Object, b.Source.StorageSource.Bucket, err))
		}
		if err := extractCloudBuildSource(data, workDir); err != nil {
			return fail("FETCH_SOURCE_FAILED", fmt.Sprintf("extract source: %v", err))
		}
	}
	dockerConfigDir, err := cloudBuildDockerConfig(b, workDir)
	if err != nil {
		return fail("", fmt.Sprintf("docker configuration: %v", err))
	}
	defer os.RemoveAll(dockerConfigDir)

	secretValues := map[string]string{}
	if b.AvailableSecrets != nil {
		for _, sm := range b.AvailableSecrets.SecretManager {
			payload, err := resolveSecretManagerReference(sm.VersionName)
			if err != nil {
				return fail("", fmt.Sprintf("resolve secret %s: %v", sm.VersionName, err))
			}
			secretValues[sm.Env] = string(payload)
		}
	}

	run := &cbRun{
		build:        expanded,
		subs:         subs,
		workDir:      workDir,
		scriptDir:    scriptDir,
		volumePrefix: "cloudbuild-" + b.ID + "-",
		dockerEnv:    sim.DockerConfigEnv(dockerConfigDir),
		secrets:      secretValues,
		stepImages:   make([]string, len(expanded.Steps)),
	}
	defer run.cleanup()
	if err := buildrun.Run(ctx, cbStepDeps(expanded.Steps), run.step); err != nil {
		var failure *cbStepFailure
		if errors.As(err, &failure) && ctx.Err() == nil {
			return fail("USER_BUILD_STEP", "Build step failure: "+failure.Error())
		}
		return fail("", err.Error())
	}

	images, kind, err := run.pushImages(ctx)
	if err != nil {
		return fail(kind, err.Error())
	}
	b.Results = &BuildResults{Images: images, BuildStepImages: run.stepImages}
	b.Status = "SUCCESS"
	b.FinishTime = time.Now().UTC().Format(time.RFC3339)
	return b
}

// mark records a step's progress on the stored build. Step status is only
// guaranteed at completion, but a client reads it while the build runs.
func (r *cbRun) mark(i int, change func(*BuildStep)) {
	cbBuilds.Update(r.build.ID, func(stored *Build) {
		if i >= len(stored.Steps) || stored.Steps[i] == nil {
			return
		}
		if stored.Steps[i].Timing == nil {
			stored.Steps[i].Timing = &BuildTiming{}
		}
		change(stored.Steps[i])
	})
}

func (r *cbRun) step(ctx context.Context, i int) error {
	step := r.build.Steps[i]
	if step == nil {
		return nil
	}
	r.mark(i, func(s *BuildStep) {
		s.Status = "WORKING"
		s.Timing.StartTime = time.Now().UTC().Format(time.RFC3339)
	})
	stepCtx := ctx
	if step.Timeout != "" {
		limit, _ := time.ParseDuration(step.Timeout)
		var cancel context.CancelFunc
		stepCtx, cancel = context.WithTimeoutCause(ctx, limit, errCBStepTimedOut)
		defer cancel()
	}
	var exitCode int
	var err error
	if strings.HasPrefix(step.Name, "gcr.io/cloud-builders/docker") && step.Script == "" {
		exitCode, err = r.runDockerStep(stepCtx, step)
	} else {
		exitCode, err = r.runContainerStep(stepCtx, i, step)
	}
	timedOut := err != nil && ctx.Err() == nil && errors.Is(context.Cause(stepCtx), errCBStepTimedOut)
	status := "SUCCESS"
	switch {
	case err == nil:
	case ctx.Err() != nil && errors.Is(context.Cause(ctx), context.DeadlineExceeded):
		status = "TIMEOUT"
	case ctx.Err() != nil:
		status = "CANCELLED"
	case timedOut:
		status = "TIMEOUT"
	default:
		status = "FAILURE"
	}
	r.mark(i, func(s *BuildStep) {
		s.Status = status
		s.ExitCode = int32(exitCode)
		s.Timing.EndTime = time.Now().UTC().Format(time.RFC3339)
	})
	if err == nil || ctx.Err() != nil {
		return err
	}
	if cbFailureAllowed(step, exitCode, timedOut) {
		return nil
	}
	return &cbStepFailure{index: i, name: step.Name, exitCode: exitCode, timedOut: timedOut, err: err}
}

// env is a step's environment: the substitutions when it maps them, then the
// build's options.env, then its own env, each later one winning.
func (r *cbRun) env(step *BuildStep) map[string]string {
	env := map[string]string{}
	automap := cbOptionBool(r.build, "automapSubstitutions")
	if step.AutomapSubstitutions != nil {
		automap = *step.AutomapSubstitutions
	}
	var layers [][]string
	if automap {
		layers = append(layers, r.subs.env())
	}
	layers = append(layers, cbOptionStrings(r.build, "env"), step.Env)
	for _, layer := range layers {
		for _, e := range layer {
			name, value, _ := strings.Cut(e, "=")
			env[name] = value
		}
	}
	for _, name := range append(cbOptionStrings(r.build, "secretEnv"), step.SecretEnv...) {
		if v, ok := r.secrets[name]; ok {
			env[name] = v
		}
	}
	return env
}

// runDockerStep runs one `gcr.io/cloud-builders/docker` step with the host's
// docker CLI. A `push` step pushes to the registry the target names; the
// build drops the local copy when it ends, so a workload pulls the image from
// the registry as on Google Cloud.
func (r *cbRun) runDockerStep(ctx context.Context, step *BuildStep) (int, error) {
	if _, err := exec.LookPath("docker"); err != nil {
		return 0, fmt.Errorf("docker CLI not available: %w", err)
	}
	env := append(os.Environ(), r.dockerEnv...)
	for name, value := range r.env(step) {
		env = append(env, name+"="+value)
	}
	args := step.Args
	switch {
	case len(args) >= 2 && args[0] == "push":
		r.mu.Lock()
		r.pushed = append(r.pushed, args[1])
		r.mu.Unlock()
	case len(args) >= 1 && args[0] == "build":
		args = append(workload.DockerBuildInvocation(ctx, env), args[1:]...)
	}
	dir, err := cloudBuildStepDir(r.workDir, step.Dir)
	if err != nil {
		return 0, err
	}
	cmd := workload.DockerCommand(ctx, nil, args...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && ctx.Err() == nil {
		cloudBuildLogger.Info().Str("step", step.Name).Str("output", tailLines(string(out), cloudBuildStepOutputLines)).
			Msg("Cloud Build docker step failed")
		return exit.ExitCode(), fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return 0, err
}

// cloudBuildStepDir resolves a step's dir against the host directory that
// stands in for /workspace. Cloud Build resolves a relative dir against
// /workspace; an absolute dir names a path in the step's container, which on
// the simulator's host exists only inside /workspace.
func cloudBuildStepDir(workDir, dir string) (string, error) {
	rel := dir
	if path.IsAbs(dir) {
		var ok bool
		if rel, ok = strings.CutPrefix(path.Clean(dir), cloudBuildWorkspace); !ok || (rel != "" && rel[0] != '/') {
			return "", fmt.Errorf("step dir %q is outside %s, which is all a step on this host can reach", dir, cloudBuildWorkspace)
		}
		rel = strings.TrimPrefix(rel, "/")
	}
	if rel == "" {
		return workDir, nil
	}
	if !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", fmt.Errorf("step dir %q leaves %s", dir, cloudBuildWorkspace)
	}
	return filepath.Join(workDir, filepath.FromSlash(rel)), nil
}

// extractCloudBuildSource unpacks a Cloud Storage source into workDir. Cloud
// Build takes "a zipped (.zip) or gzipped archive file (.tar.gz)"; a zip is
// recognised by its local-file-header signature.
func extractCloudBuildSource(data []byte, workDir string) error {
	if bytes.HasPrefix(data, []byte("PK\x03\x04")) {
		return archive.ExtractZip(data, workDir, cloudBuildWorkerDiskBytes)
	}
	return archive.ExtractTar(bytes.NewReader(data), workDir, cloudBuildWorkerDiskBytes)
}

// stepScript writes a step's script where the step's container runs it: with
// its own shebang, or under /bin/sh when it has none
// (cloudbuild-run-bash-scripts.md.gz).
func (r *cbRun) stepScript(i int, script string) (string, error) {
	if !strings.HasPrefix(script, "#!") {
		script = "#!/bin/sh\n" + script
	}
	name := fmt.Sprintf("step-%d", i)
	if err := os.WriteFile(filepath.Join(r.scriptDir, name), []byte(script), 0o755); err != nil {
		return "", err
	}
	return path.Join(cloudBuildScriptDir, name), nil
}

// runContainerStep runs a build step the way Cloud Build runs every step: as
// a container of the step's builder image with the build's workspace mounted
// at /workspace and its volumes at their paths, in the step's dir, under its
// entrypoint and args or its script, and its environment. A builder on
// Artifact Registry or Container Registry is pulled with an access token of
// the build's service account. It returns the container's exit code.
func (r *cbRun) runContainerStep(ctx context.Context, i int, step *BuildStep) (int, error) {
	if _, err := cloudBuildStepDir(r.workDir, step.Dir); err != nil {
		return 0, err
	}
	registryAuth := ""
	if imageOnGoogleRegistry(step.Name) {
		account, err := cloudBuildServiceAccount(r.build)
		if err != nil {
			return 0, err
		}
		now := time.Now()
		registryAuth = sim.RegistryCredential(arUserAccessToken, signAccessToken(account, now, now.Add(time.Hour)))
	}
	binds := []string{r.workDir + ":" + cloudBuildWorkspace}
	for _, v := range append(cbOptionVolumes(r.build), step.Volumes...) {
		binds = append(binds, r.volumePrefix+v.Name+":"+v.Path)
	}
	var command, args []string
	if step.Entrypoint != "" {
		command = []string{step.Entrypoint}
	}
	args = step.Args
	if step.Script != "" {
		script, err := r.stepScript(i, step.Script)
		if err != nil {
			return 0, err
		}
		binds = append(binds, r.scriptDir+":"+cloudBuildScriptDir+":ro")
		command, args = []string{script}, nil
	}
	pullStarted := time.Now().UTC().Format(time.RFC3339)
	platform, err := workload.LocalImagePlatform(ctx, step.Name, registryAuth)
	if err != nil {
		return 0, err
	}
	r.mark(i, func(s *BuildStep) {
		s.PullTiming = &BuildTiming{StartTime: pullStarted, EndTime: time.Now().UTC().Format(time.RFC3339)}
	})
	output := &cloudBuildStepOutput{}
	netw, err := gcpPlatformNetwork(ctx)
	if err != nil {
		return 0, err
	}
	cfg := sim.ContainerConfig{
		Image:        step.Name,
		Architecture: platform,
		RegistryAuth: registryAuth,
		Command:      command,
		Args:         args,
		Env:          r.env(step),
		Binds:        binds,
		WorkingDir:   cloudBuildStepContainerDir(step.Dir),
		Labels:       map[string]string{cloudBuildStepLabel: r.build.ID},
		Sandbox:      SandboxCloudBuild,
	}
	netw.apply(&cfg)
	backend, err := gcpPlacement.For(placementCloudBuild)
	if err != nil {
		return 0, err
	}
	handle, err := backend.Place(ctx, cfg, output)
	if err != nil {
		return 0, err
	}
	r.recordStepImage(i, step.Name)
	exited := make(chan sim.ProcessResult, 1)
	go func() { exited <- handle.Wait() }()
	var result sim.ProcessResult
	select {
	case result = <-exited:
	case <-ctx.Done():
		handle.Cancel()
		<-exited
		return 0, context.Cause(ctx)
	}
	if result.Error != nil {
		return 0, result.Error
	}
	if result.ExitCode != 0 {
		cloudBuildLogger.Info().Str("build", r.build.ID).Int("step", i).Int("exitCode", result.ExitCode).
			Str("output", output.tail()).Msg("Cloud Build step failed")
		return result.ExitCode, fmt.Errorf("exit status %d", result.ExitCode)
	}
	return 0, nil
}

// recordStepImage keeps the digest of the image a step ran, which the build's
// results list in step order.
func (r *cbRun) recordStepImage(i int, image string) {
	inspect, err := sim.DockerClient().ImageInspect(context.Background(), image)
	if err != nil {
		return
	}
	for _, repoDigest := range inspect.RepoDigests {
		if _, digest, found := strings.Cut(repoDigest, "@"); found {
			r.mu.Lock()
			r.stepImages[i] = digest
			r.mu.Unlock()
			return
		}
	}
}

// pushImages pushes the build's images once every step has succeeded, with
// the build's service account's credentials, and returns them with the
// digests the registry stored. A failure names its FailureInfo type.
func (r *cbRun) pushImages(ctx context.Context) ([]BuiltImage, string, error) {
	engine := sim.DockerClient()
	var built []BuiltImage
	for _, ref := range r.build.Images {
		if _, err := engine.ImageInspect(ctx, ref); err != nil {
			return nil, "PUSH_IMAGE_NOT_FOUND", fmt.Errorf("failed to find one or more images after execution of build steps: [%s]", ref)
		}
		registryAuth := ""
		if imageOnGoogleRegistry(ref) {
			account, err := cloudBuildServiceAccount(r.build)
			if err != nil {
				return nil, "PUSH_FAILED", err
			}
			now := time.Now()
			registryAuth = sim.RegistryCredential(arUserAccessToken, signAccessToken(account, now, now.Add(time.Hour)))
		}
		started := time.Now().UTC().Format(time.RFC3339)
		r.mu.Lock()
		r.pushed = append(r.pushed, ref)
		r.mu.Unlock()
		digest, err := buildrun.Push(ctx, engine, ref, registryAuth, io.Discard)
		if err != nil {
			return nil, "PUSH_FAILED", fmt.Errorf("failed to push image %s: %v", ref, err)
		}
		built = append(built, BuiltImage{Name: ref, Digest: digest,
			PushTiming: &BuildTiming{StartTime: started, EndTime: time.Now().UTC().Format(time.RFC3339)}})
	}
	return built, "", nil
}

// cleanup drops the build's volumes and the local copies of what it pushed:
// the worker that held them is gone once a build ends.
func (r *cbRun) cleanup() {
	if err := sim.RemoveVolumesNamed(r.volumePrefix); err != nil {
		cloudBuildLogger.Warn().Err(err).Str("build", r.build.ID).Msg("could not remove a Cloud Build build's volumes")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ref := range r.pushed {
		if out, err := workload.DockerCommand(context.Background(), nil, "rmi", "-f", ref).CombinedOutput(); err != nil {
			cloudBuildLogger.Warn().Err(err).Str("image", ref).Str("output", strings.TrimSpace(string(out))).
				Msg("could not remove a Cloud Build build's pushed image from the build host")
		}
	}
}

// cloudBuildStepContainerDir is the directory a step runs in inside its
// container: dir itself when absolute, otherwise dir under /workspace.
func cloudBuildStepContainerDir(dir string) string {
	if path.IsAbs(dir) {
		return path.Clean(dir)
	}
	return path.Join(cloudBuildWorkspace, dir)
}

// cloudBuildStepOutput keeps the last lines a step's container wrote, which
// the simulator logs when the step fails.
type cloudBuildStepOutput struct {
	mu    sync.Mutex
	lines []string
}

const cloudBuildStepOutputLines = 20

func (o *cloudBuildStepOutput) WriteLog(line sim.LogLine) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.lines = append(o.lines, line.Text)
	if len(o.lines) > cloudBuildStepOutputLines {
		o.lines = o.lines[len(o.lines)-cloudBuildStepOutputLines:]
	}
}

func (o *cloudBuildStepOutput) tail() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return strings.TrimSpace(strings.Join(o.lines, "\n"))
}

func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}
