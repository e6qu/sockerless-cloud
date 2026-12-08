package aws_cli_test

import (
	"compress/gzip"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudTrailCLI_OrganizationTrail creates an organization trail with
// `aws cloudtrail create-trail --is-organization-trail`, which
// cloudtrail-organization-trail-cli lets only the management account run
// once `aws organizations enable-aws-service-access` trusts CloudTrail. A
// member account sees the trail and may not change it, and the trail
// delivers each account's events and digests under
// AWSLogs/<organization>/<account>/.
func TestCloudTrailCLI_OrganizationTrail(t *testing.T) {
	t.Parallel()
	member := cliMemberAccount(t, "cli-ct-org-member")
	session := cliMemberAdmin(t, member, "OrganizationAccountAccessRole")
	orgID := strings.TrimSpace(runCLI(t, awsCLI("organizations", "describe-organization", "--query", "Organization.Id", "--output", "text")))
	const bucket, trail = "cli-ct-org-trail-logs", "cli-ct-org-trail"
	trailARN := "arn:aws:cloudtrail:us-east-1:123456789012:trail/" + trail

	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	statement := func(action, resource string) map[string]any {
		condition := map[string]string{"aws:SourceArn": trailARN}
		if action == "s3:PutObject" {
			condition["s3:x-amz-acl"] = "bucket-owner-full-control"
		}
		return map[string]any{
			"Effect":    "Allow",
			"Principal": map[string]any{"Service": []string{"cloudtrail.amazonaws.com"}},
			"Action":    action,
			"Resource":  resource,
			"Condition": map[string]any{"StringEquals": condition},
		}
	}
	policy, err := json.Marshal(map[string]any{
		"Version": "2012-10-17",
		"Statement": []map[string]any{
			statement("s3:GetBucketAcl", "arn:aws:s3:::"+bucket),
			statement("s3:PutObject", "arn:aws:s3:::"+bucket+"/AWSLogs/123456789012/*"),
			statement("s3:PutObject", "arn:aws:s3:::"+bucket+"/AWSLogs/"+orgID+"/*"),
		},
	})
	require.NoError(t, err)
	runCLI(t, awsCLI("s3api", "put-bucket-policy", "--bucket", bucket, "--policy", string(policy)))

	createArgs := []string{"cloudtrail", "create-trail", "--name", trail, "--s3-bucket-name", bucket,
		"--is-organization-trail", "--is-multi-region-trail", "--enable-log-file-validation"}
	assert.Contains(t, runCLIExpectError(t, awsCLI(createArgs...)), "CloudTrailAccessNotEnabledException")
	runCLI(t, awsCLI("organizations", "enable-aws-service-access", "--service-principal", "cloudtrail.amazonaws.com"))
	t.Cleanup(func() {
		_ = awsCLI("organizations", "disable-aws-service-access", "--service-principal", "cloudtrail.amazonaws.com").Run()
	})
	assert.Contains(t, runCLIExpectError(t, session.asSession(awsCLI(createArgs...))), "NotOrganizationMasterAccountException")
	var created struct {
		TrailARN            string `json:"TrailARN"`
		IsOrganizationTrail bool   `json:"IsOrganizationTrail"`
		IsMultiRegionTrail  bool   `json:"IsMultiRegionTrail"`
	}
	parseJSON(t, runCLI(t, awsCLI(append(createArgs, "--output", "json")...)), &created)
	t.Cleanup(func() { _ = awsCLI("cloudtrail", "delete-trail", "--name", trail).Run() })
	assert.Equal(t, trailARN, created.TrailARN)
	assert.True(t, created.IsOrganizationTrail)
	assert.True(t, created.IsMultiRegionTrail)
	runCLI(t, awsCLI("cloudtrail", "start-logging", "--name", trail))

	assert.Equal(t, "True", strings.TrimSpace(runCLI(t, session.asSession(awsCLI("cloudtrail", "describe-trails",
		"--trail-name-list", trail, "--query", "trailList[0].IsOrganizationTrail", "--output", "text")))),
		"the member account sees the organization trail")
	assert.Equal(t, "True", strings.TrimSpace(runCLI(t, session.asSession(awsCLI("cloudtrail", "get-trail-status",
		"--name", trail, "--query", "IsLogging", "--output", "text")))))
	for _, args := range [][]string{
		{"cloudtrail", "stop-logging", "--name", trail},
		{"cloudtrail", "update-trail", "--name", trail, "--no-is-organization-trail"},
		{"cloudtrail", "delete-trail", "--name", trail},
	} {
		assert.Contains(t, runCLIExpectError(t, session.asSession(awsCLI(args...))), "NotOrganizationMasterAccountException", args[1])
	}

	runCLI(t, session.asSession(awsCLI("cloudtrail", "list-trails")))
	runCLI(t, awsCLI("cloudtrail", "stop-logging", "--name", trail))

	for _, account := range []string{"123456789012", member} {
		dir := t.TempDir()
		runCLI(t, awsCLI("s3", "cp", "s3://"+bucket+"/AWSLogs/"+orgID+"/"+account+"/", dir, "--recursive"))
		logs, digests := 0, 0
		require.NoError(t, filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			switch {
			case strings.HasPrefix(rel, "CloudTrail-Digest/us-east-1/"):
				digests++
				assert.Contains(t, rel, "/"+account+"_CloudTrail-Digest_us-east-1_"+trail+"_us-east-1_")
				return nil
			case !strings.HasPrefix(rel, "CloudTrail/us-east-1/"):
				t.Errorf("unexpected object %s", rel)
				return nil
			}
			logs++
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			defer file.Close()
			unzipped, err := gzip.NewReader(file)
			if err != nil {
				return err
			}
			var log struct {
				Records []struct {
					EventName          string `json:"eventName"`
					RecipientAccountId string `json:"recipientAccountId"`
				} `json:"Records"`
			}
			if err := json.NewDecoder(unzipped).Decode(&log); err != nil {
				return err
			}
			for _, record := range log.Records {
				assert.Equal(t, account, record.RecipientAccountId, "%s under %s", record.EventName, rel)
			}
			return nil
		}))
		assert.NotZero(t, logs, "the organization trail delivers %s's events", account)
		assert.Equal(t, 1, digests, "stop-logging delivers %s's final digest", account)
	}
}
