package main

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim/funcrt"
)

// An event source mapping over an Amazon DynamoDB stream reads its shards as
// one over an Amazon Kinesis data stream does (with-ddb.md.gz), through
// DynamoDB Streams' GetShardIterator and GetRecords as the function's
// execution role. DynamoDB Streams orders the records of each item
// (ddb-streams.md.gz), so with a parallelization factor above one each item's
// records go to one poller.

func lambdaESMPollsDynamoDB(mapping LambdaEventSourceMapping) bool {
	return mapping.State == "Enabled" && lambdaDynamoDBStreamARN(mapping.EventSourceArn)
}

// lambdaDynamoDBStreamARN reports an ARN of the form
// arn:aws:dynamodb:<region>:<account>:table/<name>/stream/<label>.
func lambdaDynamoDBStreamARN(arn string) bool {
	return strings.HasPrefix(arn, "arn:aws:dynamodb:") && strings.Contains(arn, "/stream/")
}

// lambdaDynamoDBShardKeys lists the pollers of the stream's shard until every
// slot has read it to its end.
func lambdaDynamoDBShardKeys(mapping LambdaEventSourceMapping) []string {
	stream, ok := ddbStreams.Get(mapping.EventSourceArn)
	if !ok {
		return nil
	}
	if state, _ := lambdaESMShards.Get(lambdaESMShardKey(mapping.UUID, stream.ShardID)); state.done() {
		return nil
	}
	keys := make([]string, 0, lambdaESMFactor(mapping))
	for slot := range lambdaESMFactor(mapping) {
		keys = append(keys, lambdaESMPollerKey(mapping.UUID, stream.ShardID, slot))
	}
	return keys
}

// lambdaReadDynamoDB reads the slot's batch with GetShardIterator and
// GetRecords.
func lambdaReadDynamoDB(rd lambdaStreamRead, _ LambdaFunction) ([]lambdaStreamRecord, bool, funcrt.Outcome) {
	uuid := rd.mapping.UUID
	streamARN := rd.mapping.EventSourceArn
	iteratorRequest := map[string]any{"StreamArn": streamARN, "ShardId": rd.shardID, "ShardIteratorType": rd.start.kind}
	switch rd.start.kind {
	case "AFTER_SEQUENCE_NUMBER":
		iteratorRequest["SequenceNumber"] = rd.start.sequence
	case "AT_TIMESTAMP":
		iteratorRequest["Timestamp"] = rd.start.timestamp
	}
	var iterator struct {
		ShardIterator string `json:"ShardIterator"`
	}
	if !lambdaDynamoDBCall(rd.ctx, rd.actor, uuid, "GetShardIterator", iteratorRequest, &iterator) {
		return nil, false, lambdaStreamRefused(rd.ctx)
	}
	return rd.readPages(iterator.ShardIterator, func() <-chan struct{} { return ddbStreamSignals.Changed(streamARN) },
		func(next string, limit int) (lambdaStreamPage, bool) {
			var page struct {
				Records           []map[string]any `json:"Records"`
				NextShardIterator *string          `json:"NextShardIterator"`
			}
			if !lambdaDynamoDBCall(rd.ctx, rd.actor, uuid, "GetRecords", map[string]any{"ShardIterator": next, "Limit": min(limit, ddbStreamGetRecordsLimit)}, &page) {
				return lambdaStreamPage{}, false
			}
			read := lambdaStreamPage{next: page.NextShardIterator}
			for _, raw := range page.Records {
				record, item := lambdaDynamoDBStreamRecord(rd.mapping, raw)
				read.last = record.Sequence
				if rd.poller.handles(item) {
					read.mine = append(read.mine, record)
				}
			}
			return read, true
		})
}

// lambdaDynamoDBStreamRecord is a GetRecords record as the function's event
// carries it (with-ddb.md.gz), with the item its Keys name. The event names
// the user identity of a Time to Live delete in lower camel case
// (ddb-ttl-streams.md.gz).
func lambdaDynamoDBStreamRecord(mapping LambdaEventSourceMapping, raw map[string]any) (lambdaStreamRecord, string) {
	event := map[string]any{"eventSourceARN": mapping.EventSourceArn}
	for name, value := range raw {
		event[name] = value
	}
	if identity, ok := raw["userIdentity"].(map[string]any); ok {
		event["userIdentity"] = map[string]any{"type": identity["Type"], "principalId": identity["PrincipalId"]}
	}
	record := lambdaStreamRecord{Event: event, FilterView: event}
	var item string
	if body, ok := raw["dynamodb"].(map[string]any); ok {
		record.Sequence, _ = body["SequenceNumber"].(string)
		record.Arrival, _ = body["ApproximateCreationDateTime"].(float64)
		keys, _ := json.Marshal(body["Keys"])
		item = string(keys)
	}
	return record, item
}

// lambdaDynamoDBCall calls a DynamoDB Streams action as actor, recording a
// refusal on the mapping.
func lambdaDynamoDBCall(ctx context.Context, actor awsActor, uuid, action string, body map[string]any, out any) bool {
	status, header, response, err := awsCallJSON(ctx, actor, "dynamodb", "DynamoDBStreams_20120810."+action, "application/x-amz-json-1.0", body)
	if outcome := ebCallResult(status, header, response, err, false); !outcome.OK() {
		if ctx.Err() == nil {
			lambdaSetESMProcessingResult(uuid, "PROBLEM: "+outcome.Err.Error())
		}
		return false
	}
	if err := json.Unmarshal(response, out); err != nil {
		lambdaSetESMProcessingResult(uuid, "PROBLEM: Amazon DynamoDB Streams answered "+action+" with "+err.Error())
		return false
	}
	return true
}
