package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/fieldmask"
	"github.com/rs/zerolog"
)

type Build struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	ProjectID string `json:"projectId"`
	// ServiceAccount is the identity the build runs as, as
	// projects/{project}/serviceAccounts/{email}; empty means the project's
	// Cloud Build service account.
	ServiceAccount string `json:"serviceAccount,omitempty"`
	// A trigger's build template has not run and has no status, so omit it; ""
	// is not a value the enum declares.
	Status           string            `json:"status,omitempty"`
	StatusDetail     string            `json:"statusDetail,omitempty"`
	Source           *BuildSource      `json:"source,omitempty"`
	Steps            []*BuildStep      `json:"steps,omitempty"`
	Images           []string          `json:"images,omitempty"`
	CreateTime       string            `json:"createTime,omitempty"`
	StartTime        string            `json:"startTime,omitempty"`
	FinishTime       string            `json:"finishTime,omitempty"`
	LogsBucket       string            `json:"logsBucket,omitempty"`
	AvailableSecrets *AvailableSecrets `json:"availableSecrets,omitempty"`
	Secrets          []*BuildSecret    `json:"secrets,omitempty"`
	Substitutions    map[string]string `json:"substitutions,omitempty"`
	Options          map[string]any    `json:"options,omitempty"`
	Approval         *BuildApproval    `json:"approval,omitempty"`
	BuildTriggerID   string            `json:"buildTriggerId,omitempty"`
	Timeout          string            `json:"timeout,omitempty"`
	Results          *BuildResults     `json:"results,omitempty"`
	FailureInfo      *FailureInfo      `json:"failureInfo,omitempty"`
}

// cloudBuildDefaultTimeout is how long a build runs when it names no timeout:
// "Default time is 60 minutes."
const cloudBuildDefaultTimeout = 60 * time.Minute

// BuildApproval mirrors the Cloud Build v1 BuildApproval schema. A build only
// carries one when its trigger requires approval.
type BuildApproval struct {
	State  string               `json:"state,omitempty"`
	Config map[string]any       `json:"config,omitempty"`
	Result *BuildApprovalResult `json:"result,omitempty"`
}

// BuildApprovalResult mirrors the Cloud Build v1 ApprovalResult schema.
type BuildApprovalResult struct {
	Decision        string `json:"decision,omitempty"`
	Comment         string `json:"comment,omitempty"`
	URL             string `json:"url,omitempty"`
	ApproverAccount string `json:"approverAccount,omitempty"`
	ApprovalTime    string `json:"approvalTime,omitempty"`
}

type BuildSource struct {
	StorageSource *StorageSource `json:"storageSource,omitempty"`
}

type StorageSource struct {
	Bucket string `json:"bucket"`
	Object string `json:"object"`
}

type BuildStep struct {
	Name       string   `json:"name"`
	Args       []string `json:"args,omitempty"`
	Env        []string `json:"env,omitempty"`
	SecretEnv  []string `json:"secretEnv,omitempty"`
	Dir        string   `json:"dir,omitempty"`
	Entrypoint string   `json:"entrypoint,omitempty"`
	ID         string   `json:"id,omitempty"`
	WaitFor    []string `json:"waitFor,omitempty"`
	Script     string   `json:"script,omitempty"`
	// Timeout is a google.protobuf.Duration in its JSON form, such as "30s".
	Timeout              string        `json:"timeout,omitempty"`
	AllowFailure         bool          `json:"allowFailure,omitempty"`
	AllowExitCodes       []int32       `json:"allowExitCodes,omitempty"`
	AutomapSubstitutions *bool         `json:"automapSubstitutions,omitempty"`
	Volumes              []BuildVolume `json:"volumes,omitempty"`
	ExitCode             int32         `json:"exitCode,omitempty"`
	PullTiming           *BuildTiming  `json:"pullTiming,omitempty"`
	// Status and Timing are the only way a client can tell which step a running
	// build is on: the build's own status stays WORKING throughout.
	Status string       `json:"status,omitempty"`
	Timing *BuildTiming `json:"timing,omitempty"`
}

// BuildVolume is a named engine volume steps share at a path.
type BuildVolume struct {
	Name string `json:"name,omitempty"`
	Path string `json:"path,omitempty"`
}

// BuildResults is the Results a finished build reports.
type BuildResults struct {
	Images          []BuiltImage `json:"images,omitempty"`
	BuildStepImages []string     `json:"buildStepImages,omitempty"`
}

// BuiltImage is an image a build pushed from its images list.
type BuiltImage struct {
	Name       string       `json:"name,omitempty"`
	Digest     string       `json:"digest,omitempty"`
	PushTiming *BuildTiming `json:"pushTiming,omitempty"`
}

// FailureInfo names what ended a failed build.
type FailureInfo struct {
	Type   string `json:"type,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// BuildTiming is the interval a step occupied.
type BuildTiming struct {
	StartTime string `json:"startTime,omitempty"`
	EndTime   string `json:"endTime,omitempty"`
}

// AvailableSecrets binds Secret Manager references to environment
// variable names usable by steps via `secretEnv`.
type AvailableSecrets struct {
	SecretManager []*SecretManagerSecret `json:"secretManager,omitempty"`
	Inline        []*InlineSecret        `json:"inline,omitempty"`
}

// InlineSecret pairs secret environment variables with values encrypted
// under a Cloud KMS key.
type InlineSecret struct {
	KmsKeyName string            `json:"kmsKeyName,omitempty"`
	EnvMap     map[string]string `json:"envMap,omitempty"`
}

// BuildSecret is the legacy Build.secrets entry: encrypted values and the
// Cloud KMS key that decrypts them.
type BuildSecret struct {
	KmsKeyName string            `json:"kmsKeyName,omitempty"`
	SecretEnv  map[string]string `json:"secretEnv,omitempty"`
}

// cbValidateSecretEnv holds a build to the Build schema's secret rules: a
// step's secretEnv names a variable one of the build's secrets defines, each
// secret variable is defined once across the build's secrets, and each is used
// by at least one step.
func cbValidateSecretEnv(b Build) error {
	defined := map[string]bool{}
	define := func(name string) error {
		if defined[name] {
			return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT",
				"secret environment variable %q is defined more than once", name)
		}
		defined[name] = true
		return nil
	}
	encrypted := false
	if b.AvailableSecrets != nil {
		for _, sm := range b.AvailableSecrets.SecretManager {
			if sm == nil {
				continue
			}
			if err := define(sm.Env); err != nil {
				return err
			}
		}
		for _, inline := range b.AvailableSecrets.Inline {
			if inline == nil {
				continue
			}
			for _, name := range slices.Sorted(maps.Keys(inline.EnvMap)) {
				if err := define(name); err != nil {
					return err
				}
				encrypted = true
			}
		}
	}
	for _, secret := range b.Secrets {
		if secret == nil {
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(secret.SecretEnv)) {
			if err := define(name); err != nil {
				return err
			}
			encrypted = true
		}
	}
	used := map[string]bool{}
	for _, name := range cbOptionStrings(b, "secretEnv") {
		if !defined[name] {
			return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT",
				"options.secretEnv uses %q, which none of the build's secrets defines", name)
		}
		used[name] = true
	}
	for i, step := range b.Steps {
		if step == nil {
			continue
		}
		for _, name := range step.SecretEnv {
			if !defined[name] {
				return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT",
					"step #%d uses secretEnv %q, which none of the build's secrets defines", i, name)
			}
			used[name] = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(defined)) {
		if !used[name] {
			return apiRefuse(http.StatusBadRequest, "INVALID_ARGUMENT",
				"secret environment variable %q is not used by any build step", name)
		}
	}
	if encrypted {
		return apiRefuse(http.StatusNotImplemented, "NOT_IMPLEMENTED",
			"the simulator does not decrypt Cloud KMS-encrypted build secrets; use availableSecrets.secretManager")
	}
	return nil
}

type SecretManagerSecret struct {
	VersionName string `json:"versionName"`
	Env         string `json:"env"`
}

// CloudBuildOperation is the operation Cloud Build returns from CreateBuild.
type CloudBuildOperation struct {
	Name     string         `json:"name"`
	Metadata map[string]any `json:"metadata,omitempty"`
	Done     bool           `json:"done"`
	Response map[string]any `json:"response,omitempty"`
	Error    *BuildError    `json:"error,omitempty"`
}

type BuildError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type BuildTrigger struct {
	ID                    string            `json:"id,omitempty"`
	Name                  string            `json:"name,omitempty"`
	ResourceName          string            `json:"resourceName,omitempty"`
	Description           string            `json:"description,omitempty"`
	Filename              string            `json:"filename,omitempty"`
	Disabled              bool              `json:"disabled,omitempty"`
	IgnoredFiles          []string          `json:"ignoredFiles,omitempty"`
	IncludedFiles         []string          `json:"includedFiles,omitempty"`
	Substitutions         map[string]string `json:"substitutions,omitempty"`
	Tags                  []string          `json:"tags,omitempty"`
	CreateTime            string            `json:"createTime,omitempty"`
	ApprovalConfig        map[string]any    `json:"approvalConfig,omitempty"`
	TriggerTemplate       map[string]any    `json:"triggerTemplate,omitempty"`
	GitFileSource         map[string]any    `json:"gitFileSource,omitempty"`
	SourceToBuild         map[string]any    `json:"sourceToBuild,omitempty"`
	RepositoryEventConfig map[string]any    `json:"repositoryEventConfig,omitempty"`
	Github                map[string]any    `json:"github,omitempty"`
	WebhookConfig         map[string]any    `json:"webhookConfig,omitempty"`
	Build                 *Build            `json:"build,omitempty"`
}

// WorkerPool mirrors the Cloud Build v1 WorkerPool resource; the simulator
// sets the output-only name, uid, state, *Time and etag.
type WorkerPool struct {
	Name                string            `json:"name,omitempty"`
	DisplayName         string            `json:"displayName,omitempty"`
	UID                 string            `json:"uid,omitempty"`
	Annotations         map[string]string `json:"annotations,omitempty"`
	CreateTime          string            `json:"createTime,omitempty"`
	UpdateTime          string            `json:"updateTime,omitempty"`
	DeleteTime          string            `json:"deleteTime,omitempty"`
	State               string            `json:"state,omitempty"`
	PrivatePoolV1Config map[string]any    `json:"privatePoolV1Config,omitempty"`
	Etag                string            `json:"etag,omitempty"`
}

// GitHubEnterpriseConfig mirrors the Cloud Build v1 source-host config.
type GitHubEnterpriseConfig struct {
	Name          string         `json:"name,omitempty"`
	HostURL       string         `json:"hostUrl,omitempty"`
	AppID         string         `json:"appId,omitempty"`
	CreateTime    string         `json:"createTime,omitempty"`
	WebhookKey    string         `json:"webhookKey,omitempty"`
	PeeredNetwork string         `json:"peeredNetwork,omitempty"`
	Secrets       map[string]any `json:"secrets,omitempty"`
	DisplayName   string         `json:"displayName,omitempty"`
	SslCa         string         `json:"sslCa,omitempty"`
}

// BitbucketServerConfig mirrors the Cloud Build v1 Bitbucket Server config.
type BitbucketServerConfig struct {
	Name                  string           `json:"name,omitempty"`
	HostURI               string           `json:"hostUri,omitempty"`
	Secrets               map[string]any   `json:"secrets,omitempty"`
	CreateTime            string           `json:"createTime,omitempty"`
	Username              string           `json:"username,omitempty"`
	WebhookKey            string           `json:"webhookKey,omitempty"`
	APIKey                string           `json:"apiKey,omitempty"`
	ConnectedRepositories []map[string]any `json:"connectedRepositories,omitempty"`
	PeeredNetwork         string           `json:"peeredNetwork,omitempty"`
	SslCa                 string           `json:"sslCa,omitempty"`
	PeeredNetworkIPRange  string           `json:"peeredNetworkIpRange,omitempty"`
}

var cbBuilds sim.Store[Build]

var cloudBuildLogger zerolog.Logger

// cloudBuildStepLabel names the build a step container runs for.
const cloudBuildStepLabel = "sockerless-sim-build"

// cbRunning holds the cancel function of the context a build's steps run
// under, keyed by build ID, until the build's record settles. CancelBuild and
// the operation's cancel use it to terminate the running `docker` process, and
// its presence holds the build's operation open until the record settles.
var cbRunning sync.Map

var cbTriggers sim.Store[BuildTrigger]
var cbWorkerPools sim.Store[WorkerPool]
var cbGHEConfigs sim.Store[GitHubEnterpriseConfig]
var cbBitbucketConfigs sim.Store[BitbucketServerConfig]

func registerCloudBuild(srv *sim.Server) {
	cloudBuildLogger = srv.Logger()
	cbBuilds = sim.MakeStore[Build](srv.DB(), "cloudbuild_builds")
	cbTriggers = sim.MakeStore[BuildTrigger](srv.DB(), "cloudbuild_triggers")
	cbWorkerPools = sim.MakeStore[WorkerPool](srv.DB(), "cloudbuild_worker_pools")
	cbGHEConfigs = sim.MakeStore[GitHubEnterpriseConfig](srv.DB(), "cloudbuild_ghe_configs")
	cbBitbucketConfigs = sim.MakeStore[BitbucketServerConfig](srv.DB(), "cloudbuild_bitbucket_configs")

	registerCloudBuildRegional(srv)

	srv.HandleFunc("POST /v1/projects/{project}/builds", func(w http.ResponseWriter, r *http.Request) {
		project := sim.PathParam(r, "project")
		if _, ok := crmProjectNumber(project); !ok {
			crmProjectPermissionDenied(w)
			return
		}
		var build Build
		if err := sim.ReadJSON(r, &build); err != nil {
			GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid build body: %v", err)
			return
		}
		build.ID = sim.NewUUID()
		build.ProjectID = project
		build.Status = "QUEUED"
		build.CreateTime = time.Now().UTC().Format(time.RFC3339)
		build.Name = fmt.Sprintf("projects/%s/locations/global/builds/%s", project, build.ID)
		if err := cbAdmitBuild(build); err != nil {
			writeAPIError(w, err)
			return
		}

		cbBuilds.Put(build.ID, build)
		cbWriteBuildOperation(w, project, startCloudBuild(build))
	})

	srv.HandleFunc("POST /v1/projects/{project}/triggers", handleCreateBuildTrigger)
	srv.HandleFunc("GET /v1/projects/{project}/triggers", handleListBuildTriggers)
	srv.HandleFunc("GET /v1/projects/{project}/triggers/{trigger}", handleGetBuildTrigger)
	srv.HandleFunc("PATCH /v1/projects/{project}/triggers/{trigger}", handleUpdateBuildTrigger)
	srv.HandleFunc("DELETE /v1/projects/{project}/triggers/{trigger}", handleDeleteBuildTrigger)

	srv.HandleFunc("GET /v1/projects/{project}/builds", handleListBuilds)

	srv.HandleFunc("GET /v1/projects/{project}/builds/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := sim.PathParam(r, "id")
		build, ok := cbBuilds.Get(id)
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "build %s not found", id)
			return
		}
		sim.WriteJSON(w, http.StatusOK, build)
	})

	// The document declares CancelBuild on both the global and the regional path,
	// naming the same build. ServeMux cannot match `{id}:cancel`, so each mount
	// takes one wildcard and parses the colon suffix.
	cancelBuild := func(w http.ResponseWriter, r *http.Request) {
		idAction := sim.PathParam(r, "idAction")
		id, action, found := strings.Cut(idAction, ":")
		if found && cbBuildActionHandled(w, r, sim.PathParam(r, "project"), id, action) {
			return
		}
		if !found || action != "cancel" {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "unknown build action %q", idAction)
			return
		}
		build, ok := cancelCloudBuild(id)
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "build %s not found", id)
			return
		}
		sim.WriteJSON(w, http.StatusOK, build)
	}
	srv.HandleFunc("POST /v1/projects/{project}/builds/{idAction}", cancelBuild)
	srv.HandleFunc("POST /v1/projects/{project}/locations/{location}/builds/{idAction}", cancelBuild)

	// The Go SDK polls build operations at GET /v1/{name=operations/**}.
	srv.HandleFunc("GET /v1/operations/build/{project}/{id}", func(w http.ResponseWriter, r *http.Request) {
		project := sim.PathParam(r, "project")
		id := sim.PathParam(r, "id")
		build, ok := cbBuilds.Get(id)
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "operation for build %s not found", id)
			return
		}
		cbWriteBuildOperation(w, project, build)
	})

	// The {+name} template captures the whole operation name tail.
	srv.HandleFunc("GET /v1/operations/{operation...}", handleCloudBuildGetOperation)

	// Regional builds read the same records as the global endpoints.
	srv.HandleFunc("GET /v1/projects/{project}/locations/{location}/builds", handleListBuilds)
	srv.HandleFunc("GET /v1/projects/{project}/locations/{location}/builds/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := sim.PathParam(r, "id")
		build, ok := cbBuilds.Get(id)
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "build %s not found", id)
			return
		}
		sim.WriteJSON(w, http.StatusOK, build)
	})

	srv.HandleFunc("GET /v1/projects/{project}/locations/{location}/defaultServiceAccount", func(w http.ResponseWriter, r *http.Request) {
		project := sim.PathParam(r, "project")
		location := sim.PathParam(r, "location")
		number, ok := crmProjectNumber(project)
		if !ok {
			crmProjectPermissionDenied(w)
			return
		}
		sim.WriteJSON(w, http.StatusOK, map[string]any{
			"name":                fmt.Sprintf("projects/%s/locations/%s/defaultServiceAccount", project, location),
			"serviceAccountEmail": fmt.Sprintf("projects/%s/serviceAccounts/%s@cloudbuild.gserviceaccount.com", project, number),
		})
	})

	srv.HandleFunc("POST /v1/projects/{project}/locations/{location}/workerPools", handleCreateWorkerPool)
	srv.HandleFunc("GET /v1/projects/{project}/locations/{location}/workerPools", handleListWorkerPools)
	srv.HandleFunc("GET /v1/projects/{project}/locations/{location}/workerPools/{pool}", handleGetWorkerPool)
	srv.HandleFunc("PATCH /v1/projects/{project}/locations/{location}/workerPools/{pool}", handlePatchWorkerPool)
	srv.HandleFunc("DELETE /v1/projects/{project}/locations/{location}/workerPools/{pool}", handleDeleteWorkerPool)

	srv.HandleFunc("POST /v1/projects/{project}/githubEnterpriseConfigs", handleCreateGHEConfig)
	srv.HandleFunc("GET /v1/projects/{project}/githubEnterpriseConfigs", handleListGHEConfigs)
	srv.HandleFunc("GET /v1/projects/{project}/githubEnterpriseConfigs/{config}", handleGetGHEConfig)
	srv.HandleFunc("PATCH /v1/projects/{project}/githubEnterpriseConfigs/{config}", handlePatchGHEConfig)
	srv.HandleFunc("DELETE /v1/projects/{project}/githubEnterpriseConfigs/{config}", handleDeleteGHEConfig)
	srv.HandleFunc("POST /v1/projects/{project}/locations/{location}/githubEnterpriseConfigs", handleCreateGHEConfig)
	srv.HandleFunc("GET /v1/projects/{project}/locations/{location}/githubEnterpriseConfigs", handleListGHEConfigs)
	srv.HandleFunc("GET /v1/projects/{project}/locations/{location}/githubEnterpriseConfigs/{config}", handleGetGHEConfig)
	srv.HandleFunc("PATCH /v1/projects/{project}/locations/{location}/githubEnterpriseConfigs/{config}", handlePatchGHEConfig)
	srv.HandleFunc("DELETE /v1/projects/{project}/locations/{location}/githubEnterpriseConfigs/{config}", handleDeleteGHEConfig)

	srv.HandleFunc("POST /v1/projects/{project}/locations/{location}/bitbucketServerConfigs", handleCreateBitbucketConfig)
	srv.HandleFunc("GET /v1/projects/{project}/locations/{location}/bitbucketServerConfigs", handleListBitbucketConfigs)
	srv.HandleFunc("GET /v1/projects/{project}/locations/{location}/bitbucketServerConfigs/{config}", handleGetBitbucketConfig)
	srv.HandleFunc("PATCH /v1/projects/{project}/locations/{location}/bitbucketServerConfigs/{config}", handlePatchBitbucketConfig)
	srv.HandleFunc("DELETE /v1/projects/{project}/locations/{location}/bitbucketServerConfigs/{config}", handleDeleteBitbucketConfig)
	srv.HandleFunc("GET /v1/projects/{project}/locations/{location}/bitbucketServerConfigs/{config}/repos", handleListBitbucketRepos)
}

// cbConfigLRO records a settled worker-pool or source-host configuration
// operation in the regional operations collection, under an id of its own, so
// every mutation is a distinct operation operations.get can read. Its metadata
// is the {Create,Update,Delete}<Kind>OperationMetadata the method declares,
// whose member naming the resource is member.
func cbConfigLRO(project, location, message, member, target string, resource any, typeURL string) Operation {
	started := nowTimestamp()
	return newLRO(project, location, resource, typeURL, gcpFixedOperationMetadata(map[string]any{
		"@type":        "type.googleapis.com/google.devtools.cloudbuild.v1." + message,
		member:         target,
		"createTime":   started,
		"completeTime": nowTimestamp(),
	}))
}

func handleCloudBuildGetOperation(w http.ResponseWriter, r *http.Request) {
	name := "operations/" + sim.PathParam(r, "operation")
	// cloudbuild build LROs are named operations/build/{project}/{id}.
	parts := strings.Split(name, "/")
	if len(parts) == 4 && parts[1] == "build" {
		id := parts[3]
		build, ok := cbBuilds.Get(id)
		if !ok {
			GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "operation for build %s not found", id)
			return
		}
		cbWriteBuildOperation(w, parts[2], build)
		return
	}
	// Other (config / worker-pool) LROs resolve synchronously.
	sim.WriteJSON(w, http.StatusOK, CloudBuildOperation{Name: name, Done: true})
}

func cbConfigKey(project, location, kind, id string) string {
	return fmt.Sprintf("projects/%s/locations/%s/%s/%s", project, location, kind, id)
}

func handleCreateWorkerPool(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	location := sim.PathParam(r, "location")
	id := r.URL.Query().Get("workerPoolId")
	if id == "" {
		id = sim.NewUUID()
	}
	var pool WorkerPool
	if err := sim.ReadJSON(r, &pool); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid workerPool body: %v", err)
		return
	}
	if err := cbCanonicalWorkerConfig(pool.PrivatePoolV1Config); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid workerPool body: %v", err)
		return
	}
	pool.Name = fmt.Sprintf("projects/%s/locations/%s/workerPools/%s", project, location, id)
	pool.UID = sim.NewUUID()
	pool.State = "RUNNING"
	pool.CreateTime = nowTimestamp()
	pool.UpdateTime = pool.CreateTime
	pool.Etag = sim.NewUUID()
	cbWorkerPools.Put(pool.Name, pool)
	sim.WriteJSON(w, http.StatusOK, cbConfigLRO(project, location, "CreateWorkerPoolOperationMetadata", "workerPool", pool.Name,
		pool, "type.googleapis.com/google.devtools.cloudbuild.v1.WorkerPool"))
}

// cbCanonicalWorkerConfig rewrites workerConfig.diskSizeGb, an int64, as the
// decimal string proto3 JSON answers with; a request may send it as a number
// or a string.
func cbCanonicalWorkerConfig(cfg map[string]any) error {
	worker, ok := cfg["workerConfig"].(map[string]any)
	if !ok {
		return nil
	}
	switch v := worker["diskSizeGb"].(type) {
	case nil:
	case float64:
		if v != math.Trunc(v) || math.Abs(v) > 1<<53 {
			return fmt.Errorf("privatePoolV1Config.workerConfig.diskSizeGb: %v is not an int64", v)
		}
		worker["diskSizeGb"] = strconv.FormatInt(int64(v), 10)
	case string:
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return fmt.Errorf("privatePoolV1Config.workerConfig.diskSizeGb: %q is not an int64", v)
		}
		worker["diskSizeGb"] = strconv.FormatInt(n, 10)
	default:
		return fmt.Errorf("privatePoolV1Config.workerConfig.diskSizeGb: %v is not an int64", v)
	}
	return nil
}

func handleGetWorkerPool(w http.ResponseWriter, r *http.Request) {
	key := fmt.Sprintf("projects/%s/locations/%s/workerPools/%s",
		sim.PathParam(r, "project"), sim.PathParam(r, "location"), sim.PathParam(r, "pool"))
	pool, ok := cbWorkerPools.Get(key)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "workerPool %s not found", key)
		return
	}
	sim.WriteJSON(w, http.StatusOK, pool)
}

func handleListWorkerPools(w http.ResponseWriter, r *http.Request) {
	prefix := fmt.Sprintf("projects/%s/locations/%s/workerPools/", sim.PathParam(r, "project"), sim.PathParam(r, "location"))
	pools := cbWorkerPools.Filter(func(p WorkerPool) bool { return strings.HasPrefix(p.Name, prefix) })
	sort.Slice(pools, func(i, j int) bool { return pools[i].Name < pools[j].Name })
	page, next, ok := paginateListParam(w, r, pools, "pageSize", []gcpSortKey[WorkerPool]{gcpAsc(func(v WorkerPool) string { return v.Name })})
	if !ok {
		return
	}
	resp := map[string]any{"workerPools": page}
	if next != "" {
		resp["nextPageToken"] = next
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

func handlePatchWorkerPool(w http.ResponseWriter, r *http.Request) {
	key := fmt.Sprintf("projects/%s/locations/%s/workerPools/%s",
		sim.PathParam(r, "project"), sim.PathParam(r, "location"), sim.PathParam(r, "pool"))
	prior, ok := cbWorkerPools.Get(key)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "workerPool %s not found", key)
		return
	}
	var update WorkerPool
	if err := sim.ReadJSON(r, &update); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid workerPool body: %v", err)
		return
	}
	if err := cbCanonicalWorkerConfig(update.PrivatePoolV1Config); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid workerPool body: %v", err)
		return
	}
	mask := r.URL.Query().Get("updateMask")
	has := func(p string) bool { return fieldmask.Parse(mask).Has(p) }
	if mask == "" || has("displayName") {
		prior.DisplayName = update.DisplayName
	}
	if mask == "" || has("annotations") {
		prior.Annotations = update.Annotations
	}
	if mask == "" || has("privatePoolV1Config") {
		prior.PrivatePoolV1Config = update.PrivatePoolV1Config
	}
	prior.UpdateTime = nowTimestamp()
	prior.Etag = sim.NewUUID()
	cbWorkerPools.Put(key, prior)
	sim.WriteJSON(w, http.StatusOK, cbConfigLRO(sim.PathParam(r, "project"), sim.PathParam(r, "location"),
		"UpdateWorkerPoolOperationMetadata", "workerPool", key, prior, "type.googleapis.com/google.devtools.cloudbuild.v1.WorkerPool"))
}

func handleDeleteWorkerPool(w http.ResponseWriter, r *http.Request) {
	key := fmt.Sprintf("projects/%s/locations/%s/workerPools/%s",
		sim.PathParam(r, "project"), sim.PathParam(r, "location"), sim.PathParam(r, "pool"))
	if _, ok := cbWorkerPools.Get(key); !ok && r.URL.Query().Get("allowMissing") != "true" {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "workerPool %s not found", key)
		return
	}
	cbWorkerPools.Delete(key)
	sim.WriteJSON(w, http.StatusOK, cbConfigLRO(sim.PathParam(r, "project"), sim.PathParam(r, "location"),
		"DeleteWorkerPoolOperationMetadata", "workerPool", key, nil, gcpEmptyType))
}

func handleCreateGHEConfig(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	location := buildTriggerLocation(r)
	id := r.URL.Query().Get("gheConfigId")
	if id == "" {
		id = sim.NewUUID()
	}
	var cfg GitHubEnterpriseConfig
	if err := sim.ReadJSON(r, &cfg); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid githubEnterpriseConfig body: %v", err)
		return
	}
	cfg.Name = cbConfigKey(project, location, "githubEnterpriseConfigs", id)
	cfg.CreateTime = nowTimestamp()
	cbGHEConfigs.Put(cfg.Name, cfg)
	sim.WriteJSON(w, http.StatusOK, cbConfigLRO(project, location, "CreateGitHubEnterpriseConfigOperationMetadata",
		"githubEnterpriseConfig", cfg.Name, cfg, "type.googleapis.com/google.devtools.cloudbuild.v1.GitHubEnterpriseConfig"))
}

func handleGetGHEConfig(w http.ResponseWriter, r *http.Request) {
	key := cbConfigKey(sim.PathParam(r, "project"), buildTriggerLocation(r), "githubEnterpriseConfigs", sim.PathParam(r, "config"))
	cfg, ok := cbGHEConfigs.Get(key)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "githubEnterpriseConfig %s not found", key)
		return
	}
	sim.WriteJSON(w, http.StatusOK, cfg)
}

func handleListGHEConfigs(w http.ResponseWriter, r *http.Request) {
	prefix := cbConfigKey(sim.PathParam(r, "project"), buildTriggerLocation(r), "githubEnterpriseConfigs", "")
	configs := cbGHEConfigs.Filter(func(c GitHubEnterpriseConfig) bool { return strings.HasPrefix(c.Name, prefix) })
	sort.Slice(configs, func(i, j int) bool { return configs[i].Name < configs[j].Name })
	sim.WriteJSON(w, http.StatusOK, map[string]any{"configs": configs})
}

func handlePatchGHEConfig(w http.ResponseWriter, r *http.Request) {
	key := cbConfigKey(sim.PathParam(r, "project"), buildTriggerLocation(r), "githubEnterpriseConfigs", sim.PathParam(r, "config"))
	prior, ok := cbGHEConfigs.Get(key)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "githubEnterpriseConfig %s not found", key)
		return
	}
	var update GitHubEnterpriseConfig
	if err := sim.ReadJSON(r, &update); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid githubEnterpriseConfig body: %v", err)
		return
	}
	mask := r.URL.Query().Get("updateMask")
	if mask == "" || fieldmask.Parse(mask).Has("hostUrl") {
		prior.HostURL = update.HostURL
	}
	if mask == "" || fieldmask.Parse(mask).Has("appId") {
		prior.AppID = update.AppID
	}
	if mask == "" || fieldmask.Parse(mask).Has("displayName") {
		prior.DisplayName = update.DisplayName
	}
	if mask == "" || fieldmask.Parse(mask).Has("peeredNetwork") {
		prior.PeeredNetwork = update.PeeredNetwork
	}
	if mask == "" || fieldmask.Parse(mask).Has("secrets") {
		prior.Secrets = update.Secrets
	}
	if mask == "" || fieldmask.Parse(mask).Has("sslCa") {
		prior.SslCa = update.SslCa
	}
	cbGHEConfigs.Put(key, prior)
	sim.WriteJSON(w, http.StatusOK, cbConfigLRO(sim.PathParam(r, "project"), buildTriggerLocation(r),
		"UpdateGitHubEnterpriseConfigOperationMetadata", "githubEnterpriseConfig", key,
		prior, "type.googleapis.com/google.devtools.cloudbuild.v1.GitHubEnterpriseConfig"))
}

func handleDeleteGHEConfig(w http.ResponseWriter, r *http.Request) {
	key := cbConfigKey(sim.PathParam(r, "project"), buildTriggerLocation(r), "githubEnterpriseConfigs", sim.PathParam(r, "config"))
	if !cbGHEConfigs.Delete(key) {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "githubEnterpriseConfig %s not found", key)
		return
	}
	sim.WriteJSON(w, http.StatusOK, cbConfigLRO(sim.PathParam(r, "project"), buildTriggerLocation(r),
		"DeleteGitHubEnterpriseConfigOperationMetadata", "githubEnterpriseConfig", key, nil, gcpEmptyType))
}

func handleCreateBitbucketConfig(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	location := sim.PathParam(r, "location")
	id := r.URL.Query().Get("bitbucketServerConfigId")
	if id == "" {
		id = sim.NewUUID()
	}
	var cfg BitbucketServerConfig
	if err := sim.ReadJSON(r, &cfg); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid bitbucketServerConfig body: %v", err)
		return
	}
	cfg.Name = cbConfigKey(project, location, "bitbucketServerConfigs", id)
	cfg.CreateTime = nowTimestamp()
	cbBitbucketConfigs.Put(cfg.Name, cfg)
	sim.WriteJSON(w, http.StatusOK, cbConfigLRO(project, location, "CreateBitbucketServerConfigOperationMetadata",
		"bitbucketServerConfig", cfg.Name, cfg, "type.googleapis.com/google.devtools.cloudbuild.v1.BitbucketServerConfig"))
}

func handleGetBitbucketConfig(w http.ResponseWriter, r *http.Request) {
	key := cbConfigKey(sim.PathParam(r, "project"), sim.PathParam(r, "location"), "bitbucketServerConfigs", sim.PathParam(r, "config"))
	cfg, ok := cbBitbucketConfigs.Get(key)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "bitbucketServerConfig %s not found", key)
		return
	}
	sim.WriteJSON(w, http.StatusOK, cfg)
}

func handleListBitbucketConfigs(w http.ResponseWriter, r *http.Request) {
	prefix := cbConfigKey(sim.PathParam(r, "project"), sim.PathParam(r, "location"), "bitbucketServerConfigs", "")
	configs := cbBitbucketConfigs.Filter(func(c BitbucketServerConfig) bool { return strings.HasPrefix(c.Name, prefix) })
	sort.Slice(configs, func(i, j int) bool { return configs[i].Name < configs[j].Name })
	page, next, ok := paginateListParam(w, r, configs, "pageSize", []gcpSortKey[BitbucketServerConfig]{gcpAsc(func(v BitbucketServerConfig) string { return v.Name })})
	if !ok {
		return
	}
	resp := map[string]any{"bitbucketServerConfigs": page}
	if next != "" {
		resp["nextPageToken"] = next
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

func handlePatchBitbucketConfig(w http.ResponseWriter, r *http.Request) {
	key := cbConfigKey(sim.PathParam(r, "project"), sim.PathParam(r, "location"), "bitbucketServerConfigs", sim.PathParam(r, "config"))
	prior, ok := cbBitbucketConfigs.Get(key)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "bitbucketServerConfig %s not found", key)
		return
	}
	var update BitbucketServerConfig
	if err := sim.ReadJSON(r, &update); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid bitbucketServerConfig body: %v", err)
		return
	}
	mask := r.URL.Query().Get("updateMask")
	if mask == "" || fieldmask.Parse(mask).Has("hostUri") {
		prior.HostURI = update.HostURI
	}
	if mask == "" || fieldmask.Parse(mask).Has("username") {
		prior.Username = update.Username
	}
	if mask == "" || fieldmask.Parse(mask).Has("apiKey") {
		prior.APIKey = update.APIKey
	}
	if mask == "" || fieldmask.Parse(mask).Has("secrets") {
		prior.Secrets = update.Secrets
	}
	if mask == "" || fieldmask.Parse(mask).Has("peeredNetwork") {
		prior.PeeredNetwork = update.PeeredNetwork
	}
	if mask == "" || fieldmask.Parse(mask).Has("sslCa") {
		prior.SslCa = update.SslCa
	}
	cbBitbucketConfigs.Put(key, prior)
	sim.WriteJSON(w, http.StatusOK, cbConfigLRO(sim.PathParam(r, "project"), sim.PathParam(r, "location"),
		"UpdateBitbucketServerConfigOperationMetadata", "bitbucketServerConfig", key,
		prior, "type.googleapis.com/google.devtools.cloudbuild.v1.BitbucketServerConfig"))
}

func handleDeleteBitbucketConfig(w http.ResponseWriter, r *http.Request) {
	key := cbConfigKey(sim.PathParam(r, "project"), sim.PathParam(r, "location"), "bitbucketServerConfigs", sim.PathParam(r, "config"))
	if !cbBitbucketConfigs.Delete(key) {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "bitbucketServerConfig %s not found", key)
		return
	}
	sim.WriteJSON(w, http.StatusOK, cbConfigLRO(sim.PathParam(r, "project"), sim.PathParam(r, "location"),
		"DeleteBitbucketServerConfigOperationMetadata", "bitbucketServerConfig", key, nil, gcpEmptyType))
}

func handleListBitbucketRepos(w http.ResponseWriter, r *http.Request) {
	key := cbConfigKey(sim.PathParam(r, "project"), sim.PathParam(r, "location"), "bitbucketServerConfigs", sim.PathParam(r, "config"))
	if _, ok := cbBitbucketConfigs.Get(key); !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "bitbucketServerConfig %s not found", key)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"bitbucketServerRepositories": []any{}})
}

func buildTriggerLocation(r *http.Request) string {
	if loc := sim.PathParam(r, "location"); loc != "" {
		return loc
	}
	return "global"
}

func buildTriggerKey(project, location, id string) string {
	return fmt.Sprintf("projects/%s/locations/%s/triggers/%s", project, location, id)
}

func normalizeBuildTrigger(project, location string, trigger BuildTrigger) BuildTrigger {
	if trigger.ID == "" {
		trigger.ID = sim.NewUUID()
	}
	if trigger.Name == "" {
		trigger.Name = trigger.ID
	}
	// BuildTrigger has no location member; resourceName carries the location the
	// request URL names.
	trigger.ResourceName = buildTriggerKey(project, location, trigger.ID)
	if trigger.CreateTime == "" {
		trigger.CreateTime = nowTimestamp()
	}
	return trigger
}

func handleCreateBuildTrigger(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	location := buildTriggerLocation(r)
	var trigger BuildTrigger
	if err := sim.ReadJSON(r, &trigger); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid trigger body: %v", err)
		return
	}
	trigger = normalizeBuildTrigger(project, location, trigger)
	cbTriggers.Put(trigger.ResourceName, trigger)
	sim.WriteJSON(w, http.StatusOK, trigger)
}

func handleListBuildTriggers(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	location := buildTriggerLocation(r)
	prefix := fmt.Sprintf("projects/%s/locations/%s/triggers/", project, location)
	triggers := cbTriggers.Filter(func(t BuildTrigger) bool {
		return strings.HasPrefix(t.ResourceName, prefix)
	})
	sort.Slice(triggers, func(i, j int) bool { return triggers[i].Name < triggers[j].Name })
	page, next, ok := paginateList(w, r, triggers, gcpAsc(func(v BuildTrigger) string { return v.Name }))
	if !ok {
		return
	}
	resp := map[string]any{"triggers": page}
	if next != "" {
		resp["nextPageToken"] = next
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

func handleGetBuildTrigger(w http.ResponseWriter, r *http.Request) {
	key := buildTriggerKey(sim.PathParam(r, "project"), buildTriggerLocation(r), sim.PathParam(r, "trigger"))
	trigger, ok := cbTriggers.Get(key)
	if !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "trigger %s not found", key)
		return
	}
	sim.WriteJSON(w, http.StatusOK, trigger)
}

func handleUpdateBuildTrigger(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	location := buildTriggerLocation(r)
	id := sim.PathParam(r, "trigger")
	key := buildTriggerKey(project, location, id)
	var trigger BuildTrigger
	if err := sim.ReadJSON(r, &trigger); err != nil {
		GCPErrorf(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid trigger body: %v", err)
		return
	}
	// Cloud Build merges only the masked top-level fields of triggers.patch, and
	// terraform-provider-google always sends updateMask.
	if mask := r.URL.Query().Get("updateMask"); mask != "" {
		if prior, ok := cbTriggers.Get(key); ok {
			fields := strings.Split(mask, ",")
			has := func(p string) bool {
				for _, f := range fields {
					f = strings.TrimSpace(f)
					if f == p || strings.HasPrefix(f, p+".") {
						return true
					}
				}
				return false
			}
			merged := prior
			if has("name") {
				merged.Name = trigger.Name
			}
			if has("description") {
				merged.Description = trigger.Description
			}
			if has("filename") {
				merged.Filename = trigger.Filename
			}
			if has("disabled") {
				merged.Disabled = trigger.Disabled
			}
			if has("ignoredFiles") {
				merged.IgnoredFiles = trigger.IgnoredFiles
			}
			if has("includedFiles") {
				merged.IncludedFiles = trigger.IncludedFiles
			}
			if has("substitutions") {
				merged.Substitutions = trigger.Substitutions
			}
			if has("tags") {
				merged.Tags = trigger.Tags
			}
			if has("approvalConfig") {
				merged.ApprovalConfig = trigger.ApprovalConfig
			}
			if has("triggerTemplate") {
				merged.TriggerTemplate = trigger.TriggerTemplate
			}
			if has("gitFileSource") {
				merged.GitFileSource = trigger.GitFileSource
			}
			if has("sourceToBuild") {
				merged.SourceToBuild = trigger.SourceToBuild
			}
			if has("repositoryEventConfig") {
				merged.RepositoryEventConfig = trigger.RepositoryEventConfig
			}
			if has("github") {
				merged.Github = trigger.Github
			}
			if has("build") {
				merged.Build = trigger.Build
			}
			trigger = merged
		}
	}
	trigger.ID = id
	if prior, ok := cbTriggers.Get(key); ok {
		trigger.CreateTime = prior.CreateTime
	}
	trigger = normalizeBuildTrigger(project, location, trigger)
	cbTriggers.Put(key, trigger)
	sim.WriteJSON(w, http.StatusOK, trigger)
}

func handleDeleteBuildTrigger(w http.ResponseWriter, r *http.Request) {
	cbTriggers.Delete(buildTriggerKey(sim.PathParam(r, "project"), buildTriggerLocation(r), sim.PathParam(r, "trigger")))
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

// executeCancellableBuild runs a build's steps under a context registered in
// cbRunning, so CancelBuild from another connection terminates the running
// `docker` process. A cancel's verdict wins over the failure the killed step
// reports.
func executeCancellableBuild(ctx context.Context, b Build) Build {
	timeout := cloudBuildDefaultTimeout
	if b.Timeout != "" {
		d, err := time.ParseDuration(b.Timeout)
		if err != nil || d <= 0 {
			cbBuilds.Update(b.ID, func(stored *Build) {
				stored.Status = "FAILURE"
				stored.StatusDetail = fmt.Sprintf("invalid build timeout %q", b.Timeout)
				stored.FinishTime = time.Now().UTC().Format(time.RFC3339)
			})
			stored, _ := cbBuilds.Get(b.ID)
			return stored
		}
		timeout = d
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Register inside the record's own update, so a cancel either lands first
	// and the steps never start, or lands after and finds the entry to stop
	// them.
	cancelledFirst := false
	cbBuilds.Update(b.ID, func(stored *Build) {
		if stored.Status == "CANCELLED" {
			cancelledFirst = true
			return
		}
		cbRunning.Store(b.ID, cancel)
	})
	// The build's operation is done once its record is terminal and its
	// steps have stopped; whoever waits on the operation learns of it here.
	defer gcpOperationDone.Announce(cbBuildOperation(b.ProjectID, b).Name)
	if cancelledFirst {
		stored, _ := cbBuilds.Get(b.ID)
		return stored
	}
	defer cbRunning.Delete(b.ID)
	// The timeout ticks from startTime, which executeBuild stamps as it
	// begins.
	stepsCtx, stopTimer := context.WithTimeout(ctx, timeout)
	defer stopTimer()

	result := executeBuild(stepsCtx, b)
	if errors.Is(stepsCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		result.Status = "TIMEOUT"
		result.FailureInfo = nil
		result.StatusDetail = fmt.Sprintf("build exceeded its timeout of %s", timeout)
		result.FinishTime = time.Now().UTC().Format(time.RFC3339)
	}

	// Settle the record in one update so a cancel landing between the read and
	// the write keeps its verdict over the terminated step's failure.
	cbBuilds.Update(b.ID, func(stored *Build) {
		// Keep the step statuses and timings recorded on the stored build as the
		// steps ran; result predates them.
		steps := stored.Steps
		cancelled := stored.Status == "CANCELLED"
		if cancelled {
			result.Status = stored.Status
			result.StatusDetail = stored.StatusDetail
			result.FinishTime = stored.FinishTime
		}
		*stored = result
		stored.Steps = steps
		if cancelled {
			// A step the cancel terminated reports CANCELLED, not its killed process's
			// failure or the WORKING it was interrupted in: a step that really failed
			// would have settled the build before the cancel landed.
			stamp := time.Now().UTC().Format(time.RFC3339)
			for _, step := range stored.Steps {
				if step == nil {
					continue
				}
				switch step.Status {
				case "", "PENDING", "QUEUED", "WORKING", "FAILURE":
					step.Status = "CANCELLED"
					if step.Timing == nil {
						step.Timing = &BuildTiming{}
					}
					if step.Timing.EndTime == "" {
						step.Timing.EndTime = stamp
					}
				}
			}
		}
	})
	return result
}

// cancelCloudBuild implements CancelBuild: it moves an unsettled build to
// CANCELLED and terminates its running steps, and leaves a finished build's
// verdict alone.
func cancelCloudBuild(id string) (Build, bool) {
	cbBuilds.Update(id, func(b *Build) {
		if b.Status == "QUEUED" || b.Status == "WORKING" {
			b.Status = "CANCELLED"
			b.FinishTime = time.Now().UTC().Format(time.RFC3339)
		}
	})
	build, ok := cbBuilds.Get(id)
	if !ok {
		return Build{}, false
	}
	if build.Status == "CANCELLED" {
		if v, loaded := cbRunning.Load(id); loaded {
			if cancel, isFunc := v.(context.CancelFunc); isFunc {
				cancel()
			}
		}
	}
	return build, true
}

// handleCloudBuildCancelOperation serves cloudbuild.operations.cancel for a
// build operation (operations/build/{project}/{id}): a build operation projects
// the build record, so cancelling it cancels the build. It answers
// google.protobuf.Empty.
func handleCloudBuildCancelOperation(w http.ResponseWriter, id string) {
	if _, ok := cancelCloudBuild(id); !ok {
		GCPErrorf(w, http.StatusNotFound, "NOT_FOUND", "operation for build %s not found", id)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

// cloudBuildOperationError is the error a settled build's operation carries:
// CANCELLED for a cancelled build, as AIP-151 specifies, DEADLINE_EXCEEDED for
// a timeout, and INTERNAL with the build's status detail otherwise.
func cloudBuildOperationError(b Build) *BuildError {
	switch b.Status {
	case "CANCELLED":
		return &BuildError{Code: 1, Message: "The operation was cancelled."}
	case "TIMEOUT":
		return &BuildError{Code: 4, Message: b.StatusDetail}
	}
	return &BuildError{Code: 13, Message: b.StatusDetail}
}

// handleListBuilds lists a project's builds, newest first; the regional
// method reads the same builds.
func handleListBuilds(w http.ResponseWriter, r *http.Request) {
	project := sim.PathParam(r, "project")
	builds := cbBuilds.Filter(func(b Build) bool { return b.ProjectID == project })
	sort.Slice(builds, func(i, j int) bool { return builds[i].CreateTime > builds[j].CreateTime })
	page, next, ok := paginateList(w, r, builds, gcpDesc(func(b Build) string { return b.CreateTime }), gcpAsc(func(b Build) string { return b.ID }))
	if !ok {
		return
	}
	resp := map[string]any{"builds": page}
	if next != "" {
		resp["nextPageToken"] = next
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}
