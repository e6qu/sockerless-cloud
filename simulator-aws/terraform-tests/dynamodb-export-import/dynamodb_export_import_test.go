package dynamodb_export_import_test

import (
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"sort"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// terraform-provider-aws creates a DynamoDB table by importing a CSV from
// Amazon S3 through import_table, turns point-in-time recovery on, and
// exports the table back to Amazon S3 through aws_dynamodb_table_export. The
// export's manifests and data file in the bucket carry the imported items.
func TestDynamoDBExportImportTerraform(t *testing.T) {
	ctx := context.Background()
	env := tfsim.Start(t, ".")
	s3Client := s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: aws.String(env.Endpoint), HTTPClient: env.Client,
		Credentials: credentials.NewStaticCredentialsProvider("test", "test", "")})

	env.Terraform(t, "init")
	env.Terraform(t, "apply", "-auto-approve")
	var raw map[string]struct {
		Value string `json:"value"`
	}
	require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &raw))
	outputs := map[string]string{}
	for key, value := range raw {
		outputs[key] = value.Value
	}
	assert.Equal(t, "true", outputs["pitr_enabled"])
	assert.Equal(t, "7", outputs["pitr_days"])
	assert.Equal(t, "COMPLETED", outputs["export_status"])
	assert.Equal(t, "3", outputs["export_item_count"])

	get := func(key string) []byte {
		t.Helper()
		out, err := s3Client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String("tf-dynamodb-transfer"), Key: aws.String(key)})
		require.NoError(t, err, key)
		defer out.Body.Close()
		body, err := io.ReadAll(out.Body)
		require.NoError(t, err)
		return body
	}
	summaryKey := outputs["export_manifest"]
	require.True(t, strings.HasPrefix(summaryKey, "exports/AWSDynamoDB/"), summaryKey)
	require.True(t, strings.HasSuffix(summaryKey, "/manifest-summary.json"), summaryKey)
	var summary struct {
		TableArn  string `json:"tableArn"`
		ItemCount int    `json:"itemCount"`
	}
	require.NoError(t, json.Unmarshal(get(summaryKey), &summary))
	assert.Equal(t, outputs["table_arn"], summary.TableArn)
	assert.Equal(t, 3, summary.ItemCount)

	var entry struct {
		DataFileS3Key string `json:"dataFileS3Key"`
	}
	require.NoError(t, json.Unmarshal(get(strings.TrimSuffix(summaryKey, "manifest-summary.json")+"manifest-files.json"), &entry))
	data, err := gzip.NewReader(strings.NewReader(string(get(entry.DataFileS3Key))))
	require.NoError(t, err)
	var items []string
	lines := bufio.NewScanner(data)
	for lines.Scan() {
		var line struct {
			Item map[string]map[string]string `json:"Item"`
		}
		require.NoError(t, json.Unmarshal(lines.Bytes(), &line))
		items = append(items, line.Item["order"]["S"]+"="+line.Item["total"]["S"])
	}
	require.NoError(t, lines.Err())
	sort.Strings(items)
	assert.Equal(t, []string{"ord-1=12", "ord-2=30", "ord-3=7"}, items)

	env.Terraform(t, "destroy", "-auto-approve")
}
