package aws_cli_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The aws CLI speaks JSON to the user and restXml on the CloudFront wire.

func cfExtras3DistConfig(caller string) string {
	return fmt.Sprintf(`{
		"CallerReference":"%s",
		"Comment":"cli extras3",
		"Enabled":true,
		"Origins":{"Quantity":1,"Items":[{"Id":"o1","DomainName":"example.com","CustomOriginConfig":{"HTTPPort":80,"HTTPSPort":443,"OriginProtocolPolicy":"http-only","OriginSslProtocols":{"Quantity":1,"Items":["TLSv1.2"]}}}]},
		"DefaultCacheBehavior":{"TargetOriginId":"o1","ViewerProtocolPolicy":"allow-all","ForwardedValues":{"QueryString":false,"Cookies":{"Forward":"none"}},"MinTTL":0},
		"ViewerCertificate":{"CloudFrontDefaultCertificate":true},
		"Restrictions":{"GeoRestriction":{"RestrictionType":"none","Quantity":0}}
	}`, caller)
}

// cfCreateReferencingDistributionCLI creates a distribution whose config
// carries the given origins and extra top-level members, and registers its
// cleanup.
// The AWS managed policies every account holds.
const (
	cfManagedCachingOptimizedCLI = "658327ea-f89d-4fab-a63d-7e88639e58f6"
	cfManagedCORSS3OriginCLI     = "88a5eaf4-2fd4-4709-b370-b4c650ea3fcf"
	cfManagedSimpleCORSCLI       = "60669652-455b-4ae9-85a4-c4c02393f86c"
)

// cfCreateKeyGroupCLI creates a key group over a new public key and removes
// both when the test ends.
func cfCreateKeyGroupCLI(t *testing.T, name string) string {
	t.Helper()
	pem := "-----BEGIN PUBLIC KEY-----\n" + base64.StdEncoding.EncodeToString([]byte(name)) + "\n-----END PUBLIC KEY-----\n"
	var pk struct {
		PublicKey struct{ Id string }
	}
	parseJSON(t, runCLI(t, awsCLI("cloudfront", "create-public-key", "--output", "json", "--public-key-config",
		fmt.Sprintf(`{"CallerReference":%q,"Name":%q,"EncodedKey":%q}`, name, name, pem))), &pk)
	var kg struct {
		KeyGroup struct{ Id string }
	}
	parseJSON(t, runCLI(t, awsCLI("cloudfront", "create-key-group", "--output", "json", "--key-group-config",
		fmt.Sprintf(`{"Name":%q,"Items":[%q]}`, name, pk.PublicKey.Id))), &kg)
	t.Cleanup(func() {
		var etag struct{ ETag string }
		if json.Unmarshal([]byte(runCLIIgnoreErr(awsCLI("cloudfront", "get-key-group", "--id", kg.KeyGroup.Id, "--output", "json"))), &etag) == nil && etag.ETag != "" {
			runCLIIgnore(awsCLI("cloudfront", "delete-key-group", "--id", kg.KeyGroup.Id, "--if-match", etag.ETag))
		}
		etag.ETag = ""
		if json.Unmarshal([]byte(runCLIIgnoreErr(awsCLI("cloudfront", "get-public-key", "--id", pk.PublicKey.Id, "--output", "json"))), &etag) == nil && etag.ETag != "" {
			runCLIIgnore(awsCLI("cloudfront", "delete-public-key", "--id", pk.PublicKey.Id, "--if-match", etag.ETag))
		}
	})
	return kg.KeyGroup.Id
}

func cfCreateReferencingDistributionCLI(t *testing.T, origins, extra string) string {
	t.Helper()
	conf := fmt.Sprintf(`{
		"CallerReference":"cli-ref-%s",
		"Comment":"cli referencing",
		"Enabled":true,
		"Origins":{"Quantity":1,"Items":[%s]},
		"DefaultCacheBehavior":{"TargetOriginId":"o1","ViewerProtocolPolicy":"https-only","CachePolicyId":"`+cfManagedCachingOptimizedCLI+`"},
		"ViewerCertificate":{"CloudFrontDefaultCertificate":true},
		"Restrictions":{"GeoRestriction":{"RestrictionType":"none","Quantity":0}}%s
	}`, time.Now().Format("150405.000000000"), origins, extra)
	out := runCLI(t, awsCLI("cloudfront", "create-distribution", "--distribution-config", conf, "--output", "json"))
	var create struct {
		Distribution struct {
			Id string `json:"Id"`
		} `json:"Distribution"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &create))
	require.NotEmpty(t, create.Distribution.Id)
	t.Cleanup(func() { cfExtras3DeleteDistributionCLI(create.Distribution.Id) })
	return create.Distribution.Id
}

const cfCustomOriginCLI = `{"Id":"o1","DomainName":"example.com","CustomOriginConfig":{"HTTPPort":80,"HTTPSPort":443,"OriginProtocolPolicy":"http-only","OriginSslProtocols":{"Quantity":1,"Items":["TLSv1.2"]}}}`

// cfExtras3CreateDistributionCLI creates a distribution and registers a
// cleanup that disables, then deletes it.
func cfExtras3CreateDistributionCLI(t *testing.T) (string, string) {
	t.Helper()
	caller := "cli-extras3-" + time.Now().Format("150405.000000000")
	out := runCLI(t, awsCLI("cloudfront", "create-distribution",
		"--distribution-config", cfExtras3DistConfig(caller), "--output", "json"))
	var create struct {
		Distribution struct {
			Id string `json:"Id"`
		} `json:"Distribution"`
		ETag string `json:"ETag"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &create))
	id := create.Distribution.Id
	require.NotEmpty(t, id)
	t.Cleanup(func() { cfExtras3DeleteDistributionCLI(id) })
	return id, create.ETag
}

// cfExtras3DeleteDistributionCLI ignores errors: teardown tolerates a
// distribution already gone.
func cfExtras3DeleteDistributionCLI(id string) {
	g := runCLIIgnoreErr(awsCLI("cloudfront", "get-distribution", "--id", id, "--output", "json"))
	var gr struct {
		Distribution struct {
			DistributionConfig json.RawMessage `json:"DistributionConfig"`
		} `json:"Distribution"`
		ETag string `json:"ETag"`
	}
	if json.Unmarshal([]byte(g), &gr) != nil || gr.ETag == "" {
		return
	}
	var cfg map[string]any
	if json.Unmarshal(gr.Distribution.DistributionConfig, &cfg) != nil {
		return
	}
	cfg["Enabled"] = false
	cfgJSON, _ := json.Marshal(cfg)
	u := runCLIIgnoreErr(awsCLI("cloudfront", "update-distribution", "--id", id,
		"--if-match", gr.ETag, "--distribution-config", string(cfgJSON), "--output", "json"))
	var ur struct {
		ETag string `json:"ETag"`
	}
	if json.Unmarshal([]byte(u), &ur) == nil && ur.ETag != "" {
		runCLIIgnore(awsCLI("cloudfront", "delete-distribution", "--id", id, "--if-match", ur.ETag))
	}
}

func TestCloudFrontCopyAndStagingCLI(t *testing.T) {
	t.Parallel()
	id, etag := cfExtras3CreateDistributionCLI(t)

	out := runCLI(t, awsCLI("cloudfront", "copy-distribution",
		"--primary-distribution-id", id, "--if-match", etag,
		"--caller-reference", "cli-copy-"+time.Now().Format("150405.000000000"),
		"--staging", "--output", "json"))
	var cp struct {
		Distribution struct {
			Id string `json:"Id"`
		} `json:"Distribution"`
		ETag string `json:"ETag"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &cp))
	stagingID := cp.Distribution.Id
	require.NotEmpty(t, stagingID)
	t.Cleanup(func() { cfExtras3DeleteDistributionCLI(stagingID) })

	g := runCLI(t, awsCLI("cloudfront", "get-distribution", "--id", id, "--output", "json"))
	var gr struct {
		ETag string `json:"ETag"`
	}
	require.NoError(t, json.Unmarshal([]byte(g), &gr))
	pr := runCLI(t, awsCLI("cloudfront", "update-distribution-with-staging-config",
		"--id", id, "--staging-distribution-id", stagingID, "--if-match", gr.ETag, "--output", "json"))
	var prr struct {
		Distribution struct {
			Id string `json:"Id"`
		} `json:"Distribution"`
	}
	require.NoError(t, json.Unmarshal([]byte(pr), &prr))
	require.Equal(t, id, prr.Distribution.Id)
}

// TestCloudFrontDistributionTenantCLI covers the distribution-tenant CRUD,
// by-domain lookup, list, WebACL associate and disassociate, the tenant
// invalidation trio and get-managed-certificate-details.
func TestCloudFrontDistributionTenantCLI(t *testing.T) {
	t.Parallel()
	distID, _ := cfExtras3CreateDistributionCLI(t)
	domain := "cli-tenant-" + time.Now().Format("150405") + ".example.com"

	out := runCLI(t, awsCLI("cloudfront", "create-distribution-tenant",
		"--distribution-id", distID,
		"--name", "cli-tenant-"+time.Now().Format("150405"),
		"--domains", fmt.Sprintf(`[{"Domain":"%s"}]`, domain),
		"--output", "json"))
	var create struct {
		DistributionTenant struct {
			Id string `json:"Id"`
		} `json:"DistributionTenant"`
		ETag string `json:"ETag"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &create))
	tenantID := create.DistributionTenant.Id
	require.NotEmpty(t, tenantID)
	etag := create.ETag
	t.Cleanup(func() {
		g := runCLIIgnoreErr(awsCLI("cloudfront", "get-distribution-tenant", "--identifier", tenantID, "--output", "json"))
		var gr struct {
			ETag string `json:"ETag"`
		}
		if json.Unmarshal([]byte(g), &gr) == nil && gr.ETag != "" {
			runCLIIgnore(awsCLI("cloudfront", "delete-distribution-tenant", "--id", tenantID, "--if-match", gr.ETag))
		}
	})

	runCLI(t, awsCLI("cloudfront", "get-distribution-tenant", "--identifier", tenantID, "--output", "json"))

	bd := runCLI(t, awsCLI("cloudfront", "get-distribution-tenant-by-domain", "--domain", domain, "--output", "json"))
	var bdr struct {
		DistributionTenant struct {
			Id string `json:"Id"`
		} `json:"DistributionTenant"`
	}
	require.NoError(t, json.Unmarshal([]byte(bd), &bdr))
	require.Equal(t, tenantID, bdr.DistributionTenant.Id)

	u := runCLI(t, awsCLI("cloudfront", "update-distribution-tenant",
		"--id", tenantID, "--if-match", etag, "--no-enabled", "--output", "json"))
	var ur struct {
		ETag string `json:"ETag"`
	}
	require.NoError(t, json.Unmarshal([]byte(u), &ur))
	etag = ur.ETag

	lt := runCLI(t, awsCLI("cloudfront", "list-distribution-tenants", "--output", "json"))
	var ltr struct {
		DistributionTenantList []cfIDItem `json:"DistributionTenantList"`
	}
	require.NoError(t, json.Unmarshal([]byte(lt), &ltr))
	require.True(t, cfExtras2Contains(ltr.DistributionTenantList, tenantID))

	webACL := "arn:aws:wafv2:us-east-1:111122223333:global/webacl/t-" + time.Now().Format("150405.000000000") + "/abc"
	tenantsByWebACL := func() []cfIDItem {
		t.Helper()
		var out struct {
			DistributionTenantList []cfIDItem `json:"DistributionTenantList"`
		}
		require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI("cloudfront", "list-distribution-tenants-by-customization",
			"--web-acl-arn", webACL, "--output", "json"))), &out))
		return out.DistributionTenantList
	}
	require.Empty(t, tenantsByWebACL(), "no tenant overrides the web ACL yet")

	aw := runCLI(t, awsCLI("cloudfront", "associate-distribution-tenant-web-acl",
		"--id", tenantID, "--web-acl-arn", webACL,
		"--if-match", etag, "--output", "json"))
	var awr struct {
		ETag string `json:"ETag"`
	}
	require.NoError(t, json.Unmarshal([]byte(aw), &awr))
	require.True(t, cfExtras2Contains(tenantsByWebACL(), tenantID), "the associated web ACL overrides the tenant's")

	dw := runCLI(t, awsCLI("cloudfront", "disassociate-distribution-tenant-web-acl",
		"--id", tenantID, "--if-match", awr.ETag, "--output", "json"))
	var dwr struct {
		Id string `json:"Id"`
	}
	require.NoError(t, json.Unmarshal([]byte(dw), &dwr))
	require.Equal(t, tenantID, dwr.Id)
	require.Empty(t, tenantsByWebACL(), "disassociating ends the override")

	ci := runCLI(t, awsCLI("cloudfront", "create-invalidation-for-distribution-tenant",
		"--id", tenantID,
		"--invalidation-batch", fmt.Sprintf(`{"CallerReference":"cli-inv-%s","Paths":{"Quantity":1,"Items":["/*"]}}`, time.Now().Format("150405.000000")),
		"--output", "json"))
	var cir struct {
		Invalidation struct {
			Id string `json:"Id"`
		} `json:"Invalidation"`
	}
	require.NoError(t, json.Unmarshal([]byte(ci), &cir))
	invID := cir.Invalidation.Id
	require.NotEmpty(t, invID)

	gi := runCLI(t, awsCLI("cloudfront", "get-invalidation-for-distribution-tenant",
		"--distribution-tenant-id", tenantID, "--id", invID, "--output", "json"))
	var gir struct {
		Invalidation struct {
			Id string `json:"Id"`
		} `json:"Invalidation"`
	}
	require.NoError(t, json.Unmarshal([]byte(gi), &gir))
	require.Equal(t, invID, gir.Invalidation.Id)

	runCLI(t, awsCLI("cloudfront", "list-invalidations-for-distribution-tenant", "--id", tenantID, "--output", "json"))

	runCLI(t, awsCLI("cloudfront", "get-managed-certificate-details", "--identifier", tenantID, "--output", "json"))
}

func TestCloudFrontConnectionGroupCLI(t *testing.T) {
	t.Parallel()
	out := runCLI(t, awsCLI("cloudfront", "create-connection-group",
		"--name", "cli-cg-"+time.Now().Format("150405.000"), "--enabled", "--output", "json"))
	var create struct {
		ConnectionGroup struct {
			Id              string `json:"Id"`
			RoutingEndpoint string `json:"RoutingEndpoint"`
		} `json:"ConnectionGroup"`
		ETag string `json:"ETag"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &create))
	id := create.ConnectionGroup.Id
	require.NotEmpty(t, id)
	etag := create.ETag
	endpoint := create.ConnectionGroup.RoutingEndpoint
	t.Cleanup(func() {
		g := runCLIIgnoreErr(awsCLI("cloudfront", "get-connection-group", "--identifier", id, "--output", "json"))
		var gr struct {
			ETag string `json:"ETag"`
		}
		if json.Unmarshal([]byte(g), &gr) == nil && gr.ETag != "" {
			runCLIIgnore(awsCLI("cloudfront", "delete-connection-group", "--id", id, "--if-match", gr.ETag))
		}
	})

	runCLI(t, awsCLI("cloudfront", "get-connection-group", "--identifier", id, "--output", "json"))

	be := runCLI(t, awsCLI("cloudfront", "get-connection-group-by-routing-endpoint",
		"--routing-endpoint", endpoint, "--output", "json"))
	var ber struct {
		ConnectionGroup struct {
			Id string `json:"Id"`
		} `json:"ConnectionGroup"`
	}
	require.NoError(t, json.Unmarshal([]byte(be), &ber))
	require.Equal(t, id, ber.ConnectionGroup.Id)

	runCLI(t, awsCLI("cloudfront", "update-connection-group",
		"--id", id, "--if-match", etag, "--ipv6-enabled", "--output", "json"))

	lc := runCLI(t, awsCLI("cloudfront", "list-connection-groups", "--output", "json"))
	var lcr struct {
		ConnectionGroups []cfIDItem `json:"ConnectionGroups"`
	}
	require.NoError(t, json.Unmarshal([]byte(lc), &lcr))
	require.True(t, cfExtras2Contains(lcr.ConnectionGroups, id))
}

func TestCloudFrontTrustStoreCLI(t *testing.T) {
	t.Parallel()
	bundle := `{"CaCertificatesBundleS3Location":{"Bucket":"my-bucket","Key":"ca-bundle.pem","Region":"us-east-1"}}`
	out := runCLI(t, awsCLI("cloudfront", "create-trust-store",
		"--name", "cli-ts-"+time.Now().Format("150405.000"),
		"--ca-certificates-bundle-source", bundle, "--output", "json"))
	var create struct {
		TrustStore struct {
			Id string `json:"Id"`
		} `json:"TrustStore"`
		ETag string `json:"ETag"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &create))
	id := create.TrustStore.Id
	require.NotEmpty(t, id)
	etag := create.ETag
	t.Cleanup(func() {
		g := runCLIIgnoreErr(awsCLI("cloudfront", "get-trust-store", "--identifier", id, "--output", "json"))
		var gr struct {
			ETag string `json:"ETag"`
		}
		if json.Unmarshal([]byte(g), &gr) == nil && gr.ETag != "" {
			runCLIIgnore(awsCLI("cloudfront", "delete-trust-store", "--id", id, "--if-match", gr.ETag))
		}
	})

	runCLI(t, awsCLI("cloudfront", "get-trust-store", "--identifier", id, "--output", "json"))

	bundle2 := `{"CaCertificatesBundleS3Location":{"Bucket":"my-bucket","Key":"ca-bundle-2.pem","Region":"us-east-1"}}`
	runCLI(t, awsCLI("cloudfront", "update-trust-store",
		"--id", id, "--if-match", etag, "--ca-certificates-bundle-source", bundle2, "--output", "json"))

	ls := runCLI(t, awsCLI("cloudfront", "list-trust-stores", "--output", "json"))
	var lsr struct {
		TrustStoreList []cfIDItem `json:"TrustStoreList"`
	}
	require.NoError(t, json.Unmarshal([]byte(ls), &lsr))
	require.True(t, cfExtras2Contains(lsr.TrustStoreList, id))

	distID := cfCreateReferencingDistributionCLI(t, cfCustomOriginCLI,
		fmt.Sprintf(`,"ViewerMtlsConfig":{"Mode":"required","TrustStoreConfig":{"TrustStoreId":"%s"}}`, id))
	require.Equal(t, []string{distID}, cfDistributionSummaryIDsCLI(t, "cloudfront", "list-distributions-by-trust-store",
		"--trust-store-identifier", id, "--output", "json"))
}

func TestCloudFrontResourcePolicyCLI(t *testing.T) {
	t.Parallel()
	arn := "arn:aws:cloudfront::111122223333:distribution-tenant/DT" + time.Now().Format("150405")
	doc := `{"Version":"2012-10-17","Statement":[]}`

	pp := runCLI(t, awsCLI("cloudfront", "put-resource-policy",
		"--resource-arn", arn, "--policy-document", doc, "--output", "json"))
	var ppr struct {
		ResourceArn string `json:"ResourceArn"`
	}
	require.NoError(t, json.Unmarshal([]byte(pp), &ppr))
	require.Equal(t, arn, ppr.ResourceArn)

	gp := runCLI(t, awsCLI("cloudfront", "get-resource-policy", "--resource-arn", arn, "--output", "json"))
	var gpr struct {
		PolicyDocument string `json:"PolicyDocument"`
	}
	require.NoError(t, json.Unmarshal([]byte(gp), &gpr))
	require.Equal(t, doc, gpr.PolicyDocument)

	runCLI(t, awsCLI("cloudfront", "delete-resource-policy", "--resource-arn", arn))
}

// TestCloudFrontWebACLAndAliasCLI covers distribution WebACL associate and
// disassociate, associate-alias, list-conflicting-aliases,
// list-domain-conflicts, update-domain-association and
// verify-dns-configuration.
func TestCloudFrontWebACLAndAliasCLI(t *testing.T) {
	t.Parallel()
	id, etag := cfExtras3CreateDistributionCLI(t)

	aw := runCLI(t, awsCLI("cloudfront", "associate-distribution-web-acl",
		"--id", id, "--web-acl-arn", "arn:aws:wafv2:us-east-1:111122223333:global/webacl/d/abc",
		"--if-match", etag, "--output", "json"))
	var awr struct {
		Id   string `json:"Id"`
		ETag string `json:"ETag"`
	}
	require.NoError(t, json.Unmarshal([]byte(aw), &awr))
	require.Equal(t, id, awr.Id)

	dw := runCLI(t, awsCLI("cloudfront", "disassociate-distribution-web-acl",
		"--id", id, "--if-match", awr.ETag, "--output", "json"))
	var dwr struct {
		Id string `json:"Id"`
	}
	require.NoError(t, json.Unmarshal([]byte(dw), &dwr))
	require.Equal(t, id, dwr.Id)

	alias := "cli-alias-" + time.Now().Format("150405") + ".example.com"
	runCLI(t, awsCLI("cloudfront", "associate-alias", "--target-distribution-id", id, "--alias", alias))

	other, _ := cfExtras3CreateDistributionCLI(t)
	runCLI(t, awsCLI("cloudfront", "list-conflicting-aliases",
		"--distribution-id", other, "--alias", alias, "--output", "json"))

	runCLI(t, awsCLI("cloudfront", "list-domain-conflicts",
		"--domain", alias,
		"--domain-control-validation-resource", fmt.Sprintf(`{"DistributionId":"%s"}`, id),
		"--output", "json"))

	uda := runCLI(t, awsCLI("cloudfront", "update-domain-association",
		"--domain", alias,
		"--target-resource", fmt.Sprintf(`{"DistributionId":"%s"}`, id),
		"--output", "json"))
	var udar struct {
		Domain string `json:"Domain"`
	}
	require.NoError(t, json.Unmarshal([]byte(uda), &udar))
	require.Equal(t, alias, udar.Domain)

	runCLI(t, awsCLI("cloudfront", "verify-dns-configuration",
		"--identifier", id, "--domain", alias, "--output", "json"))
}

// TestCloudFrontListDistributionsByResourceCLI asserts each ListDistributionsBy*
// projection against a distribution that carries the resource and against an
// identifier none carries, so a projection that ignores its filter fails one
// arm or the other.
func TestCloudFrontListDistributionsByResourceCLI(t *testing.T) {
	t.Parallel()
	stamp := time.Now().Format("150405.000000000")
	cachePolicy := cfManagedCachingOptimizedCLI
	originPolicy := cfManagedCORSS3OriginCLI
	headersPolicy := cfManagedSimpleCORSCLI
	keyGroup := cfCreateKeyGroupCLI(t, "cli-by-resource-"+stamp)
	anycastIPList := "aipl-" + stamp
	webACL := "arn:aws:wafv2:us-east-1:000000000000:global/webacl/cli-" + stamp + "/1"
	distributionConf := fmt.Sprintf(`{
		"CallerReference":"cli-extras3-byresource-%s",
		"Comment":"cli extras3 by-resource",
		"Enabled":true,
		"AnycastIpListId":"%s",
		"ConnectionMode":"tenant-only",
		"WebACLId":"%s",
		"Origins":{"Quantity":1,"Items":[{"Id":"o1","DomainName":"example.com","CustomOriginConfig":{"HTTPPort":80,"HTTPSPort":443,"OriginProtocolPolicy":"http-only","OriginSslProtocols":{"Quantity":1,"Items":["TLSv1.2"]}}}]},
		"DefaultCacheBehavior":{"TargetOriginId":"o1","ViewerProtocolPolicy":"allow-all","CachePolicyId":"%s","OriginRequestPolicyId":"%s","ResponseHeadersPolicyId":"%s","TrustedKeyGroups":{"Enabled":true,"Quantity":1,"Items":["%s"]}},
		"ViewerCertificate":{"CloudFrontDefaultCertificate":true},
		"Restrictions":{"GeoRestriction":{"RestrictionType":"none","Quantity":0}}
	}`, stamp, anycastIPList, webACL, cachePolicy, originPolicy, headersPolicy, keyGroup)

	out := runCLI(t, awsCLI("cloudfront", "create-distribution",
		"--distribution-config", distributionConf, "--output", "json"))
	var create struct {
		Distribution struct {
			Id string `json:"Id"`
		} `json:"Distribution"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &create))
	id := create.Distribution.Id
	require.NotEmpty(t, id)
	t.Cleanup(func() { cfExtras3DeleteDistributionCLI(id) })

	for _, projection := range []struct {
		name      string
		command   string
		flag      string
		matching  string
		unrelated string
	}{
		{"cache policy", "list-distributions-by-cache-policy-id", "--cache-policy-id", cachePolicy, "cp-unrelated-" + stamp},
		{"origin request policy", "list-distributions-by-origin-request-policy-id", "--origin-request-policy-id", originPolicy, "orp-unrelated-" + stamp},
		{"response headers policy", "list-distributions-by-response-headers-policy-id", "--response-headers-policy-id", headersPolicy, "rhp-unrelated-" + stamp},
		{"key group", "list-distributions-by-key-group", "--key-group-id", keyGroup, "kg-unrelated-" + stamp},
	} {
		matched := cfDistributionIDsCLI(t, "cloudfront", projection.command, projection.flag, projection.matching, "--output", "json")
		require.Containsf(t, matched, id, "the distribution carrying this %s must be projected onto it", projection.name)
		unrelated := cfDistributionIDsCLI(t, "cloudfront", projection.command, projection.flag, projection.unrelated, "--output", "json")
		require.NotContainsf(t, unrelated, id, "a %s the distribution does not carry must not project it", projection.name)
	}

	require.Contains(t, cfDistributionSummaryIDsCLI(t, "cloudfront", "list-distributions-by-anycast-ip-list-id",
		"--anycast-ip-list-id", anycastIPList, "--output", "json"), id)
	require.NotContains(t, cfDistributionSummaryIDsCLI(t, "cloudfront", "list-distributions-by-anycast-ip-list-id",
		"--anycast-ip-list-id", "aipl-unrelated-"+stamp, "--output", "json"), id)

	require.Contains(t, cfDistributionSummaryIDsCLI(t, "cloudfront", "list-distributions-by-web-acl-id",
		"--web-acl-id", webACL, "--output", "json"), id)
	require.NotContains(t, cfDistributionSummaryIDsCLI(t, "cloudfront", "list-distributions-by-web-acl-id",
		"--web-acl-id", webACL+"-other", "--output", "json"), id)

	// This distribution is tenant-only, so the direct projection omits it: the
	// connection mode selects, not the distribution's existence.
	require.Contains(t, cfDistributionSummaryIDsCLI(t, "cloudfront", "list-distributions-by-connection-mode",
		"--connection-mode", "tenant-only", "--output", "json"), id)
	require.NotContains(t, cfDistributionSummaryIDsCLI(t, "cloudfront", "list-distributions-by-connection-mode",
		"--connection-mode", "direct", "--output", "json"), id)

	vpcOrigin := "vo_cli" + strings.ReplaceAll(stamp, ".", "")
	vpcDist := cfCreateReferencingDistributionCLI(t,
		fmt.Sprintf(`{"Id":"o1","DomainName":"internal-alb.example.com","VpcOriginConfig":{"VpcOriginId":"%s"}}`, vpcOrigin), "")
	require.Equal(t, []string{vpcDist}, cfDistributionIDsCLI(t, "cloudfront", "list-distributions-by-vpc-origin-id",
		"--vpc-origin-id", vpcOrigin, "--output", "json"))

	// It names no VPC origin, no real-time log configuration and owns no other
	// account's resource, so none of those three projects it.
	require.NotContains(t, cfDistributionIDsCLI(t, "cloudfront", "list-distributions-by-vpc-origin-id",
		"--vpc-origin-id", vpcOrigin, "--output", "json"), id)
	require.NotContains(t, cfDistributionSummaryIDsCLI(t, "cloudfront", "list-distributions-by-realtime-log-config",
		"--realtime-log-config-name", "rtl-"+stamp, "--output", "json"), id)
	require.NotContains(t, cfDistributionSummaryIDsCLI(t, "cloudfront", "list-distributions-by-owned-resource",
		"--resource-arn", "arn:aws:wafv2:us-east-1:111122223333:global/webacl/x/y", "--output", "json"), id)
}

func cfDistributionIDsCLI(t *testing.T, args ...string) []string {
	t.Helper()
	var list struct {
		DistributionIdList struct {
			Items    []string `json:"Items"`
			Quantity int      `json:"Quantity"`
		} `json:"DistributionIdList"`
	}
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI(args...))), &list))
	require.Equalf(t, len(list.DistributionIdList.Items), list.DistributionIdList.Quantity,
		"Quantity must count the items returned by %v", args)
	return list.DistributionIdList.Items
}

func cfDistributionSummaryIDsCLI(t *testing.T, args ...string) []string {
	t.Helper()
	var list struct {
		DistributionList struct {
			Items []struct {
				Id string `json:"Id"`
			} `json:"Items"`
			Quantity int `json:"Quantity"`
		} `json:"DistributionList"`
	}
	// Leave Quantity unasserted: the CLI merges the pages it walks into one
	// document whose Quantity is whatever its merge left. The sdk-tests twin
	// asserts the wire's Quantity.
	require.NoError(t, json.Unmarshal([]byte(runCLI(t, awsCLI(args...))), &list))
	ids := make([]string, 0, len(list.DistributionList.Items))
	for _, item := range list.DistributionList.Items {
		ids = append(ids, item.Id)
	}
	return ids
}

func TestCloudFrontUpdateAnycastIpListCLI(t *testing.T) {
	t.Parallel()
	out := runCLI(t, awsCLI("cloudfront", "create-anycast-ip-list",
		"--name", "cli-aipl-"+time.Now().Format("150405.000"), "--ip-count", "2", "--output", "json"))
	var create struct {
		AnycastIpList struct {
			Id string `json:"Id"`
		} `json:"AnycastIpList"`
		ETag string `json:"ETag"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &create))
	id := create.AnycastIpList.Id
	require.NotEmpty(t, id)
	etag := create.ETag
	t.Cleanup(func() {
		g := runCLIIgnoreErr(awsCLI("cloudfront", "get-anycast-ip-list", "--id", id, "--output", "json"))
		var gr struct {
			ETag string `json:"ETag"`
		}
		if json.Unmarshal([]byte(g), &gr) == nil && gr.ETag != "" {
			runCLIIgnore(awsCLI("cloudfront", "delete-anycast-ip-list", "--id", id, "--if-match", gr.ETag))
		}
	})

	u := runCLI(t, awsCLI("cloudfront", "update-anycast-ip-list",
		"--id", id, "--if-match", etag, "--output", "json"))
	var ur struct {
		AnycastIpList struct {
			Id string `json:"Id"`
		} `json:"AnycastIpList"`
	}
	require.NoError(t, json.Unmarshal([]byte(u), &ur))
	require.Equal(t, id, ur.AnycastIpList.Id)
}
