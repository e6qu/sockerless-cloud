package aws_sdk_test

import (
	"encoding/json"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	cttypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ctRecordWith returns the CloudTrailEvent record of the named event whose
// requestParameters hold member with value.
func ctRecordWith(t *testing.T, ct *cloudtrail.Client, eventName, member, value string) map[string]any {
	t.Helper()
	for _, e := range ctLookup(t, ct, cttypes.LookupAttributeKeyEventName, eventName) {
		var record map[string]any
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(e.CloudTrailEvent)), &record))
		if params, _ := record["requestParameters"].(map[string]any); params[member] == value {
			return record
		}
	}
	t.Fatalf("no %s event whose requestParameters.%s is %q", eventName, member, value)
	return nil
}

// TestCloudTrailRecordsRequestParametersSDK expects an awsJson call's record
// to carry its members under lower camel case names, as the examples of
// cloudtrail-log-file-examples spell them: the sensitive parameter value
// withheld, a tag map's keys as sent, and a failed call's responseElements
// null.
func TestCloudTrailRecordsRequestParametersSDK(t *testing.T) {
	t.Parallel()
	ct := cloudTrailClient()

	const parameter = "/ct-elements/db-password"
	sm := ssmClient()
	_, err := sm.PutParameter(ctx, &ssm.PutParameterInput{Name: aws.String(parameter), Value: aws.String("hunter2"),
		Type: ssmtypes.ParameterTypeString, Description: aws.String("database password")})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = sm.DeleteParameter(ctx, &ssm.DeleteParameterInput{Name: aws.String(parameter)}) })
	put := ctRecordWith(t, ct, "PutParameter", "name", parameter)
	assert.Equal(t, map[string]any{"name": parameter, "value": "****", "type": "String", "description": "database password"},
		put["requestParameters"], "the model marks a parameter's value sensitive")
	assert.Equal(t, map[string]any{"version": float64(1), "tier": "Standard"}, put["responseElements"])

	const group = "/ct-elements/app"
	logs := cwLogsClient()
	_, err = logs.CreateLogGroup(ctx, &cloudwatchlogs.CreateLogGroupInput{LogGroupName: aws.String(group),
		Tags: map[string]string{"Cost-Center": "42"}})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = logs.DeleteLogGroup(ctx, &cloudwatchlogs.DeleteLogGroupInput{LogGroupName: aws.String(group)})
	})
	created := ctRecordWith(t, ct, "CreateLogGroup", "logGroupName", group)
	assert.Equal(t, map[string]any{"Cost-Center": "42"}, created["requestParameters"].(map[string]any)["tags"],
		"a map's keys are data, not member names")
	assert.Contains(t, created, "responseElements")
	assert.Nil(t, created["responseElements"], "CreateLogGroup answers no members")

	const trail = "ct-elements-missing-trail"
	_, err = ct.UpdateTrail(ctx, &cloudtrail.UpdateTrailInput{Name: aws.String(trail), IsMultiRegionTrail: aws.Bool(true)})
	require.Error(t, err)
	failed := ctRecordWith(t, ct, "UpdateTrail", "name", trail)
	assert.Equal(t, "TrailNotFoundException", failed["errorCode"])
	assert.Equal(t, map[string]any{"name": trail, "isMultiRegionTrail": true}, failed["requestParameters"])
	assert.Contains(t, failed, "responseElements")
	assert.Nil(t, failed["responseElements"], "a failed call answers no elements")
}
