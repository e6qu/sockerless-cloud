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
// parameter and a tagged CloudWatch Logs log group through
// terraform-provider-aws and reads the calls' CloudTrail events back: the
// parameter's value arrives withheld, the tag map keeps its keys verbatim.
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

	group := lookupRecord(t, ct, "CreateLogGroup", outputs["log_group"].Value)
	assert.Equal(t, map[string]any{"Cost-Center": "trail"}, group.RequestParameters["tags"])

	env.Terraform(t, "destroy", "-auto-approve")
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
		if record.RequestParameters["name"] == resource || record.RequestParameters["logGroupName"] == resource {
			return record
		}
	}
	require.Failf(t, "no CloudTrail event", "%s for %s", eventName, resource)
	return trailRecord{}
}
