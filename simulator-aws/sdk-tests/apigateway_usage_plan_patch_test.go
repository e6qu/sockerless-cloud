package aws_sdk_test

import (
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGateway_UsagePlanPatches walks UpdateUsagePlan through every path
// the patch-operations table admits, and reads a quota offset off the plan's
// initial period through GetUsage.
func TestAPIGateway_UsagePlanPatches(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	apiID, stage := apigwNewRestAPIWithStage(t, c, "usage-plan-patch-api")
	apiStage := apiID + ":" + stage

	before := time.Now().UTC().Format("2006-01-02")
	up, err := c.CreateUsagePlan(ctx, &apigateway.CreateUsagePlanInput{
		Name:  aws.String("patched-plan"),
		Quota: &apigwtypes.QuotaSettings{Limit: 500, Offset: 20, Period: apigwtypes.QuotaPeriodTypeMonth},
	})
	require.NoError(t, err)
	upID := aws.ToString(up.Id)
	t.Cleanup(func() { _, _ = c.DeleteUsagePlan(ctx, &apigateway.DeleteUsagePlanInput{UsagePlanId: aws.String(upID)}) })
	key, err := c.CreateApiKey(ctx, &apigateway.CreateApiKeyInput{Name: aws.String("usage-plan-patch-key"), Enabled: true})
	require.NoError(t, err)
	keyID := aws.ToString(key.Id)
	t.Cleanup(func() { _, _ = c.DeleteApiKey(ctx, &apigateway.DeleteApiKeyInput{ApiKey: aws.String(keyID)}) })
	_, err = c.CreateUsagePlanKey(ctx, &apigateway.CreateUsagePlanKeyInput{
		UsagePlanId: aws.String(upID), KeyId: aws.String(keyID), KeyType: aws.String("API_KEY"),
	})
	require.NoError(t, err)

	patch := func(ops ...apigwtypes.PatchOperation) *apigateway.UpdateUsagePlanOutput {
		t.Helper()
		out, err := c.UpdateUsagePlan(ctx, &apigateway.UpdateUsagePlanInput{UsagePlanId: aws.String(upID), PatchOperations: ops})
		require.NoError(t, err)
		return out
	}

	got := patch(
		apigwPatchOp(apigwtypes.OpAdd, "/apiStages", apiStage),
		apigwPatchOp(apigwtypes.OpReplace, "/apiStages/"+apiStage+"/throttle/~1/GET/rateLimit", "50"),
		apigwPatchOp(apigwtypes.OpReplace, "/apiStages/"+apiStage+"/throttle/~1/GET/burstLimit", "100"),
		apigwPatchOp(apigwtypes.OpReplace, "/throttle/rateLimit", "10"),
		apigwPatchOp(apigwtypes.OpReplace, "/throttle/burstLimit", "20"),
		apigwPatchOp(apigwtypes.OpReplace, "/quota/period", "WEEK"),
		apigwPatchOp(apigwtypes.OpReplace, "/quota/limit", "700"),
		apigwPatchOp(apigwtypes.OpReplace, "/productCode", "prod-code"),
		apigwPatchOp(apigwtypes.OpReplace, "/name", "patched-plan-renamed"),
	)
	require.Len(t, got.ApiStages, 1)
	assert.Equal(t, apiID, aws.ToString(got.ApiStages[0].ApiId))
	assert.Equal(t, stage, aws.ToString(got.ApiStages[0].Stage))
	assert.Equal(t, map[string]apigwtypes.ThrottleSettings{"//GET": {RateLimit: 50, BurstLimit: 100}}, got.ApiStages[0].Throttle)
	assert.Equal(t, &apigwtypes.ThrottleSettings{RateLimit: 10, BurstLimit: 20}, got.Throttle)
	assert.Equal(t, &apigwtypes.QuotaSettings{Limit: 700, Offset: 20, Period: apigwtypes.QuotaPeriodTypeWeek}, got.Quota)
	assert.Equal(t, "prod-code", aws.ToString(got.ProductCode))
	assert.Equal(t, "patched-plan-renamed", aws.ToString(got.Name))

	// The range holds the plan's creation day, whichever side of midnight
	// the calls fell on.
	usage, err := c.GetUsage(ctx, &apigateway.GetUsageInput{
		UsagePlanId: aws.String(upID), KeyId: aws.String(keyID),
		StartDate: aws.String(before), EndDate: aws.String(time.Now().UTC().Format("2006-01-02")),
	})
	require.NoError(t, err)
	assert.Contains(t, usage.Items[keyID], []int64{0, 680}, "the offset comes off the initial period's limit")

	got = patch(
		apigwPatchOp(apigwtypes.OpRemove, "/apiStages/"+apiStage+"/throttle/~1/GET", ""),
		apigwPatchOp(apigwtypes.OpRemove, "/throttle", ""),
		apigwPatchOp(apigwtypes.OpRemove, "/quota", ""),
		apigwPatchOp(apigwtypes.OpRemove, "/productCode", ""),
	)
	require.Len(t, got.ApiStages, 1)
	assert.Empty(t, got.ApiStages[0].Throttle)
	assert.Nil(t, got.Throttle)
	assert.Nil(t, got.Quota)
	assert.Empty(t, aws.ToString(got.ProductCode))

	got = patch(apigwPatchOp(apigwtypes.OpRemove, "/apiStages", apiStage))
	assert.Empty(t, got.ApiStages)
	_, err = c.UpdateUsagePlan(ctx, &apigateway.UpdateUsagePlanInput{UsagePlanId: aws.String(upID),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatchOp(apigwtypes.OpRemove, "/apiStages", apiStage)}})
	requireAPIGWError[*apigwtypes.NotFoundException](t, err)
	assert.ErrorContains(t, err, "Invalid API Stage {api: "+apiID+", stage: "+stage+"} specified for usageplan "+upID)
	for _, value := range []string{"", "fakevalue"} {
		_, err = c.UpdateUsagePlan(ctx, &apigateway.UpdateUsagePlanInput{UsagePlanId: aws.String(upID),
			PatchOperations: []apigwtypes.PatchOperation{apigwPatchOp(apigwtypes.OpRemove, "/apiStages", value)}})
		requireAPIGWError[*apigwtypes.BadRequestException](t, err)
		assert.ErrorContains(t, err, "Invalid API Stage specified")
	}

	for _, op := range []apigwtypes.PatchOperation{
		apigwPatchOp(apigwtypes.OpRemove, "/name", ""),
		apigwPatchOp(apigwtypes.OpReplace, "/quota", "{}"),
		apigwPatchOp(apigwtypes.OpReplace, "/apiStages", apiStage),
		apigwPatchOp(apigwtypes.OpReplace, "/quota/period", "YEAR"),
	} {
		_, err := c.UpdateUsagePlan(ctx, &apigateway.UpdateUsagePlanInput{UsagePlanId: aws.String(upID), PatchOperations: []apigwtypes.PatchOperation{op}})
		assert.Equal(t, "BadRequestException", awsErrCode(err), "%s %s", op.Op, aws.ToString(op.Path))
	}
}
