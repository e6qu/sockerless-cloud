package aws_sdk_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	cttypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/aws-sdk-go-v2/service/organizations"
	orgtypes "github.com/aws/aws-sdk-go-v2/service/organizations/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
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

// TestCloudTrail_MemberAccountTrailSDK creates a trail in a member account,
// which only that account sees and which delivers that account's events,
// and only them, to a bucket of the management account whose policy admits
// the member's trail under AWSLogs/<member>/, as
// cloudtrail-receive-logs-from-multiple-accounts and
// cloudtrail-set-bucket-policy-for-multiple-accounts set it up. Another
// account's identity policy cannot reach the trail by its ARN: trails take
// no resource-based policy.
func TestCloudTrail_MemberAccountTrailSDK(t *testing.T) {
	t.Parallel()
	member := createMemberAccount(t, "ct-trail-member", "")
	memberCfg := sessionConfig(memberAdmin(t, member, "OrganizationAccountAccessRole"))
	memberTrail := cloudtrail.NewFromConfig(memberCfg, func(o *cloudtrail.Options) { o.BaseEndpoint = aws.String(baseURL) })
	const bucket, trail = "ct-member-trail-logs", "ct-member-trail"
	trailARN := "arn:aws:cloudtrail:us-east-1:" + member + ":trail/" + trail

	_, err := s3Client().CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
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
	_, err = s3Client().PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: aws.String(string(policy))})
	require.NoError(t, err)

	created, err := memberTrail.CreateTrail(ctx, &cloudtrail.CreateTrailInput{Name: aws.String(trail), S3BucketName: aws.String(bucket)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = memberTrail.DeleteTrail(ctx, &cloudtrail.DeleteTrailInput{Name: aws.String(trail)}) })
	assert.Equal(t, trailARN, aws.ToString(created.TrailARN))
	_, err = memberTrail.CreateTrail(ctx, &cloudtrail.CreateTrailInput{Name: aws.String(trail), S3BucketName: aws.String(bucket)})
	requireCloudTrailError(t, err, "TrailAlreadyExistsException")

	// A parallel test's organization trail reaches every member account, so
	// the member sees its own trail and, of other accounts', only that one.
	described, err := memberTrail.DescribeTrails(ctx, &cloudtrail.DescribeTrailsInput{})
	require.NoError(t, err)
	var own []string
	organizationTrails := map[string]bool{}
	for _, trail := range described.TrailList {
		if aws.ToBool(trail.IsOrganizationTrail) {
			organizationTrails[aws.ToString(trail.TrailARN)] = true
		} else {
			own = append(own, aws.ToString(trail.TrailARN))
		}
	}
	assert.Equal(t, []string{trailARN}, own, "the member account sees its own trail alone")
	listed, err := memberTrail.ListTrails(ctx, &cloudtrail.ListTrailsInput{})
	require.NoError(t, err)
	own = nil
	for _, trail := range listed.Trails {
		if !organizationTrails[aws.ToString(trail.TrailARN)] {
			own = append(own, aws.ToString(trail.TrailARN))
		}
	}
	assert.Equal(t, []string{trailARN}, own)

	_, err = cloudTrailClient().GetTrail(ctx, &cloudtrail.GetTrailInput{Name: aws.String(trail)})
	requireCloudTrailError(t, err, "TrailNotFoundException")
	_, err = cloudTrailClient().GetTrail(ctx, &cloudtrail.GetTrailInput{Name: aws.String(trailARN)})
	requireCloudTrailError(t, err, "AccessDeniedException")
	all, err := cloudTrailClient().DescribeTrails(ctx, &cloudtrail.DescribeTrailsInput{})
	require.NoError(t, err)
	for _, other := range all.TrailList {
		assert.NotEqual(t, trailARN, aws.ToString(other.TrailARN), "the management account sees the member's trail")
	}

	_, err = memberTrail.StartLogging(ctx, &cloudtrail.StartLoggingInput{Name: aws.String(trail)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = memberTrail.StopLogging(ctx, &cloudtrail.StopLoggingInput{Name: aws.String(trail)}) })
	_, err = memberTrail.AddTags(ctx, &cloudtrail.AddTagsInput{
		ResourceId: aws.String(trailARN), TagsList: []cttypes.Tag{{Key: aws.String("owner"), Value: aws.String("member")}},
	})
	require.NoError(t, err)
	_, err = cloudTrailClient().ListTrails(ctx, &cloudtrail.ListTrailsInput{})
	require.NoError(t, err)

	status, err := memberTrail.GetTrailStatus(ctx, &cloudtrail.GetTrailStatusInput{Name: aws.String(trail)})
	require.NoError(t, err)
	assert.Empty(t, aws.ToString(status.LatestDeliveryError))
	require.NotNil(t, status.LatestDeliveryTime)

	objects, err := s3Client().ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket), Prefix: aws.String("AWSLogs/")})
	require.NoError(t, err)
	require.NotEmpty(t, objects.Contents)
	tagged := false
	for _, object := range objects.Contents {
		assert.Contains(t, aws.ToString(object.Key), "AWSLogs/"+member+"/CloudTrail/us-east-1/")
		got, err := s3Client().GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: object.Key})
		require.NoError(t, err)
		compressed, err := io.ReadAll(got.Body)
		require.NoError(t, got.Body.Close())
		require.NoError(t, err)
		unzipped, err := gzip.NewReader(bytes.NewReader(compressed))
		require.NoError(t, err)
		var file struct {
			Records []struct {
				EventName          string `json:"eventName"`
				RecipientAccountId string `json:"recipientAccountId"`
			} `json:"Records"`
		}
		require.NoError(t, json.NewDecoder(unzipped).Decode(&file))
		for _, record := range file.Records {
			assert.Equal(t, member, record.RecipientAccountId, "the member's trail delivers %s of another account", record.EventName)
			tagged = tagged || record.EventName == "AddTags"
		}
	}
	assert.True(t, tagged, "the member's trail delivers the member's AddTags")
}
