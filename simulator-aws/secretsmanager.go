package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
	"github.com/e6qu/sockerless-cloud/sim/secretver"
)

// randIntn returns a uniform integer in [0, n) from crypto/rand.
func randIntn(n int) int {
	if n <= 0 {
		return 0
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	return int(binary.BigEndian.Uint64(b[:])>>1) % n
}

// SMSecret keeps its full version history so ListSecretVersionIds and
// version-selected GetSecretValue round-trip. The newest version carries
// AWSCURRENT and the one before it AWSPREVIOUS. VersionId mirrors the AWSCURRENT
// version for handlers that read it; Versions is the canonical view.
type SMSecret struct {
	ARN              string            `json:"ARN"`
	Name             string            `json:"Name"`
	Region           string            `json:"Region,omitempty"`
	PrimaryRegion    string            `json:"PrimaryRegion,omitempty"`
	Description      string            `json:"Description,omitempty"`
	KmsKeyId         string            `json:"KmsKeyId,omitempty"`
	CreatedDate      float64           `json:"CreatedDate,omitempty"`
	LastChangedDate  float64           `json:"LastChangedDate,omitempty"`
	LastAccessedDate float64           `json:"LastAccessedDate,omitempty"`
	DeletedDate      float64           `json:"DeletedDate,omitempty"`
	VersionId        string            `json:"VersionId"` // mirror of the AWSCURRENT version's ID
	SecretString     string            `json:"SecretString,omitempty"`
	SecretBinary     []byte            `json:"SecretBinary,omitempty"`
	Tags             []SMTag           `json:"Tags,omitempty"`
	Versions         []SMSecretVersion `json:"Versions,omitempty"`
	// ResourcePolicy is the raw policy PutResourcePolicy attached, mirrored into
	// the IAM resource-policy store.
	ResourcePolicy string `json:"ResourcePolicy,omitempty"`
	// RotateSecret with rules turns rotation on and CancelRotateSecret turns it
	// off; DescribeSecret reports the rules.
	RotationEnabled   bool            `json:"RotationEnabled,omitempty"`
	RotationLambdaARN string          `json:"RotationLambdaARN,omitempty"`
	RotationRules     SMRotationRules `json:"RotationRules,omitempty"`
	NextRotationDate  float64         `json:"NextRotationDate,omitempty"`
	LastRotatedDate   float64         `json:"LastRotatedDate,omitempty"`
	// Rotation is the rotation in flight, if any.
	Rotation *SMRotation `json:"Rotation,omitempty"`
	// Replicas is the replication-status list ReplicateSecretToRegions and
	// RemoveRegionsFromReplication manage.
	Replicas []SMReplicationStatus `json:"Replicas,omitempty"`
}

type SMRotationRules struct {
	AutomaticallyAfterDays int64  `json:"AutomaticallyAfterDays,omitempty"`
	Duration               string `json:"Duration,omitempty"`
	ScheduleExpression     string `json:"ScheduleExpression,omitempty"`
}

type SMReplicationStatus struct {
	Region           string  `json:"Region,omitempty"`
	KmsKeyId         string  `json:"KmsKeyId,omitempty"`
	Status           string  `json:"Status,omitempty"`
	StatusMessage    string  `json:"StatusMessage,omitempty"`
	LastAccessedDate float64 `json:"LastAccessedDate,omitempty"`
}

type SMReplicaRegionRequest struct {
	Region   string `json:"Region"`
	KmsKeyId string `json:"KmsKeyId"`
}

type SMSecretVersion struct {
	VersionId    string   `json:"VersionId"`
	CreatedDate  float64  `json:"CreatedDate"`
	SecretString string   `json:"SecretString,omitempty"`
	SecretBinary []byte   `json:"SecretBinary,omitempty"`
	Stages       []string `json:"VersionStages,omitempty"`
}

func (v *SMSecretVersion) VersionID() string           { return v.VersionId }
func (v *SMSecretVersion) VersionLabels() []string     { return v.Stages }
func (v *SMSecretVersion) SetVersionLabels(l []string) { v.Stages = l }
func (v *SMSecretVersion) VersionCreated() time.Time {
	return time.UnixMilli(int64(v.CreatedDate * 1e3))
}

// empty reports a version a rotation staged and its function has not filled.
func (v SMSecretVersion) empty() bool { return v.SecretString == "" && len(v.SecretBinary) == 0 }

// Secrets Manager keeps 100 of the most recent versions, but it keeps all
// secret versions created in the last 24 hours (the PutSecretValue reference).
const (
	smVersionsKept      = 100
	smVersionsKeptFresh = 24 * time.Hour
)

// errSMVersionExists refuses a ClientRequestToken an existing version holds
// with other secret data, answered with smVersionExistsMessage (the
// UpdateSecret reference's sentence).
var errSMVersionExists = errors.New("the version exists with other secret data")

const smVersionExistsMessage = "You can't modify an existing version, you can only create a new version."

// putVersion stores the secret data as the version a ClientRequestToken names,
// which becomes its VersionId, and attaches the staging labels: AWSCURRENT
// when the request names none, and always on the secret's first version. A
// version the token already names is returned unchanged when its data is the
// same, and refused when it differs. Moving AWSCURRENT moves AWSPREVIOUS to
// the version AWSCURRENT left.
func (s *SMSecret) putVersion(token, secretString string, secretBinary []byte, stages []string, now time.Time) (version SMSecretVersion, created bool, err error) {
	if token == "" {
		token = sim.NewUUID()
	}
	if i := secretver.Find(s.Versions, token); i >= 0 {
		existing := s.Versions[i]
		if existing.empty() {
			// A rotation staged the version; the rotation function fills it.
			s.Versions[i].SecretString, s.Versions[i].SecretBinary = secretString, secretBinary
			if len(stages) == 0 {
				stages = []string{"AWSCURRENT"}
			}
			for _, stage := range stages {
				s.attachStage(stage, token)
			}
			s.syncCurrent()
			return s.Versions[i], true, nil
		}
		if existing.SecretString != secretString || !bytes.Equal(existing.SecretBinary, secretBinary) {
			return SMSecretVersion{}, false, errSMVersionExists
		}
		return existing, false, nil
	}
	return s.appendVersion(token, secretString, secretBinary, stages, now), true, nil
}

func (s *SMSecret) appendVersion(token, secretString string, secretBinary []byte, stages []string, now time.Time) SMSecretVersion {
	if len(stages) == 0 {
		stages = []string{"AWSCURRENT"}
	}
	if len(s.Versions) == 0 && !slices.Contains(stages, "AWSCURRENT") {
		stages = append(slices.Clone(stages), "AWSCURRENT")
	}
	s.Versions = append(s.Versions, SMSecretVersion{
		VersionId:    token,
		CreatedDate:  float64(now.UnixMilli()) / 1e3,
		SecretString: secretString,
		SecretBinary: secretBinary,
	})
	for _, stage := range stages {
		s.attachStage(stage, token)
	}
	s.Versions = secretver.Prune(s.Versions, smVersionsKept, smVersionsKeptFresh, now)
	s.syncCurrent()
	return s.Versions[secretver.Find(s.Versions, token)]
}

// attachStage attaches stage to version id; AWSPREVIOUS follows AWSCURRENT's
// previous version.
func (s *SMSecret) attachStage(stage, id string) {
	from := secretver.Attach(s.Versions, stage, id)
	if stage == "AWSCURRENT" && from >= 0 {
		secretver.Attach(s.Versions, "AWSPREVIOUS", s.Versions[from].VersionId)
	}
}

// syncCurrent mirrors the AWSCURRENT version onto the secret.
func (s *SMSecret) syncCurrent() {
	if i := secretver.Holder(s.Versions, "AWSCURRENT"); i >= 0 {
		current := s.Versions[i]
		s.VersionId, s.SecretString, s.SecretBinary = current.VersionId, current.SecretString, current.SecretBinary
	}
}

// addNewVersion stores a new AWSCURRENT version and returns its ID.
func (s *SMSecret) addNewVersion(secretString string, secretBinary []byte) string {
	return s.appendVersion(sim.NewUUID(), secretString, secretBinary, nil, time.Now()).VersionId
}

// versionByIDOrStage selects a version by VersionId or VersionStage;
// GetSecretValue prefers VersionId when both are set.
func (s *SMSecret) versionByIDOrStage(versionID, stage string) (SMSecretVersion, bool) {
	i := secretver.Find(s.Versions, versionID)
	if versionID == "" {
		if stage == "" {
			stage = "AWSCURRENT"
		}
		i = secretver.Holder(s.Versions, stage)
	}
	if i < 0 {
		return SMSecretVersion{}, false
	}
	return s.Versions[i], true
}

// SMTag is the Secrets Manager tag shape (Key/Value).
type SMTag struct {
	Key   string `json:"Key"`
	Value string `json:"Value"`
}

var smSecrets sim.Store[SMSecret]

// smDeletions holds the end of each scheduled deletion's recovery window, when
// Secrets Manager deletes the secret and all of its versions (DeleteSecret in
// secrets-manager.smithy.json.gz).
var smDeletions *deadline.Queue

const (
	smDefaultRecoveryWindowInDays = 30
	smMinRecoveryWindowInDays     = 7
	smMaxRecoveryWindowInDays     = 30
)

func smSettleDeletion(name string, _ time.Time) {
	if secret, ok := smSecrets.Get(name); ok && secret.DeletedDate != 0 {
		smPurgeSecret(name)
	}
}

func smPurgeSecret(name string) {
	if secret, ok := smSecrets.Get(name); ok {
		iamDeleteResourcePolicy(secret.ARN)
	}
	smSecrets.Delete(name)
	smDeletions.Cancel(name)
	smRotations.Cancel(name)
}

func smArnForRegion(name, region string) string {
	// Secrets Manager appends a random 6-character suffix to the secret name in its
	// ARN; the simulator derives the suffix deterministically.
	return fmt.Sprintf("arn:aws:secretsmanager:%s:%s:secret:%s-%s",
		region, awsAccountID(), name, sim.NewUUID()[:6])
}

func registerSecretsManager(r *AWSRouter, srv *sim.Server) {
	smSecrets = sim.MakeStore[SMSecret](srv.DB(), "sm_secrets")
	smRecoverReplicas()
	smDeletions = deadline.New(sim.MakeStore[deadline.Entry](srv.DB(), "sm_secret_deletions"), smSettleDeletion)
	// An earlier build kept no recovery window; such a secret keeps the
	// default window from its DeletedDate.
	err := sim.Migrate(srv.DB(), "sm_secrets/deletion-deadlines", func() error {
		for _, row := range smSecrets.ListPrefix("") {
			if row.Item.DeletedDate != 0 {
				smDeletions.Schedule(row.ID, time.Unix(int64(row.Item.DeletedDate), 0).AddDate(0, 0, smDefaultRecoveryWindowInDays))
			}
		}
		return nil
	})
	if err != nil {
		log.Fatalf("secrets manager: %v", err)
	}
	smDeletions.Start()
	registerSecretsManagerRotations(srv)

	r.Register("secretsmanager.CreateSecret", handleSMCreateSecret)
	r.Register("secretsmanager.GetSecretValue", handleSMGetSecretValue)
	r.Register("secretsmanager.DescribeSecret", handleSMDescribeSecret)
	r.Register("secretsmanager.UpdateSecret", handleSMUpdateSecret)
	r.Register("secretsmanager.PutSecretValue", handleSMPutSecretValue)
	r.Register("secretsmanager.DeleteSecret", handleSMDeleteSecret)
	r.Register("secretsmanager.ListSecrets", handleSMListSecrets)
	r.Register("secretsmanager.ListSecretVersionIds", handleSMListSecretVersionIds)
	r.Register("secretsmanager.TagResource", handleSMTagResource)
	r.Register("secretsmanager.UntagResource", handleSMUntagResource)
	r.Register("secretsmanager.GetResourcePolicy", handleSMGetResourcePolicy)
	r.Register("secretsmanager.GetRandomPassword", handleSMGetRandomPassword)
	r.Register("secretsmanager.PutResourcePolicy", handleSMPutResourcePolicy)
	r.Register("secretsmanager.DeleteResourcePolicy", handleSMDeleteResourcePolicy)
	r.Register("secretsmanager.ValidateResourcePolicy", handleSMValidateResourcePolicy)
	r.Register("secretsmanager.RestoreSecret", handleSMRestoreSecret)
	r.Register("secretsmanager.RotateSecret", handleSMRotateSecret)
	r.Register("secretsmanager.CancelRotateSecret", handleSMCancelRotateSecret)
	r.Register("secretsmanager.BatchGetSecretValue", handleSMBatchGetSecretValue)
	r.Register("secretsmanager.UpdateSecretVersionStage", handleSMUpdateSecretVersionStage)
	r.Register("secretsmanager.ReplicateSecretToRegions", handleSMReplicateSecretToRegions)
	r.Register("secretsmanager.RemoveRegionsFromReplication", handleSMRemoveRegionsFromReplication)
	r.Register("secretsmanager.StopReplicationToReplica", handleSMStopReplicationToReplica)
}

func smReplicaARN(primaryARN, region string) string {
	parts := strings.Split(primaryARN, ":")
	if len(parts) > 3 {
		parts[3] = region
	}
	return strings.Join(parts, ":")
}

func smCloneSecret(secret SMSecret) SMSecret {
	encoded, err := json.Marshal(secret)
	if err != nil {
		return secret
	}
	var clone SMSecret
	if err := json.Unmarshal(encoded, &clone); err != nil {
		return secret
	}
	return clone
}

func smSyncReplica(primary SMSecret, status SMReplicationStatus) {
	replica := smCloneSecret(primary)
	replica.Region = status.Region
	replica.PrimaryRegion = smSecretRegion(primary)
	replica.ARN = smReplicaARN(primary.ARN, status.Region)
	replica.KmsKeyId = status.KmsKeyId
	replica.Replicas = nil
	replica.LastAccessedDate = 0
	key := smStoreKey(status.Region, primary.Name)
	if existing, ok := smSecrets.Get(key); ok && existing.PrimaryRegion == replica.PrimaryRegion {
		replica.LastAccessedDate = existing.LastAccessedDate
	}
	smSecrets.Put(key, replica)
	if replica.ResourcePolicy != "" {
		iamPutResourcePolicy(replica.ARN, replica.ResourcePolicy)
	}
}

func smRecoverReplicas() {
	for _, primary := range smSecrets.List() {
		if primary.PrimaryRegion != "" {
			continue
		}
		changed := false
		for i := range primary.Replicas {
			smSyncReplica(primary, primary.Replicas[i])
			if primary.Replicas[i].Status != "InSync" || primary.Replicas[i].StatusMessage != "" {
				primary.Replicas[i].Status = "InSync"
				primary.Replicas[i].StatusMessage = ""
				changed = true
			}
		}
		if changed {
			smSecrets.Put(smStoreKey(smSecretRegion(primary), primary.Name), primary)
		}
	}
}

func smUpdate(key string, update func(*SMSecret)) {
	smSecrets.Update(key, update)
	secret, ok := smSecrets.Get(key)
	if !ok || secret.PrimaryRegion != "" {
		return
	}
	for _, replica := range secret.Replicas {
		if replica.Status == "InSync" {
			smSyncReplica(secret, replica)
		}
	}
}

// handleSMGetResourcePolicy returns the secret's {ARN, Name, ResourcePolicy}.
func handleSMGetResourcePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId string `json:"SecretId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	secret, ok := resolveSMSecretForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret: %s", req.SecretId)
		return
	}
	// Secrets Manager omits ResourcePolicy when no policy is attached; an empty
	// string makes terraform-provider-aws fail parsing it as JSON.
	resp := map[string]any{
		"ARN":  secret.ARN,
		"Name": secret.Name,
	}
	if secret.ResourcePolicy != "" {
		resp["ResourcePolicy"] = secret.ResourcePolicy
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

// resolveSMSecret returns the stored secret a name or ARN names.
func smRequestRegion(r *http.Request) string {
	if region := iamRequestedRegion(r); region != "" {
		return region
	}
	return awsRegion()
}

func smStoreKey(region, name string) string {
	if region == awsRegion() {
		return name
	}
	return region + "\x00" + name
}

func smSecretRegion(secret SMSecret) string {
	if secret.Region != "" {
		return secret.Region
	}
	parts := strings.Split(secret.ARN, ":")
	if len(parts) > 3 && parts[3] != "" {
		return parts[3]
	}
	return awsRegion()
}

func resolveSMSecret(idOrArn string) (SMSecret, bool) {
	return resolveSMSecretInRegion(awsRegion(), idOrArn)
}

func resolveSMSecretForRequest(r *http.Request, idOrArn string) (SMSecret, bool) {
	return resolveSMSecretInRegion(smRequestRegion(r), idOrArn)
}

func resolveSMSecretInRegion(region, idOrArn string) (SMSecret, bool) {
	if secret, ok := smSecrets.Get(smStoreKey(region, idOrArn)); ok {
		return secret, true
	}
	return smSecretsByRegionalARN.Lookup(smSecrets, region+" "+idOrArn, func(s SMSecret) []string {
		return []string{smSecretRegion(s) + " " + s.ARN}
	})
}

// smSecretsByRegionalARN answers a secret by its Region and ARN; a replica
// shares its primary's ARN in another Region.
var smSecretsByRegionalARN sim.GenerationIndex[SMSecret]

func handleSMCreateSecret(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name                        string                   `json:"Name"`
		Description                 string                   `json:"Description"`
		KmsKeyId                    string                   `json:"KmsKeyId"`
		SecretString                string                   `json:"SecretString"`
		SecretBinary                []byte                   `json:"SecretBinary"`
		Tags                        []SMTag                  `json:"Tags"`
		AddReplicaRegions           []SMReplicaRegionRequest `json:"AddReplicaRegions"`
		ForceOverwriteReplicaSecret bool                     `json:"ForceOverwriteReplicaSecret"`
		ClientRequestToken          string                   `json:"ClientRequestToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Name == "" {
		AWSError(w, "InvalidRequestException", "Name is required", http.StatusBadRequest)
		return
	}
	region := smRequestRegion(r)
	storeKey := smStoreKey(region, req.Name)
	if existing, exists := smSecrets.Get(storeKey); exists {
		// A retry whose token names a version holding the same data is ignored.
		if i := secretver.Find(existing.Versions, req.ClientRequestToken); req.ClientRequestToken != "" && i >= 0 {
			version := existing.Versions[i]
			if version.SecretString == req.SecretString && bytes.Equal(version.SecretBinary, req.SecretBinary) {
				sim.WriteJSON(w, http.StatusOK, map[string]any{
					"ARN": existing.ARN, "Name": existing.Name, "VersionId": version.VersionId,
				})
				return
			}
			AWSError(w, "ResourceExistsException", smVersionExistsMessage, http.StatusBadRequest)
			return
		}
		AWSErrorf(w, "ResourceExistsException", http.StatusBadRequest,
			"The operation failed because the secret %s already exists.", req.Name)
		return
	}
	seenReplicaRegions := map[string]bool{}
	for _, replica := range req.AddReplicaRegions {
		if replica.Region == "" || replica.Region == region {
			AWSError(w, "InvalidParameterException",
				"A replica Region must be different from the primary Region.",
				http.StatusBadRequest)
			return
		}
		if seenReplicaRegions[replica.Region] {
			AWSErrorf(w, "InvalidParameterException", http.StatusBadRequest,
				"Replica Region %s was specified more than once.", replica.Region)
			return
		}
		seenReplicaRegions[replica.Region] = true
		if _, exists := smSecrets.Get(smStoreKey(replica.Region, req.Name)); exists &&
			!req.ForceOverwriteReplicaSecret {
			AWSErrorf(w, "ResourceExistsException", http.StatusBadRequest,
				"The secret %s already exists in Region %s.", req.Name, replica.Region)
			return
		}
	}

	now := float64(time.Now().Unix())
	secret := SMSecret{
		ARN:             smArnForRegion(req.Name, region),
		Name:            req.Name,
		Region:          region,
		Description:     req.Description,
		KmsKeyId:        req.KmsKeyId,
		CreatedDate:     now,
		LastChangedDate: now,
		Tags:            req.Tags,
	}
	for _, replica := range req.AddReplicaRegions {
		secret.Replicas = append(secret.Replicas, SMReplicationStatus{
			Region:           replica.Region,
			KmsKeyId:         replica.KmsKeyId,
			Status:           "InProgress",
			LastAccessedDate: now,
		})
	}
	// Only a secret created with a value has a first version.
	if req.SecretString != "" || len(req.SecretBinary) > 0 {
		if _, _, err := secret.putVersion(req.ClientRequestToken, req.SecretString, req.SecretBinary, nil, time.Now()); err != nil {
			AWSError(w, "ResourceExistsException", smVersionExistsMessage, http.StatusBadRequest)
			return
		}
	}
	smSecrets.Put(storeKey, secret)
	for index := range secret.Replicas {
		replica := secret.Replicas[index]
		if existing, exists := smSecrets.Get(smStoreKey(replica.Region, secret.Name)); exists {
			iamDeleteResourcePolicy(existing.ARN)
		}
		smSyncReplica(secret, replica)
		secret.Replicas[index].Status = "InSync"
		secret.Replicas[index].StatusMessage = ""
	}
	smSecrets.Put(storeKey, secret)

	resp := map[string]any{"ARN": secret.ARN, "Name": secret.Name}
	if secret.VersionId != "" {
		resp["VersionId"] = secret.VersionId
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

func handleSMGetSecretValue(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId     string `json:"SecretId"`
		VersionId    string `json:"VersionId"`
		VersionStage string `json:"VersionStage"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	secret, ok := resolveSMSecretForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret.")
		return
	}
	if secret.DeletedDate != 0 {
		// Secrets Manager refuses to read a secret scheduled for deletion until it is
		// restored (InvalidRequestException).
		AWSErrorf(w, "InvalidRequestException", http.StatusBadRequest,
			"You can't perform this operation on the secret because it was marked for deletion.")
		return
	}
	version, found := secret.versionByIDOrStage(req.VersionId, req.VersionStage)
	if !found || version.empty() {
		// Secrets Manager answers a miss with this code and message.
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret value for VersionId: %s VersionStage: %s",
			req.VersionId, req.VersionStage)
		return
	}
	resp := map[string]any{
		"ARN":           secret.ARN,
		"Name":          secret.Name,
		"VersionId":     version.VersionId,
		"CreatedDate":   version.CreatedDate,
		"VersionStages": version.Stages,
	}
	if version.SecretString != "" {
		resp["SecretString"] = version.SecretString
	}
	if len(version.SecretBinary) > 0 {
		resp["SecretBinary"] = base64.StdEncoding.EncodeToString(version.SecretBinary)
	}

	// Secrets Manager records LastAccessedDate on read.
	smSecrets.Update(smStoreKey(smSecretRegion(secret), secret.Name), func(s *SMSecret) {
		s.LastAccessedDate = float64(time.Now().Unix())
	})

	sim.WriteJSON(w, http.StatusOK, resp)
}

func handleSMDescribeSecret(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId string `json:"SecretId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	secret, ok := resolveSMSecretForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret.")
		return
	}
	versionStages := make(map[string][]string, len(secret.Versions))
	for _, v := range secret.Versions {
		if len(v.Stages) > 0 {
			versionStages[v.VersionId] = append([]string(nil), v.Stages...)
		}
	}
	resp := map[string]any{
		"ARN":                secret.ARN,
		"Name":               secret.Name,
		"Description":        secret.Description,
		"KmsKeyId":           secret.KmsKeyId,
		"CreatedDate":        secret.CreatedDate,
		"LastChangedDate":    secret.LastChangedDate,
		"LastAccessedDate":   secret.LastAccessedDate,
		"VersionIdsToStages": versionStages,
		"Tags":               secret.Tags,
		"RotationEnabled":    secret.RotationEnabled,
	}
	if secret.DeletedDate != 0 {
		resp["DeletedDate"] = secret.DeletedDate
	}
	if secret.RotationLambdaARN != "" {
		resp["RotationLambdaARN"] = secret.RotationLambdaARN
	}
	if secret.NextRotationDate != 0 {
		resp["NextRotationDate"] = secret.NextRotationDate
	}
	if secret.LastRotatedDate != 0 {
		resp["LastRotatedDate"] = secret.LastRotatedDate
	}
	if secret.RotationRules != (SMRotationRules{}) {
		resp["RotationRules"] = smRotationRulesToJSON(secret.RotationRules)
	}
	if len(secret.Replicas) > 0 {
		resp["ReplicationStatus"] = smReplicationStatusToJSON(secret.Replicas)
	}
	if secret.PrimaryRegion != "" {
		resp["PrimaryRegion"] = secret.PrimaryRegion
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

// smRotationRulesToJSON renders RotationRules to the spec's member shape.
func smRotationRulesToJSON(rr SMRotationRules) map[string]any {
	m := map[string]any{}
	if rr.AutomaticallyAfterDays != 0 {
		m["AutomaticallyAfterDays"] = rr.AutomaticallyAfterDays
	}
	if rr.Duration != "" {
		m["Duration"] = rr.Duration
	}
	if rr.ScheduleExpression != "" {
		m["ScheduleExpression"] = rr.ScheduleExpression
	}
	return m
}

// smReplicationStatusToJSON renders the replication-status list to the
// spec's ReplicationStatusType member shape.
func smReplicationStatusToJSON(reps []SMReplicationStatus) []map[string]any {
	out := make([]map[string]any, 0, len(reps))
	for _, rep := range reps {
		entry := map[string]any{
			"Region": rep.Region,
			"Status": rep.Status,
		}
		if rep.KmsKeyId != "" {
			entry["KmsKeyId"] = rep.KmsKeyId
		}
		if rep.StatusMessage != "" {
			entry["StatusMessage"] = rep.StatusMessage
		}
		if rep.LastAccessedDate != 0 {
			entry["LastAccessedDate"] = rep.LastAccessedDate
		}
		out = append(out, entry)
	}
	return out
}

func handleSMUpdateSecret(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId           string `json:"SecretId"`
		Description        string `json:"Description"`
		KmsKeyId           string `json:"KmsKeyId"`
		SecretString       string `json:"SecretString"`
		SecretBinary       []byte `json:"SecretBinary"`
		ClientRequestToken string `json:"ClientRequestToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	name, ok := resolveSecretKeyForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret.")
		return
	}
	newValue := req.SecretString != "" || len(req.SecretBinary) > 0
	now := float64(time.Now().Unix())
	var refused bool
	smUpdate(name, func(s *SMSecret) {
		// UpdateSecret refuses a token an existing version holds, whatever its data.
		if newValue && req.ClientRequestToken != "" && secretver.Find(s.Versions, req.ClientRequestToken) >= 0 {
			refused = true
			return
		}
		if req.Description != "" {
			s.Description = req.Description
		}
		if req.KmsKeyId != "" {
			s.KmsKeyId = req.KmsKeyId
		}
		if newValue {
			// The token names no version, so putVersion creates one.
			if _, _, err := s.putVersion(req.ClientRequestToken, req.SecretString, req.SecretBinary, nil, time.Now()); err != nil {
				refused = true
				return
			}
		}
		s.LastChangedDate = now
	})
	if refused {
		AWSError(w, "ResourceExistsException", smVersionExistsMessage, http.StatusBadRequest)
		return
	}
	updated, _ := smSecrets.Get(name)
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"ARN":       updated.ARN,
		"Name":      updated.Name,
		"VersionId": updated.VersionId,
	})
}

func handleSMPutSecretValue(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId           string   `json:"SecretId"`
		SecretString       string   `json:"SecretString"`
		SecretBinary       []byte   `json:"SecretBinary"`
		ClientRequestToken string   `json:"ClientRequestToken"`
		VersionStages      []string `json:"VersionStages"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	name, ok := resolveSecretKeyForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret.")
		return
	}
	var version SMSecretVersion
	var err error
	smUpdate(name, func(s *SMSecret) {
		now := time.Now()
		var created bool
		version, created, err = s.putVersion(req.ClientRequestToken, req.SecretString, req.SecretBinary, req.VersionStages, now)
		if created {
			s.LastChangedDate = float64(now.Unix())
		}
	})
	if err != nil {
		AWSError(w, "ResourceExistsException", smVersionExistsMessage, http.StatusBadRequest)
		return
	}
	updated, _ := smSecrets.Get(name)
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"ARN":           updated.ARN,
		"Name":          updated.Name,
		"VersionId":     version.VersionId,
		"VersionStages": version.Stages,
	})
}

func handleSMDeleteSecret(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId                   string `json:"SecretId"`
		RecoveryWindowInDays       int64  `json:"RecoveryWindowInDays"`
		ForceDeleteWithoutRecovery bool   `json:"ForceDeleteWithoutRecovery"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.ForceDeleteWithoutRecovery && req.RecoveryWindowInDays != 0 {
		AWSError(w, "InvalidParameterException",
			"You can't use ForceDeleteWithoutRecovery in conjunction with RecoveryWindowInDays.", http.StatusBadRequest)
		return
	}
	if req.RecoveryWindowInDays != 0 &&
		(req.RecoveryWindowInDays < smMinRecoveryWindowInDays || req.RecoveryWindowInDays > smMaxRecoveryWindowInDays) {
		AWSErrorf(w, "InvalidParameterException", http.StatusBadRequest,
			"The RecoveryWindowInDays value must be between %d and %d (inclusive).", smMinRecoveryWindowInDays, smMaxRecoveryWindowInDays)
		return
	}
	name, ok := resolveSecretKeyForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret.")
		return
	}
	secret, _ := smSecrets.Get(name)
	if secret.PrimaryRegion != "" {
		AWSError(w, "InvalidRequestException",
			"You can't delete a replica secret. Stop replication to this Region first.",
			http.StatusBadRequest)
		return
	}
	if len(secret.Replicas) > 0 {
		AWSError(w, "InvalidRequestException",
			"You can't delete a primary secret that is replicated to other Regions.",
			http.StatusBadRequest)
		return
	}
	now := time.Now()
	if req.ForceDeleteWithoutRecovery {
		smPurgeSecret(name)
		sim.WriteJSON(w, http.StatusOK, map[string]any{
			"ARN":          secret.ARN,
			"Name":         secret.Name,
			"DeletionDate": float64(now.Unix()),
		})
		return
	}
	// A scheduled delete keeps the secret, marked with DeletedDate, until
	// RestoreSecret clears it or the recovery window ends and smSettleDeletion
	// deletes it; GetSecretValue refuses it meanwhile.
	window := req.RecoveryWindowInDays
	if window == 0 {
		window = smDefaultRecoveryWindowInDays
	}
	deletionDate := now.Add(time.Duration(window) * 24 * time.Hour).Truncate(time.Second)
	smUpdate(name, func(s *SMSecret) {
		s.DeletedDate = float64(now.Unix())
	})
	smDeletions.Schedule(name, deletionDate)
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"ARN":          secret.ARN,
		"Name":         secret.Name,
		"DeletionDate": float64(deletionDate.Unix()),
	})
}

// smFilter is one ListSecrets Filter (Key + Values). Documented keys:
// tag-key, tag-value, name, description, primary-region, all.
type smFilter struct {
	Key    string   `json:"Key"`
	Values []string `json:"Values"`
}

// smSecretMatchesFilters reports whether a secret satisfies every filter
// (AND across filters; OR within a filter's Values).
func smSecretMatchesFilters(s SMSecret, filters []smFilter) bool {
	for _, f := range filters {
		if !smSecretMatchesFilter(s, f) {
			return false
		}
	}
	return true
}

func smSecretMatchesFilter(s SMSecret, f smFilter) bool {
	if len(f.Values) == 0 {
		return true // no values → no constraint
	}
	anyValue := func(test func(v string) bool) bool {
		for _, v := range f.Values {
			if test(v) {
				return true
			}
		}
		return false
	}
	switch f.Key {
	case "tag-key":
		return anyValue(func(v string) bool {
			for _, t := range s.Tags {
				if t.Key == v {
					return true
				}
			}
			return false
		})
	case "tag-value":
		return anyValue(func(v string) bool {
			for _, t := range s.Tags {
				if t.Value == v {
					return true
				}
			}
			return false
		})
	case "name":
		return anyValue(func(v string) bool { return strings.HasPrefix(s.Name, v) })
	case "description":
		return anyValue(func(v string) bool { return strings.Contains(s.Description, v) })
	case "all":
		return anyValue(func(v string) bool {
			if strings.Contains(s.Name, v) || strings.Contains(s.Description, v) {
				return true
			}
			for _, t := range s.Tags {
				if strings.Contains(t.Key, v) || strings.Contains(t.Value, v) {
					return true
				}
			}
			return false
		})
	case "primary-region":
		return anyValue(func(v string) bool {
			primaryRegion := s.PrimaryRegion
			if primaryRegion == "" {
				primaryRegion = smSecretRegion(s)
			}
			return primaryRegion == v
		})
	}
	return true // an unknown key excludes nothing
}

func handleSMListSecrets(w http.ResponseWriter, r *http.Request) {
	var req struct {
		NextToken  string     `json:"NextToken"`
		MaxResults int        `json:"MaxResults"`
		Filters    []smFilter `json:"Filters"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterException", "Invalid request body", http.StatusBadRequest)
		return
	}
	region := smRequestRegion(r)
	allSecrets := smSecrets.List()
	all := make([]SMSecret, 0, len(allSecrets))
	for _, secret := range allSecrets {
		if smSecretRegion(secret) == region {
			all = append(all, secret)
		}
	}
	if all == nil {
		all = []SMSecret{}
	}
	// Filters AND across keys and OR within a key's Values, as Secrets Manager
	// applies them; a tag-key filter matching nothing returns [].
	if len(req.Filters) > 0 {
		filtered := make([]SMSecret, 0, len(all))
		for _, s := range all {
			if smSecretMatchesFilters(s, req.Filters) {
				filtered = append(filtered, s)
			}
		}
		all = filtered
	}
	page, next, pageOK := awsKeyPage(w, smBadToken, all, func(it SMSecret) string { return it.Name }, req.NextToken, req.MaxResults, 100)
	if !pageOK {
		return
	}
	out := make([]map[string]any, 0, len(page))
	for _, s := range page {
		item := map[string]any{
			"ARN":              s.ARN,
			"Name":             s.Name,
			"Description":      s.Description,
			"KmsKeyId":         s.KmsKeyId,
			"CreatedDate":      s.CreatedDate,
			"LastChangedDate":  s.LastChangedDate,
			"LastAccessedDate": s.LastAccessedDate,
			"Tags":             s.Tags,
		}
		if s.PrimaryRegion != "" {
			item["PrimaryRegion"] = s.PrimaryRegion
		}
		out = append(out, item)
	}
	resp := map[string]any{"SecretList": out}
	if next != "" {
		resp["NextToken"] = next
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

func handleSMTagResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId string  `json:"SecretId"`
		Tags     []SMTag `json:"Tags"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	name, ok := resolveSecretKeyForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret.")
		return
	}
	smUpdate(name, func(s *SMSecret) {
		// Secrets Manager overwrites a tag by Key.
		merged := make(map[string]string)
		for _, t := range s.Tags {
			merged[t.Key] = t.Value
		}
		for _, t := range req.Tags {
			merged[t.Key] = t.Value
		}
		s.Tags = nil
		for k, v := range merged {
			s.Tags = append(s.Tags, SMTag{Key: k, Value: v})
		}
	})
	// TagResource answers 200 with an empty body. Set the awsJson1_1 Content-Type,
	// which net/http would otherwise default to text/plain.
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(http.StatusOK)
}

func handleSMUntagResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId string   `json:"SecretId"`
		TagKeys  []string `json:"TagKeys"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	name, ok := resolveSecretKeyForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret.")
		return
	}
	keep := make(map[string]bool)
	for _, t := range req.TagKeys {
		keep[t] = true
	}
	smUpdate(name, func(s *SMSecret) {
		var filtered []SMTag
		for _, t := range s.Tags {
			if !keep[t.Key] {
				filtered = append(filtered, t)
			}
		}
		s.Tags = filtered
	})
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(http.StatusOK)
}

// resolveSecretKeyForRequest accepts either a secret name or full ARN and
// returns the region-scoped durable store key selected by the request's SigV4
// credential scope.
func resolveSecretKeyForRequest(r *http.Request, idOrArn string) (string, bool) {
	secret, ok := resolveSMSecretForRequest(r, idOrArn)
	if !ok {
		return "", false
	}
	return smStoreKey(smSecretRegion(secret), secret.Name), true
}

// handleSMListSecretVersionIds returns the secret's version history;
// IncludeDeprecated adds the versions with no stage. The simulator returns every
// version in one page.
func handleSMListSecretVersionIds(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId          string `json:"SecretId"`
		MaxResults        int32  `json:"MaxResults"`
		NextToken         string `json:"NextToken"`
		IncludeDeprecated bool   `json:"IncludeDeprecated"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	secret, ok := resolveSMSecretForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret: %s", req.SecretId)
		return
	}
	out := make([]map[string]any, 0, len(secret.Versions))
	for _, v := range secret.Versions {
		// A version with no stage is deprecated; Secrets Manager excludes it unless IncludeDeprecated is set.
		if !req.IncludeDeprecated && len(v.Stages) == 0 {
			continue
		}
		entry := map[string]any{
			"VersionId":   v.VersionId,
			"CreatedDate": v.CreatedDate,
		}
		if len(v.Stages) > 0 {
			entry["VersionStages"] = v.Stages
		}
		// Secrets Manager also reports LastAccessedDate per version; the simulator
		// tracks it per secret, so omit it.
		out = append(out, entry)
	}
	resp := map[string]any{
		"ARN":      secret.ARN,
		"Name":     secret.Name,
		"Versions": out,
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

// handleSMGetRandomPassword generates a password to the request's constraints,
// reading and writing no store.
func handleSMGetRandomPassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PasswordLength          int64  `json:"PasswordLength"`
		ExcludeCharacters       string `json:"ExcludeCharacters"`
		ExcludeNumbers          bool   `json:"ExcludeNumbers"`
		ExcludePunctuation      bool   `json:"ExcludePunctuation"`
		ExcludeUppercase        bool   `json:"ExcludeUppercase"`
		ExcludeLowercase        bool   `json:"ExcludeLowercase"`
		IncludeSpace            bool   `json:"IncludeSpace"`
		RequireEachIncludedType bool   `json:"RequireEachIncludedType"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.PasswordLength == 0 {
		req.PasswordLength = 32 // Secrets Manager's default
	}
	if req.PasswordLength < 4 || req.PasswordLength > 4096 {
		AWSError(w, "InvalidParameterException",
			"PasswordLength must be between 4 and 4096", http.StatusBadRequest)
		return
	}
	pw := generateRandomPassword(int(req.PasswordLength), req.ExcludeCharacters,
		!req.ExcludeNumbers, !req.ExcludePunctuation,
		!req.ExcludeUppercase, !req.ExcludeLowercase,
		req.IncludeSpace, req.RequireEachIncludedType)
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"RandomPassword": pw,
	})
}

// handleSMPutResourcePolicy attaches a resource-based policy and mirrors it into
// the IAM resource-policy store for the enforcement gate.
func handleSMPutResourcePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId          string `json:"SecretId"`
		ResourcePolicy    string `json:"ResourcePolicy"`
		BlockPublicPolicy bool   `json:"BlockPublicPolicy"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	name, ok := resolveSecretKeyForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret.")
		return
	}
	if req.ResourcePolicy == "" {
		AWSError(w, "InvalidParameterException",
			"ResourcePolicy must not be empty", http.StatusBadRequest)
		return
	}
	secret, _ := smSecrets.Get(name)
	smUpdate(name, func(s *SMSecret) {
		s.ResourcePolicy = req.ResourcePolicy
	})
	iamPutResourcePolicy(secret.ARN, req.ResourcePolicy)
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"ARN":  secret.ARN,
		"Name": secret.Name,
	})
}

func handleSMDeleteResourcePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId string `json:"SecretId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	name, ok := resolveSecretKeyForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret.")
		return
	}
	secret, _ := smSecrets.Get(name)
	smUpdate(name, func(s *SMSecret) {
		s.ResourcePolicy = ""
	})
	iamDeleteResourcePolicy(secret.ARN)
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"ARN":  secret.ARN,
		"Name": secret.Name,
	})
}

// handleSMValidateResourcePolicy reports PolicyValidationPassed and
// ValidationErrors. The simulator checks only that the document parses as JSON;
// a malformed one fails with a SYNTAX entry.
func handleSMValidateResourcePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId       string `json:"SecretId"`
		ResourcePolicy string `json:"ResourcePolicy"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.ResourcePolicy == "" {
		AWSError(w, "InvalidParameterException",
			"ResourcePolicy must not be empty", http.StatusBadRequest)
		return
	}
	var probe any
	passed := json.Unmarshal([]byte(req.ResourcePolicy), &probe) == nil
	validationErrors := []map[string]any{}
	if !passed {
		validationErrors = append(validationErrors, map[string]any{
			"CheckName":    "SYNTAX",
			"ErrorMessage": "The resource policy is not valid JSON.",
		})
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"PolicyValidationPassed": passed,
		"ValidationErrors":       validationErrors,
	})
}

// handleSMRestoreSecret clears DeletedDate, cancelling a scheduled deletion. It
// answers 200 whether or not a deletion was scheduled.
func handleSMRestoreSecret(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId string `json:"SecretId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	name, ok := resolveSecretKeyForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret.")
		return
	}
	secret, _ := smSecrets.Get(name)
	smUpdate(name, func(s *SMSecret) {
		s.DeletedDate = 0
	})
	smDeletions.Cancel(name)
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"ARN":  secret.ARN,
		"Name": secret.Name,
	})
}

// handleSMRotateSecret stores the rotation configuration and starts a
// rotation: every step with RotateImmediately (the default), and only
// testSecret, whose staged version it then removes, without it. It answers
// once Secrets Manager has invoked the first step, so a function whose policy
// does not admit the service fails the request; the other steps run behind it.
func handleSMRotateSecret(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId           string          `json:"SecretId"`
		ClientRequestToken string          `json:"ClientRequestToken"`
		RotationLambdaARN  string          `json:"RotationLambdaARN"`
		RotationRules      SMRotationRules `json:"RotationRules"`
		RotateImmediately  *bool           `json:"RotateImmediately"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	name, ok := resolveSecretKeyForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret.")
		return
	}
	secret, _ := smSecrets.Get(name)
	if secret.DeletedDate != 0 {
		AWSErrorf(w, "InvalidRequestException", http.StatusBadRequest,
			"You can't perform this operation on the secret because it was marked for deletion.")
		return
	}
	if _, refusal := smParseRotationRules(req.RotationRules); refusal != "" {
		AWSError(w, "InvalidParameterException", refusal, http.StatusBadRequest)
		return
	}
	functionARN := req.RotationLambdaARN
	if functionARN == "" {
		functionARN = secret.RotationLambdaARN
	}
	if functionARN == "" {
		AWSError(w, "InvalidRequestException", "No Lambda rotation function ARN is associated with this secret.", http.StatusBadRequest)
		return
	}
	token := req.ClientRequestToken
	if token == "" {
		token = sim.NewUUID()
	}
	// A retried request finds its own rotation in flight.
	if secret.Rotation != nil && secret.Rotation.Token == token {
		sim.WriteJSON(w, http.StatusOK, map[string]any{"ARN": secret.ARN, "Name": secret.Name, "VersionId": token})
		return
	}
	steps := smRotationSteps
	rotateNow := req.RotateImmediately == nil || *req.RotateImmediately
	if !rotateNow {
		steps = []string{"testSecret"}
	}
	secret, refusal := smBeginRotation(name, token, functionARN, steps)
	if refusal != "" {
		AWSError(w, "InvalidRequestException", refusal, http.StatusBadRequest)
		return
	}
	err := smInvokeRotationStep(r.Context(), secret, *secret.Rotation, steps[0])
	if errors.Is(err, errSMRotationInvoke) {
		smUpdate(name, func(s *SMSecret) {
			s.Rotation = nil
			if i := secretver.Find(s.Versions, token); i >= 0 {
				s.Versions = slices.Delete(s.Versions, i, i+1)
			}
		})
		AWSError(w, "AccessDeniedException", "Secrets Manager cannot invoke the specified Lambda function. Ensure that the function policy grants access to the principal "+smServicePrincipal+".", http.StatusBadRequest)
		return
	}
	smRecordRotationEvent(secret, steps, "Started")
	smUpdate(name, func(s *SMSecret) {
		s.RotationEnabled = true
		s.RotationLambdaARN = functionARN
		if req.RotationRules != (SMRotationRules{}) {
			s.RotationRules = req.RotationRules
		}
		if err == nil && s.Rotation != nil && s.Rotation.Token == token {
			s.Rotation.Done = 1
		}
	})
	if err != nil || len(steps) == 1 {
		smFinishRotation(name, err)
	} else {
		bg.Go(func() { smRunRotation(name) })
	}
	resp := map[string]any{"ARN": secret.ARN, "Name": secret.Name}
	if rotateNow {
		resp["VersionId"] = token
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

// handleSMCancelRotateSecret turns off scheduled rotation. Returns the secret's
// current AWSCURRENT VersionId.
func handleSMCancelRotateSecret(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId string `json:"SecretId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	name, ok := resolveSecretKeyForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret.")
		return
	}
	smUpdate(name, func(s *SMSecret) {
		s.RotationEnabled = false
		s.NextRotationDate = 0
	})
	smRotations.Cancel(name)
	updated, _ := smSecrets.Get(name)
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"ARN":       updated.ARN,
		"Name":      updated.Name,
		"VersionId": updated.VersionId,
	})
}

// handleSMBatchGetSecretValue returns the AWSCURRENT value of each secret
// SecretIdList names or Filters match. A secret that cannot be found or read
// goes to Errors rather than failing the call, as in AWS.
func handleSMBatchGetSecretValue(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretIdList []string   `json:"SecretIdList"`
		Filters      []smFilter `json:"Filters"`
		MaxResults   int        `json:"MaxResults"`
		NextToken    string     `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	// Secrets Manager rejects SecretIdList combined with Filters.
	if len(req.SecretIdList) > 0 && len(req.Filters) > 0 {
		AWSError(w, "InvalidParameterException",
			"Either 'SecretIdList' or 'Filters' must be provided, but not both.", http.StatusBadRequest)
		return
	}
	now := float64(time.Now().Unix())
	secretValues := []map[string]any{}
	apiErrors := []map[string]any{}

	emit := func(secret SMSecret) {
		if secret.DeletedDate != 0 {
			apiErrors = append(apiErrors, map[string]any{
				"SecretId":  secret.ARN,
				"ErrorCode": "ResourceNotFoundException",
				"Message":   "Secrets Manager can't find the specified secret value because it was marked for deletion.",
			})
			return
		}
		version, found := secret.versionByIDOrStage("", "AWSCURRENT")
		if !found {
			apiErrors = append(apiErrors, map[string]any{
				"SecretId":  secret.ARN,
				"ErrorCode": "ResourceNotFoundException",
				"Message":   "Secrets Manager can't find the AWSCURRENT version of the specified secret.",
			})
			return
		}
		entry := map[string]any{
			"ARN":           secret.ARN,
			"Name":          secret.Name,
			"VersionId":     version.VersionId,
			"VersionStages": version.Stages,
			"CreatedDate":   version.CreatedDate,
		}
		if version.SecretString != "" {
			entry["SecretString"] = version.SecretString
		}
		if len(version.SecretBinary) > 0 {
			entry["SecretBinary"] = base64.StdEncoding.EncodeToString(version.SecretBinary)
		}
		secretValues = append(secretValues, entry)
		smUpdate(smStoreKey(smSecretRegion(secret), secret.Name), func(s *SMSecret) {
			s.LastAccessedDate = now
		})
	}

	if len(req.SecretIdList) > 0 {
		for _, id := range req.SecretIdList {
			secret, ok := resolveSMSecretForRequest(r, id)
			if !ok {
				apiErrors = append(apiErrors, map[string]any{
					"SecretId":  id,
					"ErrorCode": "ResourceNotFoundException",
					"Message":   "Secrets Manager can't find the specified secret.",
				})
				continue
			}
			emit(secret)
		}
	} else {
		allSecrets := smSecrets.List()
		all := make([]SMSecret, 0, len(allSecrets))
		for _, secret := range allSecrets {
			if smSecretRegion(secret) == smRequestRegion(r) {
				all = append(all, secret)
			}
		}
		sortBy(all, func(s SMSecret) string { return s.Name })
		for _, secret := range all {
			if len(req.Filters) > 0 && !smSecretMatchesFilters(secret, req.Filters) {
				continue
			}
			emit(secret)
		}
	}

	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"SecretValues": secretValues,
		"Errors":       apiErrors,
	})
}

// handleSMUpdateSecretVersionStage attaches a staging label to MoveToVersionId
// and detaches it from RemoveFromVersionId, which is how a rotation repositions
// AWSCURRENT and AWSPREVIOUS.
func handleSMUpdateSecretVersionStage(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId            string `json:"SecretId"`
		VersionStage        string `json:"VersionStage"`
		RemoveFromVersionId string `json:"RemoveFromVersionId"`
		MoveToVersionId     string `json:"MoveToVersionId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	name, ok := resolveSecretKeyForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret.")
		return
	}
	if req.VersionStage == "" {
		AWSError(w, "InvalidParameterException",
			"VersionStage must be provided.", http.StatusBadRequest)
		return
	}
	secret, _ := smSecrets.Get(name)
	for _, id := range []string{req.MoveToVersionId, req.RemoveFromVersionId} {
		if id != "" && secretver.Find(secret.Versions, id) < 0 {
			AWSErrorf(w, "InvalidParameterException", http.StatusBadRequest,
				"The version %s is not in the secret.", id)
			return
		}
	}
	var refusal string
	smUpdate(name, func(s *SMSecret) {
		// A label attached to another version moves only when the request names
		// that version in RemoveFromVersionId.
		if holder := secretver.Holder(s.Versions, req.VersionStage); holder >= 0 {
			held := s.Versions[holder].VersionId
			if held != req.MoveToVersionId && held != req.RemoveFromVersionId {
				refusal = fmt.Sprintf("The staging label %s is attached to version %s, which RemoveFromVersionId must name.",
					req.VersionStage, held)
				return
			}
		}
		if req.MoveToVersionId != "" {
			s.attachStage(req.VersionStage, req.MoveToVersionId)
		} else if req.RemoveFromVersionId != "" {
			secretver.Detach(s.Versions, req.VersionStage, req.RemoveFromVersionId)
		}
		s.Versions = secretver.Prune(s.Versions, smVersionsKept, smVersionsKeptFresh, time.Now())
		s.syncCurrent()
	})
	if refusal != "" {
		AWSError(w, "InvalidParameterException", refusal, http.StatusBadRequest)
		return
	}
	updated, _ := smSecrets.Get(name)
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"ARN":  updated.ARN,
		"Name": updated.Name,
	})
}

// handleSMReplicateSecretToRegions durably records each requested replication,
// copies the complete secret into the destination Region, and only then marks
// that replica InSync.
func handleSMReplicateSecretToRegions(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId                    string                   `json:"SecretId"`
		AddReplicaRegions           []SMReplicaRegionRequest `json:"AddReplicaRegions"`
		ForceOverwriteReplicaSecret bool                     `json:"ForceOverwriteReplicaSecret"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	name, ok := resolveSecretKeyForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret.")
		return
	}
	primary, _ := smSecrets.Get(name)
	if primary.PrimaryRegion != "" {
		AWSError(w, "InvalidRequestException",
			"You must call ReplicateSecretToRegions in the primary Region.",
			http.StatusBadRequest)
		return
	}
	if len(req.AddReplicaRegions) == 0 {
		AWSError(w, "InvalidParameterException",
			"AddReplicaRegions must contain at least one Region.", http.StatusBadRequest)
		return
	}
	primaryRegion := smSecretRegion(primary)
	for _, add := range req.AddReplicaRegions {
		if add.Region == "" || add.Region == primaryRegion {
			AWSError(w, "InvalidParameterException",
				"A replica Region must be different from the primary Region.",
				http.StatusBadRequest)
			return
		}
		if existing, exists := smSecrets.Get(smStoreKey(add.Region, primary.Name)); exists &&
			existing.PrimaryRegion != primaryRegion && !req.ForceOverwriteReplicaSecret {
			AWSErrorf(w, "ResourceExistsException", http.StatusBadRequest,
				"The secret %s already exists in Region %s.", primary.Name, add.Region)
			return
		}
	}
	now := float64(time.Now().Unix())
	smSecrets.Update(name, func(s *SMSecret) {
		for _, add := range req.AddReplicaRegions {
			found := false
			for i := range s.Replicas {
				if s.Replicas[i].Region == add.Region {
					found = true
					s.Replicas[i].KmsKeyId = add.KmsKeyId
					s.Replicas[i].Status = "InProgress"
					s.Replicas[i].StatusMessage = ""
					s.Replicas[i].LastAccessedDate = now
				}
			}
			if !found {
				s.Replicas = append(s.Replicas, SMReplicationStatus{
					Region:           add.Region,
					KmsKeyId:         add.KmsKeyId,
					Status:           "InProgress",
					LastAccessedDate: now,
				})
			}
		}
	})
	primary, _ = smSecrets.Get(name)
	for _, add := range req.AddReplicaRegions {
		for _, status := range primary.Replicas {
			if status.Region == add.Region {
				smSyncReplica(primary, status)
				break
			}
		}
	}
	smSecrets.Update(name, func(s *SMSecret) {
		for i := range s.Replicas {
			for _, add := range req.AddReplicaRegions {
				if s.Replicas[i].Region == add.Region {
					s.Replicas[i].Status = "InSync"
					s.Replicas[i].StatusMessage = ""
				}
			}
		}
	})
	updated, _ := smSecrets.Get(name)
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"ARN":               updated.ARN,
		"ReplicationStatus": smReplicationStatusToJSON(updated.Replicas),
	})
}

// handleSMRemoveRegionsFromReplication drops replica regions, returning the
// remaining replication-status list.
func handleSMRemoveRegionsFromReplication(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId             string   `json:"SecretId"`
		RemoveReplicaRegions []string `json:"RemoveReplicaRegions"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	name, ok := resolveSecretKeyForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret.")
		return
	}
	drop := make(map[string]bool, len(req.RemoveReplicaRegions))
	for _, region := range req.RemoveReplicaRegions {
		drop[region] = true
	}
	primary, _ := smSecrets.Get(name)
	if primary.PrimaryRegion != "" {
		AWSError(w, "InvalidRequestException",
			"You must call RemoveRegionsFromReplication in the primary Region.",
			http.StatusBadRequest)
		return
	}
	smSecrets.Update(name, func(s *SMSecret) {
		var kept []SMReplicationStatus
		for _, rep := range s.Replicas {
			if !drop[rep.Region] {
				kept = append(kept, rep)
			}
		}
		s.Replicas = kept
	})
	for region := range drop {
		replicaKey := smStoreKey(region, primary.Name)
		if replica, exists := smSecrets.Get(replicaKey); exists &&
			replica.PrimaryRegion == smSecretRegion(primary) {
			iamDeleteResourcePolicy(replica.ARN)
			smSecrets.Delete(replicaKey)
		}
	}
	updated, _ := smSecrets.Get(name)
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"ARN":               updated.ARN,
		"ReplicationStatus": smReplicationStatusToJSON(updated.Replicas),
	})
}

// handleSMStopReplicationToReplica promotes the destination-Region copy to an
// independent primary and removes it from the former primary's status list.
func handleSMStopReplicationToReplica(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SecretId string `json:"SecretId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequestException", "Invalid request body", http.StatusBadRequest)
		return
	}
	name, ok := resolveSecretKeyForRequest(r, req.SecretId)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Secrets Manager can't find the specified secret.")
		return
	}
	secret, _ := smSecrets.Get(name)
	if secret.PrimaryRegion == "" {
		AWSError(w, "InvalidRequestException",
			"You must call StopReplicationToReplica in a replica Region.",
			http.StatusBadRequest)
		return
	}
	formerPrimaryRegion := secret.PrimaryRegion
	smSecrets.Update(name, func(s *SMSecret) {
		s.PrimaryRegion = ""
		s.Replicas = nil
	})
	primaryKey := smStoreKey(formerPrimaryRegion, secret.Name)
	if _, exists := smSecrets.Get(primaryKey); exists {
		smSecrets.Update(primaryKey, func(primary *SMSecret) {
			kept := primary.Replicas[:0]
			for _, replica := range primary.Replicas {
				if replica.Region != smSecretRegion(secret) {
					kept = append(kept, replica)
				}
			}
			primary.Replicas = kept
		})
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"ARN": secret.ARN,
	})
}

func generateRandomPassword(length int, exclude string, useNum, usePunct, useUpper, useLower, useSpace, requireEach bool) string {
	const (
		numChars   = "0123456789"
		punctChars = `!"#$%&'()*+,-./:;<=>?@[\]^_` + "`" + `{|}~`
		upperChars = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
		lowerChars = "abcdefghijklmnopqrstuvwxyz"
		spaceChar  = " "
	)
	build := func(charSet string) string {
		out := make([]byte, 0, len(charSet))
		for i := 0; i < len(charSet); i++ {
			ch := charSet[i]
			if strings.IndexByte(exclude, ch) < 0 {
				out = append(out, ch)
			}
		}
		return string(out)
	}
	var pool []string
	if useUpper {
		pool = append(pool, build(upperChars))
	}
	if useLower {
		pool = append(pool, build(lowerChars))
	}
	if useNum {
		pool = append(pool, build(numChars))
	}
	if usePunct {
		pool = append(pool, build(punctChars))
	}
	if useSpace {
		pool = append(pool, build(spaceChar))
	}
	if len(pool) == 0 {
		// Secrets Manager rejects an empty pool with InvalidParameterException; the
		// simulator falls back to lowercase letters instead.
		pool = append(pool, lowerChars)
	}
	all := strings.Join(pool, "")

	result := make([]byte, length)
	// If RequireEachIncludedType, seed one char from each pool first.
	idx := 0
	if requireEach {
		for _, p := range pool {
			if idx >= length {
				break
			}
			result[idx] = p[randIntn(len(p))]
			idx++
		}
	}
	for ; idx < length; idx++ {
		result[idx] = all[randIntn(len(all))]
	}
	// Shuffle so the required chars aren't all at the front.
	for i := length - 1; i > 0; i-- {
		j := randIntn(i + 1)
		result[i], result[j] = result[j], result[i]
	}
	return string(result)
}
