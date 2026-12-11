package aws_sdk_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/elasticache"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	"github.com/aws/smithy-go"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRDS_DescribeDBParameterGroupsPages creates more parameter groups than
// one page of twenty holds: the paginator follows the Marker through every
// page, no page exceeds MaxRecords, and a MaxRecords below twenty is refused.
func TestRDS_DescribeDBParameterGroupsPages(t *testing.T) {
	t.Parallel()
	c := rdsClient()
	prefix := uniquename.New("rds-page")
	want := map[string]bool{}
	for i := range 21 {
		name := fmt.Sprintf("%s-%02d", prefix, i)
		_, err := c.CreateDBParameterGroup(ctx, &rds.CreateDBParameterGroupInput{
			DBParameterGroupName: aws.String(name), DBParameterGroupFamily: aws.String("mysql8.0"), Description: aws.String("paging"),
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = c.DeleteDBParameterGroup(ctx, &rds.DeleteDBParameterGroupInput{DBParameterGroupName: aws.String(name)})
		})
		want[name] = true
	}

	pages, seen := 0, map[string]bool{}
	paginator := rds.NewDescribeDBParameterGroupsPaginator(c, &rds.DescribeDBParameterGroupsInput{MaxRecords: aws.Int32(20)})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		require.NoError(t, err)
		pages++
		assert.LessOrEqual(t, len(page.DBParameterGroups), 20)
		for _, group := range page.DBParameterGroups {
			name := aws.ToString(group.DBParameterGroupName)
			assert.False(t, seen[name], "%s appears on two pages", name)
			seen[name] = true
		}
	}
	assert.GreaterOrEqual(t, pages, 2)
	for name := range want {
		assert.True(t, seen[name], "%s is on no page", name)
	}

	_, err := c.DescribeDBParameterGroups(ctx, &rds.DescribeDBParameterGroupsInput{MaxRecords: aws.Int32(19)})
	var apiErr smithy.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "InvalidParameterValue", apiErr.ErrorCode())
}

// TestElastiCache_DescribeCacheParameterGroupsPages pages cache parameter
// groups twenty at a time through the Marker.
func TestElastiCache_DescribeCacheParameterGroupsPages(t *testing.T) {
	t.Parallel()
	c := ecClient()
	prefix := uniquename.New("ec-page")
	for i := range 21 {
		name := fmt.Sprintf("%s-%02d", prefix, i)
		_, err := c.CreateCacheParameterGroup(ctx, &elasticache.CreateCacheParameterGroupInput{
			CacheParameterGroupName: aws.String(name), CacheParameterGroupFamily: aws.String("redis7"), Description: aws.String("paging"),
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = c.DeleteCacheParameterGroup(ctx, &elasticache.DeleteCacheParameterGroupInput{CacheParameterGroupName: aws.String(name)})
		})
	}

	ours, pages := 0, 0
	paginator := elasticache.NewDescribeCacheParameterGroupsPaginator(c, &elasticache.DescribeCacheParameterGroupsInput{MaxRecords: aws.Int32(20)})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		require.NoError(t, err)
		pages++
		assert.LessOrEqual(t, len(page.CacheParameterGroups), 20)
		for _, group := range page.CacheParameterGroups {
			if strings.HasPrefix(aws.ToString(group.CacheParameterGroupName), prefix+"-") {
				ours++
			}
		}
	}
	assert.GreaterOrEqual(t, pages, 2)
	assert.Equal(t, 21, ours)

	_, err := c.DescribeCacheParameterGroups(ctx, &elasticache.DescribeCacheParameterGroupsInput{MaxRecords: aws.Int32(101)})
	var apiErr smithy.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "InvalidParameterValue", apiErr.ErrorCode())
}
