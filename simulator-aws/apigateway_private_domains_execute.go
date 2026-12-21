package main

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/gateway"
)

// A private custom domain name answers only through an interface endpoint
// that has a domain name access association with it. A request to it passes
// the endpoint's policy and the domain's own policy for the domain, then the
// endpoint's policy, the mapped private API's resource policy and its
// authorization for the method, each with the domain as
// execute-api:viaDomainArn.

// apigwPrivateDomainFor finds the private custom domain name of hostname
// that ep has an access association with. An endpoint cannot invoke two
// private domain names of one name, so there is at most one.
func apigwPrivateDomainFor(ep EC2VpcEndpoint, hostname string) (APIGWv1DomainName, bool) {
	for _, d := range apigwPrivateDomainsOf(ep) {
		if strings.EqualFold(d.DomainName, hostname) {
			return d, true
		}
	}
	return APIGWv1DomainName{}, false
}

// apigwPrivateDomainsOf are the private custom domain names ep has an access
// association with.
func apigwPrivateDomainsOf(ep EC2VpcEndpoint) []APIGWv1DomainName {
	assocs := apigwAssocsByEndpoint.LookupAll(apigwAccessAssocs, ep.VpcEndpointId, func(a APIGWDomainNameAccessAssociation) []string {
		if a.AccessAssociationSourceType != "VPCE" {
			return nil
		}
		return []string{a.AccessAssociationSource}
	})
	var out []APIGWv1DomainName
	for _, assoc := range assocs {
		_, key, ok := strings.Cut(assoc.DomainNameArn, ":/domainnames/")
		if !ok {
			continue
		}
		if d, ok := apigwV1DomainNames.Get(key); ok && d.DomainNameId != "" {
			out = append(out, d)
		}
	}
	return out
}

var apigwAssocsByEndpoint sim.GenerationIndex[APIGWDomainNameAccessAssociation]

// apigwPrivateDomainKey is the key a private domain name's mappings live
// under.
func apigwPrivateDomainKey(d APIGWv1DomainName) string { return d.DomainName + "+" + d.DomainNameId }

// apigwPrivateDomainExecuteARN is the execute-api resource a policy names a
// private custom domain name by.
func apigwPrivateDomainExecuteARN(d APIGWv1DomainName) string {
	return awsRegionalARN("execute-api", "/domainnames/"+apigwPrivateDomainKey(d))
}

func apigwServePrivateCustomDomain(w http.ResponseWriter, r *http.Request, d APIGWv1DomainName, ep EC2VpcEndpoint, hostname string) {
	target, ok := apigwSelectCustomTarget(d, apigwPrivateDomainKey(d), r)
	if !ok {
		apigwCustomDomainForbidden(w)
		return
	}
	api, ok := apigwRestApis.Get(target.apiID)
	if !ok || !apigwPrivate(api) {
		apigwCustomDomainForbidden(w)
		return
	}
	x := apigwNewExecution(r, api, hostname)
	x.customDomain, x.lowerHeaders = true, target.lowerHeaders
	apigwThroughEndpoint(r, x, ep)
	x.viaDomainArn = apigwPrivateDomainExecuteARN(d)
	if err := apigwPrivateDomainAccess(r, x, d); err != nil {
		var refusal *gateway.Refusal
		if !errors.As(err, &refusal) {
			refusal = &gateway.Refusal{Kind: "ACCESS_DENIED", Status: http.StatusForbidden, Message: err.Error()}
		}
		apigwWriteGatewayResponse(w, x, refusal)
		return
	}
	apigwServeStage(w, r, x, target.stage, target.path)
}

// apigwPrivateDomainAccess evaluates the endpoint's policy and the domain's
// policy for execute-api:Invoke on the domain.
func apigwPrivateDomainAccess(r *http.Request, x *apigwExecution, d APIGWv1DomainName) error {
	resource := x.viaDomainArn
	if err := apigwEndpointPolicyFor(r, x, resource); err != nil {
		return err
	}
	principal := "anonymous"
	denied := fmt.Sprintf("User: %s is not authorized to perform: execute-api:Invoke on resource: %s", principal, resource)
	doc, err := parseIAMPolicy(apigwExpandDomainPolicy(d.Policy))
	if err != nil {
		return apigwAccessDenied(denied)
	}
	decision, _ := iamEvalDecisionForPrincipal([]iamPolicyDoc{doc}, "execute-api:Invoke", resource, principal, apigwConditionContext(r, x, principal))
	switch decision {
	case "allowed":
		return nil
	case "explicitDeny":
		return apigwAccessDenied(denied + " with an explicit deny")
	}
	return apigwAccessDenied(denied)
}

// apigwExpandDomainPolicy writes out the execute-api:/ shorthand a private
// custom domain name's policy names its resources by, the account's
// execute-api resources, among them /domainnames/<name>+<id>.
func apigwExpandDomainPolicy(policy string) string {
	return strings.ReplaceAll(policy, `"execute-api:/`, `"`+awsRegionalARN("execute-api", "/"))
}
