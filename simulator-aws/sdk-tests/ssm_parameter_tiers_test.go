package aws_sdk_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSSMParameter_TiersHoldValues expects a value to fit its tier, 4 KB on
// the standard and 8 KB on the advanced, a standard parameter to move to the
// advanced tier and never back, Intelligent-Tiering to choose the advanced
// tier only for what needs it, and a value never to reference a parameter.
func TestSSMParameter_TiersHoldValues(t *testing.T) {
	t.Parallel()
	c := ssmClient()
	name := "/" + uniquename.New("sdk-tiers")
	put := func(input ssm.PutParameterInput) (*ssm.PutParameterOutput, error) {
		input.Type = ssmtypes.ParameterTypeString
		return c.PutParameter(ctx, &input)
	}
	big, huge := strings.Repeat("x", 5000), strings.Repeat("x", 9000)

	_, err := put(ssm.PutParameterInput{Name: aws.String(name), Value: aws.String(big), Tier: ssmtypes.ParameterTierStandard})
	assert.Equal(t, "ValidationException", smErrorCode(t, err), "a standard value holds 4 KB")
	_, err = put(ssm.PutParameterInput{Name: aws.String(name), Value: aws.String("{{ssm:/other}}")})
	assert.Equal(t, "ValidationException", smErrorCode(t, err), "a value references no parameter")

	ssmPut(t, c, &ssm.PutParameterInput{Name: aws.String(name), Type: ssmtypes.ParameterTypeString, Value: aws.String("small")})
	_, err = put(ssm.PutParameterInput{Name: aws.String(name), Value: aws.String(big), Overwrite: aws.Bool(true)})
	assert.Equal(t, "ValidationException", smErrorCode(t, err), "an update without a tier stays standard")
	upgraded, err := put(ssm.PutParameterInput{Name: aws.String(name), Value: aws.String(big), Overwrite: aws.Bool(true), Tier: ssmtypes.ParameterTierAdvanced})
	require.NoError(t, err)
	assert.Equal(t, ssmtypes.ParameterTierAdvanced, upgraded.Tier)
	_, err = put(ssm.PutParameterInput{Name: aws.String(name), Value: aws.String("small"), Overwrite: aws.Bool(true), Tier: ssmtypes.ParameterTierStandard})
	assert.Equal(t, "ValidationException", smErrorCode(t, err), "an advanced parameter never returns to the standard tier")
	_, err = put(ssm.PutParameterInput{Name: aws.String(name), Value: aws.String(huge), Overwrite: aws.Bool(true)})
	assert.Equal(t, "ValidationException", smErrorCode(t, err), "an advanced value holds 8 KB")
	kept, err := put(ssm.PutParameterInput{Name: aws.String(name), Value: aws.String("small again"), Overwrite: aws.Bool(true)})
	require.NoError(t, err)
	assert.Equal(t, ssmtypes.ParameterTierAdvanced, kept.Tier, "an update without a tier keeps the advanced tier")

	smallName, bigName := name+"-intelligent-small", name+"-intelligent-big"
	for _, n := range []string{smallName, bigName} {
		t.Cleanup(func() { _, _ = c.DeleteParameter(ctx, &ssm.DeleteParameterInput{Name: aws.String(n)}) })
	}
	small, err := put(ssm.PutParameterInput{Name: aws.String(smallName), Value: aws.String("small"), Tier: ssmtypes.ParameterTierIntelligentTiering})
	require.NoError(t, err)
	assert.Equal(t, ssmtypes.ParameterTierStandard, small.Tier)
	large, err := put(ssm.PutParameterInput{Name: aws.String(bigName), Value: aws.String(big), Tier: ssmtypes.ParameterTierIntelligentTiering})
	require.NoError(t, err)
	assert.Equal(t, ssmtypes.ParameterTierAdvanced, large.Tier)
}

func ssmPolicyJSON(t *testing.T, policies ...map[string]any) *string {
	t.Helper()
	body, err := json.Marshal(policies)
	require.NoError(t, err)
	return aws.String(string(body))
}

func ssmPolicy(policyType string, attributes map[string]string) map[string]any {
	return map[string]any{"Type": policyType, "Version": "1.0", "Attributes": attributes}
}

func ssmDescribedPolicies(t *testing.T, c *ssm.Client, name string) []ssmtypes.ParameterInlinePolicy {
	t.Helper()
	out, err := c.DescribeParameters(ctx, &ssm.DescribeParametersInput{ParameterFilters: []ssmtypes.ParameterStringFilter{ssmFilter("Name", "Equals", name)}})
	require.NoError(t, err)
	require.Len(t, out.Parameters, 1)
	return out.Parameters[0].Policies
}

// TestSSMParameter_PolicyRules expects PutParameter to hold policies to the
// three types and their attributes, to at most ten, and to one Expiration, to
// assign them only to an advanced parameter, to keep them through an update
// that sends none, and to remove them all for [{}].
func TestSSMParameter_PolicyRules(t *testing.T) {
	t.Parallel()
	c := ssmClient()
	name := "/" + uniquename.New("sdk-policies")
	expires := time.Now().Add(30 * 24 * time.Hour).UTC().Format("2006-01-02T15:04:05.000Z")
	expiration := ssmPolicy("Expiration", map[string]string{"Timestamp": expires})
	noChange := ssmPolicy("NoChangeNotification", map[string]string{"After": "20", "Unit": "Days"})
	put := func(tier ssmtypes.ParameterTier, policies *string, overwrite bool) error {
		_, err := c.PutParameter(ctx, &ssm.PutParameterInput{
			Name: aws.String(name), Type: ssmtypes.ParameterTypeString, Value: aws.String("v"),
			Tier: tier, Policies: policies, Overwrite: aws.Bool(overwrite),
		})
		return err
	}

	eleven := make([]map[string]any, 11)
	for i := range eleven {
		eleven[i] = noChange
	}
	for code, policies := range map[string]*string{
		"InvalidPolicyTypeException":      ssmPolicyJSON(t, ssmPolicy("Rotation", map[string]string{})),
		"InvalidPolicyAttributeException": ssmPolicyJSON(t, ssmPolicy("ExpirationNotification", map[string]string{"Before": "5", "Unit": "Weeks"})),
		"IncompatiblePolicyException":     ssmPolicyJSON(t, expiration, expiration),
		"PoliciesLimitExceededException":  ssmPolicyJSON(t, eleven...),
	} {
		assert.Equal(t, code, smErrorCode(t, put(ssmtypes.ParameterTierAdvanced, policies, false)), code)
	}
	assert.Equal(t, "ValidationException", smErrorCode(t, put(ssmtypes.ParameterTierStandard, ssmPolicyJSON(t, noChange), false)),
		"a standard parameter takes no policy")

	t.Cleanup(func() { _, _ = c.DeleteParameter(ctx, &ssm.DeleteParameterInput{Name: aws.String(name)}) })
	require.NoError(t, put(ssmtypes.ParameterTierAdvanced, ssmPolicyJSON(t, expiration, noChange), false))
	policies := ssmDescribedPolicies(t, c, name)
	require.Len(t, policies, 2)
	assert.Equal(t, "Expiration", aws.ToString(policies[0].PolicyType))
	assert.Equal(t, "Pending", aws.ToString(policies[0].PolicyStatus))
	assert.JSONEq(t, fmt.Sprintf(`{"Type":"Expiration","Version":"1.0","Attributes":{"Timestamp":%q}}`, expires), aws.ToString(policies[0].PolicyText))
	assert.Equal(t, "NoChangeNotification", aws.ToString(policies[1].PolicyType))

	require.NoError(t, put("", nil, true))
	assert.Len(t, ssmDescribedPolicies(t, c, name), 2, "an update that sends no policies keeps them")
	history, err := c.GetParameterHistory(ctx, &ssm.GetParameterHistoryInput{Name: aws.String(name)})
	require.NoError(t, err)
	require.Len(t, history.Parameters, 2)
	assert.Len(t, history.Parameters[1].Policies, 2)

	require.NoError(t, put("", aws.String("[{}]"), true))
	assert.Empty(t, ssmDescribedPolicies(t, c, name), "[{}] removes every policy")
}

// TestSSMParameter_ExpirationPolicy expects an ExpirationNotification to
// announce the expiration ahead of it and the Expiration policy to delete the
// parameter at its timestamp, each with a Parameter Store Policy Action event,
// and the parameter's creation to raise a Parameter Store Change event.
func TestSSMParameter_ExpirationPolicy(t *testing.T) {
	t.Parallel()
	c, sqsC := ssmClient(), sqsClient()
	name := "/" + uniquename.New("sdk-expiring")
	queueURL := eventRuleQueue(t, uniquename.New("ssm-policy-events"), map[string]any{
		"source":      []string{"aws.ssm"},
		"detail-type": []string{"Parameter Store Policy Action", "Parameter Store Change"},
		"resources":   []string{"arn:aws:ssm:us-east-1:123456789012:parameter" + name},
	})
	expires := time.Now().Add(2 * time.Second).UTC().Format("2006-01-02T15:04:05.000Z")
	ssmPut(t, c, &ssm.PutParameterInput{
		Name: aws.String(name), Type: ssmtypes.ParameterTypeString, Value: aws.String("short-lived"), Tier: ssmtypes.ParameterTierAdvanced,
		Policies: ssmPolicyJSON(t,
			ssmPolicy("Expiration", map[string]string{"Timestamp": expires}),
			ssmPolicy("ExpirationNotification", map[string]string{"Before": "1", "Unit": "Hours"})),
	})

	type parameterEvent struct {
		DetailType string `json:"detail-type"`
		Detail     struct {
			Operation     string `json:"operation"`
			Name          string `json:"name"`
			ParameterName string `json:"parameter-name"`
			PolicyType    string `json:"policy-type"`
		} `json:"detail"`
	}
	seen := map[string]string{}
	for _, msg := range receiveSQSMessages(t, sqsC, queueURL, 3, 30*time.Second) {
		var ev parameterEvent
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(msg.Body)), &ev))
		switch ev.DetailType {
		case "Parameter Store Change":
			seen[ev.Detail.Operation] = ev.Detail.Name
		case "Parameter Store Policy Action":
			seen[ev.Detail.PolicyType] = ev.Detail.ParameterName
		}
	}
	assert.Equal(t, map[string]string{"Create": name, "ExpirationNotification": name, "Expiration": name}, seen)

	_, err := c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name)})
	assert.Equal(t, "ParameterNotFound", smErrorCode(t, err), "the Expiration policy deleted the parameter")
}
