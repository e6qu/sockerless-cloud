package cloudtrailrequestparameters_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type trailRecord struct {
	RequestParameters map[string]any `json:"requestParameters"`
	ResponseElements  map[string]any `json:"responseElements"`
}

// TestCloudTrailRequestParametersTerraform creates an AWS Systems Manager
// parameter, a tagged CloudWatch Logs log group and an IAM user in a group
// through terraform-provider-aws and reads the calls' CloudTrail events back:
// the parameter's value arrives withheld, the tag map keeps its keys verbatim,
// IAM's awsQuery calls record their parameters and the created user, and
// Amazon EFS's restJson1 CreateFileSystem records its body members and the
// created file system.
func TestCloudTrailRequestParametersTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	ct := cloudtrail.New(cloudtrail.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client,
		Credentials: credentials.NewStaticCredentialsProvider("test", "test", "")})

	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))

	put := lookupRecord(t, ct, "PutParameter", outputs["parameter_name"].Value)
	assert.Equal(t, "****", put.RequestParameters["value"])
	assert.Equal(t, "String", put.RequestParameters["type"])
	assert.EqualValues(t, 1, put.ResponseElements["version"])
	assert.Nil(t, lookupRecord(t, ct, "GetParameter", outputs["parameter_name"].Value).ResponseElements,
		"a read-only call records null responseElements")

	group := lookupRecord(t, ct, "CreateLogGroup", outputs["log_group"].Value)
	assert.Equal(t, map[string]any{"Cost-Center": "trail"}, group.RequestParameters["tags"])

	user := lookupRecord(t, ct, "CreateUser", outputs["user_name"].Value)
	created := user.ResponseElements["user"].(map[string]any)
	assert.Equal(t, outputs["user_name"].Value, created["userName"])
	assert.Regexp(t, `^[A-Z][a-z]{2} \d{1,2}, \d{4} \d{1,2}:\d{2}:\d{2} [AP]M$`, created["createDate"])

	membership := lookupRecord(t, ct, "AddUserToGroup", outputs["user_name"].Value)
	assert.Equal(t, outputs["group_name"].Value, membership.RequestParameters["groupName"])
	assert.Nil(t, membership.ResponseElements)

	fileSystem := lookupRecord(t, ct, "CreateFileSystem", outputs["file_system_token"].Value)
	assert.Equal(t, []any{map[string]any{"key": "Team", "value": "storage"}}, fileSystem.RequestParameters["tags"])
	assert.Equal(t, outputs["file_system_id"].Value, fileSystem.ResponseElements["fileSystemId"])

	records := lookupRecord(t, ct, "ChangeResourceRecordSets", outputs["zone_id"].Value)
	changes := records.RequestParameters["changeBatch"].(map[string]any)["changes"].([]any)
	require.Len(t, changes, 1)
	set := changes[0].(map[string]any)["resourceRecordSet"].(map[string]any)
	assert.Equal(t, "prod.tf-cloudtrail-request-parameters.example.com", set["name"])
	assert.EqualValues(t, 300, set["tTL"])
	assert.Equal(t, []any{map[string]any{"value": "192.0.1.1"}}, set["resourceRecords"])
	assert.NotEmpty(t, records.ResponseElements["changeInfo"].(map[string]any)["status"])

	distribution := lookupCreateDistribution(t, ct, outputs["distribution_arn"].Value)
	sent := distribution.RequestParameters["distributionConfigWithTags"].(map[string]any)["distributionConfig"].(map[string]any)
	assert.Equal(t, "HIDDEN_DUE_TO_SECURITY_REASONS", sent["comment"])
	assert.Equal(t, "tf-cloudtrail-origin", sent["defaultCacheBehavior"].(map[string]any)["targetOriginId"])
	assert.NotEmpty(t, distribution.ResponseElements["eTag"])

	env.Terraform(t, "destroy", "-auto-approve")
}

// lookupCreateDistribution finds the CreateDistributionWithTags record, the
// call the provider makes, whose responseElements name the distribution: the
// provider's caller reference is its own.
func lookupCreateDistribution(t *testing.T, ct *cloudtrail.Client, arn string) trailRecord {
	t.Helper()
	out, err := ct.LookupEvents(context.Background(), &cloudtrail.LookupEventsInput{
		LookupAttributes: []types.LookupAttribute{{AttributeKey: types.LookupAttributeKeyEventName, AttributeValue: aws.String("CreateDistributionWithTags")}},
	})
	require.NoError(t, err)
	var seen []map[string]any
	for _, event := range out.Events {
		var record trailRecord
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(event.CloudTrailEvent)), &record))
		if created, _ := record.ResponseElements["distribution"].(map[string]any); created["aRN"] == arn {
			return record
		}
		seen = append(seen, record.ResponseElements)
	}
	require.Failf(t, "no CloudTrail event", "CreateDistributionWithTags for %s among %v", arn, seen)
	return trailRecord{}
}

func lookupRecord(t *testing.T, ct *cloudtrail.Client, eventName, resource string) trailRecord {
	t.Helper()
	out, err := ct.LookupEvents(context.Background(), &cloudtrail.LookupEventsInput{
		LookupAttributes: []types.LookupAttribute{{AttributeKey: types.LookupAttributeKeyEventName, AttributeValue: aws.String(eventName)}},
	})
	require.NoError(t, err)
	for _, event := range out.Events {
		var record trailRecord
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(event.CloudTrailEvent)), &record))
		params := record.RequestParameters
		if params["name"] == resource || params["logGroupName"] == resource || params["userName"] == resource || params["creationToken"] == resource || params["hostedZoneId"] == resource {
			return record
		}
	}
	require.Failf(t, "no CloudTrail event", "%s for %s", eventName, resource)
	return trailRecord{}
}
