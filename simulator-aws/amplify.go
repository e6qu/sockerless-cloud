package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
)

// AWS Amplify speaks REST + JSON on versionless paths. StartJob clones and
// builds the app's Git repository; StartDeployment publishes uploaded or
// fetched bytes. Neither reports success without doing the work.

// The model enum also carries CREATED, PROVISIONING and CANCELLING, which no
// simulator pipeline enters.
type AmplifyJobStatus string

const (
	AmplifyJobStatusPending   AmplifyJobStatus = "PENDING"
	AmplifyJobStatusRunning   AmplifyJobStatus = "RUNNING"
	AmplifyJobStatusSucceed   AmplifyJobStatus = "SUCCEED"
	AmplifyJobStatusFailed    AmplifyJobStatus = "FAILED"
	AmplifyJobStatusCancelled AmplifyJobStatus = "CANCELLED"
)

func (s AmplifyJobStatus) Terminal() bool {
	return s == AmplifyJobStatusSucceed || s == AmplifyJobStatusCancelled || s == AmplifyJobStatusFailed
}

// AWS Amplify reads back "NONE" for a branch created without a stage, although
// the model enum omits it.
type AmplifyBranchStage string

const (
	AmplifyStageProduction AmplifyBranchStage = "PRODUCTION"
	AmplifyStageNone       AmplifyBranchStage = "NONE"
)

type AmplifySourceUrlType string

const (
	AmplifySourceUrlZip          AmplifySourceUrlType = "ZIP"
	AmplifySourceUrlBucketPrefix AmplifySourceUrlType = "BUCKET_PREFIX"
)

type AmplifyCustomRule struct {
	Source    string `json:"source"`
	Target    string `json:"target"`
	Status    string `json:"status,omitempty"`
	Condition string `json:"condition,omitempty"`
}

type AmplifyProductionBranch struct {
	LastDeployTime float64          `json:"lastDeployTime,omitempty"`
	Status         AmplifyJobStatus `json:"status,omitempty"`
	ThumbnailUrl   string           `json:"thumbnailUrl,omitempty"`
	BranchName     string           `json:"branchName,omitempty"`
}

type AmplifyCacheConfig struct {
	Type string `json:"type"`
}

type AmplifyJobConfig struct {
	BuildComputeType string `json:"buildComputeType"`
}

type AmplifyWAFConfiguration struct {
	WebACLArn    string `json:"webAclArn,omitempty"`
	WAFStatus    string `json:"wafStatus,omitempty"`
	StatusReason string `json:"statusReason,omitempty"`
}

type AmplifyBackend struct {
	StackArn string `json:"stackArn,omitempty"`
}

type AmplifyApp struct {
	AppArn                     string                   `json:"appArn"`
	AppId                      string                   `json:"appId"`
	Name                       string                   `json:"name"`
	Description                string                   `json:"description"`
	Repository                 string                   `json:"repository"`
	RepositoryCloneMethod      string                   `json:"repositoryCloneMethod,omitempty"`
	Platform                   string                   `json:"platform"`
	CreateTime                 float64                  `json:"createTime"`
	UpdateTime                 float64                  `json:"updateTime"`
	ComputeRoleArn             string                   `json:"computeRoleArn,omitempty"`
	IamServiceRoleArn          string                   `json:"iamServiceRoleArn,omitempty"`
	EnvironmentVariables       map[string]string        `json:"environmentVariables"`
	DefaultDomain              string                   `json:"defaultDomain"`
	EnableBranchAutoBuild      bool                     `json:"enableBranchAutoBuild"`
	EnableBranchAutoDeletion   bool                     `json:"enableBranchAutoDeletion"`
	EnableBasicAuth            bool                     `json:"enableBasicAuth"`
	BasicAuthCredentials       string                   `json:"basicAuthCredentials,omitempty"`
	CustomRules                []AmplifyCustomRule      `json:"customRules,omitempty"`
	ProductionBranch           *AmplifyProductionBranch `json:"productionBranch,omitempty"`
	BuildSpec                  string                   `json:"buildSpec,omitempty"`
	CustomHeaders              string                   `json:"customHeaders,omitempty"`
	EnableAutoBranchCreation   bool                     `json:"enableAutoBranchCreation"`
	AutoBranchCreationPatterns []string                 `json:"autoBranchCreationPatterns,omitempty"`
	AutoBranchCreationConfig   json.RawMessage          `json:"autoBranchCreationConfig,omitempty"`
	CacheConfig                *AmplifyCacheConfig      `json:"cacheConfig,omitempty"`
	JobConfig                  *AmplifyJobConfig        `json:"jobConfig,omitempty"`
	WAFConfiguration           *AmplifyWAFConfiguration `json:"wafConfiguration,omitempty"`
	WebhookCreateTime          float64                  `json:"webhookCreateTime,omitempty"`
	Tags                       map[string]string        `json:"tags,omitempty"`
}

type AmplifyBranch struct {
	BranchArn                  string             `json:"branchArn"`
	BranchName                 string             `json:"branchName"`
	Description                string             `json:"description"`
	Tags                       map[string]string  `json:"tags,omitempty"`
	Stage                      AmplifyBranchStage `json:"stage"`
	DisplayName                string             `json:"displayName"`
	EnableNotification         bool               `json:"enableNotification"`
	CreateTime                 float64            `json:"createTime"`
	UpdateTime                 float64            `json:"updateTime"`
	EnvironmentVariables       map[string]string  `json:"environmentVariables"`
	EnableAutoBuild            bool               `json:"enableAutoBuild"`
	EnableSkewProtection       bool               `json:"enableSkewProtection"`
	CustomDomains              []string           `json:"customDomains"`
	Framework                  string             `json:"framework"`
	ActiveJobId                string             `json:"activeJobId"`
	TotalNumberOfJobs          string             `json:"totalNumberOfJobs"`
	EnableBasicAuth            bool               `json:"enableBasicAuth"`
	EnablePerformanceMode      bool               `json:"enablePerformanceMode"`
	ThumbnailUrl               string             `json:"thumbnailUrl,omitempty"`
	BasicAuthCredentials       string             `json:"basicAuthCredentials,omitempty"`
	BuildSpec                  string             `json:"buildSpec,omitempty"`
	TtL                        string             `json:"ttl"`
	AssociatedResources        []string           `json:"associatedResources,omitempty"`
	EnablePullRequestPreview   bool               `json:"enablePullRequestPreview"`
	PullRequestEnvironmentName string             `json:"pullRequestEnvironmentName,omitempty"`
	DestinationBranch          string             `json:"destinationBranch,omitempty"`
	SourceBranch               string             `json:"sourceBranch,omitempty"`
	BackendEnvironmentArn      string             `json:"backendEnvironmentArn,omitempty"`
	Backend                    *AmplifyBackend    `json:"backend,omitempty"`
	ComputeRoleArn             string             `json:"computeRoleArn,omitempty"`
}

// WebhookUrl names the real webhooks.amplify.<region>.amazonaws.com endpoint,
// which the simulator does not serve.
type AmplifyWebhook struct {
	WebhookArn  string  `json:"webhookArn"`
	WebhookId   string  `json:"webhookId"`
	WebhookUrl  string  `json:"webhookUrl"`
	AppId       string  `json:"appId"`
	BranchName  string  `json:"branchName"`
	Description string  `json:"description"`
	CreateTime  float64 `json:"createTime"`
	UpdateTime  float64 `json:"updateTime"`
}

type AmplifyJobSummary struct {
	JobArn        string               `json:"jobArn"`
	JobId         string               `json:"jobId"`
	CommitId      string               `json:"commitId"`
	CommitMessage string               `json:"commitMessage"`
	CommitTime    float64              `json:"commitTime"`
	StartTime     float64              `json:"startTime"`
	Status        AmplifyJobStatus     `json:"status"`
	EndTime       float64              `json:"endTime,omitempty"`
	JobType       string               `json:"jobType"`
	SourceUrl     string               `json:"sourceUrl,omitempty"`
	SourceUrlType AmplifySourceUrlType `json:"sourceUrlType,omitempty"`
}

type AmplifyJob struct {
	Summary AmplifyJobSummary `json:"summary"`
	Steps   []AmplifyJobStep  `json:"steps"`
}

type AmplifyJobStep struct {
	StepName         string            `json:"stepName"`
	StartTime        float64           `json:"startTime"`
	EndTime          float64           `json:"endTime"`
	Status           AmplifyJobStatus  `json:"status"`
	LogUrl           string            `json:"logUrl,omitempty"`
	ArtifactsUrl     string            `json:"artifactsUrl,omitempty"`
	TestArtifactsUrl string            `json:"testArtifactsUrl,omitempty"`
	TestConfigUrl    string            `json:"testConfigUrl,omitempty"`
	Screenshots      map[string]string `json:"screenshots,omitempty"`
	StatusReason     string            `json:"statusReason,omitempty"`
	Context          string            `json:"context,omitempty"`
}

type AmplifyArtifact struct {
	ArtifactFileName string `json:"artifactFileName"`
	ArtifactId       string `json:"artifactId"`
}

type amplifyStoredApp struct {
	App      AmplifyApp
	Branches map[string]AmplifyBranch
}

type amplifyStoredWebhook struct {
	Webhook AmplifyWebhook
	AppId   string
}

type amplifyStoredJob struct {
	Job            AmplifyJob
	AppId          string
	BranchName     string
	BuildPlan      *amplifyPersistedBuildPlan
	DeploymentPlan *amplifyPersistedDeploymentPlan
}

type amplifyPersistedBuildPlan struct {
	URLBase  string
	Repo     string
	SpecText string
	Env      map[string]string
	CommitID string
}

type amplifyPersistedDeploymentPlan struct {
	URLBase string
	Uploads []amplifyUploadedArtifact
}

type amplifyStoredArtifact struct {
	Artifact      AmplifyArtifact
	AppId         string
	BranchName    string
	JobId         string
	Key           string
	URL           string
	HostedContent bool
	EndToEndTest  bool
}

// amplifyStoredDeployment is a pending CreateDeployment that StartDeployment
// consumes; its keys name the Amazon S3 objects the presigned uploads land in.
type amplifyStoredDeployment struct {
	JobId      string
	AppId      string
	BranchName string
	ZipKey     string
	FileKeys   map[string]string
	FileHashes map[string]string
	CreateTime float64
}

// amplifyRepositoryConnection holds the write-only access token from
// CreateApp/UpdateApp, encrypted under an AWS-owned KMS key and never part of
// the App resource.
type amplifyRepositoryConnection struct {
	AppID      string
	Username   string
	Ciphertext []byte
}

var (
	amplifyApps                  sim.Store[amplifyStoredApp]
	amplifyWebhooks              sim.Store[amplifyStoredWebhook]
	amplifyJobs                  sim.Store[amplifyStoredJob]
	amplifyArtifacts             sim.Store[amplifyStoredArtifact]
	amplifyDeployments           sim.Store[amplifyStoredDeployment]
	amplifyRepositoryConnections sim.Store[amplifyRepositoryConnection]
)

func amplifyRandomID() string {
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	return "d" + hex.EncodeToString(buf)
}

func amplifyJobID() string {
	buf := make([]byte, 8)
	_, _ = rand.Read(buf)
	return strconv.FormatUint(binary.BigEndian.Uint64(buf), 10)
}

func amplifyAppARN(id string) string {
	return fmt.Sprintf("arn:aws:amplify:%s:%s:apps/%s", awsRegion(), awsAccountID(), id)
}

func amplifyAppIDFromARN(arn string) string {
	const marker = ":apps/"
	index := strings.LastIndex(arn, marker)
	if index < 0 {
		return ""
	}
	return arn[index+len(marker):]
}

func amplifySetWAFConfiguration(appARN, webACLARN string) bool {
	appID := amplifyAppIDFromARN(appARN)
	stored, ok := amplifyApps.Get(appID)
	if !ok || stored.App.AppArn != appARN {
		return false
	}
	stored.App.WAFConfiguration = &AmplifyWAFConfiguration{
		WebACLArn: webACLARN,
		WAFStatus: "ASSOCIATION_SUCCESS",
	}
	stored.App.UpdateTime = amplifyEpoch()
	amplifyApps.Put(appID, stored)
	return true
}

func amplifyClearWAFConfiguration(appARN string) bool {
	appID := amplifyAppIDFromARN(appARN)
	stored, ok := amplifyApps.Get(appID)
	if !ok || stored.App.AppArn != appARN {
		return false
	}
	stored.App.WAFConfiguration = nil
	stored.App.UpdateTime = amplifyEpoch()
	amplifyApps.Put(appID, stored)
	return true
}
func amplifyBranchARN(appID, branch string) string {
	return fmt.Sprintf("arn:aws:amplify:%s:%s:apps/%s/branches/%s", awsRegion(), awsAccountID(), appID, branch)
}
func amplifyWebhookARN(id string) string {
	return fmt.Sprintf("arn:aws:amplify:%s:%s:webhooks/%s", awsRegion(), awsAccountID(), id)
}
func amplifyJobARN(appID, branch, jobID string) string {
	return fmt.Sprintf("arn:aws:amplify:%s:%s:apps/%s/branches/%s/jobs/%s", awsRegion(), awsAccountID(), appID, branch, jobID)
}

func amplifyArtifactID(jobID string) string {
	return jobID + "-" + amplifyJobID()
}

// Keep sub-second precision so jobs started within one second keep their
// order when the hosting data plane picks the latest successful deployment.
func amplifyEpoch() float64 {
	now := time.Now().UTC()
	return float64(now.Unix()) + float64(now.Nanosecond())/float64(time.Second)
}

func amplifyWriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func amplifyWriteError(w http.ResponseWriter, status int, code, msg string) {
	awsWriteError(w, awsErrorEnvelope{Protocol: awsRestJSON1, Model: "amplify"}, status, code, msg, "")
}

// amplifyPageQuery writes a BadRequestException on a malformed maxResults; the
// page itself checks the token.
func amplifyPageQuery(w http.ResponseWriter, r *http.Request) (token string, maxResults int, ok bool) {
	token = r.URL.Query().Get("nextToken")
	if raw := r.URL.Query().Get("maxResults"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "invalid maxResults")
			return "", 0, false
		}
		maxResults = parsed
	}
	return token, maxResults, true
}

// amplifyWriteListPage paginates only on an explicit positive maxResults.
func amplifyWriteListPage[T any](w http.ResponseWriter, member string, items []T, key func(T) string, token string, maxResults int) {
	page, next, pageOK := awsKeyPage(w, amplifyBadToken, items, key, token, maxResults, 0)
	if !pageOK {
		return
	}
	out := map[string]any{member: page}
	if next != "" {
		out["nextToken"] = next
	}
	amplifyWriteJSON(w, http.StatusOK, out)
}

// AWS Amplify documents repositoryCloneMethod as TOKEN for GitHub, SIGV4 for
// AWS CodeCommit and SSH for GitLab and Bitbucket; other hosts carry none.
func amplifyRepositoryCloneMethod(repository string) string {
	repo := strings.ToLower(repository)
	switch {
	case repo == "":
		return ""
	case strings.Contains(repo, "github.com"):
		return "TOKEN"
	case strings.Contains(repo, "codecommit"):
		return "SIGV4"
	case strings.Contains(repo, "gitlab"), strings.Contains(repo, "bitbucket"):
		return "SSH"
	}
	return ""
}

func registerAmplify(srv *sim.Server) {
	amplifyApps = sim.MakeStore[amplifyStoredApp](srv.DB(), "amplify_apps")
	amplifyWebhooks = sim.MakeStore[amplifyStoredWebhook](srv.DB(), "amplify_webhooks")
	amplifyJobs = sim.MakeStore[amplifyStoredJob](srv.DB(), "amplify_jobs")
	amplifyArtifacts = sim.MakeStore[amplifyStoredArtifact](srv.DB(), "amplify_artifacts")
	amplifyDeployments = sim.MakeStore[amplifyStoredDeployment](srv.DB(), "amplify_deployments")
	amplifyRepositoryConnections = sim.MakeStore[amplifyRepositoryConnection](srv.DB(), "amplify_repository_connections")
	amplifyOptimizedImages = sim.MakeStore[amplifyStoredOptimizedImage](srv.DB(), "amplify_optimized_images")

	mux := srv
	appResource := cloudTrailRESTResource("AWS::Amplify::App", "appId", "arn")
	branchResource := cloudTrailRESTResource("AWS::Amplify::Branch", "name", "arn")
	webhookResource := cloudTrailRESTResource("AWS::Amplify::Webhook", "webhookId")
	jobResource := cloudTrailRESTResource("AWS::Amplify::Job", "jobId")
	mux.HandleFunc("POST /apps", cloudTrailRecordedREST("CreateApp", "amplify.amazonaws.com", nil, handleAmplifyCreateApp))
	mux.HandleFunc("GET /apps", cloudTrailRecordedREST("ListApps", "amplify.amazonaws.com", nil, handleAmplifyListApps))
	mux.HandleFunc("GET /apps/{appId}", cloudTrailRecordedREST("GetApp", "amplify.amazonaws.com", appResource, handleAmplifyGetApp))
	mux.HandleFunc("POST /apps/{appId}", cloudTrailRecordedREST("UpdateApp", "amplify.amazonaws.com", appResource, handleAmplifyUpdateApp))
	mux.HandleFunc("DELETE /apps/{appId}", cloudTrailRecordedREST("DeleteApp", "amplify.amazonaws.com", appResource, handleAmplifyDeleteApp))
	mux.HandleFunc("POST /apps/{appId}/branches", cloudTrailRecordedREST("CreateBranch", "amplify.amazonaws.com", appResource, handleAmplifyCreateBranch))
	mux.HandleFunc("GET /apps/{appId}/branches", cloudTrailRecordedREST("ListBranches", "amplify.amazonaws.com", appResource, handleAmplifyListBranches))
	mux.HandleFunc("GET /apps/{appId}/branches/{name}", cloudTrailRecordedREST("GetBranch", "amplify.amazonaws.com", branchResource, handleAmplifyGetBranch))
	mux.HandleFunc("POST /apps/{appId}/branches/{name}", cloudTrailRecordedREST("UpdateBranch", "amplify.amazonaws.com", branchResource, handleAmplifyUpdateBranch))
	mux.HandleFunc("DELETE /apps/{appId}/branches/{name}", cloudTrailRecordedREST("DeleteBranch", "amplify.amazonaws.com", branchResource, handleAmplifyDeleteBranch))
	mux.HandleFunc("POST /apps/{appId}/webhooks", cloudTrailRecordedREST("CreateWebhook", "amplify.amazonaws.com", appResource, handleAmplifyCreateWebhook))
	mux.HandleFunc("GET /apps/{appId}/webhooks", cloudTrailRecordedREST("ListWebhooks", "amplify.amazonaws.com", appResource, handleAmplifyListWebhooks))
	mux.HandleFunc("GET /webhooks/{webhookId}", cloudTrailRecordedREST("GetWebhook", "amplify.amazonaws.com", webhookResource, handleAmplifyGetWebhook))
	mux.HandleFunc("POST /webhooks/{webhookId}", cloudTrailRecordedREST("UpdateWebhook", "amplify.amazonaws.com", webhookResource, handleAmplifyUpdateWebhook))
	mux.HandleFunc("DELETE /webhooks/{webhookId}", cloudTrailRecordedREST("DeleteWebhook", "amplify.amazonaws.com", webhookResource, handleAmplifyDeleteWebhook))
	mux.HandleFunc("POST /apps/{appId}/branches/{name}/jobs", cloudTrailRecordedREST("StartJob", "amplify.amazonaws.com", branchResource, handleAmplifyStartJob))
	mux.HandleFunc("GET /apps/{appId}/branches/{name}/jobs", cloudTrailRecordedREST("ListJobs", "amplify.amazonaws.com", branchResource, handleAmplifyListJobs))
	mux.HandleFunc("GET /apps/{appId}/branches/{name}/jobs/{jobId}", cloudTrailRecordedREST("GetJob", "amplify.amazonaws.com", jobResource, handleAmplifyGetJob))
	mux.HandleFunc("DELETE /apps/{appId}/branches/{name}/jobs/{jobId}/stop", cloudTrailRecordedREST("StopJob", "amplify.amazonaws.com", jobResource, handleAmplifyStopJob))
	mux.HandleFunc("DELETE /apps/{appId}/branches/{name}/jobs/{jobId}", cloudTrailRecordedREST("DeleteJob", "amplify.amazonaws.com", jobResource, handleAmplifyDeleteJob))
	mux.HandleFunc("GET /apps/{appId}/branches/{name}/jobs/{jobId}/artifacts", cloudTrailRecordedREST("ListArtifacts", "amplify.amazonaws.com", jobResource, handleAmplifyListArtifacts))
	mux.HandleFunc("GET /artifacts/{artifactId}", cloudTrailRecordedREST("GetArtifactUrl", "amplify.amazonaws.com", cloudTrailRESTResource("AWS::Amplify::Artifact", "artifactId"), handleAmplifyGetArtifactURL))
	mux.HandleFunc("POST /apps/{appId}/accesslogs", cloudTrailRecordedREST("GenerateAccessLogs", "amplify.amazonaws.com", appResource, handleAmplifyGenerateAccessLogs))
	// CreateDeployment returns upload URLs; StartDeployment (…/deployments/start)
	// starts the job.
	mux.HandleFunc("POST /apps/{appId}/branches/{name}/deployments", cloudTrailRecordedREST("CreateDeployment", "amplify.amazonaws.com", branchResource, handleAmplifyCreateDeployment))
	mux.HandleFunc("POST /apps/{appId}/branches/{name}/deployments/start", cloudTrailRecordedREST("StartDeployment", "amplify.amazonaws.com", branchResource, handleAmplifyStartDeployment))
	mux.HandleFunc("GET /tags/{arn...}", cloudTrailRecordedREST("ListTagsForResource", "amplify.amazonaws.com", appResource, handleAmplifyListTags))
	mux.HandleFunc("POST /tags/{arn...}", cloudTrailRecordedREST("TagResource", "amplify.amazonaws.com", appResource, handleAmplifyTagResource))
	mux.HandleFunc("DELETE /tags/{arn...}", cloudTrailRecordedREST("UntagResource", "amplify.amazonaws.com", appResource, handleAmplifyUntagResource))

	registerAmplifyDomains(srv)
}

type amplifyCreateAppReq struct {
	Name                       string              `json:"name"`
	Description                string              `json:"description,omitempty"`
	Repository                 string              `json:"repository,omitempty"`
	Platform                   string              `json:"platform,omitempty"`
	ComputeRoleArn             string              `json:"computeRoleArn,omitempty"`
	IamServiceRoleArn          string              `json:"iamServiceRoleArn,omitempty"`
	OauthToken                 string              `json:"oauthToken,omitempty"`
	AccessToken                string              `json:"accessToken,omitempty"`
	EnvironmentVariables       map[string]string   `json:"environmentVariables,omitempty"`
	EnableBranchAutoBuild      *bool               `json:"enableBranchAutoBuild,omitempty"`
	EnableBranchAutoDeletion   *bool               `json:"enableBranchAutoDeletion,omitempty"`
	EnableBasicAuth            *bool               `json:"enableBasicAuth,omitempty"`
	BasicAuthCredentials       string              `json:"basicAuthCredentials,omitempty"`
	CustomRules                []AmplifyCustomRule `json:"customRules,omitempty"`
	Tags                       map[string]string   `json:"tags,omitempty"`
	BuildSpec                  string              `json:"buildSpec,omitempty"`
	CustomHeaders              string              `json:"customHeaders,omitempty"`
	EnableAutoBranchCreation   *bool               `json:"enableAutoBranchCreation,omitempty"`
	AutoBranchCreationPatterns []string            `json:"autoBranchCreationPatterns,omitempty"`
	AutoBranchCreationConfig   json.RawMessage     `json:"autoBranchCreationConfig,omitempty"`
	JobConfig                  *AmplifyJobConfig   `json:"jobConfig,omitempty"`
	CacheConfig                *AmplifyCacheConfig `json:"cacheConfig,omitempty"`
}

// amplifyCanAssumeRoles refuses a role whose trust policy does not let AWS
// Amplify assume it; an empty role is accepted.
func amplifyCanAssumeRoles(w http.ResponseWriter, appID string, roles [][2]string) bool {
	for _, named := range roles {
		field, role := named[0], named[1]
		if role == "" {
			continue
		}
		if _, err := iamServiceTrustedRole(role, "amplify.amazonaws.com", amplifyAppARN(appID)); err != nil {
			amplifyWriteError(w, http.StatusBadRequest, "BadRequestException",
				fmt.Sprintf("%s %s cannot be assumed by amplify.amazonaws.com", field, role))
			return false
		}
	}
	return true
}

func handleAmplifyCreateApp(w http.ResponseWriter, r *http.Request) {
	var req amplifyCreateAppReq
	if err := sim.ReadJSON(r, &req); err != nil {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "could not decode: "+err.Error())
		return
	}
	if req.Name == "" {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "name is required")
		return
	}
	id := amplifyRandomID()
	if !amplifyCanAssumeRoles(w, id, [][2]string{
		{"computeRoleArn", req.ComputeRoleArn}, {"iamServiceRoleArn", req.IamServiceRoleArn},
	}) {
		return
	}
	now := amplifyEpoch()
	platform := req.Platform
	if platform == "" {
		platform = "WEB"
	}
	cacheConfig := req.CacheConfig
	if cacheConfig == nil {
		// AWS Amplify defaults the cache configuration to AMPLIFY_MANAGED.
		cacheConfig = &AmplifyCacheConfig{Type: "AMPLIFY_MANAGED"}
	}
	jobConfig := req.JobConfig
	if jobConfig == nil {
		// AWS Amplify defaults BuildComputeType to STANDARD_8GB.
		jobConfig = &AmplifyJobConfig{BuildComputeType: "STANDARD_8GB"}
	}
	app := AmplifyApp{
		AppArn:                amplifyAppARN(id),
		AppId:                 id,
		Name:                  req.Name,
		Description:           req.Description,
		Repository:            req.Repository,
		RepositoryCloneMethod: amplifyRepositoryCloneMethod(req.Repository),
		Platform:              platform,
		CreateTime:            now,
		UpdateTime:            now,
		ComputeRoleArn:        req.ComputeRoleArn,
		IamServiceRoleArn:     req.IamServiceRoleArn,
		EnvironmentVariables:  amplifyEnv(req.EnvironmentVariables),
		DefaultDomain:         id + ".amplifyapp.com",
		// terraform-provider-aws sends the member only when true and relies on the
		// read-back for idempotency.
		EnableBranchAutoBuild:      boolOr(req.EnableBranchAutoBuild, false),
		EnableBranchAutoDeletion:   boolOr(req.EnableBranchAutoDeletion, false),
		EnableBasicAuth:            boolOr(req.EnableBasicAuth, false),
		BasicAuthCredentials:       req.BasicAuthCredentials,
		CustomRules:                req.CustomRules,
		BuildSpec:                  req.BuildSpec,
		CustomHeaders:              req.CustomHeaders,
		EnableAutoBranchCreation:   boolOr(req.EnableAutoBranchCreation, false),
		AutoBranchCreationPatterns: req.AutoBranchCreationPatterns,
		AutoBranchCreationConfig:   req.AutoBranchCreationConfig,
		CacheConfig:                cacheConfig,
		JobConfig:                  jobConfig,
		Tags:                       req.Tags,
	}
	amplifyApps.Put(id, amplifyStoredApp{App: app, Branches: map[string]AmplifyBranch{}})
	if err := amplifySetRepositoryConnection(id, req.Repository, req.AccessToken, req.OauthToken); err != nil {
		amplifyApps.Delete(id)
		amplifyWriteError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
		return
	}
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyApp{"app": app})
}

func boolOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

func handleAmplifyGetApp(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("appId")
	stored, ok := amplifyApps.Get(id)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "app not found")
		return
	}
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyApp{"app": stored.App})
}

func handleAmplifyDeleteApp(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("appId")
	stored, ok := amplifyApps.Get(id)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "app not found")
		return
	}
	wafAssociations.Delete(stored.App.AppArn)
	// Cascade-delete the app's sub-resources so an app reusing the ID starts
	// clean.
	for _, wh := range amplifyWebhooks.List() {
		if wh.AppId == id {
			amplifyWebhooks.Delete(wh.Webhook.WebhookId)
		}
	}
	for _, jb := range amplifyJobs.List() {
		if jb.AppId == id {
			amplifyDeleteArtifactsForJob(jb.Job.Summary.JobId)
			amplifyJobs.Delete(jb.Job.Summary.JobId)
		}
	}
	for _, dep := range amplifyDeployments.List() {
		if dep.AppId == id {
			amplifyDeleteDeployment(dep)
		}
	}
	for branchName := range stored.Branches {
		amplifyStopCompute(id, branchName)
		amplifyInvalidateHostingCache(id, branchName)
	}
	amplifyPurgeOptimizedImages(id, "")
	for _, dom := range amplifyDomains.List() {
		if dom.AppId == id {
			amplifyDomains.Delete(amplifyDomainKey(id, dom.Domain.DomainName))
		}
	}
	for _, be := range amplifyBackends.List() {
		if be.AppId == id {
			amplifyBackends.Delete(amplifyDomainKey(id, be.Env.EnvironmentName))
		}
	}
	amplifyApps.Delete(id)
	amplifyRepositoryConnections.Delete(id)
	amplifyRemoveBuildCache(id, "")
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyApp{"app": stored.App})
}

// amplifyUpdateAppReq tracks presence so an explicit empty value clears the
// stored one.
type amplifyUpdateAppReq struct {
	Name                       *string              `json:"name"`
	Description                *string              `json:"description"`
	Platform                   *string              `json:"platform"`
	ComputeRoleArn             *string              `json:"computeRoleArn"`
	IamServiceRoleArn          *string              `json:"iamServiceRoleArn"`
	EnvironmentVariables       map[string]string    `json:"environmentVariables"`
	EnableBranchAutoBuild      *bool                `json:"enableBranchAutoBuild"`
	EnableBranchAutoDeletion   *bool                `json:"enableBranchAutoDeletion"`
	EnableBasicAuth            *bool                `json:"enableBasicAuth"`
	BasicAuthCredentials       *string              `json:"basicAuthCredentials"`
	CustomRules                *[]AmplifyCustomRule `json:"customRules"`
	BuildSpec                  *string              `json:"buildSpec"`
	CustomHeaders              *string              `json:"customHeaders"`
	EnableAutoBranchCreation   *bool                `json:"enableAutoBranchCreation"`
	AutoBranchCreationPatterns *[]string            `json:"autoBranchCreationPatterns"`
	AutoBranchCreationConfig   json.RawMessage      `json:"autoBranchCreationConfig"`
	Repository                 *string              `json:"repository"`
	OauthToken                 *string              `json:"oauthToken"`
	AccessToken                *string              `json:"accessToken"`
	JobConfig                  *AmplifyJobConfig    `json:"jobConfig"`
	CacheConfig                *AmplifyCacheConfig  `json:"cacheConfig"`
}

func handleAmplifyUpdateApp(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("appId")
	stored, ok := amplifyApps.Get(id)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "app not found")
		return
	}
	var req amplifyUpdateAppReq
	if err := sim.ReadJSON(r, &req); err != nil {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "could not decode: "+err.Error())
		return
	}
	var roles [][2]string
	if req.ComputeRoleArn != nil {
		roles = append(roles, [2]string{"computeRoleArn", *req.ComputeRoleArn})
	}
	if req.IamServiceRoleArn != nil {
		roles = append(roles, [2]string{"iamServiceRoleArn", *req.IamServiceRoleArn})
	}
	if !amplifyCanAssumeRoles(w, id, roles) {
		return
	}
	a := &stored.App
	if req.Name != nil {
		if *req.Name == "" {
			amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "name cannot be empty")
			return
		}
		a.Name = *req.Name
	}
	if req.Description != nil {
		a.Description = *req.Description
	}
	if req.Repository != nil {
		a.Repository = *req.Repository
		a.RepositoryCloneMethod = amplifyRepositoryCloneMethod(*req.Repository)
	}
	if req.Platform != nil && *req.Platform != "" {
		a.Platform = *req.Platform
	}
	if req.ComputeRoleArn != nil {
		a.ComputeRoleArn = *req.ComputeRoleArn
	}
	if req.IamServiceRoleArn != nil {
		a.IamServiceRoleArn = *req.IamServiceRoleArn
	}
	if req.EnvironmentVariables != nil {
		a.EnvironmentVariables = req.EnvironmentVariables
	}
	if req.EnableBranchAutoBuild != nil {
		a.EnableBranchAutoBuild = *req.EnableBranchAutoBuild
	}
	if req.EnableBranchAutoDeletion != nil {
		a.EnableBranchAutoDeletion = *req.EnableBranchAutoDeletion
	}
	if req.EnableBasicAuth != nil {
		a.EnableBasicAuth = *req.EnableBasicAuth
	}
	if req.BasicAuthCredentials != nil {
		a.BasicAuthCredentials = *req.BasicAuthCredentials
	}
	if req.CustomRules != nil {
		a.CustomRules = *req.CustomRules
	}
	if req.BuildSpec != nil {
		a.BuildSpec = *req.BuildSpec
	}
	if req.CustomHeaders != nil {
		a.CustomHeaders = *req.CustomHeaders
	}
	if req.EnableAutoBranchCreation != nil {
		a.EnableAutoBranchCreation = *req.EnableAutoBranchCreation
	}
	if req.AutoBranchCreationPatterns != nil {
		a.AutoBranchCreationPatterns = *req.AutoBranchCreationPatterns
	}
	if len(req.AutoBranchCreationConfig) > 0 {
		if string(req.AutoBranchCreationConfig) == "null" {
			a.AutoBranchCreationConfig = nil
		} else {
			a.AutoBranchCreationConfig = req.AutoBranchCreationConfig
		}
	}
	if req.JobConfig != nil {
		a.JobConfig = req.JobConfig
	}
	if req.CacheConfig != nil {
		a.CacheConfig = req.CacheConfig
	}
	if req.AccessToken != nil || req.OauthToken != nil {
		accessToken, oauthToken := "", ""
		if req.AccessToken != nil {
			accessToken = *req.AccessToken
		}
		if req.OauthToken != nil {
			oauthToken = *req.OauthToken
		}
		if err := amplifySetRepositoryConnection(id, a.Repository, accessToken, oauthToken); err != nil {
			amplifyWriteError(w, http.StatusInternalServerError, "InternalFailure", err.Error())
			return
		}
	} else if req.Repository != nil && *req.Repository == "" {
		amplifyRepositoryConnections.Delete(id)
	}
	// oauthToken and accessToken are write-only and never echoed.
	a.UpdateTime = amplifyEpoch()
	amplifyApps.Put(id, stored)
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyApp{"app": stored.App})
}

const amplifyAWSOwnedKMSKeyID = "aws-owned-amplify"

func amplifySetRepositoryConnection(appID, repository, accessToken, oauthToken string) error {
	token := accessToken
	if token == "" {
		token = oauthToken
	}
	if token == "" {
		return nil
	}
	if repository == "" {
		return fmt.Errorf("repository is required when a repository credential is supplied")
	}
	if err := kmsEnsureKeyMaterial(amplifyAWSOwnedKMSKeyID); err != nil {
		return fmt.Errorf("AWS owned KMS key material could not be generated: %w", err)
	}
	ciphertext, ok := kmsEncryptBytes(amplifyAWSOwnedKMSKeyID, []byte(token))
	if !ok {
		return fmt.Errorf("AWS owned KMS key could not encrypt the repository connection")
	}
	amplifyRepositoryConnections.Put(appID, amplifyRepositoryConnection{
		AppID: appID, Username: amplifyRepositoryUsername(repository), Ciphertext: ciphertext,
	})
	return nil
}

func amplifyRepositoryUsername(repository string) string {
	host := strings.ToLower(repository)
	switch {
	case strings.Contains(host, "github"):
		return "x-access-token"
	case strings.Contains(host, "gitlab"):
		return "oauth2"
	case strings.Contains(host, "bitbucket"):
		return "x-token-auth"
	default:
		return "oauth2"
	}
}

func handleAmplifyListApps(w http.ResponseWriter, r *http.Request) {
	token, maxResults, ok := amplifyPageQuery(w, r)
	if !ok {
		return
	}
	apps := []AmplifyApp{}
	for _, s := range amplifyApps.List() {
		apps = append(apps, s.App)
	}
	amplifyWriteListPage(w, "apps", apps, func(a AmplifyApp) string { return a.AppId }, token, maxResults)
}

type amplifyCreateBranchReq struct {
	BranchName                 string             `json:"branchName"`
	Description                string             `json:"description,omitempty"`
	Stage                      AmplifyBranchStage `json:"stage,omitempty"`
	Framework                  string             `json:"framework,omitempty"`
	EnableNotification         *bool              `json:"enableNotification,omitempty"`
	EnableAutoBuild            *bool              `json:"enableAutoBuild,omitempty"`
	EnableSkewProtection       *bool              `json:"enableSkewProtection,omitempty"`
	EnvironmentVariables       map[string]string  `json:"environmentVariables,omitempty"`
	BasicAuthCredentials       string             `json:"basicAuthCredentials,omitempty"`
	EnableBasicAuth            *bool              `json:"enableBasicAuth,omitempty"`
	EnablePerformanceMode      *bool              `json:"enablePerformanceMode,omitempty"`
	Tags                       map[string]string  `json:"tags,omitempty"`
	BuildSpec                  string             `json:"buildSpec,omitempty"`
	Ttl                        string             `json:"ttl,omitempty"`
	DisplayName                string             `json:"displayName,omitempty"`
	EnablePullRequestPreview   *bool              `json:"enablePullRequestPreview,omitempty"`
	PullRequestEnvironmentName string             `json:"pullRequestEnvironmentName,omitempty"`
	BackendEnvironmentArn      string             `json:"backendEnvironmentArn,omitempty"`
	Backend                    *AmplifyBackend    `json:"backend,omitempty"`
	ComputeRoleArn             string             `json:"computeRoleArn,omitempty"`
}

func handleAmplifyCreateBranch(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	stored, ok := amplifyApps.Get(appID)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "app not found")
		return
	}
	var req amplifyCreateBranchReq
	if err := sim.ReadJSON(r, &req); err != nil {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "could not decode: "+err.Error())
		return
	}
	if req.BranchName == "" {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "branchName is required")
		return
	}
	if _, exists := stored.Branches[req.BranchName]; exists {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "branch already exists")
		return
	}
	if !amplifyCanAssumeRoles(w, appID, [][2]string{{"computeRoleArn", req.ComputeRoleArn}}) {
		return
	}
	now := amplifyEpoch()
	stage := req.Stage
	if stage == "" {
		stage = AmplifyStageNone
	}
	br := AmplifyBranch{
		BranchArn:                  amplifyBranchARN(appID, req.BranchName),
		BranchName:                 req.BranchName,
		Description:                req.Description,
		Stage:                      stage,
		DisplayName:                req.DisplayName,
		Framework:                  req.Framework,
		EnableNotification:         boolOr(req.EnableNotification, false),
		EnableAutoBuild:            boolOr(req.EnableAutoBuild, true),
		EnableSkewProtection:       boolOr(req.EnableSkewProtection, false),
		EnvironmentVariables:       amplifyEnv(req.EnvironmentVariables),
		BasicAuthCredentials:       req.BasicAuthCredentials,
		EnableBasicAuth:            boolOr(req.EnableBasicAuth, false),
		EnablePerformanceMode:      boolOr(req.EnablePerformanceMode, false),
		Tags:                       req.Tags,
		BuildSpec:                  req.BuildSpec,
		TtL:                        req.Ttl,
		EnablePullRequestPreview:   boolOr(req.EnablePullRequestPreview, false),
		PullRequestEnvironmentName: req.PullRequestEnvironmentName,
		BackendEnvironmentArn:      req.BackendEnvironmentArn,
		Backend:                    req.Backend,
		ComputeRoleArn:             req.ComputeRoleArn,
		CreateTime:                 now,
		UpdateTime:                 now,
		TotalNumberOfJobs:          "0",
		CustomDomains:              []string{},
		AssociatedResources:        []string{},
	}
	if br.TtL == "" {
		br.TtL = "5"
	}
	stored.Branches[req.BranchName] = br
	amplifyApps.Put(appID, stored)
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyBranch{"branch": br})
}

func handleAmplifyGetBranch(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	name := r.PathValue("name")
	stored, ok := amplifyApps.Get(appID)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "app not found")
		return
	}
	br, ok := stored.Branches[name]
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "branch not found")
		return
	}
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyBranch{"branch": br})
}

type amplifyUpdateBranchReq struct {
	Description                *string             `json:"description"`
	Framework                  *string             `json:"framework"`
	Stage                      *AmplifyBranchStage `json:"stage"`
	EnableNotification         *bool               `json:"enableNotification"`
	EnableAutoBuild            *bool               `json:"enableAutoBuild"`
	EnableSkewProtection       *bool               `json:"enableSkewProtection"`
	EnvironmentVariables       map[string]string   `json:"environmentVariables"`
	BasicAuthCredentials       *string             `json:"basicAuthCredentials"`
	EnableBasicAuth            *bool               `json:"enableBasicAuth"`
	EnablePerformanceMode      *bool               `json:"enablePerformanceMode"`
	BuildSpec                  *string             `json:"buildSpec"`
	Ttl                        *string             `json:"ttl"`
	DisplayName                *string             `json:"displayName"`
	EnablePullRequestPreview   *bool               `json:"enablePullRequestPreview"`
	PullRequestEnvironmentName *string             `json:"pullRequestEnvironmentName"`
	BackendEnvironmentArn      *string             `json:"backendEnvironmentArn"`
	Backend                    *AmplifyBackend     `json:"backend"`
	ComputeRoleArn             *string             `json:"computeRoleArn"`
}

func handleAmplifyUpdateBranch(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	name := r.PathValue("name")
	stored, ok := amplifyApps.Get(appID)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "app not found")
		return
	}
	br, ok := stored.Branches[name]
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "branch not found")
		return
	}
	var req amplifyUpdateBranchReq
	if err := sim.ReadJSON(r, &req); err != nil {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "could not decode: "+err.Error())
		return
	}
	if req.ComputeRoleArn != nil && !amplifyCanAssumeRoles(w, appID, [][2]string{{"computeRoleArn", *req.ComputeRoleArn}}) {
		return
	}
	if req.Description != nil {
		br.Description = *req.Description
	}
	if req.Framework != nil {
		br.Framework = *req.Framework
	}
	if req.Stage != nil && *req.Stage != "" {
		br.Stage = *req.Stage
	}
	if req.EnableNotification != nil {
		br.EnableNotification = *req.EnableNotification
	}
	if req.EnableAutoBuild != nil {
		br.EnableAutoBuild = *req.EnableAutoBuild
	}
	if req.EnableSkewProtection != nil {
		br.EnableSkewProtection = *req.EnableSkewProtection
	}
	if req.EnvironmentVariables != nil {
		br.EnvironmentVariables = req.EnvironmentVariables
	}
	if req.BasicAuthCredentials != nil {
		br.BasicAuthCredentials = *req.BasicAuthCredentials
	}
	if req.EnableBasicAuth != nil {
		br.EnableBasicAuth = *req.EnableBasicAuth
	}
	if req.EnablePerformanceMode != nil {
		br.EnablePerformanceMode = *req.EnablePerformanceMode
	}
	if req.BuildSpec != nil {
		br.BuildSpec = *req.BuildSpec
	}
	if req.Ttl != nil && *req.Ttl != "" {
		br.TtL = *req.Ttl
	}
	if req.DisplayName != nil {
		br.DisplayName = *req.DisplayName
	}
	if req.EnablePullRequestPreview != nil {
		br.EnablePullRequestPreview = *req.EnablePullRequestPreview
	}
	if req.PullRequestEnvironmentName != nil {
		br.PullRequestEnvironmentName = *req.PullRequestEnvironmentName
	}
	if req.BackendEnvironmentArn != nil {
		br.BackendEnvironmentArn = *req.BackendEnvironmentArn
	}
	if req.Backend != nil {
		br.Backend = req.Backend
	}
	if req.ComputeRoleArn != nil {
		br.ComputeRoleArn = *req.ComputeRoleArn
	}
	br.UpdateTime = amplifyEpoch()
	stored.Branches[name] = br
	amplifyApps.Put(appID, stored)
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyBranch{"branch": br})
}

func handleAmplifyDeleteBranch(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	name := r.PathValue("name")
	stored, ok := amplifyApps.Get(appID)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "app not found")
		return
	}
	br, ok := stored.Branches[name]
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "branch not found")
		return
	}
	for _, jb := range amplifyJobs.List() {
		if jb.AppId == appID && jb.BranchName == name {
			amplifyDeleteArtifactsForJob(jb.Job.Summary.JobId)
			amplifyJobs.Delete(jb.Job.Summary.JobId)
		}
	}
	for _, dep := range amplifyDeployments.List() {
		if dep.AppId == appID && dep.BranchName == name {
			amplifyDeleteDeployment(dep)
		}
	}
	amplifyStopCompute(appID, name)
	amplifyInvalidateHostingCache(appID, name)
	amplifyPurgeOptimizedImages(appID, name)
	amplifyRemoveBuildCache(appID, name)
	delete(stored.Branches, name)
	amplifyApps.Put(appID, stored)
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyBranch{"branch": br})
}

func handleAmplifyListBranches(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	stored, ok := amplifyApps.Get(appID)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "app not found")
		return
	}
	token, maxResults, ok := amplifyPageQuery(w, r)
	if !ok {
		return
	}
	branches := make([]AmplifyBranch, 0, len(stored.Branches))
	for _, br := range stored.Branches {
		branches = append(branches, br)
	}
	amplifyWriteListPage(w, "branches", branches, func(b AmplifyBranch) string { return b.BranchName }, token, maxResults)
}

type amplifyCreateWebhookReq struct {
	BranchName  string `json:"branchName"`
	Description string `json:"description,omitempty"`
}

// Persisted rows may lack appId in the embedded wire struct; the row's AppId
// is authoritative.
func amplifyWebhookWire(stored amplifyStoredWebhook) AmplifyWebhook {
	wh := stored.Webhook
	wh.AppId = stored.AppId
	return wh
}

func handleAmplifyCreateWebhook(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	app, ok := amplifyApps.Get(appID)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "app not found")
		return
	}
	var req amplifyCreateWebhookReq
	if err := sim.ReadJSON(r, &req); err != nil {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "could not decode: "+err.Error())
		return
	}
	if req.BranchName == "" {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "branchName is required")
		return
	}
	id := amplifyRandomID()
	now := amplifyEpoch()
	wh := AmplifyWebhook{
		WebhookArn:  amplifyWebhookARN(id),
		WebhookId:   id,
		WebhookUrl:  "https://webhooks.amplify." + awsRegion() + ".amazonaws.com/prod/webhooks?id=" + id + "&token=" + amplifyRandomID(),
		AppId:       appID,
		BranchName:  req.BranchName,
		Description: req.Description,
		CreateTime:  now,
		UpdateTime:  now,
	}
	amplifyWebhooks.Put(id, amplifyStoredWebhook{Webhook: wh, AppId: appID})
	if app.App.WebhookCreateTime == 0 {
		app.App.WebhookCreateTime = now
		amplifyApps.Put(appID, app)
	}
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyWebhook{"webhook": wh})
}

func handleAmplifyGetWebhook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("webhookId")
	stored, ok := amplifyWebhooks.Get(id)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "webhook not found")
		return
	}
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyWebhook{"webhook": amplifyWebhookWire(stored)})
}

func handleAmplifyUpdateWebhook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("webhookId")
	stored, ok := amplifyWebhooks.Get(id)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "webhook not found")
		return
	}
	var req struct {
		BranchName  *string `json:"branchName"`
		Description *string `json:"description"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "could not decode: "+err.Error())
		return
	}
	if req.BranchName != nil && *req.BranchName != "" {
		stored.Webhook.BranchName = *req.BranchName
	}
	if req.Description != nil {
		stored.Webhook.Description = *req.Description
	}
	stored.Webhook.UpdateTime = amplifyEpoch()
	amplifyWebhooks.Put(id, stored)
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyWebhook{"webhook": amplifyWebhookWire(stored)})
}

func handleAmplifyDeleteWebhook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("webhookId")
	stored, ok := amplifyWebhooks.Get(id)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "webhook not found")
		return
	}
	amplifyWebhooks.Delete(id)
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyWebhook{"webhook": amplifyWebhookWire(stored)})
}

func handleAmplifyListWebhooks(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	if _, ok := amplifyApps.Get(appID); !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "app not found")
		return
	}
	token, maxResults, ok := amplifyPageQuery(w, r)
	if !ok {
		return
	}
	items := []AmplifyWebhook{}
	for _, s := range amplifyWebhooks.List() {
		if s.AppId == appID {
			items = append(items, amplifyWebhookWire(s))
		}
	}
	amplifyWriteListPage(w, "webhooks", items, func(wh AmplifyWebhook) string { return wh.WebhookId }, token, maxResults)
}

type amplifyStartJobReq struct {
	JobType       string  `json:"jobType"`
	JobReason     string  `json:"jobReason,omitempty"`
	CommitId      string  `json:"commitId,omitempty"`
	CommitMessage string  `json:"commitMessage,omitempty"`
	CommitTime    float64 `json:"commitTime,omitempty"`
	JobId         string  `json:"jobId,omitempty"`
}

func amplifyJobSteps(start float64, status AmplifyJobStatus) []AmplifyJobStep {
	return []AmplifyJobStep{
		{StepName: "PROVISION", StartTime: start, Status: status},
		{StepName: "BUILD", StartTime: start, Status: status},
		{StepName: "DEPLOY", StartTime: start, Status: status},
	}
}

func handleAmplifyStartJob(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	branch := r.PathValue("name")
	stored, ok := amplifyApps.Get(appID)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "app not found")
		return
	}
	if _, ok := stored.Branches[branch]; !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "branch not found")
		return
	}
	var req amplifyStartJobReq
	if err := sim.ReadJSON(r, &req); err != nil {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "could not decode: "+err.Error())
		return
	}
	switch req.JobType {
	case "RELEASE", "WEB_HOOK":
	case "RETRY":
		if req.JobId == "" {
			amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "jobId is required when jobType is RETRY")
			return
		}
		previous, exists := amplifyJobs.Get(req.JobId)
		if !exists || previous.AppId != appID || previous.BranchName != branch {
			amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "job to retry was not found")
			return
		}
		req.CommitId = previous.Job.Summary.CommitId
		req.CommitMessage = previous.Job.Summary.CommitMessage
		req.CommitTime = previous.Job.Summary.CommitTime
	case "MANUAL":
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException",
			"manual apps deploy through StartDeployment with uploaded or source URL content")
		return
	default:
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException",
			"jobType must be RELEASE, RETRY, MANUAL, or WEB_HOOK")
		return
	}
	br := stored.Branches[branch]
	spec, repo, buildable := amplifyRealBuildPlan(stored.App, br)
	if !buildable {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException",
			"the app must have a clonable HTTP or HTTPS repository before a job can start")
		return
	}
	now := amplifyEpoch()
	jobID := amplifyJobID()
	summary := AmplifyJobSummary{
		JobArn:        amplifyJobARN(appID, branch, jobID),
		JobId:         jobID,
		CommitId:      req.CommitId,
		CommitMessage: req.CommitMessage,
		CommitTime:    req.CommitTime,
		StartTime:     now,
		Status:        AmplifyJobStatusPending,
		JobType:       req.JobType,
	}
	if summary.CommitTime == 0 {
		summary.CommitTime = now
	}
	job := AmplifyJob{Summary: summary, Steps: amplifyJobSteps(now, AmplifyJobStatusPending)}
	urlBase := amplifyURLBase(r)
	buildPlan := &amplifyPersistedBuildPlan{
		URLBase:  urlBase,
		Repo:     repo,
		SpecText: spec,
		Env:      amplifyBuildEnv(stored.App, br, jobID),
		CommitID: req.CommitId,
	}
	amplifyJobs.Put(jobID, amplifyStoredJob{
		Job: job, AppId: appID, BranchName: branch, BuildPlan: buildPlan,
	})
	amplifyTrackJobStart(appID, branch, jobID)
	amplifyScheduleRealBuild(appID, branch, jobID, urlBase, repo, spec,
		buildPlan.Env, req.CommitId)
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyJobSummary{"jobSummary": summary})
}

func amplifyTrackJobStart(appID, branch, jobID string) {
	stored, ok := amplifyApps.Get(appID)
	if !ok {
		return
	}
	br, ok := stored.Branches[branch]
	if !ok {
		return
	}
	br.ActiveJobId = jobID
	br.TotalNumberOfJobs = strconv.Itoa(amplifyBranchJobCount(appID, branch))
	stored.Branches[branch] = br
	amplifyApps.Put(appID, stored)
}

func recoverAmplifyJobs() {
	for _, stored := range amplifyJobs.List() {
		status := stored.Job.Summary.Status
		if status != AmplifyJobStatusPending && status != AmplifyJobStatusRunning {
			continue
		}
		jobID := stored.Job.Summary.JobId
		switch {
		case stored.BuildPlan != nil:
			plan := stored.BuildPlan
			amplifyScheduleRealBuildMode(
				stored.AppId, stored.BranchName, jobID,
				plan.URLBase, plan.Repo, plan.SpecText, plan.Env, plan.CommitID, true,
			)
		case stored.DeploymentPlan != nil:
			plan := stored.DeploymentPlan
			amplifyScheduleDeploymentMode(
				stored.AppId, stored.BranchName, jobID,
				plan.URLBase, plan.Uploads, true,
			)
		}
	}
}

type amplifyUploadedArtifact struct {
	FileName string
	Key      string
}

func amplifyScheduleDeployment(appID, branch, jobID, urlBase string, uploads []amplifyUploadedArtifact) {
	amplifyScheduleDeploymentMode(appID, branch, jobID, urlBase, uploads, false)
}

func amplifyScheduleDeploymentMode(appID, branch, jobID, urlBase string, uploads []amplifyUploadedArtifact, recovering bool) {
	bg.Go(func() {
		if recovering {
			stored, ok := amplifyJobs.Get(jobID)
			if !ok || (stored.Job.Summary.Status != AmplifyJobStatusPending && stored.Job.Summary.Status != AmplifyJobStatusRunning) {
				return
			}
			if stored.Job.Summary.Status == AmplifyJobStatusPending &&
				!amplifyAdvanceJob(jobID, AmplifyJobStatusPending, AmplifyJobStatusRunning) {
				return
			}
		} else if !amplifyAdvanceJob(jobID, AmplifyJobStatusPending, AmplifyJobStatusRunning) {
			return
		}
		for _, up := range uploads {
			amplifyRegisterJobArtifact(urlBase, appID, branch, jobID, amplifyArtifactID(jobID), up.FileName, up.Key)
		}
		if len(uploads) == 1 {
			amplifySetJobStepArtifactsURL(jobID, "DEPLOY",
				amplifyPresignedS3URLBase(urlBase, uploads[0].Key, http.MethodGet))
		}
		if failure := amplifyDeploymentValidationFailure(appID, branch, jobID); failure != "" {
			amplifyFailJobDeployStep(appID, branch, jobID, urlBase, failure)
			return
		}
		if !amplifyAdvanceJob(jobID, AmplifyJobStatusRunning, AmplifyJobStatusSucceed) {
			amplifyDeleteArtifactsForJob(jobID)
			return
		}
		amplifyMarkProductionDeploy(appID, branch, jobID)
	})
}

// amplifyDeploymentValidationFailure returns the DEPLOY step's failure line
// for unreadable artifacts or an invalid deploy-manifest.json, or "" when the
// deployment can serve.
func amplifyDeploymentValidationFailure(appID, branch, jobID string) string {
	files, err := amplifyJobArtifactFiles(appID, branch, jobID)
	if err != nil {
		return fmt.Sprintf("!!! Failed to read the deployment artifacts: %v", err)
	}
	stored, ok := amplifyApps.Get(appID)
	if !ok || !amplifyPlatformUsesManifest(stored.App.Platform) {
		return ""
	}
	manifestData, ok := files["deploy-manifest.json"]
	if !ok {
		return ""
	}
	if _, err := amplifyParseDeployManifest(manifestData); err != nil {
		return fmt.Sprintf("!!! CustomerError: We failed to validate the deploy-manifest.json file found in your build output directory. %v", err)
	}
	return ""
}

// amplifyFailJobDeployStep fails the DEPLOY step with the validation error in
// its log; the bundle never becomes servable.
func amplifyFailJobDeployStep(appID, branch, jobID, urlBase, failure string) {
	stepLog := &amplifyStepLog{}
	stepLog.Printf("%s", failure)
	logURL, err := amplifyStoreStepLog(urlBase, appID, branch, jobID, "DEPLOY", stepLog)
	if err != nil {
		log.Printf("amplify: store the DEPLOY log of job %s: %v", jobID, err)
	}
	amplifyUpdateJobStep(jobID, "DEPLOY", func(s *AmplifyJobStep) {
		s.Status = AmplifyJobStatusFailed
		s.EndTime = amplifyEpoch()
		s.LogUrl = logURL
	})
	amplifyAdvanceJob(jobID, AmplifyJobStatusRunning, AmplifyJobStatusFailed)
	amplifyDeleteArtifactsForJob(jobID)
}

func amplifySetJobStepArtifactsURL(jobID, stepName, artifactURL string) {
	amplifyJobs.Update(jobID, func(job *amplifyStoredJob) {
		for index := range job.Job.Steps {
			if job.Job.Steps[index].StepName == stepName {
				job.Job.Steps[index].ArtifactsUrl = artifactURL
				return
			}
		}
	})
}

func amplifySetJobStepTestURLs(jobID, stepName, artifactsURL, configURL string) {
	amplifyJobs.Update(jobID, func(job *amplifyStoredJob) {
		for index := range job.Job.Steps {
			if job.Job.Steps[index].StepName == stepName {
				job.Job.Steps[index].TestArtifactsUrl = artifactsURL
				job.Job.Steps[index].TestConfigUrl = configURL
				return
			}
		}
	})
}

// amplifyAdvanceJob refuses to overwrite a job that left the expected state.
func amplifyAdvanceJob(jobID string, from, to AmplifyJobStatus) bool {
	advanced := false
	amplifyJobs.Update(jobID, func(j *amplifyStoredJob) {
		if j.Job.Summary.Status != from {
			return
		}
		j.Job.Summary.Status = to
		now := amplifyEpoch()
		if to.Terminal() {
			j.Job.Summary.EndTime = now
		}
		for i := range j.Job.Steps {
			j.Job.Steps[i].Status = to
			if to.Terminal() {
				j.Job.Steps[i].EndTime = now
			}
		}
		advanced = true
	})
	return advanced
}

// amplifyMarkProductionDeploy sets the app's productionBranch after a
// successful job on a PRODUCTION-stage branch.
func amplifyMarkProductionDeploy(appID, branch, jobID string) {
	job, ok := amplifyJobs.Get(jobID)
	if !ok || job.Job.Summary.Status != AmplifyJobStatusSucceed {
		return
	}
	stored, ok := amplifyApps.Get(appID)
	if !ok {
		return
	}
	br, ok := stored.Branches[branch]
	if !ok || br.Stage != AmplifyStageProduction {
		return
	}
	stored.App.ProductionBranch = &AmplifyProductionBranch{
		BranchName:     branch,
		LastDeployTime: job.Job.Summary.EndTime,
		Status:         job.Job.Summary.Status,
	}
	amplifyApps.Put(appID, stored)
}

func amplifyBranchJobCount(appID, branch string) int {
	n := 0
	for _, j := range amplifyJobs.List() {
		if j.AppId == appID && j.BranchName == branch {
			n++
		}
	}
	return n
}

func amplifyRegisterJobArtifact(urlBase, appID, branch, jobID, artifactID, fileName, key string) {
	amplifyArtifacts.Put(artifactID, amplifyStoredArtifact{
		Artifact: AmplifyArtifact{
			ArtifactId:       artifactID,
			ArtifactFileName: fileName,
		},
		AppId:         appID,
		BranchName:    branch,
		JobId:         jobID,
		Key:           key,
		URL:           amplifyPresignedS3URLBase(urlBase, key, http.MethodGet),
		HostedContent: true,
	})
}

func amplifyRegisterEndToEndTestArtifact(urlBase, appID, branch, jobID, artifactID, fileName, key string) {
	amplifyArtifacts.Put(artifactID, amplifyStoredArtifact{
		Artifact: AmplifyArtifact{
			ArtifactId:       artifactID,
			ArtifactFileName: fileName,
		},
		AppId:        appID,
		BranchName:   branch,
		JobId:        jobID,
		Key:          key,
		URL:          amplifyPresignedS3URLBase(urlBase, key, http.MethodGet),
		EndToEndTest: true,
	})
}

func amplifyRegisterAuxiliaryArtifact(urlBase, appID, branch, jobID, artifactID, fileName, key string) {
	amplifyArtifacts.Put(artifactID, amplifyStoredArtifact{
		Artifact: AmplifyArtifact{
			ArtifactId:       artifactID,
			ArtifactFileName: fileName,
		},
		AppId:      appID,
		BranchName: branch,
		JobId:      jobID,
		Key:        key,
		URL:        amplifyPresignedS3URLBase(urlBase, key, http.MethodGet),
	})
}

func amplifyDeleteArtifactsForJob(jobID string) {
	for _, artifact := range amplifyArtifacts.List() {
		if artifact.JobId == jobID {
			s3DeleteObjectRow(s3ObjectKey(amplifyArtifactBucketName(), artifact.Key))
			amplifyArtifacts.Delete(artifact.Artifact.ArtifactId)
		}
	}
}

func amplifyDeleteDeployment(dep amplifyStoredDeployment) {
	bucket := amplifyArtifactBucketName()
	s3DeleteObjectRow(s3ObjectKey(bucket, dep.ZipKey))
	for _, key := range dep.FileKeys {
		s3DeleteObjectRow(s3ObjectKey(bucket, key))
	}
	amplifyDeployments.Delete(dep.JobId)
}

func amplifyArtifactBucketName() string {
	return s3EnsureServiceBucket("amplify-sim-artifacts-" + awsRegion() + "-" + awsAccountID())
}

func amplifyPutS3Object(key, contentType string, data []byte) error {
	storeKey := s3ObjectKey(amplifyArtifactBucketName(), key)
	release := s3ObjectWriters.Lock(storeKey)
	defer release()
	_, err := s3StoreObjectData(S3Object{
		Key:          storeKey,
		ContentType:  contentType,
		LastModified: time.Now().UTC(),
		Metadata:     map[string]string{"amplify": "true"},
	}, data)
	return err
}

func amplifyURLBase(r *http.Request) string {
	return awsRequestURLBase(r)
}

func awsRequestURLBase(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if forwarded := r.Header.Get("X-Forwarded-Proto"); forwarded == "http" || forwarded == "https" {
		scheme = forwarded
	}
	return scheme + "://" + r.Host
}

// AWS Amplify signs its URLs with the service credential, not the caller's.
// A presigned URL commits to one method: GET for downloads, PUT for uploads.
func amplifyPresignedS3URLBase(urlBase, key, method string) string {
	return presignedS3URLBase(urlBase, amplifyArtifactBucketName(), key, method)
}

func presignedS3URLBase(urlBase, bucket, key, method string) string {
	return presignedS3URLAs(urlBase, bucket, key, method, awsServiceCredential.accessKeyID, awsServiceCredential.secretAccessKey, "")
}

// A temporary credential's session token travels in X-Amz-Security-Token.
func presignedS3URLAs(urlBase, bucket, key, method, accessKeyID, secretAccessKey, sessionToken string) string {
	host := urlBase
	if u, err := url.Parse(urlBase); err == nil && u.Host != "" {
		host = u.Host
	}
	path := "/" + bucket + "/" + key
	now := time.Now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	region := awsRegion()
	cred := credScope{accessKeyID: accessKeyID, date: dateStamp, region: region, service: "s3"}

	q := url.Values{}
	q.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	q.Set("X-Amz-Credential", accessKeyID+"/"+dateStamp+"/"+region+"/s3/aws4_request")
	q.Set("X-Amz-Date", amzDate)
	q.Set("X-Amz-Expires", "3600")
	q.Set("X-Amz-SignedHeaders", "host")
	if sessionToken != "" {
		q.Set("X-Amz-Security-Token", sessionToken)
	}

	// Match sigv4VerifyPresigned: sign only host, with an unsigned payload.
	canonReq := strings.Join([]string{
		method,
		awsURIEncode(path, false),
		sigv4CanonicalQuery(q, true),
		"host:" + host + "\n",
		"host",
		"UNSIGNED-PAYLOAD",
	}, "\n")
	q.Set("X-Amz-Signature", sigv4Signature(secretAccessKey, cred, amzDate, canonReq))
	return urlBase + (&url.URL{Path: path}).EscapedPath() + "?" + q.Encode()
}

func amplifyPresignedS3URL(r *http.Request, key, method string) string {
	return amplifyPresignedS3URLBase(amplifyURLBase(r), key, method)
}

func amplifyJobForRequest(r *http.Request) (amplifyStoredJob, bool) {
	appID := r.PathValue("appId")
	branch := r.PathValue("name")
	jobID := r.PathValue("jobId")
	stored, ok := amplifyJobs.Get(jobID)
	if !ok || stored.AppId != appID || stored.BranchName != branch {
		return amplifyStoredJob{}, false
	}
	return stored, true
}

func amplifyUpdateBranchAfterJobChange(appID, branch, changedJobID string) {
	stored, ok := amplifyApps.Get(appID)
	if !ok {
		return
	}
	br, ok := stored.Branches[branch]
	if !ok {
		return
	}
	br.TotalNumberOfJobs = strconv.Itoa(amplifyBranchJobCount(appID, branch))
	if br.ActiveJobId == changedJobID {
		br.ActiveJobId = ""
	}
	stored.Branches[branch] = br
	amplifyApps.Put(appID, stored)
}

func handleAmplifyGetJob(w http.ResponseWriter, r *http.Request) {
	stored, ok := amplifyJobForRequest(r)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "job not found")
		return
	}
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyJob{"job": stored.Job})
}

func handleAmplifyStopJob(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("jobId")
	stored, ok := amplifyJobForRequest(r)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "job not found")
		return
	}
	if status := stored.Job.Summary.Status; status.Terminal() {
		// AWS Amplify stops only in-progress jobs.
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException",
			fmt.Sprintf("Job with id %s is already in status %s and cannot be stopped", jobID, status))
		return
	}
	// Cancel the build container before the asynchronous worker can commit a
	// later terminal result.
	now := amplifyEpoch()
	stored.Job.Summary.Status = AmplifyJobStatusCancelled
	stored.Job.Summary.EndTime = now
	for i := range stored.Job.Steps {
		if !stored.Job.Steps[i].Status.Terminal() {
			stored.Job.Steps[i].Status = AmplifyJobStatusCancelled
			stored.Job.Steps[i].EndTime = now
		}
	}
	amplifyJobs.Put(jobID, stored)
	amplifyCancelRunningBuild(jobID)
	amplifyUpdateBranchAfterJobChange(stored.AppId, stored.BranchName, jobID)
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyJobSummary{"jobSummary": stored.Job.Summary})
}

func handleAmplifyDeleteJob(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("jobId")
	stored, ok := amplifyJobForRequest(r)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "job not found")
		return
	}
	amplifyDeleteArtifactsForJob(jobID)
	amplifyJobs.Delete(jobID)
	amplifyUpdateBranchAfterJobChange(stored.AppId, stored.BranchName, jobID)
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyJobSummary{"jobSummary": stored.Job.Summary})
}

func handleAmplifyListJobs(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	branch := r.PathValue("name")
	if _, ok := amplifyApps.Get(appID); !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "app not found")
		return
	}
	token, maxResults, ok := amplifyPageQuery(w, r)
	if !ok {
		return
	}
	summaries := []AmplifyJobSummary{}
	for _, j := range amplifyJobs.List() {
		if j.AppId == appID && j.BranchName == branch {
			summaries = append(summaries, j.Job.Summary)
		}
	}
	// ListJobs returns the newest job first.
	amplifyWriteListPage(w, "jobSummaries", summaries, func(j AmplifyJobSummary) string {
		return awsDescKey(awsFloatKey(j.StartTime)) + "\x00" + j.JobId
	}, token, maxResults)
}

func handleAmplifyListArtifacts(w http.ResponseWriter, r *http.Request) {
	storedJob, ok := amplifyJobForRequest(r)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "job not found")
		return
	}
	token, maxResults, ok := amplifyPageQuery(w, r)
	if !ok {
		return
	}
	artifacts := []AmplifyArtifact{}
	for _, stored := range amplifyArtifacts.List() {
		if stored.AppId == storedJob.AppId &&
			stored.BranchName == storedJob.BranchName &&
			stored.JobId == storedJob.Job.Summary.JobId &&
			stored.EndToEndTest {
			artifacts = append(artifacts, stored.Artifact)
		}
	}
	amplifyWriteListPage(w, "artifacts", artifacts, func(a AmplifyArtifact) string { return a.ArtifactId }, token, maxResults)
}

func handleAmplifyGetArtifactURL(w http.ResponseWriter, r *http.Request) {
	artifactID := r.PathValue("artifactId")
	stored, ok := amplifyArtifacts.Get(artifactID)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "artifact not found")
		return
	}
	amplifyWriteJSON(w, http.StatusOK, map[string]string{
		"artifactId":  stored.Artifact.ArtifactId,
		"artifactUrl": stored.URL,
	})
}

type amplifyGenerateAccessLogsReq struct {
	DomainName string  `json:"domainName"`
	StartTime  float64 `json:"startTime,omitempty"`
	EndTime    float64 `json:"endTime,omitempty"`
}

func handleAmplifyGenerateAccessLogs(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	stored, ok := amplifyApps.Get(appID)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "app not found")
		return
	}
	var req amplifyGenerateAccessLogsReq
	if err := sim.ReadJSON(r, &req); err != nil {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "could not decode body: "+err.Error())
		return
	}
	if req.DomainName == "" {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "domainName is required")
		return
	}
	if !amplifyAppOwnsDomain(stored, req.DomainName) {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "domain not found")
		return
	}
	key := "accesslogs/" + appID + "/" + req.DomainName + "/" + strconv.FormatInt(time.Now().UTC().UnixNano(), 10) + ".log"
	if err := amplifyPutS3Object(key, "text/plain", []byte("date time x-edge-location sc-bytes c-ip cs-method cs-host cs-uri-stem sc-status\n")); err != nil {
		amplifyWriteError(w, http.StatusInternalServerError, "InternalFailureException", err.Error())
		return
	}
	amplifyWriteJSON(w, http.StatusOK, map[string]string{
		"logUrl": amplifyPresignedS3URL(r, key, http.MethodGet),
	})
}

func amplifyAppOwnsDomain(stored amplifyStoredApp, domain string) bool {
	if stored.App.DefaultDomain == domain {
		return true
	}
	for _, domainAssoc := range amplifyDomains.List() {
		if domainAssoc.AppId == stored.App.AppId && domainAssoc.Domain.DomainName == domain {
			return true
		}
	}
	return false
}

type amplifyCreateDeploymentReq struct {
	FileMap map[string]string `json:"fileMap,omitempty"`
}

// CreateDeployment has no NotFoundException in the model; an unknown app or
// branch is a BadRequestException.
func handleAmplifyCreateDeployment(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	branch := r.PathValue("name")
	stored, ok := amplifyApps.Get(appID)
	if !ok {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "app not found: "+appID)
		return
	}
	if _, ok := stored.Branches[branch]; !ok {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "branch not found: "+branch)
		return
	}
	var req amplifyCreateDeploymentReq
	if err := sim.ReadJSON(r, &req); err != nil {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "could not decode body: "+err.Error())
		return
	}
	jobID := amplifyJobID()
	keyBase := "deployments/" + appID + "/" + branch + "/" + jobID
	dep := amplifyStoredDeployment{
		JobId:      jobID,
		AppId:      appID,
		BranchName: branch,
		ZipKey:     keyBase + "/archive.zip",
		FileKeys:   map[string]string{},
		FileHashes: map[string]string{},
		CreateTime: amplifyEpoch(),
	}
	fileUploadUrls := map[string]string{}
	for name := range req.FileMap {
		key := keyBase + "/files/" + name
		dep.FileKeys[name] = key
		dep.FileHashes[name] = strings.ToLower(req.FileMap[name])
		fileUploadUrls[name] = amplifyPresignedS3URL(r, key, http.MethodPut)
	}
	amplifyDeployments.Put(jobID, dep)
	amplifyWriteJSON(w, http.StatusOK, map[string]any{
		"jobId":          jobID,
		"fileUploadUrls": fileUploadUrls,
		"zipUploadUrl":   amplifyPresignedS3URL(r, dep.ZipKey, http.MethodPut),
	})
}

type amplifyStartDeploymentReq struct {
	JobId         string               `json:"jobId,omitempty"`
	SourceUrl     string               `json:"sourceUrl,omitempty"`
	SourceUrlType AmplifySourceUrlType `json:"sourceUrlType,omitempty"`
}

func handleAmplifyStartDeployment(w http.ResponseWriter, r *http.Request) {
	appID := r.PathValue("appId")
	branch := r.PathValue("name")
	stored, ok := amplifyApps.Get(appID)
	if !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "app not found")
		return
	}
	if _, ok := stored.Branches[branch]; !ok {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "branch not found")
		return
	}
	var req amplifyStartDeploymentReq
	if err := sim.ReadJSON(r, &req); err != nil {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "could not decode body: "+err.Error())
		return
	}
	if req.JobId == "" && req.SourceUrl == "" {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException",
			"Must specify jobId or sourceUrl for StartDeploymentRequest")
		return
	}
	if req.JobId != "" && req.SourceUrl != "" {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException",
			"Cannot specify both jobId and sourceUrl for StartDeploymentRequest")
		return
	}
	now := amplifyEpoch()
	// A manual deployment has no commit, and the model requires commitTime;
	// the job reports its own start.
	summary := AmplifyJobSummary{
		CommitTime: now,
		StartTime:  now,
		Status:     AmplifyJobStatusPending,
		JobType:    "MANUAL",
	}
	var uploads []amplifyUploadedArtifact
	if req.JobId != "" {
		dep, ok := amplifyDeployments.Get(req.JobId)
		if !ok || dep.AppId != appID || dep.BranchName != branch {
			amplifyWriteError(w, http.StatusNotFound, "NotFoundException",
				"no deployment found for jobId "+req.JobId)
			return
		}
		summary.JobId = dep.JobId
		bucket := amplifyArtifactBucketName()
		if _, ok := s3Objects.Get(s3ObjectKey(bucket, dep.ZipKey)); ok {
			uploads = append(uploads, amplifyUploadedArtifact{FileName: "archive.zip", Key: dep.ZipKey})
		} else {
			for name, key := range dep.FileKeys {
				object, ok := s3Objects.Get(s3ObjectKey(bucket, key))
				if !ok {
					amplifyWriteError(w, http.StatusBadRequest, "BadRequestException",
						"deployment upload is incomplete; missing "+name)
					return
				}
				data, err := s3ObjectData(object)
				if err != nil {
					amplifyWriteError(w, http.StatusInternalServerError, "InternalFailureException", err.Error())
					return
				}
				sum := md5.Sum(data)
				if expected := dep.FileHashes[name]; expected != "" && fmt.Sprintf("%x", sum) != expected {
					amplifyWriteError(w, http.StatusBadRequest, "BadRequestException",
						"deployment upload checksum does not match fileMap for "+name)
					return
				}
				uploads = append(uploads, amplifyUploadedArtifact{FileName: name, Key: key})
			}
		}
		if len(uploads) == 0 {
			amplifyWriteError(w, http.StatusBadRequest, "BadRequestException",
				"deployment has no uploaded files")
			return
		}
		sort.Slice(uploads, func(i, j int) bool { return uploads[i].FileName < uploads[j].FileName })
		// The uploaded objects now belong to the job's artifacts.
		amplifyDeployments.Delete(dep.JobId)
	} else {
		sourceURLType := req.SourceUrlType
		if sourceURLType == "" {
			sourceURLType = AmplifySourceUrlZip
		}
		if sourceURLType != AmplifySourceUrlZip && sourceURLType != AmplifySourceUrlBucketPrefix {
			amplifyWriteError(w, http.StatusBadRequest, "BadRequestException",
				"sourceUrlType must be ZIP or BUCKET_PREFIX")
			return
		}
		if !strings.HasPrefix(req.SourceUrl, "s3://") && !strings.HasPrefix(req.SourceUrl, "https://") && !strings.HasPrefix(req.SourceUrl, "http://") {
			amplifyWriteError(w, http.StatusBadRequest, "BadRequestException",
				"sourceUrl must start with s3://, https:// or http://")
			return
		}
		summary.JobId = amplifyJobID()
		summary.SourceUrl = req.SourceUrl
		summary.SourceUrlType = sourceURLType
		var resolveErr error
		uploads, resolveErr = amplifyResolveDeploymentSource(r, appID, branch, summary.JobId, req.SourceUrl, sourceURLType)
		if resolveErr != nil {
			amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", resolveErr.Error())
			return
		}
	}
	summary.JobArn = amplifyJobARN(appID, branch, summary.JobId)
	job := AmplifyJob{Summary: summary, Steps: []AmplifyJobStep{{
		StepName: "DEPLOY", StartTime: now, Status: AmplifyJobStatusPending,
	}}}
	urlBase := amplifyURLBase(r)
	amplifyJobs.Put(summary.JobId, amplifyStoredJob{
		Job: job, AppId: appID, BranchName: branch,
		DeploymentPlan: &amplifyPersistedDeploymentPlan{
			URLBase: urlBase,
			Uploads: append([]amplifyUploadedArtifact(nil), uploads...),
		},
	})
	amplifyTrackJobStart(appID, branch, summary.JobId)
	amplifyScheduleDeployment(appID, branch, summary.JobId, urlBase, uploads)
	amplifyWriteJSON(w, http.StatusOK, map[string]AmplifyJobSummary{"jobSummary": summary})
}

func amplifyResolveDeploymentSource(r *http.Request, appID, branch, jobID, source string, sourceType AmplifySourceUrlType) ([]amplifyUploadedArtifact, error) {
	destinationBase := "deployments/" + appID + "/" + branch + "/" + jobID + "/external/"
	if strings.HasPrefix(source, "s3://") {
		location := strings.TrimPrefix(source, "s3://")
		parts := strings.SplitN(location, "/", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return nil, fmt.Errorf("sourceUrl must identify an Amazon S3 object or prefix")
		}
		bucket, key := parts[0], parts[1]
		// deploy-with-sdks has the bucket policy match aws:SourceArn against
		// the percent-encoded branch ARN, so Amplify presents it encoded.
		actor := awsActor{Service: "amplify.amazonaws.com", Source: url.QueryEscape(amplifyBranchARN(appID, branch))}
		if sourceType == AmplifySourceUrlZip {
			destination := destinationBase + "archive.zip"
			if err := amplifyCopyS3Source(r.Context(), actor, bucket, key, destination); err != nil {
				return nil, err
			}
			return []amplifyUploadedArtifact{{FileName: "archive.zip", Key: destination}}, nil
		}
		prefix := strings.TrimSuffix(key, "/") + "/"
		keys, err := awsListObjectKeys(r.Context(), actor, bucket, prefix)
		if err != nil {
			return nil, fmt.Errorf("list sourceUrl %s: %w", source, err)
		}
		var uploads []amplifyUploadedArtifact
		for _, objectKey := range keys {
			name := strings.TrimPrefix(objectKey, prefix)
			if name == "" {
				continue
			}
			destination := destinationBase + "files/" + name
			if err := amplifyCopyS3Source(r.Context(), actor, bucket, objectKey, destination); err != nil {
				return nil, err
			}
			uploads = append(uploads, amplifyUploadedArtifact{FileName: name, Key: destination})
		}
		if len(uploads) == 0 {
			return nil, fmt.Errorf("sourceUrl Amazon S3 prefix contains no objects")
		}
		sort.Slice(uploads, func(i, j int) bool { return uploads[i].FileName < uploads[j].FileName })
		return uploads, nil
	}
	if sourceType != AmplifySourceUrlZip {
		return nil, fmt.Errorf("BUCKET_PREFIX sourceUrlType requires an s3:// sourceUrl")
	}
	request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, source, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid sourceUrl: %w", err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("fetch sourceUrl: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("fetch sourceUrl returned HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, amplifyDeploymentMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read sourceUrl: %w", err)
	}
	if len(data) > amplifyDeploymentMaxBytes {
		return nil, fmt.Errorf("sourceUrl deployment exceeds %d bytes", amplifyDeploymentMaxBytes)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("sourceUrl returned an empty deployment")
	}
	destination := destinationBase + "archive.zip"
	if err := amplifyPutS3Object(destination, response.Header.Get("Content-Type"), data); err != nil {
		return nil, err
	}
	return []amplifyUploadedArtifact{{FileName: "archive.zip", Key: destination}}, nil
}

// amplifyCopyS3Source reads s3://bucket/key through GetObject as actor into
// the job's artifact at destination.
func amplifyCopyS3Source(ctx context.Context, actor awsActor, bucket, key, destination string) error {
	var data bytes.Buffer
	_, header, err := awsGetObjectHeaderTo(ctx, actor, bucket, key, &data)
	if err != nil {
		return fmt.Errorf("read s3://%s/%s: %w", bucket, key, err)
	}
	return amplifyPutS3Object(destination, header.Get("Content-Type"), data.Bytes())
}

func amplifyTagARN(r *http.Request) string {
	arn := r.PathValue("arn")
	return arn
}

func handleAmplifyListTags(w http.ResponseWriter, r *http.Request) {
	arn := amplifyTagARN(r)
	tags, _ := amplifyTagsForARN(arn)
	if tags == nil {
		tags = map[string]string{}
	}
	amplifyWriteJSON(w, http.StatusOK, map[string]any{"tags": tags})
}

func handleAmplifyTagResource(w http.ResponseWriter, r *http.Request) {
	arn := amplifyTagARN(r)
	var req struct {
		Tags map[string]string `json:"tags"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		amplifyWriteError(w, http.StatusBadRequest, "BadRequestException", "could not decode: "+err.Error())
		return
	}
	if !amplifySetTagsForARN(arn, req.Tags, false) {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "resource not found")
		return
	}
	amplifyWriteJSON(w, http.StatusOK, struct{}{})
}

func handleAmplifyUntagResource(w http.ResponseWriter, r *http.Request) {
	arn := amplifyTagARN(r)
	// The AWS CLI repeats ?tagKeys= per key.
	keys := r.URL.Query()["tagKeys"]
	if !amplifyRemoveTagsForARN(arn, keys) {
		amplifyWriteError(w, http.StatusNotFound, "NotFoundException", "resource not found")
		return
	}
	amplifyWriteJSON(w, http.StatusOK, struct{}{})
}

func amplifyTagsForARN(arn string) (map[string]string, bool) {
	for _, s := range amplifyApps.List() {
		if s.App.AppArn == arn {
			return s.App.Tags, true
		}
		for _, br := range s.Branches {
			if br.BranchArn == arn {
				return br.Tags, true
			}
		}
	}
	return nil, false
}

func amplifySetTagsForARN(arn string, tags map[string]string, replace bool) bool {
	for _, s := range amplifyApps.List() {
		if s.App.AppArn == arn {
			if replace || s.App.Tags == nil {
				s.App.Tags = map[string]string{}
			}
			for k, v := range tags {
				s.App.Tags[k] = v
			}
			amplifyApps.Put(s.App.AppId, s)
			return true
		}
		for k, br := range s.Branches {
			if br.BranchArn == arn {
				if replace || br.Tags == nil {
					br.Tags = map[string]string{}
				}
				for tk, tv := range tags {
					br.Tags[tk] = tv
				}
				s.Branches[k] = br
				amplifyApps.Put(s.App.AppId, s)
				return true
			}
		}
	}
	return false
}

func amplifyRemoveTagsForARN(arn string, keys []string) bool {
	for _, s := range amplifyApps.List() {
		if s.App.AppArn == arn {
			for _, k := range keys {
				delete(s.App.Tags, k)
			}
			amplifyApps.Put(s.App.AppId, s)
			return true
		}
		for k, br := range s.Branches {
			if br.BranchArn == arn {
				for _, key := range keys {
					delete(br.Tags, key)
				}
				s.Branches[k] = br
				amplifyApps.Put(s.App.AppId, s)
				return true
			}
		}
	}
	return false
}

// amplifyEnv returns a non-nil map: the model requires environmentVariables on
// an app and a branch, so one with none reads back {}.
func amplifyEnv(vars map[string]string) map[string]string {
	if vars == nil {
		return map[string]string{}
	}
	return vars
}
