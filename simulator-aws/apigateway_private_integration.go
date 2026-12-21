package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
)

// A private integration's request reaches an Elastic Load Balancing listener
// or an AWS Cloud Map instance through a VPC link, never by resolving the
// integration URI's host: "The uri parameter in the private integration points
// to an HTTP/HTTPS endpoint in the VPC, but is used instead to set up the
// integration request's Host header."
type apigwPrivateRoute struct {
	lb       ELBv2LoadBalancer
	listener *ELBv2Listener
	// address is a Cloud Map instance's host:port.
	address string
	// source is the VPC link V2 interface the connection leaves from.
	source string
}

// client is the one a private integration's request travels by. serverName is the name the backend's certificate must carry; insecure
// skips that check where the integration's tlsConfig asks.
func (p apigwPrivateRoute) client(serverName string, insecure bool) (*http.Client, error) {
	roots, err := apigwTrustedRoots()
	if err != nil {
		return nil, err
	}
	tlsConfig := &tls.Config{ServerName: serverName, RootCAs: roots, InsecureSkipVerify: insecure} //nolint:gosec // the integration's tlsConfig asks for it
	var transport http.RoundTripper
	switch {
	case p.listener != nil && !elbv2ListenerIsStream(*p.listener) && !elbv2ListenerIsTLS(*p.listener):
		transport = elbv2InProcessListener{lb: p.lb, listener: *p.listener, source: p.source}
	default:
		address := p.address
		if p.listener != nil {
			address = elbv2ListenerProxyAddress(p.listener.Arn)
		}
		listener, source := p.listener, p.source
		transport = &http.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				if listener != nil && source != "" {
					client, err := apigwLinkClient(source)
					if err != nil {
						return nil, err
					}
					return elbv2ListenerDialFrom(ctx, listener.Arn, client)
				}
				if address == "" {
					return nil, errors.New("the load balancer listener is not accepting connections")
				}
				var d net.Dialer
				return d.DialContext(ctx, network, address)
			},
			TLSClientConfig:   tlsConfig,
			DisableKeepAlives: true,
		}
	}
	return &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// apigwLinkClient is the address and ephemeral port a connection leaves a
// VPC link's network interface from.
func apigwLinkClient(source string) (netip.AddrPort, error) {
	addr, err := netip.ParseAddr(source)
	if err != nil {
		return netip.AddrPort{}, fmt.Errorf("VPC link interface address %q: %w", source, err)
	}
	return netip.AddrPortFrom(addr, uint16(32768+rand.IntN(28232))), nil
}

// elbv2InProcessListener serves a request on an HTTP listener the way the
// simulator's front end serves a client's: the load balancer sees the VPC
// link's interface as the client.
type elbv2InProcessListener struct {
	lb       ELBv2LoadBalancer
	listener ELBv2Listener
	source   string
}

func (t elbv2InProcessListener) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme == "https" {
		return nil, fmt.Errorf("listener %s speaks %s, not TLS", t.listener.Arn, t.listener.Protocol)
	}
	in := req.Clone(req.Context())
	client, err := apigwLinkClient(t.source)
	if err != nil {
		return nil, err
	}
	in.RemoteAddr = client.String()
	in.RequestURI = req.URL.RequestURI()
	if in.Body == nil {
		in.Body = http.NoBody
	}
	answer := &sim.CallResponse{}
	elbv2ServeLoadBalancerListener(answer, in, t.lb, t.listener)
	if answer.StatusCode == 0 {
		answer.StatusCode = http.StatusOK
	}
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", answer.StatusCode, http.StatusText(answer.StatusCode)),
		StatusCode:    answer.StatusCode,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        answer.Header(),
		Body:          io.NopCloser(&answer.Body),
		ContentLength: int64(answer.Body.Len()),
		Request:       req,
	}, nil
}

// apigwListenerFor picks the load balancer listener a private integration
// connects to: the listener the ARN names, or the load balancer's listener
// on the integration URI's port.
func apigwListenerFor(arn string, port int) (ELBv2LoadBalancer, *ELBv2Listener, error) {
	if listener, ok := elbv2Listeners.Get(arn); ok {
		lb, ok := elbv2LoadBalancers.Get(listener.LoadBalancerArn)
		if !ok {
			return ELBv2LoadBalancer{}, nil, fmt.Errorf("load balancer %s does not exist", listener.LoadBalancerArn)
		}
		return lb, &listener, nil
	}
	lb, ok := elbv2LoadBalancers.Get(arn)
	if !ok {
		return ELBv2LoadBalancer{}, nil, fmt.Errorf("load balancer or listener %s does not exist", arn)
	}
	listener, ok := apigwListenersByPort.Lookup(elbv2Listeners, apigwListenerPortKey(arn, port), func(l ELBv2Listener) []string {
		return []string{apigwListenerPortKey(l.LoadBalancerArn, l.Port)}
	})
	if !ok {
		return ELBv2LoadBalancer{}, nil, fmt.Errorf("load balancer %s has no listener on port %d", arn, port)
	}
	return lb, &listener, nil
}

// apigwListenersByPort indexes the load balancer listeners by load balancer
// and port, which every private integration request looks up.
var apigwListenersByPort sim.GenerationIndex[ELBv2Listener]

func apigwListenerPortKey(lbArn string, port int) string {
	return lbArn + " " + strconv.Itoa(port)
}

// apigwURIPort is the port a URI names, else its scheme's.
func apigwURIPort(u *url.URL) int {
	if port, err := strconv.Atoi(u.Port()); err == nil {
		return port
	}
	if u.Scheme == "https" {
		return 443
	}
	return 80
}

// apigwAvailableVpcLinkV2 is the VPC link V2 an integration names, when it
// is ready to route traffic.
func apigwAvailableVpcLinkV2(id string) (APIGWv2VpcLink, error) {
	link, ok := apigwv2VpcLinks.Get(id)
	if !ok {
		return APIGWv2VpcLink{}, fmt.Errorf("VPC link %s does not exist", id)
	}
	if link.VpcLinkStatus != "AVAILABLE" {
		return APIGWv2VpcLink{}, fmt.Errorf("VPC link %s is %s", id, link.VpcLinkStatus)
	}
	return link, nil
}

// apigwServiceLinkedActor acts as API Gateway's service-linked role,
// AWSServiceRoleForAPIGateway, whose APIGatewayServiceRolePolicy grants the
// AWS Cloud Map and Amazon EC2 actions a VPC link takes.
func apigwServiceLinkedActor(source string) awsActor {
	return awsActor{Service: "apigateway.amazonaws.com", Source: source, Role: apigwServiceLinkedRole()}
}

func apigwServiceLinkedRole() string {
	return iamEnsureServiceLinkedRole(awsAccountID(), "apigateway.amazonaws.com", "")
}

// apigwCloudMapInstance asks AWS Cloud Map for the service's healthy
// instances, as API Gateway does with DiscoverInstances, and picks one: "The
// registered resources' attributes must include IP addresses and ports. API
// Gateway distributes requests across healthy resources that are returned
// from DiscoverInstances." The service ARN's query string becomes the call's
// query parameters.
func apigwCloudMapInstance(ctx context.Context, source, serviceARN string) (string, error) {
	actor := apigwServiceLinkedActor(source)
	resource, query, _ := strings.Cut(serviceARN, "?")
	_, serviceID, ok := strings.Cut(resource, ":service/")
	if !ok || serviceID == "" {
		return "", fmt.Errorf("%s is not an AWS Cloud Map service ARN", serviceARN)
	}
	var service struct {
		Service struct {
			Name        string
			NamespaceId string
		}
	}
	if err := apigwCloudMapCall(ctx, actor, "GetService", map[string]any{"Id": serviceID}, &service); err != nil {
		return "", err
	}
	var namespace struct{ Namespace struct{ Name string } }
	if err := apigwCloudMapCall(ctx, actor, "GetNamespace", map[string]any{"Id": service.Service.NamespaceId}, &namespace); err != nil {
		return "", err
	}
	input := map[string]any{
		"NamespaceName": namespace.Namespace.Name,
		"ServiceName":   service.Service.Name,
		"HealthStatus":  "HEALTHY",
	}
	if query != "" {
		values, err := url.ParseQuery(query)
		if err != nil {
			return "", fmt.Errorf("service ARN query %q: %w", query, err)
		}
		params := map[string]string{}
		for name := range values {
			params[name] = values.Get(name)
		}
		input["QueryParameters"] = params
	}
	var discovered struct {
		Instances []struct{ Attributes map[string]string }
	}
	if err := apigwCloudMapCall(ctx, actor, "DiscoverInstances", input, &discovered); err != nil {
		return "", err
	}
	var addresses []string
	for _, inst := range discovered.Instances {
		ip, port := inst.Attributes["AWS_INSTANCE_IPV4"], inst.Attributes["AWS_INSTANCE_PORT"]
		if ip != "" && port != "" {
			addresses = append(addresses, net.JoinHostPort(ip, port))
		}
	}
	if len(addresses) == 0 {
		return "", fmt.Errorf("AWS Cloud Map service %s has no healthy instance with an IP address and port", serviceID)
	}
	return addresses[rand.IntN(len(addresses))], nil
}

func apigwCloudMapCall(ctx context.Context, actor awsActor, action string, input, output any) error {
	status, _, body, err := awsCallJSON(ctx, actor, "servicediscovery", "Route53AutoNaming_v20170314."+action, "application/x-amz-json-1.1", input)
	if err != nil || status >= 400 {
		return fmt.Errorf("AWS Cloud Map %s failed: %s", action, apigwCallFailure(status, body, err))
	}
	return json.Unmarshal(body, output)
}

// apigwPrivateClient carries a REST or WebSocket API's private integration
// through its VPC link: a VPC link V2 to the load balancer the integration's
// integrationTarget names, or a VPC link V1 to its Network Load Balancer. The
// listener on the integration URI's port takes the request, and the URI's host
// is the name the backend's certificate must carry.
func apigwPrivateClient(endpoint, connectionID, integrationTarget string, stageVars map[string]string, insecure bool) (*http.Client, error) {
	target, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}
	id := apigwExpandStageVariables(connectionID, stageVars)
	arn := apigwExpandStageVariables(integrationTarget, stageVars)
	route := apigwPrivateRoute{}
	if _, ok := apigwv2VpcLinks.Get(id); ok {
		link, err := apigwAvailableVpcLinkV2(id)
		if err != nil {
			return nil, err
		}
		if arn == "" {
			return nil, fmt.Errorf("a private integration through VPC link V2 %s names no integrationTarget", id)
		}
		route.source, _ = apigwv2VpcLinkSource(link)
	} else {
		link, ok := apigwV1VpcLinks.Get(id)
		if !ok {
			return nil, fmt.Errorf("VPC link %s does not exist", id)
		}
		if link.Status != "AVAILABLE" || len(link.TargetArns) == 0 {
			return nil, fmt.Errorf("VPC link %s is %s", id, link.Status)
		}
		arn = link.TargetArns[0]
	}
	route.lb, route.listener, err = apigwListenerFor(arn, apigwURIPort(target))
	if err != nil {
		return nil, err
	}
	return route.client(target.Hostname(), insecure)
}
