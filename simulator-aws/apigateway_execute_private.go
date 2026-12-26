package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/miekg/dns"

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

// apigwPrivateAliasDNSRecords are the Route 53 alias records API Gateway
// generates for each association of a private API with a served interface
// endpoint, <api-id>-<vpce-id>.execute-api.<region>.amazonaws.com, which
// answer with the endpoint's addresses wherever the query comes from.
func apigwPrivateAliasDNSRecords() []dns.RR {
	var out []dns.RR
	for _, api := range apigwRestApis.List() {
		if !apigwPrivate(api) {
			continue
		}
		for _, vpceID := range api.EndpointConfiguration.VpcEndpointIds {
			ep, ok := ec2VpcEndpoints.Get(vpceID)
			if !ok || !ec2EndpointServed(ep) || !ec2EndpointLive(ep) {
				continue
			}
			out = append(out, ec2EndpointNameRecords(ep, api.Id+"-"+vpceID+".execute-api."+awsRegion()+".amazonaws.com", ec2EndpointInterfaces(ep))...)
		}
	}
	return out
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
	apigwThroughEndpoint(r, x, ep)
	apigwServeStage(w, r, x, "", r.URL.EscapedPath())
}

// apigwThroughEndpoint marks x as a request through ep. One a node of ep
// carried comes from its caller's address in the VPC, which aws:VpcSourceIp
// names.
func apigwThroughEndpoint(r *http.Request, x *apigwExecution, ep EC2VpcEndpoint) {
	x.sourceVpce, x.sourceVpc = ep.VpcEndpointId, ep.VpcId
	if arrived, _, ok := ec2EndpointArrivedThrough(r); ok && arrived.VpcEndpointId == ep.VpcEndpointId {
		x.vpcSourceIP = x.sourceIP
	}
}

// apigwRouteThroughEndpoint routes an execute-api request a node of ep
// carried: whichever name the caller reached the endpoint by, its own DNS
// names with x-apigw-api-id, the API's default name under private DNS or in
// a Host header, or the Route 53 alias of an associated endpoint, it reaches
// a private API through ep. A public API answers nothing through an
// endpoint.
func apigwRouteThroughEndpoint(ep EC2VpcEndpoint, hostname string) (http.Handler, bool) {
	if _, ok := apigwVPCEndpointHost(hostname); ok {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { apigwServeVPCEndpoint(w, r, ep, hostname) }), true
	}
	apiID, ok := apigwExecuteAPIID(hostname)
	if !ok {
		return nil, false
	}
	if api, aliased, ok := apigwPrivateAlias(apiID); ok && aliased.VpcEndpointId == ep.VpcEndpointId {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { apigwServePrivate(w, r, api, ep, hostname) }), true
	}
	if api, ok := apigwRestApis.Get(apiID); ok && apigwPrivate(api) {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { apigwServePrivate(w, r, api, ep, hostname) }), true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		x := apigwNewExecution(r, APIGWRestApi{}, hostname)
		apigwWriteGatewayResponse(w, x, &gateway.Refusal{Kind: "ACCESS_DENIED", Status: http.StatusForbidden, Message: "Forbidden"})
	}), true
}

// apigwConditionContext is the request's IAM condition context, with the
// aws:SourceVpce and aws:SourceVpc keys of a request through an interface
// endpoint. A request from inside the VPC carries aws:VpcSourceIp in place
// of aws:SourceIp, and one a private custom domain name mapped carries the
// domain's execute-api:viaDomainArn.
func apigwConditionContext(r *http.Request, x *apigwExecution, principal string) map[string][]string {
	ctx := iamRequestConditionContext(r, x.caller.accessKeyID, principal, "", "execute-api:Invoke")
	if x.sourceVpce != "" {
		ctx["aws:SourceVpce"] = []string{x.sourceVpce}
		ctx["aws:SourceVpc"] = []string{x.sourceVpc}
	}
	if x.vpcSourceIP != "" {
		delete(ctx, "aws:SourceIp")
		ctx["aws:VpcSourceIp"] = []string{x.vpcSourceIP}
	}
	if x.viaDomainArn != "" {
		ctx["execute-api:viaDomainArn"] = []string{x.viaDomainArn}
	}
	return ctx
}

// apigwEndpointPolicy evaluates the policy of the endpoint a private API's
// request came through, before the method's authorization: a valid Signature
// Version 4 signature makes the caller its IAM identity, an invalid one
// refuses the request, and any other caller is anonymous. An endpoint with no
// policy of its own grants full access.
func apigwEndpointPolicy(r *http.Request, x *apigwExecution) error {
	return apigwEndpointPolicyFor(r, x, x.methodARN())
}

// apigwEndpointPolicyFor evaluates the endpoint's policy for
// execute-api:Invoke on resource: a method, or a private custom domain name.
func apigwEndpointPolicyFor(r *http.Request, x *apigwExecution, resource string) error {
	ep, ok := ec2VpcEndpoints.Get(x.sourceVpce)
	if !ok || strings.TrimSpace(ep.PolicyDocument) == "" {
		return nil
	}
	principal := "anonymous"
	if x.caller.accessKeyID != "" {
		result, sigErr := sigv4Verify(r, x.body)
		if sigErr != nil {
			return &gateway.Refusal{Kind: "INVALID_SIGNATURE", Status: http.StatusForbidden, Message: sigErr.message}
		}
		if result != sigv4NoCredential {
			principal = lambdaURLCallerFor(x.caller.accessKeyID).UserArn
		}
	}
	doc, err := parseIAMPolicy(ep.PolicyDocument)
	if err != nil {
		return apigwAccessDenied(fmt.Sprintf("User: %s is not authorized to perform: execute-api:Invoke on resource: %s", principal, resource))
	}
	decision, _ := iamEvalDecisionForPrincipal([]iamPolicyDoc{doc}, "execute-api:Invoke", resource, principal, apigwConditionContext(r, x, principal))
	switch decision {
	case "allowed":
		return nil
	case "explicitDeny":
		return apigwAccessDenied(fmt.Sprintf("User: %s is not authorized to perform: execute-api:Invoke on resource: %s with an explicit deny in a VPC endpoint policy", principal, resource))
	}
	return apigwAccessDenied(fmt.Sprintf("User: %s is not authorized to perform: execute-api:Invoke on resource: %s", principal, resource))
}
