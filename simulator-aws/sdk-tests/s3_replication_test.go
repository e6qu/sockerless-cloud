package aws_sdk_test

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	s3ctypes "github.com/aws/aws-sdk-go-v2/service/s3control/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// s3ReplicationRole is a role S3 assumes to replicate, allowed actions.
func s3ReplicationRole(t *testing.T, actions ...string) string {
	t.Helper()
	ic := iamClient()
	name := uniquename.New("s3-replication")
	out, err := ic.CreateRole(ctx, &iam.CreateRoleInput{
		RoleName: aws.String(name),
		AssumeRolePolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
			`"Principal":{"Service":"s3.amazonaws.com"},"Action":"sts:AssumeRole"}]}`),
	})
	require.NoError(t, err)
	_, err = ic.PutRolePolicy(ctx, &iam.PutRolePolicyInput{
		RoleName: aws.String(name), PolicyName: aws.String("replication"),
		PolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["` +
			strings.Join(actions, `","`) + `"],"Resource":"*"}]}`),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = ic.DeleteRolePolicy(ctx, &iam.DeleteRolePolicyInput{RoleName: aws.String(name), PolicyName: aws.String("replication")})
		_, _ = ic.DeleteRole(ctx, &iam.DeleteRoleInput{RoleName: aws.String(name)})
	})
	return aws.ToString(out.Role.Arn)
}

var s3ReplicationActions = []string{
	"s3:GetObjectVersionForReplication", "s3:GetObjectVersionAcl", "s3:GetObjectVersionTagging",
	"s3:ReplicateObject", "s3:ReplicateDelete", "s3:ReplicateTags", "s3:GetObjectVersionAnnotationForReplication",
}

// awaitS3ReplicationStatus polls the source version's replication status,
// which S3 reports on HeadObject and offers nothing to wait on, until it
// leaves PENDING, and returns it.
func awaitS3ReplicationStatus(t *testing.T, c *s3.Client, bucket, key, versionID string) s3types.ReplicationStatus {
	t.Helper()
	var status s3types.ReplicationStatus
	require.Eventually(t, func() bool {
		head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), VersionId: aws.String(versionID)})
		require.NoError(t, err)
		status = head.ReplicationStatus
		return status != s3types.ReplicationStatusPending
	}, 30*time.Second, 50*time.Millisecond, "the version stayed PENDING")
	return status
}

func s3PrefixRule(prefix, destBucket string, priority int32, deleteMarkers s3types.DeleteMarkerReplicationStatus) s3types.ReplicationRule {
	return s3types.ReplicationRule{
		ID:                      aws.String(uniquename.New("rule")),
		Priority:                aws.Int32(priority),
		Status:                  s3types.ReplicationRuleStatusEnabled,
		Filter:                  &s3types.ReplicationRuleFilter{Prefix: aws.String(prefix)},
		DeleteMarkerReplication: &s3types.DeleteMarkerReplication{Status: deleteMarkers},
		Destination:             &s3types.Destination{Bucket: aws.String("arn:aws:s3:::" + destBucket)},
	}
}

// TestS3_ReplicationCopiesNewVersions: a version a rule selects replicates to
// the destination under its own version id, with its contents, metadata and
// tags, in the rule's storage class; the source reports COMPLETED and the
// replica REPLICA, and an annotation written afterwards follows it. A version no rule selects carries no status, and a delete
// marker replicates under a rule that enables delete marker replication.
func TestS3_ReplicationCopiesNewVersions(t *testing.T) {
	t.Parallel()
	c := s3Client()
	source := s3VersionedBucket(t, c, "repl-source", s3types.BucketVersioningStatusEnabled)
	dest := s3VersionedBucket(t, c, "repl-dest", s3types.BucketVersioningStatusEnabled)
	rule := s3PrefixRule("logs/", dest, 1, s3types.DeleteMarkerReplicationStatusEnabled)
	rule.Destination.StorageClass = s3types.StorageClassStandardIa
	_, err := c.PutBucketReplication(ctx, &s3.PutBucketReplicationInput{
		Bucket: aws.String(source),
		ReplicationConfiguration: &s3types.ReplicationConfiguration{
			Role: aws.String(s3ReplicationRole(t, s3ReplicationActions...)), Rules: []s3types.ReplicationRule{rule},
		},
	})
	require.NoError(t, err)

	put, err := c.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(source), Key: aws.String("logs/a.txt"), Body: strings.NewReader("replicated"),
		ContentType: aws.String("text/plain"), Metadata: map[string]string{"origin": "source"},
		Tagging: aws.String("team=storage"),
	})
	require.NoError(t, err)
	assert.Equal(t, s3types.ReplicationStatusCompleted, awaitS3ReplicationStatus(t, c, source, "logs/a.txt", aws.ToString(put.VersionId)))

	replica, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(dest), Key: aws.String("logs/a.txt")})
	require.NoError(t, err)
	body, err := io.ReadAll(replica.Body)
	require.NoError(t, err)
	_ = replica.Body.Close()
	assert.Equal(t, "replicated", string(body))
	assert.Equal(t, aws.ToString(put.VersionId), aws.ToString(replica.VersionId))
	assert.Equal(t, s3types.ReplicationStatusReplica, replica.ReplicationStatus)
	assert.Equal(t, s3types.StorageClassStandardIa, replica.StorageClass)
	assert.Equal(t, "text/plain", aws.ToString(replica.ContentType))
	assert.Equal(t, "source", replica.Metadata["origin"])
	assert.Equal(t, aws.ToString(put.ETag), aws.ToString(replica.ETag))
	tags, err := c.GetObjectTagging(ctx, &s3.GetObjectTaggingInput{Bucket: aws.String(dest), Key: aws.String("logs/a.txt")})
	require.NoError(t, err)
	require.Len(t, tags.TagSet, 1)
	assert.Equal(t, "team", aws.ToString(tags.TagSet[0].Key))

	_, err = c.PutObjectAnnotation(ctx, &s3.PutObjectAnnotationInput{Bucket: aws.String(source), Key: aws.String("logs/a.txt"),
		AnnotationName: aws.String("label"), AnnotationPayload: strings.NewReader("later")})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, err := c.GetObjectAnnotation(ctx, &s3.GetObjectAnnotationInput{Bucket: aws.String(dest), Key: aws.String("logs/a.txt"),
			AnnotationName: aws.String("label")})
		return err == nil
	}, 30*time.Second, 50*time.Millisecond, "the annotation never reached the replica")

	_, err = c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(source), Key: aws.String("other.txt"), Body: strings.NewReader("kept")})
	require.NoError(t, err)
	other, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(source), Key: aws.String("other.txt")})
	require.NoError(t, err)
	assert.Empty(t, other.ReplicationStatus)

	deleted, err := c.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(source), Key: aws.String("logs/a.txt")})
	require.NoError(t, err)
	require.True(t, aws.ToBool(deleted.DeleteMarker))
	require.Eventually(t, func() bool {
		versions, err := c.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{Bucket: aws.String(dest), Prefix: aws.String("logs/a.txt")})
		require.NoError(t, err)
		for _, marker := range versions.DeleteMarkers {
			if aws.ToString(marker.VersionId) == aws.ToString(deleted.VersionId) {
				return aws.ToBool(marker.IsLatest)
			}
		}
		return false
	}, 30*time.Second, 50*time.Millisecond, "the delete marker never reached the destination")
}

// TestS3_ReplicationFailsWithoutPermission: a role that may not replicate into
// the destination leaves the source version FAILED and the destination empty.
func TestS3_ReplicationFailsWithoutPermission(t *testing.T) {
	t.Parallel()
	c := s3Client()
	source := s3VersionedBucket(t, c, "repl-denied-source", s3types.BucketVersioningStatusEnabled)
	dest := s3VersionedBucket(t, c, "repl-denied-dest", s3types.BucketVersioningStatusEnabled)
	_, err := c.PutBucketReplication(ctx, &s3.PutBucketReplicationInput{
		Bucket: aws.String(source),
		ReplicationConfiguration: &s3types.ReplicationConfiguration{
			Role:  aws.String(s3ReplicationRole(t, "s3:GetObjectVersionForReplication", "s3:GetObjectVersionAcl")),
			Rules: []s3types.ReplicationRule{s3PrefixRule("", dest, 1, s3types.DeleteMarkerReplicationStatusDisabled)},
		},
	})
	require.NoError(t, err)
	put, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(source), Key: aws.String("object.txt"), Body: strings.NewReader("data")})
	require.NoError(t, err)
	assert.Equal(t, s3types.ReplicationStatusFailed, awaitS3ReplicationStatus(t, c, source, "object.txt", aws.ToString(put.VersionId)))
	_, err = c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(dest), Key: aws.String("object.txt")})
	require.Error(t, err)
}

// TestS3_ReplicationFailureNotifies: a rule with S3 Replication metrics on
// publishes s3:Replication:OperationFailedReplication, naming the rule, the
// destination and the failure reason, when a version fails to replicate.
func TestS3_ReplicationFailureNotifies(t *testing.T) {
	t.Parallel()
	c := s3Client()
	source := s3VersionedBucket(t, c, "repl-notify-source", s3types.BucketVersioningStatusEnabled)
	dest := s3VersionedBucket(t, c, "repl-notify-dest", s3types.BucketVersioningStatusEnabled)
	rule := s3PrefixRule("", dest, 1, s3types.DeleteMarkerReplicationStatusDisabled)
	rule.Destination.Metrics = &s3types.Metrics{Status: s3types.MetricsStatusEnabled}
	_, err := c.PutBucketReplication(ctx, &s3.PutBucketReplicationInput{
		Bucket: aws.String(source),
		ReplicationConfiguration: &s3types.ReplicationConfiguration{
			Role:  aws.String(s3ReplicationRole(t, "s3:GetObjectVersionForReplication", "s3:GetObjectVersionAcl")),
			Rules: []s3types.ReplicationRule{rule},
		},
	})
	require.NoError(t, err)
	queue := s3NotifiedQueue(t, source, func(queueARN string) *s3types.NotificationConfiguration {
		return &s3types.NotificationConfiguration{QueueConfigurations: []s3types.QueueConfiguration{{
			Id: aws.String("replication-failures"), QueueArn: aws.String(queueARN),
			Events: []s3types.Event{s3types.EventS3ReplicationOperationFailedReplication},
		}}}
	})

	put, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(source), Key: aws.String("object.txt"), Body: strings.NewReader("data")})
	require.NoError(t, err)
	body, ok := receiveOne(t, sqsClient(), queue, 20)
	require.True(t, ok, "S3 notifies the failed replication")
	rec := s3EventRecordOf(t, body)
	assert.Equal(t, "Replication:OperationFailedReplication", rec.EventName)
	assert.Equal(t, "2.7", rec.EventVersion)
	assert.Equal(t, "s3.amazonaws.com", rec.UserIdentity.PrincipalID)
	assert.Equal(t, "replication-failures", rec.S3.ConfigurationID)
	assert.Equal(t, "object.txt", rec.S3.Object.Key)
	assert.Equal(t, aws.ToString(put.VersionId), rec.S3.Object.VersionID)
	assert.Equal(t, aws.ToString(rule.ID), rec.ReplicationEventData.ReplicationRuleID)
	assert.Equal(t, "arn:aws:s3:::"+dest, rec.ReplicationEventData.DestinationBucket)
	assert.Equal(t, "OBJECT_PUT", rec.ReplicationEventData.S3Operation)
	assert.Equal(t, "DstPutObjectNotPermitted", rec.ReplicationEventData.FailureReason)
	assert.NotEmpty(t, rec.ReplicationEventData.RequestTime)
	assert.Equal(t, s3types.ReplicationStatusFailed, awaitS3ReplicationStatus(t, c, source, "object.txt", aws.ToString(put.VersionId)))
}

// TestS3_ReplicationRuleSelection: with two rules for one destination the
// higher priority decides, a tag filter selects by the tags the write gave
// the object, and SSE-KMS objects replicate only when the rule selects them,
// under the rule's replica key.
func TestS3_ReplicationRuleSelection(t *testing.T) {
	t.Parallel()
	c := s3Client()
	source := s3VersionedBucket(t, c, "repl-select-source", s3types.BucketVersioningStatusEnabled)
	dest := s3VersionedBucket(t, c, "repl-select-dest", s3types.BucketVersioningStatusEnabled)
	sourceKey, replicaKey := s3SSEKey(t), s3SSEKey(t)
	low := s3PrefixRule("", dest, 1, s3types.DeleteMarkerReplicationStatusDisabled)
	low.Destination.StorageClass = s3types.StorageClassStandardIa
	tagged := s3types.ReplicationRule{
		ID: aws.String("tagged"), Priority: aws.Int32(2), Status: s3types.ReplicationRuleStatusEnabled,
		Filter:                  &s3types.ReplicationRuleFilter{Tag: &s3types.Tag{Key: aws.String("replicate"), Value: aws.String("yes")}},
		DeleteMarkerReplication: &s3types.DeleteMarkerReplication{Status: s3types.DeleteMarkerReplicationStatusDisabled},
		SourceSelectionCriteria: &s3types.SourceSelectionCriteria{
			SseKmsEncryptedObjects: &s3types.SseKmsEncryptedObjects{Status: s3types.SseKmsEncryptedObjectsStatusEnabled},
		},
		Destination: &s3types.Destination{
			Bucket: aws.String("arn:aws:s3:::" + dest), StorageClass: s3types.StorageClassOnezoneIa,
			EncryptionConfiguration: &s3types.EncryptionConfiguration{ReplicaKmsKeyID: aws.String(replicaKey)},
		},
	}
	_, err := c.PutBucketReplication(ctx, &s3.PutBucketReplicationInput{
		Bucket: aws.String(source),
		ReplicationConfiguration: &s3types.ReplicationConfiguration{
			Role:  aws.String(s3ReplicationRole(t, append(s3ReplicationActions, "kms:Decrypt", "kms:GenerateDataKey", "kms:Encrypt")...)),
			Rules: []s3types.ReplicationRule{low, tagged},
		},
	})
	require.NoError(t, err)

	put := func(key, tagging, kmsKey string) string {
		input := &s3.PutObjectInput{Bucket: aws.String(source), Key: aws.String(key), Body: strings.NewReader("data")}
		if tagging != "" {
			input.Tagging = aws.String(tagging)
		}
		if kmsKey != "" {
			input.ServerSideEncryption = s3types.ServerSideEncryptionAwsKms
			input.SSEKMSKeyId = aws.String(kmsKey)
		}
		out, err := c.PutObject(ctx, input)
		require.NoError(t, err)
		return aws.ToString(out.VersionId)
	}
	headReplica := func(key string) *s3.HeadObjectOutput {
		out, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(dest), Key: aws.String(key)})
		require.NoError(t, err)
		return out
	}

	plain := put("plain.txt", "", "")
	assert.Equal(t, s3types.ReplicationStatusCompleted, awaitS3ReplicationStatus(t, c, source, "plain.txt", plain))
	assert.Equal(t, s3types.StorageClassStandardIa, headReplica("plain.txt").StorageClass)

	encrypted := put("encrypted.txt", "replicate=yes", sourceKey)
	assert.Equal(t, s3types.ReplicationStatusCompleted, awaitS3ReplicationStatus(t, c, source, "encrypted.txt", encrypted))
	replica := headReplica("encrypted.txt")
	assert.Equal(t, s3types.StorageClassOnezoneIa, replica.StorageClass)
	assert.Equal(t, s3types.ServerSideEncryptionAwsKms, replica.ServerSideEncryption)
	assert.Equal(t, replicaKey, aws.ToString(replica.SSEKMSKeyId))
	got, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(dest), Key: aws.String("encrypted.txt")})
	require.NoError(t, err)
	body, err := io.ReadAll(got.Body)
	require.NoError(t, err)
	_ = got.Body.Close()
	assert.Equal(t, "data", string(body))

	put("unselected-kms.txt", "", sourceKey)
	head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(source), Key: aws.String("unselected-kms.txt")})
	require.NoError(t, err)
	assert.Empty(t, head.ReplicationStatus)
}

// TestS3_PutBucketReplicationRules: PutBucketReplication needs versioning on
// the source bucket, and a Priority and DeleteMarkerReplication on a rule
// that filters.
func TestS3_PutBucketReplicationRules(t *testing.T) {
	t.Parallel()
	c := s3Client()
	dest := s3VersionedBucket(t, c, "repl-rules-dest", s3types.BucketVersioningStatusEnabled)
	unversioned := uniquename.New("repl-rules-unversioned")
	s3CreateBucket(t, c, unversioned)
	role := s3ReplicationRole(t, s3ReplicationActions...)
	put := func(bucket string, rule s3types.ReplicationRule) error {
		_, err := c.PutBucketReplication(ctx, &s3.PutBucketReplicationInput{
			Bucket:                   aws.String(bucket),
			ReplicationConfiguration: &s3types.ReplicationConfiguration{Role: aws.String(role), Rules: []s3types.ReplicationRule{rule}},
		})
		return err
	}
	requireS3ErrorStatus(t, put(unversioned, s3PrefixRule("", dest, 1, s3types.DeleteMarkerReplicationStatusDisabled)), "InvalidRequest", 400)

	versioned := s3VersionedBucket(t, c, "repl-rules-source", s3types.BucketVersioningStatusEnabled)
	noPriority := s3PrefixRule("", dest, 1, s3types.DeleteMarkerReplicationStatusDisabled)
	noPriority.Priority = nil
	requireS3ErrorStatus(t, put(versioned, noPriority), "InvalidRequest", 400)
	require.NoError(t, put(versioned, s3PrefixRule("", dest, 1, s3types.DeleteMarkerReplicationStatusDisabled)))
}

// TestS3Control_BatchReplication: an S3ReplicateObject job replicates objects
// written before the replication configuration, through that configuration
// and its role, annotations included, once the job's role may initiate
// replication. A version no rule selects fails SrcObjectNotEligible and keeps
// its status.
func TestS3Control_BatchReplication(t *testing.T) {
	t.Parallel()
	c := s3Client()
	replicate := &s3ctypes.JobOperation{S3ReplicateObject: &s3ctypes.S3ReplicateObjectOperation{}}
	configure := func(t *testing.T, source, dest, prefix string) func() {
		return func() {
			_, err := c.PutObjectAnnotation(ctx, &s3.PutObjectAnnotationInput{Bucket: aws.String(source), Key: aws.String("object.txt"),
				AnnotationName: aws.String("label"), AnnotationPayload: strings.NewReader("existing")})
			require.NoError(t, err)
			_, err = c.PutBucketReplication(ctx, &s3.PutBucketReplicationInput{
				Bucket: aws.String(source),
				ReplicationConfiguration: &s3types.ReplicationConfiguration{
					Role:  aws.String(s3ReplicationRole(t, s3ReplicationActions...)),
					Rules: []s3types.ReplicationRule{s3PrefixRule(prefix, dest, 1, s3types.DeleteMarkerReplicationStatusDisabled)},
				},
			})
			require.NoError(t, err)
		}
	}
	status := func(t *testing.T, bucket string) s3types.ReplicationStatus {
		head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("object.txt")})
		require.NoError(t, err)
		return head.ReplicationStatus
	}

	t.Run("existing object", func(t *testing.T) {
		t.Parallel()
		source := s3VersionedBucket(t, c, "batch-repl-source", s3types.BucketVersioningStatusEnabled)
		dest := s3VersionedBucket(t, c, "batch-repl-dest", s3types.BucketVersioningStatusEnabled)
		role := s3BatchRoleAllowing(t, uniquename.New("batch-repl"), "s3:InitiateReplication")
		jobID := s3BatchJobOver(t, source, role, replicate, configure(t, source, dest, "object"))
		job, row := s3BatchTaskRow(t, source, jobID)
		require.Equal(t, s3ctypes.JobStatusComplete, job.Status, "%v", job.FailureReasons)
		assert.Equal(t, source+",object.txt,,succeeded,200,,Successful", row)
		assert.Equal(t, s3types.ReplicationStatusCompleted, status(t, source))
		assert.Equal(t, s3types.ReplicationStatusReplica, status(t, dest))
		annotation, err := c.GetObjectAnnotation(ctx, &s3.GetObjectAnnotationInput{Bucket: aws.String(dest), Key: aws.String("object.txt"),
			AnnotationName: aws.String("label")})
		require.NoError(t, err)
		payload, err := io.ReadAll(annotation.AnnotationPayload)
		require.NoError(t, err)
		assert.Equal(t, "existing", string(payload))
	})
	t.Run("role may not initiate replication", func(t *testing.T) {
		t.Parallel()
		source := s3VersionedBucket(t, c, "batch-repl-denied", s3types.BucketVersioningStatusEnabled)
		dest := s3VersionedBucket(t, c, "batch-repl-denied-dest", s3types.BucketVersioningStatusEnabled)
		role := s3BatchRoleAllowing(t, uniquename.New("batch-repl-denied"), "s3:PutObjectTagging")
		jobID := s3BatchJobOver(t, source, role, replicate, configure(t, source, dest, "object"))
		_, row := s3BatchTaskRow(t, source, jobID)
		assert.True(t, strings.HasPrefix(row, source+",object.txt,,failed,403,InitiateReplicationNotPermitted,"), row)
		assert.Empty(t, status(t, source))
	})
	t.Run("not eligible", func(t *testing.T) {
		t.Parallel()
		source := s3VersionedBucket(t, c, "batch-repl-ineligible", s3types.BucketVersioningStatusEnabled)
		dest := s3VersionedBucket(t, c, "batch-repl-ineligible-dest", s3types.BucketVersioningStatusEnabled)
		role := s3BatchRoleAllowing(t, uniquename.New("batch-repl-ineligible"), "s3:InitiateReplication")
		jobID := s3BatchJobOver(t, source, role, replicate, configure(t, source, dest, "elsewhere/"))
		_, row := s3BatchTaskRow(t, source, jobID)
		assert.True(t, strings.HasPrefix(row, source+",object.txt,,failed,400,SrcObjectNotEligible,"), row)
		assert.Empty(t, status(t, source))
	})
}

// TestS3_ReplicationSyncsACLUpdates: an ACL change on a version that has
// replicated reaches its replica.
func TestS3_ReplicationSyncsACLUpdates(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := func(name string) string {
		b := uniquename.New(name)
		_, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(b), ObjectOwnership: s3types.ObjectOwnershipBucketOwnerPreferred})
		require.NoError(t, err)
		s3AllowPublicAccess(t, c, b)
		s3SetVersioning(t, c, b, s3types.BucketVersioningStatusEnabled)
		return b
	}
	source, dest := bucket("repl-acl-source"), bucket("repl-acl-dest")
	_, err := c.PutBucketReplication(ctx, &s3.PutBucketReplicationInput{
		Bucket: aws.String(source),
		ReplicationConfiguration: &s3types.ReplicationConfiguration{
			Role:  aws.String(s3ReplicationRole(t, s3ReplicationActions...)),
			Rules: []s3types.ReplicationRule{s3PrefixRule("", dest, 1, s3types.DeleteMarkerReplicationStatusDisabled)},
		},
	})
	require.NoError(t, err)
	put, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(source), Key: aws.String("object.txt"), Body: strings.NewReader("data")})
	require.NoError(t, err)
	require.Equal(t, s3types.ReplicationStatusCompleted, awaitS3ReplicationStatus(t, c, source, "object.txt", aws.ToString(put.VersionId)))

	_, err = c.PutObjectAcl(ctx, &s3.PutObjectAclInput{Bucket: aws.String(source), Key: aws.String("object.txt"), ACL: s3types.ObjectCannedACLAuthenticatedRead})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		acl, err := c.GetObjectAcl(ctx, &s3.GetObjectAclInput{Bucket: aws.String(dest), Key: aws.String("object.txt")})
		require.NoError(t, err)
		for _, grant := range acl.Grants {
			if grant.Grantee != nil && aws.ToString(grant.Grantee.URI) == "http://acs.amazonaws.com/groups/global/AuthenticatedUsers" {
				return true
			}
		}
		return false
	}, 30*time.Second, 50*time.Millisecond, "the ACL change never reached the replica")
}

// TestS3_ReplicationOwnerOverride: under AccessControlTranslation's owner
// override the replica carries the destination bucket owner's full-control
// ACL, not the source's grants; a role without
// s3:ObjectOwnerOverrideToBucketOwner fails the version unless the
// destination enforces bucket ownership.
func TestS3_ReplicationOwnerOverride(t *testing.T) {
	t.Parallel()
	c := s3Client()
	identity, err := stsClient().GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	require.NoError(t, err)
	account := aws.ToString(identity.Account)
	bucket := func(name string, ownership s3types.ObjectOwnership) string {
		b := uniquename.New(name)
		_, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(b), ObjectOwnership: ownership})
		require.NoError(t, err)
		s3AllowPublicAccess(t, c, b)
		s3SetVersioning(t, c, b, s3types.BucketVersioningStatusEnabled)
		return b
	}
	replicate := func(t *testing.T, dest s3types.ObjectOwnership, actions ...string) (source, destBucket string, status s3types.ReplicationStatus) {
		source, destBucket = bucket("repl-owner-source", s3types.ObjectOwnershipBucketOwnerPreferred), bucket("repl-owner-dest", dest)
		rule := s3PrefixRule("", destBucket, 1, s3types.DeleteMarkerReplicationStatusDisabled)
		rule.Destination.Account = aws.String(account)
		rule.Destination.AccessControlTranslation = &s3types.AccessControlTranslation{Owner: s3types.OwnerOverrideDestination}
		_, err := c.PutBucketReplication(ctx, &s3.PutBucketReplicationInput{
			Bucket:                   aws.String(source),
			ReplicationConfiguration: &s3types.ReplicationConfiguration{Role: aws.String(s3ReplicationRole(t, actions...)), Rules: []s3types.ReplicationRule{rule}},
		})
		require.NoError(t, err)
		put, err := c.PutObject(ctx, &s3.PutObjectInput{
			Bucket: aws.String(source), Key: aws.String("object.txt"), Body: strings.NewReader("data"), ACL: s3types.ObjectCannedACLAuthenticatedRead,
		})
		require.NoError(t, err)
		return source, destBucket, awaitS3ReplicationStatus(t, c, source, "object.txt", aws.ToString(put.VersionId))
	}

	t.Run("replica owned by the destination owner", func(t *testing.T) {
		t.Parallel()
		source, dest, status := replicate(t, s3types.ObjectOwnershipBucketOwnerPreferred, append(s3ReplicationActions, "s3:ObjectOwnerOverrideToBucketOwner")...)
		require.Equal(t, s3types.ReplicationStatusCompleted, status)
		config, err := c.GetBucketReplication(ctx, &s3.GetBucketReplicationInput{Bucket: aws.String(source)})
		require.NoError(t, err)
		destination := config.ReplicationConfiguration.Rules[0].Destination
		assert.Equal(t, account, aws.ToString(destination.Account))
		assert.Equal(t, s3types.OwnerOverrideDestination, destination.AccessControlTranslation.Owner)
		acl, err := c.GetObjectAcl(ctx, &s3.GetObjectAclInput{Bucket: aws.String(dest), Key: aws.String("object.txt")})
		require.NoError(t, err)
		assert.Equal(t, account, aws.ToString(acl.Owner.ID))
		require.Len(t, acl.Grants, 1)
		assert.Equal(t, account, aws.ToString(acl.Grants[0].Grantee.ID))
		assert.Equal(t, s3types.PermissionFullControl, acl.Grants[0].Permission)
	})
	t.Run("override not permitted", func(t *testing.T) {
		t.Parallel()
		_, dest, status := replicate(t, s3types.ObjectOwnershipBucketOwnerPreferred, s3ReplicationActions...)
		assert.Equal(t, s3types.ReplicationStatusFailed, status)
		_, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(dest), Key: aws.String("object.txt")})
		require.Error(t, err)
	})
	t.Run("destination enforces bucket ownership", func(t *testing.T) {
		t.Parallel()
		_, _, status := replicate(t, s3types.ObjectOwnershipBucketOwnerEnforced, s3ReplicationActions...)
		assert.Equal(t, s3types.ReplicationStatusCompleted, status)
	})
}

// TestS3_ReplicaModificationSync sets up two-way replication with replica
// modification sync on both rules: a tag change on the source reaches the
// replica, and a tag change on the replica comes back to the source.
func TestS3_ReplicaModificationSync(t *testing.T) {
	t.Parallel()
	c := s3Client()
	bucket := func(name string) string {
		b := uniquename.New(name)
		s3CreateBucket(t, c, b)
		s3SetVersioning(t, c, b, s3types.BucketVersioningStatusEnabled)
		return b
	}
	source, dest := bucket("repl-sync-source"), bucket("repl-sync-dest")
	role := s3ReplicationRole(t, s3ReplicationActions...)
	for from, to := range map[string]string{source: dest, dest: source} {
		rule := s3PrefixRule("", to, 1, s3types.DeleteMarkerReplicationStatusDisabled)
		rule.SourceSelectionCriteria = &s3types.SourceSelectionCriteria{
			ReplicaModifications: &s3types.ReplicaModifications{Status: s3types.ReplicaModificationsStatusEnabled},
		}
		_, err := c.PutBucketReplication(ctx, &s3.PutBucketReplicationInput{Bucket: aws.String(from),
			ReplicationConfiguration: &s3types.ReplicationConfiguration{Role: aws.String(role), Rules: []s3types.ReplicationRule{rule}}})
		require.NoError(t, err)
	}
	put, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(source), Key: aws.String("shared.txt"), Body: strings.NewReader("data")})
	require.NoError(t, err)
	versionID := aws.ToString(put.VersionId)
	require.Equal(t, s3types.ReplicationStatusCompleted, awaitS3ReplicationStatus(t, c, source, "shared.txt", versionID))

	tagged := func(bucket, value string) func() bool {
		return func() bool {
			out, err := c.GetObjectTagging(ctx, &s3.GetObjectTaggingInput{Bucket: aws.String(bucket), Key: aws.String("shared.txt"),
				VersionId: aws.String(versionID)})
			require.NoError(t, err)
			return len(out.TagSet) == 1 && aws.ToString(out.TagSet[0].Value) == value
		}
	}
	setTag := func(bucket, value string) {
		_, err := c.PutObjectTagging(ctx, &s3.PutObjectTaggingInput{Bucket: aws.String(bucket), Key: aws.String("shared.txt"),
			VersionId: aws.String(versionID), Tagging: &s3types.Tagging{TagSet: []s3types.Tag{{Key: aws.String("stage"), Value: aws.String(value)}}}})
		require.NoError(t, err)
	}
	setTag(source, "draft")
	require.Eventually(t, tagged(dest, "draft"), 30*time.Second, 50*time.Millisecond, "the source's tag change never reached the replica")
	setTag(dest, "final")
	require.Eventually(t, tagged(source, "final"), 30*time.Second, 50*time.Millisecond, "the replica's tag change never came back to the source")

	head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(dest), Key: aws.String("shared.txt")})
	require.NoError(t, err)
	assert.Equal(t, s3types.ReplicationStatusReplica, head.ReplicationStatus)
	stored, err := c.GetBucketReplication(ctx, &s3.GetBucketReplicationInput{Bucket: aws.String(dest)})
	require.NoError(t, err)
	assert.Equal(t, s3types.ReplicaModificationsStatusEnabled,
		stored.ReplicationConfiguration.Rules[0].SourceSelectionCriteria.ReplicaModifications.Status)
}

// s3ReplicationMetric reads one S3 Replication metric of a rule over
// [from, to): the largest Maximum, and the summed Sum and SampleCount, of its
// one-minute datapoints.
func s3ReplicationMetric(t *testing.T, name, source, dest, rule string, from, to time.Time) (maximum, sum, samples float64) {
	t.Helper()
	out, err := cloudwatchClient().GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
		Namespace: aws.String("AWS/S3"), MetricName: aws.String(name),
		Dimensions: []cwtypes.Dimension{
			{Name: aws.String("SourceBucket"), Value: aws.String(source)},
			{Name: aws.String("DestinationBucket"), Value: aws.String(dest)},
			{Name: aws.String("RuleId"), Value: aws.String(rule)},
		},
		StartTime: aws.Time(from), EndTime: aws.Time(to), Period: aws.Int32(60),
		Statistics: []cwtypes.Statistic{cwtypes.StatisticMaximum, cwtypes.StatisticSum, cwtypes.StatisticSampleCount},
	})
	require.NoError(t, err)
	require.NotEmpty(t, out.Datapoints, "S3 publishes %s for rule %s", name, rule)
	for _, point := range out.Datapoints {
		maximum = max(maximum, aws.ToFloat64(point.Maximum))
		sum += aws.ToFloat64(point.Sum)
		samples += aws.ToFloat64(point.SampleCount)
	}
	return maximum, sum, samples
}

// TestS3_ReplicationMetrics: rules with S3 Replication metrics on publish, in
// AWS/S3 under SourceBucket, DestinationBucket and RuleId, the operations and
// bytes pending while a version replicates, the replication latency, and one
// OperationsFailedReplication sample per operation, 1 for the destination
// that refused the version and 0 for the one that took it.
func TestS3_ReplicationMetrics(t *testing.T) {
	t.Parallel()
	c := s3Client()
	from := time.Now().UTC().Truncate(time.Minute)
	source := s3VersionedBucket(t, c, "repl-metrics-source", s3types.BucketVersioningStatusEnabled)
	dest := s3VersionedBucket(t, c, "repl-metrics-dest", s3types.BucketVersioningStatusEnabled)
	unversioned := s3VersionedBucket(t, c, "repl-metrics-suspended", s3types.BucketVersioningStatusEnabled)
	took := s3PrefixRule("", dest, 2, s3types.DeleteMarkerReplicationStatusDisabled)
	refused := s3PrefixRule("", unversioned, 1, s3types.DeleteMarkerReplicationStatusDisabled)
	for _, rule := range []*s3types.ReplicationRule{&took, &refused} {
		rule.Destination.Metrics = &s3types.Metrics{Status: s3types.MetricsStatusEnabled,
			EventThreshold: &s3types.ReplicationTimeValue{Minutes: aws.Int32(15)}}
	}
	_, err := c.PutBucketReplication(ctx, &s3.PutBucketReplicationInput{
		Bucket: aws.String(source),
		ReplicationConfiguration: &s3types.ReplicationConfiguration{
			Role: aws.String(s3ReplicationRole(t, s3ReplicationActions...)), Rules: []s3types.ReplicationRule{took, refused},
		},
	})
	require.NoError(t, err)
	s3SetVersioning(t, c, unversioned, s3types.BucketVersioningStatusSuspended)
	put, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(source), Key: aws.String("object.txt"), Body: strings.NewReader("12345")})
	require.NoError(t, err)
	require.Equal(t, s3types.ReplicationStatusFailed, awaitS3ReplicationStatus(t, c, source, "object.txt", aws.ToString(put.VersionId)))
	to := time.Now().UTC().Truncate(time.Minute).Add(time.Minute)

	pending, _, _ := s3ReplicationMetric(t, "OperationsPendingReplication", source, dest, aws.ToString(took.ID), from, to)
	assert.Equal(t, 1.0, pending, "the version was pending while it replicated")
	bytes, _, _ := s3ReplicationMetric(t, "BytesPendingReplication", source, dest, aws.ToString(took.ID), from, to)
	assert.Equal(t, 5.0, bytes)
	latency, _, _ := s3ReplicationMetric(t, "ReplicationLatency", source, dest, aws.ToString(took.ID), from, to)
	assert.GreaterOrEqual(t, latency, 0.0)
	_, failed, operations := s3ReplicationMetric(t, "OperationsFailedReplication", source, dest, aws.ToString(took.ID), from, to)
	assert.Equal(t, 0.0, failed)
	assert.Equal(t, 1.0, operations)
	_, failed, operations = s3ReplicationMetric(t, "OperationsFailedReplication", source, unversioned, aws.ToString(refused.ID), from, to)
	assert.Equal(t, 1.0, failed, "the destination whose versioning was suspended refused the version")
	assert.Equal(t, 1.0, operations)
}
