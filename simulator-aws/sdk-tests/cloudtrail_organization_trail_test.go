package aws_sdk_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	"github.com/aws/aws-sdk-go-v2/service/organizations"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudTrail_OrganizationTrailSDK creates an organization trail, which
// cloudtrail-organization-trail-cli lets only the management account create
// once trusted access for CloudTrail is on. Every account of the
// organization sees it and none but the management account may change it,
// and it delivers each account's events and digests under
// AWSLogs/<organization>/<account>/, as cloudtrail-creating-trail-organization
// and cloudtrail-digest-file-structure lay the bucket out.
func TestCloudTrail_OrganizationTrailSDK(t *testing.T) {
	t.Parallel()
	ct := cloudTrailClient()
	member := createMemberAccount(t, "ct-org-member", "")
	memberCfg := sessionConfig(memberAdmin(t, member, "OrganizationAccountAccessRole"))
	memberTrail := cloudtrail.NewFromConfig(memberCfg, func(o *cloudtrail.Options) { o.BaseEndpoint = aws.String(baseURL) })
	described, err := orgClient().DescribeOrganization(ctx, &organizations.DescribeOrganizationInput{})
	require.NoError(t, err)
	orgID := aws.ToString(described.Organization.Id)
	const bucket, trail = "ct-org-trail-logs", "ct-org-trail"
	trailARN := "arn:aws:cloudtrail:us-east-1:123456789012:trail/" + trail

	_, err = s3Client().CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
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
	_, err = s3Client().PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: aws.String(string(policy))})
	require.NoError(t, err)

	create := func(client *cloudtrail.Client) error {
		_, err := client.CreateTrail(ctx, &cloudtrail.CreateTrailInput{
			Name: aws.String(trail), S3BucketName: aws.String(bucket),
			IsOrganizationTrail: aws.Bool(true), IsMultiRegionTrail: aws.Bool(true), EnableLogFileValidation: aws.Bool(true),
		})
		return err
	}
	requireCloudTrailError(t, create(ct), "CloudTrailAccessNotEnabledException")
	_, err = orgClient().EnableAWSServiceAccess(ctx, &organizations.EnableAWSServiceAccessInput{ServicePrincipal: aws.String("cloudtrail.amazonaws.com")})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = orgClient().DisableAWSServiceAccess(ctx, &organizations.DisableAWSServiceAccessInput{ServicePrincipal: aws.String("cloudtrail.amazonaws.com")})
	})
	requireCloudTrailError(t, create(memberTrail), "NotOrganizationMasterAccountException")
	require.NoError(t, create(ct))
	t.Cleanup(func() { _, _ = ct.DeleteTrail(ctx, &cloudtrail.DeleteTrailInput{Name: aws.String(trail)}) })
	_, err = ct.StartLogging(ctx, &cloudtrail.StartLoggingInput{Name: aws.String(trail)})
	require.NoError(t, err)

	seen, err := memberTrail.DescribeTrails(ctx, &cloudtrail.DescribeTrailsInput{TrailNameList: []string{trail}})
	require.NoError(t, err)
	require.Len(t, seen.TrailList, 1, "the member account sees the organization trail")
	assert.Equal(t, trailARN, aws.ToString(seen.TrailList[0].TrailARN))
	assert.True(t, aws.ToBool(seen.TrailList[0].IsOrganizationTrail))
	status, err := memberTrail.GetTrailStatus(ctx, &cloudtrail.GetTrailStatusInput{Name: aws.String(trail)})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(status.IsLogging))

	_, err = memberTrail.StopLogging(ctx, &cloudtrail.StopLoggingInput{Name: aws.String(trail)})
	requireCloudTrailError(t, err, "NotOrganizationMasterAccountException")
	_, err = memberTrail.UpdateTrail(ctx, &cloudtrail.UpdateTrailInput{Name: aws.String(trail), IsOrganizationTrail: aws.Bool(false)})
	requireCloudTrailError(t, err, "NotOrganizationMasterAccountException")
	_, err = memberTrail.DeleteTrail(ctx, &cloudtrail.DeleteTrailInput{Name: aws.String(trail)})
	requireCloudTrailError(t, err, "NotOrganizationMasterAccountException")

	_, err = memberTrail.ListTrails(ctx, &cloudtrail.ListTrailsInput{})
	require.NoError(t, err)
	_, err = ct.StopLogging(ctx, &cloudtrail.StopLoggingInput{Name: aws.String(trail)})
	require.NoError(t, err)

	for _, account := range []string{"123456789012", member} {
		prefix := "AWSLogs/" + orgID + "/" + account + "/"
		objects, err := s3Client().ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: aws.String(bucket), Prefix: aws.String(prefix)})
		require.NoError(t, err)
		logs, digests := 0, 0
		for _, object := range objects.Contents {
			key := aws.ToString(object.Key)
			switch {
			case strings.HasPrefix(key, prefix+"CloudTrail-Digest/us-east-1/"):
				digests++
				assert.Contains(t, key, "/"+account+"_CloudTrail-Digest_us-east-1_"+trail+"_us-east-1_")
			case strings.HasPrefix(key, prefix+"CloudTrail/us-east-1/"):
				logs++
				for _, record := range ctOrgRecords(t, bucket, key) {
					assert.Equal(t, account, record.RecipientAccountId, "%s under %s", record.EventName, prefix)
				}
			default:
				t.Errorf("unexpected object %s", key)
			}
		}
		assert.NotZero(t, logs, "the organization trail delivers %s's events", account)
		assert.Equal(t, 1, digests, "StopLogging delivers %s's final digest", account)
	}
}

type ctOrgRecord struct {
	EventName          string `json:"eventName"`
	RecipientAccountId string `json:"recipientAccountId"`
}

func ctOrgRecords(t *testing.T, bucket, key string) []ctOrgRecord {
	t.Helper()
	got, err := s3Client().GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	require.NoError(t, err)
	compressed, err := io.ReadAll(got.Body)
	require.NoError(t, got.Body.Close())
	require.NoError(t, err)
	unzipped, err := gzip.NewReader(bytes.NewReader(compressed))
	require.NoError(t, err)
	var file struct {
		Records []ctOrgRecord `json:"Records"`
	}
	require.NoError(t, json.NewDecoder(unzipped).Decode(&file))
	return file.Records
}
