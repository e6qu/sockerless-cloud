package aws_sdk_test

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The export and import waiters poll on the SDK's own cadence.
const ddbJobWait = 10 * time.Minute

func ddbJobBucket(t *testing.T, bucket string) *s3.Client {
	t.Helper()
	c := s3Client()
	_, err := c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	return c
}

func ddbObject(t *testing.T, c *s3.Client, bucket, key string) []byte {
	t.Helper()
	out, err := c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	require.NoError(t, err, "s3://%s/%s", bucket, key)
	defer out.Body.Close()
	body, err := io.ReadAll(out.Body)
	require.NoError(t, err)
	return body
}

func ddbPutObject(t *testing.T, c *s3.Client, bucket, key string, body []byte) {
	t.Helper()
	_, err := c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), Body: bytes.NewReader(body)})
	require.NoError(t, err)
}

func ddbEnablePITR(t *testing.T, c *dynamodb.Client, table string) *ddbtypes.PointInTimeRecoveryDescription {
	t.Helper()
	out, err := c.UpdateContinuousBackups(ctx, &dynamodb.UpdateContinuousBackupsInput{
		TableName:                        aws.String(table),
		PointInTimeRecoverySpecification: &ddbtypes.PointInTimeRecoverySpecification{PointInTimeRecoveryEnabled: aws.Bool(true)},
	})
	require.NoError(t, err)
	return out.ContinuousBackupsDescription.PointInTimeRecoveryDescription
}

// ddbExportedData follows an export's manifests to its data file and returns
// the file's lines.
func ddbExportedData(t *testing.T, c *s3.Client, bucket string, export *ddbtypes.ExportDescription) (summary map[string]any, lines []string) {
	t.Helper()
	require.NoError(t, json.Unmarshal(ddbObject(t, c, bucket, aws.ToString(export.ExportManifest)), &summary))
	var files struct {
		ItemCount     int64  `json:"itemCount"`
		MD5Checksum   string `json:"md5Checksum"`
		ETag          string `json:"etag"`
		DataFileS3Key string `json:"dataFileS3Key"`
	}
	require.NoError(t, json.Unmarshal(ddbObject(t, c, bucket, summary["manifestFilesS3Key"].(string)), &files))
	compressed := ddbObject(t, c, bucket, files.DataFileS3Key)
	sum := md5.Sum(compressed)
	assert.Equal(t, base64.StdEncoding.EncodeToString(sum[:]), files.MD5Checksum)
	assert.Equal(t, aws.ToInt64(export.ItemCount), files.ItemCount)
	zr, err := gzip.NewReader(bytes.NewReader(compressed))
	require.NoError(t, err)
	data, err := io.ReadAll(zr)
	require.NoError(t, err)
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	return summary, lines
}

func ddbWaitExport(t *testing.T, c *dynamodb.Client, arn string) *ddbtypes.ExportDescription {
	t.Helper()
	out, err := dynamodb.NewExportCompletedWaiter(c).WaitForOutput(ctx, &dynamodb.DescribeExportInput{ExportArn: aws.String(arn)}, ddbJobWait)
	require.NoError(t, err)
	return out.ExportDescription
}

// TestDDB_ExportWritesTheTableAtAPointInTime exports a table, as it stood when
// point-in-time recovery was enabled and as it stands now, through the
// manifests and data files ddb-export-output.md.gz lays out.
func TestDDB_ExportWritesTheTableAtAPointInTime(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	const table, bucket = "ddb-export-pitr", "ddb-export-pitr-bucket"
	arn := ddbMakeTable(t, c, table)
	s3c := ddbJobBucket(t, bucket)
	putStreamItem(t, table, "a", "1")

	_, err := c.ExportTableToPointInTime(ctx, &dynamodb.ExportTableToPointInTimeInput{TableArn: aws.String(arn), S3Bucket: aws.String(bucket)})
	var unavailable *ddbtypes.PointInTimeRecoveryUnavailableException
	require.ErrorAs(t, err, &unavailable, "an export needs point-in-time recovery")

	pitr := ddbEnablePITR(t, c, table)
	assert.Equal(t, ddbtypes.PointInTimeRecoveryStatusEnabled, pitr.PointInTimeRecoveryStatus)
	assert.Equal(t, int32(35), aws.ToInt32(pitr.RecoveryPeriodInDays))
	enabledAt := aws.ToTime(pitr.EarliestRestorableDateTime)
	putStreamItem(t, table, "a", "2")
	putStreamItem(t, table, "b", "3")

	then, err := c.ExportTableToPointInTime(ctx, &dynamodb.ExportTableToPointInTimeInput{
		TableArn: aws.String(arn), S3Bucket: aws.String(bucket), S3Prefix: aws.String("then"), ExportTime: aws.Time(enabledAt),
	})
	require.NoError(t, err)
	assert.Equal(t, ddbtypes.ExportStatusInProgress, then.ExportDescription.ExportStatus)
	now, err := c.ExportTableToPointInTime(ctx, &dynamodb.ExportTableToPointInTimeInput{
		TableArn: aws.String(arn), S3Bucket: aws.String(bucket), S3Prefix: aws.String("now"), ExportFormat: ddbtypes.ExportFormatIon,
	})
	require.NoError(t, err)

	thenDone := ddbWaitExport(t, c, aws.ToString(then.ExportDescription.ExportArn))
	exportID := aws.ToString(thenDone.ExportArn)[strings.LastIndex(aws.ToString(thenDone.ExportArn), "/")+1:]
	assert.Equal(t, "then/AWSDynamoDB/"+exportID+"/manifest-summary.json", aws.ToString(thenDone.ExportManifest))
	summary, lines := ddbExportedData(t, s3c, bucket, thenDone)
	assert.Equal(t, "2020-06-30", summary["version"])
	assert.Equal(t, "DYNAMODB_JSON", summary["outputFormat"])
	assert.NotContains(t, summary, "exportType", "a full export's summary names no export type")
	assert.Equal(t, []string{`{"Item":{"pk":{"S":"a"},"v":{"S":"1"}}}`}, lines,
		"the export holds the table as it stood when point-in-time recovery was enabled")
	_, err = s3c.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("then/AWSDynamoDB/" + exportID + "/_started")})
	require.NoError(t, err)

	nowDone := ddbWaitExport(t, c, aws.ToString(now.ExportDescription.ExportArn))
	assert.Equal(t, int64(2), aws.ToInt64(nowDone.ItemCount))
	_, lines = ddbExportedData(t, s3c, bucket, nowDone)
	assert.ElementsMatch(t, []string{
		`$ion_1_0 {Item:{pk:"a",v:"2"}}`,
		`$ion_1_0 {Item:{pk:"b",v:"3"}}`,
	}, lines)

	exports, err := c.ListExports(ctx, &dynamodb.ListExportsInput{TableArn: aws.String(arn)})
	require.NoError(t, err)
	assert.Len(t, exports.ExportSummaries, 2)
}

// TestDDB_ExportRefusesAPeriodOutsideItsBounds refuses an export time outside
// the recovery window and an incremental period shorter than 15 minutes.
func TestDDB_ExportRefusesAPeriodOutsideItsBounds(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	const table = "ddb-export-bounds"
	arn := ddbMakeTable(t, c, table)
	pitr := ddbEnablePITR(t, c, table)
	enabledAt := aws.ToTime(pitr.EarliestRestorableDateTime)

	_, err := c.ExportTableToPointInTime(ctx, &dynamodb.ExportTableToPointInTimeInput{
		TableArn: aws.String(arn), S3Bucket: aws.String("unused"), ExportTime: aws.Time(enabledAt.Add(-time.Hour)),
	})
	var invalidTime *ddbtypes.InvalidExportTimeException
	require.ErrorAs(t, err, &invalidTime)

	_, err = c.ExportTableToPointInTime(ctx, &dynamodb.ExportTableToPointInTimeInput{
		TableArn: aws.String(arn), S3Bucket: aws.String("unused"), ExportType: ddbtypes.ExportTypeIncrementalExport,
		IncrementalExportSpecification: &ddbtypes.IncrementalExportSpecification{
			ExportFromTime: aws.Time(enabledAt), ExportToTime: aws.Time(enabledAt.Add(time.Minute)),
		},
	})
	require.ErrorContains(t, err, "at least 15 minutes")
}

// TestDDB_ExportFailsOnABucketThatDoesNotExist ends the export FAILED with
// Amazon S3's error.
func TestDDB_ExportFailsOnABucketThatDoesNotExist(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	const table = "ddb-export-nobucket"
	arn := ddbMakeTable(t, c, table)
	ddbEnablePITR(t, c, table)
	out, err := c.ExportTableToPointInTime(ctx, &dynamodb.ExportTableToPointInTimeInput{TableArn: aws.String(arn), S3Bucket: aws.String("ddb-export-no-such-bucket")})
	require.NoError(t, err)
	_, err = dynamodb.NewExportCompletedWaiter(c).WaitForOutput(ctx, &dynamodb.DescribeExportInput{ExportArn: out.ExportDescription.ExportArn}, ddbJobWait)
	require.Error(t, err)
	described, err := c.DescribeExport(ctx, &dynamodb.DescribeExportInput{ExportArn: out.ExportDescription.ExportArn})
	require.NoError(t, err)
	assert.Equal(t, ddbtypes.ExportStatusFailed, described.ExportDescription.ExportStatus)
	assert.Equal(t, "S3NoSuchBucket", aws.ToString(described.ExportDescription.FailureCode), aws.ToString(described.ExportDescription.FailureMessage))
}

// TestDDB_RestoreTableToPointInTime restores the table as it stood when
// point-in-time recovery was enabled, and a deleted table leaves its system
// backup.
func TestDDB_RestoreTableToPointInTime(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	const table, restored = "ddb-pitr-at-src", "ddb-pitr-at-restored"
	ddbMakeTable(t, c, table)
	putStreamItem(t, table, "a", "1")
	pitr := ddbEnablePITR(t, c, table)
	putStreamItem(t, table, "a", "2")

	t.Cleanup(func() { _, _ = c.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(restored)}) })
	_, err := c.RestoreTableToPointInTime(ctx, &dynamodb.RestoreTableToPointInTimeInput{
		SourceTableName: aws.String(table), TargetTableName: aws.String(restored), RestoreDateTime: pitr.EarliestRestorableDateTime,
	})
	require.NoError(t, err)
	item, err := c.GetItem(ctx, &dynamodb.GetItemInput{TableName: aws.String(restored), Key: map[string]ddbtypes.AttributeValue{"pk": &ddbtypes.AttributeValueMemberS{Value: "a"}}})
	require.NoError(t, err)
	assert.Equal(t, "1", item.Item["v"].(*ddbtypes.AttributeValueMemberS).Value)

	_, err = c.RestoreTableToPointInTime(ctx, &dynamodb.RestoreTableToPointInTimeInput{
		SourceTableName: aws.String(table), TargetTableName: aws.String(restored + "-early"),
		RestoreDateTime: aws.Time(aws.ToTime(pitr.EarliestRestorableDateTime).Add(-time.Hour)),
	})
	var invalidTime *ddbtypes.InvalidRestoreTimeException
	require.ErrorAs(t, err, &invalidTime)

	_, err = c.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(table)})
	require.NoError(t, err)
	backups, err := c.ListBackups(ctx, &dynamodb.ListBackupsInput{TableName: aws.String(table), BackupType: ddbtypes.BackupTypeFilterSystem})
	require.NoError(t, err)
	require.Len(t, backups.BackupSummaries, 1)
	assert.Equal(t, table+"$DeletedTableBackup", aws.ToString(backups.BackupSummaries[0].BackupName))
	user, err := c.ListBackups(ctx, &dynamodb.ListBackupsInput{TableName: aws.String(table)})
	require.NoError(t, err)
	assert.Empty(t, user.BackupSummaries, "ListBackups lists USER backups unless asked otherwise")
}

func ddbImportParameters(table string) *ddbtypes.TableCreationParameters {
	return &ddbtypes.TableCreationParameters{
		TableName: aws.String(table),
		AttributeDefinitions: []ddbtypes.AttributeDefinition{
			{AttributeName: aws.String("pk"), AttributeType: ddbtypes.ScalarAttributeTypeS},
			{AttributeName: aws.String("n"), AttributeType: ddbtypes.ScalarAttributeTypeN},
		},
		KeySchema: []ddbtypes.KeySchemaElement{
			{AttributeName: aws.String("pk"), KeyType: ddbtypes.KeyTypeHash},
			{AttributeName: aws.String("n"), KeyType: ddbtypes.KeyTypeRange},
		},
		BillingMode: ddbtypes.BillingModePayPerRequest,
	}
}

func ddbImport(t *testing.T, c *dynamodb.Client, input *dynamodb.ImportTableInput) *ddbtypes.ImportTableDescription {
	t.Helper()
	table := aws.ToString(input.TableCreationParameters.TableName)
	t.Cleanup(func() { _, _ = c.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(table)}) })
	out, err := c.ImportTable(ctx, input)
	require.NoError(t, err)
	assert.Equal(t, ddbtypes.ImportStatusInProgress, out.ImportTableDescription.ImportStatus)
	described, err := dynamodb.NewImportCompletedWaiter(c).WaitForOutput(ctx, &dynamodb.DescribeImportInput{ImportArn: out.ImportTableDescription.ImportArn}, ddbJobWait)
	if err != nil {
		final, derr := c.DescribeImport(ctx, &dynamodb.DescribeImportInput{ImportArn: out.ImportTableDescription.ImportArn})
		require.NoError(t, derr)
		return final.ImportTableDescription
	}
	return described.ImportTableDescription
}

func ddbScanValues(t *testing.T, c *dynamodb.Client, table string) map[string]string {
	t.Helper()
	out, err := c.Scan(ctx, &dynamodb.ScanInput{TableName: aws.String(table)})
	require.NoError(t, err)
	values := map[string]string{}
	for _, item := range out.Items {
		pk := item["pk"].(*ddbtypes.AttributeValueMemberS).Value
		n := item["n"].(*ddbtypes.AttributeValueMemberN).Value
		v := ""
		if s, ok := item["v"].(*ddbtypes.AttributeValueMemberS); ok {
			v = s.Value
		}
		values[pk+"/"+n] = v
	}
	return values
}

func ddbGzip(t *testing.T, data string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, err := zw.Write([]byte(data))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

// TestDDB_ImportLoadsEachFormat imports CSV compressed with GZIP, DynamoDB
// JSON compressed with ZSTD, and uncompressed Amazon Ion
// (ddb-import-format.md.gz).
func TestDDB_ImportLoadsEachFormat(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	const bucket = "ddb-import-formats"
	s3c := ddbJobBucket(t, bucket)

	ddbPutObject(t, s3c, bucket, "csv/part-1.csv.gz", ddbGzip(t, "pk,n,v\na,1,\"x, \"\"quoted\"\"\"\nb,2,\n"))
	ddbPutObject(t, s3c, bucket, "csv/part-2.csv.gz", ddbGzip(t, "pk,n,v\nc,3,z\n"))
	csvDone := ddbImport(t, c, &dynamodb.ImportTableInput{
		InputFormat: ddbtypes.InputFormatCsv, InputCompressionType: ddbtypes.InputCompressionTypeGzip,
		S3BucketSource:          &ddbtypes.S3BucketSource{S3Bucket: aws.String(bucket), S3KeyPrefix: aws.String("csv/")},
		TableCreationParameters: ddbImportParameters("ddb-import-csv"),
	})
	assert.Equal(t, ddbtypes.ImportStatusCompleted, csvDone.ImportStatus)
	assert.Equal(t, int64(3), csvDone.ImportedItemCount)
	assert.Equal(t, map[string]string{"a/1": `x, "quoted"`, "b/2": "", "c/3": "z"}, ddbScanValues(t, c, "ddb-import-csv"),
		"an empty column stays out of the item")

	encoder, err := zstd.NewWriter(nil)
	require.NoError(t, err)
	ddbPutObject(t, s3c, bucket, "json/data", encoder.EncodeAll([]byte(
		`{"Item":{"pk":{"S":"a"},"n":{"N":"1"},"v":{"S":"json"}}}`+"\n"+`{"Item":{"pk":{"S":"b"},"n":{"N":"2"}}}`+"\n"), nil))
	jsonDone := ddbImport(t, c, &dynamodb.ImportTableInput{
		InputFormat: ddbtypes.InputFormatDynamodbJson, InputCompressionType: ddbtypes.InputCompressionTypeZstd,
		S3BucketSource:          &ddbtypes.S3BucketSource{S3Bucket: aws.String(bucket), S3KeyPrefix: aws.String("json/data")},
		TableCreationParameters: ddbImportParameters("ddb-import-json"),
	})
	assert.Equal(t, ddbtypes.ImportStatusCompleted, jsonDone.ImportStatus)
	assert.Equal(t, map[string]string{"a/1": "json", "b/2": ""}, ddbScanValues(t, c, "ddb-import-json"))

	ddbPutObject(t, s3c, bucket, "ion/data.ion", []byte(
		"$ion_1_0 {Item:{pk:\"a\",n:1.,v:\"ion\",tags:$dynamodb_SS::[\"t1\",\"t2\"]}}\n$ion_1_0 [{Item:{pk:\"b\",n:2d1}}]\n"))
	ionDone := ddbImport(t, c, &dynamodb.ImportTableInput{
		InputFormat:             ddbtypes.InputFormatIon,
		S3BucketSource:          &ddbtypes.S3BucketSource{S3Bucket: aws.String(bucket), S3KeyPrefix: aws.String("ion/")},
		TableCreationParameters: ddbImportParameters("ddb-import-ion"),
	})
	assert.Equal(t, ddbtypes.ImportStatusCompleted, ionDone.ImportStatus)
	assert.Equal(t, map[string]string{"a/1": "ion", "b/20": ""}, ddbScanValues(t, c, "ddb-import-ion"))
	got, err := c.GetItem(ctx, &dynamodb.GetItemInput{TableName: aws.String("ddb-import-ion"), Key: map[string]ddbtypes.AttributeValue{
		"pk": &ddbtypes.AttributeValueMemberS{Value: "a"}, "n": &ddbtypes.AttributeValueMemberN{Value: "1"},
	}})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"t1", "t2"}, got.Item["tags"].(*ddbtypes.AttributeValueMemberSS).Value)

	imports, err := c.ListImports(ctx, &dynamodb.ListImportsInput{TableArn: ionDone.TableArn})
	require.NoError(t, err)
	require.Len(t, imports.ImportSummaryList, 1)
	assert.Equal(t, ionDone.ImportArn, imports.ImportSummaryList[0].ImportArn)
}

// TestDDB_ImportLogsItemsThatFailValidation skips an item without the
// partition key, ends FAILED with ItemValidationError and logs the item to
// /aws-dynamodb/imports (ddb-import-validation.md.gz).
func TestDDB_ImportLogsItemsThatFailValidation(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	const bucket, table = "ddb-import-invalid", "ddb-import-invalid"
	s3c := ddbJobBucket(t, bucket)
	ddbPutObject(t, s3c, bucket, "rows.csv", []byte("title,n\nno key,1\n"))
	ddbPutObject(t, s3c, bucket, "rows-ok.csv", []byte("pk,n\nok,1\n"))

	done := ddbImport(t, c, &dynamodb.ImportTableInput{
		InputFormat:             ddbtypes.InputFormatCsv,
		S3BucketSource:          &ddbtypes.S3BucketSource{S3Bucket: aws.String(bucket), S3KeyPrefix: aws.String("rows")},
		TableCreationParameters: ddbImportParameters(table),
	})
	assert.Equal(t, ddbtypes.ImportStatusFailed, done.ImportStatus)
	assert.Equal(t, "ItemValidationError", aws.ToString(done.FailureCode))
	assert.Equal(t, int64(1), done.ErrorCount)
	assert.Equal(t, int64(2), done.ProcessedItemCount)
	assert.Equal(t, int64(1), done.ImportedItemCount)
	assert.Equal(t, map[string]string{"ok/1": ""}, ddbScanValues(t, c, table), "the table keeps what the import loaded")

	importID := aws.ToString(done.ImportArn)[strings.LastIndex(aws.ToString(done.ImportArn), "/")+1:]
	logs := cloudwatchlogs.NewFromConfig(sdkConfig(), func(o *cloudwatchlogs.Options) { o.BaseEndpoint = aws.String(simEndpoint("logs")) })
	events, err := logs.GetLogEvents(ctx, &cloudwatchlogs.GetLogEventsInput{
		LogGroupName: aws.String("/aws-dynamodb/imports"), LogStreamName: aws.String(importID + "/error"), StartFromHead: aws.Bool(true),
	})
	require.NoError(t, err)
	require.Len(t, events.Events, 1)
	var logged struct {
		ItemS3Pointer struct {
			Bucket    string `json:"bucket"`
			Key       string `json:"key"`
			ItemIndex int    `json:"itemIndex"`
		} `json:"itemS3Pointer"`
		ImportArn     string   `json:"importArn"`
		ErrorMessages []string `json:"errorMessages"`
	}
	require.NoError(t, json.Unmarshal([]byte(aws.ToString(events.Events[0].Message)), &logged))
	assert.Equal(t, "rows.csv", logged.ItemS3Pointer.Key)
	assert.Equal(t, 0, logged.ItemS3Pointer.ItemIndex)
	assert.Equal(t, []string{"One or more parameter values were invalid: Missing the key pk in the item"}, logged.ErrorMessages)
}

// TestDDB_ImportRefusesWhatItCannotCreate refuses an existing table, and an
// import from a bucket that does not exist fails without creating its table.
func TestDDB_ImportRefusesWhatItCannotCreate(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	const existing = "ddb-import-existing"
	ddbMakeTable(t, c, existing)
	_, err := c.ImportTable(ctx, &dynamodb.ImportTableInput{
		InputFormat:             ddbtypes.InputFormatCsv,
		S3BucketSource:          &ddbtypes.S3BucketSource{S3Bucket: aws.String("ddb-import-any")},
		TableCreationParameters: ddbImportParameters(existing),
	})
	var inUse *ddbtypes.ResourceInUseException
	require.ErrorAs(t, err, &inUse)

	done := ddbImport(t, c, &dynamodb.ImportTableInput{
		InputFormat:             ddbtypes.InputFormatCsv,
		S3BucketSource:          &ddbtypes.S3BucketSource{S3Bucket: aws.String("ddb-import-no-such-bucket")},
		TableCreationParameters: ddbImportParameters("ddb-import-nobucket"),
	})
	assert.Equal(t, ddbtypes.ImportStatusFailed, done.ImportStatus)
	assert.Equal(t, "S3NoSuchBucket", aws.ToString(done.FailureCode))
	_, err = c.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: aws.String("ddb-import-nobucket")})
	var missing *ddbtypes.ResourceNotFoundException
	require.True(t, errors.As(err, &missing), "a failed source leaves no table: %v", err)
}

// TestDDB_ImportReadsAnExport imports a DynamoDB JSON export's data files
// into a new table.
func TestDDB_ImportReadsAnExport(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	const table, bucket = "ddb-roundtrip-src", "ddb-roundtrip"
	arn := ddbMakeTable(t, c, table)
	ddbJobBucket(t, bucket)
	putStreamItem(t, table, "a", "1")
	putStreamItem(t, table, "b", "2")
	ddbEnablePITR(t, c, table)
	out, err := c.ExportTableToPointInTime(ctx, &dynamodb.ExportTableToPointInTimeInput{TableArn: aws.String(arn), S3Bucket: aws.String(bucket), S3Prefix: aws.String("x")})
	require.NoError(t, err)
	done := ddbWaitExport(t, c, aws.ToString(out.ExportDescription.ExportArn))
	exportID := aws.ToString(done.ExportArn)[strings.LastIndex(aws.ToString(done.ExportArn), "/")+1:]

	params := ddbImportParameters("ddb-roundtrip-dst")
	params.AttributeDefinitions = params.AttributeDefinitions[:1]
	params.KeySchema = params.KeySchema[:1]
	imported := ddbImport(t, c, &dynamodb.ImportTableInput{
		InputFormat: ddbtypes.InputFormatDynamodbJson, InputCompressionType: ddbtypes.InputCompressionTypeGzip,
		S3BucketSource:          &ddbtypes.S3BucketSource{S3Bucket: aws.String(bucket), S3KeyPrefix: aws.String("x/AWSDynamoDB/" + exportID + "/data/")},
		TableCreationParameters: params,
	})
	assert.Equal(t, ddbtypes.ImportStatusCompleted, imported.ImportStatus)
	assert.Equal(t, int64(2), imported.ImportedItemCount)
	scanned, err := c.Scan(ctx, &dynamodb.ScanInput{TableName: aws.String("ddb-roundtrip-dst")})
	require.NoError(t, err)
	assert.Len(t, scanned.Items, 2)
}

// TestDDB_ClientTokensRepeatAJob expects ExportTableToPointInTime and
// ImportTable to answer a retry under the same ClientToken with the job the
// first request started, and to refuse the token with other parameters.
func TestDDB_ClientTokensRepeatAJob(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	const table, bucket = "ddb-export-token", "ddb-export-token-bucket"
	arn := ddbMakeTable(t, c, table)
	s3c := ddbJobBucket(t, bucket)
	ddbEnablePITR(t, c, table)

	export := func(prefix string) (*dynamodb.ExportTableToPointInTimeOutput, error) {
		return c.ExportTableToPointInTime(ctx, &dynamodb.ExportTableToPointInTimeInput{
			TableArn: aws.String(arn), S3Bucket: aws.String(bucket), S3Prefix: aws.String(prefix), ClientToken: aws.String("export-token"),
		})
	}
	first, err := export("one")
	require.NoError(t, err)
	retry, err := export("one")
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(first.ExportDescription.ExportArn), aws.ToString(retry.ExportDescription.ExportArn))
	assert.Equal(t, "export-token", aws.ToString(retry.ExportDescription.ClientToken))
	_, err = export("two")
	var exportConflict *ddbtypes.ExportConflictException
	require.ErrorAs(t, err, &exportConflict)
	ddbWaitExport(t, c, aws.ToString(first.ExportDescription.ExportArn))

	const imported = "ddb-import-token"
	ddbPutObject(t, s3c, bucket, "csv/data.csv", []byte("pk,n\na,1\n"))
	t.Cleanup(func() { _, _ = c.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(imported)}) })
	importFrom := func(prefix string) (*dynamodb.ImportTableOutput, error) {
		return c.ImportTable(ctx, &dynamodb.ImportTableInput{
			ClientToken:             aws.String("import-token"),
			InputFormat:             ddbtypes.InputFormatCsv,
			S3BucketSource:          &ddbtypes.S3BucketSource{S3Bucket: aws.String(bucket), S3KeyPrefix: aws.String(prefix)},
			TableCreationParameters: ddbImportParameters(imported),
		})
	}
	started, err := importFrom("csv")
	require.NoError(t, err)
	again, err := importFrom("csv")
	require.NoError(t, err, "a retry repeats the import rather than refusing the table it is creating")
	assert.Equal(t, aws.ToString(started.ImportTableDescription.ImportArn), aws.ToString(again.ImportTableDescription.ImportArn))
	_, err = importFrom("other")
	var importConflict *ddbtypes.ImportConflictException
	require.ErrorAs(t, err, &importConflict)
	done, err := dynamodb.NewImportCompletedWaiter(c).WaitForOutput(ctx,
		&dynamodb.DescribeImportInput{ImportArn: started.ImportTableDescription.ImportArn}, ddbJobWait)
	require.NoError(t, err)
	assert.Equal(t, int64(1), done.ImportTableDescription.ImportedItemCount, "the retry imported nothing twice")
}
