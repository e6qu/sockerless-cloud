package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
)

// Distribution tenants, connection groups, trust stores, resource policies,
// web ACL associations, alias conflicts and the ListDistributionsBy*
// projections. Each named resource carries an Id, an ARN and an ETag.

type CFDomainResult struct {
	Domain string `xml:"Domain"`
	Status string `xml:"Status,omitempty"`
}

type CFDistributionTenant struct {
	XMLName           xml.Name          `xml:"DistributionTenant"`
	Xmlns             string            `xml:"xmlns,attr,omitempty"`
	Id                string            `xml:"Id"`
	DistributionId    string            `xml:"DistributionId"`
	Name              string            `xml:"Name"`
	Arn               string            `xml:"Arn"`
	Domains           []CFDomainResult  `xml:"Domains>member,omitempty"`
	Customizations    *CFCustomizations `xml:"Customizations,omitempty"`
	ConnectionGroupId string            `xml:"ConnectionGroupId,omitempty"`
	CreatedTime       string            `xml:"CreatedTime"`
	LastModifiedTime  string            `xml:"LastModifiedTime"`
	Enabled           bool              `xml:"Enabled"`
	Status            string            `xml:"Status,omitempty"`
}

type CFCustomizations struct {
	WebAcl          *CFWebAclCustomization         `xml:"WebAcl,omitempty"`
	Certificate     *CFTenantCertificate           `xml:"Certificate,omitempty"`
	GeoRestrictions *CFGeoRestrictionCustomization `xml:"GeoRestrictions,omitempty"`
}

type CFWebAclCustomization struct {
	Action string `xml:"Action"`
	Arn    string `xml:"Arn,omitempty"`
}

type CFTenantCertificate struct {
	Arn string `xml:"Arn"`
}

type CFGeoRestrictionCustomization struct {
	RestrictionType string   `xml:"RestrictionType"`
	Locations       []string `xml:"Locations>Location,omitempty"`
}

type CFDistributionTenantCreateRequest struct {
	XMLName           xml.Name          `xml:"CreateDistributionTenantRequest"`
	DistributionId    string            `xml:"DistributionId"`
	Name              string            `xml:"Name"`
	Domains           []CFDomainInput   `xml:"Domains>member,omitempty"`
	Customizations    *CFCustomizations `xml:"Customizations,omitempty"`
	ConnectionGroupId string            `xml:"ConnectionGroupId,omitempty"`
	Enabled           *bool             `xml:"Enabled,omitempty"`
}

type CFDomainInput struct {
	Domain string `xml:"Domain"`
}

type CFDistributionTenantUpdateRequest struct {
	XMLName           xml.Name          `xml:"UpdateDistributionTenantRequest"`
	DistributionId    string            `xml:"DistributionId,omitempty"`
	Domains           []CFDomainInput   `xml:"Domains>member,omitempty"`
	Customizations    *CFCustomizations `xml:"Customizations,omitempty"`
	ConnectionGroupId string            `xml:"ConnectionGroupId,omitempty"`
	Enabled           *bool             `xml:"Enabled,omitempty"`
}

type CFDistributionTenantSummary struct {
	Id                string            `xml:"Id"`
	DistributionId    string            `xml:"DistributionId"`
	Name              string            `xml:"Name"`
	Arn               string            `xml:"Arn"`
	Domains           []CFDomainResult  `xml:"Domains>member,omitempty"`
	ConnectionGroupId string            `xml:"ConnectionGroupId,omitempty"`
	Customizations    *CFCustomizations `xml:"Customizations,omitempty"`
	CreatedTime       string            `xml:"CreatedTime"`
	LastModifiedTime  string            `xml:"LastModifiedTime"`
	ETag              string            `xml:"ETag,omitempty"`
	Enabled           bool              `xml:"Enabled"`
	Status            string            `xml:"Status,omitempty"`
}

// DistributionTenantList is a flat list of <DistributionTenantSummary>.
type CFListDistributionTenantsResult struct {
	XMLName                xml.Name                      `xml:"ListDistributionTenantsResult"`
	Xmlns                  string                        `xml:"xmlns,attr,omitempty"`
	NextMarker             string                        `xml:"NextMarker,omitempty"`
	DistributionTenantList []CFDistributionTenantSummary `xml:"DistributionTenantList>DistributionTenantSummary,omitempty"`
}

// Same body as ListDistributionTenants under a distinct root element.
type CFListDistributionTenantsByCustomizationResult struct {
	XMLName                xml.Name                      `xml:"ListDistributionTenantsByCustomizationResult"`
	Xmlns                  string                        `xml:"xmlns,attr,omitempty"`
	NextMarker             string                        `xml:"NextMarker,omitempty"`
	DistributionTenantList []CFDistributionTenantSummary `xml:"DistributionTenantList>DistributionTenantSummary,omitempty"`
}

type cfStoredTenant struct {
	Tenant CFDistributionTenant
	ETag   string
	Tags   []CFTag
}

type CFConnectionGroup struct {
	XMLName          xml.Name `xml:"ConnectionGroup"`
	Xmlns            string   `xml:"xmlns,attr,omitempty"`
	Id               string   `xml:"Id"`
	Name             string   `xml:"Name"`
	Arn              string   `xml:"Arn"`
	CreatedTime      string   `xml:"CreatedTime"`
	LastModifiedTime string   `xml:"LastModifiedTime"`
	Ipv6Enabled      bool     `xml:"Ipv6Enabled"`
	RoutingEndpoint  string   `xml:"RoutingEndpoint"`
	AnycastIpListId  string   `xml:"AnycastIpListId,omitempty"`
	Status           string   `xml:"Status,omitempty"`
	Enabled          bool     `xml:"Enabled"`
	IsDefault        bool     `xml:"IsDefault"`
}

type CFConnectionGroupCreateRequest struct {
	XMLName         xml.Name `xml:"CreateConnectionGroupRequest"`
	Name            string   `xml:"Name"`
	Ipv6Enabled     *bool    `xml:"Ipv6Enabled,omitempty"`
	AnycastIpListId string   `xml:"AnycastIpListId,omitempty"`
	Enabled         *bool    `xml:"Enabled,omitempty"`
}

type CFConnectionGroupUpdateRequest struct {
	XMLName         xml.Name `xml:"UpdateConnectionGroupRequest"`
	Ipv6Enabled     *bool    `xml:"Ipv6Enabled,omitempty"`
	AnycastIpListId string   `xml:"AnycastIpListId,omitempty"`
	Enabled         *bool    `xml:"Enabled,omitempty"`
}

type CFConnectionGroupSummary struct {
	Id               string `xml:"Id"`
	Name             string `xml:"Name"`
	Arn              string `xml:"Arn"`
	RoutingEndpoint  string `xml:"RoutingEndpoint"`
	CreatedTime      string `xml:"CreatedTime"`
	LastModifiedTime string `xml:"LastModifiedTime"`
	ETag             string `xml:"ETag,omitempty"`
	AnycastIpListId  string `xml:"AnycastIpListId,omitempty"`
	Enabled          bool   `xml:"Enabled"`
	Status           string `xml:"Status,omitempty"`
	IsDefault        bool   `xml:"IsDefault"`
}

type CFListConnectionGroupsResult struct {
	XMLName          xml.Name                   `xml:"ListConnectionGroupsResult"`
	Xmlns            string                     `xml:"xmlns,attr,omitempty"`
	NextMarker       string                     `xml:"NextMarker,omitempty"`
	ConnectionGroups []CFConnectionGroupSummary `xml:"ConnectionGroups>ConnectionGroupSummary,omitempty"`
}

type cfStoredConnectionGroup struct {
	Group CFConnectionGroup
	ETag  string
	Tags  []CFTag
}

type CFTrustStore struct {
	XMLName                          xml.Name `xml:"TrustStore"`
	Xmlns                            string   `xml:"xmlns,attr,omitempty"`
	Id                               string   `xml:"Id"`
	Arn                              string   `xml:"Arn"`
	Name                             string   `xml:"Name"`
	Status                           string   `xml:"Status,omitempty"`
	NumberOfCaCertificates           int      `xml:"NumberOfCaCertificates"`
	LastModifiedTime                 string   `xml:"LastModifiedTime"`
	Reason                           string   `xml:"Reason,omitempty"`
	UseClientCertificateOCSPEndpoint bool     `xml:"UseClientCertificateOCSPEndpoint"`
}

// The S3-location member is the only variant CloudFront accepts.
type CFCaCertificatesBundleSource struct {
	S3Location *CFTrustStoreS3Source `xml:"CaCertificatesBundleS3Location,omitempty"`
}

type CFTrustStoreS3Source struct {
	Bucket  string `xml:"Bucket"`
	Key     string `xml:"Key"`
	Region  string `xml:"Region,omitempty"`
	Version string `xml:"Version,omitempty"`
}

type CFTrustStoreCreateRequest struct {
	XMLName                          xml.Name                      `xml:"CreateTrustStoreRequest"`
	Name                             string                        `xml:"Name"`
	CaCertificatesBundleSource       *CFCaCertificatesBundleSource `xml:"CaCertificatesBundleSource,omitempty"`
	UseClientCertificateOCSPEndpoint *bool                         `xml:"UseClientCertificateOCSPEndpoint,omitempty"`
}

// The UpdateTrustStore root is the CaCertificatesBundleSource payload
// (httpPayload); UseClientCertificateOCSPEndpoint rides a header.
type CFTrustStoreUpdateRequest struct {
	XMLName    xml.Name              `xml:"CaCertificatesBundleSource"`
	S3Location *CFTrustStoreS3Source `xml:"CaCertificatesBundleS3Location,omitempty"`
}

type CFTrustStoreSummary struct {
	Id                     string `xml:"Id"`
	Arn                    string `xml:"Arn"`
	Name                   string `xml:"Name"`
	Status                 string `xml:"Status,omitempty"`
	NumberOfCaCertificates int    `xml:"NumberOfCaCertificates"`
	LastModifiedTime       string `xml:"LastModifiedTime"`
	Reason                 string `xml:"Reason,omitempty"`
	ETag                   string `xml:"ETag,omitempty"`
}

type CFListTrustStoresResult struct {
	XMLName        xml.Name              `xml:"ListTrustStoresResult"`
	Xmlns          string                `xml:"xmlns,attr,omitempty"`
	NextMarker     string                `xml:"NextMarker,omitempty"`
	TrustStoreList []CFTrustStoreSummary `xml:"TrustStoreList>TrustStoreSummary,omitempty"`
}

type cfStoredTrustStore struct {
	Store CFTrustStore
	ETag  string
	Tags  []CFTag
}

// The SDK wraps the inputs under the operation-named request root.
type CFGetResourcePolicyRequest struct {
	XMLName     xml.Name `xml:"GetResourcePolicyRequest"`
	ResourceArn string   `xml:"ResourceArn"`
}

type CFPutResourcePolicyRequest struct {
	XMLName        xml.Name `xml:"PutResourcePolicyRequest"`
	ResourceArn    string   `xml:"ResourceArn"`
	PolicyDocument string   `xml:"PolicyDocument"`
}

type CFDeleteResourcePolicyRequest struct {
	XMLName     xml.Name `xml:"DeleteResourcePolicyRequest"`
	ResourceArn string   `xml:"ResourceArn"`
}

type CFGetResourcePolicyResult struct {
	XMLName        xml.Name `xml:"GetResourcePolicyResult"`
	Xmlns          string   `xml:"xmlns,attr,omitempty"`
	ResourceArn    string   `xml:"ResourceArn"`
	PolicyDocument string   `xml:"PolicyDocument"`
}

type CFPutResourcePolicyResult struct {
	XMLName     xml.Name `xml:"PutResourcePolicyResult"`
	Xmlns       string   `xml:"xmlns,attr,omitempty"`
	ResourceArn string   `xml:"ResourceArn"`
}

type cfStoredResourcePolicy struct {
	ResourceArn    string
	PolicyDocument string
}

type CFAssociateDistributionWebACLResult struct {
	XMLName   xml.Name `xml:"AssociateDistributionWebACLResult"`
	Xmlns     string   `xml:"xmlns,attr,omitempty"`
	Id        string   `xml:"Id"`
	WebACLArn string   `xml:"WebACLArn"`
}

type CFDisassociateDistributionWebACLResult struct {
	XMLName xml.Name `xml:"DisassociateDistributionWebACLResult"`
	Xmlns   string   `xml:"xmlns,attr,omitempty"`
	Id      string   `xml:"Id"`
}

type CFAssociateDistributionTenantWebACLResult struct {
	XMLName   xml.Name `xml:"AssociateDistributionTenantWebACLResult"`
	Xmlns     string   `xml:"xmlns,attr,omitempty"`
	Id        string   `xml:"Id"`
	WebACLArn string   `xml:"WebACLArn"`
}

type CFDisassociateDistributionTenantWebACLResult struct {
	XMLName xml.Name `xml:"DisassociateDistributionTenantWebACLResult"`
	Xmlns   string   `xml:"xmlns,attr,omitempty"`
	Id      string   `xml:"Id"`
}

type CFAssociateWebACLBody struct {
	WebACLArn string `xml:"WebACLArn"`
}

type CFConflictingAlias struct {
	Alias          string `xml:"Alias,omitempty"`
	DistributionId string `xml:"DistributionId,omitempty"`
	AccountId      string `xml:"AccountId,omitempty"`
}

type CFConflictingAliasesList struct {
	XMLName    xml.Name             `xml:"ConflictingAliasesList"`
	Xmlns      string               `xml:"xmlns,attr,omitempty"`
	NextMarker string               `xml:"NextMarker,omitempty"`
	MaxItems   int                  `xml:"MaxItems"`
	Quantity   int                  `xml:"Quantity"`
	Items      []CFConflictingAlias `xml:"Items>ConflictingAlias,omitempty"`
}

type CFDomainConflict struct {
	Domain       string `xml:"Domain,omitempty"`
	ResourceType string `xml:"ResourceType,omitempty"`
	ResourceId   string `xml:"ResourceId,omitempty"`
	AccountId    string `xml:"AccountId,omitempty"`
}

type CFListDomainConflictsResult struct {
	XMLName         xml.Name           `xml:"ListDomainConflictsResult"`
	Xmlns           string             `xml:"xmlns,attr,omitempty"`
	DomainConflicts []CFDomainConflict `xml:"DomainConflicts>DomainConflicts,omitempty"`
	NextMarker      string             `xml:"NextMarker,omitempty"`
}

type CFUpdateDomainAssociationResult struct {
	XMLName    xml.Name `xml:"UpdateDomainAssociationResult"`
	Xmlns      string   `xml:"xmlns,attr,omitempty"`
	Domain     string   `xml:"Domain,omitempty"`
	ResourceId string   `xml:"ResourceId,omitempty"`
}

type CFDistributionResourceId struct {
	DistributionId       string `xml:"DistributionId,omitempty"`
	DistributionTenantId string `xml:"DistributionTenantId,omitempty"`
}

type CFUpdateDomainAssociationRequest struct {
	XMLName        xml.Name                 `xml:"UpdateDomainAssociationRequest"`
	Domain         string                   `xml:"Domain"`
	TargetResource CFDistributionResourceId `xml:"TargetResource"`
}

type CFDnsConfiguration struct {
	Domain string `xml:"Domain,omitempty"`
	Status string `xml:"Status,omitempty"`
	Reason string `xml:"Reason,omitempty"`
}

type CFVerifyDnsConfigurationRequest struct {
	XMLName    xml.Name `xml:"VerifyDnsConfigurationRequest"`
	Domain     string   `xml:"Domain,omitempty"`
	Identifier string   `xml:"Identifier"`
}

type CFVerifyDnsConfigurationResult struct {
	XMLName              xml.Name             `xml:"VerifyDnsConfigurationResult"`
	Xmlns                string               `xml:"xmlns,attr,omitempty"`
	DnsConfigurationList []CFDnsConfiguration `xml:"DnsConfigurationList>DnsConfiguration,omitempty"`
}

// A flat list of <DistributionId>.
type CFDistributionIdList struct {
	XMLName     xml.Name `xml:"DistributionIdList"`
	Xmlns       string   `xml:"xmlns,attr,omitempty"`
	Marker      string   `xml:"Marker"`
	NextMarker  string   `xml:"NextMarker,omitempty"`
	MaxItems    int      `xml:"MaxItems"`
	IsTruncated bool     `xml:"IsTruncated"`
	Quantity    int      `xml:"Quantity"`
	Items       []string `xml:"Items>DistributionId,omitempty"`
}

type CFDistributionIdOwner struct {
	DistributionId string `xml:"DistributionId"`
	OwnerAccountId string `xml:"OwnerAccountId"`
}

type CFDistributionIdOwnerList struct {
	XMLName     xml.Name                `xml:"DistributionIdOwnerList"`
	Xmlns       string                  `xml:"xmlns,attr,omitempty"`
	Marker      string                  `xml:"Marker"`
	NextMarker  string                  `xml:"NextMarker,omitempty"`
	MaxItems    int                     `xml:"MaxItems"`
	IsTruncated bool                    `xml:"IsTruncated"`
	Quantity    int                     `xml:"Quantity"`
	Items       []CFDistributionIdOwner `xml:"Items>DistributionIdOwner,omitempty"`
}

type CFManagedCertificateDetails struct {
	XMLName             xml.Name `xml:"ManagedCertificateDetails"`
	Xmlns               string   `xml:"xmlns,attr,omitempty"`
	CertificateArn      string   `xml:"CertificateArn,omitempty"`
	CertificateStatus   string   `xml:"CertificateStatus,omitempty"`
	ValidationTokenHost string   `xml:"ValidationTokenHost,omitempty"`
}

var (
	cfTenants          sim.Store[cfStoredTenant]
	cfConnectionGroups sim.Store[cfStoredConnectionGroup]
	cfTrustStores      sim.Store[cfStoredTrustStore]
	cfResourcePolicies sim.Store[cfStoredResourcePolicy]
)

func cfTenantARN(id string) string {
	return awsGlobalARN("cloudfront", fmt.Sprintf("distribution-tenant/%s", id))
}

func cfConnectionGroupARN(id string) string {
	return awsGlobalARN("cloudfront", fmt.Sprintf("connection-group/%s", id))
}

func cfTrustStoreARN(id string) string {
	return awsGlobalARN("cloudfront", fmt.Sprintf("trust-store/%s", id))
}

// The simulator models no domain verification, so a domain starts "active".
func cfDomainResultsFrom(in []CFDomainInput) []CFDomainResult {
	out := make([]CFDomainResult, 0, len(in))
	for _, d := range in {
		out = append(out, CFDomainResult{Domain: d.Domain, Status: "active"})
	}
	return out
}

func registerCloudFrontExtras3(srv *sim.Server) {
	cfTenants = sim.MakeStore[cfStoredTenant](srv.DB(), "cloudfront_distribution_tenants")
	cfConnectionGroups = sim.MakeStore[cfStoredConnectionGroup](srv.DB(), "cloudfront_connection_groups")
	cfTrustStores = sim.MakeStore[cfStoredTrustStore](srv.DB(), "cloudfront_trust_stores")
	cfResourcePolicies = sim.MakeStore[cfStoredResourcePolicy](srv.DB(), "cloudfront_resource_policies")

	mux := srv
	v := cfAPIVersion

	distRes := cloudTrailRESTResource("AWS::CloudFront::Distribution", "id", "Resource")
	tenantRes := cloudTrailRESTResource("AWS::CloudFront::DistributionTenant", "Id")
	cgRes := cloudTrailRESTResource("AWS::CloudFront::ConnectionGroup", "Id")
	tsRes := cloudTrailRESTResource("AWS::CloudFront::TrustStore", "Id")
	anycastRes := cloudTrailRESTResource("AWS::CloudFront::AnycastIpList", "Id")

	// CreateDistribution and GetDistribution live in cloudfront.go.
	mux.HandleFunc("POST /"+v+"/distribution/{PrimaryDistributionId}/copy", cloudTrailRecordedREST("CopyDistribution", "cloudfront.amazonaws.com", distRes, handleCFCopyDistribution))
	mux.HandleFunc("PUT /"+v+"/distribution/{id}/promote-staging-config", cloudTrailRecordedREST("UpdateDistributionWithStagingConfig", "cloudfront.amazonaws.com", distRes, handleCFPromoteStagingConfig))

	mux.HandleFunc("POST /"+v+"/distribution-tenant", cloudTrailRecordedREST("CreateDistributionTenant", "cloudfront.amazonaws.com", nil, handleCFCreateTenant))
	mux.HandleFunc("GET /"+v+"/distribution-tenant", cloudTrailRecordedREST("GetDistributionTenantByDomain", "cloudfront.amazonaws.com", nil, handleCFGetTenantByDomain))
	mux.HandleFunc("GET /"+v+"/distribution-tenant/{Identifier}", cloudTrailRecordedREST("GetDistributionTenant", "cloudfront.amazonaws.com", tenantRes, handleCFGetTenant))
	mux.HandleFunc("PUT /"+v+"/distribution-tenant/{Id}", cloudTrailRecordedREST("UpdateDistributionTenant", "cloudfront.amazonaws.com", tenantRes, handleCFUpdateTenant))
	mux.HandleFunc("DELETE /"+v+"/distribution-tenant/{Id}", cloudTrailRecordedREST("DeleteDistributionTenant", "cloudfront.amazonaws.com", tenantRes, handleCFDeleteTenant))
	mux.HandleFunc("POST /"+v+"/distribution-tenants", cloudTrailRecordedREST("ListDistributionTenants", "cloudfront.amazonaws.com", nil, handleCFListTenants))
	mux.HandleFunc("POST /"+v+"/distribution-tenants-by-customization", cloudTrailRecordedREST("ListDistributionTenantsByCustomization", "cloudfront.amazonaws.com", nil, handleCFListTenantsByCustomization))
	mux.HandleFunc("PUT /"+v+"/distribution-tenant/{Id}/associate-web-acl", cloudTrailRecordedREST("AssociateDistributionTenantWebACL", "cloudfront.amazonaws.com", tenantRes, handleCFAssociateTenantWebACL))
	mux.HandleFunc("PUT /"+v+"/distribution-tenant/{Id}/disassociate-web-acl", cloudTrailRecordedREST("DisassociateDistributionTenantWebACL", "cloudfront.amazonaws.com", tenantRes, handleCFDisassociateTenantWebACL))
	mux.HandleFunc("POST /"+v+"/distribution-tenant/{Id}/invalidation", cloudTrailRecordedREST("CreateInvalidationForDistributionTenant", "cloudfront.amazonaws.com", tenantRes, handleCFCreateTenantInvalidation))
	mux.HandleFunc("GET /"+v+"/distribution-tenant/{DistributionTenantId}/invalidation/{Id}", cloudTrailRecordedREST("GetInvalidationForDistributionTenant", "cloudfront.amazonaws.com", tenantRes, handleCFGetTenantInvalidation))
	mux.HandleFunc("GET /"+v+"/distribution-tenant/{Id}/invalidation", cloudTrailRecordedREST("ListInvalidationsForDistributionTenant", "cloudfront.amazonaws.com", tenantRes, handleCFListTenantInvalidations))

	mux.HandleFunc("POST /"+v+"/connection-group", cloudTrailRecordedREST("CreateConnectionGroup", "cloudfront.amazonaws.com", nil, handleCFCreateConnectionGroup))
	mux.HandleFunc("GET /"+v+"/connection-group", cloudTrailRecordedREST("GetConnectionGroupByRoutingEndpoint", "cloudfront.amazonaws.com", nil, handleCFGetConnectionGroupByRoutingEndpoint))
	mux.HandleFunc("GET /"+v+"/connection-group/{Identifier}", cloudTrailRecordedREST("GetConnectionGroup", "cloudfront.amazonaws.com", cgRes, handleCFGetConnectionGroup))
	mux.HandleFunc("PUT /"+v+"/connection-group/{Id}", cloudTrailRecordedREST("UpdateConnectionGroup", "cloudfront.amazonaws.com", cgRes, handleCFUpdateConnectionGroup))
	mux.HandleFunc("DELETE /"+v+"/connection-group/{Id}", cloudTrailRecordedREST("DeleteConnectionGroup", "cloudfront.amazonaws.com", cgRes, handleCFDeleteConnectionGroup))
	mux.HandleFunc("POST /"+v+"/connection-groups", cloudTrailRecordedREST("ListConnectionGroups", "cloudfront.amazonaws.com", nil, handleCFListConnectionGroups))

	mux.HandleFunc("POST /"+v+"/trust-store", cloudTrailRecordedREST("CreateTrustStore", "cloudfront.amazonaws.com", nil, handleCFCreateTrustStore))
	mux.HandleFunc("GET /"+v+"/trust-store/{Identifier}", cloudTrailRecordedREST("GetTrustStore", "cloudfront.amazonaws.com", tsRes, handleCFGetTrustStore))
	mux.HandleFunc("PUT /"+v+"/trust-store/{Id}", cloudTrailRecordedREST("UpdateTrustStore", "cloudfront.amazonaws.com", tsRes, handleCFUpdateTrustStore))
	mux.HandleFunc("DELETE /"+v+"/trust-store/{Id}", cloudTrailRecordedREST("DeleteTrustStore", "cloudfront.amazonaws.com", tsRes, handleCFDeleteTrustStore))
	mux.HandleFunc("POST /"+v+"/trust-stores", cloudTrailRecordedREST("ListTrustStores", "cloudfront.amazonaws.com", nil, handleCFListTrustStores))
	mux.HandleFunc("GET /"+v+"/distributionsByTrustStore", cloudTrailRecordedREST("ListDistributionsByTrustStore", "cloudfront.amazonaws.com", nil, handleCFListDistributionsByTrustStore))

	mux.HandleFunc("POST /"+v+"/get-resource-policy", cloudTrailRecordedREST("GetResourcePolicy", "cloudfront.amazonaws.com", nil, handleCFGetResourcePolicy))
	mux.HandleFunc("POST /"+v+"/put-resource-policy", cloudTrailRecordedREST("PutResourcePolicy", "cloudfront.amazonaws.com", nil, handleCFPutResourcePolicy))
	mux.HandleFunc("POST /"+v+"/delete-resource-policy", cloudTrailRecordedREST("DeleteResourcePolicy", "cloudfront.amazonaws.com", nil, handleCFDeleteResourcePolicy))

	mux.HandleFunc("PUT /"+v+"/distribution/{id}/associate-web-acl", cloudTrailRecordedREST("AssociateDistributionWebACL", "cloudfront.amazonaws.com", distRes, handleCFAssociateDistributionWebACL))
	mux.HandleFunc("PUT /"+v+"/distribution/{id}/disassociate-web-acl", cloudTrailRecordedREST("DisassociateDistributionWebACL", "cloudfront.amazonaws.com", distRes, handleCFDisassociateDistributionWebACL))

	mux.HandleFunc("PUT /"+v+"/distribution/{TargetDistributionId}/associate-alias", cloudTrailRecordedREST("AssociateAlias", "cloudfront.amazonaws.com", distRes, handleCFAssociateAlias))
	mux.HandleFunc("GET /"+v+"/conflicting-alias", cloudTrailRecordedREST("ListConflictingAliases", "cloudfront.amazonaws.com", nil, handleCFListConflictingAliases))
	mux.HandleFunc("POST /"+v+"/domain-conflicts", cloudTrailRecordedREST("ListDomainConflicts", "cloudfront.amazonaws.com", nil, handleCFListDomainConflicts))
	mux.HandleFunc("POST /"+v+"/domain-association", cloudTrailRecordedREST("UpdateDomainAssociation", "cloudfront.amazonaws.com", nil, handleCFUpdateDomainAssociation))
	mux.HandleFunc("POST /"+v+"/verify-dns-configuration", cloudTrailRecordedREST("VerifyDnsConfiguration", "cloudfront.amazonaws.com", nil, handleCFVerifyDnsConfiguration))

	mux.HandleFunc("GET /"+v+"/distributionsByCachePolicyId/{CachePolicyId}", cloudTrailRecordedREST("ListDistributionsByCachePolicyId", "cloudfront.amazonaws.com", nil, cfDistsByIDListHandler("CachePolicyId", cfDistMatchesCachePolicy)))
	mux.HandleFunc("GET /"+v+"/distributionsByOriginRequestPolicyId/{OriginRequestPolicyId}", cloudTrailRecordedREST("ListDistributionsByOriginRequestPolicyId", "cloudfront.amazonaws.com", nil, cfDistsByIDListHandler("OriginRequestPolicyId", cfDistMatchesOriginRequestPolicy)))
	mux.HandleFunc("GET /"+v+"/distributionsByResponseHeadersPolicyId/{ResponseHeadersPolicyId}", cloudTrailRecordedREST("ListDistributionsByResponseHeadersPolicyId", "cloudfront.amazonaws.com", nil, cfDistsByIDListHandler("ResponseHeadersPolicyId", cfDistMatchesResponseHeadersPolicy)))
	mux.HandleFunc("GET /"+v+"/distributionsByKeyGroupId/{KeyGroupId}", cloudTrailRecordedREST("ListDistributionsByKeyGroup", "cloudfront.amazonaws.com", nil, cfDistsByIDListHandler("KeyGroupId", cfDistMatchesKeyGroup)))
	mux.HandleFunc("GET /"+v+"/distributionsByVpcOriginId/{VpcOriginId}", cloudTrailRecordedREST("ListDistributionsByVpcOriginId", "cloudfront.amazonaws.com", nil, cfDistsByIDListHandler("VpcOriginId", cfDistMatchesVpcOrigin)))
	mux.HandleFunc("POST /"+v+"/distributionsByRealtimeLogConfig", cloudTrailRecordedREST("ListDistributionsByRealtimeLogConfig", "cloudfront.amazonaws.com", nil, handleCFListDistributionsByRealtimeLogConfig))
	mux.HandleFunc("GET /"+v+"/distributionsByAnycastIpListId/{AnycastIpListId}", cloudTrailRecordedREST("ListDistributionsByAnycastIpListId", "cloudfront.amazonaws.com", nil, cfDistsByListHandler("AnycastIpListId", cfDistMatchesAnycastIpList)))
	mux.HandleFunc("GET /"+v+"/distributionsByWebACLId/{WebACLId}", cloudTrailRecordedREST("ListDistributionsByWebACLId", "cloudfront.amazonaws.com", nil, cfDistsByListHandler("WebACLId", cfDistMatchesWebACL)))
	mux.HandleFunc("GET /"+v+"/distributionsByConnectionMode/{ConnectionMode}", cloudTrailRecordedREST("ListDistributionsByConnectionMode", "cloudfront.amazonaws.com", nil, cfDistsByListHandler("ConnectionMode", cfDistMatchesConnectionMode)))
	mux.HandleFunc("GET /"+v+"/distributionsByOwnedResource/{ResourceArn}", cloudTrailRecordedREST("ListDistributionsByOwnedResource", "cloudfront.amazonaws.com", nil, handleCFListDistributionsByOwnedResource))

	mux.HandleFunc("PUT /"+v+"/anycast-ip-list/{Id}", cloudTrailRecordedREST("UpdateAnycastIpList", "cloudfront.amazonaws.com", anycastRes, handleCFUpdateAnycastIpList))
	mux.HandleFunc("GET /"+v+"/managed-certificate/{Identifier}", cloudTrailRecordedREST("GetManagedCertificateDetails", "cloudfront.amazonaws.com", nil, handleCFGetManagedCertificateDetails))
}

func handleCFCopyDistribution(w http.ResponseWriter, r *http.Request) {
	primaryID := r.PathValue("PrimaryDistributionId")
	src, ok := cfDistributions.Get(primaryID)
	if !ok {
		cfWriteError(w, http.StatusNotFound, "NoSuchDistribution", "The specified distribution does not exist.")
		return
	}
	if !cfIfMatches(w, r, src.ETag) {
		return
	}
	var body struct {
		XMLName         xml.Name `xml:"CopyDistributionRequest"`
		CallerReference string   `xml:"CallerReference"`
		Enabled         *bool    `xml:"Enabled"`
	}
	if !cfDecodeXML(w, r, "CopyDistributionRequest", &body) {
		return
	}
	staging := strings.EqualFold(r.Header.Get("Staging"), "true")
	id := cfRandomID("E")
	etag := cfETag()
	dist := src.Distribution
	dist.Id = id
	dist.ARN = cfDistributionARN(id)
	dist.DomainName = cfDomainName(id)
	dist.LastModifiedTime = cfNowISO()
	dist.Status = "Deployed"
	if body.CallerReference != "" {
		dist.DistributionConfig.CallerReference = body.CallerReference
	}
	if body.Enabled != nil {
		dist.DistributionConfig.Enabled = *body.Enabled
	}
	st := staging
	dist.DistributionConfig.Staging = &st
	cfDistributions.Put(id, cfStoredDistribution{Distribution: dist, ETag: etag})
	w.Header().Set("ETag", etag)
	w.Header().Set("Location", fmt.Sprintf("https://cloudfront.amazonaws.com/%s/distribution/%s", cfAPIVersion, id))
	cfWriteXML(w, http.StatusCreated, dist)
}

func handleCFPromoteStagingConfig(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	stored, ok := cfDistributions.Get(id)
	if !ok {
		cfWriteError(w, http.StatusNotFound, "NoSuchDistribution", "The specified distribution does not exist.")
		return
	}
	if !cfIfMatches(w, r, stored.ETag) {
		return
	}
	stagingID := r.URL.Query().Get("StagingDistributionId")
	if stagingID != "" {
		if staging, sok := cfDistributions.Get(stagingID); sok {
			cfg := staging.Distribution.DistributionConfig
			f := false
			cfg.Staging = &f
			stored.Distribution.DistributionConfig = cfg
		}
	}
	newETag := cfETag()
	stored.Distribution.LastModifiedTime = cfNowISO()
	stored.ETag = newETag
	cfDistributions.Put(id, stored)
	w.Header().Set("ETag", newETag)
	cfWriteXML(w, http.StatusOK, stored.Distribution)
}

func handleCFCreateTenant(w http.ResponseWriter, r *http.Request) {
	var req CFDistributionTenantCreateRequest
	if !cfDecodeXML(w, r, "CreateDistributionTenantRequest", &req) {
		return
	}
	if req.Name == "" || req.DistributionId == "" {
		cfWriteError(w, http.StatusBadRequest, "InvalidArgument", "Name and DistributionId are required")
		return
	}
	if _, ok := cfDistributions.Get(req.DistributionId); !ok {
		cfWriteError(w, http.StatusNotFound, "NoSuchDistribution", "The specified distribution does not exist.")
		return
	}
	id := cfRandomID("DT")
	etag := cfETag()
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	tenant := CFDistributionTenant{
		Xmlns:             cfNamespace,
		Id:                id,
		DistributionId:    req.DistributionId,
		Name:              req.Name,
		Arn:               cfTenantARN(id),
		Domains:           cfDomainResultsFrom(req.Domains),
		Customizations:    req.Customizations,
		ConnectionGroupId: req.ConnectionGroupId,
		CreatedTime:       cfNowISO(),
		LastModifiedTime:  cfNowISO(),
		Enabled:           enabled,
		Status:            "Deployed",
	}
	cfTenants.Put(id, cfStoredTenant{Tenant: tenant, ETag: etag})
	w.Header().Set("ETag", etag)
	cfWriteXML(w, http.StatusCreated, tenant)
}

func handleCFGetTenant(w http.ResponseWriter, r *http.Request) {
	stored, ok := cfTenants.Get(r.PathValue("Identifier"))
	if !ok {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "The distribution tenant does not exist.")
		return
	}
	stored.Tenant.Xmlns = cfNamespace
	w.Header().Set("ETag", stored.ETag)
	cfWriteXML(w, http.StatusOK, stored.Tenant)
}

func handleCFGetTenantByDomain(w http.ResponseWriter, r *http.Request) {
	domain := r.URL.Query().Get("domain")
	for _, stored := range cfTenants.List() {
		for _, d := range stored.Tenant.Domains {
			if d.Domain == domain {
				stored.Tenant.Xmlns = cfNamespace
				w.Header().Set("ETag", stored.ETag)
				cfWriteXML(w, http.StatusOK, stored.Tenant)
				return
			}
		}
	}
	cfWriteError(w, http.StatusNotFound, "EntityNotFound", "No distribution tenant matches the specified domain.")
}

func handleCFUpdateTenant(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("Id")
	stored, ok := cfTenants.Get(id)
	if !ok {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "The distribution tenant does not exist.")
		return
	}
	if !cfIfMatches(w, r, stored.ETag) {
		return
	}
	var req CFDistributionTenantUpdateRequest
	if !cfDecodeXML(w, r, "UpdateDistributionTenantRequest", &req) {
		return
	}
	if req.DistributionId != "" {
		stored.Tenant.DistributionId = req.DistributionId
	}
	if len(req.Domains) > 0 {
		stored.Tenant.Domains = cfDomainResultsFrom(req.Domains)
	}
	if req.ConnectionGroupId != "" {
		stored.Tenant.ConnectionGroupId = req.ConnectionGroupId
	}
	if req.Customizations != nil {
		stored.Tenant.Customizations = req.Customizations
	}
	if req.Enabled != nil {
		stored.Tenant.Enabled = *req.Enabled
	}
	newETag := cfETag()
	stored.Tenant.LastModifiedTime = cfNowISO()
	stored.ETag = newETag
	cfTenants.Put(id, stored)
	stored.Tenant.Xmlns = cfNamespace
	w.Header().Set("ETag", newETag)
	cfWriteXML(w, http.StatusOK, stored.Tenant)
}

func handleCFDeleteTenant(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("Id")
	stored, ok := cfTenants.Get(id)
	if !ok {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "The distribution tenant does not exist.")
		return
	}
	if !cfIfMatches(w, r, stored.ETag) {
		return
	}
	cfTenants.Delete(id)
	w.WriteHeader(http.StatusNoContent)
}

func handleCFListTenants(w http.ResponseWriter, r *http.Request) {
	var req struct {
		XMLName           xml.Name `xml:"ListDistributionTenantsRequest"`
		AssociationFilter struct {
			DistributionId    string `xml:"DistributionId"`
			ConnectionGroupId string `xml:"ConnectionGroupId"`
		} `xml:"AssociationFilter"`
		cfBodyPage
	}
	page, ok := cfDecodeListRequest(w, r, "ListDistributionTenantsRequest", &req, &req.cfBodyPage)
	if !ok {
		return
	}
	f := req.AssociationFilter
	items, next := cfPaged(slices.DeleteFunc(cfTenants.List(), func(s cfStoredTenant) bool {
		return (f.DistributionId != "" && s.Tenant.DistributionId != f.DistributionId) ||
			(f.ConnectionGroupId != "" && s.Tenant.ConnectionGroupId != f.ConnectionGroupId)
	}), cfTenantID, page, cfTenantSummary)
	cfWriteXML(w, http.StatusOK, CFListDistributionTenantsResult{Xmlns: cfNamespace, NextMarker: next, DistributionTenantList: items})
}

func handleCFListTenantsByCustomization(w http.ResponseWriter, r *http.Request) {
	var req struct {
		XMLName        xml.Name `xml:"ListDistributionTenantsByCustomizationRequest"`
		WebACLArn      string   `xml:"WebACLArn"`
		CertificateArn string   `xml:"CertificateArn"`
		cfBodyPage
	}
	page, ok := cfDecodeListRequest(w, r, "ListDistributionTenantsByCustomizationRequest", &req, &req.cfBodyPage)
	if !ok {
		return
	}
	items, next := cfPaged(slices.DeleteFunc(cfTenants.List(), func(t cfStoredTenant) bool {
		c := t.Tenant.Customizations
		return (req.WebACLArn != "" && (c == nil || c.WebAcl == nil || c.WebAcl.Arn != req.WebACLArn)) ||
			(req.CertificateArn != "" && (c == nil || c.Certificate == nil || c.Certificate.Arn != req.CertificateArn))
	}), cfTenantID, page, cfTenantSummary)
	cfWriteXML(w, http.StatusOK, CFListDistributionTenantsByCustomizationResult{Xmlns: cfNamespace, NextMarker: next, DistributionTenantList: items})
}

func cfTenantID(s cfStoredTenant) string { return s.Tenant.Id }

func cfTenantSummary(s cfStoredTenant) CFDistributionTenantSummary {
	t := s.Tenant
	return CFDistributionTenantSummary{
		Id:                t.Id,
		DistributionId:    t.DistributionId,
		Name:              t.Name,
		Arn:               t.Arn,
		Domains:           t.Domains,
		ConnectionGroupId: t.ConnectionGroupId,
		Customizations:    t.Customizations,
		CreatedTime:       t.CreatedTime,
		LastModifiedTime:  t.LastModifiedTime,
		ETag:              s.ETag,
		Enabled:           t.Enabled,
		Status:            t.Status,
	}
}

func handleCFAssociateTenantWebACL(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("Id")
	stored, ok := cfTenants.Get(id)
	if !ok {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "The distribution tenant does not exist.")
		return
	}
	if !cfIfMatches(w, r, stored.ETag) {
		return
	}
	var body CFAssociateWebACLBody
	if !cfDecodeXML(w, r, "request", &body) {
		return
	}
	if stored.Tenant.Customizations == nil {
		stored.Tenant.Customizations = &CFCustomizations{}
	}
	stored.Tenant.Customizations.WebAcl = &CFWebAclCustomization{Action: "override", Arn: body.WebACLArn}
	newETag := cfETag()
	stored.ETag = newETag
	stored.Tenant.LastModifiedTime = cfNowISO()
	cfTenants.Put(id, stored)
	w.Header().Set("ETag", newETag)
	cfWriteXML(w, http.StatusOK, CFAssociateDistributionTenantWebACLResult{Xmlns: cfNamespace, Id: id, WebACLArn: body.WebACLArn})
}

func handleCFDisassociateTenantWebACL(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("Id")
	stored, ok := cfTenants.Get(id)
	if !ok {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "The distribution tenant does not exist.")
		return
	}
	if !cfIfMatches(w, r, stored.ETag) {
		return
	}
	if stored.Tenant.Customizations != nil {
		stored.Tenant.Customizations.WebAcl = nil
	}
	newETag := cfETag()
	stored.ETag = newETag
	stored.Tenant.LastModifiedTime = cfNowISO()
	cfTenants.Put(id, stored)
	w.Header().Set("ETag", newETag)
	cfWriteXML(w, http.StatusOK, CFDisassociateDistributionTenantWebACLResult{Xmlns: cfNamespace, Id: id})
}

func handleCFCreateTenantInvalidation(w http.ResponseWriter, r *http.Request) {
	tenantID := r.PathValue("Id")
	if _, ok := cfTenants.Get(tenantID); !ok {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "The distribution tenant does not exist.")
		return
	}
	var batch CFInvalidationBatch
	if !cfDecodeXML(w, r, "InvalidationBatch", &batch) {
		return
	}
	batch.Xmlns = ""
	id := cfRandomID("I")
	inv := CFInvalidation{
		Xmlns:             cfNamespace,
		Id:                id,
		Status:            "Completed",
		CreateTime:        cfNowISO(),
		InvalidationBatch: batch,
	}
	cfInvalidations.Put(id, cfStoredInvalidation{Invalidation: inv, DistributionID: tenantID})
	w.Header().Set("Location", fmt.Sprintf("https://cloudfront.amazonaws.com/%s/distribution-tenant/%s/invalidation/%s", cfAPIVersion, tenantID, id))
	cfWriteXML(w, http.StatusCreated, inv)
}

func handleCFGetTenantInvalidation(w http.ResponseWriter, r *http.Request) {
	tenantID := r.PathValue("DistributionTenantId")
	id := r.PathValue("Id")
	stored, ok := cfInvalidations.Get(id)
	if !ok || stored.DistributionID != tenantID {
		cfWriteError(w, http.StatusNotFound, "NoSuchInvalidation", "The specified invalidation does not exist.")
		return
	}
	cfWriteXML(w, http.StatusOK, stored.Invalidation)
}

func handleCFListTenantInvalidations(w http.ResponseWriter, r *http.Request) {
	cfWriteInvalidationList(w, r, r.PathValue("Id"))
}

func handleCFCreateConnectionGroup(w http.ResponseWriter, r *http.Request) {
	var req CFConnectionGroupCreateRequest
	if !cfDecodeXML(w, r, "CreateConnectionGroupRequest", &req) {
		return
	}
	if req.Name == "" {
		cfWriteError(w, http.StatusBadRequest, "InvalidArgument", "Name is required")
		return
	}
	id := cfRandomID("CG")
	etag := cfETag()
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	ipv6 := false
	if req.Ipv6Enabled != nil {
		ipv6 = *req.Ipv6Enabled
	}
	cg := CFConnectionGroup{
		Xmlns:            cfNamespace,
		Id:               id,
		Name:             req.Name,
		Arn:              cfConnectionGroupARN(id),
		CreatedTime:      cfNowISO(),
		LastModifiedTime: cfNowISO(),
		Ipv6Enabled:      ipv6,
		RoutingEndpoint:  strings.ToLower(id) + ".cloudfront.net",
		AnycastIpListId:  req.AnycastIpListId,
		Status:           "Deployed",
		Enabled:          enabled,
		IsDefault:        false,
	}
	cfConnectionGroups.Put(id, cfStoredConnectionGroup{Group: cg, ETag: etag})
	w.Header().Set("ETag", etag)
	cfWriteXML(w, http.StatusCreated, cg)
}

func handleCFGetConnectionGroup(w http.ResponseWriter, r *http.Request) {
	stored, ok := cfConnectionGroups.Get(r.PathValue("Identifier"))
	if !ok {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "The connection group does not exist.")
		return
	}
	stored.Group.Xmlns = cfNamespace
	w.Header().Set("ETag", stored.ETag)
	cfWriteXML(w, http.StatusOK, stored.Group)
}

func handleCFGetConnectionGroupByRoutingEndpoint(w http.ResponseWriter, r *http.Request) {
	endpoint := r.URL.Query().Get("RoutingEndpoint")
	for _, stored := range cfConnectionGroups.List() {
		if stored.Group.RoutingEndpoint == endpoint {
			stored.Group.Xmlns = cfNamespace
			w.Header().Set("ETag", stored.ETag)
			cfWriteXML(w, http.StatusOK, stored.Group)
			return
		}
	}
	cfWriteError(w, http.StatusNotFound, "EntityNotFound", "No connection group matches the specified routing endpoint.")
}

func handleCFUpdateConnectionGroup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("Id")
	stored, ok := cfConnectionGroups.Get(id)
	if !ok {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "The connection group does not exist.")
		return
	}
	if !cfIfMatches(w, r, stored.ETag) {
		return
	}
	var req CFConnectionGroupUpdateRequest
	if !cfDecodeXML(w, r, "UpdateConnectionGroupRequest", &req) {
		return
	}
	if req.Ipv6Enabled != nil {
		stored.Group.Ipv6Enabled = *req.Ipv6Enabled
	}
	if req.AnycastIpListId != "" {
		stored.Group.AnycastIpListId = req.AnycastIpListId
	}
	if req.Enabled != nil {
		stored.Group.Enabled = *req.Enabled
	}
	newETag := cfETag()
	stored.Group.LastModifiedTime = cfNowISO()
	stored.ETag = newETag
	cfConnectionGroups.Put(id, stored)
	stored.Group.Xmlns = cfNamespace
	w.Header().Set("ETag", newETag)
	cfWriteXML(w, http.StatusOK, stored.Group)
}

func handleCFDeleteConnectionGroup(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("Id")
	stored, ok := cfConnectionGroups.Get(id)
	if !ok {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "The connection group does not exist.")
		return
	}
	if !cfIfMatches(w, r, stored.ETag) {
		return
	}
	cfConnectionGroups.Delete(id)
	w.WriteHeader(http.StatusNoContent)
}

func handleCFListConnectionGroups(w http.ResponseWriter, r *http.Request) {
	var req struct {
		XMLName           xml.Name `xml:"ListConnectionGroupsRequest"`
		AssociationFilter struct {
			AnycastIpListId string `xml:"AnycastIpListId"`
		} `xml:"AssociationFilter"`
		cfBodyPage
	}
	page, ok := cfDecodeListRequest(w, r, "ListConnectionGroupsRequest", &req, &req.cfBodyPage)
	if !ok {
		return
	}
	anycast := req.AssociationFilter.AnycastIpListId
	items, next := cfPaged(slices.DeleteFunc(cfConnectionGroups.List(), func(s cfStoredConnectionGroup) bool {
		return anycast != "" && s.Group.AnycastIpListId != anycast
	}), func(s cfStoredConnectionGroup) string { return s.Group.Id }, page, func(s cfStoredConnectionGroup) CFConnectionGroupSummary {
		g := s.Group
		return CFConnectionGroupSummary{
			Id:               g.Id,
			Name:             g.Name,
			Arn:              g.Arn,
			RoutingEndpoint:  g.RoutingEndpoint,
			CreatedTime:      g.CreatedTime,
			LastModifiedTime: g.LastModifiedTime,
			ETag:             s.ETag,
			AnycastIpListId:  g.AnycastIpListId,
			Enabled:          g.Enabled,
			Status:           g.Status,
			IsDefault:        g.IsDefault,
		}
	})
	cfWriteXML(w, http.StatusOK, CFListConnectionGroupsResult{Xmlns: cfNamespace, NextMarker: next, ConnectionGroups: items})
}

func handleCFCreateTrustStore(w http.ResponseWriter, r *http.Request) {
	var req CFTrustStoreCreateRequest
	if !cfDecodeXML(w, r, "CreateTrustStoreRequest", &req) {
		return
	}
	if req.Name == "" {
		cfWriteError(w, http.StatusBadRequest, "InvalidArgument", "Name is required")
		return
	}
	id := cfRandomID("TS")
	etag := cfETag()
	ocsp := false
	if req.UseClientCertificateOCSPEndpoint != nil {
		ocsp = *req.UseClientCertificateOCSPEndpoint
	}
	ts := CFTrustStore{
		Xmlns:                            cfNamespace,
		Id:                               id,
		Arn:                              cfTrustStoreARN(id),
		Name:                             req.Name,
		Status:                           "ACTIVE",
		NumberOfCaCertificates:           1,
		LastModifiedTime:                 cfNowISO(),
		UseClientCertificateOCSPEndpoint: ocsp,
	}
	cfTrustStores.Put(id, cfStoredTrustStore{Store: ts, ETag: etag})
	w.Header().Set("ETag", etag)
	cfWriteXML(w, http.StatusCreated, ts)
}

func cfResolveTrustStore(identifier string) (cfStoredTrustStore, bool) {
	if stored, ok := cfTrustStores.Get(identifier); ok {
		return stored, true
	}
	for _, stored := range cfTrustStores.List() {
		if stored.Store.Arn == identifier {
			return stored, true
		}
	}
	return cfStoredTrustStore{}, false
}

func handleCFGetTrustStore(w http.ResponseWriter, r *http.Request) {
	stored, ok := cfResolveTrustStore(r.PathValue("Identifier"))
	if !ok {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "The trust store does not exist.")
		return
	}
	stored.Store.Xmlns = cfNamespace
	w.Header().Set("ETag", stored.ETag)
	cfWriteXML(w, http.StatusOK, stored.Store)
}

func handleCFUpdateTrustStore(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("Id")
	stored, ok := cfTrustStores.Get(id)
	if !ok {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "The trust store does not exist.")
		return
	}
	if !cfIfMatches(w, r, stored.ETag) {
		return
	}
	var req CFTrustStoreUpdateRequest
	if !cfDecodeXML(w, r, "UpdateTrustStoreRequest", &req) {
		return
	}
	if hdr := r.Header.Get("UseClientCertificateOCSPEndpoint"); hdr != "" {
		stored.Store.UseClientCertificateOCSPEndpoint = strings.EqualFold(hdr, "true")
	}
	newETag := cfETag()
	stored.Store.LastModifiedTime = cfNowISO()
	stored.ETag = newETag
	cfTrustStores.Put(id, stored)
	stored.Store.Xmlns = cfNamespace
	w.Header().Set("ETag", newETag)
	cfWriteXML(w, http.StatusOK, stored.Store)
}

func handleCFDeleteTrustStore(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("Id")
	stored, ok := cfTrustStores.Get(id)
	if !ok {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "The trust store does not exist.")
		return
	}
	if !cfIfMatches(w, r, stored.ETag) {
		return
	}
	cfTrustStores.Delete(id)
	w.WriteHeader(http.StatusNoContent)
}

func handleCFListTrustStores(w http.ResponseWriter, r *http.Request) {
	var req struct {
		XMLName xml.Name `xml:"ListTrustStoresRequest"`
		cfBodyPage
	}
	page, ok := cfDecodeListRequest(w, r, "ListTrustStoresRequest", &req, &req.cfBodyPage)
	if !ok {
		return
	}
	items, next := cfPaged(cfTrustStores.List(), func(s cfStoredTrustStore) string { return s.Store.Id }, page, func(s cfStoredTrustStore) CFTrustStoreSummary {
		t := s.Store
		return CFTrustStoreSummary{
			Id:                     t.Id,
			Arn:                    t.Arn,
			Name:                   t.Name,
			Status:                 t.Status,
			NumberOfCaCertificates: t.NumberOfCaCertificates,
			LastModifiedTime:       t.LastModifiedTime,
			Reason:                 t.Reason,
			ETag:                   s.ETag,
		}
	})
	cfWriteXML(w, http.StatusOK, CFListTrustStoresResult{Xmlns: cfNamespace, NextMarker: next, TrustStoreList: items})
}

func handleCFListDistributionsByTrustStore(w http.ResponseWriter, r *http.Request) {
	page, ok := cfReadPage(w, r)
	if !ok {
		return
	}
	identifier := r.URL.Query().Get("TrustStoreIdentifier")
	if identifier == "" {
		cfWriteError(w, http.StatusBadRequest, "InvalidArgument", "TrustStoreIdentifier query parameter is required")
		return
	}
	stored, found := cfResolveTrustStore(identifier)
	if !found {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "The specified trust store does not exist.")
		return
	}
	matches := []cfStoredDistribution{}
	for _, d := range cfDistributions.List() {
		m := d.Distribution.DistributionConfig.ViewerMtlsConfig
		if m != nil && m.TrustStoreConfig != nil && m.TrustStoreConfig.TrustStoreId == stored.Store.Id {
			matches = append(matches, d)
		}
	}
	cfWriteDistributionList(w, page, matches)
}

func handleCFGetResourcePolicy(w http.ResponseWriter, r *http.Request) {
	var req CFGetResourcePolicyRequest
	if !cfDecodeXML(w, r, "GetResourcePolicyRequest", &req) {
		return
	}
	stored, ok := cfResourcePolicies.Get(req.ResourceArn)
	if !ok {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "No resource policy is attached to the specified resource.")
		return
	}
	cfWriteXML(w, http.StatusOK, CFGetResourcePolicyResult{
		Xmlns:          cfNamespace,
		ResourceArn:    stored.ResourceArn,
		PolicyDocument: stored.PolicyDocument,
	})
}

func handleCFPutResourcePolicy(w http.ResponseWriter, r *http.Request) {
	var req CFPutResourcePolicyRequest
	if !cfDecodeXML(w, r, "PutResourcePolicyRequest", &req) {
		return
	}
	if req.ResourceArn == "" {
		cfWriteError(w, http.StatusBadRequest, "InvalidArgument", "ResourceArn is required")
		return
	}
	cfResourcePolicies.Put(req.ResourceArn, cfStoredResourcePolicy{ResourceArn: req.ResourceArn, PolicyDocument: req.PolicyDocument})
	cfWriteXML(w, http.StatusOK, CFPutResourcePolicyResult{Xmlns: cfNamespace, ResourceArn: req.ResourceArn})
}

func handleCFDeleteResourcePolicy(w http.ResponseWriter, r *http.Request) {
	var req CFDeleteResourcePolicyRequest
	if !cfDecodeXML(w, r, "DeleteResourcePolicyRequest", &req) {
		return
	}
	if _, ok := cfResourcePolicies.Get(req.ResourceArn); !ok {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "No resource policy is attached to the specified resource.")
		return
	}
	cfResourcePolicies.Delete(req.ResourceArn)
	w.WriteHeader(http.StatusOK)
}

func handleCFAssociateDistributionWebACL(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	stored, ok := cfDistributions.Get(id)
	if !ok {
		cfWriteError(w, http.StatusNotFound, "NoSuchDistribution", "The specified distribution does not exist.")
		return
	}
	if !cfIfMatches(w, r, stored.ETag) {
		return
	}
	var body CFAssociateWebACLBody
	if !cfDecodeXML(w, r, "request", &body) {
		return
	}
	stored.Distribution.DistributionConfig.WebACLId = body.WebACLArn
	newETag := cfETag()
	stored.ETag = newETag
	stored.Distribution.LastModifiedTime = cfNowISO()
	cfDistributions.Put(id, stored)
	w.Header().Set("ETag", newETag)
	cfWriteXML(w, http.StatusOK, CFAssociateDistributionWebACLResult{Xmlns: cfNamespace, Id: id, WebACLArn: body.WebACLArn})
}

func handleCFDisassociateDistributionWebACL(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	stored, ok := cfDistributions.Get(id)
	if !ok {
		cfWriteError(w, http.StatusNotFound, "NoSuchDistribution", "The specified distribution does not exist.")
		return
	}
	if !cfIfMatches(w, r, stored.ETag) {
		return
	}
	stored.Distribution.DistributionConfig.WebACLId = ""
	newETag := cfETag()
	stored.ETag = newETag
	stored.Distribution.LastModifiedTime = cfNowISO()
	cfDistributions.Put(id, stored)
	w.Header().Set("ETag", newETag)
	cfWriteXML(w, http.StatusOK, CFDisassociateDistributionWebACLResult{Xmlns: cfNamespace, Id: id})
}

func handleCFAssociateAlias(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("TargetDistributionId")
	stored, ok := cfDistributions.Get(id)
	if !ok {
		cfWriteError(w, http.StatusNotFound, "NoSuchDistribution", "The specified distribution does not exist.")
		return
	}
	alias := r.URL.Query().Get("Alias")
	if alias == "" {
		cfWriteError(w, http.StatusBadRequest, "InvalidArgument", "Alias query parameter is required")
		return
	}
	if stored.Distribution.DistributionConfig.Aliases == nil {
		stored.Distribution.DistributionConfig.Aliases = &CFAliases{}
	}
	a := stored.Distribution.DistributionConfig.Aliases
	a.Items = append(a.Items, alias)
	a.Quantity = len(a.Items)
	stored.Distribution.LastModifiedTime = cfNowISO()
	cfDistributions.Put(id, stored)
	w.WriteHeader(http.StatusOK)
}

func handleCFListConflictingAliases(w http.ResponseWriter, r *http.Request) {
	page, ok := cfReadPage(w, r)
	if !ok {
		return
	}
	alias := r.URL.Query().Get("Alias")
	conflicts := []CFConflictingAlias{}
	for _, stored := range cfDistributions.List() {
		if stored.Distribution.Id == r.URL.Query().Get("DistributionId") || stored.Distribution.DistributionConfig.Aliases == nil {
			continue
		}
		if slices.Contains(stored.Distribution.DistributionConfig.Aliases.Items, alias) {
			conflicts = append(conflicts, CFConflictingAlias{Alias: alias, DistributionId: stored.Distribution.Id, AccountId: awsAccountID()})
		}
	}
	items, next := cfPaged(conflicts, func(c CFConflictingAlias) string { return c.DistributionId }, page, func(c CFConflictingAlias) CFConflictingAlias { return c })
	cfWriteXML(w, http.StatusOK, CFConflictingAliasesList{
		Xmlns:      cfNamespace,
		NextMarker: next,
		MaxItems:   page.MaxItems,
		Quantity:   len(items),
		Items:      items,
	})
}

func handleCFListDomainConflicts(w http.ResponseWriter, r *http.Request) {
	var req struct {
		XMLName xml.Name `xml:"ListDomainConflictsRequest"`
		Domain  string   `xml:"Domain"`
		cfBodyPage
	}
	page, ok := cfDecodeListRequest(w, r, "ListDomainConflictsRequest", &req, &req.cfBodyPage)
	if !ok {
		return
	}
	conflicts := []CFDomainConflict{}
	for _, stored := range cfDistributions.List() {
		if stored.Distribution.DistributionConfig.Aliases != nil && slices.Contains(stored.Distribution.DistributionConfig.Aliases.Items, req.Domain) {
			conflicts = append(conflicts, CFDomainConflict{Domain: req.Domain, ResourceType: "distribution", ResourceId: stored.Distribution.Id, AccountId: awsAccountID()})
		}
	}
	items, next := cfPaged(conflicts, func(c CFDomainConflict) string { return c.ResourceId }, page, func(c CFDomainConflict) CFDomainConflict { return c })
	cfWriteXML(w, http.StatusOK, CFListDomainConflictsResult{Xmlns: cfNamespace, DomainConflicts: items, NextMarker: next})
}

func handleCFUpdateDomainAssociation(w http.ResponseWriter, r *http.Request) {
	var req CFUpdateDomainAssociationRequest
	if !cfDecodeXML(w, r, "UpdateDomainAssociationRequest", &req) {
		return
	}
	resourceID := req.TargetResource.DistributionId
	if resourceID == "" {
		resourceID = req.TargetResource.DistributionTenantId
	}
	newETag := cfETag()
	w.Header().Set("ETag", newETag)
	cfWriteXML(w, http.StatusOK, CFUpdateDomainAssociationResult{Xmlns: cfNamespace, Domain: req.Domain, ResourceId: resourceID})
}

func handleCFVerifyDnsConfiguration(w http.ResponseWriter, r *http.Request) {
	var req CFVerifyDnsConfigurationRequest
	if !cfDecodeXML(w, r, "VerifyDnsConfigurationRequest", &req) {
		return
	}
	cfWriteXML(w, http.StatusOK, CFVerifyDnsConfigurationResult{
		Xmlns: cfNamespace,
		DnsConfigurationList: []CFDnsConfiguration{
			{Domain: req.Domain, Status: "valid-configuration"},
		},
	})
}

func cfWriteDistributionList(w http.ResponseWriter, page cfPageRequest, matches []cfStoredDistribution) {
	items, next := cfPaged(matches, func(s cfStoredDistribution) string { return s.Distribution.Id }, page,
		func(s cfStoredDistribution) CFDistributionSummary { return cfDistributionSummaryOf(s.Distribution) })
	cfWriteXML(w, http.StatusOK, CFDistributionList{
		Xmlns:       cfNamespace,
		Marker:      page.Marker,
		NextMarker:  next,
		MaxItems:    page.MaxItems,
		IsTruncated: next != "",
		Quantity:    len(items),
		Items:       items,
	})
}

func cfDistributionSummaryOf(d CFDistribution) CFDistributionSummary {
	c := d.DistributionConfig
	s := CFDistributionSummary{
		Id:                   d.Id,
		ARN:                  d.ARN,
		Status:               d.Status,
		LastModifiedTime:     d.LastModifiedTime,
		DomainName:           d.DomainName,
		Aliases:              c.Aliases,
		Origins:              c.Origins,
		OriginGroups:         c.OriginGroups,
		DefaultCacheBehavior: c.DefaultCacheBehavior,
		CacheBehaviors:       c.CacheBehaviors,
		CustomErrorResponses: c.CustomErrorResponses,
		Comment:              c.Comment,
		PriceClass:           c.PriceClass,
		Enabled:              c.Enabled,
		WebACLId:             c.WebACLId,
		HttpVersion:          c.HttpVersion,
		ConnectionMode:       c.ConnectionMode,
		AnycastIpListId:      c.AnycastIpListId,
		ViewerMtlsConfig:     c.ViewerMtlsConfig,

		ConnectionFunctionAssociation: c.ConnectionFunctionAssociation,
	}
	if c.ViewerCertificate != nil {
		s.ViewerCertificate = *c.ViewerCertificate
	}
	if c.Restrictions != nil {
		s.Restrictions = *c.Restrictions
	}
	if c.IsIPV6Enabled != nil {
		s.IsIPV6Enabled = *c.IsIPV6Enabled
	}
	if c.Staging != nil {
		s.Staging = *c.Staging
	}
	return s
}

type cfDistMatcher func(id string, d CFDistribution) bool

func cfDistsByIDListHandler(pathParam string, match cfDistMatcher) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page, ok := cfReadPage(w, r)
		if !ok {
			return
		}
		id := r.PathValue(pathParam)
		matches := slices.DeleteFunc(cfDistributions.List(), func(s cfStoredDistribution) bool { return !match(id, s.Distribution) })
		ids, next := cfPaged(matches, func(s cfStoredDistribution) string { return s.Distribution.Id }, page,
			func(s cfStoredDistribution) string { return s.Distribution.Id })
		cfWriteXML(w, http.StatusOK, CFDistributionIdList{
			Xmlns:       cfNamespace,
			Marker:      page.Marker,
			NextMarker:  next,
			MaxItems:    page.MaxItems,
			IsTruncated: next != "",
			Quantity:    len(ids),
			Items:       ids,
		})
	}
}

func cfDistsByListHandler(pathParam string, match cfDistMatcher) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page, ok := cfReadPage(w, r)
		if !ok {
			return
		}
		id := r.PathValue(pathParam)
		cfWriteDistributionList(w, page, slices.DeleteFunc(cfDistributions.List(), func(s cfStoredDistribution) bool { return !match(id, s.Distribution) }))
	}
}

func cfBehaviors(d CFDistribution) []CFCacheBehavior {
	return cfConfigBehaviors(&d.DistributionConfig)
}

func cfDistMatchesCachePolicy(id string, d CFDistribution) bool {
	for _, b := range cfBehaviors(d) {
		if b.CachePolicyId == id {
			return true
		}
	}
	return false
}

func cfDistMatchesOriginRequestPolicy(id string, d CFDistribution) bool {
	for _, b := range cfBehaviors(d) {
		if b.OriginRequestPolicyId == id {
			return true
		}
	}
	return false
}

func cfDistMatchesResponseHeadersPolicy(id string, d CFDistribution) bool {
	for _, b := range cfBehaviors(d) {
		if b.ResponseHeadersPolicyId == id {
			return true
		}
	}
	return false
}

func cfDistMatchesKeyGroup(id string, d CFDistribution) bool {
	for _, b := range cfBehaviors(d) {
		if b.TrustedKeyGroups == nil {
			continue
		}
		for _, kg := range b.TrustedKeyGroups.Items {
			if kg == id {
				return true
			}
		}
	}
	return false
}

func cfDistMatchesVpcOrigin(id string, d CFDistribution) bool {
	for _, o := range d.DistributionConfig.Origins.Items {
		if o.VpcOriginConfig != nil && o.VpcOriginConfig.VpcOriginId == id {
			return true
		}
	}
	return false
}

func cfDistMatchesWebACL(id string, d CFDistribution) bool {
	return d.DistributionConfig.WebACLId == id
}

func cfDistMatchesAnycastIpList(id string, d CFDistribution) bool {
	return d.DistributionConfig.AnycastIpListId == id
}

// An unset mode is the service default, "direct".
func cfDistMatchesConnectionMode(mode string, d CFDistribution) bool {
	configured := d.DistributionConfig.ConnectionMode
	if configured == "" {
		configured = "direct"
	}
	return configured == mode
}

func handleCFListDistributionsByRealtimeLogConfig(w http.ResponseWriter, r *http.Request) {
	var req struct {
		XMLName xml.Name `xml:"ListDistributionsByRealtimeLogConfigRequest"`
		cfBodyPage
		RealtimeLogConfigName string `xml:"RealtimeLogConfigName"`
		RealtimeLogConfigArn  string `xml:"RealtimeLogConfigArn"`
	}
	page, ok := cfDecodeListRequest(w, r, "ListDistributionsByRealtimeLogConfigRequest", &req, &req.cfBodyPage)
	if !ok {
		return
	}
	matches := slices.DeleteFunc(cfDistributions.List(), func(stored cfStoredDistribution) bool {
		return !slices.ContainsFunc(cfBehaviors(stored.Distribution), func(b CFCacheBehavior) bool {
			return b.RealtimeLogConfigArn != "" && (b.RealtimeLogConfigArn == req.RealtimeLogConfigArn ||
				(req.RealtimeLogConfigName != "" && strings.HasSuffix(b.RealtimeLogConfigArn, "/"+req.RealtimeLogConfigName)))
		})
	})
	cfWriteDistributionList(w, page, matches)
}

func handleCFListDistributionsByOwnedResource(w http.ResponseWriter, r *http.Request) {
	page, ok := cfReadPage(w, r)
	if !ok {
		return
	}
	// No distribution is owned through a delegated resource in the simulator.
	cfWriteXML(w, http.StatusOK, CFDistributionIdOwnerList{
		Xmlns:    cfNamespace,
		Marker:   page.Marker,
		MaxItems: page.MaxItems,
		Quantity: 0,
		Items:    []CFDistributionIdOwner{},
	})
}

func handleCFUpdateAnycastIpList(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("Id")
	stored, ok := cfAnycastIpLists.Get(id)
	if !ok {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "The Anycast IP list does not exist.")
		return
	}
	if !cfIfMatches(w, r, stored.ETag) {
		return
	}
	var req struct {
		XMLName       xml.Name `xml:"UpdateAnycastIpListRequest"`
		IpAddressType string   `xml:"IpAddressType"`
	}
	// The CLI sends an empty body when only the Id and If-Match change.
	if err := xml.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		cfWriteError(w, http.StatusBadRequest, "MalformedXML", "Could not decode UpdateAnycastIpListRequest: "+err.Error())
		return
	}
	if req.IpAddressType != "" {
		stored.List.IpAddressType = req.IpAddressType
	}
	newETag := cfETag()
	stored.List.LastModifiedTime = cfNowISO()
	stored.ETag = newETag
	cfAnycastIpLists.Put(id, stored)
	stored.List.Xmlns = cfNamespace
	w.Header().Set("ETag", newETag)
	cfWriteXML(w, http.StatusOK, stored.List)
}

func handleCFGetManagedCertificateDetails(w http.ResponseWriter, r *http.Request) {
	ident := r.PathValue("Identifier")
	stored, ok := cfTenants.Get(ident)
	if !ok {
		cfWriteError(w, http.StatusNotFound, "EntityNotFound", "The distribution tenant does not exist.")
		return
	}
	host := ""
	if len(stored.Tenant.Domains) > 0 {
		host = "_cf." + stored.Tenant.Domains[0].Domain
	}
	cfWriteXML(w, http.StatusOK, CFManagedCertificateDetails{
		Xmlns:               cfNamespace,
		CertificateArn:      awsARNOf("acm", "us-east-1", awsAccountID(), "certificate/"+strings.ToLower(ident)),
		CertificateStatus:   "valid",
		ValidationTokenHost: host,
	})
}
