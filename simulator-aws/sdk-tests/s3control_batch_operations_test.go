package aws_sdk_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"hash/crc32"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/s3control"
	s3ctypes "github.com/aws/aws-sdk-go-v2/service/s3control/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// s3BatchRoleAllowing creates a Batch Operations role that may also perform
// actions on every resource.
func s3BatchRoleAllowing(t *testing.T, name string, actions ...string) string {
	t.Helper()
	roleArn := s3BatchRole(t, name)
	quoted, err := json.Marshal(actions)
	require.NoError(t, err)
	ic := iamClient()
	_, err = ic.PutRolePolicy(ctx, &iam.PutRolePolicyInput{
		RoleName: aws.String(name), PolicyName: aws.String("operation"),
		PolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":` + string(quoted) + `,"Resource":"*"}]}`),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = ic.DeleteRolePolicy(ctx, &iam.DeleteRolePolicyInput{RoleName: aws.String(name), PolicyName: aws.String("operation")})
	})
	return roleArn
}

// s3BatchTaskRow runs the job to its end and returns the completion report's
// one row.
func s3BatchTaskRow(t *testing.T, bucket, jobID string) (*s3ctypes.JobDescriptor, string) {
	t.Helper()
	job := awaitS3BatchJob(t, s3ControlClient(), jobID, s3BatchJobSettled)
	var rows []string
	for _, results := range s3BatchCompletionReport(t, s3Client(), bucket, "reports/job-"+jobID) {
		rows = append(rows, results.rows...)
	}
	require.Len(t, rows, 1)
	return job, rows[0]
}

// TestS3Control_BatchPutObjectAcl: a Replace access control list task calls
// PutObjectAcl as the job's role, with the operation's canned ACL or its
// access control list, so a role without s3:PutObjectAcl fails the task.
func TestS3Control_BatchPutObjectAcl(t *testing.T) {
	t.Parallel()
	s3c := s3Client()
	newBucket := func(t *testing.T) string {
		bucket := uniquename.New("batch-acl")
		_, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket), ObjectOwnership: s3types.ObjectOwnershipBucketOwnerPreferred})
		require.NoError(t, err)
		s3AllowPublicAccess(t, s3c, bucket)
		return bucket
	}
	owner := func(t *testing.T, bucket string) string {
		acl, err := s3c.GetObjectAcl(ctx, &s3.GetObjectAclInput{Bucket: aws.String(bucket), Key: aws.String("object.txt")})
		require.NoError(t, err)
		return aws.ToString(acl.Owner.ID)
	}

	t.Run("canned", func(t *testing.T) {
		t.Parallel()
		bucket := newBucket(t)
		role := s3BatchRoleAllowing(t, uniquename.New("batch-acl-canned"), "s3:PutObjectAcl", "s3:PutObjectVersionAcl")
		jobID := s3BatchJobOver(t, bucket, role, &s3ctypes.JobOperation{S3PutObjectAcl: &s3ctypes.S3SetObjectAclOperation{
			AccessControlPolicy: &s3ctypes.S3AccessControlPolicy{CannedAccessControlList: s3ctypes.S3CannedAccessControlListAuthenticatedRead},
		}})
		job, row := s3BatchTaskRow(t, bucket, jobID)
		require.Equal(t, s3ctypes.JobStatusComplete, job.Status, "%v", job.FailureReasons)
		assert.Equal(t, bucket+",object.txt,,succeeded,200,,Successful", row)
		acl, err := s3c.GetObjectAcl(ctx, &s3.GetObjectAclInput{Bucket: aws.String(bucket), Key: aws.String("object.txt")})
		require.NoError(t, err)
		var groups []string
		for _, grant := range acl.Grants {
			if grant.Grantee.Type == s3types.TypeGroup {
				groups = append(groups, aws.ToString(grant.Grantee.URI)+" "+string(grant.Permission))
			}
		}
		assert.Equal(t, []string{"http://acs.amazonaws.com/groups/global/AuthenticatedUsers READ"}, groups)
	})
	t.Run("access control list", func(t *testing.T) {
		t.Parallel()
		bucket := newBucket(t)
		role := s3BatchRoleAllowing(t, uniquename.New("batch-acl-list"), "s3:PutObjectAcl", "s3:PutObjectVersionAcl")
		_, err := s3c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("object.txt"), Body: strings.NewReader("data")})
		require.NoError(t, err)
		ownerID := owner(t, bucket)
		jobID := s3BatchJobOver(t, bucket, role, &s3ctypes.JobOperation{S3PutObjectAcl: &s3ctypes.S3SetObjectAclOperation{
			AccessControlPolicy: &s3ctypes.S3AccessControlPolicy{AccessControlList: &s3ctypes.S3AccessControlList{
				Owner: &s3ctypes.S3ObjectOwner{ID: aws.String(ownerID)},
				Grants: []s3ctypes.S3Grant{
					{Grantee: &s3ctypes.S3Grantee{TypeIdentifier: s3ctypes.S3GranteeTypeIdentifierCanonical, Identifier: aws.String(ownerID)},
						Permission: s3ctypes.S3PermissionFullControl},
					{Grantee: &s3ctypes.S3Grantee{TypeIdentifier: s3ctypes.S3GranteeTypeIdentifierGroup,
						Identifier: aws.String("http://acs.amazonaws.com/groups/s3/LogDelivery")}, Permission: s3ctypes.S3PermissionReadAcp},
				},
			}},
		}})
		job, row := s3BatchTaskRow(t, bucket, jobID)
		require.Equal(t, s3ctypes.JobStatusComplete, job.Status, "%v", job.FailureReasons)
		assert.Equal(t, bucket+",object.txt,,succeeded,200,,Successful", row)
		acl, err := s3c.GetObjectAcl(ctx, &s3.GetObjectAclInput{Bucket: aws.String(bucket), Key: aws.String("object.txt")})
		require.NoError(t, err)
		require.Len(t, acl.Grants, 2)
		assert.Equal(t, ownerID, aws.ToString(acl.Grants[0].Grantee.ID))
		assert.Equal(t, s3types.PermissionFullControl, acl.Grants[0].Permission)
		assert.Equal(t, "http://acs.amazonaws.com/groups/s3/LogDelivery", aws.ToString(acl.Grants[1].Grantee.URI))
		assert.Equal(t, s3types.PermissionReadAcp, acl.Grants[1].Permission)
	})
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		bucket := newBucket(t)
		jobID := s3BatchJobOver(t, bucket, s3BatchRole(t, uniquename.New("batch-acl-refused")), &s3ctypes.JobOperation{
			S3PutObjectAcl: &s3ctypes.S3SetObjectAclOperation{
				AccessControlPolicy: &s3ctypes.S3AccessControlPolicy{CannedAccessControlList: s3ctypes.S3CannedAccessControlListPublicRead},
			}})
		job, row := s3BatchTaskRow(t, bucket, jobID)
		assert.Equal(t, s3ctypes.JobStatusFailed, job.Status)
		assert.True(t, strings.HasPrefix(row, bucket+",object.txt,,failed,403,AccessDenied,"), row)
	})
}

// TestS3Control_BatchInitiateRestoreObject: a Restore task calls RestoreObject
// as the job's role, for ExpirationInDays at the operation's retrieval tier.
func TestS3Control_BatchInitiateRestoreObject(t *testing.T) {
	t.Parallel()
	s3c := s3Client()
	archived := func(t *testing.T, bucket string) func() {
		return func() {
			_, err := s3c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("object.txt"),
				Body: strings.NewReader("archived"), StorageClass: s3types.StorageClassGlacier})
			require.NoError(t, err)
		}
	}

	t.Run("restore", func(t *testing.T) {
		t.Parallel()
		bucket := s3SSEBucket(t, "batch-restore")
		role := s3BatchRoleAllowing(t, uniquename.New("batch-restore"), "s3:RestoreObject")
		jobID := s3BatchJobOver(t, bucket, role, &s3ctypes.JobOperation{S3InitiateRestoreObject: &s3ctypes.S3InitiateRestoreObjectOperation{
			ExpirationInDays: aws.Int32(3), GlacierJobTier: s3ctypes.S3GlacierJobTierBulk,
		}}, archived(t, bucket))
		job, row := s3BatchTaskRow(t, bucket, jobID)
		require.Equal(t, s3ctypes.JobStatusComplete, job.Status, "%v", job.FailureReasons)
		assert.Equal(t, bucket+",object.txt,,succeeded,200,,Successful", row)
		head, err := s3c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("object.txt")})
		require.NoError(t, err)
		assert.Contains(t, aws.ToString(head.Restore), `ongoing-request=`)
	})
	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		bucket := s3SSEBucket(t, "batch-restore-refused")
		jobID := s3BatchJobOver(t, bucket, s3BatchRole(t, uniquename.New("batch-restore-refused")), &s3ctypes.JobOperation{
			S3InitiateRestoreObject: &s3ctypes.S3InitiateRestoreObjectOperation{ExpirationInDays: aws.Int32(1)},
		}, archived(t, bucket))
		job, row := s3BatchTaskRow(t, bucket, jobID)
		assert.Equal(t, s3ctypes.JobStatusFailed, job.Status)
		assert.True(t, strings.HasPrefix(row, bucket+",object.txt,,failed,403,AccessDenied,"), row)
		head, err := s3c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("object.txt")})
		require.NoError(t, err)
		assert.Nil(t, head.Restore)
	})
}

// TestS3Control_BatchUpdateObjectEncryption: an Update object encryption task
// calls UpdateObjectEncryption as the job's role, which reaches AWS KMS with
// the role's permissions to use the key.
func TestS3Control_BatchUpdateObjectEncryption(t *testing.T) {
	t.Parallel()
	s3c := s3Client()
	operation := func(keyArn string) *s3ctypes.JobOperation {
		return &s3ctypes.JobOperation{S3UpdateObjectEncryption: &s3ctypes.S3UpdateObjectEncryptionOperation{
			ObjectEncryption: &s3ctypes.ObjectEncryption{SSEKMS: &s3ctypes.S3UpdateObjectEncryptionSSEKMS{
				KMSKeyArn: aws.String(keyArn), BucketKeyEnabled: aws.Bool(true),
			}},
		}}
	}

	t.Run("update", func(t *testing.T) {
		t.Parallel()
		bucket := s3SSEBucket(t, "batch-encrypt")
		keyArn := s3SSEKey(t)
		role := s3BatchRoleAllowing(t, uniquename.New("batch-encrypt"),
			"s3:UpdateObjectEncryption", "kms:Decrypt", "kms:GenerateDataKey", "kms:Encrypt", "kms:ReEncrypt*")
		jobID := s3BatchJobOver(t, bucket, role, operation(keyArn))
		job, row := s3BatchTaskRow(t, bucket, jobID)
		require.Equal(t, s3ctypes.JobStatusComplete, job.Status, "%v", job.FailureReasons)
		assert.Equal(t, bucket+",object.txt,,succeeded,200,,Successful", row)
		head, err := s3c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("object.txt")})
		require.NoError(t, err)
		assert.Equal(t, s3types.ServerSideEncryptionAwsKms, head.ServerSideEncryption)
		assert.Equal(t, keyArn, aws.ToString(head.SSEKMSKeyId))
		assert.True(t, aws.ToBool(head.BucketKeyEnabled))
	})
	t.Run("without the key", func(t *testing.T) {
		t.Parallel()
		bucket := s3SSEBucket(t, "batch-encrypt-nokey")
		role := s3BatchRoleAllowing(t, uniquename.New("batch-encrypt-nokey"), "s3:UpdateObjectEncryption")
		jobID := s3BatchJobOver(t, bucket, role, operation(s3SSEKey(t)))
		job, row := s3BatchTaskRow(t, bucket, jobID)
		assert.Equal(t, s3ctypes.JobStatusFailed, job.Status)
		assert.True(t, strings.HasPrefix(row, bucket+",object.txt,,failed,403,"), row)
		head, err := s3c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("object.txt")})
		require.NoError(t, err)
		assert.Equal(t, s3types.ServerSideEncryptionAes256, head.ServerSideEncryption)
	})
}

// TestS3Control_BatchComputeObjectChecksum: a Compute checksum task reads the
// object as the job's role and records its checksum in the completion report,
// as a JSON result that escapes = as \u003d; a composite checksum covers the
// parts the object was uploaded in.
func TestS3Control_BatchComputeObjectChecksum(t *testing.T) {
	t.Parallel()
	s3c := s3Client()
	type result struct {
		Base64    string `json:"checksum_base64"`
		ETag      string `json:"etag"`
		Algorithm string `json:"checksumAlgorithm"`
		Type      string `json:"checksumType"`
		Hex       string `json:"checksum_hex"`
	}
	reported := func(t *testing.T, bucket, row string) result {
		prefix := bucket + ",object.txt,,succeeded,200,,"
		require.True(t, strings.HasPrefix(row, prefix), row)
		message := strings.TrimPrefix(row, prefix)
		require.True(t, strings.HasPrefix(message, `"`) && strings.HasSuffix(message, `"`), message)
		message = strings.ReplaceAll(message[1:len(message)-1], `""`, `"`)
		assert.NotContains(t, message, "=")
		var out result
		require.NoError(t, json.Unmarshal([]byte(message), &out), message)
		return out
	}
	operation := func(algorithm s3ctypes.ComputeObjectChecksumAlgorithm, kind s3ctypes.ComputeObjectChecksumType) *s3ctypes.JobOperation {
		return &s3ctypes.JobOperation{S3ComputeObjectChecksum: &s3ctypes.S3ComputeObjectChecksumOperation{
			ChecksumAlgorithm: algorithm, ChecksumType: kind,
		}}
	}

	t.Run("full object", func(t *testing.T) {
		t.Parallel()
		bucket := s3SSEBucket(t, "batch-checksum")
		jobID := s3BatchJobOver(t, bucket, s3BatchRole(t, uniquename.New("batch-checksum")),
			operation(s3ctypes.ComputeObjectChecksumAlgorithmCrc32, s3ctypes.ComputeObjectChecksumTypeFullObject))
		job, row := s3BatchTaskRow(t, bucket, jobID)
		require.Equal(t, s3ctypes.JobStatusComplete, job.Status, "%v", job.FailureReasons)
		got := reported(t, bucket, row)
		digest := binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE([]byte("data")))
		head, err := s3c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("object.txt")})
		require.NoError(t, err)
		assert.Equal(t, result{
			Base64: base64.StdEncoding.EncodeToString(digest), ETag: strings.Trim(aws.ToString(head.ETag), `"`),
			Algorithm: "CRC32", Type: "FULL_OBJECT", Hex: strings.ToUpper(hex.EncodeToString(digest)),
		}, got)
	})
	t.Run("composite over parts", func(t *testing.T) {
		t.Parallel()
		bucket := s3SSEBucket(t, "batch-checksum-parts")
		parts := [][]byte{bytes.Repeat([]byte("a"), 5<<20), []byte("tail")}
		jobID := s3BatchJobOver(t, bucket, s3BatchRole(t, uniquename.New("batch-checksum-parts")),
			operation(s3ctypes.ComputeObjectChecksumAlgorithmSha256, s3ctypes.ComputeObjectChecksumTypeComposite), func() {
				upload, err := s3c.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("object.txt")})
				require.NoError(t, err)
				var completed []s3types.CompletedPart
				for i, part := range parts {
					out, err := s3c.UploadPart(ctx, &s3.UploadPartInput{Bucket: aws.String(bucket), Key: aws.String("object.txt"),
						UploadId: upload.UploadId, PartNumber: aws.Int32(int32(i + 1)), Body: bytes.NewReader(part)})
					require.NoError(t, err)
					completed = append(completed, s3types.CompletedPart{ETag: out.ETag, PartNumber: aws.Int32(int32(i + 1))})
				}
				_, err = s3c.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{Bucket: aws.String(bucket), Key: aws.String("object.txt"),
					UploadId: upload.UploadId, MultipartUpload: &s3types.CompletedMultipartUpload{Parts: completed}})
				require.NoError(t, err)
			})
		job, row := s3BatchTaskRow(t, bucket, jobID)
		require.Equal(t, s3ctypes.JobStatusComplete, job.Status, "%v", job.FailureReasons)
		got := reported(t, bucket, row)
		composite := sha256.New()
		for _, part := range parts {
			digest := sha256.Sum256(part)
			composite.Write(digest[:])
		}
		digest := composite.Sum(nil)
		assert.Equal(t, base64.StdEncoding.EncodeToString(digest)+"-2", got.Base64)
		assert.Equal(t, strings.ToUpper(hex.EncodeToString(digest))+"-2", got.Hex)
		assert.Equal(t, "COMPOSITE", got.Type)
		assert.True(t, strings.HasSuffix(got.ETag, "-2"), got.ETag)
	})
	t.Run("refused read", func(t *testing.T) {
		t.Parallel()
		bucket := s3SSEBucket(t, "batch-checksum-refused")
		roleName := uniquename.New("batch-checksum-refused")
		role := s3BatchRole(t, roleName)
		_, err := iamClient().PutRolePolicy(ctx, &iam.PutRolePolicyInput{
			RoleName: aws.String(roleName), PolicyName: aws.String("deny-read"),
			PolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Action":"s3:GetObject",` +
				`"Resource":"arn:aws:s3:::` + bucket + `/object.txt"}]}`),
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = iamClient().DeleteRolePolicy(ctx, &iam.DeleteRolePolicyInput{RoleName: aws.String(roleName), PolicyName: aws.String("deny-read")})
		})
		jobID := s3BatchJobOver(t, bucket, role, operation(s3ctypes.ComputeObjectChecksumAlgorithmCrc32c, ""))
		job, row := s3BatchTaskRow(t, bucket, jobID)
		assert.Equal(t, s3ctypes.JobStatusFailed, job.Status)
		assert.True(t, strings.HasPrefix(row, bucket+`,object.txt,,failed,200,PermanentFailure,"error details: {""failureMessage"":""Task `), row)
		assert.True(t, strings.HasSuffix(row, `""errorCode"": ""403""}"`), row)
	})
	t.Run("CRC64NVME is full object only", func(t *testing.T) {
		t.Parallel()
		bucket := s3SSEBucket(t, "batch-checksum-invalid")
		_, err := s3ControlClient().CreateJob(ctx, &s3control.CreateJobInput{
			AccountId: aws.String(s3ObjectLambdaAccount), ClientRequestToken: aws.String(uniquename.New("batch-checksum-token")),
			Priority: aws.Int32(10), RoleArn: aws.String(s3BatchRole(t, uniquename.New("batch-checksum-invalid"))),
			Operation: operation(s3ctypes.ComputeObjectChecksumAlgorithmCrc64nvme, s3ctypes.ComputeObjectChecksumTypeComposite),
			Report:    &s3ctypes.JobReport{Enabled: false},
			Manifest: &s3ctypes.JobManifest{
				Spec: &s3ctypes.JobManifestSpec{Format: s3ctypes.JobManifestFormatS3BatchOperationsCsv20180820,
					Fields: []s3ctypes.JobManifestFieldName{s3ctypes.JobManifestFieldNameBucket, s3ctypes.JobManifestFieldNameKey}},
				Location: &s3ctypes.JobManifestLocation{ObjectArn: aws.String("arn:aws:s3:::" + bucket + "/manifest.csv"), ETag: aws.String("etag")},
			},
		})
		requireS3ErrorStatus(t, err, "InvalidRequest", 400)
	})
}
