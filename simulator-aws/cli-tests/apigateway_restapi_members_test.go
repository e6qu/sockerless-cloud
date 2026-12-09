package aws_cli_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

type apigwCLIRestApi struct {
	Id                    string
	RootResourceId        string
	ApiKeySource          string
	BinaryMediaTypes      []string
	EndpointConfiguration struct {
		Types          []string
		IpAddressType  string
		VpcEndpointIds []string
	}
}

func TestAPIGateway_RestApiMembers_CLI(t *testing.T) {
	t.Parallel()
	var api apigwCLIRestApi
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-rest-api", "--name", "cli-members",
		"--endpoint-configuration", "types=REGIONAL", "--binary-media-types", "image/png", "--api-key-source", "AUTHORIZER",
		"--output", "json"))), &api))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", api.Id)) })
	require.Equal(t, []string{"REGIONAL"}, api.EndpointConfiguration.Types)
	require.Equal(t, "ipv4", api.EndpointConfiguration.IpAddressType)
	require.Equal(t, []string{"image/png"}, api.BinaryMediaTypes)
	require.Equal(t, "AUTHORIZER", api.ApiKeySource)

	var updated apigwCLIRestApi
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "update-rest-api", "--rest-api-id", api.Id,
		"--patch-operations", "op=replace,path=/endpointConfiguration/types/REGIONAL,value=PRIVATE",
		"op=add,path=/endpointConfiguration/vpcEndpointIds,value=vpce-0123456789abcdef0",
		"--output", "json"))), &updated))
	require.Equal(t, []string{"PRIVATE"}, updated.EndpointConfiguration.Types)
	require.Equal(t, "dualstack", updated.EndpointConfiguration.IpAddressType)
	require.Equal(t, []string{"vpce-0123456789abcdef0"}, updated.EndpointConfiguration.VpcEndpointIds)

	refused := runCLIExpectError(t, awsCLI("apigateway", "update-rest-api", "--rest-api-id", api.Id,
		"--patch-operations", "op=replace,path=/endpointConfiguration/ipAddressType,value=ipv4"))
	require.Contains(t, refused, "BadRequestException")

	var resource struct{ Id string }
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-resource", "--rest-api-id", api.Id,
		"--parent-id", api.RootResourceId, "--path-part", "orders", "--output", "json"))), &resource))
	var clone apigwCLIRestApi
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "create-rest-api", "--name", "cli-members-clone",
		"--clone-from", api.Id, "--output", "json"))), &clone))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", clone.Id)) })
	var resources struct{ Items []struct{ Id, Path string } }
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("apigateway", "get-resources", "--rest-api-id", clone.Id, "--output", "json"))), &resources))
	paths := map[string]string{}
	for _, item := range resources.Items {
		paths[item.Path] = item.Id
	}
	require.Contains(t, paths, "/orders", "the clone carries the source's resources")
	require.NotEqual(t, resource.Id, paths["/orders"])
}
