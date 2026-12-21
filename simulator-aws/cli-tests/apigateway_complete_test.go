package aws_cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestAPIGatewayCompleteCLIUpdateLifecycle covers update-rest-api,
// update-resource, update-method, update-method-response, update-integration,
// update-model, update-request-validator, update-deployment, update-stage,
// flush-stage-cache and flush-stage-authorizers-cache.
func TestAPIGatewayCompleteCLIUpdateLifecycle(t *testing.T) {
	t.Parallel()
	var api struct {
		ID             string `json:"id"`
		RootResourceID string `json:"rootResourceId"`
		Description    string `json:"description"`
	}
	out := runCLI(t, awsCLI("apigateway", "create-rest-api", "--name", "cli-complete"))
	require.NoError(t, json.Unmarshal([]byte(out), &api))
	require.NotEmpty(t, api.ID)
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", api.ID)) })

	out = runCLI(t, awsCLI("apigateway", "update-rest-api", "--rest-api-id", api.ID,
		"--patch-operations", "op=replace,path=/description,value=renamed"))
	require.NoError(t, json.Unmarshal([]byte(out), &api))
	assert.Equal(t, "renamed", api.Description)

	var res struct {
		ID       string `json:"id"`
		PathPart string `json:"pathPart"`
	}
	out = runCLI(t, awsCLI("apigateway", "create-resource", "--rest-api-id", api.ID,
		"--parent-id", api.RootResourceID, "--path-part", "widgets"))
	require.NoError(t, json.Unmarshal([]byte(out), &res))
	assert.Regexp(t, `^[a-z0-9]{10}$`, api.RootResourceID, "the AWS CLI's examples record a ten-character root resource ID")
	assert.Regexp(t, `^[a-z0-9]{6}$`, res.ID, "and six-character child resource and deployment IDs")

	out = runCLI(t, awsCLI("apigateway", "update-resource", "--rest-api-id", api.ID,
		"--resource-id", res.ID, "--patch-operations", "op=replace,path=/pathPart,value=gadgets"))
	require.NoError(t, json.Unmarshal([]byte(out), &res))
	assert.Equal(t, "gadgets", res.PathPart)

	runCLI(t, awsCLI("apigateway", "put-method", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--authorization-type", "NONE"))
	var method struct {
		ApiKeyRequired bool `json:"apiKeyRequired"`
	}
	out = runCLI(t, awsCLI("apigateway", "update-method", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--patch-operations", "op=replace,path=/apiKeyRequired,value=true"))
	require.NoError(t, json.Unmarshal([]byte(out), &method))
	assert.True(t, method.ApiKeyRequired)

	runCLI(t, awsCLI("apigateway", "put-method-response", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--status-code", "200"))
	runCLI(t, awsCLI("apigateway", "update-method-response", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--status-code", "200",
		"--patch-operations", "op=add,path=/responseModels/application~1json,value=Empty"))

	runCLI(t, awsCLI("apigateway", "put-integration", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--type", "MOCK"))
	var integration struct {
		TimeoutInMillis int `json:"timeoutInMillis"`
	}
	out = runCLI(t, awsCLI("apigateway", "update-integration", "--rest-api-id", api.ID, "--resource-id", res.ID,
		"--http-method", "GET", "--patch-operations", "op=replace,path=/timeoutInMillis,value=12000"))
	require.NoError(t, json.Unmarshal([]byte(out), &integration))
	assert.Equal(t, 12000, integration.TimeoutInMillis)

	var model struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	out = runCLI(t, awsCLI("apigateway", "create-model", "--rest-api-id", api.ID, "--name", "Widget",
		"--content-type", "application/json", "--schema", `{"type":"object"}`))
	require.NoError(t, json.Unmarshal([]byte(out), &model))
	out = runCLI(t, awsCLI("apigateway", "update-model", "--rest-api-id", api.ID, "--model-name", model.Name,
		"--patch-operations", "op=replace,path=/description,value=widget-model"))
	require.NoError(t, json.Unmarshal([]byte(out), &model))
	assert.Equal(t, "widget-model", model.Description)

	var rv struct {
		ID                  string `json:"id"`
		ValidateRequestBody bool   `json:"validateRequestBody"`
	}
	out = runCLI(t, awsCLI("apigateway", "create-request-validator", "--rest-api-id", api.ID, "--name", "v1"))
	require.NoError(t, json.Unmarshal([]byte(out), &rv))
	out = runCLI(t, awsCLI("apigateway", "update-request-validator", "--rest-api-id", api.ID,
		"--request-validator-id", rv.ID, "--patch-operations", "op=replace,path=/validateRequestBody,value=true"))
	require.NoError(t, json.Unmarshal([]byte(out), &rv))
	assert.True(t, rv.ValidateRequestBody)

	var dep struct {
		ID          string `json:"id"`
		Description string `json:"description"`
	}
	out = runCLI(t, awsCLI("apigateway", "create-deployment", "--rest-api-id", api.ID))
	require.NoError(t, json.Unmarshal([]byte(out), &dep))
	assert.Regexp(t, `^[a-z0-9]{6}$`, dep.ID)
	out = runCLI(t, awsCLI("apigateway", "update-deployment", "--rest-api-id", api.ID,
		"--deployment-id", dep.ID, "--patch-operations", "op=replace,path=/description,value=prod-deploy"))
	require.NoError(t, json.Unmarshal([]byte(out), &dep))
	assert.Equal(t, "prod-deploy", dep.Description)

	runCLI(t, awsCLI("apigateway", "create-stage", "--rest-api-id", api.ID,
		"--stage-name", "prod", "--deployment-id", dep.ID))
	var dep2 struct {
		ID string `json:"id"`
	}
	out = runCLI(t, awsCLI("apigateway", "create-deployment", "--rest-api-id", api.ID))
	require.NoError(t, json.Unmarshal([]byte(out), &dep2))
	var stage struct {
		DeploymentID string `json:"deploymentId"`
	}
	out = runCLI(t, awsCLI("apigateway", "update-stage", "--rest-api-id", api.ID, "--stage-name", "prod",
		"--patch-operations", "op=replace,path=/deploymentId,value="+dep2.ID))
	require.NoError(t, json.Unmarshal([]byte(out), &stage))
	assert.Equal(t, dep2.ID, stage.DeploymentID)

	runCLI(t, awsCLI("apigateway", "flush-stage-cache", "--rest-api-id", api.ID, "--stage-name", "prod"))
	runCLI(t, awsCLI("apigateway", "flush-stage-authorizers-cache", "--rest-api-id", api.ID, "--stage-name", "prod"))
}

func TestAPIGatewayCompleteCLIImportAndTag(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	openapi := filepath.Join(dir, "api.json")
	require.NoError(t, os.WriteFile(openapi,
		[]byte(`{"openapi":"3.0.1","info":{"title":"cli-imported","version":"1.0"},"paths":{"/ping":{"get":{"responses":{"200":{"description":"ok"}}}}}}`), 0o644))

	var imp struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	out := runCLI(t, awsCLI("apigateway", "import-rest-api", "--body", "fileb://"+openapi))
	require.NoError(t, json.Unmarshal([]byte(out), &imp))
	require.NotEmpty(t, imp.ID)
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", imp.ID)) })
	assert.Equal(t, "cli-imported", imp.Name)

	openapi2 := filepath.Join(dir, "api2.json")
	require.NoError(t, os.WriteFile(openapi2,
		[]byte(`{"openapi":"3.0.1","info":{"title":"cli-imported","version":"2.0"},"paths":{"/pong":{"post":{"responses":{"200":{"description":"ok"}}}}}}`), 0o644))
	runCLI(t, awsCLI("apigateway", "put-rest-api", "--rest-api-id", imp.ID,
		"--mode", "overwrite", "--body", "fileb://"+openapi2))

	var resources struct {
		Items []struct {
			Path string `json:"path"`
		} `json:"items"`
	}
	out = runCLI(t, awsCLI("apigateway", "get-resources", "--rest-api-id", imp.ID))
	require.NoError(t, json.Unmarshal([]byte(out), &resources))
	var hasPong bool
	for _, r := range resources.Items {
		if r.Path == "/pong" {
			hasPong = true
		}
	}
	assert.True(t, hasPong, "overwrite should add /pong")

	csv := filepath.Join(dir, "keys.csv")
	require.NoError(t, os.WriteFile(csv,
		[]byte("name,key\ncli-key-one,abcdefghij1234567890\ncli-key-two,zyxwvutsrq0987654321\n"), 0o644))
	var keys struct {
		IDs []string `json:"ids"`
	}
	out = runCLI(t, awsCLI("apigateway", "import-api-keys", "--body", "fileb://"+csv, "--format", "csv"))
	require.NoError(t, json.Unmarshal([]byte(out), &keys))
	require.Len(t, keys.IDs, 2)
	for _, id := range keys.IDs {
		id := id
		t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-api-key", "--api-key", id)) })
	}

	arn := "arn:aws:apigateway:us-east-1::/restapis/" + imp.ID
	runCLI(t, awsCLI("apigateway", "tag-resource", "--resource-arn", arn, "--tags", "team=platform,env=test"))
	var tags struct {
		Tags map[string]string `json:"tags"`
	}
	out = runCLI(t, awsCLI("apigateway", "get-tags", "--resource-arn", arn))
	require.NoError(t, json.Unmarshal([]byte(out), &tags))
	assert.Equal(t, "platform", tags.Tags["team"])

	runCLI(t, awsCLI("apigateway", "untag-resource", "--resource-arn", arn, "--tag-keys", "env"))
	out = runCLI(t, awsCLI("apigateway", "get-tags", "--resource-arn", arn))
	tags.Tags = nil
	require.NoError(t, json.Unmarshal([]byte(out), &tags))
	_, has := tags.Tags["env"]
	assert.False(t, has, "untag should drop env")
}

// TestAPIGatewayCompleteCLIUsageAndAccess covers update-usage and the
// domain-name access-association operations.
func TestAPIGatewayCompleteCLIUsageAndAccess(t *testing.T) {
	t.Parallel()
	var up struct {
		ID string `json:"id"`
	}
	out := runCLI(t, awsCLI("apigateway", "create-usage-plan", "--name", "cli-plan",
		"--quota", "limit=1000,period=MONTH"))
	require.NoError(t, json.Unmarshal([]byte(out), &up))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-usage-plan", "--usage-plan-id", up.ID)) })
	var key struct {
		ID string `json:"id"`
	}
	out = runCLI(t, awsCLI("apigateway", "create-api-key", "--name", "cli-uk", "--enabled"))
	require.NoError(t, json.Unmarshal([]byte(out), &key))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-api-key", "--api-key", key.ID)) })
	runCLI(t, awsCLI("apigateway", "create-usage-plan-key", "--usage-plan-id", up.ID,
		"--key-id", key.ID, "--key-type", "API_KEY"))
	var usage struct {
		UsagePlanID string `json:"usagePlanId"`
	}
	out = runCLI(t, awsCLI("apigateway", "update-usage", "--usage-plan-id", up.ID, "--key-id", key.ID,
		"--patch-operations", "op=replace,path=/remaining,value=500"))
	require.NoError(t, json.Unmarshal([]byte(out), &usage))
	assert.Equal(t, up.ID, usage.UsagePlanID)
	today := strings.TrimSpace(runCLI(t, awsCLI("apigateway", "update-usage", "--usage-plan-id", up.ID, "--key-id", key.ID,
		"--patch-operations", "op=replace,path=/remaining,value=400", "--query", "startDate", "--output", "text")))
	remaining := strings.TrimSpace(runCLI(t, awsCLI("apigateway", "get-usage", "--usage-plan-id", up.ID, "--key-id", key.ID,
		"--start-date", today, "--end-date", today, "--query", "items.*[0][1]", "--output", "text")))
	assert.Equal(t, "400", remaining)
	if out := runCLIExpectError(t, awsCLI("apigateway", "update-usage", "--usage-plan-id", up.ID, "--key-id", key.ID,
		"--patch-operations", "op=remove,path=/remaining")); !strings.Contains(out, "BadRequestException") {
		t.Fatalf("removing /remaining: %s", out)
	}

	const domainName = "cli-access.example.com"
	var domain struct {
		ID  string `json:"domainNameId"`
		Arn string `json:"domainNameArn"`
	}
	out = runCLI(t, awsCLI("apigateway", "create-domain-name", "--domain-name", domainName,
		"--certificate-arn", importELBv2CertificateCLI(t, domainName),
		"--endpoint-configuration", `{"types":["PRIVATE"]}`,
		"--policy", `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"execute-api:Invoke","Resource":"execute-api:/*"}]}`))
	require.NoError(t, json.Unmarshal([]byte(out), &domain))
	t.Cleanup(func() {
		runCLIIgnore(awsCLI("apigateway", "delete-domain-name", "--domain-name", domainName, "--domain-name-id", domain.ID))
	})
	var assoc struct {
		Arn    string `json:"domainNameAccessAssociationArn"`
		Source string `json:"accessAssociationSource"`
	}
	out = runCLI(t, awsCLI("apigateway", "create-domain-name-access-association",
		"--domain-name-arn", domain.Arn,
		"--access-association-source", "vpce-0123456789abcdef0",
		"--access-association-source-type", "VPCE"))
	require.NoError(t, json.Unmarshal([]byte(out), &assoc))
	assert.Equal(t, strings.Replace(domain.Arn, ":/domainnames/", ":/domainnameaccessassociations/domainname/", 1)+"/vpcesource/vpce-0123456789abcdef0", assoc.Arn)
	assert.Equal(t, "vpce-0123456789abcdef0", assoc.Source)
	if out := runCLIExpectError(t, awsCLI("apigateway", "create-domain-name-access-association",
		"--domain-name-arn", domain.Arn, "--access-association-source", "vpce-0123456789abcdef0",
		"--access-association-source-type", "VPCE")); !strings.Contains(out, "ConflictException") {
		t.Fatalf("associating an endpoint twice: %s", out)
	}

	out = runCLI(t, awsCLI("apigateway", "get-domain-name-access-associations"))
	assert.Contains(t, out, assoc.Arn)
	assert.Contains(t, runCLI(t, awsCLI("apigateway", "get-domain-name-access-associations", "--resource-owner", "SELF")), assoc.Arn)
	assert.NotContains(t, runCLI(t, awsCLI("apigateway", "get-domain-name-access-associations", "--resource-owner", "OTHER_ACCOUNTS")), assoc.Arn,
		"OTHER_ACCOUNTS lists only what other accounts own")
	assert.NotContains(t, runCLI(t, awsCLI("apigateway", "get-domain-names", "--resource-owner", "OTHER_ACCOUNTS")), domain.Arn)

	var assoc2 struct {
		Arn string `json:"domainNameAccessAssociationArn"`
	}
	out = runCLI(t, awsCLI("apigateway", "create-domain-name-access-association",
		"--domain-name-arn", domain.Arn,
		"--access-association-source", "vpce-0fedcba9876543210",
		"--access-association-source-type", "VPCE"))
	require.NoError(t, json.Unmarshal([]byte(out), &assoc2))
	runCLI(t, awsCLI("apigateway", "reject-domain-name-access-association",
		"--domain-name-access-association-arn", assoc2.Arn,
		"--domain-name-arn", domain.Arn))

	runCLI(t, awsCLI("apigateway", "delete-domain-name-access-association",
		"--domain-name-access-association-arn", assoc.Arn))
}
