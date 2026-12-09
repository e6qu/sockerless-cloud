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

// TestOrganizations_AcceptHandshakeReachesBothAccounts_CLI expects
// `aws cloudtrail lookup-events` to answer each account's own history, and an
// invitation's AcceptHandshake to reach both the invited account and the
// management account under one sharedEventID.
func TestOrganizations_AcceptHandshakeReachesBothAccounts_CLI(t *testing.T) {
	t.Parallel()
	member := cliMemberAccount(t, "cli-ct-invitee")
	session := cliMemberAdmin(t, member, "OrganizationAccountAccessRole")
	runCLI(t, session.asSession(awsCLI("organizations", "leave-organization")))
	hid := strings.TrimSpace(runCLI(t, awsCLI("organizations", "invite-account-to-organization",
		"--target", "Id="+member+",Type=ACCOUNT", "--query", "Handshake.Id", "--output", "text")))
	runCLI(t, session.asSession(awsCLI("organizations", "accept-handshake", "--handshake-id", hid)))

	lookup := func(asMember bool, eventName string) []map[string]any {
		t.Helper()
		cmd := awsCLI("cloudtrail", "lookup-events",
			"--lookup-attributes", "AttributeKey=EventName,AttributeValue="+eventName,
			"--query", "Events[].CloudTrailEvent", "--output", "json")
		if asMember {
			cmd = session.asSession(cmd)
		}
		var raw []string
		parseJSON(t, runCLI(t, cmd), &raw)
		records := make([]map[string]any, 0, len(raw))
		for _, r := range raw {
			var record map[string]any
			parseJSON(t, r, &record)
			records = append(records, record)
		}
		return records
	}

	assert.Empty(t, lookup(true, "InviteAccountToOrganization"), "the management account's call stays in its own history")
	accepted := lookup(true, "AcceptHandshake")
	require.Len(t, accepted, 1)
	assert.Equal(t, member, accepted[0]["recipientAccountId"])
	shared, _ := accepted[0]["sharedEventID"].(string)
	require.NotEmpty(t, shared)

	var inManagement []map[string]any
	for _, record := range lookup(false, "AcceptHandshake") {
		if record["sharedEventID"] == shared {
			inManagement = append(inManagement, record)
		}
	}
	require.Len(t, inManagement, 1, "the management account receives the invited account's AcceptHandshake")
	assert.Equal(t, "123456789012", inManagement[0]["recipientAccountId"])
	assert.NotEqual(t, accepted[0]["eventID"], inManagement[0]["eventID"])
}

// TestCloudTrailCLI_MemberAccountTrail creates a trail in a member account,
// which only that account sees and which delivers that account's events,
// and only them, to a bucket of the management account whose policy admits
// the member's trail under AWSLogs/<member>/, as
// cloudtrail-set-bucket-policy-for-multiple-accounts sets it up.
func TestCloudTrailCLI_MemberAccountTrail(t *testing.T) {
	t.Parallel()
	member := cliMemberAccount(t, "cli-ct-trail-member")
	session := cliMemberAdmin(t, member, "OrganizationAccountAccessRole")
	const bucket, trail = "cli-ct-member-trail-logs", "cli-ct-member-trail"
	trailARN := "arn:aws:cloudtrail:us-east-1:" + member + ":trail/" + trail

	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	policy, err := json.Marshal(map[string]any{
		"Version": "2012-10-17",
		"Statement": []map[string]any{{
			"Effect":    "Allow",
			"Principal": map[string]string{"Service": "cloudtrail.amazonaws.com"},
			"Action":    "s3:GetBucketAcl",
			"Resource":  "arn:aws:s3:::" + bucket,
		}, {
			"Effect":    "Allow",
			"Principal": map[string]string{"Service": "cloudtrail.amazonaws.com"},
			"Action":    "s3:PutObject",
			"Resource":  "arn:aws:s3:::" + bucket + "/AWSLogs/" + member + "/*",
			"Condition": map[string]any{"StringEquals": map[string]string{
				"s3:x-amz-acl":  "bucket-owner-full-control",
				"aws:SourceArn": trailARN,
			}},
		}},
	})
	require.NoError(t, err)
	runCLI(t, awsCLI("s3api", "put-bucket-policy", "--bucket", bucket, "--policy", string(policy)))

	created := strings.TrimSpace(runCLI(t, session.asSession(awsCLI("cloudtrail", "create-trail", "--name", trail,
		"--s3-bucket-name", bucket, "--query", "TrailARN", "--output", "text"))))
	t.Cleanup(func() { _ = session.asSession(awsCLI("cloudtrail", "delete-trail", "--name", trail)).Run() })
	assert.Equal(t, trailARN, created)
	assert.Contains(t, runCLIExpectError(t, session.asSession(awsCLI("cloudtrail", "create-trail", "--name", trail,
		"--s3-bucket-name", bucket))), "TrailAlreadyExistsException")

	var seen []struct {
		TrailARN            string
		IsOrganizationTrail bool
	}
	parseJSON(t, runCLI(t, session.asSession(awsCLI("cloudtrail", "describe-trails", "--output", "json",
		"--query", "trailList[].{TrailARN: TrailARN, IsOrganizationTrail: IsOrganizationTrail}"))), &seen)
	var own []string
	for _, trail := range seen {
		if !trail.IsOrganizationTrail {
			own = append(own, trail.TrailARN)
		}
	}
	assert.Equal(t, []string{trailARN}, own,
		"the member account sees its own trail and, of other accounts' trails, only an organization trail a parallel test may hold")
	assert.Contains(t, runCLIExpectError(t, awsCLI("cloudtrail", "get-trail", "--name", trail)), "TrailNotFoundException")
	var managementSees []string
	parseJSON(t, runCLI(t, awsCLI("cloudtrail", "list-trails", "--query", "Trails[].TrailARN", "--output", "json")), &managementSees)
	assert.NotContains(t, managementSees, trailARN)

	runCLI(t, session.asSession(awsCLI("cloudtrail", "start-logging", "--name", trail)))
	t.Cleanup(func() { _ = session.asSession(awsCLI("cloudtrail", "stop-logging", "--name", trail)).Run() })
	runCLI(t, session.asSession(awsCLI("cloudtrail", "add-tags", "--resource-id", trailARN, "--tags-list", "Key=owner,Value=member")))
	runCLI(t, awsCLI("cloudtrail", "list-trails"))

	dir := t.TempDir()
	runCLI(t, awsCLI("s3", "cp", "s3://"+bucket+"/AWSLogs/", dir, "--recursive"))
	tagged, files := false, 0
	require.NoError(t, filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		files++
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		assert.True(t, strings.HasPrefix(filepath.ToSlash(rel), member+"/CloudTrail/us-east-1/"), "log file %s", rel)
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
			assert.Equal(t, member, record.RecipientAccountId, "the member's trail delivers %s of another account", record.EventName)
			tagged = tagged || record.EventName == "AddTags"
		}
		return nil
	}))
	require.NotZero(t, files)
	assert.True(t, tagged, "the member's trail delivers the member's AddTags")
}
