package aws_sdk_test

import (
	"encoding/json"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	cttypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/aws-sdk-go-v2/service/organizations"
	orgtypes "github.com/aws/aws-sdk-go-v2/service/organizations/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type ctRecipients struct {
	RecipientAccountId string `json:"recipientAccountId"`
	SharedEventID      string `json:"sharedEventID"`
}

func ctRecipientsOf(t *testing.T, event cttypes.Event) ctRecipients {
	t.Helper()
	var record ctRecipients
	require.NoError(t, json.Unmarshal([]byte(aws.ToString(event.CloudTrailEvent)), &record))
	return record
}

// TestOrganizations_AcceptHandshakeReachesBothAccounts expects each account's
// event history to hold its own calls, and an invitation's AcceptHandshake to
// reach both the invited account and the management account under one
// sharedEventID, as organizations-cloudtrail shows it.
func TestOrganizations_AcceptHandshakeReachesBothAccounts(t *testing.T) {
	t.Parallel()
	invitee, _, inviteeCfg := standaloneAccount(t, "ct-invitee")
	inviteeTrail := cloudtrail.NewFromConfig(inviteeCfg, func(o *cloudtrail.Options) { o.BaseEndpoint = aws.String(baseURL) })

	inv, err := orgClient().InviteAccountToOrganization(ctx, &organizations.InviteAccountToOrganizationInput{
		Target: &orgtypes.HandshakeParty{Id: aws.String(invitee), Type: orgtypes.HandshakePartyTypeAccount},
	})
	require.NoError(t, err)
	_, err = orgWith(inviteeCfg).AcceptHandshake(ctx, &organizations.AcceptHandshakeInput{HandshakeId: inv.Handshake.Id})
	require.NoError(t, err)

	assert.Empty(t, ctLookup(t, inviteeTrail, cttypes.LookupAttributeKeyEventName, "InviteAccountToOrganization"),
		"the management account's call stays in its own history")
	left := ctLookup(t, inviteeTrail, cttypes.LookupAttributeKeyEventName, "LeaveOrganization")
	require.Len(t, left, 1, "the invited account's own call")
	assert.Equal(t, invitee, ctRecipientsOf(t, left[0]).RecipientAccountId)

	accepted := ctLookup(t, inviteeTrail, cttypes.LookupAttributeKeyEventName, "AcceptHandshake")
	require.Len(t, accepted, 1)
	inInvitee := ctRecipientsOf(t, accepted[0])
	assert.Equal(t, invitee, inInvitee.RecipientAccountId)
	require.NotEmpty(t, inInvitee.SharedEventID)

	var inManagement []ctRecipients
	for _, event := range ctLookup(t, cloudTrailClient(), cttypes.LookupAttributeKeyEventName, "AcceptHandshake") {
		if record := ctRecipientsOf(t, event); record.SharedEventID == inInvitee.SharedEventID {
			assert.NotEqual(t, aws.ToString(accepted[0].EventId), aws.ToString(event.EventId))
			inManagement = append(inManagement, record)
		}
	}
	require.Len(t, inManagement, 1, "the management account receives the invited account's AcceptHandshake")
	assert.Equal(t, "123456789012", inManagement[0].RecipientAccountId)
}
