package main

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/gateway"
)

// TestInvokeMethod and TestInvokeAuthorizer run the execute-api pipeline
// against the API as it is defined now, on a stage named test-invoke-stage
// with the stage variables the request gives. TestInvokeMethod bypasses the
// method's authorization, as the console's test does.

const apigwTestInvokeStage = "test-invoke-stage"

// apigwTestInvokeExecution is the execution of a simulated request to an
// API's current definition.
func apigwTestInvokeExecution(api APIGWRestApi, pathWithQuery, body string, headers map[string]string, multi map[string][]string, stageVars map[string]string) (*apigwExecution, error) {
	path, rawQuery, _ := strings.Cut(pathWithQuery, "?")
	if path == "" {
		path = "/"
	}
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, err
	}
	header := http.Header{}
	for k, v := range headers {
		header.Set(k, v)
	}
	for k, values := range multi {
		header.Del(k)
		for _, v := range values {
			header.Add(k, v)
		}
	}
	return &apigwExecution{
		api:         api,
		stage:       apigwTestInvokeStage,
		stageVars:   stageVars,
		testInvoke:  true,
		path:        path,
		requestPath: "/" + apigwTestInvokeStage + path,
		rawQuery:    rawQuery,
		query:       query,
		header:      header,
		body:        []byte(body),
		domainName:  "testPrefix.testDomainName",
		sourceIP:    "test-invoke-source-ip",
		requestID:   sim.NewUUID(),
		extendedID:  apigwExtendedRequestID(),
		requestTime: time.Now().UTC(),
		trace:       gateway.NewTrace(),
		deployed: apigwDeployedApi{
			Api:              api,
			Authorizers:      apigwListItems(apigwAuthorizers, api.Id),
			Validators:       apigwListItems(apigwRequestValidators, api.Id),
			GatewayResponses: apigwListItems(apigwGatewayResponses, api.Id),
			Models:           apigwListItems(apigwModels, api.Id),
		},
	}, nil
}

// apigwExecutionLog renders a trace the way API Gateway's execution log
// reads: each line stamped with the time it was written.
func apigwExecutionLog(x *apigwExecution, head []string, tail []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Execution log for request %s\n", x.requestID)
	stamp := func(at time.Time, line string) {
		fmt.Fprintf(&b, "%s : %s\n", at.UTC().Format("Mon Jan 02 15:04:05 MST 2006"), line)
	}
	for _, line := range head {
		stamp(x.trace.Start(), line)
	}
	for _, e := range x.trace.Entries() {
		stamp(e.At, e.Message)
	}
	for _, line := range tail {
		stamp(time.Now(), line)
	}
	return b.String()
}

func handleAPIGWTestInvokeMethod(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "restApiId")
	resourceID := sim.PathParam(r, "resourceId")
	httpMethod := sim.PathParam(r, "httpMethod")
	m, ok := apigwMethods.Get(apigwMethodKey(apiID, resourceID, httpMethod))
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Method identifier specified")
		return
	}
	var req struct {
		PathWithQueryString string              `json:"pathWithQueryString"`
		Body                string              `json:"body"`
		Headers             map[string]string   `json:"headers"`
		MultiValueHeaders   map[string][]string `json:"multiValueHeaders"`
		ClientCertificateId string              `json:"clientCertificateId"`
		StageVariables      map[string]string   `json:"stageVariables"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "BadRequestException", err.Error(), http.StatusBadRequest)
		return
	}
	api, ok := apigwRestApis.Get(apiID)
	resource, found := apigwResources.Get(apiID + "/" + resourceID)
	if !ok || !found {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Method identifier specified")
		return
	}
	x, err := apigwTestInvokeExecution(api, req.PathWithQueryString, req.Body, req.Headers, req.MultiValueHeaders, req.StageVariables)
	if err != nil {
		AWSError(w, "BadRequestException", "Invalid pathWithQueryString: "+err.Error(), http.StatusBadRequest)
		return
	}
	x.method = apigwMethodView(m)
	x.httpMethod = m.HttpMethod
	x.resourceID, x.resourcePath = resourceID, resource.Path
	var table gateway.Table[string]
	_ = table.Add(gateway.AnyMethod, resource.Path, resource.Path)
	match, matched, _ := table.Match(m.HttpMethod, x.path)
	if !matched {
		AWSError(w, "BadRequestException", "Invalid pathWithQueryString: the path does not match the resource path "+resource.Path, http.StatusBadRequest)
		return
	}
	x.pathParams = match.Params
	pipeline := apigwPipeline(r)
	pipeline.Authorize = func(_ context.Context, x *apigwExecution) error { return apigwValidateParameters(x) }
	runErr := pipeline.Run(r.Context(), x.trace, x)
	status := x.response.Status
	body := string(x.response.Body)
	header := x.response.Header
	if runErr != nil {
		refusal := apigwRefusalOf(runErr)
		status, body = refusal.Status, fmt.Sprintf(`{"message":%s}`, apigwJSONString(refusal.Message))
		header = http.Header{"Content-Type": {"application/json"}, "X-Amzn-ErrorType": {apigwGatewayErrorTypes[refusal.Kind]}}
	}
	tail := []string{fmt.Sprintf("Method completed with status: %d", status)}
	if runErr == nil {
		tail = append([]string{"Successfully completed execution"}, tail...)
	}
	single := map[string]string{}
	for k, v := range header {
		if len(v) > 0 {
			single[k] = v[len(v)-1]
		}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"status":            status,
		"body":              body,
		"headers":           single,
		"multiValueHeaders": map[string][]string(header),
		"log": apigwExecutionLog(x, []string{
			"Starting execution for request: " + x.requestID,
			fmt.Sprintf("HTTP Method: %s, Resource Path: %s", m.HttpMethod, x.path),
		}, tail),
		"latency": x.trace.Elapsed().Milliseconds(),
	})
}

func handleAPIGWTestInvokeAuthorizer(w http.ResponseWriter, r *http.Request) {
	apiID := sim.PathParam(r, "restApiId")
	authorizerID := sim.PathParam(r, "authorizerId")
	a, ok := apigwAuthorizers.Get(apiID + "/" + authorizerID)
	api, found := apigwRestApis.Get(apiID)
	if !ok || !found {
		AWSErrorf(w, "NotFoundException", http.StatusNotFound, "Invalid Authorizer identifier specified")
		return
	}
	var req struct {
		Headers             map[string]string   `json:"headers"`
		MultiValueHeaders   map[string][]string `json:"multiValueHeaders"`
		PathWithQueryString string              `json:"pathWithQueryString"`
		Body                string              `json:"body"`
		StageVariables      map[string]string   `json:"stageVariables"`
		AdditionalContext   map[string]string   `json:"additionalContext"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "BadRequestException", err.Error(), http.StatusBadRequest)
		return
	}
	x, err := apigwTestInvokeExecution(api, req.PathWithQueryString, req.Body, req.Headers, req.MultiValueHeaders, req.StageVariables)
	if err != nil {
		AWSError(w, "BadRequestException", "Invalid pathWithQueryString: "+err.Error(), http.StatusBadRequest)
		return
	}
	x.httpMethod = http.MethodGet
	out := map[string]any{"clientStatus": 0}
	refused := func(err error) {
		refusal := apigwRefusalOf(err)
		out["clientStatus"] = refusal.Status
	}
	_ = x.trace.Stage(gateway.StageAuthorize, func() error {
		switch a.Type {
		case "COGNITO_USER_POOLS":
			x.method.AuthorizerId = a.Id
			if err := apigwAuthorizeCognito(x); err != nil {
				refused(err)
				return err
			}
			out["claims"] = x.authorizer["claims"]
		default:
			if _, ok := apigwAuthorizerIdentity(x, a); !ok {
				x.logf("Unauthorized request: %s", x.requestID)
				refused(apigwUnauthorized())
				return nil
			}
			result, err := apigwInvokeLambdaAuthorizer(r.Context(), x, a)
			if err != nil {
				refused(err)
				return err
			}
			out["principalId"] = result.PrincipalID
			out["policy"] = result.Policy
			authorization := map[string][]string{}
			for k, v := range result.Context {
				authorization[k] = []string{v}
			}
			out["authorization"] = authorization
		}
		return nil
	})
	out["log"] = apigwExecutionLog(x, []string{"Starting authorizer: " + a.Id + " for request: " + x.requestID}, nil)
	out["latency"] = x.trace.Elapsed().Milliseconds()
	sim.WriteJSON(w, http.StatusOK, out)
}
