package main

import (
	"encoding/xml"
	"net/http"

	"github.com/e6qu/sockerless-cloud/sim"
)

type CFCachePolicyConfig struct {
	XMLName                                  xml.Name                                         `xml:"CachePolicyConfig"`
	Xmlns                                    string                                           `xml:"xmlns,attr,omitempty"`
	Name                                     string                                           `xml:"Name"`
	Comment                                  string                                           `xml:"Comment,omitempty"`
	DefaultTTL                               *int64                                           `xml:"DefaultTTL,omitempty"`
	MaxTTL                                   *int64                                           `xml:"MaxTTL,omitempty"`
	MinTTL                                   int64                                            `xml:"MinTTL"`
	ParametersInCacheKeyAndForwardedToOrigin *CFCacheParametersInCacheKeyAndForwardedToOrigin `xml:"ParametersInCacheKeyAndForwardedToOrigin,omitempty"`
}

type CFCacheParametersInCacheKeyAndForwardedToOrigin struct {
	EnableAcceptEncodingGzip   *bool                           `xml:"EnableAcceptEncodingGzip,omitempty"`
	EnableAcceptEncodingBrotli *bool                           `xml:"EnableAcceptEncodingBrotli,omitempty"`
	HeadersConfig              CFCachePolicyHeadersConfig      `xml:"HeadersConfig"`
	CookiesConfig              CFCachePolicyCookiesConfig      `xml:"CookiesConfig"`
	QueryStringsConfig         CFCachePolicyQueryStringsConfig `xml:"QueryStringsConfig"`
}

type CFCachePolicyHeadersConfig struct {
	HeaderBehavior string     `xml:"HeaderBehavior"`
	Headers        *CFHeaders `xml:"Headers,omitempty"`
}

type CFCachePolicyCookiesConfig struct {
	CookieBehavior string         `xml:"CookieBehavior"`
	Cookies        *CFCookieNames `xml:"Cookies,omitempty"`
}

type CFCachePolicyQueryStringsConfig struct {
	QueryStringBehavior string    `xml:"QueryStringBehavior"`
	QueryStrings        *CFQSKeys `xml:"QueryStrings,omitempty"`
}

type CFCachePolicy struct {
	XMLName           xml.Name            `xml:"CachePolicy"`
	Xmlns             string              `xml:"xmlns,attr,omitempty"`
	Id                string              `xml:"Id"`
	LastModifiedTime  string              `xml:"LastModifiedTime"`
	CachePolicyConfig CFCachePolicyConfig `xml:"CachePolicyConfig"`
}

// Type is managed or custom; Terraform creates only custom policies.
type CFCachePolicySummary struct {
	Type        string        `xml:"Type"`
	CachePolicy CFCachePolicy `xml:"CachePolicy"`
}

type CFCachePolicyList struct {
	XMLName    xml.Name               `xml:"CachePolicyList"`
	Xmlns      string                 `xml:"xmlns,attr,omitempty"`
	MaxItems   int                    `xml:"MaxItems"`
	Quantity   int                    `xml:"Quantity"`
	NextMarker string                 `xml:"NextMarker,omitempty"`
	Items      []CFCachePolicySummary `xml:"Items>CachePolicySummary,omitempty"`
}

type CFOriginRequestPolicyConfig struct {
	XMLName            xml.Name                                `xml:"OriginRequestPolicyConfig"`
	Xmlns              string                                  `xml:"xmlns,attr,omitempty"`
	Name               string                                  `xml:"Name"`
	Comment            string                                  `xml:"Comment,omitempty"`
	HeadersConfig      CFOriginRequestPolicyHeadersConfig      `xml:"HeadersConfig"`
	CookiesConfig      CFOriginRequestPolicyCookiesConfig      `xml:"CookiesConfig"`
	QueryStringsConfig CFOriginRequestPolicyQueryStringsConfig `xml:"QueryStringsConfig"`
}

type CFOriginRequestPolicyHeadersConfig struct {
	HeaderBehavior string     `xml:"HeaderBehavior"`
	Headers        *CFHeaders `xml:"Headers,omitempty"`
}

type CFOriginRequestPolicyCookiesConfig struct {
	CookieBehavior string         `xml:"CookieBehavior"`
	Cookies        *CFCookieNames `xml:"Cookies,omitempty"`
}

type CFOriginRequestPolicyQueryStringsConfig struct {
	QueryStringBehavior string    `xml:"QueryStringBehavior"`
	QueryStrings        *CFQSKeys `xml:"QueryStrings,omitempty"`
}

type CFOriginRequestPolicy struct {
	XMLName                   xml.Name                    `xml:"OriginRequestPolicy"`
	Xmlns                     string                      `xml:"xmlns,attr,omitempty"`
	Id                        string                      `xml:"Id"`
	LastModifiedTime          string                      `xml:"LastModifiedTime"`
	OriginRequestPolicyConfig CFOriginRequestPolicyConfig `xml:"OriginRequestPolicyConfig"`
}

type CFOriginRequestPolicySummary struct {
	Type                string                `xml:"Type"`
	OriginRequestPolicy CFOriginRequestPolicy `xml:"OriginRequestPolicy"`
}

type CFOriginRequestPolicyList struct {
	XMLName    xml.Name                       `xml:"OriginRequestPolicyList"`
	Xmlns      string                         `xml:"xmlns,attr,omitempty"`
	MaxItems   int                            `xml:"MaxItems"`
	Quantity   int                            `xml:"Quantity"`
	NextMarker string                         `xml:"NextMarker,omitempty"`
	Items      []CFOriginRequestPolicySummary `xml:"Items>OriginRequestPolicySummary,omitempty"`
}

type CFResponseHeadersPolicyConfig struct {
	XMLName                   xml.Name                                `xml:"ResponseHeadersPolicyConfig"`
	Xmlns                     string                                  `xml:"xmlns,attr,omitempty"`
	Name                      string                                  `xml:"Name"`
	Comment                   string                                  `xml:"Comment,omitempty"`
	CorsConfig                *CFResponseHeadersPolicyCorsConfig      `xml:"CorsConfig,omitempty"`
	SecurityHeadersConfig     *CFResponseHeadersPolicySecurityHeaders `xml:"SecurityHeadersConfig,omitempty"`
	ServerTimingHeadersConfig *CFResponseHeadersPolicyServerTiming    `xml:"ServerTimingHeadersConfig,omitempty"`
	CustomHeadersConfig       *CFResponseHeadersPolicyCustomHeaders   `xml:"CustomHeadersConfig,omitempty"`
	RemoveHeadersConfig       *CFResponseHeadersPolicyRemoveHeaders   `xml:"RemoveHeadersConfig,omitempty"`
}

type CFResponseHeadersPolicyCorsConfig struct {
	AccessControlAllowCredentials bool                            `xml:"AccessControlAllowCredentials"`
	AccessControlAllowHeaders     CFResponseHeadersAllowHeaders   `xml:"AccessControlAllowHeaders"`
	AccessControlAllowMethods     CFResponseHeadersAllowMethods   `xml:"AccessControlAllowMethods"`
	AccessControlAllowOrigins     CFResponseHeadersAllowOrigins   `xml:"AccessControlAllowOrigins"`
	AccessControlExposeHeaders    *CFResponseHeadersExposeHeaders `xml:"AccessControlExposeHeaders,omitempty"`
	AccessControlMaxAgeSec        *int                            `xml:"AccessControlMaxAgeSec,omitempty"`
	OriginOverride                bool                            `xml:"OriginOverride"`
}

type CFResponseHeadersAllowHeaders struct {
	Quantity int      `xml:"Quantity"`
	Items    []string `xml:"Items>Header,omitempty"`
}

type CFResponseHeadersAllowMethods struct {
	Quantity int      `xml:"Quantity"`
	Items    []string `xml:"Items>Method,omitempty"`
}

type CFResponseHeadersAllowOrigins struct {
	Quantity int      `xml:"Quantity"`
	Items    []string `xml:"Items>Origin,omitempty"`
}

type CFResponseHeadersExposeHeaders struct {
	Quantity int      `xml:"Quantity"`
	Items    []string `xml:"Items>Header,omitempty"`
}

type CFResponseHeadersPolicySecurityHeaders struct {
	XSSProtection           *CFXSSProtectionConfig           `xml:"XSSProtection,omitempty"`
	FrameOptions            *CFFrameOptionsConfig            `xml:"FrameOptions,omitempty"`
	ReferrerPolicy          *CFReferrerPolicyConfig          `xml:"ReferrerPolicy,omitempty"`
	ContentSecurityPolicy   *CFContentSecurityPolicyConfig   `xml:"ContentSecurityPolicy,omitempty"`
	ContentTypeOptions      *CFContentTypeOptionsConfig      `xml:"ContentTypeOptions,omitempty"`
	StrictTransportSecurity *CFStrictTransportSecurityConfig `xml:"StrictTransportSecurity,omitempty"`
}

type CFXSSProtectionConfig struct {
	Override   bool   `xml:"Override"`
	Protection bool   `xml:"Protection"`
	ModeBlock  *bool  `xml:"ModeBlock,omitempty"`
	ReportUri  string `xml:"ReportUri,omitempty"`
}

type CFFrameOptionsConfig struct {
	Override    bool   `xml:"Override"`
	FrameOption string `xml:"FrameOption"`
}

type CFReferrerPolicyConfig struct {
	Override       bool   `xml:"Override"`
	ReferrerPolicy string `xml:"ReferrerPolicy"`
}

type CFContentSecurityPolicyConfig struct {
	Override              bool   `xml:"Override"`
	ContentSecurityPolicy string `xml:"ContentSecurityPolicy"`
}

type CFContentTypeOptionsConfig struct {
	Override bool `xml:"Override"`
}

type CFStrictTransportSecurityConfig struct {
	Override               bool  `xml:"Override"`
	AccessControlMaxAgeSec int64 `xml:"AccessControlMaxAgeSec"`
	IncludeSubdomains      *bool `xml:"IncludeSubdomains,omitempty"`
	Preload                *bool `xml:"Preload,omitempty"`
}

type CFResponseHeadersPolicyServerTiming struct {
	Enabled      bool     `xml:"Enabled"`
	SamplingRate *float64 `xml:"SamplingRate,omitempty"`
}

type CFResponseHeadersPolicyCustomHeaders struct {
	Quantity int                      `xml:"Quantity"`
	Items    []CFResponseCustomHeader `xml:"Items>ResponseHeadersPolicyCustomHeader,omitempty"`
}

type CFResponseCustomHeader struct {
	Header   string `xml:"Header"`
	Value    string `xml:"Value"`
	Override bool   `xml:"Override"`
}

type CFResponseHeadersPolicyRemoveHeaders struct {
	Quantity int                      `xml:"Quantity"`
	Items    []CFResponseRemoveHeader `xml:"Items>ResponseHeadersPolicyRemoveHeader,omitempty"`
}

type CFResponseRemoveHeader struct {
	Header string `xml:"Header"`
}

type CFResponseHeadersPolicy struct {
	XMLName                     xml.Name                      `xml:"ResponseHeadersPolicy"`
	Xmlns                       string                        `xml:"xmlns,attr,omitempty"`
	Id                          string                        `xml:"Id"`
	LastModifiedTime            string                        `xml:"LastModifiedTime"`
	ResponseHeadersPolicyConfig CFResponseHeadersPolicyConfig `xml:"ResponseHeadersPolicyConfig"`
}

type CFResponseHeadersPolicySummary struct {
	Type                  string                  `xml:"Type"`
	ResponseHeadersPolicy CFResponseHeadersPolicy `xml:"ResponseHeadersPolicy"`
}

type CFResponseHeadersPolicyList struct {
	XMLName    xml.Name                         `xml:"ResponseHeadersPolicyList"`
	Xmlns      string                           `xml:"xmlns,attr,omitempty"`
	MaxItems   int                              `xml:"MaxItems"`
	Quantity   int                              `xml:"Quantity"`
	NextMarker string                           `xml:"NextMarker,omitempty"`
	Items      []CFResponseHeadersPolicySummary `xml:"Items>ResponseHeadersPolicySummary,omitempty"`
}

type cfStoredCachePolicy struct {
	Managed bool
	Policy  CFCachePolicy
	ETag    string
}

type cfStoredOriginRequestPolicy struct {
	Managed bool
	Policy  CFOriginRequestPolicy
	ETag    string
}

type cfStoredResponseHeadersPolicy struct {
	Managed bool
	Policy  CFResponseHeadersPolicy
	ETag    string
}

var (
	cfCachePolicies           sim.Store[cfStoredCachePolicy]
	cfOriginRequestPolicies   sim.Store[cfStoredOriginRequestPolicy]
	cfResponseHeadersPolicies sim.Store[cfStoredResponseHeadersPolicy]
)

func registerCloudFrontPolicies(srv *sim.Server) {
	cfCachePolicies = sim.MakeStore[cfStoredCachePolicy](srv.DB(), "cloudfront_cache_policies")
	cfOriginRequestPolicies = sim.MakeStore[cfStoredOriginRequestPolicy](srv.DB(), "cloudfront_origin_request_policies")
	cfResponseHeadersPolicies = sim.MakeStore[cfStoredResponseHeadersPolicy](srv.DB(), "cloudfront_response_headers_policies")
	seedCloudFrontManagedPolicies()

	mux := srv

	cachePolicyResource := cloudTrailRESTResource("AWS::CloudFront::CachePolicy", "id")
	originRequestPolicyResource := cloudTrailRESTResource("AWS::CloudFront::OriginRequestPolicy", "id")
	responseHeadersPolicyResource := cloudTrailRESTResource("AWS::CloudFront::ResponseHeadersPolicy", "id")
	mux.HandleFunc("POST /"+cfAPIVersion+"/cache-policy", cloudTrailRecordedREST("CreateCachePolicy", "cloudfront.amazonaws.com", nil, handleCFCreateCachePolicy))
	mux.HandleFunc("GET /"+cfAPIVersion+"/cache-policy", cloudTrailRecordedREST("ListCachePolicies", "cloudfront.amazonaws.com", nil, handleCFListCachePolicies))
	mux.HandleFunc("GET /"+cfAPIVersion+"/cache-policy/{id}", cloudTrailRecordedREST("GetCachePolicy", "cloudfront.amazonaws.com", cachePolicyResource, handleCFGetCachePolicy))
	mux.HandleFunc("GET /"+cfAPIVersion+"/cache-policy/{id}/config", cloudTrailRecordedREST("GetCachePolicyConfig", "cloudfront.amazonaws.com", cachePolicyResource, handleCFGetCachePolicyConfig))
	mux.HandleFunc("PUT /"+cfAPIVersion+"/cache-policy/{id}", cloudTrailRecordedREST("UpdateCachePolicy", "cloudfront.amazonaws.com", cachePolicyResource, handleCFUpdateCachePolicy))
	mux.HandleFunc("DELETE /"+cfAPIVersion+"/cache-policy/{id}", cloudTrailRecordedREST("DeleteCachePolicy", "cloudfront.amazonaws.com", cachePolicyResource, handleCFDeleteCachePolicy))

	mux.HandleFunc("POST /"+cfAPIVersion+"/origin-request-policy", cloudTrailRecordedREST("CreateOriginRequestPolicy", "cloudfront.amazonaws.com", nil, handleCFCreateORP))
	mux.HandleFunc("GET /"+cfAPIVersion+"/origin-request-policy", cloudTrailRecordedREST("ListOriginRequestPolicies", "cloudfront.amazonaws.com", nil, handleCFListORPs))
	mux.HandleFunc("GET /"+cfAPIVersion+"/origin-request-policy/{id}", cloudTrailRecordedREST("GetOriginRequestPolicy", "cloudfront.amazonaws.com", originRequestPolicyResource, handleCFGetORP))
	mux.HandleFunc("GET /"+cfAPIVersion+"/origin-request-policy/{id}/config", cloudTrailRecordedREST("GetOriginRequestPolicyConfig", "cloudfront.amazonaws.com", originRequestPolicyResource, handleCFGetORPConfig))
	mux.HandleFunc("PUT /"+cfAPIVersion+"/origin-request-policy/{id}", cloudTrailRecordedREST("UpdateOriginRequestPolicy", "cloudfront.amazonaws.com", originRequestPolicyResource, handleCFUpdateORP))
	mux.HandleFunc("DELETE /"+cfAPIVersion+"/origin-request-policy/{id}", cloudTrailRecordedREST("DeleteOriginRequestPolicy", "cloudfront.amazonaws.com", originRequestPolicyResource, handleCFDeleteORP))

	mux.HandleFunc("POST /"+cfAPIVersion+"/response-headers-policy", cloudTrailRecordedREST("CreateResponseHeadersPolicy", "cloudfront.amazonaws.com", nil, handleCFCreateRHP))
	mux.HandleFunc("GET /"+cfAPIVersion+"/response-headers-policy", cloudTrailRecordedREST("ListResponseHeadersPolicies", "cloudfront.amazonaws.com", nil, handleCFListRHPs))
	mux.HandleFunc("GET /"+cfAPIVersion+"/response-headers-policy/{id}", cloudTrailRecordedREST("GetResponseHeadersPolicy", "cloudfront.amazonaws.com", responseHeadersPolicyResource, handleCFGetRHP))
	mux.HandleFunc("GET /"+cfAPIVersion+"/response-headers-policy/{id}/config", cloudTrailRecordedREST("GetResponseHeadersPolicyConfig", "cloudfront.amazonaws.com", responseHeadersPolicyResource, handleCFGetRHPConfig))
	mux.HandleFunc("PUT /"+cfAPIVersion+"/response-headers-policy/{id}", cloudTrailRecordedREST("UpdateResponseHeadersPolicy", "cloudfront.amazonaws.com", responseHeadersPolicyResource, handleCFUpdateRHP))
	mux.HandleFunc("DELETE /"+cfAPIVersion+"/response-headers-policy/{id}", cloudTrailRecordedREST("DeleteResponseHeadersPolicy", "cloudfront.amazonaws.com", responseHeadersPolicyResource, handleCFDeleteRHP))
}

var handleCFCreateCachePolicy = cfCachePolicyResource.create

var handleCFGetCachePolicy = cfCachePolicyResource.get

var handleCFGetCachePolicyConfig = cfCachePolicyResource.getConfig

var handleCFUpdateCachePolicy = cfCachePolicyResource.update

var handleCFDeleteCachePolicy = cfCachePolicyResource.delete

var handleCFListCachePolicies = cfListHandler(&cfCachePolicies, cfPolicyTypeFilter[cfStoredCachePolicy], func(s cfStoredCachePolicy) string { return s.Policy.Id },
	func(stored cfStoredCachePolicy) CFCachePolicySummary {
		return CFCachePolicySummary{Type: cfPolicyType(stored.Managed), CachePolicy: stored.Policy}
	},
	func(p cfListPage[CFCachePolicySummary]) any {
		return CFCachePolicyList{Xmlns: cfNamespace, NextMarker: p.Next, MaxItems: p.MaxItems, Quantity: len(p.Items), Items: p.Items}
	})

var handleCFCreateORP = cfORPResource.create

var handleCFGetORP = cfORPResource.get

var handleCFGetORPConfig = cfORPResource.getConfig

var handleCFUpdateORP = cfORPResource.update

var handleCFDeleteORP = cfORPResource.delete

var handleCFListORPs = cfListHandler(&cfOriginRequestPolicies, cfPolicyTypeFilter[cfStoredOriginRequestPolicy], func(s cfStoredOriginRequestPolicy) string { return s.Policy.Id },
	func(stored cfStoredOriginRequestPolicy) CFOriginRequestPolicySummary {
		return CFOriginRequestPolicySummary{Type: cfPolicyType(stored.Managed), OriginRequestPolicy: stored.Policy}
	},
	func(p cfListPage[CFOriginRequestPolicySummary]) any {
		return CFOriginRequestPolicyList{Xmlns: cfNamespace, NextMarker: p.Next, MaxItems: p.MaxItems, Quantity: len(p.Items), Items: p.Items}
	})

var handleCFCreateRHP = cfRHPResource.create

var handleCFGetRHP = cfRHPResource.get

var handleCFGetRHPConfig = cfRHPResource.getConfig

var handleCFUpdateRHP = cfRHPResource.update

var handleCFDeleteRHP = cfRHPResource.delete

var handleCFListRHPs = cfListHandler(&cfResponseHeadersPolicies, cfPolicyTypeFilter[cfStoredResponseHeadersPolicy], func(s cfStoredResponseHeadersPolicy) string { return s.Policy.Id },
	func(stored cfStoredResponseHeadersPolicy) CFResponseHeadersPolicySummary {
		return CFResponseHeadersPolicySummary{Type: cfPolicyType(stored.Managed), ResponseHeadersPolicy: stored.Policy}
	},
	func(p cfListPage[CFResponseHeadersPolicySummary]) any {
		return CFResponseHeadersPolicyList{Xmlns: cfNamespace, NextMarker: p.Next, MaxItems: p.MaxItems, Quantity: len(p.Items), Items: p.Items}
	})

// cfPolicyTypeFilter reads a policy list's Type filter, managed or custom,
// and answers which policies it admits.
func cfPolicyTypeFilter[S any](w http.ResponseWriter, r *http.Request) (func(S) bool, bool) {
	kind := r.URL.Query().Get("Type")
	if kind != "" && kind != "managed" && kind != "custom" {
		cfWriteError(w, http.StatusBadRequest, "InvalidArgument", "Type must be managed or custom.")
		return nil, false
	}
	return func(s S) bool { return kind == "" || (kind == "managed") == cfIsManaged(&s) }, true
}

func (s *cfStoredCachePolicy) isManaged() bool { return s.Managed }

func (s *cfStoredOriginRequestPolicy) isManaged() bool { return s.Managed }

func (s *cfStoredResponseHeadersPolicy) isManaged() bool { return s.Managed }

func cfPolicyType(managed bool) string {
	if managed {
		return "managed"
	}
	return "custom"
}
