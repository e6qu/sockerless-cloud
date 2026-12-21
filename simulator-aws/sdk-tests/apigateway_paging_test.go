package aws_sdk_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type apigwPaginator[O any] interface {
	HasMorePages() bool
	NextPage(context.Context, ...func(*apigateway.Options)) (*O, error)
}

// apigwAll reads every page a paginator offers.
func apigwAll[O, T any](t *testing.T, p apigwPaginator[O], items func(*O) []T) []T {
	t.Helper()
	var all []T
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		require.NoError(t, err)
		all = append(all, items(page)...)
	}
	return all
}

func TestAPIGateway_ListsPageOnPositionAndLimit(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	api, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{Name: aws.String("sdk-paging-api")})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteRestApi(ctx, &apigateway.DeleteRestApiInput{RestApiId: api.Id}) })

	for i := range 30 {
		_, err := c.CreateModel(ctx, &apigateway.CreateModelInput{
			RestApiId: api.Id, Name: aws.String(fmt.Sprintf("Model%02d", i)),
			ContentType: aws.String("application/json"), Schema: aws.String(`{"type":"object"}`),
		})
		require.NoError(t, err)
	}

	first, err := c.GetModels(ctx, &apigateway.GetModelsInput{RestApiId: api.Id})
	require.NoError(t, err)
	assert.Len(t, first.Items, 25, "a list answers 25 items unless asked for more")
	require.NotEmpty(t, aws.ToString(first.Position))

	models := apigwAll(t, apigateway.NewGetModelsPaginator(c, &apigateway.GetModelsInput{RestApiId: api.Id, Limit: aws.Int32(7)}),
		func(o *apigateway.GetModelsOutput) []apigwtypes.Model { return o.Items })
	var names []string
	for _, m := range models {
		names = append(names, aws.ToString(m.Name))
	}
	assert.Len(t, names, 32, "every model, the defaults included, appears once across the pages")
	assert.Contains(t, names, "Empty")
	assert.Contains(t, names, "Error")
	assert.Contains(t, names, "Model29")

	_, err = c.GetModels(ctx, &apigateway.GetModelsInput{RestApiId: api.Id, Position: aws.String("not-a-position")})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)
}

func TestAPIGateway_ApiKeyListFiltersAndHidesValues(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	name := uniquename.New("sdk-filter-key")
	key, err := c.CreateApiKey(ctx, &apigateway.CreateApiKeyInput{Name: aws.String(name), CustomerId: aws.String("customer-7"), Enabled: true})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteApiKey(ctx, &apigateway.DeleteApiKeyInput{ApiKey: key.Id}) })
	require.NotEmpty(t, aws.ToString(key.Value), "CreateApiKey answers the key's value")

	got, err := c.GetApiKey(ctx, &apigateway.GetApiKeyInput{ApiKey: key.Id})
	require.NoError(t, err)
	assert.Empty(t, aws.ToString(got.Value), "GetApiKey leaves out the value unless includeValue is set")
	got, err = c.GetApiKey(ctx, &apigateway.GetApiKeyInput{ApiKey: key.Id, IncludeValue: aws.Bool(true)})
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(key.Value), aws.ToString(got.Value))

	byName, err := c.GetApiKeys(ctx, &apigateway.GetApiKeysInput{NameQuery: aws.String(name)})
	require.NoError(t, err)
	require.Len(t, byName.Items, 1)
	assert.Empty(t, aws.ToString(byName.Items[0].Value))

	byCustomer, err := c.GetApiKeys(ctx, &apigateway.GetApiKeysInput{NameQuery: aws.String(name), CustomerId: aws.String("customer-7"), IncludeValues: aws.Bool(true)})
	require.NoError(t, err)
	require.Len(t, byCustomer.Items, 1)
	assert.Equal(t, aws.ToString(key.Value), aws.ToString(byCustomer.Items[0].Value))

	other, err := c.GetApiKeys(ctx, &apigateway.GetApiKeysInput{NameQuery: aws.String(name), CustomerId: aws.String("customer-8")})
	require.NoError(t, err)
	assert.Empty(t, other.Items)

	plan, err := c.CreateUsagePlan(ctx, &apigateway.CreateUsagePlanInput{Name: aws.String(name + "-plan")})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteUsagePlan(ctx, &apigateway.DeleteUsagePlanInput{UsagePlanId: plan.Id}) })
	_, err = c.CreateUsagePlanKey(ctx, &apigateway.CreateUsagePlanKeyInput{UsagePlanId: plan.Id, KeyId: key.Id, KeyType: aws.String("API_KEY")})
	require.NoError(t, err)
	plans, err := c.GetUsagePlans(ctx, &apigateway.GetUsagePlansInput{KeyId: key.Id})
	require.NoError(t, err)
	require.Len(t, plans.Items, 1)
	assert.Equal(t, aws.ToString(plan.Id), aws.ToString(plans.Items[0].Id))

	planKeys, err := c.GetUsagePlanKeys(ctx, &apigateway.GetUsagePlanKeysInput{UsagePlanId: plan.Id, NameQuery: aws.String("no-such")})
	require.NoError(t, err)
	assert.Empty(t, planKeys.Items)
}

func TestAPIGateway_ModelReferencesNameDefinedModels(t *testing.T) {
	t.Parallel()
	c := apigwClient()
	api, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{Name: aws.String("sdk-model-refs-api")})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteRestApi(ctx, &apigateway.DeleteRestApiInput{RestApiId: api.Id}) })

	empty, err := c.GetModel(ctx, &apigateway.GetModelInput{RestApiId: api.Id, ModelName: aws.String("Empty")})
	require.NoError(t, err)
	assert.Equal(t, "This is a default empty schema model", aws.ToString(empty.Description))
	assert.Equal(t, "application/json", aws.ToString(empty.ContentType))
	_, err = c.CreateModel(ctx, &apigateway.CreateModelInput{RestApiId: api.Id, Name: aws.String("Error"),
		ContentType: aws.String("application/json"), Schema: aws.String(`{"type":"object"}`)})
	requireAPIGWError[*apigwtypes.ConflictException](t, err)

	_, err = c.PutMethod(ctx, &apigateway.PutMethodInput{RestApiId: api.Id, ResourceId: api.RootResourceId,
		HttpMethod: aws.String("POST"), AuthorizationType: aws.String("NONE"),
		RequestModels: map[string]string{"application/json": "Missing"}})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)
	_, err = c.PutMethod(ctx, &apigateway.PutMethodInput{RestApiId: api.Id, ResourceId: api.RootResourceId,
		HttpMethod: aws.String("POST"), AuthorizationType: aws.String("NONE"),
		RequestModels: map[string]string{"application/json": "Empty"}})
	require.NoError(t, err)

	_, err = c.PutMethodResponse(ctx, &apigateway.PutMethodResponseInput{RestApiId: api.Id, ResourceId: api.RootResourceId,
		HttpMethod: aws.String("POST"), StatusCode: aws.String("400"), ResponseModels: map[string]string{"application/json": "Nope"}})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)
	_, err = c.PutMethodResponse(ctx, &apigateway.PutMethodResponseInput{RestApiId: api.Id, ResourceId: api.RootResourceId,
		HttpMethod: aws.String("POST"), StatusCode: aws.String("400"), ResponseModels: map[string]string{"application/json": "Error"}})
	require.NoError(t, err)
	_, err = c.UpdateMethodResponse(ctx, &apigateway.UpdateMethodResponseInput{RestApiId: api.Id, ResourceId: api.RootResourceId,
		HttpMethod: aws.String("POST"), StatusCode: aws.String("400"),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatchOp(apigwtypes.OpAdd, "/responseModels/application~1xml", "Nope")}})
	requireAPIGWError[*apigwtypes.BadRequestException](t, err)

	// A model a method request or method response names stays until the
	// reference goes.
	_, err = c.DeleteModel(ctx, &apigateway.DeleteModelInput{RestApiId: api.Id, ModelName: aws.String("Empty")})
	requireAPIGWError[*apigwtypes.ConflictException](t, err)
	assert.ErrorContains(t, err, "Cannot delete model 'Empty', is referenced in method request: //POST")
	_, err = c.DeleteModel(ctx, &apigateway.DeleteModelInput{RestApiId: api.Id, ModelName: aws.String("Error")})
	requireAPIGWError[*apigwtypes.ConflictException](t, err)
	_, err = c.DeleteMethodResponse(ctx, &apigateway.DeleteMethodResponseInput{RestApiId: api.Id,
		ResourceId: api.RootResourceId, HttpMethod: aws.String("POST"), StatusCode: aws.String("400")})
	require.NoError(t, err)
	_, err = c.DeleteModel(ctx, &apigateway.DeleteModelInput{RestApiId: api.Id, ModelName: aws.String("Error")})
	require.NoError(t, err)
	_, err = c.DeleteMethod(ctx, &apigateway.DeleteMethodInput{RestApiId: api.Id,
		ResourceId: api.RootResourceId, HttpMethod: aws.String("POST")})
	require.NoError(t, err)
	_, err = c.DeleteModel(ctx, &apigateway.DeleteModelInput{RestApiId: api.Id, ModelName: aws.String("Empty")})
	require.NoError(t, err)
}
