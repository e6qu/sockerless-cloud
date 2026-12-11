package main

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"log/slog"

	"github.com/e6qu/sockerless-cloud/sim"
)

// Kinesis Data Streams for DynamoDB replicates each item modification to the
// table's Kinesis data stream destination as a record with "a snapshot of the
// record before the modification" and "after the modification"
// (ddb-kds.md.gz). DynamoDB writes it through the service-linked role
// AWSServiceRoleForDynamoDBKinesisDataStreamsReplication (ddb-kds-iam.md.gz),
// whose AWS managed policy the account cannot narrow, so the record goes
// straight to the stream's shard.

const ddbKinesisReplicationPrincipal = "kinesisreplication.dynamodb.amazonaws.com"

// ddbKinesisReplicate writes change to each ACTIVE destination of table t.
func ddbKinesisReplicate(t DDBTable, change ddbStreamChange) {
	for _, row := range ddbStreamDests.ListPrefix(ddbStreamDestKey(t.TableName, "")) {
		dest := row.Item
		if dest.DestinationStatus != "ACTIVE" {
			continue
		}
		record, keys := ddbKinesisRecord(t, dest, change)
		data, err := json.Marshal(record)
		if err != nil {
			slog.Error("render a Kinesis Data Streams for DynamoDB record", "table", t.TableName, "error", err)
			continue
		}
		if _, _, err := kinesisAppendRecord("", dest.StreamArn, data, keys, ""); err != nil {
			slog.Warn("replicate an item change to Kinesis", "table", t.TableName, "stream", dest.StreamArn, "error", err)
		}
	}
}

// ddbKinesisRecord renders a change as a Kinesis Data Streams for DynamoDB
// record, with ApproximateCreationDateTime in the destination's precision
// beside ApproximateCreationDateTimePrecision, where
// ddb-kds-gettingstarted.md.gz reads both, and gives the partition key the
// item's keys hash to.
func ddbKinesisRecord(t DDBTable, dest DDBStreamDestination, change ddbStreamChange) (map[string]any, string) {
	body, _ := ddbChangeBody(t.KeySchema, "NEW_AND_OLD_IMAGES", change)
	if dest.ApproximateCreationDateTimePrecision == "MICROSECOND" {
		body["ApproximateCreationDateTime"] = change.At.UnixMicro()
	} else {
		body["ApproximateCreationDateTime"] = change.At.UnixMilli()
	}
	body["ApproximateCreationDateTimePrecision"] = dest.ApproximateCreationDateTimePrecision
	record := ddbChangeRecord(change, body)
	record["eventID"] = sim.NewUUID()
	record["recordFormat"] = "application/json"
	record["tableName"] = t.TableName
	keys, _ := json.Marshal(body["Keys"])
	sum := md5.Sum(keys)
	return record, hex.EncodeToString(sum[:])
}
