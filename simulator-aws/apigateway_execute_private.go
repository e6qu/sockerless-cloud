package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim/gateway"
)

// A private REST API answers only through an interface VPC endpoint for
// execute-api: on the endpoint's own DNS names, naming the API in an
// x-apigw-api-id header, or on the Route 53 alias
// <api-id>-<vpce-id>.execute-api.<region>.amazonaws.com of an endpoint the
// API is associated with.

func apigwPrivate(api APIGWRestApi) bool {
	return api.EndpointConfiguration != nil && slices.Contains(api.EndpointConfiguration.Types, "PRIVATE")
}

// apigwVPCEndpointHost returns the available execute-api interface endpoint
// whose Regional or zonal DNS name hostname is.
func apigwVPCEndpointHost(hostname string) (EC2VpcEndpoint, bool) {
	label, ok := strings.CutSuffix(hostname, ".execute-api."+awsRegion()+".vpce.amazonaws.com")
	if !ok || label == "" || strings.Contains(label, ".") {
		return EC2VpcEndpoint{}, false
	}
	ep, ok := ec2EndpointByDNSLabel(label)
	if !ok || ep.ServiceName != "com.amazonaws."+awsRegion()+".execute-api" || ep.State != "Available" {
		return EC2VpcEndpoint{}, false
	}
	return ep, true
}

// apigwPrivateAlias resolves the first label of a Route 53 alias,
// <api-id>-<vpce-id>, to the private API and the associated endpoint it
// names.
func apigwPrivateAlias(label string) (APIGWRestApi, EC2VpcEndpoint, bool) {
	apiID, vpceID, ok := strings.Cut(label, "-")
	if !ok || !strings.HasPrefix(vpceID, "vpce-") {
		return APIGWRestApi{}, EC2VpcEndpoint{}, false
	}
	api, ok := apigwRestApis.Get(apiID)
	if !ok || !apigwPrivate(api) || !slices.Contains(api.EndpointConfiguration.VpcEndpointIds, vpceID) {
		return APIGWRestApi{}, EC2VpcEndpoint{}, false
	}
	ep, ok := ec2VpcEndpoints.Get(vpceID)
	if !ok || ep.State != "Available" {
		return APIGWRestApi{}, EC2VpcEndpoint{}, false
	}
	return api, ep, true
}

// apigwServeVPCEndpoint serves a request to an endpoint's own DNS name, which
// reaches the private API its x-apigw-api-id header names.
func apigwServeVPCEndpoint(w http.ResponseWriter, r *http.Request, ep EC2VpcEndpoint, hostname string) {
	api, ok := apigwRestApis.Get(r.Header.Get("x-apigw-api-id"))
	if !ok || !apigwPrivate(api) {
		x := apigwNewExecution(r, APIGWRestApi{}, hostname)
		apigwWriteGatewayResponse(w, x, &gateway.Refusal{Kind: "ACCESS_DENIED", Status: http.StatusForbidden, Message: "Forbidden"})
		return
	}
	apigwServePrivate(w, r, api, ep, hostname)
}

func apigwServePrivate(w http.ResponseWriter, r *http.Request, api APIGWRestApi, ep EC2VpcEndpoint, hostname string) {
	x := apigwNewExecution(r, api, hostname)
	x.sourceVpce, x.sourceVpc = ep.VpcEndpointId, ep.VpcId
	apigwServeStage(w, r, x, "", r.URL.EscapedPath())
}

// apigwConditionContext is the request's IAM condition context, with the
// aws:SourceVpce and aws:SourceVpc keys of a request through an interface
// endpoint.
func apigwConditionContext(r *http.Request, x *apigwExecution, principal string) map[string][]string {
	ctx := iamRequestConditionContext(r, x.credential, principal, "", "execute-api:Invoke")
	if x.sourceVpce != "" {
		ctx["aws:SourceVpce"] = []string{x.sourceVpce}
		ctx["aws:SourceVpc"] = []string{x.sourceVpc}
	}
	return ctx
}

// apigwEndpointPolicy evaluates the policy of the endpoint a private API's
// request came through, before the method's authorization: a valid Signature
// Version 4 signature makes the caller its IAM identity, an invalid one
// refuses the request, and any other caller is anonymous. An endpoint with no
// policy of its own grants full access.
func apigwEndpointPolicy(r *http.Request, x *apigwExecution) error {
	ep, ok := ec2VpcEndpoints.Get(x.sourceVpce)
	if !ok || strings.TrimSpace(ep.PolicyDocument) == "" {
		return nil
	}
	principal := "anonymous"
	if x.credential != "" {
		result, sigErr := sigv4Verify(r, x.body)
		if sigErr != nil {
			return &gateway.Refusal{Kind: "INVALID_SIGNATURE", Status: http.StatusForbidden, Message: sigErr.message}
		}
		if result != sigv4NoCredential {
			principal = lambdaURLCallerFor(x.credential).UserArn
		}
	}
	doc, err := parseIAMPolicy(ep.PolicyDocument)
	if err != nil {
		return apigwAccessDenied(fmt.Sprintf("User: %s is not authorized to perform: execute-api:Invoke on resource: %s", principal, x.methodARN()))
	}
	decision, _ := iamEvalDecisionForPrincipal([]iamPolicyDoc{doc}, "execute-api:Invoke", x.methodARN(), principal, apigwConditionContext(r, x, principal))
	switch decision {
	case "allowed":
		return nil
	case "explicitDeny":
		return apigwAccessDenied(fmt.Sprintf("User: %s is not authorized to perform: execute-api:Invoke on resource: %s with an explicit deny", principal, x.methodARN()))
	}
	return apigwAccessDenied(fmt.Sprintf("User: %s is not authorized to perform: execute-api:Invoke on resource: %s", principal, x.methodARN()))
}
