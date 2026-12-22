package main

import (
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/e6qu/sockerless-cloud/sim/sidecar/vpce"
)

// An interface endpoint's nodes serve TLS as the service does: with the
// service's certificate, which the Amazon authorities sign and every
// workload trusts, and, for Amazon API Gateway, with the certificate of each
// private custom domain name the endpoint has an access association with.

var ec2EndpointServiceCerts = struct {
	sync.Mutex
	byService map[string]vpce.Certificate
}{byService: map[string]vpce.Certificate{}}

// ec2EndpointServiceCertificateNames are the names a service's certificate
// covers: its public names and the endpoint names under vpce.amazonaws.com.
func ec2EndpointServiceCertificateNames(serviceName string) []string {
	if serviceName == "com.amazonaws."+awsRegion()+".execute-api" {
		return []string{"*.execute-api." + awsRegion() + ".amazonaws.com", "*.execute-api." + awsRegion() + ".vpce.amazonaws.com"}
	}
	return nil
}

// ec2EndpointServiceCertificate issues the service's certificate under the
// managed certificate authority once per run.
func ec2EndpointServiceCertificate(serviceName string) (vpce.Certificate, error) {
	ec2EndpointServiceCerts.Lock()
	defer ec2EndpointServiceCerts.Unlock()
	if cert, ok := ec2EndpointServiceCerts.byService[serviceName]; ok {
		return cert, nil
	}
	names := ec2EndpointServiceCertificateNames(serviceName)
	if len(names) == 0 {
		return vpce.Certificate{}, fmt.Errorf("no certificate names for %s", serviceName)
	}
	certPEM, chainPEM, keyPEM, _, err := acmIssueManagedLeaf(strings.TrimPrefix(names[0], "*."), names, "RSA_2048")
	if err != nil {
		return vpce.Certificate{}, err
	}
	cert := vpce.Certificate{Names: names, ChainPEM: certPEM + chainPEM, KeyPEM: keyPEM}
	ec2EndpointServiceCerts.byService[serviceName] = cert
	return cert, nil
}

// ec2EndpointNodeCertificates are the certificates a node of ep serves, the
// service's first. For execute-api each private API's names take the API's
// security policy and each associated private custom domain name its own.
func ec2EndpointNodeCertificates(ep EC2VpcEndpoint) ([]vpce.Certificate, error) {
	service, err := ec2EndpointServiceCertificate(ep.ServiceName)
	if err != nil {
		return nil, err
	}
	if ep.ServiceName != "com.amazonaws."+awsRegion()+".execute-api" {
		return []vpce.Certificate{service}, nil
	}
	service.TLS = apigwPrivateHandshake("")
	certs := []vpce.Certificate{service}
	apis := apigwRestApis.List()
	slices.SortFunc(apis, func(a, b APIGWRestApi) int { return strings.Compare(a.Id, b.Id) })
	for _, api := range apis {
		if !apigwPrivate(api) {
			continue
		}
		named := service
		named.Names = []string{api.Id + ".execute-api." + awsRegion() + ".amazonaws.com"}
		if slices.Contains(api.EndpointConfiguration.VpcEndpointIds, ep.VpcEndpointId) {
			named.Names = append(named.Names, api.Id+"-"+ep.VpcEndpointId+".execute-api."+awsRegion()+".amazonaws.com")
		}
		named.TLS = apigwPrivateHandshake(api.SecurityPolicy)
		certs = append(certs, named)
	}
	for _, d := range apigwPrivateDomainsOf(ep) {
		stored, ok := acmCertificates.Get(acmARNToID(d.CertificateArn))
		if !ok || stored.CertificateBody == "" || stored.PrivateKey == "" {
			continue
		}
		chain := stored.CertificateBody
		if !strings.HasSuffix(chain, "\n") {
			chain += "\n"
		}
		certs = append(certs, vpce.Certificate{
			Names: []string{d.DomainName}, ChainPEM: chain + stored.CertificateChain, KeyPEM: stored.PrivateKey,
			TLS: apigwPrivateHandshake(d.SecurityPolicy),
		})
	}
	return certs, nil
}
