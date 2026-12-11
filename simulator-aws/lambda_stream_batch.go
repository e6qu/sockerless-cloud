package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/funcrt"
)

// Event source mappings over Amazon Kinesis Data Streams and Amazon DynamoDB
// Streams batch, retry, bisect, aggregate tumbling windows and discard
// records alike (kinesis-on-failure-destination.md.gz,
// services-dynamodb-errors.md.gz, services-kinesis-windows.md.gz,
// services-ddb-windows.md.gz); a lambdaStreamSource names what differs.

type lambdaStreamSource struct {
	// name is the service an event source mapping's problem names.
	name string
	// batchInfo is the member of an on-failure record that describes the
	// discarded batch, and arrival the layout of its arrival times.
	batchInfo string
	arrival   string
	// polls reports a mapping whose pollers read this source.
	polls func(LambdaEventSourceMapping) bool
	// read reads a slot's next batch; drained reports a closed shard the slot
	// read to its end.
	read func(rd lambdaStreamRead, function LambdaFunction) (batch []lambdaStreamRecord, drained bool, outcome funcrt.Outcome)
}

var (
	lambdaKinesisSource = lambdaStreamSource{
		name:      "Amazon Kinesis",
		batchInfo: "KinesisBatchInfo",
		arrival:   "2006-01-02T15:04:05.000Z",
		polls:     lambdaESMPollsKinesis,
		read:      lambdaReadKinesis,
	}
	lambdaDynamoDBSource = lambdaStreamSource{
		name:      "Amazon DynamoDB Streams",
		batchInfo: "DDBStreamBatchInfo",
		arrival:   "2006-01-02T15:04:05Z",
		polls:     lambdaESMPollsDynamoDB,
		read:      lambdaReadDynamoDB,
	}
)

// lambdaStreamRecord is one record of a shard as the mapping hands it to the
// function.
type lambdaStreamRecord struct {
	Sequence string
	// Arrival is when the record entered the stream, in epoch seconds.
	Arrival float64
	// Event is the record in the function's event, and FilterView what the
	// mapping's filter patterns match.
	Event      map[string]any
	FilterView map[string]any
}

// lambdaStreamPoller is one slot's view of a shard's checkpoint.
type lambdaStreamPoller struct {
	key          string
	slot, factor int
}

// handles reports whether the slot handles records of a partition key.
func (p lambdaStreamPoller) handles(partitionKey string) bool {
	return p.factor == 1 || lambdaKinesisSlot(partitionKey, p.factor) == p.slot
}

// update changes the slot's checkpoint, unless the mapping's factor changed
// since the slot began reading and settle restarted every slot.
func (p lambdaStreamPoller) update(change func(*lambdaESMSlotState)) {
	lambdaESMShards.Upsert(p.key, func(state *lambdaESMShardState) {
		if len(state.Slots) == p.factor {
			change(&state.Slots[p.slot])
		}
	})
}

func (p lambdaStreamPoller) checkpoint(sequence string) {
	p.update(func(slot *lambdaESMSlotState) { slot.Sequence = sequence })
}

// lambdaStreamPage is what one GetRecords call read: the records the slot
// handles, the last sequence number in the page, and the next iterator,
// nil once a closed shard has no more records.
type lambdaStreamPage struct {
	mine []lambdaStreamRecord
	last string
	next *string
}

// readPages reads pages from the first iterator until it has a batch.
// arrived returns a channel that closes when the shard gains a record; get
// reads one page of at most limit records, recording any refusal on the
// mapping. drained reports a closed shard the slot read to its end.
func (rd lambdaStreamRead) readPages(first string, arrived func() <-chan struct{},
	get func(iterator string, limit int) (lambdaStreamPage, bool)) (records []lambdaStreamRecord, drained bool, outcome funcrt.Outcome) {
	next := first
	for len(records) < rd.batchSize {
		changed := arrived()
		page, ok := get(next, rd.batchSize-len(records))
		if !ok {
			return nil, false, lambdaStreamRefused(rd.ctx)
		}
		records = append(records, page.mine...)
		if page.next == nil {
			return records, len(records) == 0, funcrt.Polled
		}
		next = *page.next
		if len(records) == 0 && page.last != "" {
			// Every record read so far belongs to other slots: move past them.
			rd.poller.checkpoint(page.last)
		}
		if len(page.mine) > 0 {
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
		case <-changed:
		case <-rd.window:
			return records, false, funcrt.Polled
		case <-rd.windowOver:
			return records, false, funcrt.Polled
		}
	}
	return records, false, funcrt.Polled
}

// lambdaStreamWindowRun is the tumbling window a batch aggregates into: the
// state the function returns carries to its next invocation in the window.
type lambdaStreamWindowRun struct {
	window lambdaESMWindow
	// early says the state outgrew its limit, which ends the window.
	early bool
}

// lambdaStreamWindowBatch hands the records of the slot's open window to the
// function, opening the window the first record belongs to when none is
// open, and closes the window once a record past its end arrives, or its end
// is lambdaWindowGrace behind. "Lambda determines tumbling window boundaries
// based on the time when records were inserted into the stream"
// (services-kinesis-windows.md.gz): windows align on multiples of their size.
func lambdaStreamWindowBatch(ctx context.Context, src lambdaStreamSource, mapping LambdaEventSourceMapping, function LambdaFunction,
	filters []map[string]any, poller lambdaStreamPoller, shardID string, records []lambdaStreamRecord, size float64) funcrt.Outcome {
	state, _ := lambdaESMShards.Get(poller.key)
	if len(state.Slots) != poller.factor {
		return funcrt.Inactive
	}
	open := state.Slots[poller.slot].Window
	if open == nil {
		if len(records) == 0 {
			return funcrt.Polled
		}
		start := math.Floor(records[0].Arrival/size) * size
		open = &lambdaESMWindow{Start: start, End: start + size}
		opened := *open
		poller.update(func(slot *lambdaESMSlotState) { slot.Window = &opened })
	}
	in := records
	for i, record := range records {
		if record.Arrival >= open.End {
			in = records[:i]
			break
		}
	}
	over := len(in) < len(records) || !time.Now().Before(epochTime(open.End).Add(lambdaWindowGrace))
	if len(in) > 0 {
		run := &lambdaStreamWindowRun{window: *open}
		if outcome := lambdaProcessStreamBatch(ctx, src, mapping, function, filters, poller, shardID, in, run); outcome != funcrt.Polled {
			return outcome
		}
		if run.early {
			return lambdaStreamCloseWindow(ctx, src, mapping, function, poller, shardID, run.window, true)
		}
		*open = run.window
	}
	if !over {
		return funcrt.Polled
	}
	return lambdaStreamCloseWindow(ctx, src, mapping, function, poller, shardID, *open, false)
}

// lambdaStreamCloseWindow makes the window's final invocation, with no
// records and isFinalInvokeForWindow set, and drops the window once it
// succeeds: "If invocation is unsuccessful, your Lambda Event Function
// suspends further processing until a successful invocation."
func lambdaStreamCloseWindow(ctx context.Context, src lambdaStreamSource, mapping LambdaEventSourceMapping, function LambdaFunction,
	poller lambdaStreamPoller, shardID string, open lambdaESMWindow, early bool) funcrt.Outcome {
	event := open.fields(shardID, mapping.EventSourceArn, true, early)
	event["Records"] = []any{}
	payload, err := json.Marshal(event)
	if err != nil {
		lambdaSetESMProcessingResult(mapping.UUID, "PROBLEM: failed to serialize "+src.name+" event")
		return funcrt.Blocked
	}
	for {
		if current, ok := lambdaESMs.Get(mapping.UUID); !ok || !src.polls(current) || lambdaESMFactor(current) != poller.factor {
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

// lambdaProcessStreamBatch hands a batch to the function, checkpointing what
// it handled. A failed batch retries at once — split in two first when
// BisectBatchOnFunctionError asks, which spends no retry — until it is
// handled, MaximumRetryAttempts is spent, or its records pass
// MaximumRecordAgeInSeconds, when the mapping sends the batch's description to
// its on-failure destination and moves past it.
func lambdaProcessStreamBatch(ctx context.Context, src lambdaStreamSource, mapping LambdaEventSourceMapping, function LambdaFunction,
	filters []map[string]any, poller lambdaStreamPoller, shardID string, records []lambdaStreamRecord, win *lambdaStreamWindowRun) funcrt.Outcome {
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

	queue := [][]lambdaStreamRecord{records}
	retries := 0
	for len(queue) > 0 {
		if current, ok := lambdaESMs.Get(mapping.UUID); !ok || !src.polls(current) || lambdaESMFactor(current) != poller.factor {
			return funcrt.Inactive
		}
		batch := queue[0]
		if maxAge >= 0 {
			cutoff := float64(time.Now().Add(-time.Duration(maxAge)*time.Second).UnixMilli()) / 1000
			kept := batch[:0:0]
			for _, record := range batch {
				if record.Arrival >= cutoff {
					kept = append(kept, record)
				}
			}
			if len(kept) < len(batch) {
				lambdaStreamDiscard(ctx, src, mapping, function, shardID, batch[:len(batch)-len(kept)], "RecordAgeExceeded", retries)
				checkpoint(batch[len(batch)-len(kept)-1].Sequence)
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
			pass, err := lambdaRecordPassesFilters(filters, record.FilterView)
			if err != nil {
				lambdaSetESMProcessingResult(mapping.UUID, "PROBLEM: "+err.Error())
				return funcrt.Blocked
			}
			if pass {
				eventRecords = append(eventRecords, record.Event)
			}
		}
		last := batch[len(batch)-1].Sequence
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
			lambdaSetESMProcessingResult(mapping.UUID, "PROBLEM: failed to serialize "+src.name+" event")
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
			failedFrom := lambdaStreamFirstFailure(batch, response)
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
				checkpoint(batch[failedFrom-1].Sequence)
			}
			batch = batch[failedFrom:]
			queue[0] = batch
		}
		lambdaSetESMProcessingResult(mapping.UUID, "PROBLEM: Function call failed")
		if bisect && len(batch) > 1 {
			half := len(batch) / 2
			queue = append([][]lambdaStreamRecord{batch[:half], batch[half:]}, queue[1:]...)
			continue
		}
		retries++
		if maxRetries >= 0 && retries > maxRetries {
			lambdaStreamDiscard(ctx, src, mapping, function, shardID, batch, "RetryAttemptsExhausted", retries)
			checkpoint(batch[len(batch)-1].Sequence)
			queue, retries = queue[1:], 0
		}
	}
	return funcrt.Polled
}

// lambdaStreamFirstFailure is the index of the first record the function's
// batchItemFailures names, or -1 when it names none.
func lambdaStreamFirstFailure(batch []lambdaStreamRecord, response []byte) int {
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
		if failed[record.Sequence] {
			return i
		}
	}
	return -1
}

// lambdaStreamDiscard sends the description of a batch the mapping gives up
// on to its on-failure destination, as the function's execution role.
func lambdaStreamDiscard(ctx context.Context, src lambdaStreamSource, mapping LambdaEventSourceMapping, function LambdaFunction, shardID string,
	batch []lambdaStreamRecord, condition string, invokeCount int) {
	if mapping.DestinationConfig == nil || mapping.DestinationConfig.OnFailure == nil || mapping.DestinationConfig.OnFailure.Destination == "" {
		return
	}
	arrival := func(ts float64) string {
		return time.UnixMilli(int64(ts * 1000)).UTC().Format(src.arrival)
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
		src.batchInfo: map[string]any{
			"shardId":                         shardID,
			"startSequenceNumber":             batch[0].Sequence,
			"endSequenceNumber":               batch[len(batch)-1].Sequence,
			"approximateArrivalOfFirstRecord": arrival(batch[0].Arrival),
			"approximateArrivalOfLastRecord":  arrival(batch[len(batch)-1].Arrival),
			"batchSize":                       len(batch),
			"streamArn":                       mapping.EventSourceArn,
		},
	}
	body, err := json.Marshal(record)
	if err != nil {
		return
	}
	if err := lambdaDeliverAsyncDestination(ctx, function, mapping.DestinationConfig.OnFailure.Destination, body, lambdaInvocationRecord{}); err != nil {
		lambdaSetESMProcessingResult(mapping.UUID, fmt.Sprintf("PROBLEM: the on-failure destination refused the record: %v", err))
	}
}

// lambdaStreamRefused is the outcome of a read the source refused: blocked
// until something the refusal depends on changes.
func lambdaStreamRefused(ctx context.Context) funcrt.Outcome {
	if ctx.Err() != nil {
		return funcrt.Polled
	}
	return funcrt.Blocked
}
