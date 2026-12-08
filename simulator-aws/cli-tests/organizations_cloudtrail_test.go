package aws_cli_test

import (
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
