package aws_cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every S3 control plane operation carries the account id as a modeled
// endpoint host prefix, so these tests go through awsCLIHostPrefixed.

const s3ControlCLIAccount = "123456789012"

// s3ControlCLI runs one s3control operation for the test account; the account
// id is an operation parameter, so it follows the subcommand.
func s3ControlCLI(t *testing.T, args ...string) string {
	t.Helper()
	return runCLI(t, s3ControlCLICommand(args...))
}

func s3ControlCLICommand(args ...string) *exec.Cmd {
	full := append([]string{"s3control", args[0], "--account-id", s3ControlCLIAccount}, args[1:]...)
	return awsCLIHostPrefixed(full...)
}

func TestS3ControlCLI_AccessPointAndObjectLambda(t *testing.T) {
	t.Parallel()
	bucket, apName, olapName := "cli-olap-bucket", "cli-olap-support", "cli-olap"
	fnName := "cli-olap-transform"
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	runCLI(t, awsCLI("lambda", "create-function",
		"--function-name", fnName,
		"--package-type", "Image",
		"--code", "ImageUri="+lambdaHandlerImageName,
		"--architectures", nativeLambdaArchitecture(),
		"--role", cliServiceRole(t, "lambda.amazonaws.com")))
	t.Cleanup(func() {
		_ = awsCLI("lambda", "delete-function", "--function-name", fnName).Run()
	})

	created := s3ControlCLI(t, "create-access-point", "--name", apName, "--bucket", bucket)
	var createdAP struct {
		AccessPointArn string `json:"AccessPointArn"`
		Alias          string `json:"Alias"`
	}
	require.NoError(t, json.Unmarshal([]byte(created), &createdAP))
	assert.Contains(t, createdAP.AccessPointArn, ":accesspoint/"+apName)
	t.Cleanup(func() {
		_ = awsCLIHostPrefixed("s3control", "--account-id", s3ControlCLIAccount,
			"delete-access-point", "--name", apName).Run()
	})

	got := s3ControlCLI(t, "get-access-point", "--name", apName)
	assert.Contains(t, got, bucket)
	assert.Contains(t, got, "Internet")

	listed := s3ControlCLI(t, "list-access-points", "--bucket", bucket)
	assert.Contains(t, listed, apName)

	// The CLI takes the Object Lambda access point's nested configuration as a
	// JSON file.
	configuration := fmt.Sprintf(`{
	  "SupportingAccessPoint": %q,
	  "TransformationConfigurations": [{
	    "Actions": ["GetObject"],
	    "ContentTransformation": {
	      "AwsLambda": {"FunctionArn": "arn:aws:lambda:us-east-1:%s:function:%s"}
	    }
	  }]
	}`, createdAP.AccessPointArn, s3ControlCLIAccount, fnName)
	configPath := filepath.Join(tmpDir, "olap-configuration.json")
	require.NoError(t, os.WriteFile(configPath, []byte(configuration), 0o644))

	s3ControlCLI(t, "create-access-point-for-object-lambda",
		"--name", olapName, "--configuration", "file://"+configPath)
	t.Cleanup(func() {
		_ = awsCLIHostPrefixed("s3control", "--account-id", s3ControlCLIAccount,
			"delete-access-point-for-object-lambda", "--name", olapName).Run()
	})

	readConfig := s3ControlCLI(t, "get-access-point-configuration-for-object-lambda", "--name", olapName)
	assert.Contains(t, readConfig, createdAP.AccessPointArn)
	assert.Contains(t, readConfig, fnName)

	listedOLAP := s3ControlCLI(t, "list-access-points-for-object-lambda")
	assert.Contains(t, listedOLAP, olapName)

	scopePath := filepath.Join(tmpDir, "ap-scope.json")
	require.NoError(t, os.WriteFile(scopePath,
		[]byte(`{"Prefixes":["reports/"],"Permissions":["GetObject"]}`), 0o644))
	s3ControlCLI(t, "put-access-point-scope", "--name", apName, "--scope", "file://"+scopePath)
	scope := s3ControlCLI(t, "get-access-point-scope", "--name", apName)
	assert.Contains(t, scope, "reports/")
	assert.Contains(t, scope, "GetObject")
	s3ControlCLI(t, "delete-access-point-scope", "--name", apName)
}

func TestS3ControlCLI_StorageLens(t *testing.T) {
	t.Parallel()
	configID, groupName := "cli-storage-lens", "cli-lens-group"

	configPath := filepath.Join(tmpDir, "storage-lens.json")
	require.NoError(t, os.WriteFile(configPath, []byte(fmt.Sprintf(`{
	  "Id": %q,
	  "IsEnabled": true,
	  "AccountLevel": {"BucketLevel": {}}
	}`, configID)), 0o644))
	s3ControlCLI(t, "put-storage-lens-configuration",
		"--config-id", configID, "--storage-lens-configuration", "file://"+configPath)
	t.Cleanup(func() {
		_ = awsCLIHostPrefixed("s3control", "--account-id", s3ControlCLIAccount,
			"delete-storage-lens-configuration", "--config-id", configID).Run()
	})

	got := s3ControlCLI(t, "get-storage-lens-configuration", "--config-id", configID)
	assert.Contains(t, got, configID)
	assert.Contains(t, got, "storage-lens/"+configID)

	listed := s3ControlCLI(t, "list-storage-lens-configurations")
	assert.Contains(t, listed, configID)

	// The configuration's own tagging operations keep its tags; tag-resource does
	// not serve the configuration type.
	var described struct {
		StorageLensConfiguration struct {
			StorageLensArn string `json:"StorageLensArn"`
		} `json:"StorageLensConfiguration"`
	}
	require.NoError(t, json.Unmarshal([]byte(got), &described))
	s3ControlCLI(t, "put-storage-lens-configuration-tagging", "--config-id", configID,
		"--tags", "Key=team,Value=storage")
	assert.Contains(t, s3ControlCLI(t, "get-storage-lens-configuration-tagging", "--config-id", configID), "storage")
	refused := runCLIExpectError(t, s3ControlCLICommand("tag-resource",
		"--resource-arn", described.StorageLensConfiguration.StorageLensArn, "--tags", "Key=tier,Value=gold"))
	assert.Contains(t, refused, "NotFoundException")
	s3ControlCLI(t, "delete-storage-lens-configuration-tagging", "--config-id", configID)
	assert.NotContains(t, s3ControlCLI(t, "get-storage-lens-configuration-tagging", "--config-id", configID), "storage")

	groupPath := filepath.Join(tmpDir, "lens-group.json")
	require.NoError(t, os.WriteFile(groupPath, []byte(fmt.Sprintf(`{
	  "Name": %q,
	  "Filter": {"MatchAnyPrefix": ["logs/"]}
	}`, groupName)), 0o644))
	s3ControlCLI(t, "create-storage-lens-group", "--storage-lens-group", "file://"+groupPath)
	t.Cleanup(func() {
		_ = awsCLIHostPrefixed("s3control", "--account-id", s3ControlCLIAccount,
			"delete-storage-lens-group", "--name", groupName).Run()
	})

	group := s3ControlCLI(t, "get-storage-lens-group", "--name", groupName)
	assert.Contains(t, group, "logs/")
	assert.Contains(t, group, "storage-lens-group/"+groupName)

	groups := s3ControlCLI(t, "list-storage-lens-groups")
	assert.Contains(t, groups, groupName)
}

func TestS3ControlCLI_AccessGrants(t *testing.T) {
	t.Parallel()
	bucket, roleName := "cli-grants-bucket", "cli-grants-role"
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	runCLI(t, awsCLI("iam", "create-role", "--role-name", roleName,
		"--assume-role-policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"s3.amazonaws.com"},"Action":"sts:AssumeRole"}]}`))
	t.Cleanup(func() { _ = awsCLI("iam", "delete-role", "--role-name", roleName).Run() })
	roleArn := "arn:aws:iam::" + s3ControlCLIAccount + ":role/" + roleName

	s3ControlCLI(t, "create-access-grants-instance")
	t.Cleanup(func() {
		_ = awsCLIHostPrefixed("s3control", "--account-id", s3ControlCLIAccount,
			"delete-access-grants-instance").Run()
	})

	instance := s3ControlCLI(t, "get-access-grants-instance")
	assert.Contains(t, instance, "access-grants/default")

	location := s3ControlCLI(t, "create-access-grants-location",
		"--location-scope", "s3://"+bucket+"/data/*", "--iam-role-arn", roleArn)
	var createdLocation struct {
		AccessGrantsLocationId string `json:"AccessGrantsLocationId"`
	}
	require.NoError(t, json.Unmarshal([]byte(location), &createdLocation))
	require.NotEmpty(t, createdLocation.AccessGrantsLocationId)

	grant := s3ControlCLI(t, "create-access-grant",
		"--access-grants-location-id", createdLocation.AccessGrantsLocationId,
		"--grantee", "GranteeType=IAM,GranteeIdentifier=arn:aws:iam::"+s3ControlCLIAccount+":user/cli-analyst",
		"--permission", "READ")
	var createdGrant struct {
		AccessGrantId string `json:"AccessGrantId"`
		GrantScope    string `json:"GrantScope"`
	}
	require.NoError(t, json.Unmarshal([]byte(grant), &createdGrant))
	require.NotEmpty(t, createdGrant.AccessGrantId)
	assert.Equal(t, "s3://"+bucket+"/data/*", createdGrant.GrantScope)

	grants := s3ControlCLI(t, "list-access-grants")
	assert.Contains(t, grants, createdGrant.AccessGrantId)

	s3ControlCLI(t, "delete-access-grant", "--access-grant-id", createdGrant.AccessGrantId)
	s3ControlCLI(t, "delete-access-grants-location",
		"--access-grants-location-id", createdLocation.AccessGrantsLocationId)
}

// TestS3ControlCLI_MultiRegionAccessPoint covers the asynchronous create: it
// returns a token, and describing the token reports the outcome.
func TestS3ControlCLI_MultiRegionAccessPoint(t *testing.T) {
	t.Parallel()
	bucket, name := "cli-mrap-bucket", "cli-mrap"
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))

	detailsPath := filepath.Join(tmpDir, "mrap-details.json")
	require.NoError(t, os.WriteFile(detailsPath, []byte(fmt.Sprintf(`{
	  "Name": %q,
	  "Regions": [{"Bucket": %q}]
	}`, name, bucket)), 0o644))
	created := s3ControlCLI(t, "create-multi-region-access-point",
		"--client-token", "cli-token-1", "--details", "file://"+detailsPath)
	var createdMRAP struct {
		RequestTokenARN string `json:"RequestTokenARN"`
	}
	require.NoError(t, json.Unmarshal([]byte(created), &createdMRAP))
	require.NotEmpty(t, createdMRAP.RequestTokenARN)
	t.Cleanup(func() {
		deletePath := filepath.Join(tmpDir, "mrap-delete.json")
		_ = os.WriteFile(deletePath, []byte(fmt.Sprintf(`{"Name": %q}`, name)), 0o644)
		_ = s3ControlCLICommand("delete-multi-region-access-point",
			"--client-token", "cli-token-cleanup", "--details", "file://"+deletePath).Run()
	})

	operation := s3ControlCLI(t, "describe-multi-region-access-point-operation",
		"--request-token-arn", createdMRAP.RequestTokenARN)
	assert.Contains(t, operation, "SUCCEEDED")
	assert.Contains(t, operation, "CreateMultiRegionAccessPoint")

	got := s3ControlCLI(t, "get-multi-region-access-point", "--name", name)
	assert.Contains(t, got, bucket)

	routes := s3ControlCLI(t, "get-multi-region-access-point-routes", "--mrap", name)
	assert.Contains(t, routes, bucket)

	s3ControlCLI(t, "submit-multi-region-access-point-routes", "--mrap", name,
		"--route-updates", "Bucket="+bucket+",TrafficDialPercentage=0")
	var updated struct {
		Routes []struct {
			Bucket                string `json:"Bucket"`
			TrafficDialPercentage int    `json:"TrafficDialPercentage"`
		} `json:"Routes"`
	}
	require.NoError(t, json.Unmarshal(
		[]byte(s3ControlCLI(t, "get-multi-region-access-point-routes", "--mrap", name)), &updated))
	require.Len(t, updated.Routes, 1)
	assert.Equal(t, 0, updated.Routes[0].TrafficDialPercentage)

	listed := s3ControlCLI(t, "list-multi-region-access-points")
	assert.Contains(t, listed, name)
}

// TestS3ControlCLI_BatchJob runs a batch job whose manifest lists two objects,
// one by a URL-encoded key holding a space, a comma and an é; the job tags
// them, and the tags read back.
func TestS3ControlCLI_BatchJob(t *testing.T) {
	t.Parallel()
	bucket, roleName := "cli-batch-bucket", "cli-batch-role"
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	runCLI(t, awsCLI("iam", "create-role", "--role-name", roleName,
		"--assume-role-policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"batchoperations.s3.amazonaws.com"},"Action":"sts:AssumeRole"}]}`))
	runCLI(t, awsCLI("iam", "put-role-policy", "--role-name", roleName, "--policy-name", "batch-operations",
		"--policy-document", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",`+
			`"Action":["s3:GetObject","s3:GetObjectVersion","s3:PutObject","s3:PutObjectTagging"],"Resource":"*"}]}`))
	t.Cleanup(func() {
		_ = awsCLI("iam", "delete-role-policy", "--role-name", roleName, "--policy-name", "batch-operations").Run()
		_ = awsCLI("iam", "delete-role", "--role-name", roleName).Run()
	})

	const encodedKey = "beta+report%2C%C3%A9.txt"
	for i, key := range []string{"alpha.txt", "beta report,é.txt"} {
		local := filepath.Join(tmpDir, fmt.Sprintf("batch-object-%d", i))
		require.NoError(t, os.WriteFile(local, []byte(key), 0o644))
		runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", key, "--body", local))
	}
	manifestLocal := filepath.Join(tmpDir, "batch-manifest.csv")
	require.NoError(t, os.WriteFile(manifestLocal,
		[]byte(bucket+",alpha.txt\n"+bucket+","+encodedKey+"\n"), 0o644))
	putManifest := runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket,
		"--key", "manifest.csv", "--body", manifestLocal))
	var manifestPut struct {
		ETag string `json:"ETag"`
	}
	require.NoError(t, json.Unmarshal([]byte(putManifest), &manifestPut))

	created := s3ControlCLI(t, "create-job",
		"--client-request-token", "cli-batch-token-1",
		"--priority", "10",
		"--role-arn", "arn:aws:iam::"+s3ControlCLIAccount+":role/"+roleName,
		"--operation", `{"S3PutObjectTagging":{"TagSet":[{"Key":"reviewed","Value":"yes"}]}}`,
		"--report", `{"Enabled":false}`,
		"--confirmation-required",
		"--manifest", fmt.Sprintf(
			`{"Spec":{"Format":"S3BatchOperations_CSV_20180820","Fields":["Bucket","Key"]},`+
				`"Location":{"ObjectArn":"arn:aws:s3:::%s/manifest.csv","ETag":%q}}`,
			bucket, manifestPut.ETag))
	var createdJob struct {
		JobId string `json:"JobId"`
	}
	require.NoError(t, json.Unmarshal([]byte(created), &createdJob))
	require.NotEmpty(t, createdJob.JobId)

	// The job prepares, then waits for confirmation without running.
	suspended := awaitCLIS3BatchJob(t, createdJob.JobId, "Suspended")
	assert.Equal(t, 2, suspended.ProgressSummary.TotalNumberOfTasks)
	assert.Equal(t, 0, suspended.ProgressSummary.NumberOfTasksSucceeded)

	confirmed := s3ControlCLI(t, "update-job-status", "--job-id", createdJob.JobId,
		"--requested-job-status", "Ready", "--status-update-reason", "reviewed")
	assert.Contains(t, confirmed, `"Status": "Ready"`)

	job := awaitCLIS3BatchJob(t, createdJob.JobId, "Complete")
	assert.Equal(t, 2, job.ProgressSummary.NumberOfTasksSucceeded)

	// The progress report reflects tags the job really wrote.
	for _, key := range []string{"alpha.txt", "beta report,é.txt"} {
		tags := runCLI(t, awsCLI("s3api", "get-object-tagging", "--bucket", bucket, "--key", key))
		assert.Contains(t, tags, "reviewed", key)
	}

	s3ControlCLI(t, "put-job-tagging", "--job-id", createdJob.JobId,
		"--tags", "Key=owner,Value=data-team")
	jobTags := s3ControlCLI(t, "get-job-tagging", "--job-id", createdJob.JobId)
	assert.Contains(t, jobTags, "data-team")
	s3ControlCLI(t, "delete-job-tagging", "--job-id", createdJob.JobId)

	s3ControlCLI(t, "update-job-priority", "--job-id", createdJob.JobId, "--priority", "42")
	jobs := s3ControlCLI(t, "list-jobs", "--job-statuses", "Complete")
	assert.Contains(t, jobs, createdJob.JobId)
}

type cliS3BatchJob struct {
	Status          string `json:"Status"`
	ProgressSummary struct {
		TotalNumberOfTasks     int `json:"TotalNumberOfTasks"`
		NumberOfTasksSucceeded int `json:"NumberOfTasksSucceeded"`
		NumberOfTasksFailed    int `json:"NumberOfTasksFailed"`
	} `json:"ProgressSummary"`
}

// awaitCLIS3BatchJob polls describe-job, the only view Amazon S3 Batch
// Operations gives of a job's progress, until the job reports want.
func awaitCLIS3BatchJob(t *testing.T, jobID, want string) cliS3BatchJob {
	t.Helper()
	var described struct {
		Job cliS3BatchJob `json:"Job"`
	}
	require.Eventually(t, func() bool {
		require.NoError(t, json.Unmarshal([]byte(s3ControlCLI(t, "describe-job", "--job-id", jobID)), &described))
		return described.Job.Status == want
	}, 90*time.Second, 200*time.Millisecond, "job %s never reached %s; last seen %+v", jobID, want, &described.Job)
	return described.Job
}

func TestS3ControlCLI_ListRegionalBuckets(t *testing.T) {
	t.Parallel()
	bucket := "cli-regional-bucket"
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	listed := s3ControlCLI(t, "list-regional-buckets")
	assert.Contains(t, listed, bucket)
}

// TestS3ControlCLI_BatchJobInvokesLambdaAsItsRole runs a LambdaInvoke job
// whose role may read the manifest but not call lambda:InvokeFunction:
// Batch Operations calls Lambda as the role, so the task fails.
func TestS3ControlCLI_BatchJobInvokesLambdaAsItsRole(t *testing.T) {
	t.Parallel()
	bucket, roleName, fnName := "cli-batch-lambda-bucket", "cli-batch-lambda-role", "cli-batch-lambda-fn"
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	var function struct {
		FunctionArn string `json:"FunctionArn"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("lambda", "create-function",
		"--function-name", fnName,
		"--package-type", "Image",
		"--code", "ImageUri="+lambdaHandlerImageName,
		"--architectures", nativeLambdaArchitecture(),
		"--role", cliServiceRole(t, "lambda.amazonaws.com")))), &function))
	t.Cleanup(func() { _ = awsCLI("lambda", "delete-function", "--function-name", fnName).Run() })
	runCLI(t, awsCLI("iam", "create-role", "--role-name", roleName,
		"--assume-role-policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"batchoperations.s3.amazonaws.com"},"Action":"sts:AssumeRole"}]}`))
	runCLI(t, awsCLI("iam", "put-role-policy", "--role-name", roleName, "--policy-name", "batch-operations",
		"--policy-document", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",`+
			`"Action":["s3:GetObject","s3:GetObjectVersion"],"Resource":"*"}]}`))
	t.Cleanup(func() {
		_ = awsCLI("iam", "delete-role-policy", "--role-name", roleName, "--policy-name", "batch-operations").Run()
		_ = awsCLI("iam", "delete-role", "--role-name", roleName).Run()
	})

	manifestLocal := filepath.Join(tmpDir, "batch-lambda-manifest.csv")
	require.NoError(t, os.WriteFile(manifestLocal, []byte(bucket+",object.txt\n"), 0o644))
	var manifestPut struct {
		ETag string `json:"ETag"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket,
		"--key", "manifest.csv", "--body", manifestLocal))), &manifestPut))

	var created struct {
		JobId string `json:"JobId"`
	}
	require.NoError(t, json.Unmarshal([]byte(s3ControlCLI(t, "create-job",
		"--client-request-token", "cli-batch-lambda-token",
		"--priority", "10",
		"--role-arn", "arn:aws:iam::"+s3ControlCLIAccount+":role/"+roleName,
		"--operation", fmt.Sprintf(`{"LambdaInvoke":{"FunctionArn":%q}}`, function.FunctionArn),
		"--report", `{"Enabled":false}`,
		"--no-confirmation-required",
		"--manifest", fmt.Sprintf(
			`{"Spec":{"Format":"S3BatchOperations_CSV_20180820","Fields":["Bucket","Key"]},`+
				`"Location":{"ObjectArn":"arn:aws:s3:::%s/manifest.csv","ETag":%q}}`,
			bucket, manifestPut.ETag))), &created))

	var described struct {
		Job cliS3BatchJob `json:"Job"`
	}
	require.Eventually(t, func() bool {
		require.NoError(t, json.Unmarshal([]byte(s3ControlCLI(t, "describe-job", "--job-id", created.JobId)), &described))
		return described.Job.Status == "Complete" || described.Job.Status == "Failed"
	}, 90*time.Second, 200*time.Millisecond)
	assert.Equal(t, 1, described.Job.ProgressSummary.NumberOfTasksFailed)
	assert.Equal(t, 0, described.Job.ProgressSummary.NumberOfTasksSucceeded)
}

// TestS3ControlCLI_BatchCopyCarriesItsSettings runs an S3PutObjectCopy job
// whose operation names a TargetKeyPrefix, a storage class and new tags: the
// copy lands under the prefix with them.
func TestS3ControlCLI_BatchCopyCarriesItsSettings(t *testing.T) {
	t.Parallel()
	bucket, target, roleName := "cli-batch-copy-src", "cli-batch-copy-dst", "cli-batch-copy-role"
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", target))
	runCLI(t, awsCLI("iam", "create-role", "--role-name", roleName,
		"--assume-role-policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"batchoperations.s3.amazonaws.com"},"Action":"sts:AssumeRole"}]}`))
	runCLI(t, awsCLI("iam", "put-role-policy", "--role-name", roleName, "--policy-name", "batch-operations",
		"--policy-document", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",`+
			`"Action":["s3:GetObject","s3:GetObjectVersion","s3:PutObject","s3:PutObjectTagging"],"Resource":"*"}]}`))
	t.Cleanup(func() {
		_ = awsCLI("iam", "delete-role-policy", "--role-name", roleName, "--policy-name", "batch-operations").Run()
		_ = awsCLI("iam", "delete-role", "--role-name", roleName).Run()
	})
	local := filepath.Join(tmpDir, "batch-copy-object")
	require.NoError(t, os.WriteFile(local, []byte("copied"), 0o644))
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "object.txt", "--body", local, "--tagging", "team=source"))
	manifestLocal := filepath.Join(tmpDir, "batch-copy-manifest.csv")
	require.NoError(t, os.WriteFile(manifestLocal, []byte(bucket+",object.txt\n"), 0o644))
	var manifestPut struct {
		ETag string `json:"ETag"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket,
		"--key", "manifest.csv", "--body", manifestLocal))), &manifestPut))

	var created struct {
		JobId string `json:"JobId"`
	}
	require.NoError(t, json.Unmarshal([]byte(s3ControlCLI(t, "create-job",
		"--client-request-token", "cli-batch-copy-token",
		"--priority", "10",
		"--role-arn", "arn:aws:iam::"+s3ControlCLIAccount+":role/"+roleName,
		"--operation", `{"S3PutObjectCopy":{"TargetResource":"arn:aws:s3:::`+target+`","TargetKeyPrefix":"archive",`+
			`"StorageClass":"STANDARD_IA","NewObjectTagging":[{"Key":"stage","Value":"archived"}]}}`,
		"--report", `{"Enabled":false}`,
		"--no-confirmation-required",
		"--manifest", fmt.Sprintf(
			`{"Spec":{"Format":"S3BatchOperations_CSV_20180820","Fields":["Bucket","Key"]},`+
				`"Location":{"ObjectArn":"arn:aws:s3:::%s/manifest.csv","ETag":%q}}`,
			bucket, manifestPut.ETag))), &created))
	job := awaitCLIS3BatchJob(t, created.JobId, "Complete")
	assert.Equal(t, 1, job.ProgressSummary.NumberOfTasksSucceeded)

	assert.Contains(t, runCLI(t, awsCLI("s3api", "head-object", "--bucket", target, "--key", "archive/object.txt")), `"StorageClass": "STANDARD_IA"`)
	tags := runCLI(t, awsCLI("s3api", "get-object-tagging", "--bucket", target, "--key", "archive/object.txt"))
	assert.Contains(t, tags, `"stage"`)
	assert.NotContains(t, tags, `"team"`)
}

// TestS3ControlCLI_BatchJobSetsEventHold expects an S3PutObjectRetention job
// to put its Retention, event hold included, on each object in its manifest.
func TestS3ControlCLI_BatchJobSetsEventHold(t *testing.T) {
	t.Parallel()
	bucket, roleName := "cli-batch-event-hold", "cli-batch-event-hold-role"
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket, "--object-lock-enabled-for-bucket"))
	runCLI(t, awsCLI("iam", "create-role", "--role-name", roleName,
		"--assume-role-policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"batchoperations.s3.amazonaws.com"},"Action":"sts:AssumeRole"}]}`))
	runCLI(t, awsCLI("iam", "put-role-policy", "--role-name", roleName, "--policy-name", "batch-operations",
		"--policy-document", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow",`+
			`"Action":["s3:GetObject","s3:GetObjectVersion","s3:PutObjectRetention"],"Resource":"*"}]}`))
	t.Cleanup(func() {
		_ = awsCLI("iam", "delete-role-policy", "--role-name", roleName, "--policy-name", "batch-operations").Run()
		_ = awsCLI("iam", "delete-role", "--role-name", roleName).Run()
	})
	local := filepath.Join(tmpDir, "batch-event-hold-object")
	require.NoError(t, os.WriteFile(local, []byte("held"), 0o644))
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "object.txt", "--body", local))
	manifestLocal := filepath.Join(tmpDir, "batch-event-hold-manifest.csv")
	require.NoError(t, os.WriteFile(manifestLocal, []byte(bucket+",object.txt\n"), 0o644))
	var manifestPut struct {
		ETag string `json:"ETag"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket,
		"--key", "manifest.csv", "--body", manifestLocal))), &manifestPut))

	var created struct {
		JobId string `json:"JobId"`
	}
	require.NoError(t, json.Unmarshal([]byte(s3ControlCLI(t, "create-job",
		"--client-request-token", "cli-batch-event-hold-token",
		"--priority", "10",
		"--role-arn", "arn:aws:iam::"+s3ControlCLIAccount+":role/"+roleName,
		"--operation", `{"S3PutObjectRetention":{"Retention":{"Mode":"COMPLIANCE","EventHold":"ON","EventHoldDuration":{"Days":7}}}}`,
		"--report", `{"Enabled":false}`,
		"--no-confirmation-required",
		"--manifest", fmt.Sprintf(
			`{"Spec":{"Format":"S3BatchOperations_CSV_20180820","Fields":["Bucket","Key"]},`+
				`"Location":{"ObjectArn":"arn:aws:s3:::%s/manifest.csv","ETag":%q}}`,
			bucket, manifestPut.ETag))), &created))
	job := awaitCLIS3BatchJob(t, created.JobId, "Complete")
	assert.Equal(t, 1, job.ProgressSummary.NumberOfTasksSucceeded)

	retention := runCLI(t, awsCLI("s3api", "get-object-retention", "--bucket", bucket, "--key", "object.txt"))
	assert.Contains(t, retention, `"EventHold": "ON"`)
	assert.Contains(t, retention, `"Days": 7`)
}
