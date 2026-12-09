package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// AWS Lambda numbers versions from "1". A version freezes the code reference,
// and its FunctionArn carries the version (`...:function:<name>:<version>`).
type LambdaVersion struct {
	FunctionName           string                        `json:"FunctionName"`
	FunctionArn            string                        `json:"FunctionArn"`
	Version                string                        `json:"Version"`
	Runtime                string                        `json:"Runtime,omitempty"`
	Role                   string                        `json:"Role"`
	Handler                string                        `json:"Handler,omitempty"`
	Code                   *LambdaFunctionCode           `json:"Code,omitempty"`
	CodeSha256             string                        `json:"CodeSha256,omitempty"`
	CodeSize               int64                         `json:"CodeSize"`
	MemorySize             int                           `json:"MemorySize"`
	Timeout                int                           `json:"Timeout"`
	State                  string                        `json:"State"`
	LastUpdateStatus       string                        `json:"LastUpdateStatus,omitempty"`
	LastModified           string                        `json:"LastModified"`
	RevisionId             string                        `json:"RevisionId"`
	PackageType            string                        `json:"PackageType,omitempty"`
	Description            string                        `json:"Description,omitempty"`
	Layers                 []lambdaLayerConfiguration    `json:"Layers,omitempty"`
	Architectures          []string                      `json:"Architectures,omitempty"`
	Environment            *LambdaEnvironment            `json:"Environment,omitempty"`
	ImageConfigResponse    *LambdaImageConfigResponse    `json:"ImageConfigResponse,omitempty"`
	VpcConfig              *lambdaVpcConfigConfiguration `json:"VpcConfig,omitempty"`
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

type LambdaAlias struct {
	AliasArn        string                    `json:"AliasArn"`
	Name            string                    `json:"Name"`
	FunctionVersion string                    `json:"FunctionVersion"`
	Description     string                    `json:"Description,omitempty"`
	RevisionId      string                    `json:"RevisionId"`
	RoutingConfig   *LambdaAliasRoutingConfig `json:"RoutingConfig,omitempty"`
}

type LambdaAliasRoutingConfig struct {
	AdditionalVersionWeights map[string]float64 `json:"AdditionalVersionWeights,omitempty"`
}

// AddPermission appends a statement; RemovePermission removes it by Sid.
type LambdaPolicyStatement struct {
	Sid    string `json:"Sid"`
	Effect string `json:"Effect"`
	// Principal is the element AWS Lambda writes for the principal the
	// permission names: an object keyed by its kind, or "*".
	Principal any            `json:"Principal"`
	Action    string         `json:"Action"`
	Resource  string         `json:"Resource"`
	Condition map[string]any `json:"Condition,omitempty"`
}

// LambdaFunctionUrlConfig is the per-function URL config. FunctionUrl is
// the canonical `https://<id>.lambda-url.<region>.on.aws/`, which
// registerLambdaFunctionURLDataPlane serves.
type LambdaFunctionUrlConfig struct {
	FunctionArn      string `json:"FunctionArn"`
	FunctionUrl      string `json:"FunctionUrl"`
	AuthType         string `json:"AuthType"`
	CreationTime     string `json:"CreationTime"`
	LastModifiedTime string `json:"LastModifiedTime"`
	InvokeMode       string `json:"InvokeMode,omitempty"`
	Cors             any    `json:"Cors,omitempty"`
}

// lambdaVersionExists reports whether fn has version. $LATEST always exists; any
// other version must come from a PublishVersion call.
func lambdaVersionExists(fn, version string) bool {
	if version == "" || version == "$LATEST" {
		return true
	}
	versions, _ := lambdaVersions.Get(fn)
	for _, v := range versions {
		if v.Version == version {
			return true
		}
	}
	return false
}

var (
	lambdaVersions   sim.Store[[]LambdaVersion]
	lambdaAliases    sim.Store[map[string]LambdaAlias]
	lambdaPolicies   sim.Store[[]LambdaPolicyStatement]
	lambdaURLConfigs sim.Store[LambdaFunctionUrlConfig]
)

func latestLambdaVersion(fn LambdaFunction) LambdaVersion {
	arn := fn.FunctionArn
	if !strings.HasSuffix(arn, ":$LATEST") {
		arn += ":$LATEST"
	}
	version := lambdaVersionFromFunction(fn)
	version.FunctionArn = arn
	version.Version = "$LATEST"
	return version
}

func lambdaVersionFromFunction(fn LambdaFunction) LambdaVersion {
	version := LambdaVersion{
		FunctionName:           fn.FunctionName,
		Runtime:                fn.Runtime,
		Role:                   fn.Role,
		Handler:                fn.Handler,
		Code:                   fn.Code,
		CodeSha256:             fn.CodeSha256,
		CodeSize:               fn.CodeSize,
		MemorySize:             fn.MemorySize,
		Timeout:                fn.Timeout,
		State:                  fn.State,
		LastUpdateStatus:       fn.LastUpdateStatus,
		LastModified:           fn.LastModified,
		RevisionId:             fn.RevisionId,
		PackageType:            fn.PackageType,
		Description:            fn.Description,
		Layers:                 lambdaLayerConfigurations(fn.Layers),
		Architectures:          fn.Architectures,
		Environment:            fn.Environment,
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
	if fn.ImageConfig != nil {
		version.ImageConfigResponse = &LambdaImageConfigResponse{ImageConfig: fn.ImageConfig}
	}
	return version
}

func lambdaFunctionFromVersion(version LambdaVersion) LambdaFunction {
	function := LambdaFunction{
		FunctionName:           version.FunctionName,
		FunctionArn:            version.FunctionArn,
		Runtime:                version.Runtime,
		Role:                   version.Role,
		Handler:                version.Handler,
		Code:                   version.Code,
		CodeSha256:             version.CodeSha256,
		CodeSize:               version.CodeSize,
		Description:            version.Description,
		MemorySize:             version.MemorySize,
		Timeout:                version.Timeout,
		Environment:            version.Environment,
		State:                  version.State,
		LastUpdateStatus:       version.LastUpdateStatus,
		LastModified:           version.LastModified,
		RevisionId:             version.RevisionId,
		Version:                version.Version,
		PackageType:            version.PackageType,
		Architectures:          version.Architectures,
		VpcConfig:              nil,
		CapacityProviderConfig: version.CapacityProviderConfig,
		DeadLetterConfig:       version.DeadLetterConfig,
		DurableConfig:          version.DurableConfig,
		EphemeralStorage:       version.EphemeralStorage,
		FileSystemConfigs:      version.FileSystemConfigs,
		KMSKeyArn:              version.KMSKeyArn,
		LoggingConfig:          version.LoggingConfig,
		SnapStart:              version.SnapStart,
		TracingConfig:          version.TracingConfig,
	}
	if version.ImageConfigResponse != nil {
		function.ImageConfig = version.ImageConfigResponse.ImageConfig
	}
	if version.VpcConfig != nil {
		function.VpcConfig = &LambdaVpcConfig{
			SubnetIds:               version.VpcConfig.SubnetIds,
			SecurityGroupIds:        version.VpcConfig.SecurityGroupIds,
			VpcId:                   version.VpcConfig.VpcId,
			Ipv6AllowedForDualStack: version.VpcConfig.Ipv6AllowedForDualStack,
		}
	}
	function.Layers = make([]string, 0, len(version.Layers))
	for _, layer := range version.Layers {
		function.Layers = append(function.Layers, layer.Arn)
	}
	return function
}

func publishLambdaVersion(name, description string, fn LambdaFunction) LambdaVersion {
	var v LambdaVersion
	lambdaVersions.Upsert(name, func(versions *[]LambdaVersion) {
		version := strconv.Itoa(len(*versions) + 1)
		v = lambdaVersionFromFunction(fn)
		v.FunctionArn = fn.FunctionArn + ":" + version
		v.Version = version
		v.State = "Active"
		v.LastUpdateStatus = "Successful"
		v.LastModified = time.Now().UTC().Format(time.RFC3339)
		v.RevisionId = sim.NewUUID()
		v.Description = description
		*versions = append(*versions, v)
	})
	return v
}

func handleLambdaPublishVersion(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	fn, ok := lambdaFunctions.Get(name)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Function not found: %s", name)
		return
	}
	var req struct {
		Description string `json:"Description"`
		RevisionId  string `json:"RevisionId"`
	}
	if r.ContentLength > 0 {
		if err := sim.ReadJSON(r, &req); err != nil {
			AWSError(w, "InvalidParameterValueException",
				"Invalid request body", http.StatusBadRequest)
			return
		}
	}
	if req.RevisionId != "" && req.RevisionId != fn.RevisionId {
		AWSError(w, "PreconditionFailedException",
			"The RevisionId provided does not match the latest RevisionId for the function",
			http.StatusPreconditionFailed)
		return
	}

	var added int64
	if lambdaManagedCode(fn.PackageType, fn.Code) {
		added = fn.CodeSize
	}
	release, ok := lambdaReserveCodeStorage(w, added, 0)
	if !ok {
		return
	}
	defer release()
	v := publishLambdaVersion(name, req.Description, fn)
	sim.WriteJSON(w, http.StatusCreated, lambdaConfigurationFromVersion(v))
}

func handleLambdaListVersions(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	if _, ok := lambdaFunctions.Get(name); !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Function not found: %s", name)
		return
	}
	published, _ := lambdaVersions.Get(name)
	versions := make([]lambdaFunctionConfiguration, 0, len(published)+1)
	if fn, ok := lambdaFunctions.Get(name); ok {
		versions = append(versions, lambdaConfigurationFromVersion(latestLambdaVersion(fn)))
	}
	for _, v := range published {
		versions = append(versions, lambdaConfigurationFromVersion(v))
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"Versions": versions})
}

func handleLambdaCreateAlias(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	fn, ok := lambdaFunctions.Get(name)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Function not found: %s", name)
		return
	}
	var req struct {
		Name            string                    `json:"Name"`
		FunctionVersion string                    `json:"FunctionVersion"`
		Description     string                    `json:"Description"`
		RoutingConfig   *LambdaAliasRoutingConfig `json:"RoutingConfig"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValueException",
			"Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Name == "" {
		AWSError(w, "InvalidParameterValueException",
			"Name is required", http.StatusBadRequest)
		return
	}
	if !lambdaVersionExists(name, req.FunctionVersion) {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Function version not found: %s on %s", req.FunctionVersion, name)
		return
	}
	alias := LambdaAlias{
		AliasArn:        fn.FunctionArn + ":" + req.Name,
		Name:            req.Name,
		FunctionVersion: req.FunctionVersion,
		Description:     req.Description,
		RevisionId:      sim.NewUUID(),
		RoutingConfig:   req.RoutingConfig,
	}
	if alias.RoutingConfig != nil && len(alias.RoutingConfig.AdditionalVersionWeights) == 0 {
		alias.RoutingConfig = nil
	}
	conflict := false
	lambdaAliases.Upsert(name, func(aliases *map[string]LambdaAlias) {
		if *aliases == nil {
			*aliases = map[string]LambdaAlias{}
		}
		if _, exists := (*aliases)[req.Name]; exists {
			conflict = true
			return
		}
		(*aliases)[req.Name] = alias
	})
	if conflict {
		AWSErrorf(w, "ResourceConflictException", http.StatusConflict,
			"Alias already exists: %s", req.Name)
		return
	}
	sim.WriteJSON(w, http.StatusCreated, alias)
}

func handleLambdaListAliases(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	if _, ok := lambdaFunctions.Get(name); !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Function not found: %s", name)
		return
	}
	aliases, _ := lambdaAliases.Get(name)
	out := make([]LambdaAlias, 0, len(aliases))
	for _, a := range aliases {
		out = append(out, a)
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"Aliases": out})
}

func handleLambdaGetAlias(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	aliasName := sim.PathParam(r, "alias")
	if as, ok := lambdaAliases.Get(name); ok {
		if a, ok := as[aliasName]; ok {
			sim.WriteJSON(w, http.StatusOK, a)
			return
		}
	}
	AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
		"Alias %s not found on function %s", aliasName, name)
}

func handleLambdaUpdateAlias(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	aliasName := sim.PathParam(r, "alias")
	var req struct {
		FunctionVersion string                    `json:"FunctionVersion"`
		Description     string                    `json:"Description"`
		RoutingConfig   *LambdaAliasRoutingConfig `json:"RoutingConfig"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValueException",
			"Invalid request body", http.StatusBadRequest)
		return
	}
	as, ok := lambdaAliases.Get(name)
	if !ok || as[aliasName].Name == "" {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Alias %s not found on function %s", aliasName, name)
		return
	}
	a := as[aliasName]
	if req.FunctionVersion != "" {
		if !lambdaVersionExists(name, req.FunctionVersion) {
			AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
				"Function version not found: %s on %s", req.FunctionVersion, name)
			return
		}
		a.FunctionVersion = req.FunctionVersion
	}
	if req.Description != "" {
		a.Description = req.Description
	}
	if req.RoutingConfig != nil {
		if len(req.RoutingConfig.AdditionalVersionWeights) == 0 {
			a.RoutingConfig = nil
		} else {
			a.RoutingConfig = req.RoutingConfig
		}
	}
	a.RevisionId = sim.NewUUID()
	as[aliasName] = a
	lambdaAliases.Put(name, as)
	lambdaEnvironments.reconcile(name)
	sim.WriteJSON(w, http.StatusOK, a)
}

func handleLambdaDeleteAlias(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	aliasName := sim.PathParam(r, "alias")
	as, ok := lambdaAliases.Get(name)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound, "Function not found: %s", name)
		return
	}
	if _, ok := as[aliasName]; !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound, "Alias not found: %s", aliasName)
		return
	}
	delete(as, aliasName)
	lambdaAliases.Put(name, as)
	lambdaPCs.Delete(name + ":" + aliasName)
	lambdaEnvironments.reconcile(name)
	w.WriteHeader(http.StatusNoContent)
}

func handleLambdaAddPermission(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	fn, ok := lambdaFunctions.Get(name)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Function not found: %s", name)
		return
	}
	var req struct {
		StatementId           string `json:"StatementId"`
		Action                string `json:"Action"`
		Principal             string `json:"Principal"`
		SourceArn             string `json:"SourceArn"`
		SourceAccount         string `json:"SourceAccount"`
		PrincipalOrgID        string `json:"PrincipalOrgID"`
		EventSourceToken      string `json:"EventSourceToken"`
		FunctionUrlAuthType   string `json:"FunctionUrlAuthType"`
		InvokedViaFunctionUrl *bool  `json:"InvokedViaFunctionUrl"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValueException",
			"Invalid request body", http.StatusBadRequest)
		return
	}
	if req.StatementId == "" || req.Action == "" || req.Principal == "" {
		AWSError(w, "InvalidParameterValueException",
			"StatementId, Action, Principal are required",
			http.StatusBadRequest)
		return
	}
	stmt := LambdaPolicyStatement{
		Sid:       req.StatementId,
		Effect:    "Allow",
		Principal: lambdaPermissionPrincipal(req.Principal),
		Action:    req.Action,
		Resource:  fn.FunctionArn,
	}
	// Each scoping member becomes the condition AWS Lambda writes for it.
	cond := map[string]any{}
	equals := map[string]any{}
	if req.SourceArn != "" {
		cond["ArnLike"] = map[string]any{"AWS:SourceArn": req.SourceArn}
	}
	if req.SourceAccount != "" {
		equals["AWS:SourceAccount"] = req.SourceAccount
	}
	if req.PrincipalOrgID != "" {
		equals["aws:PrincipalOrgID"] = req.PrincipalOrgID
	}
	if req.EventSourceToken != "" {
		equals["lambda:EventSourceToken"] = req.EventSourceToken
	}
	if req.FunctionUrlAuthType != "" {
		equals["lambda:FunctionUrlAuthType"] = req.FunctionUrlAuthType
	}
	if len(equals) > 0 {
		cond["StringEquals"] = equals
	}
	if req.InvokedViaFunctionUrl != nil && *req.InvokedViaFunctionUrl {
		cond["Bool"] = map[string]any{"lambda:InvokedViaFunctionUrl": "true"}
	}
	if len(cond) > 0 {
		stmt.Condition = cond
	}
	conflict := false
	var stmts []LambdaPolicyStatement
	lambdaPolicies.Upsert(name, func(policies *[]LambdaPolicyStatement) {
		for _, existing := range *policies {
			if existing.Sid == req.StatementId {
				conflict = true
				return
			}
		}
		*policies = append(*policies, stmt)
		stmts = append([]LambdaPolicyStatement(nil), (*policies)...)
	})
	if conflict {
		AWSErrorf(w, "ResourceConflictException", http.StatusConflict,
			"Statement %s already exists", req.StatementId)
		return
	}
	lambdaMirrorResourcePolicy(fn.FunctionArn, stmts)
	stmtJSON, err := json.Marshal(stmt)
	if err != nil {
		AWSError(w, "InternalServerError",
			"failed to serialise policy statement: "+err.Error(),
			http.StatusInternalServerError)
		return
	}
	sim.WriteJSON(w, http.StatusCreated, map[string]any{
		"Statement": string(stmtJSON),
	})
}

func handleLambdaGetPolicy(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	if _, ok := lambdaFunctions.Get(name); !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Function not found: %s", name)
		return
	}
	stmts, _ := lambdaPolicies.Get(name)
	if len(stmts) == 0 {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"No policy on function: %s", name)
		return
	}
	policyDoc := map[string]any{
		"Version":   "2012-10-17",
		"Id":        "default",
		"Statement": stmts,
	}
	docJSON, err := json.Marshal(policyDoc)
	if err != nil {
		AWSError(w, "InternalServerError",
			"failed to serialise policy document: "+err.Error(),
			http.StatusInternalServerError)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"Policy":     string(docJSON),
		"RevisionId": sim.NewUUID(),
	})
}

func handleLambdaRemovePermission(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	sid := sim.PathParam(r, "statement")
	stmts, _ := lambdaPolicies.Get(name)
	out := make([]LambdaPolicyStatement, 0, len(stmts))
	found := false
	for _, s := range stmts {
		if s.Sid == sid {
			found = true
			continue
		}
		out = append(out, s)
	}
	if !found {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Statement %s not found on function %s", sid, name)
		return
	}
	lambdaPolicies.Put(name, out)
	remaining := append([]LambdaPolicyStatement(nil), out...)
	if fn, ok := lambdaFunctions.Get(name); ok {
		lambdaMirrorResourcePolicy(fn.FunctionArn, remaining)
	}
	w.WriteHeader(http.StatusNoContent)
}

// lambdaMirrorResourcePolicy mirrors the function policy into the
// resource-policy store under the function ARN for the enforcement gate, and
// clears it when no statements remain.
func lambdaMirrorResourcePolicy(functionArn string, stmts []LambdaPolicyStatement) {
	if len(stmts) == 0 {
		iamDeleteResourcePolicy(functionArn)
		return
	}
	doc := map[string]any{
		"Version":   "2012-10-17",
		"Id":        "default",
		"Statement": stmts,
	}
	docJSON, err := json.Marshal(doc)
	if err != nil {
		return
	}
	iamPutResourcePolicy(functionArn, string(docJSON))
}

func handleLambdaCreateFunctionUrlConfig(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	fn, ok := lambdaFunctions.Get(name)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"Function not found: %s", name)
		return
	}
	var req struct {
		AuthType   string `json:"AuthType"`
		InvokeMode string `json:"InvokeMode"`
		Cors       any    `json:"Cors"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValueException",
			"Invalid request body", http.StatusBadRequest)
		return
	}
	if req.AuthType == "" {
		req.AuthType = "NONE"
	}
	if req.InvokeMode == "" {
		// The model documents BUFFERED as the default.
		req.InvokeMode = "BUFFERED"
	}
	now := time.Now().UTC().Format(time.RFC3339)
	urlID := strings.ToLower(sim.NewUUID()[:24])
	urlConfig := LambdaFunctionUrlConfig{
		FunctionArn:      fn.FunctionArn,
		FunctionUrl:      fmt.Sprintf("https://%s.lambda-url.%s.on.aws/", urlID, awsRegion()),
		AuthType:         req.AuthType,
		CreationTime:     now,
		LastModifiedTime: now,
		InvokeMode:       req.InvokeMode,
		Cors:             req.Cors,
	}
	if _, exists := lambdaURLConfigs.Get(name); exists {
		AWSErrorf(w, "ResourceConflictException", http.StatusConflict,
			"FunctionUrlConfig already exists for %s", name)
		return
	}
	lambdaURLConfigs.Put(name, urlConfig)
	// CreateFunctionUrlConfig's output, unlike Get's and Update's, carries no
	// LastModifiedTime.
	sim.WriteJSON(w, http.StatusCreated, map[string]any{
		"FunctionArn":  urlConfig.FunctionArn,
		"FunctionUrl":  urlConfig.FunctionUrl,
		"AuthType":     urlConfig.AuthType,
		"CreationTime": urlConfig.CreationTime,
		"InvokeMode":   urlConfig.InvokeMode,
		"Cors":         urlConfig.Cors,
	})
}

func handleLambdaGetFunctionUrlConfig(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	cfg, ok := lambdaURLConfigs.Get(name)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"FunctionUrlConfig not found for %s", name)
		return
	}
	sim.WriteJSON(w, http.StatusOK, cfg)
}

func handleLambdaUpdateFunctionUrlConfig(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	var req struct {
		AuthType   string `json:"AuthType"`
		InvokeMode string `json:"InvokeMode"`
		Cors       any    `json:"Cors"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidParameterValueException",
			"Invalid request body", http.StatusBadRequest)
		return
	}
	cfg, ok := lambdaURLConfigs.Get(name)
	if !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"FunctionUrlConfig not found for %s", name)
		return
	}
	if req.AuthType != "" {
		cfg.AuthType = req.AuthType
	}
	if req.InvokeMode != "" {
		cfg.InvokeMode = req.InvokeMode
	}
	if req.Cors != nil {
		cfg.Cors = req.Cors
	}
	cfg.LastModifiedTime = time.Now().UTC().Format(time.RFC3339)
	lambdaURLConfigs.Put(name, cfg)
	sim.WriteJSON(w, http.StatusOK, cfg)
}

func handleLambdaDeleteFunctionUrlConfig(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "name")
	if _, ok := lambdaURLConfigs.Get(name); !ok {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusNotFound,
			"FunctionUrlConfig not found for %s", name)
		return
	}
	lambdaURLConfigs.Delete(name)
	w.WriteHeader(http.StatusNoContent)
}

// lambdaPermissionPrincipal renders the principal an AddPermission names the
// way AWS Lambda writes it into the function's policy: a service by its
// principal name, an account by its root ARN, an IAM user or role by its own
// ARN, and "*" as the wildcard.
func lambdaPermissionPrincipal(principal string) any {
	switch {
	case principal == "*":
		return "*"
	case strings.HasPrefix(principal, "arn:"):
		return map[string]any{"AWS": principal}
	case strings.HasSuffix(principal, ".amazonaws.com"):
		return map[string]any{"Service": principal}
	case len(principal) == 12 && strings.Trim(principal, "0123456789") == "":
		return map[string]any{"AWS": awsARNOf("iam", "", principal, "root")}
	}
	return map[string]any{"Service": principal}
}
