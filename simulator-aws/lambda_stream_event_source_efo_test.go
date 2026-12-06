package main

import (
	"bytes"
	"crypto/md5"
	"encoding/binary"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/sim/streamlog"
)

// A frame the simulator encodes decodes to its string headers and payload,
// and a frame with a damaged byte fails its CRC.
func TestEventStreamFrameRoundTrips(t *testing.T) {
	frame := awsEventStreamMessage(map[string]string{":message-type": "event", ":event-type": "SubscribeToShardEvent"}, []byte(`{"Records":[]}`))
	headers, payload, err := awsEventStreamRead(bytes.NewReader(frame))
	if err != nil {
		t.Fatal(err)
	}
	if headers[":event-type"] != "SubscribeToShardEvent" || headers[":message-type"] != "event" || string(payload) != `{"Records":[]}` {
		t.Fatalf("decoded %v %q", headers, payload)
	}
	frame[len(frame)-6] ^= 0xFF
	if _, _, err := awsEventStreamRead(bytes.NewReader(frame)); err == nil {
		t.Fatal("a damaged frame decoded")
	}
}

// kplRecord builds an aggregated record as kpl-aggregation-format.md.gz lays
// it out: the magic number, an AggregatedRecord, and the message's MD5.
func kplRecord(aggregate kplAggregate) []byte {
	field := func(number int, wireType byte, body []byte) []byte {
		out := binary.AppendUvarint(nil, uint64(number)<<3|uint64(wireType))
		if wireType == 2 {
			out = binary.AppendUvarint(out, uint64(len(body)))
		}
		return append(out, body...)
	}
	var message []byte
	for _, key := range aggregate.partitionKeys {
		message = append(message, field(1, 2, []byte(key))...)
	}
	for _, key := range aggregate.explicitHashKeys {
		message = append(message, field(2, 2, []byte(key))...)
	}
	for _, record := range aggregate.records {
		inner := field(1, 0, binary.AppendUvarint(nil, record.keyIndex))
		if record.hashIndex != nil {
			inner = append(inner, field(2, 0, binary.AppendUvarint(nil, *record.hashIndex))...)
		}
		inner = append(inner, field(3, 2, record.data)...)
		message = append(message, field(3, 2, inner)...)
	}
	sum := md5.Sum(message)
	return append(append(append([]byte{}, kplMagic...), message...), sum[:]...)
}

// An aggregated record splits into the user records whose hash key falls in
// the shard's range, each under its own partition key: the MD5 of the key,
// or the explicit hash key the record names. A plain record passes as it is.
func TestKPLAggregatedRecordsSplitByHashKey(t *testing.T) {
	shard := streamlog.KeyHash("orders")
	zero := uint64(0)
	aggregated := kplRecord(kplAggregate{
		partitionKeys:    []string{"orders", "other", "placed"},
		explicitHashKeys: []string{shard.String()},
		records: []kplUserRecord{
			{keyIndex: 0, data: []byte("first")},
			{keyIndex: 1, data: []byte("dropped")},
			{keyIndex: 2, hashIndex: &zero, data: []byte("second")},
		},
	})
	got := lambdaKinesisDeaggregate([]kinesisGetRecordsRecord{
		{SequenceNumber: "1", PartitionKey: "other", Data: aggregated},
		{SequenceNumber: "2", PartitionKey: "elsewhere", Data: []byte("plain")},
	}, shard, shard)
	var data, keys []string
	for _, record := range got {
		data = append(data, string(record.Data))
		keys = append(keys, record.PartitionKey)
	}
	if strings.Join(data, ",") != "first,second,plain" || strings.Join(keys, ",") != "orders,placed,elsewhere" {
		t.Fatalf("deaggregated %q under %q", data, keys)
	}
	if got[0].SequenceNumber != "1" || got[1].SequenceNumber != "1" || got[2].SequenceNumber != "2" {
		t.Fatalf("user records keep their aggregate's sequence number: %+v", got)
	}
	damaged := append([]byte{}, aggregated...)
	damaged[len(damaged)-1] ^= 0xFF
	if out := lambdaKinesisDeaggregate([]kinesisGetRecordsRecord{{PartitionKey: "orders", Data: damaged}}, shard, shard); len(out) != 1 || !bytes.Equal(out[0].Data, damaged) {
		t.Fatal("a record whose MD5 does not match is a user record of its own")
	}
}
