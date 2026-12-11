package main

// The managed policies follow the vendored pages
// cloudfront-managed-cache-policies, cloudfront-managed-origin-request-policies
// and cloudfront-managed-response-headers-policies, under the IDs they publish.
// The API names them with the Managed- prefix the vendored Terraform data
// source pages give, which UseOriginCacheControlHeaders and
// UseOriginCacheControlHeaders-QueryStrings lack.

func cfNames(items ...string) *CFHeaders {
	return &CFHeaders{Quantity: len(items), Items: items}
}

func cfManagedCachePolicy(name string, minTTL, defaultTTL, maxTTL int64, gzip, brotli bool, headers []string, cookies, queryStrings string, queryKeys ...string) CFCachePolicyConfig {
	params := &CFCacheParametersInCacheKeyAndForwardedToOrigin{
		EnableAcceptEncodingGzip: &gzip, EnableAcceptEncodingBrotli: &brotli,
		HeadersConfig:      CFCachePolicyHeadersConfig{HeaderBehavior: "none"},
		CookiesConfig:      CFCachePolicyCookiesConfig{CookieBehavior: cookies},
		QueryStringsConfig: CFCachePolicyQueryStringsConfig{QueryStringBehavior: queryStrings},
	}
	if len(headers) > 0 {
		params.HeadersConfig = CFCachePolicyHeadersConfig{HeaderBehavior: "whitelist", Headers: cfNames(headers...)}
	}
	if len(queryKeys) > 0 {
		params.QueryStringsConfig.QueryStrings = &CFQSKeys{Quantity: len(queryKeys), Items: queryKeys}
	}
	return CFCachePolicyConfig{Name: name, MinTTL: minTTL, DefaultTTL: &defaultTTL, MaxTTL: &maxTTL, ParametersInCacheKeyAndForwardedToOrigin: params}
}

var cfOriginOverrideHeaders = []string{"Host", "Origin", "X-HTTP-Method-Override", "X-HTTP-Method", "X-Method-Override"}

var cfManagedCachePolicies = map[string]CFCachePolicyConfig{
	"2e54312d-136d-493c-8eb9-b001f22f67d2": cfManagedCachePolicy("Managed-Amplify", 2, 2, 600, true, true, []string{"Authorization", "CloudFront-Viewer-Country", "Host"}, "all", "all"),
	"4135ea2d-6df8-44a3-9df3-4b5a84be39ad": cfManagedCachePolicy("Managed-CachingDisabled", 0, 0, 0, false, false, nil, "none", "none"),
	"658327ea-f89d-4fab-a63d-7e88639e58f6": cfManagedCachePolicy("Managed-CachingOptimized", 1, 86400, 31536000, true, true, nil, "none", "none"),
	"b2884449-e4de-46a7-ac36-70bc7f1ddd6d": cfManagedCachePolicy("Managed-CachingOptimizedForUncompressedObjects", 1, 86400, 31536000, false, false, nil, "none", "none"),
	"08627262-05a9-4f76-9ded-b50ca2e3a84f": cfManagedCachePolicy("Managed-Elemental-MediaPackage", 0, 86400, 31536000, true, false, []string{"Origin"}, "none", "whitelist", "aws.manifestfilter", "start", "end", "m"),
	"83da9c7e-98b4-4e11-a168-04f0df8e2c65": cfManagedCachePolicy("UseOriginCacheControlHeaders", 0, 0, 31536000, true, true, cfOriginOverrideHeaders, "all", "none"),
	"4cc15a8a-d715-48a4-82b8-cc0b614638fe": cfManagedCachePolicy("UseOriginCacheControlHeaders-QueryStrings", 0, 0, 31536000, true, true, cfOriginOverrideHeaders, "all", "all"),
}

func cfManagedOriginRequestPolicy(name, headerBehavior string, headers []string, cookies, queryStrings string) CFOriginRequestPolicyConfig {
	cfg := CFOriginRequestPolicyConfig{
		Name:               name,
		HeadersConfig:      CFOriginRequestPolicyHeadersConfig{HeaderBehavior: headerBehavior},
		CookiesConfig:      CFOriginRequestPolicyCookiesConfig{CookieBehavior: cookies},
		QueryStringsConfig: CFOriginRequestPolicyQueryStringsConfig{QueryStringBehavior: queryStrings},
	}
	if len(headers) > 0 {
		cfg.HeadersConfig.Headers = cfNames(headers...)
	}
	return cfg
}

var cfManagedOriginRequestPolicies = map[string]CFOriginRequestPolicyConfig{
	"216adef6-5c7f-47e4-b989-5492eafa07d3": cfManagedOriginRequestPolicy("Managed-AllViewer", "allViewer", nil, "all", "all"),
	"33f36d7e-f396-46d9-90e0-52428a34d9dc": cfManagedOriginRequestPolicy("Managed-AllViewerAndCloudFrontHeaders-2022-06", "allViewerAndWhitelistCloudFront", []string{
		"CloudFront-Forwarded-Proto", "CloudFront-Is-Android-Viewer", "CloudFront-Is-Desktop-Viewer", "CloudFront-Is-IOS-Viewer",
		"CloudFront-Is-Mobile-Viewer", "CloudFront-Is-SmartTV-Viewer", "CloudFront-Is-Tablet-Viewer", "CloudFront-Viewer-Address",
		"CloudFront-Viewer-ASN", "CloudFront-Viewer-City", "CloudFront-Viewer-Country", "CloudFront-Viewer-Country-Name",
		"CloudFront-Viewer-Country-Region", "CloudFront-Viewer-Country-Region-Name", "CloudFront-Viewer-Http-Version",
		"CloudFront-Viewer-Latitude", "CloudFront-Viewer-Longitude", "CloudFront-Viewer-Metro-Code", "CloudFront-Viewer-Postal-Code",
		"CloudFront-Viewer-Time-Zone", "CloudFront-Viewer-TLS",
	}, "all", "all"),
	"b689b0a8-53d0-40ab-baf2-68738e2966ac": cfManagedOriginRequestPolicy("Managed-AllViewerExceptHostHeader", "allExcept", []string{"Host"}, "all", "all"),
	"59781a5b-3903-41f3-afcb-af62929ccde1": cfManagedOriginRequestPolicy("Managed-CORS-CustomOrigin", "whitelist", []string{"Origin"}, "none", "none"),
	"88a5eaf4-2fd4-4709-b370-b4c650ea3fcf": cfManagedOriginRequestPolicy("Managed-CORS-S3Origin", "whitelist", []string{"Origin", "Access-Control-Request-Headers", "Access-Control-Request-Method"}, "none", "none"),
	"775133bc-15f2-49f9-abea-afb2e0bf67d2": cfManagedOriginRequestPolicy("Managed-Elemental-MediaTailor-PersonalizedManifests", "whitelist", []string{
		"Origin", "Access-Control-Request-Headers", "Access-Control-Request-Method", "User-Agent", "X-Forwarded-For",
	}, "none", "all"),
	"bf0718e1-ba1e-49d1-88b1-f726733018ae": cfManagedOriginRequestPolicy("Managed-HostHeaderOnly", "whitelist", []string{"Host"}, "none", "none"),
	"acba4595-bd28-49b8-b9fe-13317c0390fa": cfManagedOriginRequestPolicy("Managed-UserAgentRefererHeaders", "whitelist", []string{"User-Agent", "Referer"}, "none", "none"),
}

func cfManagedCors(preflight bool) *CFResponseHeadersPolicyCorsConfig {
	cors := &CFResponseHeadersPolicyCorsConfig{
		AccessControlAllowHeaders: CFResponseHeadersAllowHeaders{Quantity: 1, Items: []string{"*"}},
		AccessControlAllowMethods: CFResponseHeadersAllowMethods{Quantity: 1, Items: []string{"ALL"}},
		AccessControlAllowOrigins: CFResponseHeadersAllowOrigins{Quantity: 1, Items: []string{"*"}},
	}
	if preflight {
		methods := []string{"DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"}
		cors.AccessControlAllowMethods = CFResponseHeadersAllowMethods{Quantity: len(methods), Items: methods}
		cors.AccessControlExposeHeaders = &CFResponseHeadersExposeHeaders{Quantity: 1, Items: []string{"*"}}
	}
	return cors
}

func cfManagedSecurityHeaders() *CFResponseHeadersPolicySecurityHeaders {
	modeBlock := true
	return &CFResponseHeadersPolicySecurityHeaders{
		ReferrerPolicy:          &CFReferrerPolicyConfig{ReferrerPolicy: "strict-origin-when-cross-origin"},
		StrictTransportSecurity: &CFStrictTransportSecurityConfig{AccessControlMaxAgeSec: 31536000},
		ContentTypeOptions:      &CFContentTypeOptionsConfig{Override: true},
		FrameOptions:            &CFFrameOptionsConfig{FrameOption: "SAMEORIGIN"},
		XSSProtection:           &CFXSSProtectionConfig{Protection: true, ModeBlock: &modeBlock},
	}
}

var cfManagedResponseHeadersPolicies = map[string]CFResponseHeadersPolicyConfig{
	"e61eb60c-9c35-4d20-a928-2b84e02af89c": {Name: "Managed-CORS-and-SecurityHeadersPolicy", CorsConfig: cfManagedCors(false), SecurityHeadersConfig: cfManagedSecurityHeaders()},
	"5cc3b908-e619-4b99-88e5-2cf7f45965bd": {Name: "Managed-CORS-With-Preflight", CorsConfig: cfManagedCors(true)},
	"eaab4381-ed33-4a86-88ca-d9558dc6cd63": {Name: "Managed-CORS-with-preflight-and-SecurityHeadersPolicy", CorsConfig: cfManagedCors(true), SecurityHeadersConfig: cfManagedSecurityHeaders()},
	"67f7725c-6f97-4210-82d7-5512b31e9d03": {Name: "Managed-SecurityHeadersPolicy", SecurityHeadersConfig: cfManagedSecurityHeaders()},
	"60669652-455b-4ae9-85a4-c4c02393f86c": {Name: "Managed-SimpleCORS", CorsConfig: cfManagedCors(false)},
}

// seedCloudFrontManagedPolicies stores each managed policy the stores lack,
// so a persistent simulator keeps the LastModifiedTime and ETag it first
// gave them.
func seedCloudFrontManagedPolicies() {
	for id, cfg := range cfManagedCachePolicies {
		if _, ok := cfCachePolicies.Get(id); !ok {
			cfCachePolicies.Put(id, cfStoredCachePolicy{Managed: true, ETag: cfETag(),
				Policy: CFCachePolicy{Xmlns: cfNamespace, Id: id, LastModifiedTime: cfNowISO(), CachePolicyConfig: cfg}})
		}
	}
	for id, cfg := range cfManagedOriginRequestPolicies {
		if _, ok := cfOriginRequestPolicies.Get(id); !ok {
			cfOriginRequestPolicies.Put(id, cfStoredOriginRequestPolicy{Managed: true, ETag: cfETag(),
				Policy: CFOriginRequestPolicy{Xmlns: cfNamespace, Id: id, LastModifiedTime: cfNowISO(), OriginRequestPolicyConfig: cfg}})
		}
	}
	for id, cfg := range cfManagedResponseHeadersPolicies {
		if _, ok := cfResponseHeadersPolicies.Get(id); !ok {
			cfResponseHeadersPolicies.Put(id, cfStoredResponseHeadersPolicy{Managed: true, ETag: cfETag(),
				Policy: CFResponseHeadersPolicy{Xmlns: cfNamespace, Id: id, LastModifiedTime: cfNowISO(), ResponseHeadersPolicyConfig: cfg}})
		}
	}
}
