package main

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
	"github.com/e6qu/sockerless-cloud/sim/blobstore"
)

// The replication status of a source version, and of a replica
// (s3-replication-status).
const (
	s3ReplicationPending   = "PENDING"
	s3ReplicationCompleted = "COMPLETED"
	s3ReplicationFailed    = "FAILED"
	s3ReplicationReplica   = "REPLICA"
)

// s3ReplicationFailure is a replication that did not happen, with the
// failure reason s3-replication-metrics-events names for it.
type s3ReplicationFailure struct {
	Reason, Detail string
}

func (f *s3ReplicationFailure) Error() string { return f.Reason + ": " + f.Detail }

func s3ReplicationFail(reason, format string, args ...any) error {
	return &s3ReplicationFailure{Reason: reason, Detail: fmt.Sprintf(format, args...)}
}

type s3ReplicationConfiguration struct {
	XMLName xml.Name            `xml:"ReplicationConfiguration"`
	Role    string              `xml:"Role"`
	Rules   []s3ReplicationRule `xml:"Rule"`
}

type s3ReplicationRule struct {
	ID       string `xml:"ID"`
	Priority *int   `xml:"Priority"`
	// Prefix is a V1 rule's selection; a V2 rule selects with Filter.
	Prefix                  *string              `xml:"Prefix"`
	Filter                  *s3ReplicationFilter `xml:"Filter"`
	Status                  string               `xml:"Status"`
	SourceSelectionCriteria struct {
		SseKmsEncryptedObjects struct {
			Status string `xml:"Status"`
		} `xml:"SseKmsEncryptedObjects"`
		ReplicaModifications struct {
			Status string `xml:"Status"`
		} `xml:"ReplicaModifications"`
	} `xml:"SourceSelectionCriteria"`
	DeleteMarkerReplication struct {
		Status string `xml:"Status"`
	} `xml:"DeleteMarkerReplication"`
	Destination struct {
		Bucket       string `xml:"Bucket"`
		Account      string `xml:"Account"`
		StorageClass string `xml:"StorageClass"`
		// AccessControlTranslation's Owner "Destination" is the owner
		// override, which hands each replica to the destination bucket owner.
		AccessControlTranslation struct {
			Owner string `xml:"Owner"`
		} `xml:"AccessControlTranslation"`
		EncryptionConfiguration struct {
			ReplicaKmsKeyID string `xml:"ReplicaKmsKeyID"`
		} `xml:"EncryptionConfiguration"`
		Metrics struct {
			Status string `xml:"Status"`
		} `xml:"Metrics"`
	} `xml:"Destination"`
}

type s3ReplicationTag struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

type s3ReplicationFilter struct {
	Prefix *string           `xml:"Prefix"`
	Tag    *s3ReplicationTag `xml:"Tag"`
	And    *struct {
		Prefix string             `xml:"Prefix"`
		Tags   []s3ReplicationTag `xml:"Tag"`
	} `xml:"And"`
}

func (r s3ReplicationRule) enabled() bool { return r.Status == "Enabled" }

func (r s3ReplicationRule) overridesOwner() bool {
	return r.Destination.AccessControlTranslation.Owner == "Destination"
}

// tagBased reports whether the rule selects by tag, which keeps it from
// replicating delete markers (s3-delete-marker-replication).
func (r s3ReplicationRule) tagBased() bool {
	return r.Filter != nil && (r.Filter.Tag != nil || (r.Filter.And != nil && len(r.Filter.And.Tags) > 0))
}

func (r s3ReplicationRule) selects(key string, tags map[string]string) bool {
	if r.Filter == nil {
		return r.Prefix == nil || strings.HasPrefix(key, *r.Prefix)
	}
	f := r.Filter
	switch {
	case f.And != nil:
		if !strings.HasPrefix(key, f.And.Prefix) {
			return false
		}
		for _, tag := range f.And.Tags {
			if tags[tag.Key] != tag.Value {
				return false
			}
		}
		return true
	case f.Tag != nil:
		return tags[f.Tag.Key] == f.Tag.Value
	case f.Prefix != nil:
		return strings.HasPrefix(key, *f.Prefix)
	}
	return true
}

func (r s3ReplicationRule) priority() int {
	if r.Priority == nil {
		return 0
	}
	return *r.Priority
}

// destinationBucket is the bucket name the rule's Destination ARN names.
func (r s3ReplicationRule) destinationBucket() string {
	if bucket, ok := awsBareARNResource(r.Destination.Bucket, "s3"); ok {
		return bucket
	}
	return r.Destination.Bucket
}

// s3ReplicationConfigOf is the bucket's replication configuration, when it has one.
func s3ReplicationConfigOf(bucket string) (s3ReplicationConfiguration, bool) {
	body, _, _, ok := getStoredBucketSubresource(bucket, "replication")
	if !ok {
		return s3ReplicationConfiguration{}, false
	}
	var config s3ReplicationConfiguration
	if xml.Unmarshal(body, &config) != nil {
		return s3ReplicationConfiguration{}, false
	}
	return config, true
}

// s3ReplicationProblem names what is wrong with a replication configuration
// PutBucketReplication was given: a role, at least one rule and at most 1,000,
// a destination per rule, and versioning enabled on the source bucket
// (s3-replication-requirements).
func s3ReplicationProblem(bucket string, body []byte) string {
	var config s3ReplicationConfiguration
	if err := xml.Unmarshal(body, &config); err != nil {
		return "The XML you provided was not well-formed or did not validate against our published schema"
	}
	switch {
	case s3VersioningStatus(bucket) != s3VersioningEnabled:
		return "Versioning must be 'Enabled' on the bucket to apply a replication configuration"
	case config.Role == "":
		return "Role is required"
	case len(config.Rules) == 0 || len(config.Rules) > 1000:
		return "A replication configuration must include at least one rule and at most 1,000"
	}
	for _, rule := range config.Rules {
		if rule.Destination.Bucket == "" {
			return "Destination bucket must be specified"
		}
		if rule.Filter != nil && (rule.Priority == nil || rule.DeleteMarkerReplication.Status == "") {
			return "DeleteMarkerReplication and Priority are required for a rule with a Filter"
		}
	}
	return ""
}

// rulesFor are the enabled rules that select an object, one per destination
// bucket: when two rules name one destination, the higher priority wins
// (s3-replication-add-config).
func (c s3ReplicationConfiguration) rulesFor(key string, tags map[string]string, deleteMarker bool) []s3ReplicationRule {
	chosen := map[string]s3ReplicationRule{}
	for _, rule := range c.Rules {
		if !rule.enabled() || !rule.selects(key, tags) {
			continue
		}
		if deleteMarker && (rule.tagBased() || (rule.Filter != nil && rule.DeleteMarkerReplication.Status != "Enabled")) {
			continue
		}
		destination := rule.destinationBucket()
		if current, ok := chosen[destination]; !ok || rule.priority() > current.priority() {
			chosen[destination] = rule
		}
	}
	rules := make([]s3ReplicationRule, 0, len(chosen))
	for _, rule := range chosen {
		rules = append(rules, rule)
	}
	sort.Slice(rules, func(i, j int) bool { return rules[i].destinationBucket() < rules[j].destinationBucket() })
	return rules
}

// s3ReplicationEligible reports whether S3 replicates a version under rule:
// archived versions wait for a restore and copy, and SSE-KMS versions
// replicate only when the rule selects them (s3-replication-what-is-isnot-replicated,
// s3-replication-config-for-kms-objects).
func s3ReplicationEligible(obj S3Object, rule s3ReplicationRule) bool {
	if s3ArchiveStorageClasses[obj.storageClassOf()] {
		return false
	}
	if s3ObjectSSE(obj).kms() && rule.SourceSelectionCriteria.SseKmsEncryptedObjects.Status != "Enabled" {
		return false
	}
	return true
}

var s3ReplicationServer *sim.Server

// s3ScheduleReplication marks a version a write created PENDING when the
// bucket's replication configuration selects it, with the tags the write
// gave it, and replicates it in the background. A replica is not replicated
// again: no write handler stores one.
func s3ScheduleReplication(bucket, key string, obj S3Object, tags map[string]string) {
	config, ok := s3ReplicationConfigOf(bucket)
	if !ok || obj.VersionID == "" {
		return
	}
	eligible := false
	for _, rule := range config.rulesFor(key, tags, false) {
		eligible = eligible || s3ReplicationEligible(obj, rule)
	}
	if !eligible {
		return
	}
	if !s3UpdateVersion(s3ObjectKey(bucket, key), obj.VersionID, func(o *S3Object, _ *map[string]string) {
		o.ReplicationStatus = s3ReplicationPending
	}) {
		return
	}
	s3StartReplication(bucket, key, obj.VersionID)
}

func s3StartReplication(bucket, key, versionID string) {
	var workerCtx context.Context
	run, ok := bg.Handoff(func() { s3ReplicateVersion(workerCtx, bucket, key, versionID) })
	if !ok {
		return
	}
	s3ReplicationServer.StartBackground("Amazon S3 replication", func(ctx context.Context) {
		workerCtx = ctx
		run()
	})
}

// s3RecoverReplication resumes every version a previous process left
// PENDING, in the buckets that carry a replication configuration.
func s3RecoverReplication() {
	resume := func(obj S3Object) {
		if obj.ReplicationStatus != s3ReplicationPending {
			return
		}
		bucket, key, _ := strings.Cut(obj.Key, "/")
		s3StartReplication(bucket, key, obj.VersionID)
	}
	for _, bucket := range s3Buckets_.List() {
		if _, ok := s3ReplicationConfigOf(bucket.Name); !ok {
			continue
		}
		for _, row := range s3Objects.ListPrefix(bucket.Name + "/") {
			resume(row.Item)
		}
		for _, row := range s3ObjectVersions.ListPrefix(bucket.Name + "/") {
			if !row.Item.DeleteMarker {
				resume(row.Item.Object)
			}
		}
	}
}

// s3ReplicateVersion replicates one PENDING version to every destination the
// configuration selects it for and records the outcome: COMPLETED once every
// destination holds the replica, FAILED when one refused. A failed
// replication is not retried (s3-replication-status). Annotations replicate
// independently: a failure to replicate one leaves the status as it is
// (s3-replication-what-is-isnot-replicated).
func s3ReplicateVersion(ctx context.Context, bucket, key, versionID string) {
	storeKey := s3ObjectKey(bucket, key)
	version, ok := s3LookupVersion(storeKey, versionID)
	if !ok || version.DeleteMarker || version.Object.ReplicationStatus != s3ReplicationPending {
		return
	}
	status := s3ReplicationCompleted
	err, annotationErr := s3ReplicateToDestinations(ctx, bucket, key, version)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		log.Printf("s3: replicate %s version %s: %v", storeKey, versionID, err)
		status = s3ReplicationFailed
	}
	if annotationErr != nil {
		log.Printf("s3: replicate the annotations of %s version %s: %v", storeKey, versionID, annotationErr)
	}
	s3UpdateVersion(storeKey, versionID, func(o *S3Object, _ *map[string]string) { o.ReplicationStatus = status })
}

// s3ReplicateToDestinations replicates version to every destination whose
// rule selects it, answering what kept the object, and separately its
// annotations, from a destination.
func s3ReplicateToDestinations(ctx context.Context, bucket, key string, version s3ObjectVersion) (err, annotationErr error) {
	config, ok := s3ReplicationConfigOf(bucket)
	if !ok {
		return s3ReplicationFail("SrcBucketReplicationConfigMissing", "the bucket %s has no replication configuration", bucket), nil
	}
	var errs, annotationErrs []error
	for _, rule := range config.rulesFor(key, version.Tags, false) {
		if s3ReplicationEligible(version.Object, rule) {
			var annotationsErr error
			objectErr := s3TrackReplication(bucket, rule, version.Object.Size, version.Object.LastModified, func() (err error) {
				err, annotationsErr = s3ReplicateTo(ctx, config.Role, bucket, key, version, rule)
				return err
			})
			errs, annotationErrs = append(errs, objectErr), append(annotationErrs, annotationsErr)
			if objectErr != nil && ctx.Err() == nil {
				s3NotifyReplicationFailure(bucket, key, version.Object, rule, objectErr)
			}
		}
	}
	return errors.Join(errs...), errors.Join(annotationErrs...)
}

// s3NotifyReplicationFailure publishes s3:Replication:OperationFailedReplication
// with the failure reason, which Amazon S3 does only for a rule with S3
// Replication metrics on (s3-replication-metrics-events).
func s3NotifyReplicationFailure(bucket, key string, obj S3Object, rule s3ReplicationRule, err error) {
	var failure *s3ReplicationFailure
	if rule.Destination.Metrics.Status != "Enabled" || !errors.As(err, &failure) {
		return
	}
	const event = "Replication:OperationFailedReplication"
	record := s3EventNotificationRecord(bucket, key, event, obj.ETag, obj.Size, s3VersionLabel(obj.VersionID))
	record["userIdentity"] = map[string]any{"principalId": "s3.amazonaws.com"}
	record["requestParameters"] = map[string]any{"sourceIPAddress": "s3.amazonaws.com"}
	record["replicationEventData"] = map[string]any{
		"replicationRuleId": rule.ID,
		"destinationBucket": awsARNOf("s3", "", "", rule.destinationBucket()),
		"s3Operation":       "OBJECT_PUT",
		"requestTime":       obj.LastModified.UTC().Format("2006-01-02T15:04:05.000Z"),
		"failureReason":     failure.Reason,
	}
	s3DispatchNotification(bucket, key, event, record)
}

// s3ReplicationRequest is a request signed as the replication role, which
// S3 assumes on the source bucket's behalf; the role's permissions decide
// what it may read and write.
func s3ReplicationRequest(ctx context.Context, role, bucket, key, versionID string) (*http.Request, error) {
	actor := awsActor{Service: "s3.amazonaws.com", Role: role, Source: s3BucketARN(bucket)}
	path := "/" + bucket + "/" + (&url.URL{Path: key}).EscapedPath() + "?versionId=" + url.QueryEscape(s3VersionLabel(versionID))
	return awsCallRequest(ctx, actor, "s3", http.MethodGet, path, nil, nil)
}

// s3ReplicationAllowed reports whether the role may perform action on
// resource, as its policies and the resource's bucket policy decide.
func s3ReplicationAllowed(req *http.Request, action, resource string) bool {
	allowed, _, _ := iamAuthorize(req, action, resource)
	return allowed
}

// s3ReplicationDenied reports whether a policy explicitly denies the role
// action on resource. s3:ReplicateObject grants tag replication too, so only
// an explicit deny of s3:ReplicateTags keeps the tags back
// (s3-setting-repl-config-perm-overview).
func s3ReplicationDenied(req *http.Request, action, resource string) bool {
	denial, allowed, _ := iamAuthorizeDenial(req, action, resource, nil)
	return !allowed && denial.Explicit
}

// s3ReplicateTo writes the replica of version into the rule's destination:
// the same version id, contents, metadata, ACL, Object Lock retention and
// last-modified time (s3-replication), or under the owner override the
// destination bucket owner's full-control ACL in place of the source's
// (s3-replication-change-owner), the tags when the role may read them
// and the destination does not deny them, the rule's storage class, and for
// an SSE-KMS source the rule's replica key. It then replicates the version's
// annotations, whose failure it answers apart.
func s3ReplicateTo(ctx context.Context, role, bucket, key string, version s3ObjectVersion, rule s3ReplicationRule) (err, annotationErr error) {
	obj := version.Object
	req, err := s3ReplicationRequest(ctx, role, bucket, key, obj.VersionID)
	if err != nil {
		return s3ReplicationFail("AssumeRoleNotPermitted", "%v", err), nil
	}
	sourceArn := awsARNOf("s3", "", "", bucket+"/"+key)
	destBucket := rule.destinationBucket()
	destArn := awsARNOf("s3", "", "", destBucket+"/"+key)
	required := []struct{ action, reason string }{
		{"s3:GetObjectVersionForReplication", "SrcGetObjectNotPermitted"},
		{"s3:GetObjectVersionAcl", "SrcGetAclNotPermitted"},
	}
	if obj.RetentionMode != "" || obj.EventHold != "" {
		required = append(required, struct{ action, reason string }{"s3:GetObjectRetention", "SrcGetRetentionNotPermitted"})
	}
	if obj.LegalHoldStatus != "" {
		required = append(required, struct{ action, reason string }{"s3:GetObjectLegalHold", "SrcGetLegalHoldNotPermitted"})
	}
	for _, need := range required {
		if !s3ReplicationAllowed(req, need.action, sourceArn) {
			return s3ReplicationFail(need.reason, "the replication role may not perform %s on %s", need.action, sourceArn), nil
		}
	}
	if _, ok := s3Buckets_.Get(destBucket); !ok {
		return s3ReplicationFail("DstBucketNotFound", "the destination bucket %s does not exist", destBucket), nil
	}
	if !s3ReplicationAllowed(req, "s3:ReplicateObject", destArn) {
		return s3ReplicationFail("DstPutObjectNotPermitted", "the replication role may not perform s3:ReplicateObject on %s", destArn), nil
	}
	// A destination under BucketOwnerEnforced owns its replicas without the
	// override permission (s3-replication-change-owner).
	if rule.overridesOwner() && !s3BucketOwnerEnforced(destBucket) && !s3ReplicationAllowed(req, "s3:ObjectOwnerOverrideToBucketOwner", destArn) {
		return s3ReplicationFail("DstPutObjectNotPermitted", "the replication role may not perform s3:ObjectOwnerOverrideToBucketOwner on %s", destArn), nil
	}
	if s3VersioningStatus(destBucket) != s3VersioningEnabled {
		return s3ReplicationFail("DstBucketUnversioned", "the destination bucket %s does not have versioning enabled", destBucket), nil
	}
	if _, sourceLocked := s3BucketObjectLock(bucket); sourceLocked {
		if _, destLocked := s3BucketObjectLock(destBucket); !destLocked {
			return s3ReplicationFail("DstBucketObjectLockConfigMissing", "the destination bucket %s does not have Object Lock enabled", destBucket), nil
		}
	}
	tags := version.Tags
	if len(tags) > 0 && (!s3ReplicationAllowed(req, "s3:GetObjectVersionTagging", sourceArn) || s3ReplicationDenied(req, "s3:ReplicateTags", destArn)) {
		tags = nil
	}

	replica := obj
	replica.Key = s3ObjectKey(destBucket, key)
	replica.ReplicationStatus = s3ReplicationReplica
	if rule.overridesOwner() {
		replica.ACL, replica.OwnerOverridden = nil, true
	}
	if rule.Destination.StorageClass != "" {
		replica.StorageClass = rule.Destination.StorageClass
	}
	if s3ObjectSSE(obj).kms() {
		replicaKey := rule.Destination.EncryptionConfiguration.ReplicaKmsKeyID
		if replicaKey == "" {
			return s3ReplicationFail("DstKmsKeyNotSpecified", "the rule names no ReplicaKmsKeyID for an SSE-KMS object"), nil
		}
		if refusal := s3OpenDataKey(req, s3ObjectSSE(obj)); refusal != nil {
			return s3ReplicationKMSFailure("Src", refusal.Code, refusal.Message), nil
		}
		sealed, refusal := s3SealKMS(req, destBucket, key, s3SSE{Algorithm: obj.SSEAlgorithm, KMSKeyID: replicaKey})
		if refusal != nil {
			return s3ReplicationKMSFailure("Dst", refusal.Code, refusal.Message), nil
		}
		sealed.apply(&replica)
	}

	_, reader, err := s3OpenObject(obj)
	if err != nil {
		return s3ReplicationFail("SrcObjectNotFound", "%v", err), nil
	}
	ref, digests, err := s3Bodies.WriteFrom(reader)
	_ = reader.Close()
	if err != nil {
		return err, nil
	}
	if err := s3StoreReplica(replica, ref, digests, tags); err != nil {
		return err, nil
	}
	return nil, s3ReplicateAnnotations(req, bucket, key, obj.VersionID, destBucket)
}

// s3ReplicationKMSFailure names a KMS refusal on the source's data key or the
// replica's: a key the account has not got, a key that is not enabled, or a
// key the role may not use, which s3-replication-metrics-events reports as
// DstPutObjectNotPermitted on either side.
func s3ReplicationKMSFailure(side, code, message string) error {
	switch strings.TrimPrefix(code, "KMS.") {
	case "NotFoundException":
		if side == "Dst" {
			return s3ReplicationFail("DstKmsKeyNotFound", "%s", message)
		}
	case "DisabledException", "KMSInvalidStateException", "KeyUnavailableException":
		return s3ReplicationFail(side+"KmsKeyInvalidState", "%s", message)
	}
	return s3ReplicationFail("DstPutObjectNotPermitted", "%s: %s", code, message)
}

// s3ReplicateAnnotations copies the annotations of the source version onto
// its replica. The role needs s3:GetObjectVersionAnnotationForReplication on
// the source; an explicit deny of s3:ReplicateObjectAnnotation keeps them
// back; and the replica holds at most 1,000 (s3-replication-metrics-events,
// s3-replication-what-is-isnot-replicated). Deleting an annotation on the
// source leaves the replica's in place.
func s3ReplicateAnnotations(req *http.Request, bucket, key, versionID, destBucket string) error {
	annotations := s3VersionAnnotations(s3ObjectKey(bucket, key), versionID)
	if len(annotations) == 0 {
		return nil
	}
	sourceArn := awsARNOf("s3", "", "", bucket+"/"+key)
	destArn := awsARNOf("s3", "", "", destBucket+"/"+key)
	if !s3ReplicationAllowed(req, "s3:GetObjectVersionAnnotationForReplication", sourceArn) {
		return s3ReplicationFail("SrcGetObjectAnnotationNotPermitted",
			"the replication role may not perform s3:GetObjectVersionAnnotationForReplication on %s", sourceArn)
	}
	if s3ReplicationDenied(req, "s3:ReplicateObjectAnnotation", destArn) {
		return nil
	}
	destKey := s3ObjectKey(destBucket, key)
	defer s3ObjectWriters.Lock(destKey)()
	held := map[string]bool{}
	for _, row := range s3VersionAnnotations(destKey, versionID) {
		held[row.Item.Name] = true
	}
	for _, row := range annotations {
		held[row.Item.Name] = true
	}
	if len(held) > s3AnnotationsPerObject {
		return s3ReplicationFail("AnnotationLimitExceeded", "the replica of %s would hold %d annotations", destArn, len(held))
	}
	for _, row := range annotations {
		replica := row.Item
		replica.Owner = destKey
		s3ObjectAnnotations.Put(s3AnnotationKey(destKey, versionID, replica.Name), replica)
	}
	return nil
}

// s3StoreReplica stores a replica as its key's current version, keeping the
// source's version id. A replica already there is left as it is. A replica
// without retention of its own takes the destination's default retention.
func s3StoreReplica(obj S3Object, body string, digests blobstore.Digests, tags map[string]string) error {
	obj.Body, obj.LegacyData, obj.Size = body, nil, digests.Size
	bucket, _, _ := strings.Cut(obj.Key, "/")
	if obj.RetentionMode == "" {
		s3ApplyDefaultRetention(&obj, bucket, time.Now())
	}
	defer s3ObjectWriters.Lock(obj.Key)()
	if _, exists := s3LookupVersion(obj.Key, obj.VersionID); exists {
		return s3Bodies.Remove(body)
	}
	obj.VersionSeq = s3NextVersionSeq()
	s3ArchiveCurrent(obj.Key)
	s3Objects.Put(obj.Key, obj)
	if len(tags) > 0 {
		s3ObjectTags.Put(obj.Key, tags)
	}
	return nil
}

// s3ScheduleAnnotationReplication replicates the annotations of a version
// that already replicated, after PutObjectAnnotation wrote one: each
// annotation replicates on its own as it changes
// (s3-replication-what-is-isnot-replicated). A version still PENDING carries
// its annotations when it replicates.
func s3ScheduleAnnotationReplication(bucket, key string, version S3Object) {
	s3ScheduleReplicaSync(bucket, key, version, "annotations", func(req *http.Request, destBucket string) error {
		return s3ReplicateAnnotations(req, bucket, key, version.VersionID, destBucket)
	})
}

// s3ScheduleACLReplication brings the ACL of a version that already
// replicated to its replicas after PutObjectAcl changed it
// (s3-replication-what-is-isnot-replicated), except to a replica the owner
// override gave the destination bucket owner, whose ACL stays its own even
// after the override leaves the rule (s3-replication-change-owner).
func s3ScheduleACLReplication(bucket, key string, version S3Object) {
	s3ScheduleReplicaSync(bucket, key, version, "ACL", func(req *http.Request, destBucket string) error {
		sourceArn := awsARNOf("s3", "", "", bucket+"/"+key)
		destArn := awsARNOf("s3", "", "", destBucket+"/"+key)
		if !s3ReplicationAllowed(req, "s3:GetObjectVersionAcl", sourceArn) {
			return s3ReplicationFail("SrcGetAclNotPermitted", "the replication role may not perform s3:GetObjectVersionAcl on %s", sourceArn)
		}
		if !s3ReplicationAllowed(req, "s3:ReplicateObject", destArn) {
			return s3ReplicationFail("DstPutAclNotPermitted", "the replication role may not perform s3:ReplicateObject on %s", destArn)
		}
		current, ok := s3LookupVersion(s3ObjectKey(bucket, key), version.VersionID)
		if !ok {
			return s3ReplicationFail("SrcVersionNotFound", "no version %s of %s", s3VersionLabel(version.VersionID), sourceArn)
		}
		s3UpdateVersion(s3ObjectKey(destBucket, key), version.VersionID, func(o *S3Object, _ *map[string]string) {
			if !o.OwnerOverridden {
				o.ACL = current.Object.ACL
			}
		})
		return nil
	})
}

// s3ScheduleTagReplication brings the tags of a version that already
// replicated to its replicas after PutObjectTagging or DeleteObjectTagging
// changed them (s3-replication-for-metadata-changes).
func s3ScheduleTagReplication(bucket, key string, version S3Object) {
	s3ScheduleReplicaSync(bucket, key, version, "tags", func(req *http.Request, destBucket string) error {
		sourceArn := awsARNOf("s3", "", "", bucket+"/"+key)
		destArn := awsARNOf("s3", "", "", destBucket+"/"+key)
		if !s3ReplicationAllowed(req, "s3:GetObjectVersionTagging", sourceArn) {
			return s3ReplicationFail("SrcGetTaggingNotPermitted", "the replication role may not perform s3:GetObjectVersionTagging on %s", sourceArn)
		}
		if !s3ReplicationAllowed(req, "s3:ReplicateTags", destArn) {
			return s3ReplicationFail("DstPutTaggingNotPermitted", "the replication role may not perform s3:ReplicateTags on %s", destArn)
		}
		current, ok := s3LookupVersion(s3ObjectKey(bucket, key), version.VersionID)
		if !ok {
			return s3ReplicationFail("SrcVersionNotFound", "no version %s of %s", s3VersionLabel(version.VersionID), sourceArn)
		}
		s3UpdateVersion(s3ObjectKey(destBucket, key), version.VersionID, func(_ *S3Object, tags *map[string]string) {
			*tags = maps.Clone(current.Tags)
		})
		return nil
	})
}

// s3ScheduleLockReplication brings the Object Lock retention and legal hold
// of a version that already replicated to its replicas after
// PutObjectRetention or PutObjectLegalHold changed them
// (s3-replication-for-metadata-changes).
func s3ScheduleLockReplication(bucket, key string, version S3Object) {
	s3ScheduleReplicaSync(bucket, key, version, "Object Lock settings", func(req *http.Request, destBucket string) error {
		sourceArn := awsARNOf("s3", "", "", bucket+"/"+key)
		destArn := awsARNOf("s3", "", "", destBucket+"/"+key)
		current, ok := s3LookupVersion(s3ObjectKey(bucket, key), version.VersionID)
		if !ok {
			return s3ReplicationFail("SrcVersionNotFound", "no version %s of %s", s3VersionLabel(version.VersionID), sourceArn)
		}
		source := current.Object
		if (source.RetentionMode != "" || source.EventHold != "") && !s3ReplicationAllowed(req, "s3:GetObjectRetention", sourceArn) {
			return s3ReplicationFail("SrcGetRetentionNotPermitted", "the replication role may not perform s3:GetObjectRetention on %s", sourceArn)
		}
		if source.LegalHoldStatus != "" && !s3ReplicationAllowed(req, "s3:GetObjectLegalHold", sourceArn) {
			return s3ReplicationFail("SrcGetLegalHoldNotPermitted", "the replication role may not perform s3:GetObjectLegalHold on %s", sourceArn)
		}
		if !s3ReplicationAllowed(req, "s3:ReplicateObject", destArn) {
			reason := "DstPutRetentionNotPermitted"
			if source.RetentionMode == "" && source.EventHold == "" {
				reason = "DstPutLegalHoldNotPermitted"
			}
			return s3ReplicationFail(reason, "the replication role may not perform s3:ReplicateObject on %s", destArn)
		}
		s3UpdateVersion(s3ObjectKey(destBucket, key), version.VersionID, func(o *S3Object, _ *map[string]string) {
			o.RetentionMode, o.RetainUntilDate = source.RetentionMode, source.RetainUntilDate
			o.EventHold, o.EventHoldDuration = source.EventHold, source.EventHoldDuration
			o.LegalHoldStatus = source.LegalHoldStatus
		})
		return nil
	})
}

// s3ScheduleReplicaSync applies sync, as the replication role, to each
// replica of a version that has replicated, in the background. A change to
// a replica syncs back to its source under replica modification sync.
func s3ScheduleReplicaSync(bucket, key string, version S3Object, what string, sync func(req *http.Request, destBucket string) error) {
	if version.ReplicationStatus != s3ReplicationCompleted && version.ReplicationStatus != s3ReplicationReplica {
		return
	}
	changed := time.Now()
	var workerCtx context.Context
	run, ok := bg.Handoff(func() { s3SyncReplicas(workerCtx, bucket, key, version.VersionID, what, changed, sync) })
	if !ok {
		return
	}
	s3ReplicationServer.StartBackground("Amazon S3 replication of "+what, func(ctx context.Context) {
		workerCtx = ctx
		run()
	})
}

func s3SyncReplicas(ctx context.Context, bucket, key, versionID, what string, changed time.Time, sync func(req *http.Request, destBucket string) error) {
	config, ok := s3ReplicationConfigOf(bucket)
	if !ok {
		return
	}
	version, ok := s3LookupVersion(s3ObjectKey(bucket, key), versionID)
	if !ok || version.DeleteMarker {
		return
	}
	replica := version.Object.ReplicationStatus == s3ReplicationReplica
	for _, rule := range config.rulesFor(key, version.Tags, false) {
		if !s3ReplicationEligible(version.Object, rule) || (replica && !s3SyncsReplicaModifications(bucket, key, versionID, rule)) {
			continue
		}
		destBucket := rule.destinationBucket()
		err := s3TrackReplication(bucket, rule, 0, changed, func() error {
			if _, replicated := s3LookupVersion(s3ObjectKey(destBucket, key), versionID); !replicated {
				return s3ReplicationFail("DstVersionNotFound", "the destination bucket %s holds no version %s of %s",
					destBucket, s3VersionLabel(versionID), key)
			}
			req, err := s3ReplicationRequest(ctx, config.Role, bucket, key, versionID)
			if err != nil {
				return s3ReplicationFail("AssumeRoleNotPermitted", "%v", err)
			}
			return sync(req, destBucket)
		})
		if err != nil {
			log.Printf("s3: replicate the %s of %s/%s version %s: %v", what, bucket, key, s3VersionLabel(versionID), err)
		}
	}
}

// s3SyncsReplicaModifications reports whether replica modification sync
// carries a change to a replica in bucket back along rule: the rule enables
// it, and so does a rule of the destination bucket that replicates the key
// to bucket (s3-replication-for-metadata-changes).
func s3SyncsReplicaModifications(bucket, key, versionID string, rule s3ReplicationRule) bool {
	if rule.SourceSelectionCriteria.ReplicaModifications.Status != "Enabled" {
		return false
	}
	config, ok := s3ReplicationConfigOf(rule.destinationBucket())
	if !ok {
		return false
	}
	source, ok := s3LookupVersion(s3ObjectKey(rule.destinationBucket(), key), versionID)
	if !ok {
		return false
	}
	for _, back := range config.rulesFor(key, source.Tags, false) {
		if back.destinationBucket() == bucket && back.SourceSelectionCriteria.ReplicaModifications.Status == "Enabled" {
			return true
		}
	}
	return false
}

// s3ScheduleDeleteMarkerReplication replicates a delete marker a user's
// DeleteObject created to the destinations whose rules replicate delete
// markers: a V2 rule that enables DeleteMarkerReplication and selects by
// prefix alone, or a V1 rule (s3-replication-what-is-isnot-replicated).
func s3ScheduleDeleteMarkerReplication(bucket, key, versionLabel string) {
	config, ok := s3ReplicationConfigOf(bucket)
	if !ok || len(config.rulesFor(key, nil, true)) == 0 {
		return
	}
	versionID := s3VersionIDFromLabel(versionLabel)
	var workerCtx context.Context
	run, ok := bg.Handoff(func() { s3ReplicateDeleteMarker(workerCtx, bucket, key, versionID) })
	if !ok {
		return
	}
	s3ReplicationServer.StartBackground("Amazon S3 delete marker replication", func(ctx context.Context) {
		workerCtx = ctx
		run()
	})
}

func s3ReplicateDeleteMarker(ctx context.Context, bucket, key, versionID string) {
	config, ok := s3ReplicationConfigOf(bucket)
	if !ok {
		return
	}
	marker, ok := s3LookupVersion(s3ObjectKey(bucket, key), versionID)
	if !ok || !marker.DeleteMarker {
		return
	}
	for _, rule := range config.rulesFor(key, nil, true) {
		if err := s3TrackReplication(bucket, rule, 0, marker.Object.LastModified, func() error {
			return s3ReplicateDeleteMarkerTo(ctx, config.Role, bucket, key, marker.Object, rule)
		}); err != nil {
			log.Printf("s3: replicate the delete marker %s of %s/%s: %v", s3VersionLabel(versionID), bucket, key, err)
		}
	}
}

func s3ReplicateDeleteMarkerTo(ctx context.Context, role, bucket, key string, marker S3Object, rule s3ReplicationRule) error {
	req, err := s3ReplicationRequest(ctx, role, bucket, key, marker.VersionID)
	if err != nil {
		return s3ReplicationFail("AssumeRoleNotPermitted", "%v", err)
	}
	destBucket := rule.destinationBucket()
	destArn := awsARNOf("s3", "", "", destBucket+"/"+key)
	if _, ok := s3Buckets_.Get(destBucket); !ok {
		return s3ReplicationFail("DstBucketNotFound", "the destination bucket %s does not exist", destBucket)
	}
	if !s3ReplicationAllowed(req, "s3:ReplicateDelete", destArn) {
		return s3ReplicationFail("DstDelObjNotPermitted", "the replication role may not perform s3:ReplicateDelete on %s", destArn)
	}
	if s3VersioningStatus(destBucket) != s3VersioningEnabled {
		return s3ReplicationFail("DstBucketUnversioned", "the destination bucket %s does not have versioning enabled", destBucket)
	}
	storeKey := s3ObjectKey(destBucket, key)
	defer s3ObjectWriters.Lock(storeKey)()
	if _, exists := s3LookupVersion(storeKey, marker.VersionID); exists {
		return nil
	}
	marker.Key, marker.VersionSeq = storeKey, s3NextVersionSeq()
	s3ArchiveCurrent(storeKey)
	s3ObjectVersions.Put(s3VersionStoreKey(storeKey, marker.VersionID), s3ObjectVersion{Object: marker, DeleteMarker: true})
	return nil
}

// s3SetReplicationStatusHeader writes x-amz-replication-status for a version
// replication touched.
func s3SetReplicationStatusHeader(w http.ResponseWriter, obj S3Object) {
	if obj.ReplicationStatus != "" {
		w.Header().Set("x-amz-replication-status", obj.ReplicationStatus)
	}
}

// s3BatchReplicateObject runs one Batch Replication task: the job's role
// needs s3:InitiateReplication on the object, and the source bucket's
// replication configuration then replicates the version the manifest names,
// or the current one, as live replication does, whatever its replication
// status (s3-batch-replication). A version no rule selects fails
// SrcObjectNotEligible and keeps its status; a failed annotation fails the
// task but not the status.
func s3BatchReplicateObject(ctx context.Context, job S3BatchJob, task S3BatchTask) (s3BatchTaskOutcome, bool) {
	sourceArn := awsARNOf("s3", "", "", task.Bucket+"/"+task.Key)
	actor := awsActor{Service: "batchoperations.s3.amazonaws.com", Source: s3BatchJobARN(job.AccountID, job.JobID), Role: job.RoleArn}
	req, err := awsCallRequest(ctx, actor, "s3", http.MethodGet, "/"+task.Bucket, nil, nil)
	if err != nil {
		return s3BatchReplicationFailure(s3ReplicationFail("AssumeRoleNotPermitted", "%v", err)), false
	}
	if !s3ReplicationAllowed(req, "s3:InitiateReplication", sourceArn) {
		return s3BatchReplicationFailure(s3ReplicationFail("InitiateReplicationNotPermitted",
			"the job's role may not perform s3:InitiateReplication on %s", sourceArn)), false
	}
	if _, ok := s3Buckets_.Get(task.Bucket); !ok {
		return s3BatchReplicationFailure(s3ReplicationFail("SrcBucketNotFound", "the source bucket %s does not exist", task.Bucket)), false
	}
	config, ok := s3ReplicationConfigOf(task.Bucket)
	if !ok {
		return s3BatchReplicationFailure(s3ReplicationFail("SrcBucketReplicationConfigMissing",
			"the bucket %s has no replication configuration", task.Bucket)), false
	}
	storeKey := s3ObjectKey(task.Bucket, task.Key)
	versionID := s3VersionIDFromLabel(task.VersionID)
	if task.VersionID == "" {
		current, ok := s3Objects.Get(storeKey)
		if !ok {
			return s3BatchReplicationFailure(s3ReplicationFail("SrcKeyNotFound", "no current version of %s", sourceArn)), false
		}
		versionID = current.VersionID
	}
	version, ok := s3LookupVersion(storeKey, versionID)
	if !ok {
		return s3BatchReplicationFailure(s3ReplicationFail("SrcVersionNotFound", "no version %s of %s", task.VersionID, sourceArn)), false
	}

	if version.DeleteMarker {
		rules := config.rulesFor(task.Key, nil, true)
		if len(rules) == 0 {
			return s3BatchReplicationFailure(s3ReplicationFail("SrcObjectNotEligible", "no rule replicates the delete marker of %s", sourceArn)), false
		}
		var errs []error
		for _, rule := range rules {
			err := s3ReplicateDeleteMarkerTo(ctx, config.Role, task.Bucket, task.Key, version.Object, rule)
			s3CountReplicationOutcome(task.Bucket, rule, err)
			errs = append(errs, err)
		}
		if ctx.Err() != nil {
			return s3BatchTaskOutcome{}, true
		}
		if err := errors.Join(errs...); err != nil {
			return s3BatchReplicationFailure(err), false
		}
		return s3BatchTaskSuccess("Successful"), false
	}

	var rules []s3ReplicationRule
	for _, rule := range config.rulesFor(task.Key, version.Tags, false) {
		if s3ReplicationEligible(version.Object, rule) {
			rules = append(rules, rule)
		}
	}
	if len(rules) == 0 {
		return s3BatchReplicationFailure(s3ReplicationFail("SrcObjectNotEligible", "no rule replicates %s", sourceArn)), false
	}
	var errs, annotationErrs []error
	for _, rule := range rules {
		objectErr, annotationErr := s3ReplicateTo(ctx, config.Role, task.Bucket, task.Key, version, rule)
		s3CountReplicationOutcome(task.Bucket, rule, objectErr)
		errs, annotationErrs = append(errs, objectErr), append(annotationErrs, annotationErr)
	}
	if ctx.Err() != nil {
		return s3BatchTaskOutcome{}, true
	}
	objectErr := errors.Join(errs...)
	if version.Object.ReplicationStatus != s3ReplicationReplica {
		status := s3ReplicationCompleted
		if objectErr != nil {
			status = s3ReplicationFailed
		}
		s3UpdateVersion(storeKey, versionID, func(o *S3Object, _ *map[string]string) { o.ReplicationStatus = status })
	}
	if objectErr != nil {
		return s3BatchReplicationFailure(objectErr), false
	}
	if err := errors.Join(annotationErrs...); err != nil {
		return s3BatchReplicationFailure(err), false
	}
	return s3BatchTaskSuccess("Successful"), false
}

// s3BatchReplicationFailure records a Batch Replication task that failed
// under the replication failure reason as its error code.
func s3BatchReplicationFailure(err error) s3BatchTaskOutcome {
	var failure *s3ReplicationFailure
	if !errors.As(err, &failure) {
		return s3BatchTaskFailure("InternalError", http.StatusInternalServerError, err.Error())
	}
	status := http.StatusBadRequest
	switch {
	case strings.HasSuffix(failure.Reason, "NotPermitted"):
		status = http.StatusForbidden
	case strings.HasSuffix(failure.Reason, "NotFound"):
		status = http.StatusNotFound
	}
	return s3BatchTaskFailure(failure.Reason, status, failure.Detail)
}
