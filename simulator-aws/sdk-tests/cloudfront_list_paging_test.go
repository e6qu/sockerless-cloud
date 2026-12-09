package aws_sdk_test

import (
	"context"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudfront"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudfront/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// cfWalkPages follows NextMarker one item a page and returns every
// identifier the walk saw, in order.
func cfWalkPages(t *testing.T, name string, page func(marker *string) ([]string, *string)) []string {
	t.Helper()
	var seen []string
	var marker *string
	for range 1000 {
		ids, next := page(marker)
		require.LessOrEqualf(t, len(ids), 1, "%s answers at most MaxItems items a page", name)
		seen = append(seen, ids...)
		if aws.ToString(next) == "" {
			return seen
		}
		marker = next
	}
	require.FailNowf(t, "endless walk", "%s never stopped answering a NextMarker", name)
	return nil
}

func requireWalkedOnce(t *testing.T, name string, seen []string, want ...string) {
	t.Helper()
	for _, id := range want {
		n := 0
		for _, s := range seen {
			if s == id {
				n++
			}
		}
		assert.Equalf(t, 1, n, "a one-item walk of %s sees %s once", name, id)
	}
}

// TestCloudFront_ListsPage_SDK walks the lists that page through Marker and
// MaxItems one item a page, both those that take them in the query string and
// those that take them in the request body.
func TestCloudFront_ListsPage_SDK(t *testing.T) {
	t.Parallel()
	c := cfClient()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	stamp := time.Now().Format("150405000000")
	one := aws.Int32(1)

	var stores []string
	for i := range 2 {
		name := "sdk-paging-kvs-" + stamp + string(rune('a'+i))
		out, err := c.CreateKeyValueStore(ctx, &cloudfront.CreateKeyValueStoreInput{Name: aws.String(name)})
		require.NoError(t, err)
		stores = append(stores, name)
		etag := out.ETag
		t.Cleanup(func() {
			_, _ = c.DeleteKeyValueStore(context.Background(), &cloudfront.DeleteKeyValueStoreInput{Name: aws.String(name), IfMatch: etag})
		})
	}
	requireWalkedOnce(t, "ListKeyValueStores", cfWalkPages(t, "ListKeyValueStores", func(marker *string) ([]string, *string) {
		out, err := c.ListKeyValueStores(ctx, &cloudfront.ListKeyValueStoresInput{Marker: marker, MaxItems: one})
		require.NoError(t, err)
		var ids []string
		for _, s := range out.KeyValueStoreList.Items {
			ids = append(ids, aws.ToString(s.Name))
		}
		return ids, out.KeyValueStoreList.NextMarker
	}), stores...)

	var anycast []string
	for i := range 2 {
		out, err := c.CreateAnycastIpList(ctx, &cloudfront.CreateAnycastIpListInput{
			Name: aws.String("sdk-paging-aipl-" + stamp + string(rune('a'+i))), IpCount: aws.Int32(2),
		})
		require.NoError(t, err)
		id := aws.ToString(out.AnycastIpList.Id)
		anycast = append(anycast, id)
		t.Cleanup(func() {
			if g, err := c.GetAnycastIpList(context.Background(), &cloudfront.GetAnycastIpListInput{Id: aws.String(id)}); err == nil {
				_, _ = c.DeleteAnycastIpList(context.Background(), &cloudfront.DeleteAnycastIpListInput{Id: aws.String(id), IfMatch: g.ETag})
			}
		})
	}
	requireWalkedOnce(t, "ListAnycastIpLists", cfWalkPages(t, "ListAnycastIpLists", func(marker *string) ([]string, *string) {
		out, err := c.ListAnycastIpLists(ctx, &cloudfront.ListAnycastIpListsInput{Marker: marker, MaxItems: one})
		require.NoError(t, err)
		var ids []string
		for _, s := range out.AnycastIpLists.Items {
			ids = append(ids, aws.ToString(s.Id))
		}
		assert.Equal(t, aws.ToString(marker), aws.ToString(out.AnycastIpLists.Marker), "the page echoes the marker it started at")
		return ids, out.AnycastIpLists.NextMarker
	}), anycast...)

	var groups []string
	for i := range 2 {
		out, err := c.CreateConnectionGroup(ctx, &cloudfront.CreateConnectionGroupInput{
			Name: aws.String("sdk-paging-cg-" + stamp + string(rune('a'+i))), Enabled: aws.Bool(false), AnycastIpListId: aws.String(anycast[0]),
		})
		require.NoError(t, err)
		id := aws.ToString(out.ConnectionGroup.Id)
		groups = append(groups, id)
		t.Cleanup(func() {
			if g, err := c.GetConnectionGroup(context.Background(), &cloudfront.GetConnectionGroupInput{Identifier: aws.String(id)}); err == nil {
				_, _ = c.DeleteConnectionGroup(context.Background(), &cloudfront.DeleteConnectionGroupInput{Id: aws.String(id), IfMatch: g.ETag})
			}
		})
	}
	walkedGroups := cfWalkPages(t, "ListConnectionGroups", func(marker *string) ([]string, *string) {
		out, err := c.ListConnectionGroups(ctx, &cloudfront.ListConnectionGroupsInput{
			Marker: marker, MaxItems: one,
			AssociationFilter: &cftypes.ConnectionGroupAssociationFilter{AnycastIpListId: aws.String(anycast[0])},
		})
		require.NoError(t, err)
		var ids []string
		for _, g := range out.ConnectionGroups {
			ids = append(ids, aws.ToString(g.Id))
		}
		return ids, out.NextMarker
	})
	requireWalkedOnce(t, "ListConnectionGroups", walkedGroups, groups...)
	assert.Len(t, walkedGroups, 2, "the association filter keeps only the groups on the Anycast IP list")

	policy, err := c.CreateCachePolicy(ctx, &cloudfront.CreateCachePolicyInput{CachePolicyConfig: &cftypes.CachePolicyConfig{
		Name: aws.String("sdk-paging-cp-" + stamp), MinTTL: aws.Int64(1),
		ParametersInCacheKeyAndForwardedToOrigin: &cftypes.ParametersInCacheKeyAndForwardedToOrigin{
			EnableAcceptEncodingGzip: aws.Bool(true),
			HeadersConfig:            &cftypes.CachePolicyHeadersConfig{HeaderBehavior: cftypes.CachePolicyHeaderBehaviorNone},
			CookiesConfig:            &cftypes.CachePolicyCookiesConfig{CookieBehavior: cftypes.CachePolicyCookieBehaviorNone},
			QueryStringsConfig:       &cftypes.CachePolicyQueryStringsConfig{QueryStringBehavior: cftypes.CachePolicyQueryStringBehaviorNone},
		},
	}})
	require.NoError(t, err)
	policyID := aws.ToString(policy.CachePolicy.Id)
	t.Cleanup(func() {
		_, _ = c.DeleteCachePolicy(context.Background(), &cloudfront.DeleteCachePolicyInput{Id: aws.String(policyID), IfMatch: policy.ETag})
	})
	var dists []string
	for i := range 2 {
		cfg := cfReferencesConfig("sdk-paging-" + stamp + string(rune('a'+i)))
		cfg.DefaultCacheBehavior.CachePolicyId = aws.String(policyID)
		id := cfExtras3MakeReferencingDistribution(t, c, ctx, *cfg)
		dists = append(dists, id)
	}
	requireWalkedOnce(t, "ListDistributionsByCachePolicyId", cfWalkPages(t, "ListDistributionsByCachePolicyId", func(marker *string) ([]string, *string) {
		out, err := c.ListDistributionsByCachePolicyId(ctx, &cloudfront.ListDistributionsByCachePolicyIdInput{
			CachePolicyId: aws.String(policyID), Marker: marker, MaxItems: one,
		})
		require.NoError(t, err)
		assert.Equal(t, aws.ToString(out.DistributionIdList.NextMarker) != "", aws.ToBool(out.DistributionIdList.IsTruncated))
		return out.DistributionIdList.Items, out.DistributionIdList.NextMarker
	}), dists...)

	var invalidations []string
	for i := range 2 {
		out, err := c.CreateInvalidation(ctx, &cloudfront.CreateInvalidationInput{
			DistributionId: aws.String(dists[0]),
			InvalidationBatch: &cftypes.InvalidationBatch{
				CallerReference: aws.String("sdk-paging-inv-" + stamp + string(rune('a'+i))),
				Paths:           &cftypes.Paths{Quantity: aws.Int32(1), Items: []string{"/index.html"}},
			},
		})
		require.NoError(t, err)
		invalidations = append(invalidations, aws.ToString(out.Invalidation.Id))
	}
	walkedInvalidations := cfWalkPages(t, "ListInvalidations", func(marker *string) ([]string, *string) {
		out, err := c.ListInvalidations(ctx, &cloudfront.ListInvalidationsInput{DistributionId: aws.String(dists[0]), Marker: marker, MaxItems: one})
		require.NoError(t, err)
		var ids []string
		for _, inv := range out.InvalidationList.Items {
			ids = append(ids, aws.ToString(inv.Id))
		}
		return ids, out.InvalidationList.NextMarker
	})
	requireWalkedOnce(t, "ListInvalidations", walkedInvalidations, invalidations...)
	assert.Len(t, walkedInvalidations, 2, "the distribution holds the two invalidations")

	_, err = c.ListAnycastIpLists(ctx, &cloudfront.ListAnycastIpListsInput{MaxItems: aws.Int32(0)})
	requireCloudFrontRefusal(t, err, 400, "InvalidArgument")
}
