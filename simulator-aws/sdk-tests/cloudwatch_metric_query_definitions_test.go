package aws_sdk_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudWatch_MetricDataQueryDefinitions expects a Put without an Id to
// create, a Put with one to replace the query in place, a taken path to
// conflict, and a Delete to be idempotent.
func TestCloudWatch_MetricDataQueryDefinitions(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()

	created, err := client.PutMetricDataQueryDefinition(ctx, &cloudwatch.PutMetricDataQueryDefinitionInput{
		Path:       aws.String("sdk-mdqd/latency"),
		Expression: aws.String(`SELECT AVG(Latency) FROM "SDK/MDQD"`),
		Type:       cwtypes.QueryTypeSql,
		Tags:       []cwtypes.Tag{{Key: aws.String("team"), Value: aws.String("api")}},
	})
	require.NoError(t, err)
	id := aws.ToString(created.Id)
	require.NotEmpty(t, id)
	defer func() {
		_, _ = client.DeleteMetricDataQueryDefinition(ctx, &cloudwatch.DeleteMetricDataQueryDefinitionInput{Id: aws.String(id)})
	}()
	assert.Equal(t, "arn:aws:cloudwatch:us-east-1:123456789012:metric-query-definition/"+id, aws.ToString(created.Arn))
	require.NotNil(t, created.CreatedAt)

	tags, err := client.ListTagsForResource(ctx, &cloudwatch.ListTagsForResourceInput{ResourceARN: created.Arn})
	require.NoError(t, err)
	require.Len(t, tags.Tags, 1)
	assert.Equal(t, "api", aws.ToString(tags.Tags[0].Value))

	updated, err := client.PutMetricDataQueryDefinition(ctx, &cloudwatch.PutMetricDataQueryDefinitionInput{
		Id:         aws.String(id),
		Path:       aws.String("sdk-mdqd/latency-p99"),
		Expression: aws.String("m1 * 2"),
		Type:       cwtypes.QueryTypeMetricMath,
	})
	require.NoError(t, err)
	assert.Equal(t, id, aws.ToString(updated.Id))
	assert.Equal(t, created.CreatedAt.Unix(), updated.CreatedAt.Unix())

	got, err := client.GetMetricDataQueryDefinition(ctx, &cloudwatch.GetMetricDataQueryDefinitionInput{Id: aws.String(id)})
	require.NoError(t, err)
	assert.Equal(t, "sdk-mdqd/latency-p99", aws.ToString(got.Path))
	assert.Equal(t, "m1 * 2", aws.ToString(got.Expression))
	assert.Equal(t, cwtypes.QueryTypeMetricMath, got.Type)

	_, err = client.PutMetricDataQueryDefinition(ctx, &cloudwatch.PutMetricDataQueryDefinitionInput{
		Path:       aws.String("sdk-mdqd/latency-p99"),
		Expression: aws.String("m2"),
		Type:       cwtypes.QueryTypeMetricMath,
	})
	var conflict *cwtypes.ConflictException
	require.True(t, errors.As(err, &conflict), "a taken path answers ConflictException, got %v", err)

	_, err = client.PutMetricDataQueryDefinition(ctx, &cloudwatch.PutMetricDataQueryDefinitionInput{
		Path:       aws.String("/sdk-mdqd/leading-slash"),
		Expression: aws.String("m1"),
		Type:       cwtypes.QueryTypeMetricMath,
	})
	requireAWSErrorCode(t, err, "InvalidParameterValue")

	_, err = client.DeleteMetricDataQueryDefinition(ctx, &cloudwatch.DeleteMetricDataQueryDefinitionInput{Id: aws.String(id)})
	require.NoError(t, err)
	_, err = client.DeleteMetricDataQueryDefinition(ctx, &cloudwatch.DeleteMetricDataQueryDefinitionInput{Id: aws.String(id)})
	require.NoError(t, err, "deleting an absent definition succeeds")

	_, err = client.GetMetricDataQueryDefinition(ctx, &cloudwatch.GetMetricDataQueryDefinitionInput{Id: aws.String(id)})
	var notFound *cwtypes.ResourceNotFoundException
	require.True(t, errors.As(err, &notFound), "a deleted definition answers ResourceNotFoundException, got %v", err)
	_, err = client.PutMetricDataQueryDefinition(ctx, &cloudwatch.PutMetricDataQueryDefinitionInput{
		Id:         aws.String(id),
		Path:       aws.String("sdk-mdqd/gone"),
		Expression: aws.String("m1"),
		Type:       cwtypes.QueryTypeMetricMath,
	})
	require.True(t, errors.As(err, &notFound), "replacing an unknown Id answers ResourceNotFoundException, got %v", err)
}

// TestCloudWatch_ListMetricDataQueryDefinitionsPages expects the paginator to
// visit every definition exactly once.
func TestCloudWatch_ListMetricDataQueryDefinitionsPages(t *testing.T) {
	t.Parallel()
	client := cloudwatchClient()
	want := map[string]bool{}
	for i := range 5 {
		out, err := client.PutMetricDataQueryDefinition(ctx, &cloudwatch.PutMetricDataQueryDefinitionInput{
			Path:       aws.String(fmt.Sprintf("sdk-mdqd-pages/q%d", i)),
			Expression: aws.String("up"),
			Type:       cwtypes.QueryTypePromql,
		})
		require.NoError(t, err)
		want[aws.ToString(out.Id)] = true
		id := out.Id
		defer func() {
			_, _ = client.DeleteMetricDataQueryDefinition(ctx, &cloudwatch.DeleteMetricDataQueryDefinitionInput{Id: id})
		}()
	}

	seen := map[string]int{}
	pages := cloudwatch.NewListMetricDataQueryDefinitionsPaginator(client, &cloudwatch.ListMetricDataQueryDefinitionsInput{
		MaxResults: aws.Int32(2),
	})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		require.NoError(t, err)
		assert.LessOrEqual(t, len(page.Items), 2)
		for _, item := range page.Items {
			seen[aws.ToString(item.Id)]++
			if want[aws.ToString(item.Id)] {
				assert.Equal(t, cwtypes.QueryTypePromql, item.Type)
				assert.NotNil(t, item.UpdatedAt)
			}
		}
	}
	for id := range want {
		assert.Equal(t, 1, seen[id], "definition %s listed once", id)
	}
}
