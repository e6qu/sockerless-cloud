package main

import (
	"archive/zip"
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/listq"
)

type LambdaFunction struct {
	FunctionName           string              `json:"FunctionName"`
	FunctionArn            string              `json:"FunctionArn"`
	Runtime                string              `json:"Runtime,omitempty"`
	Role                   string              `json:"Role"`
	Handler                string              `json:"Handler,omitempty"`
	Code                   *LambdaFunctionCode `json:"Code,omitempty"`
	CodeSha256             string              `json:"CodeSha256,omitempty"`
	CodeSize               int64               `json:"CodeSize"`
	Description            string              `json:"Description,omitempty"`
	MemorySize             int                 `json:"MemorySize"`
	Timeout                int                 `json:"Timeout"`
	Environment            *LambdaEnvironment  `json:"Environment,omitempty"`
	Tags                   map[string]string   `json:"Tags,omitempty"`
	State                  string              `json:"State"`
	LastUpdateStatus       string              `json:"LastUpdateStatus,omitempty"`
	LastModified           string              `json:"LastModified"`
	RevisionId             string              `json:"RevisionId"`
	Version                string              `json:"Version"`
	PackageType            string              `json:"PackageType,omitempty"`
	Architectures          []string            `json:"Architectures,omitempty"`
	ImageConfig            *LambdaImageConfig  `json:"ImageConfig,omitempty"`
	VpcConfig              *LambdaVpcConfig    `json:"VpcConfig,omitempty"`
	Layers                 []string            `json:"Layers,omitempty"`
	CapacityProviderConfig map[string]any      `json:"CapacityProviderConfig,omitempty"`
	DeadLetterConfig       map[string]any      `json:"DeadLetterConfig,omitempty"`
	DurableConfig          map[string]any      `json:"DurableConfig,omitempty"`
	EphemeralStorage       map[string]any      `json:"EphemeralStorage,omitempty"`
	FileSystemConfigs      []map[string]any    `json:"FileSystemConfigs,omitempty"`
	KMSKeyArn              string              `json:"KMSKeyArn,omitempty"`
	LoggingConfig          map[string]any      `json:"LoggingConfig,omitempty"`
	SnapStart              map[string]any      `json:"SnapStart,omitempty"`
	TracingConfig          map[string]any      `json:"TracingConfig,omitempty"`
}

// AWS allocates a Hyperplane ENI per subnet for the function's outbound traffic;
// the simulator allocates an IP from each subnet's CIDR block.
type LambdaVpcConfig struct {
	SubnetIds               []string `json:"SubnetIds,omitempty"`
	SecurityGroupIds        []string `json:"SecurityGroupIds,omitempty"`
	VpcId                   string   `json:"VpcId,omitempty"`
	Ipv6AllowedForDualStack bool     `json:"Ipv6AllowedForDualStack,omitempty"`
	// SubnetIPv4Allocations holds one IP per SubnetId, in matching order: the
	// address of the Hyperplane ENI Lambda creates in that subnet, which Lambda's API
	// does not expose.
	SubnetIPv4Allocations []string `json:"SubnetIPv4Allocations,omitempty"`
	// SubnetIPv6Allocations holds, when Ipv6AllowedForDualStack is on, the
	// IPv6 address of the Hyperplane ENI in each subnet, in the same order.
	SubnetIPv6Allocations []string `json:"SubnetIPv6Allocations,omitempty"`
}

type lambdaVpcConfigConfiguration struct {
	SubnetIds               []string `json:"SubnetIds,omitempty"`
	SecurityGroupIds        []string `json:"SecurityGroupIds,omitempty"`
	VpcId                   string   `json:"VpcId,omitempty"`
	Ipv6AllowedForDualStack bool     `json:"Ipv6AllowedForDualStack,omitempty"`
}

func lambdaVpcConfiguration(vpc *LambdaVpcConfig) *lambdaVpcConfigConfiguration {
	if vpc == nil {
		return nil
	}
	return &lambdaVpcConfigConfiguration{
		SubnetIds:               vpc.SubnetIds,
		SecurityGroupIds:        vpc.SecurityGroupIds,
		VpcId:                   vpc.VpcId,
		Ipv6AllowedForDualStack: vpc.Ipv6AllowedForDualStack,
	}
}

// lambdaSubnetAllocations is every address of the subnet a function's
// Hyperplane ENIs hold, as which picks them.
func lambdaSubnetAllocations(subnetID string, which func(*LambdaVpcConfig) []string) []string {
	if lambdaFunctions == nil {
		return nil
	}
	var out []string
	for _, fn := range lambdaFunctions.List() {
		if fn.VpcConfig == nil {
			continue
		}
		held := which(fn.VpcConfig)
		for i, s := range fn.VpcConfig.SubnetIds {
			if s == subnetID && i < len(held) && held[i] != "" {
				out = append(out, held[i])
			}
		}
	}
	return out
}

// lambdaVpcAllocation is what Lambda's Hyperplane ENIs hold: an address in
// each subnet, an IPv6 one too when the function allows IPv6, and the VPC.
type lambdaVpcAllocation struct {
	ipv4, ipv6 []string
	vpcID      string
}

func (a lambdaVpcAllocation) apply(vpc *LambdaVpcConfig) {
	vpc.SubnetIPv4Allocations, vpc.SubnetIPv6Allocations, vpc.VpcId = a.ipv4, a.ipv6, a.vpcID
}

// The Lambda guide's IPv6 support section: with Ipv6AllowedForDualStack on,
// "all of the subnets that are connected to the function must be dual-stack
// subnets".
func prepareLambdaVpcConfig(vpc *LambdaVpcConfig) (lambdaVpcAllocation, error) {
	if vpc == nil || len(vpc.SubnetIds) == 0 {
		return lambdaVpcAllocation{}, nil
	}
	var vpcID string
	for _, subnetID := range vpc.SubnetIds {
		subnet, ok := ec2Subnets.Get(subnetID)
		if !ok {
			return lambdaVpcAllocation{}, fmt.Errorf("subnet %q not found", subnetID)
		}
		if vpcID == "" {
			vpcID = subnet.VpcId
			continue
		}
		if subnet.VpcId != vpcID {
			return lambdaVpcAllocation{}, fmt.Errorf("subnets must belong to the same VPC")
		}
	}
	for _, securityGroupID := range vpc.SecurityGroupIds {
		group, ok := ec2SecurityGroups.Get(securityGroupID)
		if !ok {
			return lambdaVpcAllocation{}, fmt.Errorf("security group %q not found", securityGroupID)
		}
		if group.VpcId != vpcID {
			return lambdaVpcAllocation{}, fmt.Errorf("security group %q and subnet do not belong to the same VPC", securityGroupID)
		}
	}
	if vpc.Ipv6AllowedForDualStack {
		for _, subnetID := range vpc.SubnetIds {
			if subnet, _ := ec2Subnets.Get(subnetID); subnet.Ipv6CidrBlock == "" || subnet.CidrBlock == "" {
				return lambdaVpcAllocation{}, fmt.Errorf("Ipv6AllowedForDualStack requires every subnet to be a dual-stack subnet; %s is not", subnetID)
			}
		}
	}
	out := lambdaVpcAllocation{vpcID: vpcID}
	for _, subnetID := range vpc.SubnetIds {
		ip, err := AllocateSubnetIP(subnetID)
		if err != nil {
			return lambdaVpcAllocation{}, err
		}
		out.ipv4 = append(out.ipv4, ip)
		if vpc.Ipv6AllowedForDualStack {
			ip6, err := AllocateSubnetIPv6(subnetID, 1)
			if err != nil {
				return lambdaVpcAllocation{}, err
			}
			out.ipv6 = append(out.ipv6, ip6[0])
		}
	}
	return out, nil
}

type LambdaFunctionCode struct {
	S3Bucket        string `json:"S3Bucket,omitempty"`
	S3Key           string `json:"S3Key,omitempty"`
	S3ObjectVersion string `json:"S3ObjectVersion,omitempty"`
	ImageUri        string `json:"ImageUri,omitempty"` // external (operator-supplied): OCI image reference, any registry
	ZipFile         string `json:"ZipFile,omitempty"`
	SourceKMSKeyArn string `json:"SourceKMSKeyArn,omitempty"`
	// S3ObjectStorageMode and Resolved describe the code Lambda keeps, which
	// lambdaFetchDeploymentPackage builds afresh from each request.
	S3ObjectStorageMode string                  `json:"S3ObjectStorageMode,omitempty"`
	Resolved            *LambdaResolvedS3Object `json:"Resolved,omitempty"`
}

type LambdaEnvironment struct {
	Variables map[string]string `json:"Variables,omitempty"`
}

type LambdaImageConfig struct {
	EntryPoint       []string `json:"EntryPoint,omitempty"`
	Command          []string `json:"Command,omitempty"`
	WorkingDirectory string   `json:"WorkingDirectory,omitempty"`
}

// LambdaImageConfigResponse wraps the image config in FunctionConfiguration
// responses. AWS accepts ImageConfig as CreateFunction input but returns it
// under ImageConfigResponse on GetFunction/CreateFunction, which is the field
// the SDK FunctionConfiguration shape reads.
type LambdaImageConfigResponse struct {
	ImageConfig *LambdaImageConfig `json:"ImageConfig,omitempty"`
}

type lambdaFunctionConfiguration struct {
	FunctionName           string                        `json:"FunctionName"`
	FunctionArn            string                        `json:"FunctionArn"`
	Runtime                string                        `json:"Runtime,omitempty"`
	Role                   string                        `json:"Role"`
	Handler                string                        `json:"Handler,omitempty"`
	CodeSha256             string                        `json:"CodeSha256,omitempty"`
	CodeSize               int64                         `json:"CodeSize"`
	Description            string                        `json:"Description,omitempty"`
	MemorySize             int                           `json:"MemorySize"`
	Timeout                int                           `json:"Timeout"`
	Environment            *LambdaEnvironment            `json:"Environment,omitempty"`
	State                  string                        `json:"State"`
	LastUpdateStatus       string                        `json:"LastUpdateStatus,omitempty"`
	LastModified           string                        `json:"LastModified"`
	RevisionId             string                        `json:"RevisionId"`
	Version                string                        `json:"Version"`
	PackageType            string                        `json:"PackageType,omitempty"`
	Architectures          []string                      `json:"Architectures,omitempty"`
	ImageConfigResponse    *LambdaImageConfigResponse    `json:"ImageConfigResponse,omitempty"`
	VpcConfig              *lambdaVpcConfigConfiguration `json:"VpcConfig,omitempty"`
	Layers                 []lambdaLayerConfiguration    `json:"Layers,omitempty"`
	CapacityProviderConfig map[string]any                `json:"CapacityProviderConfig,omitempty"`
	DeadLetterConfig       map[string]any                `json:"DeadLetterConfig,omitempty"`
	DurableConfig          map[string]any                `json:"DurableConfig,omitempty"`
	EphemeralStorage       map[string]any                `json:"EphemeralStorage,omitempty"`
	FileSystemConfigs      []map[string]any              `json:"FileSystemConfigs,omitempty"`
	KMSKeyArn              string                        `json:"KMSKeyArn,omitempty"`
	LoggingConfig          map[string]any                `json:"LoggingConfig,omitempty"`
	SnapStart              map[string]any                `json:"SnapStart,omitempty"`
	TracingConfig          map[string]any                `json:"TracingConfig,omitempty"`
}

type lambdaLayerConfiguration struct {
	Arn      string `json:"Arn"`
	CodeSize int64  `json:"CodeSize"`
}

func lambdaLayerConfigurations(layerARNs []string) []lambdaLayerConfiguration {
	var configurations []lambdaLayerConfiguration
	for _, arn := range layerARNs {
		if layer, ok := lambdaLayerVersionByARN(arn); ok {
			configurations = append(configurations, lambdaLayerConfiguration{Arn: arn, CodeSize: layer.CodeSize})
		}
	}
	return configurations
}

func lambdaConfiguration(fn LambdaFunction) lambdaFunctionConfiguration {
	cfg := lambdaFunctionConfiguration{
		FunctionName:           fn.FunctionName,
		FunctionArn:            fn.FunctionArn,
		Runtime:                fn.Runtime,
		Role:                   fn.Role,
		Handler:                fn.Handler,
		CodeSha256:             fn.CodeSha256,
		CodeSize:               fn.CodeSize,
		Description:            fn.Description,
		MemorySize:             fn.MemorySize,
		Timeout:                fn.Timeout,
		Environment:            fn.Environment,
		State:                  fn.State,
		LastUpdateStatus:       fn.LastUpdateStatus,
		LastModified:           fn.LastModified,
		RevisionId:             fn.RevisionId,
		Version:                fn.Version,
		PackageType:            fn.PackageType,
		Architectures:          fn.Architectures,
		VpcConfig:              lambdaVpcConfiguration(fn.VpcConfig),
		CapacityProviderConfig: fn.CapacityProviderConfig,
		DeadLetterConfig:       fn.DeadLetterConfig,
		DurableConfig:          fn.DurableConfig,
		EphemeralStorage:       fn.EphemeralStorage,
		FileSystemConfigs:      fn.FileSystemConfigs,
		KMSKeyArn:              fn.KMSKeyArn,
		LoggingConfig:          fn.LoggingConfig,
		SnapStart:              lambdaSnapStartResponse(fn.SnapStart),
		TracingConfig:          fn.TracingConfig,
	}
	cfg.Layers = lambdaLayerConfigurations(fn.Layers)
	if fn.ImageConfig != nil {
		cfg.ImageConfigResponse = &LambdaImageConfigResponse{ImageConfig: fn.ImageConfig}
	}
	return cfg
}

func lambdaSnapStartResponse(input map[string]any) map[string]any {
	if input == nil {
		return nil
	}
	response := make(map[string]any, len(input)+1)
	for key, value := range input {
		response[key] = value
	}
	if _, ok := response["OptimizationStatus"]; !ok {
		response["OptimizationStatus"] = "Off"
	}
	return response
}

func lambdaNumber(value any) (int, bool) {
	switch number := value.(type) {
	case float64:
		return int(number), number == float64(int(number))
	case int:
		return number, true
	case int32:
		return int(number), true
	case int64:
		return int(number), true
	default:
		return 0, false
	}
}

var (
	lambdaFunctions   sim.Store[LambdaFunction]
	lambdaConcurrency sim.Store[int]
)

func lambdaArn(name string) string {
	return awsRegionalARN("lambda", fmt.Sprintf("function:%s", name))
}

func lambdaResolveInvocationTarget(identifier, queryQualifier string) (LambdaFunction, string, bool) {
	name := identifier
	qualifier := queryQualifier
	if marker := strings.Index(name, ":function:"); marker >= 0 {
		name = name[marker+len(":function:"):]
	}
	if separator := strings.IndexByte(name, ':'); separator >= 0 {
		if qualifier == "" {
			qualifier = name[separator+1:]
		}
		name = name[:separator]
	}
	function, ok := lambdaFunctions.Get(name)
	if !ok {
		return LambdaFunction{}, "", false
	}
	if qualifier == "" || qualifier == "$LATEST" {
		function.Version = "$LATEST"
		return function, "$LATEST", true
	}
	aliases, _ := lambdaAliases.Get(name)
	alias, isAlias := aliases[qualifier]
	if isAlias {
		selectedVersion := alias.FunctionVersion
		if alias.RoutingConfig != nil && len(alias.RoutingConfig.AdditionalVersionWeights) > 0 {
			point, err := cryptorand.Int(cryptorand.Reader, big.NewInt(10_000))
			if err != nil {
				return LambdaFunction{}, "", false
			}
			cursor := 0
			for candidate, weight := range alias.RoutingConfig.AdditionalVersionWeights {
				cursor += int(weight * 10_000)
				if int(point.Int64()) < cursor {
					selectedVersion = candidate
					break
				}
			}
		}
		qualifier = selectedVersion
	}
	versions, _ := lambdaVersions.Get(name)
	for _, version := range versions {
		if version.Version == qualifier {
			return lambdaFunctionFromVersion(version), version.Version, true
		}
	}
	return LambdaFunction{}, "", false
}

func lambdaInvocationHasQualifier(identifier, queryQualifier string) bool {
	if queryQualifier != "" {
		return true
	}
	if marker := strings.Index(identifier, ":function:"); marker >= 0 {
		identifier = identifier[marker+len(":function:"):]
	}
	return strings.Contains(identifier, ":")
}

func registerLambda(srv *sim.Server) {
	// Invoke is a CloudTrail DATA event (excluded from LookupEvents); the
	// function-management ops are management events.
	cloudTrailDeclareDataEvents("lambda.amazonaws.com", "Invoke")
	lambdaFunctions = sim.Announcing(sim.MakeStore[LambdaFunction](srv.DB(), "lambda_functions"), lambdaFunctionChanges)
	lambdaConcurrency = sim.MakeStore[int](srv.DB(), "lambda_concurrency")
	registerLambdaAsyncInvocations(srv)
	lambdaVersions = sim.MakeStore[[]LambdaVersion](srv.DB(), "lambda_versions")
	lambdaAliases = sim.MakeStore[map[string]LambdaAlias](srv.DB(), "lambda_aliases")
	lambdaPolicies = sim.MakeStore[[]LambdaPolicyStatement](srv.DB(), "lambda_policies")
	lambdaURLConfigs = sim.MakeStore[LambdaFunctionUrlConfig](srv.DB(), "lambda_url_configs")
	lambdaESMs = sim.Announcing(sim.MakeStore[LambdaEventSourceMapping](srv.DB(), "lambda_event_source_mappings"), lambdaESMChanges)
	lambdaLayers = sim.MakeStore[[]LambdaLayerVersion](srv.DB(), "lambda_layers")
	lambdaESMLogger = srv.Logger()
	lambdaBackgroundServer = srv
	lambdaEnvironments.reset()
	sqOnQuotaChange("lambda", lambdaConcurrencyQuotaCode, lambdaEnvironments.resizeAccount)
	srv.StartBackground("AWS Lambda execution environment shutdown", func(ctx context.Context) {
		<-ctx.Done()
		lambdaEnvironments.retireAll()
	})
	lambdaESMShards = sim.MakeStore[lambdaESMShardState](srv.DB(), "lambda_event_source_mapping_shards")
	lambdaESMTags = sim.MakeStore[map[string]string](srv.DB(), "lambda_event_source_mapping_tags")

	mux := srv

	lambdaResource := cloudTrailRESTResource("AWS::Lambda::Function", "name", "arn")
	mux.HandleFunc("POST /2015-03-31/functions", cloudTrailRecordedREST("CreateFunction", "lambda.amazonaws.com", nil, lambdaEnforced("CreateFunction", lambdaCreatedFunctionARN, handleLambdaCreateFunction)))
	mux.HandleFunc("GET /2015-03-31/functions/{name}", cloudTrailRecordedREST("GetFunction", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("GetFunction", lambdaFunctionResourceARN, handleLambdaGetFunction)))
	mux.HandleFunc("DELETE /2015-03-31/functions/{name}", cloudTrailRecordedREST("DeleteFunction", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("DeleteFunction", lambdaFunctionResourceARN, handleLambdaDeleteFunction)))
	mux.HandleFunc("PUT /2015-03-31/functions/{name}/configuration", cloudTrailRecordedREST("UpdateFunctionConfiguration", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("UpdateFunctionConfiguration", lambdaFunctionResourceARN, handleLambdaUpdateFunctionConfiguration)))
	mux.HandleFunc("POST /2015-03-31/functions/{name}/invocations", cloudTrailRecordedREST("Invoke", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("Invoke", lambdaFunctionResourceARN, handleLambdaInvoke)))
	mux.HandleFunc("GET /2015-03-31/functions", cloudTrailRecordedREST("ListFunctions", "lambda.amazonaws.com", nil, lambdaEnforced("ListFunctions", nil, handleLambdaListFunctions)))
	mux.HandleFunc("GET /2015-03-31/functions/", cloudTrailRecordedREST("ListFunctions", "lambda.amazonaws.com", nil, lambdaEnforced("ListFunctions", nil, handleLambdaListFunctions)))
	mux.HandleFunc("GET /2017-03-31/tags/{arn...}", cloudTrailRecordedREST("ListTags", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("ListTags", lambdaFunctionResourceARN, handleLambdaListTags)))
	mux.HandleFunc("POST /2017-03-31/tags/{arn...}", cloudTrailRecordedREST("TagResource", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("TagResource", lambdaFunctionResourceARN, handleLambdaTagResource)))
	mux.HandleFunc("DELETE /2017-03-31/tags/{arn...}", cloudTrailRecordedREST("UntagResource", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("UntagResource", lambdaFunctionResourceARN, handleLambdaUntagResource)))

	mux.HandleFunc("POST /2015-03-31/functions/{name}/versions", cloudTrailRecordedREST("PublishVersion", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("PublishVersion", lambdaFunctionResourceARN, handleLambdaPublishVersion)))
	mux.HandleFunc("GET /2015-03-31/functions/{name}/versions", cloudTrailRecordedREST("ListVersionsByFunction", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("ListVersionsByFunction", lambdaFunctionResourceARN, handleLambdaListVersions)))
	mux.HandleFunc("POST /2015-03-31/functions/{name}/aliases", cloudTrailRecordedREST("CreateAlias", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("CreateAlias", lambdaFunctionResourceARN, handleLambdaCreateAlias)))
	mux.HandleFunc("GET /2015-03-31/functions/{name}/aliases", cloudTrailRecordedREST("ListAliases", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("ListAliases", lambdaFunctionResourceARN, handleLambdaListAliases)))
	mux.HandleFunc("GET /2015-03-31/functions/{name}/aliases/{alias}", cloudTrailRecordedREST("GetAlias", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("GetAlias", lambdaFunctionResourceARN, handleLambdaGetAlias)))
	mux.HandleFunc("PUT /2015-03-31/functions/{name}/aliases/{alias}", cloudTrailRecordedREST("UpdateAlias", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("UpdateAlias", lambdaFunctionResourceARN, handleLambdaUpdateAlias)))
	mux.HandleFunc("DELETE /2015-03-31/functions/{name}/aliases/{alias}", cloudTrailRecordedREST("DeleteAlias", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("DeleteAlias", lambdaFunctionResourceARN, handleLambdaDeleteAlias)))
	mux.HandleFunc("POST /2015-03-31/functions/{name}/policy", cloudTrailRecordedREST("AddPermission", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("AddPermission", lambdaFunctionResourceARN, handleLambdaAddPermission)))
	mux.HandleFunc("GET /2015-03-31/functions/{name}/policy", cloudTrailRecordedREST("GetPolicy", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("GetPolicy", lambdaFunctionResourceARN, handleLambdaGetPolicy)))
	mux.HandleFunc("DELETE /2015-03-31/functions/{name}/policy/{statement}", cloudTrailRecordedREST("RemovePermission", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("RemovePermission", lambdaFunctionResourceARN, handleLambdaRemovePermission)))
	mux.HandleFunc("POST /2021-10-31/functions/{name}/url", cloudTrailRecordedREST("CreateFunctionUrlConfig", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("CreateFunctionUrlConfig", lambdaFunctionResourceARN, handleLambdaCreateFunctionUrlConfig)))
	mux.HandleFunc("GET /2021-10-31/functions/{name}/url", cloudTrailRecordedREST("GetFunctionUrlConfig", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("GetFunctionUrlConfig", lambdaFunctionResourceARN, handleLambdaGetFunctionUrlConfig)))
	mux.HandleFunc("PUT /2021-10-31/functions/{name}/url", cloudTrailRecordedREST("UpdateFunctionUrlConfig", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("UpdateFunctionUrlConfig", lambdaFunctionResourceARN, handleLambdaUpdateFunctionUrlConfig)))
	mux.HandleFunc("DELETE /2021-10-31/functions/{name}/url", cloudTrailRecordedREST("DeleteFunctionUrlConfig", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("DeleteFunctionUrlConfig", lambdaFunctionResourceARN, handleLambdaDeleteFunctionUrlConfig)))
	mux.HandleFunc("GET /2021-10-31/functions/{name}/urls", cloudTrailRecordedREST("ListFunctionUrlConfigs", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("ListFunctionUrlConfigs", lambdaFunctionResourceARN, handleLambdaListFunctionUrlConfigs)))

	mux.HandleFunc("POST /2015-03-31/event-source-mappings", cloudTrailRecordedREST("CreateEventSourceMapping", "lambda.amazonaws.com", nil, lambdaEnforced("CreateEventSourceMapping", nil, handleLambdaCreateEventSourceMapping)))
	mux.HandleFunc("GET /2015-03-31/event-source-mappings", cloudTrailRecordedREST("ListEventSourceMappings", "lambda.amazonaws.com", nil, lambdaEnforced("ListEventSourceMappings", nil, handleLambdaListEventSourceMappings)))
	mux.HandleFunc("GET /2015-03-31/event-source-mappings/{uuid}", cloudTrailRecordedREST("GetEventSourceMapping", "lambda.amazonaws.com", nil, lambdaEnforced("GetEventSourceMapping", nil, handleLambdaGetEventSourceMapping)))
	mux.HandleFunc("PUT /2015-03-31/event-source-mappings/{uuid}", cloudTrailRecordedREST("UpdateEventSourceMapping", "lambda.amazonaws.com", nil, lambdaEnforced("UpdateEventSourceMapping", nil, handleLambdaUpdateEventSourceMapping)))
	mux.HandleFunc("DELETE /2015-03-31/event-source-mappings/{uuid}", cloudTrailRecordedREST("DeleteEventSourceMapping", "lambda.amazonaws.com", nil, lambdaEnforced("DeleteEventSourceMapping", nil, handleLambdaDeleteEventSourceMapping)))

	// Layers + layer versions. ListLayers and GetLayerVersionByArn share
	// GET /2018-10-31/layers; the latter is keyed on ?find=LayerVersion&Arn=…
	// and dispatched inside handleLambdaListLayers.
	mux.HandleFunc("POST /2018-10-31/layers/{layer}/versions", cloudTrailRecordedREST("PublishLayerVersion", "lambda.amazonaws.com", nil, lambdaEnforced("PublishLayerVersion", nil, handleLambdaPublishLayerVersion)))
	mux.HandleFunc("GET /2018-10-31/layers/{layer}/versions", cloudTrailRecordedREST("ListLayerVersions", "lambda.amazonaws.com", nil, lambdaEnforced("ListLayerVersions", nil, handleLambdaListLayerVersions)))
	mux.HandleFunc("GET /2018-10-31/layers/{layer}/versions/{version}", cloudTrailRecordedREST("GetLayerVersion", "lambda.amazonaws.com", nil, lambdaEnforced("GetLayerVersion", nil, handleLambdaGetLayerVersion)))
	mux.HandleFunc("DELETE /2018-10-31/layers/{layer}/versions/{version}", cloudTrailRecordedREST("DeleteLayerVersion", "lambda.amazonaws.com", nil, lambdaEnforced("DeleteLayerVersion", nil, handleLambdaDeleteLayerVersion)))
	// GetLayerVersionByArn shares this path (?find=LayerVersion&Arn=…); the
	// event name is composed per-request so both ops land in the CloudTrail
	// log and the conformance REST registry.
	restRegisterOp("lambda.amazonaws.com", "GetLayerVersionByArn")
	mux.HandleFunc("GET /2018-10-31/layers", cloudTrailRecordedRESTDynamic(lambdaLayersEventName, "lambda.amazonaws.com", nil, lambdaEnforcedDynamic(lambdaLayersOpName, nil, handleLambdaListLayers)))

	mux.HandleFunc("PUT /2017-10-31/functions/{name}/concurrency", cloudTrailRecordedREST("PutFunctionConcurrency", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("PutFunctionConcurrency", lambdaFunctionResourceARN, handleLambdaPutFunctionConcurrency)))
	mux.HandleFunc("GET /2019-09-30/functions/{name}/concurrency", cloudTrailRecordedREST("GetFunctionConcurrency", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("GetFunctionConcurrency", lambdaFunctionResourceARN, handleLambdaGetFunctionConcurrency)))
	mux.HandleFunc("DELETE /2017-10-31/functions/{name}/concurrency", cloudTrailRecordedREST("DeleteFunctionConcurrency", "lambda.amazonaws.com", lambdaResource, lambdaEnforced("DeleteFunctionConcurrency", lambdaFunctionResourceARN, handleLambdaDeleteFunctionConcurrency)))

	lambdaCSCStore = sim.MakeStore[LambdaCodeSigningConfig](srv.DB(), "lambda_code_signing_configs")
	registerLambdaExtras2(srv)
	registerLambdaExtras3(srv)
}

func handleLambdaCreateFunction(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FunctionName           string              `json:"FunctionName"`
		Runtime                string              `json:"Runtime"`
		Role                   string              `json:"Role"`
		Handler                string              `json:"Handler"`
		Code                   *LambdaFunctionCode `json:"Code"`
		Description            string              `json:"Description"`
		MemorySize             int                 `json:"MemorySize"`
		Timeout                int                 `json:"Timeout"`
		Environment            *LambdaEnvironment  `json:"Environment"`
		Tags                   map[string]string   `json:"Tags"`
		PackageType            string              `json:"PackageType"`
		Publish                bool                `json:"Publish"`
		Architectures          []string            `json:"Architectures"`
		ImageConfig            *LambdaImageConfig  `json:"ImageConfig"`
		VpcConfig              *LambdaVpcConfig    `json:"VpcConfig"`
		Layers                 []string            `json:"Layers"`
		CapacityProviderConfig map[string]any      `json:"CapacityProviderConfig"`
		DeadLetterConfig       map[string]any      `json:"DeadLetterConfig"`
		DurableConfig          map[string]any      `json:"DurableConfig"`
		EphemeralStorage       map[string]any      `json:"EphemeralStorage"`
		FileSystemConfigs      []map[string]any    `json:"FileSystemConfigs"`
		KMSKeyArn              string              `json:"KMSKeyArn"`
		LoggingConfig          map[string]any      `json:"LoggingConfig"`
		SnapStart              map[string]any      `json:"SnapStart"`
		TracingConfig          map[string]any      `json:"TracingConfig"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValueException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.FunctionName == "" {
		AWSError(w, "InvalidParameterValueException", "FunctionName is required", http.StatusBadRequest)
		return
	}
	if req.Role == "" {
		AWSError(w, "InvalidParameterValueException", "Role is required", http.StatusBadRequest)
		return
	}
	if !lambdaCheckReservedEnvironment(w, req.Environment) {
		return
	}

	if _, exists := lambdaFunctions.Get(req.FunctionName); exists {
		AWSErrorf(w, "ResourceConflictException", http.StatusConflict,
			"Function already exist: %s", req.FunctionName)
		return
	}

	if req.MemorySize == 0 {
		req.MemorySize = 128
	}
	if req.Timeout == 0 {
		req.Timeout = 3
	}
	// MemorySize is 128–10240 MB; Timeout is 1–900 s (server-side ranges the
	// SDK doesn't check).
	if req.MemorySize < 128 || req.MemorySize > 10240 {
		AWSError(w, "InvalidParameterValueException",
			"'memorySize' failed to satisfy constraint: Member must have value less than or equal to 10240 and greater than or equal to 128",
			http.StatusBadRequest)
		return
	}
	if req.Timeout < 1 || req.Timeout > 900 {
		AWSError(w, "InvalidParameterValueException",
			"'timeout' failed to satisfy constraint: Member must have value less than or equal to 900 and greater than or equal to 1",
			http.StatusBadRequest)
		return
	}
	if req.PackageType == "" {
		req.PackageType = "Zip"
	}
	if len(req.Architectures) == 0 {
		req.Architectures = []string{"x86_64"}
	}
	if req.Code == nil {
		AWSError(w, "InvalidParameterValueException", "Code is required", http.StatusBadRequest)
		return
	}
	if req.EphemeralStorage == nil {
		req.EphemeralStorage = map[string]any{"Size": float64(512)}
	}
	if size, ok := lambdaNumber(req.EphemeralStorage["Size"]); !ok || size < 512 || size > 10240 {
		AWSError(w, "InvalidParameterValueException",
			"EphemeralStorage.Size must be between 512 and 10240", http.StatusBadRequest)
		return
	}
	if req.LoggingConfig == nil {
		req.LoggingConfig = map[string]any{
			"LogFormat":      "Text",
			"LogGroup":       "/aws/lambda/" + req.FunctionName,
			"SystemLogLevel": "INFO",
		}
	}
	if req.TracingConfig == nil {
		req.TracingConfig = map[string]any{"Mode": "PassThrough"}
	}
	if req.SnapStart == nil {
		req.SnapStart = map[string]any{"ApplyOn": "None"}
	}
	if req.DurableConfig != nil && req.PackageType != "Image" &&
		!strings.HasPrefix(req.Runtime, "nodejs") &&
		!strings.HasPrefix(req.Runtime, "python") &&
		!strings.HasPrefix(req.Runtime, "java") {
		AWSError(w, "InvalidParameterValueException",
			"Durable functions require a supported Node.js, Python, Java, or container-image runtime", http.StatusBadRequest)
		return
	}
	if req.PackageType == "Image" {
		if req.Code.ImageUri == "" {
			AWSError(w, "InvalidParameterValueException",
				"ImageUri is required when PackageType is Image", http.StatusBadRequest)
			return
		}
	} else {
		if req.Runtime == "" || req.Handler == "" {
			AWSError(w, "InvalidParameterValueException",
				"Runtime and Handler are required when PackageType is Zip", http.StatusBadRequest)
			return
		}
	}
	code, codeSize, codeSha256 := req.Code, int64(0), ""
	if req.PackageType != "Image" {
		stored, archive, err := lambdaFetchDeploymentPackage(r, req.Code, lambdaArn(req.FunctionName))
		if err == nil {
			err = validateLambdaArchive(archive)
		}
		if err != nil {
			AWSError(w, "InvalidParameterValueException", err.Error(), http.StatusBadRequest)
			return
		}
		code, codeSize, codeSha256 = stored, int64(len(archive)), lambdaArchiveSha256(archive)
	}
	for _, layerARN := range req.Layers {
		if _, ok := lambdaLayerVersionByARN(layerARN); !ok {
			AWSErrorf(w, "InvalidParameterValueException", http.StatusBadRequest,
				"Layer version %s does not exist", layerARN)
			return
		}
	}

	if !lambdaCanAssumeRole(w, req.Role, req.FunctionName) {
		return
	}

	var added int64
	if lambdaManagedCode(req.PackageType, code) {
		added = codeSize
		if req.Publish {
			added *= 2
		}
	}
	release, ok := lambdaReserveCodeStorage(w, added, 0)
	if !ok {
		return
	}
	defer release()

	// Lambda allocates a Hyperplane ENI per subnet; validate each subnet and allocate its IP up front.
	vpcConfig := req.VpcConfig
	if vpcConfig != nil {
		allocation, vpcErr := prepareLambdaVpcConfig(vpcConfig)
		if vpcErr != nil {
			AWSError(w, "InvalidParameterValueException", vpcErr.Error(), http.StatusBadRequest)
			return
		}
		allocation.apply(vpcConfig)
	}

	fn := LambdaFunction{
		FunctionName:           req.FunctionName,
		FunctionArn:            lambdaArn(req.FunctionName),
		Runtime:                req.Runtime,
		Role:                   req.Role,
		Handler:                req.Handler,
		Code:                   code,
		CodeSha256:             codeSha256,
		CodeSize:               codeSize,
		Description:            req.Description,
		MemorySize:             req.MemorySize,
		Timeout:                req.Timeout,
		Environment:            req.Environment,
		Tags:                   req.Tags,
		State:                  "Active",
		LastUpdateStatus:       "Successful",
		LastModified:           time.Now().UTC().Format(time.RFC3339),
		RevisionId:             sim.NewUUID(),
		Version:                "$LATEST",
		PackageType:            req.PackageType,
		Architectures:          req.Architectures,
		ImageConfig:            req.ImageConfig,
		VpcConfig:              vpcConfig,
		Layers:                 req.Layers,
		CapacityProviderConfig: req.CapacityProviderConfig,
		DeadLetterConfig:       req.DeadLetterConfig,
		DurableConfig:          req.DurableConfig,
		EphemeralStorage:       req.EphemeralStorage,
		FileSystemConfigs:      req.FileSystemConfigs,
		KMSKeyArn:              req.KMSKeyArn,
		LoggingConfig:          req.LoggingConfig,
		SnapStart:              req.SnapStart,
		TracingConfig:          req.TracingConfig,
	}
	lambdaFunctions.Put(req.FunctionName, fn)
	if req.Publish {
		// With Publish, CreateFunction answers with the configuration of the
		// version it published, Version "1".
		published := publishLambdaVersion(req.FunctionName, "", fn)
		sim.WriteJSON(w, http.StatusCreated, lambdaConfigurationFromVersion(published))
		return
	}

	sim.WriteJSON(w, http.StatusCreated, lambdaConfiguration(fn))
}

func lambdaArchiveSha256(archive []byte) string {
	sum := sha256.Sum256(archive)
	return base64.StdEncoding.EncodeToString(sum[:])
}

// lambdaCanAssumeRole writes Lambda's refusal of an execution role that names
// no role, or one whose trust policy does not let Lambda assume it.
func lambdaCanAssumeRole(w http.ResponseWriter, role, functionName string) bool {
	if _, err := iamServiceTrustedRole(role, "lambda.amazonaws.com", lambdaArn(functionName)); err != nil {
		AWSError(w, "InvalidParameterValueException",
			"The role defined for the function cannot be assumed by Lambda.", http.StatusBadRequest)
		return false
	}
	return true
}

// lambdaDeploymentPackageError keeps AWS's capitalization when a handler
// copies it into an InvalidParameterValueException.
type lambdaDeploymentPackageError string

func (e lambdaDeploymentPackageError) Error() string {
	return string(e)
}

func validateLambdaArchive(b []byte) error {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return lambdaDeploymentPackageError(fmt.Sprintf("Could not unzip uploaded file: %v", err))
	}
	if len(zr.File) == 0 {
		return lambdaDeploymentPackageError("Could not unzip uploaded file: archive is empty")
	}
	var uncompressed uint64
	for _, entry := range zr.File {
		uncompressed += entry.UncompressedSize64
		if uncompressed > lambdaUnzippedCodeLimit {
			return lambdaDeploymentPackageError("Unzipped size must be smaller than 262144000 bytes")
		}
	}
	return nil
}

func handleLambdaGetFunction(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	if name == "" {
		AWSError(w, "InvalidParameterValueException", "Function name is required", http.StatusBadRequest)
		return
	}

	queryQualifier := r.URL.Query().Get("Qualifier")
	fn, _, ok := lambdaResolveInvocationTarget(name, queryQualifier)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Function not found: %s", lambdaArn(name))
		return
	}

	code := map[string]any{
		"RepositoryType": "S3",
	}
	if fn.Code != nil {
		if fn.Code.ImageUri != "" {
			code["ImageUri"] = fn.Code.ImageUri
			code["ResolvedImageUri"] = fn.Code.ImageUri
			code["RepositoryType"] = "ECR"
		} else if resolved := fn.Code.Resolved; resolved != nil {
			code["ResolvedS3Object"] = resolved
		} else {
			archive, err := lambdaStoredDeploymentPackage(fn.Code)
			if err != nil {
				AWSError(w, "ServiceException", err.Error(), http.StatusInternalServerError)
				return
			}
			key := "functions/" + name + "/" + fn.RevisionId + ".zip"
			if err := lambdaPutArtifact(key, archive); err != nil {
				AWSError(w, "ServiceException", err.Error(), http.StatusInternalServerError)
				return
			}
			code["Location"] = presignedS3URLBase(
				awsRequestURLBase(r), lambdaArtifactBucketName(), key, http.MethodGet,
			)
		}
		if fn.Code.SourceKMSKeyArn != "" {
			code["SourceKMSKeyArn"] = fn.Code.SourceKMSKeyArn
		}
	}
	tags := fn.Tags
	if tags == nil {
		tags = map[string]string{}
	}
	out := map[string]any{
		"Configuration": lambdaConfiguration(fn),
		"Code":          code,
		"Tags":          tags,
	}
	if reserved, ok := lambdaConcurrency.Get(name); ok {
		out["Concurrency"] = map[string]any{
			"ReservedConcurrentExecutions": reserved,
		}
	}
	sim.WriteJSON(w, http.StatusOK, out)
}

func lambdaArtifactBucketName() string {
	return awsAccountID() + "-lambda-artifacts"
}

func lambdaPutArtifact(key string, data []byte) error {
	bucket := s3EnsureServiceBucket(lambdaArtifactBucketName())
	storeKey := s3ObjectKey(bucket, key)
	release := s3ObjectWriters.Lock(storeKey)
	defer release()
	_, err := s3StoreObjectData(S3Object{
		Key:          storeKey,
		ContentType:  "application/zip",
		LastModified: time.Now().UTC(),
		Metadata:     map[string]string{"aws-service": "lambda"},
	}, data)
	return err
}

func handleLambdaDeleteFunction(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	if name == "" {
		AWSError(w, "InvalidParameterValueException", "Function name is required", http.StatusBadRequest)
		return
	}
	qualifier := r.URL.Query().Get("Qualifier")
	if qualifier != "" {
		if qualifier == "$LATEST" {
			AWSError(w, "InvalidParameterValueException",
				"$LATEST cannot be deleted independently", http.StatusBadRequest)
			return
		}
		if _, ok := lambdaFunctions.Get(name); !ok {
			AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
				"Function not found: %s", lambdaArn(name))
			return
		}
		aliases, _ := lambdaAliases.Get(name)
		for _, alias := range aliases {
			if alias.FunctionVersion == qualifier {
				AWSError(w, "ResourceConflictException",
					"Lambda version "+qualifier+" is referenced by an alias",
					http.StatusConflict)
				return
			}
			if alias.RoutingConfig != nil {
				if _, referenced := alias.RoutingConfig.AdditionalVersionWeights[qualifier]; referenced {
					AWSError(w, "ResourceConflictException",
						"Lambda version "+qualifier+" is referenced by an alias",
						http.StatusConflict)
					return
				}
			}
		}
		deleted := false
		lambdaVersions.Update(name, func(versions *[]LambdaVersion) {
			filtered := make([]LambdaVersion, 0, len(*versions))
			for _, version := range *versions {
				if version.Version == qualifier {
					deleted = true
					continue
				}
				filtered = append(filtered, version)
			}
			*versions = filtered
		})
		if !deleted {
			AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
				"Function version not found: %s:%s", lambdaArn(name), qualifier)
			return
		}
		lambdaPCs.Delete(name + ":" + qualifier)
		lambdaEnvironments.reconcile(name)
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if !lambdaFunctions.Delete(name) {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Function not found: %s", lambdaArn(name))
		return
	}
	lambdaVersions.Delete(name)
	lambdaAliases.Delete(name)
	lambdaPolicies.Delete(name)
	lambdaURLConfigs.Delete(name)
	lambdaConcurrency.Delete(name)
	lambdaFnCSC.Delete(name)
	lambdaRecursion.Delete(name)
	functionARN := lambdaArn(name)
	for _, config := range lambdaEICs.List() {
		if config.FunctionArn == functionARN || strings.HasPrefix(config.FunctionArn, functionARN+":") {
			qualifier := strings.TrimPrefix(config.FunctionArn, functionARN)
			qualifier = strings.TrimPrefix(qualifier, ":")
			lambdaEICs.Delete(lambdaEICKey(name, qualifier))
		}
	}
	for _, config := range lambdaPCs.List() {
		if config.FunctionName == name {
			lambdaPCs.Delete(name + ":" + config.Qualifier)
		}
	}
	lambdaEnvironments.reconcile(name)
	for _, config := range lambdaRTMs.List() {
		if config.FunctionName == name {
			lambdaRTMs.Delete(name + ":" + config.Qualifier)
		}
	}
	for _, config := range lambdaScalingCfgs.List() {
		if config.FunctionName == name {
			lambdaScalingCfgs.Delete(lambdaEICKey(name, config.Qualifier))
		}
	}

	w.WriteHeader(http.StatusNoContent)
}

func handleLambdaUpdateFunctionConfiguration(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	if name == "" {
		AWSError(w, "InvalidParameterValueException", "Function name is required", http.StatusBadRequest)
		return
	}

	var req struct {
		Runtime                *string            `json:"Runtime"`
		Handler                *string            `json:"Handler"`
		Description            *string            `json:"Description"`
		MemorySize             *int               `json:"MemorySize"`
		Timeout                *int               `json:"Timeout"`
		Environment            *LambdaEnvironment `json:"Environment"`
		Role                   *string            `json:"Role"`
		VpcConfig              *LambdaVpcConfig   `json:"VpcConfig"`
		Layers                 *[]string          `json:"Layers"`
		CapacityProviderConfig map[string]any     `json:"CapacityProviderConfig"`
		DeadLetterConfig       map[string]any     `json:"DeadLetterConfig"`
		DurableConfig          map[string]any     `json:"DurableConfig"`
		EphemeralStorage       map[string]any     `json:"EphemeralStorage"`
		FileSystemConfigs      *[]map[string]any  `json:"FileSystemConfigs"`
		ImageConfig            *LambdaImageConfig `json:"ImageConfig"`
		KMSKeyArn              *string            `json:"KMSKeyArn"`
		LoggingConfig          map[string]any     `json:"LoggingConfig"`
		SnapStart              map[string]any     `json:"SnapStart"`
		TracingConfig          map[string]any     `json:"TracingConfig"`
		RevisionId             *string            `json:"RevisionId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValueException", "Invalid request body", http.StatusBadRequest)
		return
	}
	current, exists := lambdaFunctions.Get(name)
	if !exists {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Function not found: %s", lambdaArn(name))
		return
	}
	if req.RevisionId != nil && *req.RevisionId != current.RevisionId {
		AWSError(w, "PreconditionFailedException",
			"The Revision Id provided does not match the latest Revision Id.", http.StatusPreconditionFailed)
		return
	}
	if req.MemorySize != nil && (*req.MemorySize < 128 || *req.MemorySize > 10240) {
		AWSError(w, "InvalidParameterValueException",
			"MemorySize must be between 128 and 10240", http.StatusBadRequest)
		return
	}
	if req.Timeout != nil && (*req.Timeout < 1 || *req.Timeout > 900) {
		AWSError(w, "InvalidParameterValueException",
			"Timeout must be between 1 and 900", http.StatusBadRequest)
		return
	}
	if !lambdaCheckReservedEnvironment(w, req.Environment) {
		return
	}
	if req.Role != nil && !lambdaCanAssumeRole(w, *req.Role, current.FunctionName) {
		return
	}

	// Lambda re-allocates Hyperplane ENIs when SubnetIds change; validate the new
	// subnets before applying any update.
	var newAllocation lambdaVpcAllocation
	if req.VpcConfig != nil {
		var vpcErr error
		newAllocation, vpcErr = prepareLambdaVpcConfig(req.VpcConfig)
		if vpcErr != nil {
			AWSError(w, "InvalidParameterValueException", vpcErr.Error(), http.StatusBadRequest)
			return
		}
	}
	if req.Layers != nil {
		for _, layerARN := range *req.Layers {
			if _, ok := lambdaLayerVersionByARN(layerARN); !ok {
				AWSErrorf(w, "InvalidParameterValueException", http.StatusBadRequest,
					"Layer version %s does not exist", layerARN)
				return
			}
		}
	}
	if req.EphemeralStorage != nil {
		if size, ok := lambdaNumber(req.EphemeralStorage["Size"]); !ok || size < 512 || size > 10240 {
			AWSError(w, "InvalidParameterValueException",
				"EphemeralStorage.Size must be between 512 and 10240", http.StatusBadRequest)
			return
		}
	}

	found := lambdaFunctions.Update(name, func(fn *LambdaFunction) {
		if req.Runtime != nil {
			fn.Runtime = *req.Runtime
		}
		if req.Handler != nil {
			fn.Handler = *req.Handler
		}
		if req.Description != nil {
			fn.Description = *req.Description
		}
		if req.MemorySize != nil {
			fn.MemorySize = *req.MemorySize
		}
		if req.Timeout != nil {
			fn.Timeout = *req.Timeout
		}
		if req.Environment != nil {
			fn.Environment = req.Environment
		}
		if req.Role != nil {
			fn.Role = *req.Role
		}
		if req.VpcConfig != nil {
			newAllocation.apply(req.VpcConfig)
			fn.VpcConfig = req.VpcConfig
		}
		if req.Layers != nil {
			fn.Layers = append([]string(nil), (*req.Layers)...)
		}
		if req.CapacityProviderConfig != nil {
			fn.CapacityProviderConfig = req.CapacityProviderConfig
		}
		if req.DeadLetterConfig != nil {
			fn.DeadLetterConfig = req.DeadLetterConfig
		}
		if req.DurableConfig != nil {
			fn.DurableConfig = req.DurableConfig
		}
		if req.EphemeralStorage != nil {
			fn.EphemeralStorage = req.EphemeralStorage
		}
		if req.FileSystemConfigs != nil {
			fn.FileSystemConfigs = append([]map[string]any(nil), (*req.FileSystemConfigs)...)
		}
		if req.ImageConfig != nil {
			fn.ImageConfig = req.ImageConfig
		}
		if req.KMSKeyArn != nil {
			fn.KMSKeyArn = *req.KMSKeyArn
		}
		if req.LoggingConfig != nil {
			fn.LoggingConfig = req.LoggingConfig
		}
		if req.SnapStart != nil {
			fn.SnapStart = req.SnapStart
		}
		if req.TracingConfig != nil {
			fn.TracingConfig = req.TracingConfig
		}
		fn.LastModified = time.Now().UTC().Format(time.RFC3339)
		fn.LastUpdateStatus = "Successful"
		fn.RevisionId = sim.NewUUID()
	})

	if !found {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Function not found: %s", lambdaArn(name))
		return
	}

	fn, _ := lambdaFunctions.Get(name)
	sim.WriteJSON(w, http.StatusOK, lambdaConfiguration(fn))
}

// handleLambdaInvoke runs the function through the Lambda Runtime API
// (lambda_runtime.go): stand up a per-invocation Runtime API listener, launch the
// container with AWS_LAMBDA_RUNTIME_API pointing at it, and return what the
// handler posts to /response, or X-Amz-Function-Error: Unhandled for /error.
func handleLambdaInvoke(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	if name == "" {
		AWSError(w, "InvalidParameterValueException", "Function name is required", http.StatusBadRequest)
		return
	}

	queryQualifier := r.URL.Query().Get("Qualifier")
	fn, executedVersion, ok := lambdaResolveInvocationTarget(name, queryQualifier)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Function or version not found: %s", name)
		return
	}

	invocationType := r.Header.Get("X-Amz-Invocation-Type")
	if invocationType == "" {
		invocationType = "RequestResponse"
	}

	w.Header().Set("X-Amz-Executed-Version", executedVersion)

	if strings.EqualFold(invocationType, "DryRun") {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if ce := r.Header.Get("Content-Encoding"); ce != "" {
		AWSError(w, "InvalidRequest",
			fmt.Sprintf("Content-Encoding %q not supported on Lambda Invoke", ce),
			http.StatusUnsupportedMediaType)
		return
	}
	payload, err := io.ReadAll(r.Body)
	if err != nil {
		AWSError(w, "RequestBodyInvalid",
			"failed to read invocation payload: "+err.Error(), http.StatusBadRequest)
		return
	}
	if strings.EqualFold(invocationType, "Event") {
		if lambdaRefuseOversizedRequest(w, payload, lambdaAsyncMaxPayload, "Invoke") {
			return
		}
	} else if lambdaRefuseOversizedRequest(w, payload, lambdaSyncMaxPayload, "InvokeFunction") {
		return
	}
	durableARN := ""
	if fn.DurableConfig != nil {
		if !lambdaInvocationHasQualifier(name, queryQualifier) {
			AWSError(w, "InvalidParameterValueException",
				"Durable functions must be invoked with a version, alias, or $LATEST qualifier",
				http.StatusBadRequest)
			return
		}
		var durableErr string
		durableARN, _, durableErr = lambdaBeginDurableExecution(
			fn,
			executedVersion,
			r.Header.Get("X-Amz-Durable-Execution-Name"),
			payload,
		)
		if durableErr != "" {
			AWSError(w, "DurableExecutionAlreadyStartedException", durableErr, http.StatusConflict)
			return
		}
		w.Header().Set("X-Amz-Durable-Execution-Arn", durableARN)
	}

	switch strings.ToLower(invocationType) {
	case "event":
		if durableARN != "" {
			lambdaStartDurableCoordinator(durableARN, fn)
		} else {
			// Async invocation runs the function for real in the background,
			// producing the same Runtime API callbacks and logs as a
			// synchronous invocation.
			lambdaInvokeAsynchronouslyTraced(fn, payload, lambdaAsyncQualifier(name, queryQualifier), r.Header.Get("X-Amzn-Trace-Id"))
		}
		w.WriteHeader(http.StatusAccepted)
	default:
		// Image and ZIP packages both run through the Lambda Runtime API. A request with
		// a Content-Encoding fails loudly rather than forward the compressed body into
		// the runtime.
		var responseBody []byte
		var unhandled bool
		if durableARN != "" {
			lambdaDeclareDurableWait(r.Context(), fn)
			lambdaStartDurableCoordinator(durableARN, fn)
			responseBody, unhandled = lambdaWaitForDurableExecution(r.Context(), durableARN)
		} else {
			sim.DeclareWait(r.Context(), lambdaInvokeWaitLimit(fn))
			var serviceErr *lambdaServiceError
			responseBody, unhandled, serviceErr = invokeLambdaViaRuntimeAPI(
				lambdaWithTraceHeader(lambdaWithResponseLimit(sim.LifetimeContext(r.Context()), lambdaSyncMaxResponse), r.Header.Get("X-Amzn-Trace-Id")), fn, payload)
			if serviceErr != nil {
				lambdaWriteServiceError(w, serviceErr)
				return
			}
		}
		if unhandled {
			w.Header().Set("X-Amz-Function-Error", "Unhandled")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(responseBody)
	}
}

func handleLambdaListFunctions(w http.ResponseWriter, r *http.Request) {
	stored := lambdaFunctions.List()

	marker := r.URL.Query().Get("Marker")
	maxItems := 50
	if raw := r.URL.Query().Get("MaxItems"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			maxItems = n
		}
	}
	allVersions := strings.EqualFold(r.URL.Query().Get("FunctionVersion"), "ALL")

	// Build the full result list. Default (no FunctionVersion) returns
	// $LATEST for each function; FunctionVersion=ALL additionally
	// includes every published version with a version-qualified ARN.
	type listed struct {
		pos    int
		config lambdaFunctionConfiguration
	}
	var all []listed
	for _, fn := range stored {
		all = append(all, listed{0, lambdaConfiguration(fn)})
		if allVersions {
			published, _ := lambdaVersions.Get(fn.FunctionName)
			for i, v := range published {
				all = append(all, listed{i + 1, lambdaConfigurationFromVersion(v)})
			}
		}
	}

	page, next, pageOK := awsKeyPage(w, lambdaBadToken, all, func(l listed) string {
		return l.config.FunctionName + "\x00" + listq.IntKey(int64(l.pos))
	}, marker, maxItems, 50)
	if !pageOK {
		return
	}
	functions := make([]lambdaFunctionConfiguration, 0, len(page))
	for _, l := range page {
		functions = append(functions, l.config)
	}

	out := map[string]any{"Functions": functions}
	if next != "" {
		out["NextMarker"] = next
	}
	sim.WriteJSON(w, http.StatusOK, out)
}

func lambdaConfigurationFromVersion(v LambdaVersion) lambdaFunctionConfiguration {
	return lambdaFunctionConfiguration{
		FunctionName:           v.FunctionName,
		FunctionArn:            v.FunctionArn,
		Runtime:                v.Runtime,
		Role:                   v.Role,
		Handler:                v.Handler,
		CodeSha256:             v.CodeSha256,
		CodeSize:               v.CodeSize,
		Description:            v.Description,
		MemorySize:             v.MemorySize,
		Timeout:                v.Timeout,
		State:                  v.State,
		LastUpdateStatus:       v.LastUpdateStatus,
		LastModified:           v.LastModified,
		RevisionId:             v.RevisionId,
		Version:                v.Version,
		PackageType:            v.PackageType,
		Architectures:          v.Architectures,
		Environment:            v.Environment,
		ImageConfigResponse:    v.ImageConfigResponse,
		VpcConfig:              v.VpcConfig,
		Layers:                 v.Layers,
		CapacityProviderConfig: v.CapacityProviderConfig,
		DeadLetterConfig:       v.DeadLetterConfig,
		DurableConfig:          v.DurableConfig,
		EphemeralStorage:       v.EphemeralStorage,
		FileSystemConfigs:      v.FileSystemConfigs,
		KMSKeyArn:              v.KMSKeyArn,
		LoggingConfig:          v.LoggingConfig,
		SnapStart:              v.SnapStart,
		TracingConfig:          v.TracingConfig,
	}
}

// lambdaESMUUIDFromARN is the mapping an event source mapping ARN names.
func lambdaESMUUIDFromARN(arn string) (string, bool) {
	return awsARNResourceID(arn, "event-source-mapping")
}

// lambdaUpdateESMTags changes an event source mapping's tags, reporting false
// when the mapping does not exist.
func lambdaUpdateESMTags(w http.ResponseWriter, uuid string, change func(tags map[string]string)) bool {
	if _, ok := lambdaESMs.Get(uuid); !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Event source mapping not found: %s", uuid)
		return false
	}
	lambdaESMTags.Upsert(uuid, func(tags *map[string]string) {
		if *tags == nil {
			*tags = map[string]string{}
		}
		change(*tags)
	})
	return true
}

func handleLambdaListTags(w http.ResponseWriter, r *http.Request) {
	arn := r.PathValue("arn")
	if uuid, ok := lambdaESMUUIDFromARN(arn); ok {
		if !lambdaUpdateESMTags(w, uuid, func(map[string]string) {}) {
			return
		}
		tags, _ := lambdaESMTags.Get(uuid)
		sim.WriteJSON(w, http.StatusOK, map[string]any{"Tags": tags})
		return
	}
	name := arn
	if strings.Contains(arn, ":function:") {
		parts := strings.SplitN(arn, ":function:", 2)
		if len(parts) == 2 {
			name = parts[1]
		}
	}

	fn, ok := lambdaFunctions.Get(name)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Function not found: %s", lambdaArn(name))
		return
	}

	tags := fn.Tags
	if tags == nil {
		tags = map[string]string{}
	}

	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"Tags": tags,
	})
}

// lambdaLogSink implements sim.LogSink and writes log lines to CloudWatch
// for Lambda function invocations.
type lambdaLogSink struct {
	logGroup  string
	logStream string
}

func (s *lambdaLogSink) WriteLog(line sim.LogLine) {
	cwIngestWorkloadLogLine(s.logGroup, s.logStream, line.Text, line.Timestamp)
}

// handleLambdaUntagResource implements DELETE /2017-03-31/tags/{arn}?tagKeys=…;
// removing an absent key still returns 204. Like handleLambdaTagResource, key on
// the function-name part of the ARN and ignore its account ID.
func handleLambdaUntagResource(w http.ResponseWriter, r *http.Request) {
	arn := r.PathValue("arn")
	if uuid, ok := lambdaESMUUIDFromARN(arn); ok {
		if lambdaUpdateESMTags(w, uuid, func(tags map[string]string) {
			for _, k := range r.URL.Query()["tagKeys"] {
				delete(tags, k)
			}
		}) {
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	name := arn
	if strings.Contains(arn, ":function:") {
		parts := strings.SplitN(arn, ":function:", 2)
		if len(parts) == 2 {
			name = parts[1]
		}
	}

	tagKeys := r.URL.Query()["tagKeys"]

	found := lambdaFunctions.Update(name, func(fn *LambdaFunction) {
		if fn.Tags == nil {
			return
		}
		for _, k := range tagKeys {
			delete(fn.Tags, k)
		}
	})

	if !found {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Function not found: %s", lambdaArn(name))
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func handleLambdaTagResource(w http.ResponseWriter, r *http.Request) {
	arn := r.PathValue("arn")
	name := arn
	if strings.Contains(arn, ":function:") {
		parts := strings.SplitN(arn, ":function:", 2)
		if len(parts) == 2 {
			name = parts[1]
		}
	}

	var req struct {
		Tags map[string]string `json:"Tags"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValueException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if uuid, ok := lambdaESMUUIDFromARN(arn); ok {
		if lambdaUpdateESMTags(w, uuid, func(tags map[string]string) {
			for k, v := range req.Tags {
				tags[k] = v
			}
		}) {
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}

	found := lambdaFunctions.Update(name, func(fn *LambdaFunction) {
		if fn.Tags == nil {
			fn.Tags = make(map[string]string)
		}
		for k, v := range req.Tags {
			fn.Tags[k] = v
		}
	})

	if !found {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Function not found: %s", lambdaArn(name))
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
