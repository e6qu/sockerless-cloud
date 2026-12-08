package s3replicationmetrics_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestS3ReplicationMetricsTerraform applies an
// aws_s3_bucket_replication_configuration whose rule turns S3 Replication
// metrics on, which the provider reads back unchanged: a version written to
// the source replicates, and the rule's OperationsFailedReplication counts
// one operation that did not fail.
func TestS3ReplicationMetricsTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	creds := credentials.NewStaticCredentialsProvider("test", "test", "")
	c := s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	cw := cloudwatch.New(cloudwatch.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client, Credentials: creds})
	ctx := context.Background()

	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	env.Terraform(t, "plan", "-detailed-exitcode")

	from := time.Now().UTC().Truncate(time.Minute)
	put, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String("tf-replication-metrics-source"), Key: aws.String("metered.txt"),
		Body: strings.NewReader("data")})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		head, err := c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String("tf-replication-metrics-source"), Key: aws.String("metered.txt"),
			VersionId: put.VersionId})
		require.NoError(t, err)
		return head.ReplicationStatus == s3types.ReplicationStatusCompleted
	}, 30*time.Second, 50*time.Millisecond, "the version never replicated")

	out, err := cw.GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
		Namespace: aws.String("AWS/S3"), MetricName: aws.String("OperationsFailedReplication"),
		Dimensions: []cwtypes.Dimension{
			{Name: aws.String("SourceBucket"), Value: aws.String("tf-replication-metrics-source")},
			{Name: aws.String("DestinationBucket"), Value: aws.String("tf-replication-metrics-destination")},
			{Name: aws.String("RuleId"), Value: aws.String("metered")},
		},
		StartTime: aws.Time(from), EndTime: aws.Time(time.Now().UTC().Truncate(time.Minute).Add(time.Minute)), Period: aws.Int32(60),
		Statistics: []cwtypes.Statistic{cwtypes.StatisticSum, cwtypes.StatisticSampleCount},
	})
	require.NoError(t, err)
	var failed, operations float64
	for _, point := range out.Datapoints {
		failed += aws.ToFloat64(point.Sum)
		operations += aws.ToFloat64(point.SampleCount)
	}
	assert.Equal(t, 0.0, failed)
	assert.Equal(t, 1.0, operations)
}
