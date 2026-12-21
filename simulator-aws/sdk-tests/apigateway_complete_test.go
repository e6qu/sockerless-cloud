package aws_sdk_test

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func apigwPatch(path, value string) apigwtypes.PatchOperation {
	return apigwtypes.PatchOperation{Op: apigwtypes.OpReplace, Path: aws.String(path), Value: aws.String(value)}
}

// TestAPIGateway_UpdateLifecycle patches each part of the REST API resource
// tree: UpdateRestApi, UpdateResource, UpdateMethod, UpdateMethodResponse,
// UpdateIntegration, UpdateModel, UpdateRequestValidator, UpdateDeployment
// and UpdateStage.
func TestAPIGateway_UpdateLifecycle(t *testing.T) {
	t.Parallel()
	c := apigwClient()

	api, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{Name: aws.String("update-lifecycle")})
	require.NoError(t, err)
	apiId := aws.ToString(api.Id)
	t.Cleanup(func() { _, _ = c.DeleteRestApi(ctx, &apigateway.DeleteRestApiInput{RestApiId: aws.String(apiId)}) })
	rootId := aws.ToString(api.RootResourceId)
	assert.Regexp(t, `^[a-z0-9]{10}$`, apiId, "the AWS CLI's examples record ten-character API IDs")
	assert.Regexp(t, `^[a-z0-9]{10}$`, rootId)

	upApi, err := c.UpdateRestApi(ctx, &apigateway.UpdateRestApiInput{
		RestApiId:       aws.String(apiId),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatch("/description", "renamed")},
	})
	require.NoError(t, err)
	assert.Equal(t, "renamed", aws.ToString(upApi.Description))

	res, err := c.CreateResource(ctx, &apigateway.CreateResourceInput{
		RestApiId: aws.String(apiId), ParentId: aws.String(rootId), PathPart: aws.String("widgets"),
	})
	require.NoError(t, err)
	resId := aws.ToString(res.Id)
	assert.Regexp(t, `^[a-z0-9]{6}$`, resId, "and six-character resource and deployment IDs")

	upRes, err := c.UpdateResource(ctx, &apigateway.UpdateResourceInput{
		RestApiId: aws.String(apiId), ResourceId: aws.String(resId),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatch("/pathPart", "gadgets")},
	})
	require.NoError(t, err)
	assert.Equal(t, "gadgets", aws.ToString(upRes.PathPart))

	_, err = c.PutMethod(ctx, &apigateway.PutMethodInput{
		RestApiId: aws.String(apiId), ResourceId: aws.String(resId),
		HttpMethod: aws.String("GET"), AuthorizationType: aws.String("NONE"),
	})
	require.NoError(t, err)

	upMethod, err := c.UpdateMethod(ctx, &apigateway.UpdateMethodInput{
		RestApiId: aws.String(apiId), ResourceId: aws.String(resId), HttpMethod: aws.String("GET"),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatch("/apiKeyRequired", "true")},
	})
	require.NoError(t, err)
	assert.True(t, aws.ToBool(upMethod.ApiKeyRequired))

	_, err = c.PutMethodResponse(ctx, &apigateway.PutMethodResponseInput{
		RestApiId: aws.String(apiId), ResourceId: aws.String(resId), HttpMethod: aws.String("GET"),
		StatusCode: aws.String("200"),
	})
	require.NoError(t, err)
	upMR, err := c.UpdateMethodResponse(ctx, &apigateway.UpdateMethodResponseInput{
		RestApiId: aws.String(apiId), ResourceId: aws.String(resId), HttpMethod: aws.String("GET"),
		StatusCode:      aws.String("200"),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatchOp(apigwtypes.OpAdd, "/responseModels/application~1json", "Empty")},
	})
	require.NoError(t, err)
	assert.Equal(t, "Empty", upMR.ResponseModels["application/json"])

	_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
		RestApiId: aws.String(apiId), ResourceId: aws.String(resId), HttpMethod: aws.String("GET"),
		Type: apigwtypes.IntegrationTypeMock,
	})
	require.NoError(t, err)
	upInt, err := c.UpdateIntegration(ctx, &apigateway.UpdateIntegrationInput{
		RestApiId: aws.String(apiId), ResourceId: aws.String(resId), HttpMethod: aws.String("GET"),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatch("/timeoutInMillis", "12000")},
	})
	require.NoError(t, err)
	assert.Equal(t, int32(12000), upInt.TimeoutInMillis)

	model, err := c.CreateModel(ctx, &apigateway.CreateModelInput{
		RestApiId: aws.String(apiId), Name: aws.String("Widget"),
		ContentType: aws.String("application/json"), Schema: aws.String(`{"type":"object"}`),
	})
	require.NoError(t, err)
	upModel, err := c.UpdateModel(ctx, &apigateway.UpdateModelInput{
		RestApiId: aws.String(apiId), ModelName: model.Name,
		PatchOperations: []apigwtypes.PatchOperation{apigwPatch("/description", "the widget model")},
	})
	require.NoError(t, err)
	assert.Equal(t, "the widget model", aws.ToString(upModel.Description))

	rv, err := c.CreateRequestValidator(ctx, &apigateway.CreateRequestValidatorInput{
		RestApiId: aws.String(apiId), Name: aws.String("v1"),
	})
	require.NoError(t, err)
	upRV, err := c.UpdateRequestValidator(ctx, &apigateway.UpdateRequestValidatorInput{
		RestApiId: aws.String(apiId), RequestValidatorId: rv.Id,
		PatchOperations: []apigwtypes.PatchOperation{apigwPatch("/validateRequestBody", "true")},
	})
	require.NoError(t, err)
	assert.True(t, upRV.ValidateRequestBody)

	dep, err := c.CreateDeployment(ctx, &apigateway.CreateDeploymentInput{RestApiId: aws.String(apiId)})
	require.NoError(t, err)
	depId := aws.ToString(dep.Id)
	assert.Regexp(t, `^[a-z0-9]{6}$`, depId)
	upDep, err := c.UpdateDeployment(ctx, &apigateway.UpdateDeploymentInput{
		RestApiId: aws.String(apiId), DeploymentId: aws.String(depId),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatch("/description", "prod deploy")},
	})
	require.NoError(t, err)
	assert.Equal(t, "prod deploy", aws.ToString(upDep.Description))

	stage, err := c.CreateStage(ctx, &apigateway.CreateStageInput{
		RestApiId: aws.String(apiId), StageName: aws.String("prod"), DeploymentId: aws.String(depId),
	})
	require.NoError(t, err)
	_ = stage
	dep2, err := c.CreateDeployment(ctx, &apigateway.CreateDeploymentInput{RestApiId: aws.String(apiId)})
	require.NoError(t, err)
	upStage, err := c.UpdateStage(ctx, &apigateway.UpdateStageInput{
		RestApiId: aws.String(apiId), StageName: aws.String("prod"),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatch("/deploymentId", aws.ToString(dep2.Id))},
	})
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(dep2.Id), aws.ToString(upStage.DeploymentId))

	_, err = c.FlushStageCache(ctx, &apigateway.FlushStageCacheInput{RestApiId: aws.String(apiId), StageName: aws.String("prod")})
	require.NoError(t, err)
	_, err = c.FlushStageAuthorizersCache(ctx, &apigateway.FlushStageAuthorizersCacheInput{RestApiId: aws.String(apiId), StageName: aws.String("prod")})
	require.NoError(t, err)
}

func TestAPIGateway_ImportAndTag(t *testing.T) {
	t.Parallel()
	c := apigwClient()

	openapi := []byte(`{"openapi":"3.0.1","info":{"title":"imported-api","version":"1.0"},"paths":{"/ping":{"get":{"responses":{"200":{"description":"ok"}}}}}}`)
	imp, err := c.ImportRestApi(ctx, &apigateway.ImportRestApiInput{Body: openapi})
	require.NoError(t, err)
	impId := aws.ToString(imp.Id)
	require.NotEmpty(t, impId)
	t.Cleanup(func() { _, _ = c.DeleteRestApi(ctx, &apigateway.DeleteRestApiInput{RestApiId: aws.String(impId)}) })
	assert.Equal(t, "imported-api", aws.ToString(imp.Name))

	resources, err := c.GetResources(ctx, &apigateway.GetResourcesInput{RestApiId: aws.String(impId)})
	require.NoError(t, err)
	var hasPing bool
	for _, r := range resources.Items {
		if aws.ToString(r.Path) == "/ping" {
			hasPing = true
		}
	}
	assert.True(t, hasPing, "imported API should carry the /ping resource")

	// PutRestApi replaces the resource tree with the new OpenAPI body.
	openapi2 := []byte(`{"openapi":"3.0.1","info":{"title":"imported-api","version":"2.0"},"paths":{"/pong":{"post":{"responses":{"200":{"description":"ok"}}}}}}`)
	_, err = c.PutRestApi(ctx, &apigateway.PutRestApiInput{
		RestApiId: aws.String(impId), Body: openapi2, Mode: apigwtypes.PutModeOverwrite,
	})
	require.NoError(t, err)
	resources2, err := c.GetResources(ctx, &apigateway.GetResourcesInput{RestApiId: aws.String(impId)})
	require.NoError(t, err)
	var hasPong, stillPing bool
	for _, r := range resources2.Items {
		switch aws.ToString(r.Path) {
		case "/pong":
			hasPong = true
		case "/ping":
			stillPing = true
		}
	}
	assert.True(t, hasPong, "overwrite should add /pong")
	assert.False(t, stillPing, "overwrite should drop /ping")

	csv := []byte("name,key\nkey-one,abcdefghij1234567890\nkey-two,zyxwvutsrq0987654321\n")
	impKeys, err := c.ImportApiKeys(ctx, &apigateway.ImportApiKeysInput{
		Body: csv, Format: apigwtypes.ApiKeysFormatCsv,
	})
	require.NoError(t, err)
	require.Len(t, impKeys.Ids, 2)
	for _, id := range impKeys.Ids {
		t.Cleanup(func() { _, _ = c.DeleteApiKey(ctx, &apigateway.DeleteApiKeyInput{ApiKey: aws.String(id)}) })
	}

	arn := "arn:aws:apigateway:us-east-1::/restapis/" + impId
	_, err = c.TagResource(ctx, &apigateway.TagResourceInput{
		ResourceArn: aws.String(arn), Tags: map[string]string{"team": "platform", "env": "test"},
	})
	require.NoError(t, err)
	tags, err := c.GetTags(ctx, &apigateway.GetTagsInput{ResourceArn: aws.String(arn)})
	require.NoError(t, err)
	assert.Equal(t, "platform", tags.Tags["team"])

	_, err = c.UntagResource(ctx, &apigateway.UntagResourceInput{
		ResourceArn: aws.String(arn), TagKeys: []string{"env"},
	})
	require.NoError(t, err)
	tags2, err := c.GetTags(ctx, &apigateway.GetTagsInput{ResourceArn: aws.String(arn)})
	require.NoError(t, err)
	_, has := tags2.Tags["env"]
	assert.False(t, has, "untag should drop env")
	assert.Equal(t, "platform", tags2.Tags["team"])
}

// TestAPIGateway_UsageAndAccess covers UpdateUsage and the domain-name
// access-association operations.
func TestAPIGateway_UsageAndAccess(t *testing.T) {
	t.Parallel()
	c := apigwClient()

	up, err := c.CreateUsagePlan(ctx, &apigateway.CreateUsagePlanInput{
		Name:  aws.String("plan"),
		Quota: &apigwtypes.QuotaSettings{Limit: 1000, Period: apigwtypes.QuotaPeriodTypeMonth},
	})
	require.NoError(t, err)
	upId := aws.ToString(up.Id)
	t.Cleanup(func() { _, _ = c.DeleteUsagePlan(ctx, &apigateway.DeleteUsagePlanInput{UsagePlanId: aws.String(upId)}) })
	key, err := c.CreateApiKey(ctx, &apigateway.CreateApiKeyInput{Name: aws.String("uk"), Enabled: true})
	require.NoError(t, err)
	keyId := aws.ToString(key.Id)
	t.Cleanup(func() { _, _ = c.DeleteApiKey(ctx, &apigateway.DeleteApiKeyInput{ApiKey: aws.String(keyId)}) })
	_, err = c.CreateUsagePlanKey(ctx, &apigateway.CreateUsagePlanKeyInput{
		UsagePlanId: aws.String(upId), KeyId: aws.String(keyId), KeyType: aws.String("API_KEY"),
	})
	require.NoError(t, err)
	usage, err := c.UpdateUsage(ctx, &apigateway.UpdateUsageInput{
		UsagePlanId: aws.String(upId), KeyId: aws.String(keyId),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatch("/remaining", "500")},
	})
	require.NoError(t, err)
	assert.Equal(t, upId, aws.ToString(usage.UsagePlanId))
	require.Contains(t, usage.Items, keyId)

	const domainName = "complete-access.example.com"
	domain, err := c.CreateDomainName(ctx, &apigateway.CreateDomainNameInput{
		DomainName:            aws.String(domainName),
		CertificateArn:        aws.String(importELBv2Certificate(t, domainName)),
		EndpointConfiguration: &apigwtypes.EndpointConfiguration{Types: []apigwtypes.EndpointType{apigwtypes.EndpointTypePrivate}},
		Policy:                aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"execute-api:Invoke","Resource":"execute-api:/*"}]}`),
	})
	require.NoError(t, err)
	domainID := aws.ToString(domain.DomainNameId)
	t.Cleanup(func() {
		_, _ = c.DeleteDomainName(ctx, &apigateway.DeleteDomainNameInput{DomainName: aws.String(domainName), DomainNameId: aws.String(domainID)})
	})
	domainArn := aws.ToString(domain.DomainNameArn)
	assert.Equal(t, apigwtypes.IpAddressTypeDualstack, domain.EndpointConfiguration.IpAddressType, "a private domain name is dualstack, its only option")
	_, err = c.CreateDomainName(ctx, &apigateway.CreateDomainNameInput{
		DomainName: aws.String(domainName), CertificateArn: domain.CertificateArn, Policy: domain.Policy,
		EndpointConfiguration: &apigwtypes.EndpointConfiguration{Types: []apigwtypes.EndpointType{apigwtypes.EndpointTypePrivate}, IpAddressType: apigwtypes.IpAddressTypeIpv4},
	})
	var refused *apigwtypes.BadRequestException
	require.ErrorAs(t, err, &refused, "a private domain name for IPv4 alone is refused")
	require.Regexp(t, `^arn:aws:apigateway:us-east-1:\d{12}:/domainnames/`+regexp.QuoteMeta(domainName)+`\+`+regexp.QuoteMeta(domainID)+`$`, domainArn)
	associate := func(source string) (*apigateway.CreateDomainNameAccessAssociationOutput, error) {
		return c.CreateDomainNameAccessAssociation(ctx, &apigateway.CreateDomainNameAccessAssociationInput{
			DomainNameArn: aws.String(domainArn), AccessAssociationSource: aws.String(source),
			AccessAssociationSourceType: apigwtypes.AccessAssociationSourceTypeVpce,
		})
	}

	assoc, err := associate("vpce-0123456789abcdef0")
	require.NoError(t, err)
	assocArn := aws.ToString(assoc.DomainNameAccessAssociationArn)
	assert.Equal(t, strings.Replace(domainArn, ":/domainnames/", ":/domainnameaccessassociations/domainname/", 1)+"/vpcesource/vpce-0123456789abcdef0", assocArn)
	assert.Equal(t, domainArn, aws.ToString(assoc.DomainNameArn))
	assert.Equal(t, "vpce-0123456789abcdef0", aws.ToString(assoc.AccessAssociationSource))

	var conflict *apigwtypes.ConflictException
	_, err = associate("vpce-0123456789abcdef0")
	require.ErrorAs(t, err, &conflict, "an endpoint associates with a domain name once")
	var badRequest *apigwtypes.BadRequestException
	_, err = c.CreateDomainNameAccessAssociation(ctx, &apigateway.CreateDomainNameAccessAssociationInput{
		DomainNameArn: aws.String("arn:aws:apigateway:us-east-1::/domainnames/" + domainName), AccessAssociationSource: aws.String("vpce-0123456789abcdef0"),
		AccessAssociationSourceType: apigwtypes.AccessAssociationSourceTypeVpce,
	})
	require.ErrorAs(t, err, &badRequest, "only a private domain name takes an access association")

	list, err := c.GetDomainNameAccessAssociations(ctx, &apigateway.GetDomainNameAccessAssociationsInput{})
	require.NoError(t, err)
	var found bool
	for _, a := range list.Items {
		if aws.ToString(a.DomainNameAccessAssociationArn) == assocArn {
			found = true
		}
	}
	assert.True(t, found, "created access association should be listed")
	owned := func(owner apigwtypes.ResourceOwner) (associations, domains []string) {
		list, err := c.GetDomainNameAccessAssociations(ctx, &apigateway.GetDomainNameAccessAssociationsInput{ResourceOwner: owner})
		require.NoError(t, err)
		for _, a := range list.Items {
			associations = append(associations, aws.ToString(a.DomainNameAccessAssociationArn))
		}
		names, err := c.GetDomainNames(ctx, &apigateway.GetDomainNamesInput{ResourceOwner: owner, Limit: aws.Int32(500)})
		require.NoError(t, err)
		for _, d := range names.Items {
			domains = append(domains, aws.ToString(d.DomainNameArn))
		}
		return associations, domains
	}
	associations, domains := owned(apigwtypes.ResourceOwnerSelf)
	assert.Contains(t, associations, assocArn, "SELF lists the caller's own access associations")
	assert.Contains(t, domains, domainArn)
	associations, domains = owned(apigwtypes.ResourceOwnerOtherAccounts)
	assert.NotContains(t, associations, assocArn, "OTHER_ACCOUNTS lists only what other accounts own")
	assert.NotContains(t, domains, domainArn)

	// Reject removes a pending association, so create a second one to reject.
	assoc2, err := associate("vpce-0fedcba9876543210")
	require.NoError(t, err)
	_, err = c.RejectDomainNameAccessAssociation(ctx, &apigateway.RejectDomainNameAccessAssociationInput{
		DomainNameAccessAssociationArn: assoc2.DomainNameAccessAssociationArn,
		DomainNameArn:                  aws.String(domainArn),
	})
	require.NoError(t, err)

	_, err = c.DeleteDomainNameAccessAssociation(ctx, &apigateway.DeleteDomainNameAccessAssociationInput{
		DomainNameAccessAssociationArn: aws.String(assocArn),
	})
	require.NoError(t, err)
}

// TestAPIGateway_UsageExtension grants an API key a quota extension with
// UpdateUsage and reads it back through GetUsage's daily logs, one key per
// page, until the key's deletion takes it out of the plan.
func TestAPIGateway_UsageExtension(t *testing.T) {
	t.Parallel()
	c := apigwClient()

	up, err := c.CreateUsagePlan(ctx, &apigateway.CreateUsagePlanInput{
		Name:  aws.String("daily-plan"),
		Quota: &apigwtypes.QuotaSettings{Limit: 1000, Period: apigwtypes.QuotaPeriodTypeDay},
	})
	require.NoError(t, err)
	upID := aws.ToString(up.Id)
	t.Cleanup(func() { _, _ = c.DeleteUsagePlan(ctx, &apigateway.DeleteUsagePlanInput{UsagePlanId: aws.String(upID)}) })
	var keyIDs []string
	for _, name := range []string{"usage-a", "usage-b"} {
		key, err := c.CreateApiKey(ctx, &apigateway.CreateApiKeyInput{Name: aws.String(name), Enabled: true})
		require.NoError(t, err)
		keyID := aws.ToString(key.Id)
		t.Cleanup(func() { _, _ = c.DeleteApiKey(ctx, &apigateway.DeleteApiKeyInput{ApiKey: aws.String(keyID)}) })
		_, err = c.CreateUsagePlanKey(ctx, &apigateway.CreateUsagePlanKeyInput{
			UsagePlanId: aws.String(upID), KeyId: aws.String(keyID), KeyType: aws.String("API_KEY"),
		})
		require.NoError(t, err)
		keyIDs = append(keyIDs, keyID)
	}
	extended := keyIDs[0]

	granted, err := c.UpdateUsage(ctx, &apigateway.UpdateUsageInput{
		UsagePlanId: aws.String(upID), KeyId: aws.String(extended),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatch("/remaining", "500")},
	})
	require.NoError(t, err)
	assert.Equal(t, map[string][][]int64{extended: {{0, 500}}}, granted.Items)
	today, err := time.Parse("2006-01-02", aws.ToString(granted.StartDate))
	require.NoError(t, err)
	day := func(offset int) *string { return aws.String(today.AddDate(0, 0, offset).Format("2006-01-02")) }

	usage, err := c.GetUsage(ctx, &apigateway.GetUsageInput{
		UsagePlanId: aws.String(upID), KeyId: aws.String(extended), StartDate: day(-1), EndDate: day(1),
	})
	require.NoError(t, err)
	assert.Equal(t, map[string][][]int64{extended: {{0, 1000}, {0, 500}, {0, 1000}}}, usage.Items)

	seen := map[string][][]int64{}
	pages := apigateway.NewGetUsagePaginator(c, &apigateway.GetUsageInput{
		UsagePlanId: aws.String(upID), StartDate: day(0), EndDate: day(0), Limit: aws.Int32(1),
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		for k, v := range page.Items {
			seen[k] = v
		}
	}
	assert.Equal(t, map[string][][]int64{keyIDs[0]: {{0, 500}}, keyIDs[1]: {{0, 1000}}}, seen)

	_, err = c.GetUsage(ctx, &apigateway.GetUsageInput{UsagePlanId: aws.String(upID), StartDate: day(1), EndDate: day(0)})
	assert.Equal(t, "BadRequestException", awsErrCode(err))
	_, err = c.UpdateUsage(ctx, &apigateway.UpdateUsageInput{
		UsagePlanId: aws.String(upID), KeyId: aws.String(extended),
		PatchOperations: []apigwtypes.PatchOperation{{Op: apigwtypes.OpAdd, Path: aws.String("/remaining"), Value: aws.String("10")}},
	})
	assert.Equal(t, "BadRequestException", awsErrCode(err))

	_, err = c.DeleteApiKey(ctx, &apigateway.DeleteApiKeyInput{ApiKey: aws.String(extended)})
	require.NoError(t, err)
	keys, err := c.GetUsagePlanKeys(ctx, &apigateway.GetUsagePlanKeysInput{UsagePlanId: aws.String(upID)})
	require.NoError(t, err)
	require.Len(t, keys.Items, 1)
	assert.Equal(t, keyIDs[1], aws.ToString(keys.Items[0].Id))
	_, err = c.GetUsage(ctx, &apigateway.GetUsageInput{UsagePlanId: aws.String(upID), KeyId: aws.String(extended), StartDate: day(0), EndDate: day(0)})
	assert.Equal(t, "NotFoundException", awsErrCode(err))
}
