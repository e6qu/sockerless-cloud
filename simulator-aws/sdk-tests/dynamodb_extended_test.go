package aws_sdk_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	ddbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/kinesis"
	kinesistypes "github.com/aws/aws-sdk-go-v2/service/kinesis/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ddbMakeTable(t *testing.T, c *dynamodb.Client, name string) string {
	t.Helper()
	out, err := c.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName: aws.String(name),
		AttributeDefinitions: []ddbtypes.AttributeDefinition{
			{AttributeName: aws.String("pk"), AttributeType: ddbtypes.ScalarAttributeTypeS},
		},
		KeySchema: []ddbtypes.KeySchemaElement{
			{AttributeName: aws.String("pk"), KeyType: ddbtypes.KeyTypeHash},
		},
		BillingMode: ddbtypes.BillingModePayPerRequest,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(name)}) })
	return aws.ToString(out.TableDescription.TableArn)
}

// TestDDB_BackupLifecycle expects a backup of a populated table to restore into
// a new table carrying the original item.
func TestDDB_BackupLifecycle(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	table := "ddb-bk-src"
	ddbMakeTable(t, c, table)

	_, err := c.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(table),
		Item: map[string]ddbtypes.AttributeValue{
			"pk":  &ddbtypes.AttributeValueMemberS{Value: "item1"},
			"val": &ddbtypes.AttributeValueMemberN{Value: "42"},
		},
	})
	require.NoError(t, err)

	cb, err := c.CreateBackup(ctx, &dynamodb.CreateBackupInput{
		TableName:  aws.String(table),
		BackupName: aws.String("daily"),
	})
	require.NoError(t, err)
	require.NotNil(t, cb.BackupDetails)
	backupArn := aws.ToString(cb.BackupDetails.BackupArn)
	assert.Contains(t, backupArn, ":table/"+table+"/backup/")
	assert.Equal(t, ddbtypes.BackupStatusAvailable, cb.BackupDetails.BackupStatus)

	db, err := c.DescribeBackup(ctx, &dynamodb.DescribeBackupInput{BackupArn: aws.String(backupArn)})
	require.NoError(t, err)
	require.NotNil(t, db.BackupDescription)
	require.NotNil(t, db.BackupDescription.SourceTableDetails)
	assert.Equal(t, table, aws.ToString(db.BackupDescription.SourceTableDetails.TableName))

	lb, err := c.ListBackups(ctx, &dynamodb.ListBackupsInput{TableName: aws.String(table)})
	require.NoError(t, err)
	found := false
	for _, s := range lb.BackupSummaries {
		if aws.ToString(s.BackupArn) == backupArn {
			found = true
		}
	}
	assert.True(t, found, "ListBackups must include the created backup")

	restored := "ddb-bk-restored"
	t.Cleanup(func() { _, _ = c.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(restored)}) })
	rb, err := c.RestoreTableFromBackup(ctx, &dynamodb.RestoreTableFromBackupInput{
		BackupArn:       aws.String(backupArn),
		TargetTableName: aws.String(restored),
	})
	require.NoError(t, err)
	require.NotNil(t, rb.TableDescription)
	assert.Equal(t, restored, aws.ToString(rb.TableDescription.TableName))

	gi, err := c.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(restored),
		Key:       map[string]ddbtypes.AttributeValue{"pk": &ddbtypes.AttributeValueMemberS{Value: "item1"}},
	})
	require.NoError(t, err)
	require.NotEmpty(t, gi.Item, "restored table must carry the backed-up item")
	assert.Equal(t, "42", gi.Item["val"].(*ddbtypes.AttributeValueMemberN).Value)

	_, err = c.DeleteBackup(ctx, &dynamodb.DeleteBackupInput{BackupArn: aws.String(backupArn)})
	require.NoError(t, err)
	_, err = c.DescribeBackup(ctx, &dynamodb.DescribeBackupInput{BackupArn: aws.String(backupArn)})
	require.Error(t, err, "deleted backup must DescribeBackup→BackupNotFoundException")
}

func TestDDB_RestoreToPointInTime(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	table := "ddb-pitr-src"
	ddbMakeTable(t, c, table)

	_, err := c.UpdateContinuousBackups(ctx, &dynamodb.UpdateContinuousBackupsInput{
		TableName: aws.String(table),
		PointInTimeRecoverySpecification: &ddbtypes.PointInTimeRecoverySpecification{
			PointInTimeRecoveryEnabled: aws.Bool(true),
		},
	})
	require.NoError(t, err)

	_, err = c.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(table),
		Item:      map[string]ddbtypes.AttributeValue{"pk": &ddbtypes.AttributeValueMemberS{Value: "x"}},
	})
	require.NoError(t, err)

	target := "ddb-pitr-restored"
	t.Cleanup(func() { _, _ = c.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(target)}) })
	out, err := c.RestoreTableToPointInTime(ctx, &dynamodb.RestoreTableToPointInTimeInput{
		SourceTableName: aws.String(table),
		TargetTableName: aws.String(target),
	})
	require.NoError(t, err)
	require.NotNil(t, out.TableDescription)
	assert.Equal(t, target, aws.ToString(out.TableDescription.TableName))

	gi, err := c.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(target),
		Key:       map[string]ddbtypes.AttributeValue{"pk": &ddbtypes.AttributeValueMemberS{Value: "x"}},
	})
	require.NoError(t, err)
	require.NotEmpty(t, gi.Item)
}

func TestDDB_GlobalTables(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	table := uniquename.New("ddb-gt")
	ddbMakeTable(t, c, table)

	cg, err := c.CreateGlobalTable(ctx, &dynamodb.CreateGlobalTableInput{
		GlobalTableName: aws.String(table),
		ReplicationGroup: []ddbtypes.Replica{
			{RegionName: aws.String("us-east-1")},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, cg.GlobalTableDescription)
	assert.Len(t, cg.GlobalTableDescription.ReplicationGroup, 1)

	dg, err := c.DescribeGlobalTable(ctx, &dynamodb.DescribeGlobalTableInput{GlobalTableName: aws.String(table)})
	require.NoError(t, err)
	assert.Equal(t, table, aws.ToString(dg.GlobalTableDescription.GlobalTableName))

	lg, err := c.ListGlobalTables(ctx, &dynamodb.ListGlobalTablesInput{})
	require.NoError(t, err)
	names := map[string]bool{}
	for _, g := range lg.GlobalTables {
		names[aws.ToString(g.GlobalTableName)] = true
	}
	assert.True(t, names[table])

	ug, err := c.UpdateGlobalTable(ctx, &dynamodb.UpdateGlobalTableInput{
		GlobalTableName: aws.String(table),
		ReplicaUpdates: []ddbtypes.ReplicaUpdate{
			{Create: &ddbtypes.CreateReplicaAction{RegionName: aws.String("us-west-2")}},
		},
	})
	require.NoError(t, err)
	assert.Len(t, ug.GlobalTableDescription.ReplicationGroup, 2)

	dgs, err := c.DescribeGlobalTableSettings(ctx, &dynamodb.DescribeGlobalTableSettingsInput{
		GlobalTableName: aws.String(table),
	})
	require.NoError(t, err)
	assert.Equal(t, table, aws.ToString(dgs.GlobalTableName))
	assert.Len(t, dgs.ReplicaSettings, 2)

	ugs, err := c.UpdateGlobalTableSettings(ctx, &dynamodb.UpdateGlobalTableSettingsInput{
		GlobalTableName:                          aws.String(table),
		GlobalTableProvisionedWriteCapacityUnits: aws.Int64(10),
	})
	require.NoError(t, err)
	assert.Equal(t, table, aws.ToString(ugs.GlobalTableName))

	uas, err := c.UpdateTableReplicaAutoScaling(ctx, &dynamodb.UpdateTableReplicaAutoScalingInput{
		TableName: aws.String(table),
	})
	require.NoError(t, err)
	require.NotNil(t, uas.TableAutoScalingDescription)
	assert.Equal(t, table, aws.ToString(uas.TableAutoScalingDescription.TableName))

	das, err := c.DescribeTableReplicaAutoScaling(ctx, &dynamodb.DescribeTableReplicaAutoScalingInput{
		TableName: aws.String(table),
	})
	require.NoError(t, err)
	require.NotNil(t, das.TableAutoScalingDescription)
	assert.NotEmpty(t, das.TableAutoScalingDescription.Replicas)
}

func TestDDB_ResourcePolicy(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	table := "ddb-rp"
	arn := ddbMakeTable(t, c, table)

	policy := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"*"},"Action":"dynamodb:GetItem","Resource":"` + arn + `"}]}`
	pp, err := c.PutResourcePolicy(ctx, &dynamodb.PutResourcePolicyInput{
		ResourceArn: aws.String(arn),
		Policy:      aws.String(policy),
	})
	require.NoError(t, err)
	assert.NotEmpty(t, aws.ToString(pp.RevisionId))

	gp, err := c.GetResourcePolicy(ctx, &dynamodb.GetResourcePolicyInput{ResourceArn: aws.String(arn)})
	require.NoError(t, err)
	assert.JSONEq(t, policy, aws.ToString(gp.Policy))

	_, err = c.DeleteResourcePolicy(ctx, &dynamodb.DeleteResourcePolicyInput{ResourceArn: aws.String(arn)})
	require.NoError(t, err)
	_, err = c.GetResourcePolicy(ctx, &dynamodb.GetResourcePolicyInput{ResourceArn: aws.String(arn)})
	requireAWSErrorCode(t, err, "PolicyNotFoundException")
}

// TestDDB_KinesisStreaming replicates a table's item modifications to a
// Kinesis data stream, each record carrying the item's images and its
// ApproximateCreationDateTime in the destination's precision (ddb-kds.md.gz).
func TestDDB_KinesisStreaming(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	kc := kinesisClient()
	table := "ddb-kinesis"
	ddbMakeTable(t, c, table)
	streamArn := ddbKinesisStream(t, "ddb-changes")

	en, err := c.EnableKinesisStreamingDestination(ctx, &dynamodb.EnableKinesisStreamingDestinationInput{
		TableName: aws.String(table),
		StreamArn: aws.String(streamArn),
	})
	require.NoError(t, err)
	assert.Equal(t, table, aws.ToString(en.TableName))
	assert.Equal(t, ddbtypes.ApproximateCreationDateTimePrecisionMillisecond,
		en.EnableKinesisStreamingConfiguration.ApproximateCreationDateTimePrecision, "milliseconds by default")

	dk, err := c.DescribeKinesisStreamingDestination(ctx, &dynamodb.DescribeKinesisStreamingDestinationInput{
		TableName: aws.String(table),
	})
	require.NoError(t, err)
	require.Len(t, dk.KinesisDataStreamDestinations, 1)
	assert.Equal(t, streamArn, aws.ToString(dk.KinesisDataStreamDestinations[0].StreamArn))
	assert.Equal(t, ddbtypes.DestinationStatusActive, dk.KinesisDataStreamDestinations[0].DestinationStatus)

	_, err = c.EnableKinesisStreamingDestination(ctx, &dynamodb.EnableKinesisStreamingDestinationInput{
		TableName: aws.String(table),
		StreamArn: aws.String(ddbKinesisStream(t, "ddb-changes-second")),
	})
	requireAWSErrorCode(t, err, "ValidationException")

	putStreamItem(t, table, "a", "1")
	putStreamItem(t, table, "a", "2")
	shards, err := kc.ListShards(ctx, &kinesis.ListShardsInput{StreamARN: aws.String(streamArn)})
	require.NoError(t, err)
	require.Len(t, shards.Shards, 1)
	iterator, err := kc.GetShardIterator(ctx, &kinesis.GetShardIteratorInput{
		StreamARN: aws.String(streamArn), ShardId: shards.Shards[0].ShardId,
		ShardIteratorType: kinesistypes.ShardIteratorTypeTrimHorizon,
	})
	require.NoError(t, err)
	page, err := kc.GetRecords(ctx, &kinesis.GetRecordsInput{StreamARN: aws.String(streamArn), ShardIterator: iterator.ShardIterator})
	require.NoError(t, err)
	require.Len(t, page.Records, 2)
	inserted, modified := ddbKinesisChange(t, page.Records[0].Data), ddbKinesisChange(t, page.Records[1].Data)
	assert.Equal(t, "INSERT", inserted.EventName)
	assert.Equal(t, table, inserted.TableName)
	assert.Equal(t, "aws:dynamodb", inserted.EventSource)
	assert.Equal(t, "1", inserted.DynamoDB.NewImage["v"]["S"])
	assert.Nil(t, inserted.DynamoDB.OldImage)
	assert.Equal(t, "MILLISECOND", inserted.DynamoDB.ApproximateCreationDateTimePrecision)
	assert.InDelta(t, time.Now().UnixMilli(), inserted.DynamoDB.ApproximateCreationDateTime, float64(time.Minute.Milliseconds()))
	assert.Equal(t, "MODIFY", modified.EventName)
	assert.Equal(t, "1", modified.DynamoDB.OldImage["v"]["S"], "a record carries the item before the modification")
	assert.Equal(t, "2", modified.DynamoDB.NewImage["v"]["S"])

	uk, err := c.UpdateKinesisStreamingDestination(ctx, &dynamodb.UpdateKinesisStreamingDestinationInput{
		TableName: aws.String(table),
		StreamArn: aws.String(streamArn),
		UpdateKinesisStreamingConfiguration: &ddbtypes.UpdateKinesisStreamingConfiguration{
			ApproximateCreationDateTimePrecision: ddbtypes.ApproximateCreationDateTimePrecisionMicrosecond,
		},
	})
	require.NoError(t, err)
	assert.Equal(t, table, aws.ToString(uk.TableName))
	putStreamItem(t, table, "a", "3")
	page, err = kc.GetRecords(ctx, &kinesis.GetRecordsInput{StreamARN: aws.String(streamArn), ShardIterator: page.NextShardIterator})
	require.NoError(t, err)
	require.Len(t, page.Records, 1)
	micro := ddbKinesisChange(t, page.Records[0].Data)
	assert.Equal(t, "MICROSECOND", micro.DynamoDB.ApproximateCreationDateTimePrecision)
	assert.InDelta(t, time.Now().UnixMicro(), micro.DynamoDB.ApproximateCreationDateTime, float64(time.Minute.Microseconds()))

	_, err = c.DisableKinesisStreamingDestination(ctx, &dynamodb.DisableKinesisStreamingDestinationInput{
		TableName: aws.String(table),
		StreamArn: aws.String(streamArn),
	})
	require.NoError(t, err)
	dk2, err := c.DescribeKinesisStreamingDestination(ctx, &dynamodb.DescribeKinesisStreamingDestinationInput{
		TableName: aws.String(table),
	})
	require.NoError(t, err)
	require.Len(t, dk2.KinesisDataStreamDestinations, 1)
	assert.Equal(t, ddbtypes.DestinationStatusDisabled, dk2.KinesisDataStreamDestinations[0].DestinationStatus)
	putStreamItem(t, table, "a", "4")
	page, err = kc.GetRecords(ctx, &kinesis.GetRecordsInput{StreamARN: aws.String(streamArn), ShardIterator: page.NextShardIterator})
	require.NoError(t, err)
	assert.Empty(t, page.Records, "a disabled destination receives nothing")
}

// ddbKinesisStream creates a one-shard Kinesis data stream and gives its ARN.
func ddbKinesisStream(t *testing.T, name string) string {
	t.Helper()
	kc := kinesisClient()
	_, err := kc.CreateStream(ctx, &kinesis.CreateStreamInput{StreamName: aws.String(name), ShardCount: aws.Int32(1)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = kc.DeleteStream(ctx, &kinesis.DeleteStreamInput{StreamName: aws.String(name)}) })
	require.NoError(t, kinesis.NewStreamExistsWaiter(kc, func(o *kinesis.StreamExistsWaiterOptions) {
		o.MinDelay, o.MaxDelay = waiterMinDelay, waiterMaxDelay
	}).Wait(ctx, &kinesis.DescribeStreamInput{StreamName: aws.String(name)}, 2*time.Minute))
	described, err := kc.DescribeStreamSummary(ctx, &kinesis.DescribeStreamSummaryInput{StreamName: aws.String(name)})
	require.NoError(t, err)
	return aws.ToString(described.StreamDescriptionSummary.StreamARN)
}

type ddbKinesisRecord struct {
	EventName   string `json:"eventName"`
	EventSource string `json:"eventSource"`
	TableName   string `json:"tableName"`
	DynamoDB    struct {
		ApproximateCreationDateTime          float64                      `json:"ApproximateCreationDateTime"`
		ApproximateCreationDateTimePrecision string                       `json:"ApproximateCreationDateTimePrecision"`
		NewImage                             map[string]map[string]string `json:"NewImage"`
		OldImage                             map[string]map[string]string `json:"OldImage"`
	} `json:"dynamodb"`
}

func ddbKinesisChange(t *testing.T, data []byte) ddbKinesisRecord {
	t.Helper()
	var record ddbKinesisRecord
	require.NoError(t, json.Unmarshal(data, &record))
	return record
}

func TestDDB_ExportImport(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	table := "ddb-export"
	arn := ddbMakeTable(t, c, table)

	ex, err := c.ExportTableToPointInTime(ctx, &dynamodb.ExportTableToPointInTimeInput{
		TableArn: aws.String(arn),
		S3Bucket: aws.String("my-export-bucket"),
		S3Prefix: aws.String("exports/ddb"),
	})
	require.NoError(t, err)
	require.NotNil(t, ex.ExportDescription)
	exportArn := aws.ToString(ex.ExportDescription.ExportArn)
	assert.Equal(t, ddbtypes.ExportStatusCompleted, ex.ExportDescription.ExportStatus)

	de, err := c.DescribeExport(ctx, &dynamodb.DescribeExportInput{ExportArn: aws.String(exportArn)})
	require.NoError(t, err)
	assert.Equal(t, arn, aws.ToString(de.ExportDescription.TableArn))

	le, err := c.ListExports(ctx, &dynamodb.ListExportsInput{TableArn: aws.String(arn)})
	require.NoError(t, err)
	require.NotEmpty(t, le.ExportSummaries)

	importTable := "ddb-imported"
	t.Cleanup(func() { _, _ = c.DeleteTable(ctx, &dynamodb.DeleteTableInput{TableName: aws.String(importTable)}) })
	im, err := c.ImportTable(ctx, &dynamodb.ImportTableInput{
		InputFormat:    ddbtypes.InputFormatDynamodbJson,
		S3BucketSource: &ddbtypes.S3BucketSource{S3Bucket: aws.String("my-import-bucket"), S3KeyPrefix: aws.String("imports/")},
		TableCreationParameters: &ddbtypes.TableCreationParameters{
			TableName: aws.String(importTable),
			AttributeDefinitions: []ddbtypes.AttributeDefinition{
				{AttributeName: aws.String("pk"), AttributeType: ddbtypes.ScalarAttributeTypeS},
			},
			KeySchema: []ddbtypes.KeySchemaElement{
				{AttributeName: aws.String("pk"), KeyType: ddbtypes.KeyTypeHash},
			},
			BillingMode: ddbtypes.BillingModePayPerRequest,
		},
	})
	require.NoError(t, err)
	require.NotNil(t, im.ImportTableDescription)
	importArn := aws.ToString(im.ImportTableDescription.ImportArn)
	importedTableArn := aws.ToString(im.ImportTableDescription.TableArn)

	di, err := c.DescribeImport(ctx, &dynamodb.DescribeImportInput{ImportArn: aws.String(importArn)})
	require.NoError(t, err)
	assert.Equal(t, ddbtypes.ImportStatusCompleted, di.ImportTableDescription.ImportStatus)

	li, err := c.ListImports(ctx, &dynamodb.ListImportsInput{TableArn: aws.String(importedTableArn)})
	require.NoError(t, err)
	require.NotEmpty(t, li.ImportSummaryList)

	_, err = c.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: aws.String(importTable)})
	require.NoError(t, err)
}

func TestDDB_ContributorInsights(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	table := "ddb-ci"
	ddbMakeTable(t, c, table)

	_, err := c.UpdateContributorInsights(ctx, &dynamodb.UpdateContributorInsightsInput{
		TableName:                 aws.String(table),
		ContributorInsightsAction: ddbtypes.ContributorInsightsActionEnable,
	})
	require.NoError(t, err)

	dci, err := c.DescribeContributorInsights(ctx, &dynamodb.DescribeContributorInsightsInput{
		TableName: aws.String(table),
	})
	require.NoError(t, err)
	assert.Equal(t, ddbtypes.ContributorInsightsStatusEnabled, dci.ContributorInsightsStatus)

	lci, err := c.ListContributorInsights(ctx, &dynamodb.ListContributorInsightsInput{
		TableName: aws.String(table),
	})
	require.NoError(t, err)
	found := false
	for _, s := range lci.ContributorInsightsSummaries {
		if aws.ToString(s.TableName) == table && s.ContributorInsightsStatus == ddbtypes.ContributorInsightsStatusEnabled {
			found = true
		}
	}
	assert.True(t, found, "ListContributorInsights must report the enabled table")
}

func TestDDB_DescribeEndpoints(t *testing.T) {
	t.Parallel()
	c := ddbClient()
	out, err := c.DescribeEndpoints(ctx, &dynamodb.DescribeEndpointsInput{})
	require.NoError(t, err)
	require.NotEmpty(t, out.Endpoints)
	assert.NotEmpty(t, aws.ToString(out.Endpoints[0].Address))
	assert.Greater(t, out.Endpoints[0].CachePeriodInMinutes, int64(0))
}
