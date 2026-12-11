package main

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/funcrt"
	"github.com/e6qu/sockerless-cloud/sim/signals"
)

// An event source mapping over an Amazon Kinesis data stream runs
// ParallelizationFactor pollers per shard, each handling the records whose
// partition keys hash to it. "Lambda processes records in each shard in
// order. It stops processing additional records in a shard if your function
// returns an error", and with a parallelization factor above one "Lambda
// still ensures in-order processing at the partition-key level"
// (with-kinesis.md.gz). It reads a child shard only once its parents are read
// to their end. Each poller checkpoints the last sequence number its function
// handled, so a restarted poller resumes after it.

type lambdaESMShardState struct {
	// Sequence and Done are the checkpoint of a shard read before mappings
	// kept one per slot; settle moves them into Slots.
	Sequence string `json:"sequence,omitempty"`
	Done     bool   `json:"done,omitempty"`
	// StartAt pins StartingPosition LATEST to the moment the poller first
	// read the shard, so a poller that restarts reads what arrived since.
	StartAt float64 `json:"startAt,omitempty"`
	// Slots holds one checkpoint per poller of the shard, as many as the
	// mapping's parallelization factor.
	Slots []lambdaESMSlotState `json:"slots,omitempty"`
}

type lambdaESMSlotState struct {
	// Sequence is the last sequence number the slot's function handled or
	// the mapping discarded.
	Sequence string `json:"sequence,omitempty"`
	// Done reports a closed shard the slot read to its end.
	Done bool `json:"done,omitempty"`
	// Window is the tumbling window the slot is aggregating, with the state
	// the function last returned for it.
	Window *lambdaESMWindow `json:"window,omitempty"`
}

// lambdaESMWindow is an open tumbling window: its bounds in epoch seconds
// and the state the function returned last.
type lambdaESMWindow struct {
	Start float64         `json:"start"`
	End   float64         `json:"end"`
	State json.RawMessage `json:"state,omitempty"`
}

const (
	// "Your state can be a maximum of 1 MB for each shard. If it exceeds that
	// size, Lambda terminates the window early" (services-kinesis-windows.md.gz).
	lambdaWindowStateLimit = 1 << 20
	// "When no new records are being added to the current window, Lambda
	// waits for up to 2 minutes before assuming that the window is over."
	lambdaWindowGrace = 2 * time.Minute
)

// lambdaESMWindowSize is the mapping's tumbling window, or 0 without one.
func lambdaESMWindowSize(mapping LambdaEventSourceMapping) float64 {
	if mapping.TumblingWindowInSeconds != nil && *mapping.TumblingWindowInSeconds > 0 {
		return float64(*mapping.TumblingWindowInSeconds)
	}
	return 0
}

func epochTime(seconds float64) time.Time {
	return time.Unix(0, int64(seconds*float64(time.Second))).UTC()
}

// fields are the members a tumbling-window event carries beside its records
// (services-kinesis-windows.md.gz, KinesisTimeWindowEvent).
func (w lambdaESMWindow) fields(shardID, streamARN string, final, early bool) map[string]any {
	state := w.State
	if len(state) == 0 {
		state = json.RawMessage(`{}`)
	}
	return map[string]any{
		"window": map[string]any{
			"start": epochTime(w.Start).Format(time.RFC3339),
			"end":   epochTime(w.End).Format(time.RFC3339),
		},
		"state":                   state,
		"shardId":                 shardID,
		"eventSourceARN":          streamARN,
		"isFinalInvokeForWindow":  final,
		"isWindowTerminatedEarly": early,
	}
}

// settle gives the shard factor slots. A change of factor moves partition
// keys between slots, so every slot restarts from the earliest checkpoint any
// slot held: records some slot already handled may come again, none is lost.
func (s *lambdaESMShardState) settle(factor int) {
	if len(s.Slots) == 0 {
		s.Slots = []lambdaESMSlotState{{Sequence: s.Sequence, Done: s.Done}}
		s.Sequence, s.Done = "", false
	}
	if len(s.Slots) == factor {
		return
	}
	earliest, done := s.Slots[0].Sequence, true
	for _, slot := range s.Slots {
		if kinesisSequenceBefore(slot.Sequence, earliest) {
			earliest = slot.Sequence
		}
		done = done && slot.Done
	}
	s.Slots = make([]lambdaESMSlotState, factor)
	for i := range s.Slots {
		s.Slots[i] = lambdaESMSlotState{Sequence: earliest, Done: done}
	}
}

// done reports a shard every slot read to its end.
func (s lambdaESMShardState) done() bool {
	if len(s.Slots) == 0 {
		return s.Done
	}
	for _, slot := range s.Slots {
		if !slot.Done {
			return false
		}
	}
	return true
}

// kinesisSequenceBefore orders sequence numbers, decimal strings of one shard;
// the empty checkpoint, which reads from the starting position, comes first.
func kinesisSequenceBefore(a, b string) bool {
	if a == "" || b == "" {
		return a == "" && b != ""
	}
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}

// lambdaESMFactor is the number of pollers the mapping runs per shard.
func lambdaESMFactor(mapping LambdaEventSourceMapping) int {
	if mapping.ParallelizationFactor != nil && *mapping.ParallelizationFactor > 1 {
		return *mapping.ParallelizationFactor
	}
	return 1
}

// lambdaKinesisSlot is the poller of factor that handles a partition key,
// read off the MD5 hash Kinesis Data Streams maps the key with.
func lambdaKinesisSlot(partitionKey string, factor int) int {
	sum := md5.Sum([]byte(partitionKey))
	return int(new(big.Int).Mod(new(big.Int).SetBytes(sum[:]), big.NewInt(int64(factor))).Int64())
}

var lambdaESMShards sim.Store[lambdaESMShardState]

// lambdaEnvironmentChanges announces a function's name whenever one of its
// invocations ends or its concurrency changes, waking a stream poller whose
// batch the function's concurrency throttled.
var lambdaEnvironmentChanges = signals.New[string]()

func lambdaESMShardKey(uuid, shardID string) string { return uuid + "\x00" + shardID }

// lambdaESMPollerKey names one poller: a slot of a shard of a mapping.
func lambdaESMPollerKey(uuid, shardID string, slot int) string {
	return lambdaESMShardKey(uuid, shardID) + "\x00" + strconv.Itoa(slot)
}

func lambdaParsePollerKey(key string) (uuid, shardID string, slot int) {
	parts := strings.SplitN(key, "\x00", 3)
	if len(parts) == 3 {
		slot, _ = strconv.Atoi(parts[2])
	}
	return parts[0], parts[1], slot
}

func lambdaESMPollsKinesis(mapping LambdaEventSourceMapping) bool {
	return mapping.State == "Enabled" && awsIsARNOf(mapping.EventSourceArn, "kinesis")
}

// lambdaKinesisStreamName is the stream an ARN of the form
// arn:aws:kinesis:<region>:<account>:stream/<name>, or a consumer of it,
// names.
func lambdaKinesisStreamName(arn string) string {
	_, name, _ := strings.Cut(lambdaKinesisStreamARN(arn), ":stream/")
	return name
}

// lambdaKinesisShardKeys lists the shards a mapping's pollers read now: every
// shard not yet read to its end whose parents have been.
func lambdaKinesisShardKeys(mapping LambdaEventSourceMapping) []string {
	stream, ok := kinesisStreamByNameOrARN("", lambdaKinesisStreamARN(mapping.EventSourceArn))
	if !ok {
		return nil
	}
	done := func(shardID string) bool {
		if shardID == "" {
			return true
		}
		if !kinesisHasShard(stream, shardID) {
			return true
		}
		state, _ := lambdaESMShards.Get(lambdaESMShardKey(mapping.UUID, shardID))
		return state.done()
	}
	var keys []string
	for _, shard := range stream.Shards {
		if done(shard.ShardId) || !done(shard.ParentShardId) || !done(shard.AdjacentParentShardId) {
			continue
		}
		for slot := range lambdaESMFactor(mapping) {
			keys = append(keys, lambdaESMPollerKey(mapping.UUID, shard.ShardId, slot))
		}
	}
	return keys
}

// startLambdaStreamEventSourcePollers runs the shard pollers of every enabled
// Amazon Kinesis and Amazon DynamoDB Streams event source mapping.
func startLambdaStreamEventSourcePollers(srv *sim.Server) {
	funcrt.StartPollers(srv, "Lambda stream event source poller", funcrt.Source[string]{
		Keys: func() []string {
			var keys []string
			for _, mapping := range lambdaESMs.List() {
				switch {
				case lambdaESMPollsKinesis(mapping):
					keys = append(keys, lambdaKinesisShardKeys(mapping)...)
				case lambdaESMPollsDynamoDB(mapping):
					keys = append(keys, lambdaDynamoDBShardKeys(mapping)...)
				}
			}
			return keys
		},
		KeysChanged: func() []<-chan struct{} {
			return []<-chan struct{}{lambdaESMChanges.Any(), kinesisSignals.Any(), ddbStreamSignals.Any()}
		},
		Wake: func(key string) []<-chan struct{} {
			uuid, _, _ := lambdaParsePollerKey(key)
			wake := []<-chan struct{}{lambdaESMChanges.Changed(uuid), iamChanges.Any(), lambdaEnvironmentChanges.Any()}
			if mapping, ok := lambdaESMs.Get(uuid); ok {
				wake = append(wake, lambdaFunctionChanges.Changed(lambdaFunctionNameOfArn(mapping.FunctionArn)))
			}
			return wake
		},
		Poll: lambdaPollStreamShard,
	})
}

type kinesisGetRecordsRecord struct {
	SequenceNumber              string  `json:"SequenceNumber"`
	ApproximateArrivalTimestamp float64 `json:"ApproximateArrivalTimestamp"`
	Data                        []byte  `json:"Data"`
	PartitionKey                string  `json:"PartitionKey"`
	EncryptionType              string  `json:"EncryptionType,omitempty"`
}

// lambdaStreamSourceOf is the stream source a mapping's pollers read.
func lambdaStreamSourceOf(mapping LambdaEventSourceMapping) (lambdaStreamSource, bool) {
	switch {
	case lambdaESMPollsKinesis(mapping):
		return lambdaKinesisSource, true
	case lambdaESMPollsDynamoDB(mapping):
		return lambdaDynamoDBSource, true
	}
	return lambdaStreamSource{}, false
}

// lambdaPollStreamShard reads the next batch of one shard, as the
// function's execution role, and hands it to the function until it is
// handled or the mapping's error handling discards it.
func lambdaPollStreamShard(ctx context.Context, pollerKey string) funcrt.Outcome {
	uuid, shardID, slot := lambdaParsePollerKey(pollerKey)
	mapping, ok := lambdaESMs.Get(uuid)
	if !ok {
		return funcrt.Inactive
	}
	src, ok := lambdaStreamSourceOf(mapping)
	if !ok {
		return funcrt.Inactive
	}
	factor := lambdaESMFactor(mapping)
	if slot >= factor {
		return funcrt.Inactive
	}
	key := lambdaESMShardKey(uuid, shardID)
	lambdaESMShards.Upsert(key, func(state *lambdaESMShardState) { state.settle(factor) })
	state, _ := lambdaESMShards.Get(key)
	if len(state.Slots) != factor || state.Slots[slot].Done {
		return funcrt.Inactive
	}
	poller := lambdaStreamPoller{key: key, slot: slot, factor: factor}
	function, _, ok := lambdaResolveInvocationTarget(mapping.FunctionArn, "")
	if !ok {
		lambdaSetESMProcessingResult(uuid, "PROBLEM: AWS Lambda function not found")
		return funcrt.Blocked
	}
	filters, err := lambdaESMFilters(mapping.FilterCriteria)
	if err != nil {
		lambdaSetESMProcessingResult(uuid, "PROBLEM: "+err.Error())
		return funcrt.Blocked
	}
	rd := lambdaStreamRead{
		ctx:       ctx,
		actor:     awsActor{Service: "lambda.amazonaws.com", Source: mapping.EventSourceMappingArn, Role: function.Role},
		mapping:   mapping,
		shardID:   shardID,
		poller:    poller,
		batchSize: 100,
	}
	switch {
	case state.Slots[slot].Sequence != "":
		rd.start = lambdaStreamStart{kind: "AFTER_SEQUENCE_NUMBER", sequence: state.Slots[slot].Sequence}
	case mapping.StartingPosition == "TRIM_HORIZON":
		rd.start = lambdaStreamStart{kind: "TRIM_HORIZON"}
	case mapping.StartingPosition == "AT_TIMESTAMP" && mapping.StartingPositionTimestamp != nil:
		rd.start = lambdaStreamStart{kind: "AT_TIMESTAMP", timestamp: *mapping.StartingPositionTimestamp}
	default:
		if state.StartAt == 0 {
			lambdaESMShards.Upsert(key, func(state *lambdaESMShardState) {
				if state.StartAt == 0 {
					state.StartAt = float64(time.Now().UnixMilli()) / 1000
				}
			})
			state, _ = lambdaESMShards.Get(key)
		}
		rd.start = lambdaStreamStart{kind: "AT_TIMESTAMP", timestamp: state.StartAt}
	}
	if mapping.BatchSize != nil && *mapping.BatchSize > 0 {
		rd.batchSize = *mapping.BatchSize
	}
	if mapping.MaximumBatchingWindowInSeconds != nil && *mapping.MaximumBatchingWindowInSeconds > 0 {
		timer := time.NewTimer(time.Duration(*mapping.MaximumBatchingWindowInSeconds) * time.Second)
		defer timer.Stop()
		rd.window = timer.C
	}
	windowSize := lambdaESMWindowSize(mapping)
	open := state.Slots[slot].Window
	if windowSize > 0 && open != nil {
		timer := time.NewTimer(time.Until(epochTime(open.End).Add(lambdaWindowGrace)))
		defer timer.Stop()
		rd.windowOver = timer.C
	}

	batch, drained, outcome := src.read(rd, function)
	if outcome != funcrt.Polled || ctx.Err() != nil {
		return outcome
	}
	if drained {
		// "When a shard ends, Lambda considers the current window to be
		// closed."
		if windowSize > 0 && open != nil {
			if outcome := lambdaStreamCloseWindow(ctx, src, mapping, function, poller, shardID, *open, false); outcome != funcrt.Polled {
				return outcome
			}
		}
		// The shard closed and the slot read every record in it: once every
		// slot has, its children become readable.
		poller.update(func(slot *lambdaESMSlotState) { slot.Done = true })
		lambdaESMChanges.Announce(uuid)
		return funcrt.Inactive
	}
	if windowSize > 0 {
		return lambdaStreamWindowBatch(ctx, src, mapping, function, filters, poller, shardID, batch, windowSize)
	}
	if len(batch) == 0 {
		return funcrt.Polled
	}
	return lambdaProcessStreamBatch(ctx, src, mapping, function, filters, poller, shardID, batch, nil)
}

// lambdaReadKinesis reads the slot's batch through the shard's iterator or,
// for a consumer, its subscription.
func lambdaReadKinesis(rd lambdaStreamRead, function LambdaFunction) ([]lambdaStreamRecord, bool, funcrt.Outcome) {
	if !lambdaKinesisConsumerARN(rd.mapping.EventSourceArn) {
		return rd.readIterator(function)
	}
	records, drained, outcome := rd.readConsumer()
	batch := make([]lambdaStreamRecord, len(records))
	for i, record := range records {
		batch[i] = lambdaKinesisStreamRecord(rd.mapping, function, rd.shardID, record)
	}
	return batch, drained, outcome
}

// readIterator reads the slot's records with GetShardIterator and GetRecords,
// as the function's execution role, until it has a batch. drained reports a
// closed shard the slot read to its end.
func (rd lambdaStreamRead) readIterator(function LambdaFunction) (records []lambdaStreamRecord, drained bool, outcome funcrt.Outcome) {
	uuid := rd.mapping.UUID
	streamARN := rd.mapping.EventSourceArn
	iteratorRequest := map[string]any{"StreamARN": streamARN, "ShardId": rd.shardID, "ShardIteratorType": rd.start.kind}
	switch rd.start.kind {
	case "AFTER_SEQUENCE_NUMBER":
		iteratorRequest["StartingSequenceNumber"] = rd.start.sequence
	case "AT_TIMESTAMP":
		iteratorRequest["Timestamp"] = rd.start.timestamp
	}
	var iterator struct {
		ShardIterator string `json:"ShardIterator"`
	}
	if !lambdaKinesisCall(rd.ctx, rd.actor, uuid, "GetShardIterator", iteratorRequest, &iterator) {
		return nil, false, lambdaStreamRefused(rd.ctx)
	}
	shardSignal := kinesisShardSignalKey(kinesisShardRecordKey(lambdaKinesisStreamName(streamARN), rd.shardID))
	return rd.readPages(iterator.ShardIterator, func() <-chan struct{} { return kinesisSignals.Changed(shardSignal) },
		func(next string, limit int) (lambdaStreamPage, bool) {
			var page struct {
				Records           []kinesisGetRecordsRecord `json:"Records"`
				NextShardIterator *string                   `json:"NextShardIterator"`
			}
			if !lambdaKinesisCall(rd.ctx, rd.actor, uuid, "GetRecords", map[string]any{"ShardIterator": next, "Limit": min(limit, 10000)}, &page) {
				return lambdaStreamPage{}, false
			}
			read := lambdaStreamPage{next: page.NextShardIterator}
			if len(page.Records) > 0 {
				read.last = page.Records[len(page.Records)-1].SequenceNumber
			}
			for _, record := range rd.poller.mine(page.Records) {
				read.mine = append(read.mine, lambdaKinesisStreamRecord(rd.mapping, function, rd.shardID, record))
			}
			return read, true
		})
}

// lambdaKinesisCall calls a Kinesis Data Streams action as actor, recording
// a refusal on the mapping.
func lambdaKinesisCall(ctx context.Context, actor awsActor, uuid, action string, body map[string]any, out any) bool {
	return lambdaSourceCall(ctx, actor, uuid, "kinesis", "Kinesis_20131202.", "application/x-amz-json-1.1", "Amazon Kinesis", action, body, out)
}

// lambdaSourceCall calls an event source's JSON action as actor, recording a refusal on the mapping.
func lambdaSourceCall(ctx context.Context, actor awsActor, uuid, service, targetPrefix, contentType, serviceName, action string, body map[string]any, out any) bool {
	status, header, response, err := awsCallJSON(ctx, actor, service, targetPrefix+action, contentType, body)
	if outcome := ebCallResult(status, header, response, err, false); !outcome.OK() {
		if ctx.Err() == nil {
			lambdaSetESMProcessingResult(uuid, "PROBLEM: "+outcome.Err.Error())
		}
		return false
	}
	if err := json.Unmarshal(response, out); err != nil {
		lambdaSetESMProcessingResult(uuid, "PROBLEM: "+serviceName+" answered "+action+" with "+err.Error())
		return false
	}
	return true
}

// mine keeps the records whose partition keys the slot handles.
func (p lambdaStreamPoller) mine(records []kinesisGetRecordsRecord) []kinesisGetRecordsRecord {
	if p.factor == 1 {
		return records
	}
	var kept []kinesisGetRecordsRecord
	for _, record := range records {
		if p.handles(record.PartitionKey) {
			kept = append(kept, record)
		}
	}
	return kept
}

func lambdaKinesisStreamRecord(mapping LambdaEventSourceMapping, function LambdaFunction, shardID string, record kinesisGetRecordsRecord) lambdaStreamRecord {
	event := lambdaKinesisRecord(mapping, function, shardID, record)
	return lambdaStreamRecord{
		Sequence:   record.SequenceNumber,
		Arrival:    record.ApproximateArrivalTimestamp,
		Event:      event,
		FilterView: lambdaKinesisFilterView(event, record.Data),
	}
}

func lambdaKinesisRecord(mapping LambdaEventSourceMapping, function LambdaFunction, shardID string, record kinesisGetRecordsRecord) map[string]any {
	return map[string]any{
		"kinesis": map[string]any{
			"kinesisSchemaVersion":        "1.0",
			"partitionKey":                record.PartitionKey,
			"sequenceNumber":              record.SequenceNumber,
			"data":                        base64.StdEncoding.EncodeToString(record.Data),
			"approximateArrivalTimestamp": record.ApproximateArrivalTimestamp,
		},
		"eventSource":       "aws:kinesis",
		"eventVersion":      "1.0",
		"eventID":           shardID + ":" + record.SequenceNumber,
		"eventName":         "aws:kinesis:record",
		"invokeIdentityArn": function.Role,
		"awsRegion":         awsRegion(),
		"eventSourceARN":    mapping.EventSourceArn,
	}
}

// lambdaKinesisFilterView is the record a filter pattern matches: its data
// decoded when it holds JSON, as Lambda filters a Kinesis record's data.
func lambdaKinesisFilterView(record map[string]any, data []byte) map[string]any {
	view := map[string]any{}
	for k, v := range record {
		view[k] = v
	}
	var decoded any
	if json.Unmarshal(data, &decoded) == nil {
		inner := map[string]any{}
		if kinesis, ok := record["kinesis"].(map[string]any); ok {
			for k, v := range kinesis {
				inner[k] = v
			}
		}
		inner["data"] = decoded
		view["kinesis"] = inner
		view["data"] = decoded
	}
	return view
}
