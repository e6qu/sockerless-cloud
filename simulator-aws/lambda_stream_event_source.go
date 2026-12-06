package main

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"net/http"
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
	return mapping.State == "Enabled" && strings.HasPrefix(mapping.EventSourceArn, "arn:aws:kinesis:")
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
// Amazon Kinesis event source mapping.
func startLambdaStreamEventSourcePollers(srv *sim.Server) {
	funcrt.StartPollers(srv, "Lambda stream event source poller", funcrt.Source[string]{
		Keys: func() []string {
			var keys []string
			for _, mapping := range lambdaESMs.List() {
				if lambdaESMPollsKinesis(mapping) {
					keys = append(keys, lambdaKinesisShardKeys(mapping)...)
				}
			}
			return keys
		},
		KeysChanged: func() []<-chan struct{} {
			return []<-chan struct{}{lambdaESMChanges.Any(), kinesisSignals.Any()}
		},
		Wake: func(key string) []<-chan struct{} {
			uuid, _, _ := lambdaParsePollerKey(key)
			wake := []<-chan struct{}{lambdaESMChanges.Changed(uuid), iamChanges.Any(), lambdaEnvironmentChanges.Any()}
			if mapping, ok := lambdaESMs.Get(uuid); ok {
				wake = append(wake, lambdaFunctionChanges.Changed(lambdaFunctionNameOfArn(mapping.FunctionArn)))
			}
			return wake
		},
		Poll: lambdaPollKinesisShard,
	})
}

type kinesisGetRecordsRecord struct {
	SequenceNumber              string  `json:"SequenceNumber"`
	ApproximateArrivalTimestamp float64 `json:"ApproximateArrivalTimestamp"`
	Data                        []byte  `json:"Data"`
	PartitionKey                string  `json:"PartitionKey"`
	EncryptionType              string  `json:"EncryptionType,omitempty"`
}

// lambdaPollKinesisShard reads the next batch of one shard, as the
// function's execution role, and hands it to the function until it is
// handled or the mapping's error handling discards it.
func lambdaPollKinesisShard(ctx context.Context, pollerKey string) funcrt.Outcome {
	uuid, shardID, slot := lambdaParsePollerKey(pollerKey)
	mapping, ok := lambdaESMs.Get(uuid)
	if !ok || !lambdaESMPollsKinesis(mapping) {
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
	poller := lambdaKinesisPoller{key: key, slot: slot, factor: factor}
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
	rd := lambdaKinesisRead{
		ctx:       ctx,
		actor:     awsActor{Service: "lambda.amazonaws.com", Source: mapping.EventSourceMappingArn, Role: function.Role},
		mapping:   mapping,
		shardID:   shardID,
		poller:    poller,
		batchSize: 100,
	}
	switch {
	case state.Slots[slot].Sequence != "":
		rd.start = lambdaKinesisStart{kind: "AFTER_SEQUENCE_NUMBER", sequence: state.Slots[slot].Sequence}
	case mapping.StartingPosition == "TRIM_HORIZON":
		rd.start = lambdaKinesisStart{kind: "TRIM_HORIZON"}
	case mapping.StartingPosition == "AT_TIMESTAMP" && mapping.StartingPositionTimestamp != nil:
		rd.start = lambdaKinesisStart{kind: "AT_TIMESTAMP", timestamp: *mapping.StartingPositionTimestamp}
	default:
		if state.StartAt == 0 {
			lambdaESMShards.Upsert(key, func(state *lambdaESMShardState) {
				if state.StartAt == 0 {
					state.StartAt = float64(time.Now().UnixMilli()) / 1000
				}
			})
			state, _ = lambdaESMShards.Get(key)
		}
		rd.start = lambdaKinesisStart{kind: "AT_TIMESTAMP", timestamp: state.StartAt}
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

	var records []kinesisGetRecordsRecord
	var drained bool
	var outcome funcrt.Outcome
	if lambdaKinesisConsumerARN(mapping.EventSourceArn) {
		records, drained, outcome = rd.readConsumer()
	} else {
		records, drained, outcome = rd.readIterator()
	}
	if outcome != funcrt.Polled || ctx.Err() != nil {
		return outcome
	}
	if drained {
		// "When a shard ends, Lambda considers the current window to be
		// closed."
		if windowSize > 0 && open != nil {
			if outcome := lambdaKinesisCloseWindow(ctx, mapping, function, poller, shardID, *open, false); outcome != funcrt.Polled {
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
		return lambdaKinesisWindowBatch(ctx, mapping, function, filters, poller, shardID, records, windowSize)
	}
	if len(records) == 0 {
		return funcrt.Polled
	}
	return lambdaProcessKinesisBatch(ctx, mapping, function, filters, poller, shardID, records, nil)
}

// readIterator reads the slot's records with GetShardIterator and GetRecords,
// as the function's execution role, until it has a batch. drained reports a
// closed shard the slot read to its end.
func (rd lambdaKinesisRead) readIterator() (records []kinesisGetRecordsRecord, drained bool, outcome funcrt.Outcome) {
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
		return nil, false, lambdaKinesisRefused(rd.ctx)
	}
	shardSignal := kinesisShardSignalKey(kinesisShardRecordKey(lambdaKinesisStreamName(streamARN), rd.shardID))
	next := iterator.ShardIterator
	for len(records) < rd.batchSize {
		arrived := kinesisSignals.Changed(shardSignal)
		var page struct {
			Records           []kinesisGetRecordsRecord `json:"Records"`
			NextShardIterator *string                   `json:"NextShardIterator"`
		}
		if !lambdaKinesisCall(rd.ctx, rd.actor, uuid, "GetRecords", map[string]any{"ShardIterator": next, "Limit": min(rd.batchSize-len(records), 10000)}, &page) {
			return nil, false, lambdaKinesisRefused(rd.ctx)
		}
		mine := rd.poller.mine(page.Records)
		records = append(records, mine...)
		if page.NextShardIterator == nil {
			return records, len(records) == 0, funcrt.Polled
		}
		next = *page.NextShardIterator
		if len(records) == 0 && len(page.Records) > 0 {
			// Every record read so far belongs to other slots: move past them.
			rd.poller.checkpoint(page.Records[len(page.Records)-1].SequenceNumber)
		}
		if len(mine) > 0 {
			if rd.window == nil {
				break
			}
			continue
		}
		if len(records) > 0 && rd.window == nil {
			break
		}
		// "By default, Lambda invokes your function as soon as records are
		// available"; a batching window keeps reading until it closes.
		select {
		case <-rd.ctx.Done():
			return nil, false, funcrt.Polled
		case <-arrived:
		case <-rd.window:
			return records, false, funcrt.Polled
		case <-rd.windowOver:
			return records, false, funcrt.Polled
		}
	}
	return records, false, funcrt.Polled
}

// lambdaKinesisWindowRun is the tumbling window a batch aggregates into: the
// state the function returns carries to its next invocation in the window.
type lambdaKinesisWindowRun struct {
	window lambdaESMWindow
	// early says the state outgrew its limit, which ends the window.
	early bool
}

// lambdaKinesisWindowBatch hands the records of the slot's open window to the
// function, opening the window the first record belongs to when none is
// open, and closes the window once a record past its end arrives, or its end
// is lambdaWindowGrace behind. "Lambda determines tumbling window boundaries
// based on the time when records were inserted into the stream"
// (services-kinesis-windows.md.gz): windows align on multiples of their size.
func lambdaKinesisWindowBatch(ctx context.Context, mapping LambdaEventSourceMapping, function LambdaFunction,
	filters []map[string]any, poller lambdaKinesisPoller, shardID string, records []kinesisGetRecordsRecord, size float64) funcrt.Outcome {
	state, _ := lambdaESMShards.Get(poller.key)
	if len(state.Slots) != poller.factor {
		return funcrt.Inactive
	}
	open := state.Slots[poller.slot].Window
	if open == nil {
		if len(records) == 0 {
			return funcrt.Polled
		}
		start := math.Floor(records[0].ApproximateArrivalTimestamp/size) * size
		open = &lambdaESMWindow{Start: start, End: start + size}
		opened := *open
		poller.update(func(slot *lambdaESMSlotState) { slot.Window = &opened })
	}
	in := records
	for i, record := range records {
		if record.ApproximateArrivalTimestamp >= open.End {
			in = records[:i]
			break
		}
	}
	over := len(in) < len(records) || !time.Now().Before(epochTime(open.End).Add(lambdaWindowGrace))
	if len(in) > 0 {
		run := &lambdaKinesisWindowRun{window: *open}
		if outcome := lambdaProcessKinesisBatch(ctx, mapping, function, filters, poller, shardID, in, run); outcome != funcrt.Polled {
			return outcome
		}
		if run.early {
			return lambdaKinesisCloseWindow(ctx, mapping, function, poller, shardID, run.window, true)
		}
		*open = run.window
	}
	if !over {
		return funcrt.Polled
	}
	return lambdaKinesisCloseWindow(ctx, mapping, function, poller, shardID, *open, false)
}

// lambdaKinesisCloseWindow makes the window's final invocation, with no
// records and isFinalInvokeForWindow set, and drops the window once it
// succeeds: "If invocation is unsuccessful, your Lambda Event Function
// suspends further processing until a successful invocation."
func lambdaKinesisCloseWindow(ctx context.Context, mapping LambdaEventSourceMapping, function LambdaFunction,
	poller lambdaKinesisPoller, shardID string, open lambdaESMWindow, early bool) funcrt.Outcome {
	event := open.fields(shardID, mapping.EventSourceArn, true, early)
	event["Records"] = []any{}
	payload, err := json.Marshal(event)
	if err != nil {
		lambdaSetESMProcessingResult(mapping.UUID, "PROBLEM: failed to serialize Amazon Kinesis event")
		return funcrt.Blocked
	}
	for {
		if current, ok := lambdaESMs.Get(mapping.UUID); !ok || !lambdaESMPollsKinesis(current) || lambdaESMFactor(current) != poller.factor {
			return funcrt.Inactive
		}
		_, unhandled, serviceErr := invokeLambdaViaRuntimeAPI(ctx, function, payload)
		if ctx.Err() != nil {
			return funcrt.Polled
		}
		if serviceErr != nil && serviceErr.Status == http.StatusTooManyRequests {
			return funcrt.Blocked
		}
		if serviceErr == nil && !unhandled {
			poller.update(func(slot *lambdaESMSlotState) { slot.Window = nil })
			lambdaSetESMProcessingResult(mapping.UUID, "OK")
			return funcrt.Polled
		}
		lambdaSetESMProcessingResult(mapping.UUID, "PROBLEM: Function call failed")
	}
}

// lambdaWindowState is the state a tumbling-window invocation returned: "If
// the response does not contain a state property, Lambda considers this a
// failed invocation."
func lambdaWindowState(response []byte) (json.RawMessage, bool) {
	var result struct {
		State json.RawMessage `json:"state"`
	}
	if json.Unmarshal(response, &result) != nil || len(result.State) == 0 || string(result.State) == "null" {
		return nil, false
	}
	return result.State, true
}

// lambdaKinesisPoller is one slot's view of a shard's checkpoint.
type lambdaKinesisPoller struct {
	key          string
	slot, factor int
}

// mine keeps the records whose partition keys the slot handles.
func (p lambdaKinesisPoller) mine(records []kinesisGetRecordsRecord) []kinesisGetRecordsRecord {
	if p.factor == 1 {
		return records
	}
	var kept []kinesisGetRecordsRecord
	for _, record := range records {
		if lambdaKinesisSlot(record.PartitionKey, p.factor) == p.slot {
			kept = append(kept, record)
		}
	}
	return kept
}

// update changes the slot's checkpoint, unless the mapping's factor changed
// since the slot began reading and settle restarted every slot.
func (p lambdaKinesisPoller) update(change func(*lambdaESMSlotState)) {
	lambdaESMShards.Upsert(p.key, func(state *lambdaESMShardState) {
		if len(state.Slots) == p.factor {
			change(&state.Slots[p.slot])
		}
	})
}

func (p lambdaKinesisPoller) checkpoint(sequence string) {
	p.update(func(slot *lambdaESMSlotState) { slot.Sequence = sequence })
}

// lambdaKinesisCall calls a Kinesis Data Streams action as actor, recording
// a refusal on the mapping.
func lambdaKinesisCall(ctx context.Context, actor awsActor, uuid, action string, body map[string]any, out any) bool {
	status, response, err := awsCallJSON(ctx, actor, "kinesis", "Kinesis_20131202."+action, "application/x-amz-json-1.1", body)
	if outcome := ebCallResult(status, response, err, false); !outcome.OK() {
		if ctx.Err() == nil {
			lambdaSetESMProcessingResult(uuid, "PROBLEM: "+outcome.Err.Error())
		}
		return false
	}
	if err := json.Unmarshal(response, out); err != nil {
		lambdaSetESMProcessingResult(uuid, "PROBLEM: Amazon Kinesis answered "+action+" with "+err.Error())
		return false
	}
	return true
}

func lambdaKinesisRefused(ctx context.Context) funcrt.Outcome {
	if ctx.Err() != nil {
		return funcrt.Polled
	}
	return funcrt.Blocked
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

// lambdaProcessKinesisBatch hands a batch to the function, checkpointing
// what it handled. A failed batch retries at once — split in two first when
// BisectBatchOnFunctionError asks, which spends no retry — until it is
// handled, MaximumRetryAttempts is spent, or its records pass
// MaximumRecordAgeInSeconds, when the mapping sends the batch's description to
// its on-failure destination and moves past it
// (kinesis-on-failure-destination.md.gz).
func lambdaProcessKinesisBatch(ctx context.Context, mapping LambdaEventSourceMapping, function LambdaFunction,
	filters []map[string]any, poller lambdaKinesisPoller, shardID string, records []kinesisGetRecordsRecord, win *lambdaKinesisWindowRun) funcrt.Outcome {
	checkpoint := poller.checkpoint
	maxRetries := -1
	if mapping.MaximumRetryAttempts != nil {
		maxRetries = *mapping.MaximumRetryAttempts
	}
	maxAge := -1
	if mapping.MaximumRecordAgeInSeconds != nil {
		maxAge = *mapping.MaximumRecordAgeInSeconds
	}
	bisect := mapping.BisectBatchOnFunctionError != nil && *mapping.BisectBatchOnFunctionError
	reportsItems := false
	for _, responseType := range mapping.FunctionResponseTypes {
		reportsItems = reportsItems || responseType == "ReportBatchItemFailures"
	}

	queue := [][]kinesisGetRecordsRecord{records}
	retries := 0
	for len(queue) > 0 {
		if current, ok := lambdaESMs.Get(mapping.UUID); !ok || !lambdaESMPollsKinesis(current) || lambdaESMFactor(current) != poller.factor {
			return funcrt.Inactive
		}
		batch := queue[0]
		if maxAge >= 0 {
			cutoff := float64(time.Now().Add(-time.Duration(maxAge)*time.Second).UnixMilli()) / 1000
			kept := batch[:0:0]
			for _, record := range batch {
				if record.ApproximateArrivalTimestamp >= cutoff {
					kept = append(kept, record)
				}
			}
			if len(kept) < len(batch) {
				lambdaKinesisDiscard(ctx, mapping, function, shardID, batch[:len(batch)-len(kept)], "RecordAgeExceeded", retries)
				checkpoint(batch[len(batch)-len(kept)-1].SequenceNumber)
				batch = kept
				queue[0] = batch
			}
			if len(batch) == 0 {
				queue, retries = queue[1:], 0
				continue
			}
		}
		var eventRecords []map[string]any
		for _, record := range batch {
			event := lambdaKinesisRecord(mapping, function, shardID, record)
			pass, err := lambdaRecordPassesFilters(filters, lambdaKinesisFilterView(event, record.Data))
			if err != nil {
				lambdaSetESMProcessingResult(mapping.UUID, "PROBLEM: "+err.Error())
				return funcrt.Blocked
			}
			if pass {
				eventRecords = append(eventRecords, event)
			}
		}
		last := batch[len(batch)-1].SequenceNumber
		if len(eventRecords) == 0 {
			checkpoint(last)
			queue, retries = queue[1:], 0
			continue
		}
		event := map[string]any{"Records": eventRecords}
		if win != nil {
			for name, value := range win.window.fields(shardID, mapping.EventSourceArn, false, false) {
				event[name] = value
			}
		}
		payload, err := json.Marshal(event)
		if err != nil {
			lambdaSetESMProcessingResult(mapping.UUID, "PROBLEM: failed to serialize Amazon Kinesis event")
			return funcrt.Blocked
		}
		response, unhandled, serviceErr := invokeLambdaViaRuntimeAPI(ctx, function, payload)
		if ctx.Err() != nil {
			return funcrt.Polled
		}
		if serviceErr != nil && serviceErr.Status == http.StatusTooManyRequests {
			// "If a Lambda event source mapping is unable to invoke the
			// function due to throttling or other issues, it retries until
			// the records expire or exceed the maximum age": the batch waits
			// for the function's concurrency to free up, from its checkpoint.
			return funcrt.Blocked
		}
		failed := unhandled
		if !failed && win != nil {
			if state, ok := lambdaWindowState(response); ok {
				win.window.State = state
				win.early = len(state) > lambdaWindowStateLimit
				poller.update(func(slot *lambdaESMSlotState) {
					if slot.Window != nil {
						slot.Window.State = state
					}
				})
			} else {
				failed = true
			}
		}
		if !failed {
			if !reportsItems || win != nil && win.early {
				checkpoint(last)
				queue, retries = queue[1:], 0
				lambdaSetESMProcessingResult(mapping.UUID, "OK")
				if win != nil && win.early {
					return funcrt.Polled
				}
				continue
			}
			failedFrom := lambdaKinesisFirstFailure(batch, response)
			if failedFrom < 0 {
				checkpoint(last)
				queue, retries = queue[1:], 0
				lambdaSetESMProcessingResult(mapping.UUID, "OK")
				continue
			}
			// "Lambda uses the record with the lowest sequence number as the
			// checkpoint. Lambda then retries all records starting from that
			// checkpoint."
			if failedFrom > 0 {
				checkpoint(batch[failedFrom-1].SequenceNumber)
			}
			batch = batch[failedFrom:]
			queue[0] = batch
		}
		lambdaSetESMProcessingResult(mapping.UUID, "PROBLEM: Function call failed")
		if bisect && len(batch) > 1 {
			half := len(batch) / 2
			queue = append([][]kinesisGetRecordsRecord{batch[:half], batch[half:]}, queue[1:]...)
			continue
		}
		retries++
		if maxRetries >= 0 && retries > maxRetries {
			lambdaKinesisDiscard(ctx, mapping, function, shardID, batch, "RetryAttemptsExhausted", retries)
			checkpoint(batch[len(batch)-1].SequenceNumber)
			queue, retries = queue[1:], 0
		}
	}
	return funcrt.Polled
}

// lambdaKinesisFirstFailure is the index of the first record the function's
// batchItemFailures names, or -1 when it names none.
func lambdaKinesisFirstFailure(batch []kinesisGetRecordsRecord, response []byte) int {
	var result struct {
		BatchItemFailures []struct {
			ItemIdentifier string `json:"itemIdentifier"`
		} `json:"batchItemFailures"`
	}
	if json.Unmarshal(response, &result) != nil || len(result.BatchItemFailures) == 0 {
		return -1
	}
	failed := map[string]bool{}
	for _, item := range result.BatchItemFailures {
		failed[item.ItemIdentifier] = true
	}
	for i, record := range batch {
		if failed[record.SequenceNumber] {
			return i
		}
	}
	return -1
}

// lambdaKinesisDiscard sends the description of a batch the mapping gives up
// on to its on-failure destination, as the function's execution role.
func lambdaKinesisDiscard(ctx context.Context, mapping LambdaEventSourceMapping, function LambdaFunction, shardID string,
	batch []kinesisGetRecordsRecord, condition string, invokeCount int) {
	if mapping.DestinationConfig == nil || mapping.DestinationConfig.OnFailure == nil || mapping.DestinationConfig.OnFailure.Destination == "" {
		return
	}
	arrival := func(ts float64) string {
		return time.UnixMilli(int64(ts * 1000)).UTC().Format("2006-01-02T15:04:05.000Z")
	}
	record := map[string]any{
		"requestContext": map[string]any{
			"requestId":              sim.NewUUID(),
			"functionArn":            function.FunctionArn,
			"condition":              condition,
			"approximateInvokeCount": invokeCount,
		},
		"responseContext": map[string]any{
			"statusCode":      200,
			"executedVersion": "$LATEST",
			"functionError":   "Unhandled",
		},
		"version":   "1.0",
		"timestamp": time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"KinesisBatchInfo": map[string]any{
			"shardId":                         shardID,
			"startSequenceNumber":             batch[0].SequenceNumber,
			"endSequenceNumber":               batch[len(batch)-1].SequenceNumber,
			"approximateArrivalOfFirstRecord": arrival(batch[0].ApproximateArrivalTimestamp),
			"approximateArrivalOfLastRecord":  arrival(batch[len(batch)-1].ApproximateArrivalTimestamp),
			"batchSize":                       len(batch),
			"streamArn":                       mapping.EventSourceArn,
		},
	}
	body, err := json.Marshal(record)
	if err != nil {
		return
	}
	if err := lambdaDeliverAsyncDestination(ctx, function, mapping.DestinationConfig.OnFailure.Destination, body); err != nil {
		lambdaSetESMProcessingResult(mapping.UUID, fmt.Sprintf("PROBLEM: the on-failure destination refused the record: %v", err))
	}
}
