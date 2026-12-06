package rbinrule_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/rbin"
	rbintypes "github.com/aws/aws-sdk-go-v2/service/rbin/types"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRecycleBinRuleTerraform keeps a tag-level snapshot rule and a Region-level
// volume rule through aws_rbin_rule, changes the snapshot rule's retention in
// place, and reads both back through the Recycle Bin API.
func TestRecycleBinRuleTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	client := rbin.New(rbin.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client,
		Credentials: credentials.NewStaticCredentialsProvider("test", "test", "")})

	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var outputs map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &outputs))
	assert.Equal(t, "available", outputs["tagged_status"].Value)
	assert.Equal(t, "7", outputs["tagged_retention"].Value)
	assert.Equal(t, "", outputs["region_lock_state"].Value)
	arn := outputs["tagged_arn"].Value
	require.True(t, strings.Contains(arn, ":rbin:us-east-1:"), arn)

	tags, err := client.ListTagsForResource(context.Background(), &rbin.ListTagsForResourceInput{ResourceArn: aws.String(arn)})
	require.NoError(t, err)
	require.Len(t, tags.Tags, 1)
	assert.Equal(t, "storage", aws.ToString(tags.Tags[0].Value))

	env.Terraform(t, "plan", "-detailed-exitcode")
	env.Terraform(t, "apply", "-auto-approve", "-var", "retention_days=14")
	rules, err := client.ListRules(context.Background(), &rbin.ListRulesInput{ResourceType: rbintypes.ResourceTypeEbsSnapshot})
	require.NoError(t, err)
	require.Len(t, rules.Rules, 1)
	assert.Equal(t, int32(14), aws.ToInt32(rules.Rules[0].RetentionPeriod.RetentionPeriodValue))
	assert.Equal(t, arn, aws.ToString(rules.Rules[0].RuleArn))
	env.Terraform(t, "plan", "-detailed-exitcode", "-var", "retention_days=14")

	env.Terraform(t, "destroy", "-auto-approve", "-var", "retention_days=14")
	volumes, err := client.ListRules(context.Background(), &rbin.ListRulesInput{ResourceType: rbintypes.ResourceTypeEbsVolume})
	require.NoError(t, err)
	assert.Empty(t, volumes.Rules)
}
