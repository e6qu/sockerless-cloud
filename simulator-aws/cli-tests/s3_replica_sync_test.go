package aws_cli_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/require"
)

// TestS3API_ReplicaModificationSync replicates two buckets into each other
// with replica modification sync on both rules: a tag the replica is given
// comes back to the source version.
func TestS3API_ReplicaModificationSync(t *testing.T) {
	t.Parallel()
	source, dest := uniquename.New("cli-repl-sync-src"), uniquename.New("cli-repl-sync-dst")
	for _, bucket := range []string{source, dest} {
		runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
		runCLI(t, awsCLI("s3api", "put-bucket-versioning", "--bucket", bucket, "--versioning-configuration", "Status=Enabled"))
	}
	role := uniquename.New("cli-repl-sync-role")
	roleARN := strings.TrimSpace(runCLI(t, awsCLI("iam", "create-role", "--role-name", role, "--assume-role-policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"s3.amazonaws.com"},"Action":"sts:AssumeRole"}]}`,
		"--query", "Role.Arn", "--output", "text")))
	runCLI(t, awsCLI("iam", "put-role-policy", "--role-name", role, "--policy-name", "replication", "--policy-document",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObjectVersionForReplication","s3:GetObjectVersionAcl",`+
			`"s3:GetObjectVersionTagging","s3:ReplicateObject","s3:ReplicateTags"],"Resource":"*"}]}`))
	t.Cleanup(func() {
		runCLIIgnore(awsCLI("iam", "delete-role-policy", "--role-name", role, "--policy-name", "replication"))
		runCLIIgnore(awsCLI("iam", "delete-role", "--role-name", role))
	})
	for from, to := range map[string]string{source: dest, dest: source} {
		runCLI(t, awsCLI("s3api", "put-bucket-replication", "--bucket", from, "--replication-configuration",
			`{"Role":"`+roleARN+`","Rules":[{"ID":"sync","Priority":1,"Status":"Enabled","Filter":{"Prefix":""},`+
				`"DeleteMarkerReplication":{"Status":"Disabled"},"SourceSelectionCriteria":{"ReplicaModifications":{"Status":"Enabled"}},`+
				`"Destination":{"Bucket":"arn:aws:s3:::`+to+`"}}]}`))
	}
	local := writeJSONFile(t, source+".json", `{}`)
	versionID := strings.TrimSpace(runCLI(t, awsCLI("s3api", "put-object", "--bucket", source, "--key", "shared.json", "--body", local,
		"--query", "VersionId", "--output", "text")))
	require.Eventually(t, func() bool {
		return strings.TrimSpace(runCLI(t, awsCLI("s3api", "head-object", "--bucket", source, "--key", "shared.json",
			"--query", "ReplicationStatus", "--output", "text"))) == "COMPLETED"
	}, 30*time.Second, 200*time.Millisecond, "the version never replicated")

	runCLI(t, awsCLI("s3api", "put-object-tagging", "--bucket", dest, "--key", "shared.json", "--version-id", versionID,
		"--tagging", "TagSet=[{Key=owner,Value=replica}]"))
	require.Eventually(t, func() bool {
		var out struct {
			TagSet []struct{ Key, Value string } `json:"TagSet"`
		}
		require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("s3api", "get-object-tagging", "--bucket", source, "--key", "shared.json",
			"--version-id", versionID))), &out))
		return len(out.TagSet) == 1 && out.TagSet[0].Value == "replica"
	}, 30*time.Second, 200*time.Millisecond, "the replica's tag never came back to the source")
}
