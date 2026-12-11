package aws_sdk_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/s3control"
	s3ctypes "github.com/aws/aws-sdk-go-v2/service/s3control/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// s3BatchJobOver writes one object and a manifest listing it into bucket and
// creates a job that applies operation to it as roleArn, reporting every task
// under "reports".
func s3BatchJobOver(t *testing.T, bucket, roleArn string, operation *s3ctypes.JobOperation, prepare ...func()) string {
	t.Helper()
	s3c := s3Client()
	_, err := s3c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("object.txt"), Body: strings.NewReader("data")})
	require.NoError(t, err)
	for _, step := range prepare {
		step()
	}
	manifest, err := s3c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("manifest.csv"),
		Body: strings.NewReader(bucket + ",object.txt\n")})
	require.NoError(t, err)
	created, err := s3ControlClient().CreateJob(ctx, &s3control.CreateJobInput{
		AccountId: aws.String(s3ObjectLambdaAccount), ClientRequestToken: aws.String(uniquename.New("batch-role-token")),
		Priority: aws.Int32(10), RoleArn: aws.String(roleArn), ConfirmationRequired: aws.Bool(false),
		Operation: operation,
		Report: &s3ctypes.JobReport{
			Enabled: true, Bucket: aws.String("arn:aws:s3:::" + bucket), Prefix: aws.String("reports"),
			Format: s3ctypes.JobReportFormatReportCsv20180820, ReportScope: s3ctypes.JobReportScopeAllTasks,
		},
		Manifest: &s3ctypes.JobManifest{
			Spec: &s3ctypes.JobManifestSpec{
				Format: s3ctypes.JobManifestFormatS3BatchOperationsCsv20180820,
				Fields: []s3ctypes.JobManifestFieldName{s3ctypes.JobManifestFieldNameBucket, s3ctypes.JobManifestFieldNameKey},
			},
			Location: &s3ctypes.JobManifestLocation{
				ObjectArn: aws.String(fmt.Sprintf("arn:aws:s3:::%s/manifest.csv", bucket)), ETag: manifest.ETag,
			},
		},
	})
	require.NoError(t, err)
	return aws.ToString(created.JobId)
}

// TestS3Control_BatchJobRunsAsItsRole: Batch Operations reads the manifest,
// performs each task and writes the report as the job's role, so a task the
// role may not perform fails with Amazon S3's refusal in the report, and a
// copy into a bucket whose default encryption names an AWS KMS key is
// encrypted under that key with the role's permission to use it.
func TestS3Control_BatchJobRunsAsItsRole(t *testing.T) {
	t.Parallel()
	sc := s3ControlClient()
	s3c := s3Client()
	ic := iamClient()

	t.Run("refused", func(t *testing.T) {
		t.Parallel()
		bucket := s3SSEBucket(t, "batch-role-refused")
		roleName := uniquename.New("batch-no-tagging")
		roleArn := s3BatchRole(t, roleName)
		_, err := ic.PutRolePolicy(ctx, &iam.PutRolePolicyInput{
			RoleName: aws.String(roleName), PolicyName: aws.String("batch-operations"),
			PolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
				`"Action":["s3:GetObject","s3:GetObjectVersion","s3:PutObject"],"Resource":"*"}]}`),
		})
		require.NoError(t, err)
		jobID := s3BatchJobOver(t, bucket, roleArn, &s3ctypes.JobOperation{S3PutObjectTagging: &s3ctypes.S3SetObjectTaggingOperation{
			TagSet: []s3ctypes.S3Tag{{Key: aws.String("reviewed"), Value: aws.String("yes")}},
		}})
		settled := awaitS3BatchJob(t, sc, jobID, s3BatchJobSettled)
		assert.Equal(t, s3ctypes.JobStatusFailed, settled.Status)
		report := s3BatchCompletionReport(t, s3c, bucket, "reports/job-"+jobID)
		require.Len(t, report, 1)
		require.Len(t, report[0].rows, 1)
		assert.True(t, strings.HasPrefix(report[0].rows[0], bucket+",object.txt,,failed,403,AccessDenied,"), report[0].rows[0])
		tags, err := s3c.GetObjectTagging(ctx, &s3.GetObjectTaggingInput{Bucket: aws.String(bucket), Key: aws.String("object.txt")})
		require.NoError(t, err)
		assert.Empty(t, tags.TagSet)
	})

	t.Run("copy into an SSE-KMS bucket", func(t *testing.T) {
		t.Parallel()
		source := s3SSEBucket(t, "batch-role-source")
		target := s3SSEBucket(t, "batch-role-target")
		keyArn := s3SSEKey(t)
		_, err := s3c.PutBucketEncryption(ctx, &s3.PutBucketEncryptionInput{
			Bucket: aws.String(target),
			ServerSideEncryptionConfiguration: &s3types.ServerSideEncryptionConfiguration{Rules: []s3types.ServerSideEncryptionRule{{
				ApplyServerSideEncryptionByDefault: &s3types.ServerSideEncryptionByDefault{
					SSEAlgorithm: s3types.ServerSideEncryptionAwsKms, KMSMasterKeyID: aws.String(keyArn),
				},
			}}},
		})
		require.NoError(t, err)
		roleName := uniquename.New("batch-copy-kms")
		roleArn := s3BatchRole(t, roleName)
		_, err = ic.PutRolePolicy(ctx, &iam.PutRolePolicyInput{
			RoleName: aws.String(roleName), PolicyName: aws.String("kms"),
			PolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow",` +
				`"Action":["kms:GenerateDataKey","kms:Decrypt"],"Resource":"` + keyArn + `"}]}`),
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = ic.DeleteRolePolicy(ctx, &iam.DeleteRolePolicyInput{RoleName: aws.String(roleName), PolicyName: aws.String("kms")})
		})
		jobID := s3BatchJobOver(t, source, roleArn, &s3ctypes.JobOperation{S3PutObjectCopy: &s3ctypes.S3CopyObjectOperation{
			TargetResource: aws.String("arn:aws:s3:::" + target),
		}})
		settled := awaitS3BatchJob(t, sc, jobID, s3BatchJobSettled)
		require.Equal(t, s3ctypes.JobStatusComplete, settled.Status, "failure reasons: %v", settled.FailureReasons)
		head, err := s3c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(target), Key: aws.String("object.txt")})
		require.NoError(t, err)
		assert.Equal(t, s3types.ServerSideEncryptionAwsKms, head.ServerSideEncryption)
		assert.Equal(t, keyArn, aws.ToString(head.SSEKMSKeyId))
	})
}

// TestS3Control_BatchJobInvokesLambdaAsItsRole: a LambdaInvoke task calls
// Lambda's Invoke API as the job's role, so a role without
// lambda:InvokeFunction fails the task with Lambda's refusal.
func TestS3Control_BatchJobInvokesLambdaAsItsRole(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("batch-role-lambda")
	_, err := s3Client().CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	lc := lambdaClient()
	function, err := lc.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName:  aws.String(uniquename.New("batch-role-lambda-fn")),
		Role:          aws.String(serviceRole(t, "lambda.amazonaws.com")),
		PackageType:   lambdatypes.PackageTypeImage,
		Code:          &lambdatypes.FunctionCode{ImageUri: aws.String(lambdaHandlerImageName)},
		Architectures: nativeLambdaArchitectures(),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = lc.DeleteFunction(ctx, &lambda.DeleteFunctionInput{FunctionName: function.FunctionName})
	})
	roleArn := createServiceRole(t, uniquename.New("batch-role-no-invoke"), "batchoperations.s3.amazonaws.com",
		"s3:GetObject", "s3:GetObjectVersion", "s3:PutObject")

	jobID := s3BatchJobOver(t, bucket, roleArn, &s3ctypes.JobOperation{
		LambdaInvoke: &s3ctypes.LambdaInvokeOperation{FunctionArn: function.FunctionArn},
	})
	job := awaitS3BatchJob(t, s3ControlClient(), jobID, s3BatchJobSettled)
	require.NotNil(t, job.ProgressSummary)
	assert.Equal(t, int64(1), aws.ToInt64(job.ProgressSummary.NumberOfTasksFailed))
	var failed []string
	for _, results := range s3BatchCompletionReport(t, s3Client(), bucket, "reports/job-"+jobID) {
		if results.status == "failed" {
			failed = results.rows
		}
	}
	require.Len(t, failed, 1)
	assert.True(t, strings.HasPrefix(failed[0], bucket+",object.txt,,failed,403,PermanentFailure,AccessDeniedException:"), failed[0])
}

// TestS3Control_BatchCopyCarriesItsSettings: an S3PutObjectCopy operation's
// TargetKeyPrefix, StorageClass, NewObjectMetadata and NewObjectTagging reach
// the CopyObject request each task sends, so the copy takes them instead of
// the source's metadata and tags.
func TestS3Control_BatchCopyCarriesItsSettings(t *testing.T) {
	t.Parallel()
	s3c := s3Client()
	source, target := uniquename.New("batch-copy-settings-src"), uniquename.New("batch-copy-settings-dst")
	for _, bucket := range []string{source, target} {
		_, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
		require.NoError(t, err)
	}
	jobID := s3BatchJobOver(t, source, s3BatchRole(t, uniquename.New("batch-copy-settings-role")), &s3ctypes.JobOperation{
		S3PutObjectCopy: &s3ctypes.S3CopyObjectOperation{
			TargetResource:  aws.String("arn:aws:s3:::" + target),
			TargetKeyPrefix: aws.String("archive"),
			StorageClass:    s3ctypes.S3StorageClassStandardIa,
			NewObjectMetadata: &s3ctypes.S3ObjectMetadata{
				CacheControl: aws.String("max-age=86400"), ContentType: aws.String("text/plain"),
				UserMetadata: map[string]string{"origin": "batch"},
			},
			NewObjectTagging: []s3ctypes.S3Tag{{Key: aws.String("stage"), Value: aws.String("archived")}},
		},
	})
	job := awaitS3BatchJob(t, s3ControlClient(), jobID, s3BatchJobSettled)
	require.Equal(t, s3ctypes.JobStatusComplete, job.Status)
	require.Equal(t, int64(1), aws.ToInt64(job.ProgressSummary.NumberOfTasksSucceeded))

	head, err := s3c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(target), Key: aws.String("archive/object.txt")})
	require.NoError(t, err)
	assert.Equal(t, s3types.StorageClassStandardIa, head.StorageClass)
	assert.Equal(t, "max-age=86400", aws.ToString(head.CacheControl))
	assert.Equal(t, "text/plain", aws.ToString(head.ContentType))
	assert.Equal(t, map[string]string{"origin": "batch"}, head.Metadata)
	tags, err := s3c.GetObjectTagging(ctx, &s3.GetObjectTaggingInput{Bucket: aws.String(target), Key: aws.String("archive/object.txt")})
	require.NoError(t, err)
	assert.Equal(t, []s3types.Tag{{Key: aws.String("stage"), Value: aws.String("archived")}}, tags.TagSet)
}

// TestS3Control_BatchJobsSetEventHolds: an S3PutObjectRetention job sends its
// Retention, event hold included, as PutObjectRetention, and a copy job's
// ObjectLockEventHold and ObjectLockEventHoldDuration reach the copy.
func TestS3Control_BatchJobsSetEventHolds(t *testing.T) {
	t.Parallel()
	s3c := s3Client()
	role := s3BatchRole(t, uniquename.New("batch-event-hold-role"))
	held := uniquename.New("batch-event-hold")
	_, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(held), ObjectLockEnabledForBucket: aws.Bool(true)})
	require.NoError(t, err)
	jobID := s3BatchJobOver(t, held, role, &s3ctypes.JobOperation{
		S3PutObjectRetention: &s3ctypes.S3SetObjectRetentionOperation{
			BypassGovernanceRetention: aws.Bool(true),
			Retention: &s3ctypes.S3Retention{Mode: s3ctypes.S3ObjectLockRetentionModeGovernance,
				EventHold: s3ctypes.S3ObjectLockRetentionEventHoldOn, EventHoldDuration: &s3ctypes.S3ObjectLockRetentionEventHoldDuration{Days: aws.Int32(5)}},
		},
	})
	job := awaitS3BatchJob(t, s3ControlClient(), jobID, s3BatchJobSettled)
	require.Equal(t, int64(1), aws.ToInt64(job.ProgressSummary.NumberOfTasksSucceeded), "%+v", job.FailureReasons)
	retention, err := s3c.GetObjectRetention(ctx, &s3.GetObjectRetentionInput{Bucket: aws.String(held), Key: aws.String("object.txt")})
	require.NoError(t, err)
	assert.Equal(t, s3types.ObjectLockEventHoldOn, retention.Retention.EventHold)
	assert.Equal(t, int32(5), aws.ToInt32(retention.Retention.EventHoldDuration.Days))

	source, target := uniquename.New("batch-event-hold-src"), uniquename.New("batch-event-hold-dst")
	_, err = s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(source)})
	require.NoError(t, err)
	_, err = s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(target), ObjectLockEnabledForBucket: aws.Bool(true)})
	require.NoError(t, err)
	jobID = s3BatchJobOver(t, source, role, &s3ctypes.JobOperation{
		S3PutObjectCopy: &s3ctypes.S3CopyObjectOperation{
			TargetResource: aws.String("arn:aws:s3:::" + target),
			ObjectLockMode: s3ctypes.S3ObjectLockModeCompliance, ObjectLockEventHold: s3ctypes.S3ObjectLockEventHoldOn,
			ObjectLockEventHoldDuration: &s3ctypes.S3ObjectLockEventHoldDuration{Years: aws.Int32(2)},
		},
	})
	job = awaitS3BatchJob(t, s3ControlClient(), jobID, s3BatchJobSettled)
	require.Equal(t, int64(1), aws.ToInt64(job.ProgressSummary.NumberOfTasksSucceeded), "%+v", job.FailureReasons)
	head, err := s3c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(target), Key: aws.String("object.txt")})
	require.NoError(t, err)
	assert.Equal(t, s3types.ObjectLockModeCompliance, head.ObjectLockMode)
	assert.Equal(t, s3types.ObjectLockEventHoldOn, head.ObjectLockEventHold)
	assert.Equal(t, int32(2), aws.ToInt32(head.ObjectLockEventHoldDurationYears))
}

// TestS3Control_BatchCopyOfAnnotatedObjects: a copy task that carries its
// source's annotations reads and writes them as the job's role, so a role
// without s3:GetObjectAnnotation fails the task, while one whose operation
// excludes annotations copies the object alone.
func TestS3Control_BatchCopyOfAnnotatedObjects(t *testing.T) {
	t.Parallel()
	s3c := s3Client()
	copyJob := func(t *testing.T, directive s3ctypes.S3AnnotationDirective) (string, string, string) {
		source, target := uniquename.New("batch-annotated-src"), uniquename.New("batch-annotated-dst")
		for _, bucket := range []string{source, target} {
			_, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
			require.NoError(t, err)
		}
		jobID := s3BatchJobOver(t, source, s3BatchRole(t, uniquename.New("batch-annotated-role")), &s3ctypes.JobOperation{
			S3PutObjectCopy: &s3ctypes.S3CopyObjectOperation{TargetResource: aws.String("arn:aws:s3:::" + target), AnnotationDirective: directive},
		}, func() { annotate(t, s3c, source, "object.txt", "lineage", `{"step":"ingest"}`) })
		return source, target, jobID
	}

	t.Run("copy", func(t *testing.T) {
		t.Parallel()
		source, target, jobID := copyJob(t, s3ctypes.S3AnnotationDirectiveCopy)
		job := awaitS3BatchJob(t, s3ControlClient(), jobID, s3BatchJobSettled)
		require.Equal(t, int64(1), aws.ToInt64(job.ProgressSummary.NumberOfTasksFailed))
		var failed []string
		for _, results := range s3BatchCompletionReport(t, s3c, source, "reports/job-"+jobID) {
			if results.status == "failed" {
				failed = results.rows
			}
		}
		require.Len(t, failed, 1)
		assert.True(t, strings.HasPrefix(failed[0], source+",object.txt,,failed,403,AccessDenied,"), failed[0])
		_, err := s3c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(target), Key: aws.String("object.txt")})
		require.Error(t, err, "a refused copy writes nothing")
	})
	t.Run("exclude", func(t *testing.T) {
		t.Parallel()
		_, target, jobID := copyJob(t, s3ctypes.S3AnnotationDirectiveExclude)
		job := awaitS3BatchJob(t, s3ControlClient(), jobID, s3BatchJobSettled)
		require.Equal(t, s3ctypes.JobStatusComplete, job.Status, "failure reasons: %v", job.FailureReasons)
		require.Equal(t, int64(1), aws.ToInt64(job.ProgressSummary.NumberOfTasksSucceeded))
		assert.Empty(t, annotationNames(t, s3c, target, "object.txt", ""))
	})
}
