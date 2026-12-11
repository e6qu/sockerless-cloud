package aws_cli_test

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ddbCLICreateTableArn(t *testing.T, table string) string {
	t.Helper()
	out := runCLI(t, awsCLI("dynamodb", "create-table",
		"--table-name", table,
		"--attribute-definitions", "AttributeName=pk,AttributeType=S",
		"--key-schema", "AttributeName=pk,KeyType=HASH",
		"--billing-mode", "PAY_PER_REQUEST",
		"--output", "json"))
	t.Cleanup(func() { _ = awsCLI("dynamodb", "delete-table", "--table-name", table).Run() })
	var desc struct {
		TableDescription struct {
			TableArn string `json:"TableArn"`
		} `json:"TableDescription"`
	}
	parseJSON(t, out, &desc)
	return desc.TableDescription.TableArn
}

func TestDynamoDBCLI_BackupLifecycle(t *testing.T) {
	t.Parallel()
	table := "cli-ddb-bk"
	ddbCLICreateTableArn(t, table)

	out := runCLI(t, awsCLI("dynamodb", "create-backup",
		"--table-name", table, "--backup-name", "nightly", "--output", "json"))
	var cb struct {
		BackupDetails struct {
			BackupArn    string `json:"BackupArn"`
			BackupStatus string `json:"BackupStatus"`
		} `json:"BackupDetails"`
	}
	parseJSON(t, out, &cb)
	require.Contains(t, cb.BackupDetails.BackupArn, ":table/"+table+"/backup/")
	assert.Equal(t, "AVAILABLE", cb.BackupDetails.BackupStatus)
	arn := cb.BackupDetails.BackupArn

	dbOut := runCLI(t, awsCLI("dynamodb", "describe-backup", "--backup-arn", arn, "--output", "json"))
	var db struct {
		BackupDescription struct {
			SourceTableDetails struct {
				TableName string `json:"TableName"`
			} `json:"SourceTableDetails"`
		} `json:"BackupDescription"`
	}
	parseJSON(t, dbOut, &db)
	assert.Equal(t, table, db.BackupDescription.SourceTableDetails.TableName)

	lbOut := runCLI(t, awsCLI("dynamodb", "list-backups", "--table-name", table, "--output", "json"))
	var lb struct {
		BackupSummaries []struct {
			BackupArn string `json:"BackupArn"`
		} `json:"BackupSummaries"`
	}
	parseJSON(t, lbOut, &lb)
	require.NotEmpty(t, lb.BackupSummaries)

	restored := "cli-ddb-bk-restored"
	t.Cleanup(func() { _ = awsCLI("dynamodb", "delete-table", "--table-name", restored).Run() })
	rbOut := runCLI(t, awsCLI("dynamodb", "restore-table-from-backup",
		"--backup-arn", arn, "--target-table-name", restored, "--output", "json"))
	var rb struct {
		TableDescription struct {
			TableName string `json:"TableName"`
		} `json:"TableDescription"`
	}
	parseJSON(t, rbOut, &rb)
	assert.Equal(t, restored, rb.TableDescription.TableName)

	runCLI(t, awsCLI("dynamodb", "delete-backup", "--backup-arn", arn, "--output", "json"))
}

func TestDynamoDBCLI_RestoreTableToPointInTime(t *testing.T) {
	t.Parallel()
	table := "cli-ddb-pitr"
	ddbCLICreateTableArn(t, table)
	runCLI(t, awsCLI("dynamodb", "update-continuous-backups",
		"--table-name", table,
		"--point-in-time-recovery-specification", "PointInTimeRecoveryEnabled=true",
		"--output", "json"))

	target := "cli-ddb-pitr-restored"
	t.Cleanup(func() { _ = awsCLI("dynamodb", "delete-table", "--table-name", target).Run() })
	out := runCLI(t, awsCLI("dynamodb", "restore-table-to-point-in-time",
		"--source-table-name", table, "--target-table-name", target, "--use-latest-restorable-time", "--output", "json"))
	var r struct {
		TableDescription struct {
			TableName string `json:"TableName"`
		} `json:"TableDescription"`
	}
	parseJSON(t, out, &r)
	assert.Equal(t, target, r.TableDescription.TableName)
}

func TestDynamoDBCLI_GlobalTables(t *testing.T) {
	t.Parallel()
	table := "cli-ddb-gt"
	ddbCLICreateTableArn(t, table)

	runCLI(t, awsCLI("dynamodb", "create-global-table",
		"--global-table-name", table,
		"--replication-group", "RegionName=us-east-1",
		"--output", "json"))

	dgOut := runCLI(t, awsCLI("dynamodb", "describe-global-table", "--global-table-name", table, "--output", "json"))
	var dg struct {
		GlobalTableDescription struct {
			GlobalTableName  string `json:"GlobalTableName"`
			ReplicationGroup []any  `json:"ReplicationGroup"`
		} `json:"GlobalTableDescription"`
	}
	parseJSON(t, dgOut, &dg)
	assert.Equal(t, table, dg.GlobalTableDescription.GlobalTableName)
	require.Len(t, dg.GlobalTableDescription.ReplicationGroup, 1)

	lgOut := runCLI(t, awsCLI("dynamodb", "list-global-tables", "--output", "json"))
	var lg struct {
		GlobalTables []struct {
			GlobalTableName string `json:"GlobalTableName"`
		} `json:"GlobalTables"`
	}
	parseJSON(t, lgOut, &lg)
	found := false
	for _, g := range lg.GlobalTables {
		if g.GlobalTableName == table {
			found = true
		}
	}
	assert.True(t, found)

	ugOut := runCLI(t, awsCLI("dynamodb", "update-global-table",
		"--global-table-name", table,
		"--replica-updates", "Create={RegionName=us-west-2}",
		"--output", "json"))
	var ug struct {
		GlobalTableDescription struct {
			ReplicationGroup []any `json:"ReplicationGroup"`
		} `json:"GlobalTableDescription"`
	}
	parseJSON(t, ugOut, &ug)
	assert.Len(t, ug.GlobalTableDescription.ReplicationGroup, 2)

	dgsOut := runCLI(t, awsCLI("dynamodb", "describe-global-table-settings", "--global-table-name", table, "--output", "json"))
	var dgs struct {
		GlobalTableName string `json:"GlobalTableName"`
		ReplicaSettings []any  `json:"ReplicaSettings"`
	}
	parseJSON(t, dgsOut, &dgs)
	assert.Equal(t, table, dgs.GlobalTableName)

	runCLI(t, awsCLI("dynamodb", "update-global-table-settings",
		"--global-table-name", table,
		"--global-table-provisioned-write-capacity-units", "10",
		"--output", "json"))

	runCLI(t, awsCLI("dynamodb", "update-table-replica-auto-scaling",
		"--table-name", table, "--output", "json"))

	dasOut := runCLI(t, awsCLI("dynamodb", "describe-table-replica-auto-scaling", "--table-name", table, "--output", "json"))
	var das struct {
		TableAutoScalingDescription struct {
			TableName string `json:"TableName"`
		} `json:"TableAutoScalingDescription"`
	}
	parseJSON(t, dasOut, &das)
	assert.Equal(t, table, das.TableAutoScalingDescription.TableName)
}

func TestDynamoDBCLI_ResourcePolicy(t *testing.T) {
	t.Parallel()
	table := "cli-ddb-rp"
	arn := ddbCLICreateTableArn(t, table)
	policy := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"*"},"Action":"dynamodb:GetItem","Resource":"` + arn + `"}]}`

	runCLI(t, awsCLI("dynamodb", "put-resource-policy",
		"--resource-arn", arn, "--policy", policy, "--output", "json"))

	gpOut := runCLI(t, awsCLI("dynamodb", "get-resource-policy", "--resource-arn", arn, "--output", "json"))
	var gp struct {
		Policy string `json:"Policy"`
	}
	parseJSON(t, gpOut, &gp)
	assert.JSONEq(t, policy, gp.Policy)

	runCLI(t, awsCLI("dynamodb", "delete-resource-policy", "--resource-arn", arn, "--output", "json"))
	runCLIExpectError(t, awsCLI("dynamodb", "get-resource-policy", "--resource-arn", arn, "--output", "json"))
}

// TestDynamoDBCLI_KinesisStreaming replicates the table's item modifications
// to a Kinesis data stream, where `aws kinesis get-records` reads them
// (ddb-kds.md.gz).
func TestDynamoDBCLI_KinesisStreaming(t *testing.T) {
	t.Parallel()
	table := "cli-ddb-kinesis"
	ddbCLICreateTableArn(t, table)
	const stream = "cli-ddb-changes"
	streamArn := cliKinesisStream(t, stream)

	runCLI(t, awsCLI("dynamodb", "enable-kinesis-streaming-destination",
		"--table-name", table, "--stream-arn", streamArn, "--output", "json"))

	dkOut := runCLI(t, awsCLI("dynamodb", "describe-kinesis-streaming-destination", "--table-name", table, "--output", "json"))
	var dk struct {
		KinesisDataStreamDestinations []struct {
			StreamArn         string `json:"StreamArn"`
			DestinationStatus string `json:"DestinationStatus"`
		} `json:"KinesisDataStreamDestinations"`
	}
	parseJSON(t, dkOut, &dk)
	require.Len(t, dk.KinesisDataStreamDestinations, 1)
	assert.Equal(t, streamArn, dk.KinesisDataStreamDestinations[0].StreamArn)
	assert.Equal(t, "ACTIVE", dk.KinesisDataStreamDestinations[0].DestinationStatus)

	runCLI(t, awsCLI("dynamodb", "update-kinesis-streaming-destination",
		"--table-name", table, "--stream-arn", streamArn,
		"--update-kinesis-streaming-configuration", "ApproximateCreationDateTimePrecision=MICROSECOND",
		"--output", "json"))
	cliPutStreamItem(t, table, "a", "1")

	shard := strings.TrimSpace(runCLI(t, awsCLI("kinesis", "list-shards", "--stream-name", stream,
		"--query", "Shards[0].ShardId", "--output", "text")))
	iterator := strings.TrimSpace(runCLI(t, awsCLI("kinesis", "get-shard-iterator", "--stream-name", stream,
		"--shard-id", shard, "--shard-iterator-type", "TRIM_HORIZON", "--query", "ShardIterator", "--output", "text")))
	var page struct {
		Records []struct {
			Data []byte `json:"Data"`
		} `json:"Records"`
	}
	parseJSON(t, runCLI(t, awsCLI("kinesis", "get-records", "--shard-iterator", iterator, "--output", "json")), &page)
	require.Len(t, page.Records, 1)
	var record struct {
		EventName string `json:"eventName"`
		TableName string `json:"tableName"`
		DynamoDB  struct {
			ApproximateCreationDateTimePrecision string                       `json:"ApproximateCreationDateTimePrecision"`
			NewImage                             map[string]map[string]string `json:"NewImage"`
		} `json:"dynamodb"`
	}
	require.NoError(t, json.Unmarshal(page.Records[0].Data, &record))
	assert.Equal(t, "INSERT", record.EventName)
	assert.Equal(t, table, record.TableName)
	assert.Equal(t, "MICROSECOND", record.DynamoDB.ApproximateCreationDateTimePrecision)
	assert.Equal(t, "1", record.DynamoDB.NewImage["v"]["S"])

	runCLI(t, awsCLI("dynamodb", "disable-kinesis-streaming-destination",
		"--table-name", table, "--stream-arn", streamArn, "--output", "json"))
	assert.Equal(t, "DISABLED", strings.TrimSpace(runCLI(t, awsCLI("dynamodb", "describe-kinesis-streaming-destination",
		"--table-name", table, "--query", "KinesisDataStreamDestinations[0].DestinationStatus", "--output", "text"))))
}

// TestDynamoDBCLI_ExportImport exports a table to Amazon S3, follows the
// summary manifest to the data file, and imports the export into a new table
// (ddb-export-output.md.gz, ddb-import-format.md.gz).
func TestDynamoDBCLI_ExportImport(t *testing.T) {
	t.Parallel()
	const table, bucket = "cli-ddb-export", "cli-ddb-export-bucket"
	arn := ddbCLICreateTableArn(t, table)
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	cliPutStreamItem(t, table, "a", "1")
	cliPutStreamItem(t, table, "b", "2")
	runCLI(t, awsCLI("dynamodb", "update-continuous-backups", "--table-name", table,
		"--point-in-time-recovery-specification", "PointInTimeRecoveryEnabled=true,RecoveryPeriodInDays=7"))
	assert.Equal(t, "7", strings.TrimSpace(runCLI(t, awsCLI("dynamodb", "describe-continuous-backups", "--table-name", table,
		"--query", "ContinuousBackupsDescription.PointInTimeRecoveryDescription.RecoveryPeriodInDays", "--output", "text"))))

	exportArn := strings.TrimSpace(runCLI(t, awsCLI("dynamodb", "export-table-to-point-in-time",
		"--table-arn", arn, "--s3-bucket", bucket, "--s3-prefix", "exports",
		"--query", "ExportDescription.ExportArn", "--output", "text")))
	runCLI(t, awsCLI("dynamodb", "wait", "export-completed", "--export-arn", exportArn))
	var described struct {
		ExportDescription struct {
			ExportStatus   string `json:"ExportStatus"`
			ExportManifest string `json:"ExportManifest"`
			ItemCount      int    `json:"ItemCount"`
		} `json:"ExportDescription"`
	}
	parseJSON(t, runCLI(t, awsCLI("dynamodb", "describe-export", "--export-arn", exportArn, "--output", "json")), &described)
	assert.Equal(t, "COMPLETED", described.ExportDescription.ExportStatus)
	assert.Equal(t, 2, described.ExportDescription.ItemCount)
	var summary struct {
		ManifestFilesS3Key string `json:"manifestFilesS3Key"`
		ItemCount          int    `json:"itemCount"`
		OutputFormat       string `json:"outputFormat"`
	}
	parseJSON(t, runCLI(t, awsCLI("s3", "cp", "s3://"+bucket+"/"+described.ExportDescription.ExportManifest, "-")), &summary)
	assert.Equal(t, 2, summary.ItemCount)
	assert.Equal(t, "DYNAMODB_JSON", summary.OutputFormat)
	var files struct {
		DataFileS3Key string `json:"dataFileS3Key"`
	}
	parseJSON(t, runCLI(t, awsCLI("s3", "cp", "s3://"+bucket+"/"+summary.ManifestFilesS3Key, "-")), &files)
	dataPrefix := files.DataFileS3Key[:strings.LastIndex(files.DataFileS3Key, "/")+1]

	var exports struct {
		ExportSummaries []struct {
			ExportArn string `json:"ExportArn"`
		} `json:"ExportSummaries"`
	}
	parseJSON(t, runCLI(t, awsCLI("dynamodb", "list-exports", "--table-arn", arn, "--output", "json")), &exports)
	require.Len(t, exports.ExportSummaries, 1)
	assert.Equal(t, exportArn, exports.ExportSummaries[0].ExportArn)

	const imported = "cli-ddb-imported"
	t.Cleanup(func() { _ = awsCLI("dynamodb", "delete-table", "--table-name", imported).Run() })
	importArn := strings.TrimSpace(runCLI(t, awsCLI("dynamodb", "import-table",
		"--input-format", "DYNAMODB_JSON", "--input-compression-type", "GZIP",
		"--s3-bucket-source", "S3Bucket="+bucket+",S3KeyPrefix="+dataPrefix,
		"--table-creation-parameters",
		"TableName="+imported+",AttributeDefinitions=[{AttributeName=pk,AttributeType=S}],KeySchema=[{AttributeName=pk,KeyType=HASH}],BillingMode=PAY_PER_REQUEST",
		"--query", "ImportTableDescription.ImportArn", "--output", "text")))
	runCLI(t, awsCLI("dynamodb", "wait", "import-completed", "--import-arn", importArn))
	var importDescribed struct {
		ImportTableDescription struct {
			ImportStatus      string `json:"ImportStatus"`
			ImportedItemCount int    `json:"ImportedItemCount"`
			TableArn          string `json:"TableArn"`
		} `json:"ImportTableDescription"`
	}
	parseJSON(t, runCLI(t, awsCLI("dynamodb", "describe-import", "--import-arn", importArn, "--output", "json")), &importDescribed)
	assert.Equal(t, "COMPLETED", importDescribed.ImportTableDescription.ImportStatus)
	assert.Equal(t, 2, importDescribed.ImportTableDescription.ImportedItemCount)
	assert.Equal(t, "2", strings.TrimSpace(runCLI(t, awsCLI("dynamodb", "scan", "--table-name", imported,
		"--select", "COUNT", "--query", "Count", "--output", "text"))))
	var imports struct {
		ImportSummaryList []struct {
			ImportArn string `json:"ImportArn"`
		} `json:"ImportSummaryList"`
	}
	parseJSON(t, runCLI(t, awsCLI("dynamodb", "list-imports", "--table-arn", importDescribed.ImportTableDescription.TableArn, "--output", "json")), &imports)
	require.Len(t, imports.ImportSummaryList, 1)
	assert.Equal(t, importArn, imports.ImportSummaryList[0].ImportArn)
}

func TestDynamoDBCLI_ContributorInsights(t *testing.T) {
	t.Parallel()
	table := "cli-ddb-ci"
	ddbCLICreateTableArn(t, table)

	runCLI(t, awsCLI("dynamodb", "update-contributor-insights",
		"--table-name", table, "--contributor-insights-action", "ENABLE", "--output", "json"))

	dciOut := runCLI(t, awsCLI("dynamodb", "describe-contributor-insights", "--table-name", table, "--output", "json"))
	var dci struct {
		ContributorInsightsStatus string `json:"ContributorInsightsStatus"`
	}
	parseJSON(t, dciOut, &dci)
	assert.Equal(t, "ENABLED", dci.ContributorInsightsStatus)

	lciOut := runCLI(t, awsCLI("dynamodb", "list-contributor-insights", "--table-name", table, "--output", "json"))
	var lci struct {
		ContributorInsightsSummaries []struct {
			TableName                 string `json:"TableName"`
			ContributorInsightsStatus string `json:"ContributorInsightsStatus"`
		} `json:"ContributorInsightsSummaries"`
	}
	parseJSON(t, lciOut, &lci)
	found := false
	for _, s := range lci.ContributorInsightsSummaries {
		if s.TableName == table && s.ContributorInsightsStatus == "ENABLED" {
			found = true
		}
	}
	assert.True(t, found)
}

func TestDynamoDBCLI_DescribeEndpoints(t *testing.T) {
	t.Parallel()
	out := runCLI(t, awsCLI("dynamodb", "describe-endpoints", "--output", "json"))
	var resp struct {
		Endpoints []struct {
			Address              string `json:"Address"`
			CachePeriodInMinutes int64  `json:"CachePeriodInMinutes"`
		} `json:"Endpoints"`
	}
	parseJSON(t, out, &resp)
	require.NotEmpty(t, resp.Endpoints)
	assert.NotEmpty(t, resp.Endpoints[0].Address)
	assert.Greater(t, resp.Endpoints[0].CachePeriodInMinutes, int64(0))
}

// TestDynamoDBCLI_ExportClientToken expects aws dynamodb
// export-table-to-point-in-time to answer a retry under the same
// --client-token with the export the first call started, and to refuse the
// token with another prefix.
func TestDynamoDBCLI_ExportClientToken(t *testing.T) {
	t.Parallel()
	const table, bucket = "cli-ddb-export-token", "cli-ddb-export-token-bucket"
	arn := ddbCLICreateTableArn(t, table)
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	runCLI(t, awsCLI("dynamodb", "update-continuous-backups", "--table-name", table,
		"--point-in-time-recovery-specification", "PointInTimeRecoveryEnabled=true"))
	export := func(prefix string) *exec.Cmd {
		return awsCLI("dynamodb", "export-table-to-point-in-time", "--table-arn", arn, "--s3-bucket", bucket,
			"--s3-prefix", prefix, "--client-token", "cli-export-token", "--query", "ExportDescription.ExportArn", "--output", "text")
	}
	first := strings.TrimSpace(runCLI(t, export("one")))
	assert.Equal(t, first, strings.TrimSpace(runCLI(t, export("one"))))
	out, err := export("two").CombinedOutput()
	require.Error(t, err, string(out))
	assert.Contains(t, string(out), "ExportConflictException")
	runCLI(t, awsCLI("dynamodb", "wait", "export-completed", "--export-arn", first))
}
