package aws_cli_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3API_ReplicationOwnerOverride: a rule with AccessControlTranslation's
// owner override replicates an authenticated-read object as a replica that
// carries only the destination bucket owner's full-control grant.
func TestS3API_ReplicationOwnerOverride(t *testing.T) {
	t.Parallel()
	account := strings.TrimSpace(runCLI(t, awsCLI("sts", "get-caller-identity", "--query", "Account", "--output", "text")))
	source, dest := uniquename.New("cli-repl-owner-src"), uniquename.New("cli-repl-owner-dst")
	for _, bucket := range []string{source, dest} {
		runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket, "--object-ownership", "BucketOwnerPreferred"))
		runCLI(t, awsCLI("s3api", "delete-public-access-block", "--bucket", bucket))
		runCLI(t, awsCLI("s3api", "put-bucket-versioning", "--bucket", bucket, "--versioning-configuration", "Status=Enabled"))
	}
	role := uniquename.New("cli-repl-owner-role")
	roleARN := strings.TrimSpace(runCLI(t, awsCLI("iam", "create-role", "--role-name", role, "--assume-role-policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"s3.amazonaws.com"},"Action":"sts:AssumeRole"}]}`,
		"--query", "Role.Arn", "--output", "text")))
	runCLI(t, awsCLI("iam", "put-role-policy", "--role-name", role, "--policy-name", "replication", "--policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObjectVersionForReplication","s3:GetObjectVersionAcl",`+
			`"s3:ReplicateObject","s3:ObjectOwnerOverrideToBucketOwner"],"Resource":"*"}]}`))
	t.Cleanup(func() {
		runCLIIgnore(awsCLI("iam", "delete-role-policy", "--role-name", role, "--policy-name", "replication"))
		runCLIIgnore(awsCLI("iam", "delete-role", "--role-name", role))
	})
	runCLI(t, awsCLI("s3api", "put-bucket-replication", "--bucket", source, "--replication-configuration",
		`{"Role":"`+roleARN+`","Rules":[{"ID":"owner","Priority":1,"Status":"Enabled","Filter":{"Prefix":""},`+
			`"DeleteMarkerReplication":{"Status":"Disabled"},"Destination":{"Bucket":"arn:aws:s3:::`+dest+`","Account":"`+account+`",`+
			`"AccessControlTranslation":{"Owner":"Destination"}}}]}`))
	assert.Equal(t, "Destination", strings.TrimSpace(runCLI(t, awsCLI("s3api", "get-bucket-replication", "--bucket", source,
		"--query", "ReplicationConfiguration.Rules[0].Destination.AccessControlTranslation.Owner", "--output", "text"))))

	local := writeJSONFile(t, source+".json", `{}`)
	runCLI(t, awsCLI("s3api", "put-object", "--bucket", source, "--key", "owned.json", "--body", local, "--acl", "authenticated-read"))
	require.Eventually(t, func() bool {
		return strings.TrimSpace(runCLI(t, awsCLI("s3api", "head-object", "--bucket", source, "--key", "owned.json",
			"--query", "ReplicationStatus", "--output", "text"))) == "COMPLETED"
	}, 30*time.Second, 200*time.Millisecond, "the version never replicated")

	var acl struct {
		Owner  struct{ ID string } `json:"Owner"`
		Grants []struct {
			Grantee    struct{ ID, URI string } `json:"Grantee"`
			Permission string                   `json:"Permission"`
		} `json:"Grants"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "get-object-acl", "--bucket", dest, "--key", "owned.json"))), &acl))
	assert.Equal(t, account, acl.Owner.ID)
	require.Len(t, acl.Grants, 1)
	assert.Equal(t, account, acl.Grants[0].Grantee.ID)
	assert.Equal(t, "FULL_CONTROL", acl.Grants[0].Permission)
}
