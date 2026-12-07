package main

import (
	"bytes"
	"errors"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/idem"
)

// ec2ClientTokenActions are the actions ec2-api-idempotency.md.gz lists as
// idempotent with a client token, less RunInstances, whose ledger replays a
// reservation rather than an answer.
var ec2ClientTokenActions = []string{
	"AllocateHosts", "AllocateIpamPoolCidr", "AssociateClientVpnTargetNetwork",
	"AssociateIpamResourceDiscovery", "AttachVerifiedAccessTrustProvider", "AuthorizeClientVpnIngress",
	"CopyFpgaImage", "CopyImage", "CreateCapacityReservation", "CreateCapacityReservationFleet",
	"CreateClientVpnEndpoint", "CreateClientVpnRoute", "CreateEgressOnlyInternetGateway", "CreateFleet",
	"CreateFlowLogs", "CreateFpgaImage", "CreateInstanceConnectEndpoint", "CreateIpam", "CreateIpamPool",
	"CreateIpamResourceDiscovery", "CreateIpamScope", "CreateLaunchTemplate", "CreateLaunchTemplateVersion",
	"CreateManagedPrefixList", "CreateNatGateway", "CreateNetworkAcl", "CreateNetworkInsightsAccessScope",
	"CreateNetworkInsightsPath", "CreateNetworkInterface", "CreateReplaceRootVolumeTask",
	"CreateReservedInstancesListing", "CreateRouteTable", "CreateTrafficMirrorFilter",
	"CreateTrafficMirrorFilterRule", "CreateTrafficMirrorSession", "CreateTrafficMirrorTarget",
	"CreateVerifiedAccessEndpoint", "CreateVerifiedAccessGroup", "CreateVerifiedAccessInstance",
	"CreateVerifiedAccessTrustProvider", "CreateVolume", "CreateVpcEndpoint",
	"CreateVpcEndpointConnectionNotification", "CreateVpcEndpointServiceConfiguration",
	"DeleteVerifiedAccessEndpoint", "DeleteVerifiedAccessGroup", "DeleteVerifiedAccessInstance",
	"DeleteVerifiedAccessTrustProvider", "DetachVerifiedAccessTrustProvider", "ExportImage", "ImportImage",
	"ImportSnapshot", "ModifyInstanceCreditSpecification", "ModifyLaunchTemplate", "ModifyReservedInstances",
	"ModifyVerifiedAccessEndpoint", "ModifyVerifiedAccessEndpointPolicy", "ModifyVerifiedAccessGroup",
	"ModifyVerifiedAccessGroupPolicy", "ModifyVerifiedAccessInstance",
	"ModifyVerifiedAccessInstanceLoggingConfiguration", "ModifyVerifiedAccessTrustProvider",
	"ProvisionIpamPoolCidr", "PurchaseHostReservation", "RequestSpotFleet", "RequestSpotInstances",
	"StartNetworkInsightsAccessScopeAnalysis", "StartNetworkInsightsAnalysis",
}

// EC2ClientTokenAnswer is the first answer to a request under a client token.
type EC2ClientTokenAnswer struct {
	ContentType string `json:"contentType"`
	Body        string `json:"body"`
}

var ec2ClientTokens *idem.Ledger[EC2ClientTokenAnswer]

var (
	ec2RequestIDElement = regexp.MustCompile(`<requestId>[^<]*</requestId>`)
	// errEC2NotRecorded marks a request that failed, so its retry runs again.
	errEC2NotRecorded = errors.New("the request failed")
)

// registerEC2ClientTokens puts each listed action on the ledger: a retry with
// the same parameters answers the first answer under its own request ID, and
// one with other parameters answers IdempotentParameterMismatch.
func registerEC2ClientTokens(r *AWSQueryRouter, srv *sim.Server) {
	ec2ClientTokens = idem.New[EC2ClientTokenAnswer](srv.DB(), "ec2_client_tokens", 0)
	for _, action := range ec2ClientTokenActions {
		handler, ok := r.Handler("", action)
		if !ok {
			panic("EC2 client-token action " + action + " has no handler")
		}
		r.Register(action, ec2WithClientToken(action, handler))
	}
}

func ec2WithClientToken(action string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			ec2ErrorXML(w, "InvalidParameterValue", err.Error(), http.StatusBadRequest)
			return
		}
		token := r.FormValue("ClientToken")
		if token == "" || r.FormValue("DryRun") == "true" {
			next(w, r)
			return
		}
		scope, params := ec2ClientTokenScope(action, r)
		answer, replayed, err := ec2ClientTokens.Do(scope, token, params, func() (EC2ClientTokenAnswer, error) {
			capture := &awsCapturingWriter{ResponseWriter: w}
			next(capture, r)
			if capture.status < 200 || capture.status > 299 {
				return EC2ClientTokenAnswer{}, errEC2NotRecorded
			}
			return EC2ClientTokenAnswer{ContentType: w.Header().Get("Content-Type"), Body: capture.body.String()}, nil
		})
		switch {
		case errors.Is(err, idem.ErrMismatch):
			ec2ErrorXML(w, "IdempotentParameterMismatch", "The client token was already used with different parameters.", http.StatusBadRequest)
		case err != nil || !replayed:
		default:
			if answer.ContentType != "" {
				w.Header().Set("Content-Type", answer.ContentType)
			}
			body := ec2RequestIDElement.ReplaceAllLiteralString(answer.Body, "<requestId>"+sim.NewUUID()+"</requestId>")
			_, _ = w.Write([]byte(body))
		}
	}
}

// ec2ClientTokenScope is the action and, for a zonal request, the
// Availability Zone it names, which holds a token apart from the same token
// in another zone; params are the rest of the request.
func ec2ClientTokenScope(action string, r *http.Request) (string, map[string][]string) {
	params := maps.Clone(r.Form)
	delete(params, "ClientToken")
	scope := action
	for _, key := range slices.Sorted(maps.Keys(r.Form)) {
		if strings.HasSuffix(key, "AvailabilityZone") || strings.HasSuffix(key, "AvailabilityZoneId") {
			scope += "\x00" + key + "=" + strings.Join(r.Form[key], ",")
			delete(params, key)
		}
	}
	return scope, params
}

// awsCapturingWriter passes an answer through and keeps its status and body.
type awsCapturingWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (c *awsCapturingWriter) WriteHeader(status int) {
	if c.status == 0 {
		c.status = status
	}
	c.ResponseWriter.WriteHeader(status)
}

func (c *awsCapturingWriter) Write(p []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	c.body.Write(p)
	return c.ResponseWriter.Write(p)
}

func (c *awsCapturingWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }
