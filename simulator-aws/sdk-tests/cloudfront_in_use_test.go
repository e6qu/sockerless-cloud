package aws_sdk_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudfront"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudfront/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type cfReferenced struct {
	cachePolicy, cachePolicyETag     string
	originPolicy, originPolicyETag   string
	headersPolicy, headersPolicyETag string
	publicKey, publicKeyETag         string
	keyGroup, keyGroupETag           string
	oai, oaiETag                     string
	oac, oacETag                     string
	profile, profileETag             string
	fle, fleETag                     string
}

func cfCreateReferenced(t *testing.T, ctx context.Context, c *cloudfront.Client) cfReferenced {
	t.Helper()
	stamp := time.Now().Format("150405.000000000")
	var ref cfReferenced

	cp, err := c.CreateCachePolicy(ctx, &cloudfront.CreateCachePolicyInput{CachePolicyConfig: &cftypes.CachePolicyConfig{
		Name: aws.String("inuse-cp-" + stamp), MinTTL: aws.Int64(1),
		ParametersInCacheKeyAndForwardedToOrigin: &cftypes.ParametersInCacheKeyAndForwardedToOrigin{
			EnableAcceptEncodingGzip: aws.Bool(true),
			HeadersConfig:            &cftypes.CachePolicyHeadersConfig{HeaderBehavior: cftypes.CachePolicyHeaderBehaviorNone},
			CookiesConfig:            &cftypes.CachePolicyCookiesConfig{CookieBehavior: cftypes.CachePolicyCookieBehaviorNone},
			QueryStringsConfig:       &cftypes.CachePolicyQueryStringsConfig{QueryStringBehavior: cftypes.CachePolicyQueryStringBehaviorNone},
		},
	}})
	require.NoError(t, err)
	ref.cachePolicy, ref.cachePolicyETag = aws.ToString(cp.CachePolicy.Id), aws.ToString(cp.ETag)

	orp, err := c.CreateOriginRequestPolicy(ctx, &cloudfront.CreateOriginRequestPolicyInput{OriginRequestPolicyConfig: &cftypes.OriginRequestPolicyConfig{
		Name:               aws.String("inuse-orp-" + stamp),
		HeadersConfig:      &cftypes.OriginRequestPolicyHeadersConfig{HeaderBehavior: cftypes.OriginRequestPolicyHeaderBehaviorNone},
		CookiesConfig:      &cftypes.OriginRequestPolicyCookiesConfig{CookieBehavior: cftypes.OriginRequestPolicyCookieBehaviorNone},
		QueryStringsConfig: &cftypes.OriginRequestPolicyQueryStringsConfig{QueryStringBehavior: cftypes.OriginRequestPolicyQueryStringBehaviorNone},
	}})
	require.NoError(t, err)
	ref.originPolicy, ref.originPolicyETag = aws.ToString(orp.OriginRequestPolicy.Id), aws.ToString(orp.ETag)

	rhp, err := c.CreateResponseHeadersPolicy(ctx, &cloudfront.CreateResponseHeadersPolicyInput{ResponseHeadersPolicyConfig: &cftypes.ResponseHeadersPolicyConfig{
		Name: aws.String("inuse-rhp-" + stamp),
		SecurityHeadersConfig: &cftypes.ResponseHeadersPolicySecurityHeadersConfig{
			ContentTypeOptions: &cftypes.ResponseHeadersPolicyContentTypeOptions{Override: aws.Bool(true)},
		},
	}})
	require.NoError(t, err)
	ref.headersPolicy, ref.headersPolicyETag = aws.ToString(rhp.ResponseHeadersPolicy.Id), aws.ToString(rhp.ETag)

	pk, err := c.CreatePublicKey(ctx, &cloudfront.CreatePublicKeyInput{PublicKeyConfig: &cftypes.PublicKeyConfig{
		CallerReference: aws.String("inuse-pk-" + stamp), Name: aws.String("inuse-pk-" + stamp), EncodedKey: aws.String(cfTestPublicKeyPEM),
	}})
	require.NoError(t, err)
	ref.publicKey, ref.publicKeyETag = aws.ToString(pk.PublicKey.Id), aws.ToString(pk.ETag)

	kg, err := c.CreateKeyGroup(ctx, &cloudfront.CreateKeyGroupInput{KeyGroupConfig: &cftypes.KeyGroupConfig{
		Name: aws.String("inuse-kg-" + stamp), Items: []string{ref.publicKey},
	}})
	require.NoError(t, err)
	ref.keyGroup, ref.keyGroupETag = aws.ToString(kg.KeyGroup.Id), aws.ToString(kg.ETag)

	oai, err := c.CreateCloudFrontOriginAccessIdentity(ctx, &cloudfront.CreateCloudFrontOriginAccessIdentityInput{
		CloudFrontOriginAccessIdentityConfig: &cftypes.CloudFrontOriginAccessIdentityConfig{CallerReference: aws.String("inuse-oai-" + stamp), Comment: aws.String("in use")},
	})
	require.NoError(t, err)
	ref.oai, ref.oaiETag = aws.ToString(oai.CloudFrontOriginAccessIdentity.Id), aws.ToString(oai.ETag)

	oac, err := c.CreateOriginAccessControl(ctx, &cloudfront.CreateOriginAccessControlInput{OriginAccessControlConfig: &cftypes.OriginAccessControlConfig{
		Name:                          aws.String("inuse-oac-" + stamp),
		SigningProtocol:               cftypes.OriginAccessControlSigningProtocolsSigv4,
		SigningBehavior:               cftypes.OriginAccessControlSigningBehaviorsAlways,
		OriginAccessControlOriginType: cftypes.OriginAccessControlOriginTypesS3,
	}})
	require.NoError(t, err)
	ref.oac, ref.oacETag = aws.ToString(oac.OriginAccessControl.Id), aws.ToString(oac.ETag)

	profile, err := c.CreateFieldLevelEncryptionProfile(ctx, &cloudfront.CreateFieldLevelEncryptionProfileInput{
		FieldLevelEncryptionProfileConfig: &cftypes.FieldLevelEncryptionProfileConfig{
			Name: aws.String("inuse-flep-" + stamp), CallerReference: aws.String("inuse-flep-" + stamp),
			EncryptionEntities: &cftypes.EncryptionEntities{Quantity: aws.Int32(1), Items: []cftypes.EncryptionEntity{{
				PublicKeyId: aws.String(ref.publicKey), ProviderId: aws.String("provider-1"),
				FieldPatterns: &cftypes.FieldPatterns{Quantity: aws.Int32(1), Items: []string{"SSN"}},
			}}},
		},
	})
	require.NoError(t, err)
	ref.profile, ref.profileETag = aws.ToString(profile.FieldLevelEncryptionProfile.Id), aws.ToString(profile.ETag)

	fle, err := c.CreateFieldLevelEncryptionConfig(ctx, &cloudfront.CreateFieldLevelEncryptionConfigInput{
		FieldLevelEncryptionConfig: cfQueryArgEncryption("inuse-fle-"+stamp, ref.profile),
	})
	require.NoError(t, err)
	ref.fle, ref.fleETag = aws.ToString(fle.FieldLevelEncryption.Id), aws.ToString(fle.ETag)
	got, err := c.GetFieldLevelEncryptionConfig(ctx, &cloudfront.GetFieldLevelEncryptionConfigInput{Id: aws.String(ref.fle)})
	require.NoError(t, err)
	require.NotNil(t, got.FieldLevelEncryptionConfig.QueryArgProfileConfig.QueryArgProfiles)
	assert.Equal(t, ref.profile, aws.ToString(got.FieldLevelEncryptionConfig.QueryArgProfileConfig.QueryArgProfiles.Items[0].ProfileId),
		"the configuration keeps the profile its query argument maps to")
	return ref
}

func cfQueryArgEncryption(caller, profile string) *cftypes.FieldLevelEncryptionConfig {
	return &cftypes.FieldLevelEncryptionConfig{
		CallerReference: aws.String(caller),
		QueryArgProfileConfig: &cftypes.QueryArgProfileConfig{
			ForwardWhenQueryArgProfileIsUnknown: aws.Bool(false),
			QueryArgProfiles: &cftypes.QueryArgProfiles{Quantity: aws.Int32(1), Items: []cftypes.QueryArgProfile{{
				QueryArg: aws.String("profile"), ProfileId: aws.String(profile),
			}}},
		},
	}
}

// TestCloudFront_DeleteRefusesWhatIsInUse deletes each resource a
// distribution, a key group or a field-level encryption resource references,
// once while the reference holds and once after it is gone.
func TestCloudFront_DeleteRefusesWhatIsInUse(t *testing.T) {
	t.Parallel()
	c := cfClient()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ref := cfCreateReferenced(t, ctx, c)

	dist, err := c.CreateDistribution(ctx, &cloudfront.CreateDistributionInput{DistributionConfig: &cftypes.DistributionConfig{
		CallerReference: aws.String("inuse-dist-" + time.Now().Format("150405.000000000")),
		Comment:         aws.String("references every resource"),
		Enabled:         aws.Bool(true),
		Origins: &cftypes.Origins{Quantity: aws.Int32(2), Items: []cftypes.Origin{
			{
				Id: aws.String("oai"), DomainName: aws.String("inuse-oai.s3.us-east-1.amazonaws.com"),
				S3OriginConfig: &cftypes.S3OriginConfig{OriginAccessIdentity: aws.String("origin-access-identity/cloudfront/" + ref.oai)},
			},
			{
				Id: aws.String("oac"), DomainName: aws.String("inuse-oac.s3.us-east-1.amazonaws.com"),
				S3OriginConfig:        &cftypes.S3OriginConfig{OriginAccessIdentity: aws.String("")},
				OriginAccessControlId: aws.String(ref.oac),
			},
		}},
		DefaultCacheBehavior: &cftypes.DefaultCacheBehavior{
			TargetOriginId:          aws.String("oai"),
			ViewerProtocolPolicy:    cftypes.ViewerProtocolPolicyHttpsOnly,
			CachePolicyId:           aws.String(ref.cachePolicy),
			OriginRequestPolicyId:   aws.String(ref.originPolicy),
			ResponseHeadersPolicyId: aws.String(ref.headersPolicy),
			FieldLevelEncryptionId:  aws.String(ref.fle),
			TrustedKeyGroups:        &cftypes.TrustedKeyGroups{Enabled: aws.Bool(true), Quantity: aws.Int32(1), Items: []string{ref.keyGroup}},
		},
	}})
	require.NoError(t, err)
	distID, distETag := aws.ToString(dist.Distribution.Id), aws.ToString(dist.ETag)

	deletes := []struct {
		name   string
		delete func() error
		inUse  any
	}{
		{"cache policy", func() error {
			_, err := c.DeleteCachePolicy(ctx, &cloudfront.DeleteCachePolicyInput{Id: aws.String(ref.cachePolicy), IfMatch: aws.String(ref.cachePolicyETag)})
			return err
		}, new(*cftypes.CachePolicyInUse)},
		{"origin request policy", func() error {
			_, err := c.DeleteOriginRequestPolicy(ctx, &cloudfront.DeleteOriginRequestPolicyInput{Id: aws.String(ref.originPolicy), IfMatch: aws.String(ref.originPolicyETag)})
			return err
		}, new(*cftypes.OriginRequestPolicyInUse)},
		{"response headers policy", func() error {
			_, err := c.DeleteResponseHeadersPolicy(ctx, &cloudfront.DeleteResponseHeadersPolicyInput{Id: aws.String(ref.headersPolicy), IfMatch: aws.String(ref.headersPolicyETag)})
			return err
		}, new(*cftypes.ResponseHeadersPolicyInUse)},
		{"origin access identity", func() error {
			_, err := c.DeleteCloudFrontOriginAccessIdentity(ctx, &cloudfront.DeleteCloudFrontOriginAccessIdentityInput{Id: aws.String(ref.oai), IfMatch: aws.String(ref.oaiETag)})
			return err
		}, new(*cftypes.CloudFrontOriginAccessIdentityInUse)},
		{"origin access control", func() error {
			_, err := c.DeleteOriginAccessControl(ctx, &cloudfront.DeleteOriginAccessControlInput{Id: aws.String(ref.oac), IfMatch: aws.String(ref.oacETag)})
			return err
		}, new(*cftypes.OriginAccessControlInUse)},
		{"key group", func() error {
			_, err := c.DeleteKeyGroup(ctx, &cloudfront.DeleteKeyGroupInput{Id: aws.String(ref.keyGroup), IfMatch: aws.String(ref.keyGroupETag)})
			return err
		}, new(*cftypes.ResourceInUse)},
		{"field-level encryption configuration", func() error {
			_, err := c.DeleteFieldLevelEncryptionConfig(ctx, &cloudfront.DeleteFieldLevelEncryptionConfigInput{Id: aws.String(ref.fle), IfMatch: aws.String(ref.fleETag)})
			return err
		}, new(*cftypes.FieldLevelEncryptionConfigInUse)},
		{"field-level encryption profile", func() error {
			_, err := c.DeleteFieldLevelEncryptionProfile(ctx, &cloudfront.DeleteFieldLevelEncryptionProfileInput{Id: aws.String(ref.profile), IfMatch: aws.String(ref.profileETag)})
			return err
		}, new(*cftypes.FieldLevelEncryptionProfileInUse)},
		{"public key", func() error {
			_, err := c.DeletePublicKey(ctx, &cloudfront.DeletePublicKeyInput{Id: aws.String(ref.publicKey), IfMatch: aws.String(ref.publicKeyETag)})
			return err
		}, new(*cftypes.PublicKeyInUse)},
	}
	for _, d := range deletes {
		err := d.delete()
		require.Error(t, err, "deleting the %s a resource references", d.name)
		assert.True(t, errors.As(err, d.inUse), "deleting the %s answered %v", d.name, err)
	}

	disabled := *cfDistributionConfigOf(t, ctx, c, distID)
	disabled.Enabled = aws.Bool(false)
	upd, err := c.UpdateDistribution(ctx, &cloudfront.UpdateDistributionInput{Id: aws.String(distID), IfMatch: aws.String(distETag), DistributionConfig: &disabled})
	require.NoError(t, err)
	_, err = c.DeleteDistribution(ctx, &cloudfront.DeleteDistributionInput{Id: aws.String(distID), IfMatch: upd.ETag})
	require.NoError(t, err)

	for _, d := range deletes {
		require.NoError(t, d.delete(), "deleting the %s once nothing references it", d.name)
	}
}

func cfDistributionConfigOf(t *testing.T, ctx context.Context, c *cloudfront.Client, id string) *cftypes.DistributionConfig {
	t.Helper()
	out, err := c.GetDistributionConfig(ctx, &cloudfront.GetDistributionConfigInput{Id: aws.String(id)})
	require.NoError(t, err)
	return out.DistributionConfig
}

// TestCloudFront_CreateRefusesAMissingReference creates a field-level
// encryption profile over a public key and a configuration over a profile that
// do not exist.
func TestCloudFront_CreateRefusesAMissingReference(t *testing.T) {
	t.Parallel()
	c := cfClient()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	stamp := time.Now().Format("150405.000000000")

	_, err := c.CreateFieldLevelEncryptionProfile(ctx, &cloudfront.CreateFieldLevelEncryptionProfileInput{
		FieldLevelEncryptionProfileConfig: &cftypes.FieldLevelEncryptionProfileConfig{
			Name: aws.String("missing-key-" + stamp), CallerReference: aws.String("missing-key-" + stamp),
			EncryptionEntities: &cftypes.EncryptionEntities{Quantity: aws.Int32(1), Items: []cftypes.EncryptionEntity{{
				PublicKeyId: aws.String("KNOSUCHKEY" + stamp), ProviderId: aws.String("provider-1"),
				FieldPatterns: &cftypes.FieldPatterns{Quantity: aws.Int32(1), Items: []string{"SSN"}},
			}}},
		},
	})
	var noKey *cftypes.NoSuchPublicKey
	require.True(t, errors.As(err, &noKey), "a profile over a missing public key answered %v", err)

	_, err = c.CreateFieldLevelEncryptionConfig(ctx, &cloudfront.CreateFieldLevelEncryptionConfigInput{
		FieldLevelEncryptionConfig: cfQueryArgEncryption("missing-profile-"+stamp, "FLEPNOSUCHPROFILE"),
	})
	var noProfile *cftypes.NoSuchFieldLevelEncryptionProfile
	require.True(t, errors.As(err, &noProfile), "a configuration over a missing profile answered %v", err)
}

// TestCloudFront_ListsPage walks the account-wide lists one item a page, so
// the walk sees each resource this test made exactly once whatever other tests
// add meanwhile, and each page's NextMarker names its last item.
func TestCloudFront_ListsPage(t *testing.T) {
	t.Parallel()
	c := cfClient()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	stamp := time.Now().Format("150405.000000000")

	var keys, identities []string
	for i := range 3 {
		suffix := stamp + "-" + string(rune('a'+i))
		pk, err := c.CreatePublicKey(ctx, &cloudfront.CreatePublicKeyInput{PublicKeyConfig: &cftypes.PublicKeyConfig{
			CallerReference: aws.String("page-pk-" + suffix), Name: aws.String("page-pk-" + suffix), EncodedKey: aws.String(cfTestPublicKeyPEM),
		}})
		require.NoError(t, err)
		keys = append(keys, aws.ToString(pk.PublicKey.Id))
		t.Cleanup(func() {
			_, _ = c.DeletePublicKey(context.Background(), &cloudfront.DeletePublicKeyInput{Id: pk.PublicKey.Id, IfMatch: pk.ETag})
		})
		oai, err := c.CreateCloudFrontOriginAccessIdentity(ctx, &cloudfront.CreateCloudFrontOriginAccessIdentityInput{
			CloudFrontOriginAccessIdentityConfig: &cftypes.CloudFrontOriginAccessIdentityConfig{CallerReference: aws.String("page-oai-" + suffix), Comment: aws.String("paged")},
		})
		require.NoError(t, err)
		identities = append(identities, aws.ToString(oai.CloudFrontOriginAccessIdentity.Id))
		t.Cleanup(func() {
			_, _ = c.DeleteCloudFrontOriginAccessIdentity(context.Background(), &cloudfront.DeleteCloudFrontOriginAccessIdentityInput{Id: oai.CloudFrontOriginAccessIdentity.Id, IfMatch: oai.ETag})
		})
	}

	seen := map[string]int{}
	pages := cloudfront.NewListPublicKeysPaginator(c, &cloudfront.ListPublicKeysInput{MaxItems: aws.Int32(1)})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		require.NoError(t, err)
		list := page.PublicKeyList
		require.LessOrEqual(t, len(list.Items), 1)
		require.Equal(t, len(list.Items), int(aws.ToInt32(list.Quantity)))
		for _, item := range list.Items {
			seen[aws.ToString(item.Id)]++
		}
		if list.NextMarker != nil {
			require.Equal(t, aws.ToString(list.Items[len(list.Items)-1].Id), aws.ToString(list.NextMarker), "NextMarker names the page's last public key")
		}
	}
	for _, id := range keys {
		assert.Equal(t, 1, seen[id], "the walk sees public key %s once", id)
	}

	seen = map[string]int{}
	oaiPages := cloudfront.NewListCloudFrontOriginAccessIdentitiesPaginator(c, &cloudfront.ListCloudFrontOriginAccessIdentitiesInput{MaxItems: aws.Int32(1)})
	for oaiPages.HasMorePages() {
		page, err := oaiPages.NextPage(ctx)
		require.NoError(t, err)
		list := page.CloudFrontOriginAccessIdentityList
		require.LessOrEqual(t, len(list.Items), 1)
		require.Equal(t, list.NextMarker != nil, aws.ToBool(list.IsTruncated), "IsTruncated says whether a NextMarker follows")
		for _, item := range list.Items {
			seen[aws.ToString(item.Id)]++
		}
	}
	for _, id := range identities {
		assert.Equal(t, 1, seen[id], "the walk sees origin access identity %s once", id)
	}

	cp, err := c.CreateCachePolicy(ctx, &cloudfront.CreateCachePolicyInput{CachePolicyConfig: &cftypes.CachePolicyConfig{
		Name: aws.String("page-cp-" + stamp), MinTTL: aws.Int64(1),
		ParametersInCacheKeyAndForwardedToOrigin: &cftypes.ParametersInCacheKeyAndForwardedToOrigin{
			EnableAcceptEncodingGzip: aws.Bool(true),
			HeadersConfig:            &cftypes.CachePolicyHeadersConfig{HeaderBehavior: cftypes.CachePolicyHeaderBehaviorNone},
			CookiesConfig:            &cftypes.CachePolicyCookiesConfig{CookieBehavior: cftypes.CachePolicyCookieBehaviorNone},
			QueryStringsConfig:       &cftypes.CachePolicyQueryStringsConfig{QueryStringBehavior: cftypes.CachePolicyQueryStringBehaviorNone},
		},
	}})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteCachePolicy(context.Background(), &cloudfront.DeleteCachePolicyInput{Id: cp.CachePolicy.Id, IfMatch: cp.ETag})
	})
	policyIDs := func(kind cftypes.CachePolicyType) map[string]bool {
		ids := map[string]bool{}
		var marker *string
		for {
			out, err := c.ListCachePolicies(ctx, &cloudfront.ListCachePoliciesInput{Type: kind, Marker: marker, MaxItems: aws.Int32(2)})
			require.NoError(t, err)
			for _, item := range out.CachePolicyList.Items {
				ids[aws.ToString(item.CachePolicy.Id)] = true
				if kind != "" {
					assert.Equal(t, kind, item.Type)
				}
			}
			if out.CachePolicyList.NextMarker == nil {
				return ids
			}
			marker = out.CachePolicyList.NextMarker
		}
	}
	assert.True(t, policyIDs(cftypes.CachePolicyTypeCustom)[aws.ToString(cp.CachePolicy.Id)], "the custom list holds the account's own cache policy")
	assert.False(t, policyIDs(cftypes.CachePolicyTypeManaged)[aws.ToString(cp.CachePolicy.Id)], "the managed list holds no account's own cache policy")
	assert.True(t, policyIDs("")[aws.ToString(cp.CachePolicy.Id)], "the unfiltered list holds the account's own cache policy")
}
