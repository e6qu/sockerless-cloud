package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/funcrt"
	"github.com/e6qu/sockerless-cloud/sim/streamlog"
)

// A mapping whose EventSourceArn is a stream consumer reads each shard through
// the consumer's dedicated connection: "Enhanced fan-out consumers get a
// dedicated connection to each shard" that pushes records "over a long-lived
// connection" (with-kinesis.md.gz), which is SubscribeToShard.

// lambdaKinesisConsumerARN reports whether arn names a stream consumer,
// arn:aws:kinesis:<region>:<account>:stream/<name>/consumer/<consumer>:<time>.
func lambdaKinesisConsumerARN(arn string) bool {
	return strings.Contains(arn, ":stream/") && strings.Contains(arn, "/consumer/")
}

// lambdaKinesisStreamARN is the stream a mapping's EventSourceArn reads: the
// stream itself, or the stream a consumer belongs to.
func lambdaKinesisStreamARN(arn string) string {
	stream, _, _ := strings.Cut(arn, "/consumer/")
	return stream
}

// A consumer holds one subscription per shard at a time, and a second call
// within five seconds of the first is refused, so the slots of a shard take
// turns at the subscription.
var lambdaKinesisSubscriptions = struct {
	sync.Mutex
	byShard map[string]*sync.Mutex
}{byShard: map[string]*sync.Mutex{}}

func lambdaKinesisSubscriptionLock(key string) *sync.Mutex {
	lambdaKinesisSubscriptions.Lock()
	defer lambdaKinesisSubscriptions.Unlock()
	mu := lambdaKinesisSubscriptions.byShard[key]
	if mu == nil {
		mu = &sync.Mutex{}
		lambdaKinesisSubscriptions.byShard[key] = mu
	}
	return mu
}

// lambdaStreamWriter receives a streamed call's answer through a pipe, as a
// client reads a response body while the server still writes it.
type lambdaStreamWriter struct {
	header http.Header
	status atomic.Int32
	pipe   *io.PipeWriter
}

func (w *lambdaStreamWriter) Header() http.Header { return w.header }

func (w *lambdaStreamWriter) WriteHeader(status int) { w.status.CompareAndSwap(0, int32(status)) }

func (w *lambdaStreamWriter) Write(b []byte) (int, error) {
	w.status.CompareAndSwap(0, http.StatusOK)
	return w.pipe.Write(b)
}

func (w *lambdaStreamWriter) Flush() {}

type kinesisSubscribeToShardEvent struct {
	Records                    []kinesisGetRecordsRecord `json:"Records"`
	ContinuationSequenceNumber *string                   `json:"ContinuationSequenceNumber"`
}

type lambdaKinesisFrame struct {
	event kinesisSubscribeToShardEvent
	err   error
}

// lambdaKinesisRead is what one poll reads of a slot's shard.
type lambdaKinesisRead struct {
	ctx       context.Context
	actor     awsActor
	mapping   LambdaEventSourceMapping
	shardID   string
	poller    lambdaKinesisPoller
	start     lambdaKinesisStart
	batchSize int
	// window closes once the batching window ends, windowOver once the open
	// tumbling window is over; either is nil when there is none.
	window, windowOver <-chan time.Time
}

// lambdaKinesisStart is where a slot resumes reading: after its checkpoint,
// or at the mapping's starting position.
type lambdaKinesisStart struct {
	kind      string
	sequence  string
	timestamp float64
}

// readConsumer subscribes to the shard through the mapping's consumer, as the
// function's execution role, and gathers the slot's records the way the
// iterator read does. drained reports a closed shard the slot read to its end.
func (rd lambdaKinesisRead) readConsumer() (records []kinesisGetRecordsRecord, drained bool, outcome funcrt.Outcome) {
	lock := lambdaKinesisSubscriptionLock(rd.mapping.UUID + "\x00" + rd.shardID)
	lock.Lock()
	defer lock.Unlock()

	position := map[string]any{"Type": rd.start.kind}
	switch rd.start.kind {
	case "AFTER_SEQUENCE_NUMBER":
		position["SequenceNumber"] = rd.start.sequence
	case "AT_TIMESTAMP":
		position["Timestamp"] = rd.start.timestamp
	}
	body, err := json.Marshal(map[string]any{"ConsumerARN": rd.mapping.EventSourceArn, "ShardId": rd.shardID, "StartingPosition": position})
	if err != nil {
		lambdaSetESMProcessingResult(rd.mapping.UUID, "PROBLEM: "+err.Error())
		return nil, false, funcrt.Blocked
	}
	ctx, cancel := context.WithCancel(rd.ctx)
	reader, pipe := io.Pipe()
	w := &lambdaStreamWriter{header: http.Header{}, pipe: pipe}
	called := make(chan struct{})
	go func() {
		defer close(called)
		header := http.Header{"Content-Type": {"application/x-amz-json-1.1"}, "X-Amz-Target": {"Kinesis_20131202.SubscribeToShard"}}
		if err := awsCallStream(ctx, rd.actor, "kinesis", http.MethodPost, "/", header, body, w); err != nil {
			_ = pipe.CloseWithError(err)
			return
		}
		_ = pipe.Close()
	}()
	frames := make(chan lambdaKinesisFrame)
	go lambdaKinesisReadFrames(ctx, w, reader, frames)
	defer func() {
		cancel()
		_ = reader.Close()
		<-called
	}()

reading:
	for len(records) < rd.batchSize {
		select {
		case <-rd.ctx.Done():
			return nil, false, funcrt.Polled
		case <-rd.window:
			break reading
		case <-rd.windowOver:
			break reading
		case frame, open := <-frames:
			if !open {
				// The subscription lasts five minutes; the next poll renews it.
				break reading
			}
			if frame.err != nil {
				if rd.ctx.Err() == nil {
					lambdaSetESMProcessingResult(rd.mapping.UUID, "PROBLEM: "+frame.err.Error())
				}
				if len(records) > 0 {
					break reading
				}
				return nil, false, lambdaKinesisRefused(rd.ctx)
			}
			start, end, found := lambdaKinesisShardHashRange(rd.mapping.EventSourceArn, rd.shardID)
			if !found {
				return nil, false, lambdaKinesisRefused(rd.ctx)
			}
			event := lambdaKinesisDeaggregate(frame.event.Records, start, end)
			mine := rd.poller.mine(event)
			records = append(records, mine...)
			if len(records) == 0 && len(event) > 0 {
				rd.poller.checkpoint(event[len(event)-1].SequenceNumber)
			}
			if frame.event.ContinuationSequenceNumber == nil {
				return records, len(records) == 0, funcrt.Polled
			}
			if len(mine) > 0 && rd.window == nil {
				break reading
			}
		}
	}
	if len(records) > rd.batchSize {
		// The records past the batch come again from the checkpoint.
		records = records[:rd.batchSize]
	}
	return records, false, funcrt.Polled
}

// lambdaKinesisReadFrames decodes the subscription's answer into frames until
// it ends: an error answer, an exception frame, or the stream's close.
func lambdaKinesisReadFrames(ctx context.Context, w *lambdaStreamWriter, body io.Reader, frames chan<- lambdaKinesisFrame) {
	defer close(frames)
	send := func(frame lambdaKinesisFrame) bool {
		select {
		case frames <- frame:
			return true
		case <-ctx.Done():
			return false
		}
	}
	buffered := bufio.NewReader(body)
	if _, err := buffered.Peek(1); err != nil {
		if !errors.Is(err, io.EOF) && ctx.Err() == nil {
			send(lambdaKinesisFrame{err: err})
		}
		return
	}
	if status := int(w.status.Load()); status >= http.StatusBadRequest {
		answer, _ := io.ReadAll(buffered)
		code, message := awsJSONError(answer)
		send(lambdaKinesisFrame{err: fmt.Errorf("the SubscribeToShard call answered %d %s: %s", status, code, message)})
		return
	}
	for {
		headers, payload, err := awsEventStreamRead(buffered)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) && ctx.Err() == nil {
				send(lambdaKinesisFrame{err: err})
			}
			return
		}
		switch headers[":message-type"] {
		case "exception":
			var problem struct {
				Message string `json:"message"`
			}
			if err := json.Unmarshal(payload, &problem); err != nil {
				problem.Message = string(payload)
			}
			send(lambdaKinesisFrame{err: fmt.Errorf("the subscription ended with %s: %s", headers[":exception-type"], problem.Message)})
			return
		case "event":
			if headers[":event-type"] != "SubscribeToShardEvent" {
				continue
			}
			var event kinesisSubscribeToShardEvent
			if err := json.Unmarshal(payload, &event); err != nil {
				send(lambdaKinesisFrame{err: fmt.Errorf("the subscription sent an unreadable SubscribeToShardEvent: %w", err)})
				return
			}
			if !send(lambdaKinesisFrame{event: event}) {
				return
			}
		}
	}
}

// kplMagic opens a record the Kinesis Producer Library aggregated
// (kpl-aggregation-format.md.gz).
var kplMagic = []byte{0xF3, 0x89, 0x9A, 0xC2}

// lambdaKinesisDeaggregate splits the records the Kinesis Producer Library
// aggregated into their user records. "With enhanced fan-out: First, Lambda
// decodes the aggregated event into its individual events. The aggregated
// event can have a different partition key than events it contains. However,
// events that don't correspond to the partition key are dropped"
// (with-kinesis.md.gz): a user record whose explicit hash key, or the MD5 of
// whose partition key, falls outside the shard's hash key range
// (kinesis-aggregation-potential-data-loss.md.gz). A record without the magic
// number and a matching MD5 is a user record of its own.
func lambdaKinesisDeaggregate(records []kinesisGetRecordsRecord, start, end *big.Int) []kinesisGetRecordsRecord {
	var out []kinesisGetRecordsRecord
	for _, record := range records {
		aggregate, ok := kplDecode(record.Data)
		if !ok {
			out = append(out, record)
			continue
		}
		for _, user := range aggregate.records {
			key, hash, ok := aggregate.keys(user)
			if !ok || hash.Cmp(start) < 0 || hash.Cmp(end) > 0 {
				continue
			}
			split := record
			split.PartitionKey = key
			split.Data = user.data
			out = append(out, split)
		}
	}
	return out
}

// lambdaKinesisShardHashRange is the hash key range of the shard a consumer
// or stream ARN names.
func lambdaKinesisShardHashRange(arn, shardID string) (start, end *big.Int, ok bool) {
	stream, ok := kinesisStreamByARN(arn)
	if !ok {
		return nil, nil, false
	}
	for _, shard := range stream.Shards {
		if shard.ShardId == shardID {
			start, end = kinesisHashRange(shard)
			return start, end, start != nil && end != nil
		}
	}
	return nil, nil, false
}

// kplAggregate is an AggregatedRecord: its key tables and user records.
type kplAggregate struct {
	partitionKeys    []string
	explicitHashKeys []string
	records          []kplUserRecord
}

type kplUserRecord struct {
	keyIndex  uint64
	hashIndex *uint64
	data      []byte
}

// keys resolves a user record's partition key and the hash key that places
// it: its explicit hash key, or the MD5 of its partition key.
func (a kplAggregate) keys(record kplUserRecord) (string, *big.Int, bool) {
	if record.keyIndex >= uint64(len(a.partitionKeys)) {
		return "", nil, false
	}
	key := a.partitionKeys[record.keyIndex]
	if record.hashIndex == nil {
		return key, streamlog.KeyHash(key), true
	}
	if *record.hashIndex >= uint64(len(a.explicitHashKeys)) {
		return "", nil, false
	}
	hash, ok := new(big.Int).SetString(a.explicitHashKeys[*record.hashIndex], 10)
	return key, hash, ok
}

// kplDecode reads an AggregatedRecord (kpl-aggregation-format.md.gz).
func kplDecode(data []byte) (kplAggregate, bool) {
	var aggregate kplAggregate
	if len(data) < len(kplMagic)+md5.Size || !bytes.HasPrefix(data, kplMagic) {
		return aggregate, false
	}
	message := data[len(kplMagic) : len(data)-md5.Size]
	if sum := md5.Sum(message); !bytes.Equal(sum[:], data[len(data)-md5.Size:]) {
		return aggregate, false
	}
	err := protoFields(message, func(field int, value []byte, _ uint64) error {
		switch field {
		case 1:
			aggregate.partitionKeys = append(aggregate.partitionKeys, string(value))
		case 2:
			aggregate.explicitHashKeys = append(aggregate.explicitHashKeys, string(value))
		case 3:
			var record kplUserRecord
			if err := protoFields(value, func(field int, value []byte, number uint64) error {
				switch field {
				case 1:
					record.keyIndex = number
				case 2:
					record.hashIndex = &number
				case 3:
					record.data = value
				}
				return nil
			}); err != nil {
				return err
			}
			aggregate.records = append(aggregate.records, record)
		}
		return nil
	})
	return aggregate, err == nil
}

// protoFields walks a protocol buffer message's fields, handing each to visit
// with its bytes when length-delimited or its number when a varint.
func protoFields(message []byte, visit func(field int, value []byte, number uint64) error) error {
	for len(message) > 0 {
		tag, n := binary.Uvarint(message)
		if n <= 0 {
			return errors.New("protobuf: bad field tag")
		}
		message = message[n:]
		field, wireType := int(tag>>3), tag&7
		switch wireType {
		case 0:
			number, n := binary.Uvarint(message)
			if n <= 0 {
				return errors.New("protobuf: bad varint")
			}
			message = message[n:]
			if err := visit(field, nil, number); err != nil {
				return err
			}
		case 1, 5:
			width := 8
			if wireType == 5 {
				width = 4
			}
			if len(message) < width {
				return errors.New("protobuf: truncated fixed field")
			}
			message = message[width:]
		case 2:
			length, n := binary.Uvarint(message)
			if n <= 0 || uint64(len(message)-n) < length {
				return errors.New("protobuf: truncated length-delimited field")
			}
			value := message[n : n+int(length)]
			message = message[n+int(length):]
			if err := visit(field, value, 0); err != nil {
				return err
			}
		default:
			return fmt.Errorf("protobuf: unsupported wire type %d", wireType)
		}
	}
	return nil
}
