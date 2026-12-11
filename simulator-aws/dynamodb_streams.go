package main

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/kvstore"
	"github.com/e6qu/sockerless-cloud/sim/signals"
)

// Amazon DynamoDB Streams records every change to the items of a table whose
// StreamSpecification enables a stream (ddb-streams.md.gz). Each stream has
// one shard, open while the stream is enabled; disabling the stream or
// deleting the table closes it, and its records stay readable for 24 hours.
// The service speaks awsJson1_0 under the X-Amz-Target prefix
// DynamoDBStreams_20120810 and signs as dynamodb
// (dynamodb-streams.smithy.json.gz).

type DDBStreamSpecification struct {
	StreamEnabled  bool   `json:"StreamEnabled"`
	StreamViewType string `json:"StreamViewType,omitempty"`
}

type DDBStream struct {
	StreamArn               string              `json:"streamArn"`
	StreamLabel             string              `json:"streamLabel"`
	TableName               string              `json:"tableName"`
	StreamViewType          string              `json:"streamViewType"`
	KeySchema               []DDBKeySchemaEntry `json:"keySchema"`
	CreationRequestDateTime float64             `json:"creationRequestDateTime"`
	ShardID                 string              `json:"shardId"`
	// StartingSequence precedes every record of the shard and
	// EndingSequence, once the shard closes, follows every one.
	StartingSequence uint64 `json:"startingSequence"`
	EndingSequence   uint64 `json:"endingSequence,omitempty"`
	DisabledAt       int64  `json:"disabledAt,omitempty"`
	// TrimmedThrough is the highest sequence number trimmed for age.
	TrimmedThrough uint64 `json:"trimmedThrough,omitempty"`
}

type ddbStreamChange = kvstore.Change[map[string]any]

var (
	ddbStreams       sim.Store[DDBStream]
	ddbStreamChanges *kvstore.ChangeLog[map[string]any]
	ddbStreamCounter sim.Store[uint64]
	// ddbStreamMu orders sequence numbers with the appends that use them, so
	// a reader positioned after a sequence number never misses a lower one.
	ddbStreamMu sync.Mutex
	// ddbStreamSignals announces a stream's ARN when a record arrives or its
	// shard closes.
	ddbStreamSignals = signals.New[string]()
)

const (
	// "All data in DynamoDB Streams is subject to a 24-hour lifetime."
	ddbStreamRetention = 24 * time.Hour
	// "A shard iterator expires 15 minutes after it is retrieved."
	ddbStreamIteratorLifetime = 15 * time.Minute
	// "GetRecords can retrieve a maximum of 1 MB of data or 1000 stream
	// records, whichever comes first."
	ddbStreamGetRecordsLimit = 1000
	ddbStreamGetRecordsBytes = 1 << 20
)

var ddbStreamViewTypes = map[string]bool{"KEYS_ONLY": true, "NEW_IMAGE": true, "OLD_IMAGE": true, "NEW_AND_OLD_IMAGES": true}

func registerDynamoDBStreams(r *AWSRouter, srv *sim.Server) {
	cloudTrailDeclareDataEvents("dynamodbstreams.amazonaws.com", "GetRecords", "GetShardIterator")
	ddbStreams = sim.MakeStore[DDBStream](srv.DB(), "ddb_streams")
	ddbStreamChanges = kvstore.NewChangeLog(sim.MakeStore[ddbStreamChange](srv.DB(), "ddb_stream_records"), ddbStreamRetention)
	ddbStreamCounter = sim.MakeStore[uint64](srv.DB(), "ddb_stream_sequence")
	r.Register("DynamoDBStreams_20120810.ListStreams", handleDDBStreamsListStreams)
	r.Register("DynamoDBStreams_20120810.DescribeStream", handleDDBStreamsDescribeStream)
	r.Register("DynamoDBStreams_20120810.GetShardIterator", handleDDBStreamsGetShardIterator)
	r.Register("DynamoDBStreams_20120810.GetRecords", handleDDBStreamsGetRecords)
}

// ddbStreamNextSequence takes the next sequence number; ddbStreamMu is held.
func ddbStreamNextSequence() uint64 {
	n, _ := ddbStreamCounter.Get("next")
	n++
	ddbStreamCounter.Put("next", n)
	return n
}

// A sequence number is 21 to 40 digits (GetShardIterator's SequenceNumber).
func ddbStreamSequence(n uint64) string { return fmt.Sprintf("%021d", n) }

func ddbParseStreamSequence(s string) (uint64, bool) {
	if len(s) < 21 || len(s) > 40 {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 64)
	return n, err == nil
}

// ddbValidateStreamSpecification checks a StreamSpecification a request
// carries.
func ddbValidateStreamSpecification(spec *DDBStreamSpecification) string {
	if spec == nil || !spec.StreamEnabled {
		return ""
	}
	if spec.StreamViewType == "" {
		return "One or more parameter values were invalid: StreamViewType is required when StreamEnabled is true"
	}
	if !ddbStreamViewTypes[spec.StreamViewType] {
		return fmt.Sprintf("1 validation error detected: Value '%s' at 'streamSpecification.streamViewType' failed to satisfy constraint: Member must satisfy enum value set: [NEW_IMAGE, OLD_IMAGE, NEW_AND_OLD_IMAGES, KEYS_ONLY]", spec.StreamViewType)
	}
	return ""
}

func ddbStreamEnabled(t DDBTable) bool {
	return t.StreamSpecification != nil && t.StreamSpecification.StreamEnabled && t.LatestStreamArn != ""
}

// ddbOpenStream gives t a new stream: "If you disable and then re-enable a
// stream on the table, a new stream is created with a different stream
// descriptor." The descriptor is the label, the creation time in UTC.
func ddbOpenStream(t *DDBTable, viewType string, now time.Time) {
	label := now.UTC().Format("2006-01-02T15:04:05.000")
	for label <= t.LatestStreamLabel {
		now = now.Add(time.Millisecond)
		label = now.UTC().Format("2006-01-02T15:04:05.000")
	}
	suffix := make([]byte, 4)
	_, _ = rand.Read(suffix)
	ddbStreamMu.Lock()
	start := ddbStreamNextSequence()
	ddbStreamMu.Unlock()
	stream := DDBStream{
		StreamArn:               t.TableArn + "/stream/" + label,
		StreamLabel:             label,
		TableName:               t.TableName,
		StreamViewType:          viewType,
		KeySchema:               t.KeySchema,
		CreationRequestDateTime: float64(now.UnixMilli()) / 1000,
		ShardID:                 fmt.Sprintf("shardId-%020d-%s", now.UnixMilli(), hex.EncodeToString(suffix)),
		StartingSequence:        start,
	}
	ddbStreams.Put(stream.StreamArn, stream)
	t.StreamSpecification = &DDBStreamSpecification{StreamEnabled: true, StreamViewType: viewType}
	t.LatestStreamLabel = label
	t.LatestStreamArn = stream.StreamArn
}

// ddbCloseStream closes the stream's shard: "If you disable a stream, any
// shards that are open will be closed."
func ddbCloseStream(arn string, now time.Time) {
	ddbStreamMu.Lock()
	defer ddbStreamMu.Unlock()
	stream, ok := ddbStreams.Get(arn)
	if !ok || stream.EndingSequence != 0 {
		return
	}
	stream.EndingSequence = ddbStreamNextSequence()
	stream.DisabledAt = now.UnixMilli()
	ddbStreams.Put(arn, stream)
	ddbStreamSignals.Announce(arn)
}

// ddbStreamCapture records one item write on the table's stream and its
// Kinesis data stream destinations, unless the write changed nothing: "If
// you perform a PutItem or UpdateItem operation that does not change any data
// in an item, DynamoDB Streams does not write a stream record for that
// operation." expired marks a delete Time to Live made.
func ddbStreamCapture(t DDBTable, key string, old map[string]any, hadOld bool, updated map[string]any, hasUpdated bool, expired bool) {
	if !hadOld && !hasUpdated {
		return
	}
	if hadOld && hasUpdated && reflect.DeepEqual(old, updated) {
		return
	}
	change := ddbStreamChange{Key: key, At: time.Now().UTC(), Expired: expired}
	switch {
	case !hadOld:
		change.Op = kvstore.OpCreate
	case !hasUpdated:
		change.Op = kvstore.OpDelete
	default:
		change.Op = kvstore.OpReplace
	}
	if hasUpdated {
		change.Current = &updated
	}
	if hadOld {
		change.Previous = &old
	}
	ddbKinesisReplicate(t, change)
	settings, _ := ddbTableSettings.Get(t.TableName)
	recovered, streamed := ddbPITREnabled(settings), ddbStreamEnabled(t)
	if !recovered && !streamed {
		return
	}
	ddbStreamMu.Lock()
	defer ddbStreamMu.Unlock()
	change.Seq = ddbStreamNextSequence()
	if recovered {
		ddbPITRChanges.Append(t.TableId, change)
	}
	if !streamed {
		return
	}
	stream, ok := ddbStreams.Get(t.LatestStreamArn)
	if !ok || stream.EndingSequence != 0 {
		return
	}
	ddbStreamChanges.Append(stream.StreamArn, change)
	ddbStreamSignals.Announce(stream.StreamArn)
}

// ddbStreamLive returns the stream, trimming records past their lifetime,
// or nothing once a disabled stream's records have all expired: "There is no
// mechanism for manually deleting an existing stream. You must wait until the
// retention limit expires (24 hours), and all the stream records will be
// deleted."
func ddbStreamLive(arn string, now time.Time) (DDBStream, bool) {
	stream, ok := ddbStreams.Get(arn)
	if !ok {
		return DDBStream{}, false
	}
	if stream.DisabledAt != 0 && now.Sub(time.UnixMilli(stream.DisabledAt)) >= ddbStreamRetention {
		ddbStreams.Delete(arn)
		ddbStreamChanges.Drop(arn + "/")
		return DDBStream{}, false
	}
	if trimmed := ddbStreamChanges.Trim(arn, now.Add(-ddbStreamRetention)); trimmed > stream.TrimmedThrough {
		ddbStreams.Upsert(arn, func(s *DDBStream) { s.TrimmedThrough = max(s.TrimmedThrough, trimmed) })
		stream.TrimmedThrough = trimmed
	}
	return stream, true
}

func ddbStreamNotFound(w http.ResponseWriter, arn string) {
	AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
		"Requested resource not found: Stream: %s not found", arn)
}

func handleDDBStreamsListStreams(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ExclusiveStartStreamArn string `json:"ExclusiveStartStreamArn"`
		Limit                   *int   `json:"Limit"`
		TableName               string `json:"TableName"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	limit := 100
	if req.Limit != nil {
		limit = *req.Limit
	}
	now := time.Now()
	var arns []string
	for _, entry := range ddbStreams.ListPrefix("") {
		if req.TableName != "" && entry.Item.TableName != req.TableName {
			continue
		}
		if _, ok := ddbStreamLive(entry.ID, now); ok {
			arns = append(arns, entry.ID)
		}
	}
	sort.Strings(arns)
	if req.ExclusiveStartStreamArn != "" {
		at := sort.SearchStrings(arns, req.ExclusiveStartStreamArn)
		if at < len(arns) && arns[at] == req.ExclusiveStartStreamArn {
			at++
		}
		arns = arns[at:]
	}
	out := map[string]any{}
	if len(arns) > limit {
		arns = arns[:limit]
		out["LastEvaluatedStreamArn"] = arns[limit-1]
	}
	streams := make([]map[string]any, 0, len(arns))
	for _, arn := range arns {
		stream, _ := ddbStreams.Get(arn)
		streams = append(streams, map[string]any{"StreamArn": arn, "StreamLabel": stream.StreamLabel, "TableName": stream.TableName})
	}
	out["Streams"] = streams
	writeDDBJSON(w, http.StatusOK, out)
}

func ddbStreamShard(stream DDBStream) map[string]any {
	sequences := map[string]any{"StartingSequenceNumber": ddbStreamSequence(stream.StartingSequence)}
	if stream.EndingSequence != 0 {
		sequences["EndingSequenceNumber"] = ddbStreamSequence(stream.EndingSequence)
	}
	return map[string]any{"ShardId": stream.ShardID, "SequenceNumberRange": sequences}
}

func ddbStreamStatus(stream DDBStream) string {
	if stream.EndingSequence != 0 {
		return "DISABLED"
	}
	return "ENABLED"
}

func handleDDBStreamsDescribeStream(w http.ResponseWriter, r *http.Request) {
	var req struct {
		StreamArn             string `json:"StreamArn"`
		ExclusiveStartShardId string `json:"ExclusiveStartShardId"`
		ShardFilter           *struct {
			Type    string `json:"Type"`
			ShardId string `json:"ShardId"`
		} `json:"ShardFilter"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	stream, ok := ddbStreamLive(req.StreamArn, time.Now())
	if !ok {
		ddbStreamNotFound(w, req.StreamArn)
		return
	}
	shards := []map[string]any{}
	switch {
	case req.ShardFilter != nil:
		// CHILD_SHARDS lists the shards split from the named one; the
		// stream's one shard never splits.
	case req.ExclusiveStartShardId == stream.ShardID:
	default:
		shards = append(shards, ddbStreamShard(stream))
	}
	writeDDBJSON(w, http.StatusOK, map[string]any{"StreamDescription": map[string]any{
		"CreationRequestDateTime": stream.CreationRequestDateTime,
		"KeySchema":               stream.KeySchema,
		"Shards":                  shards,
		"StreamArn":               stream.StreamArn,
		"StreamLabel":             stream.StreamLabel,
		"StreamStatus":            ddbStreamStatus(stream),
		"StreamViewType":          stream.StreamViewType,
		"TableName":               stream.TableName,
	}})
}

// ddbStreamIterator is the position a shard iterator names: the records
// after sequence number After. The token leads with the stream's ARN, as
// DynamoDB Streams' does, so an SDK reads the account from it.
type ddbStreamIterator struct {
	Shard    string `json:"s"`
	After    uint64 `json:"a"`
	IssuedAt int64  `json:"t"`
}

func ddbEncodeStreamIterator(arn string, it ddbStreamIterator) string {
	body, _ := json.Marshal(it)
	return arn + "|1|" + base64.StdEncoding.EncodeToString(body)
}

func ddbDecodeStreamIterator(token string) (string, ddbStreamIterator, bool) {
	parts := strings.SplitN(token, "|", 3)
	if len(parts) != 3 || parts[1] != "1" {
		return "", ddbStreamIterator{}, false
	}
	body, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		return "", ddbStreamIterator{}, false
	}
	var it ddbStreamIterator
	if json.Unmarshal(body, &it) != nil {
		return "", ddbStreamIterator{}, false
	}
	return parts[0], it, true
}

// ddbStreamLast is the sequence number LATEST reads after: the shard's last
// record, its start when it holds none, or its end once closed.
func ddbStreamLast(stream DDBStream) uint64 {
	if stream.EndingSequence != 0 {
		return stream.EndingSequence
	}
	last := max(stream.StartingSequence, stream.TrimmedThrough)
	for {
		page := ddbStreamChanges.Read(stream.StreamArn, last, ddbStreamGetRecordsLimit)
		if len(page) == 0 {
			return last
		}
		last = page[len(page)-1].Seq
	}
}

func handleDDBStreamsGetShardIterator(w http.ResponseWriter, r *http.Request) {
	var req struct {
		StreamArn         string   `json:"StreamArn"`
		ShardId           string   `json:"ShardId"`
		ShardIteratorType string   `json:"ShardIteratorType"`
		SequenceNumber    string   `json:"SequenceNumber"`
		Timestamp         *float64 `json:"Timestamp"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	now := time.Now()
	stream, ok := ddbStreamLive(req.StreamArn, now)
	if !ok {
		ddbStreamNotFound(w, req.StreamArn)
		return
	}
	if req.ShardId != stream.ShardID {
		AWSErrorf(w, "ResourceNotFoundException", http.StatusBadRequest,
			"Requested resource not found: Shard: %s in Stream: %s not found", req.ShardId, req.StreamArn)
		return
	}
	horizon := max(stream.StartingSequence, stream.TrimmedThrough)
	var after uint64
	switch req.ShardIteratorType {
	case "TRIM_HORIZON":
		after = horizon
	case "LATEST":
		after = ddbStreamLast(stream)
	case "AT_SEQUENCE_NUMBER", "AFTER_SEQUENCE_NUMBER":
		seq, ok := ddbParseStreamSequence(req.SequenceNumber)
		if !ok || seq < stream.StartingSequence || stream.EndingSequence != 0 && seq > stream.EndingSequence {
			AWSErrorf(w, "ValidationException", http.StatusBadRequest,
				"Invalid SequenceNumber %s for shard %s", req.SequenceNumber, req.ShardId)
			return
		}
		after = seq
		if req.ShardIteratorType == "AT_SEQUENCE_NUMBER" {
			after = seq - 1
		}
	case "AT_TIMESTAMP":
		if req.Timestamp == nil {
			AWSError(w, "ValidationException", "Timestamp is required for ShardIteratorType AT_TIMESTAMP", http.StatusBadRequest)
			return
		}
		at := time.UnixMilli(int64(*req.Timestamp * 1000))
		after = ddbStreamLast(stream)
		for _, change := range ddbStreamChanges.Read(stream.StreamArn, horizon, 0) {
			if !change.At.Before(at) {
				after = change.Seq - 1
				break
			}
		}
	}
	if after < stream.TrimmedThrough {
		AWSError(w, "TrimmedDataAccessException", "The data you are trying to access has been trimmed.", http.StatusBadRequest)
		return
	}
	writeDDBJSON(w, http.StatusOK, map[string]any{"ShardIterator": ddbEncodeStreamIterator(stream.StreamArn,
		ddbStreamIterator{Shard: stream.ShardID, After: after, IssuedAt: now.UnixMilli()})})
}

func handleDDBStreamsGetRecords(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ShardIterator string `json:"ShardIterator"`
		Limit         *int   `json:"Limit"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	limit := ddbStreamGetRecordsLimit
	if req.Limit != nil {
		if *req.Limit > ddbStreamGetRecordsLimit {
			AWSError(w, "LimitExceededException", "GetRecords was called with a value of more than 1000 for the limit request parameter.", http.StatusBadRequest)
			return
		}
		limit = *req.Limit
	}
	arn, it, ok := ddbDecodeStreamIterator(req.ShardIterator)
	if !ok {
		AWSError(w, "ValidationException", "Invalid ShardIterator", http.StatusBadRequest)
		return
	}
	now := time.Now()
	if now.Sub(time.UnixMilli(it.IssuedAt)) > ddbStreamIteratorLifetime {
		AWSError(w, "ExpiredIteratorException", "The provided iterator exceeds the maximum age allowed.", http.StatusBadRequest)
		return
	}
	stream, ok := ddbStreamLive(arn, now)
	if !ok || it.Shard != stream.ShardID {
		ddbStreamNotFound(w, arn)
		return
	}
	if it.After < stream.TrimmedThrough {
		AWSError(w, "TrimmedDataAccessException", "The data you are trying to access has been trimmed.", http.StatusBadRequest)
		return
	}
	records := []map[string]any{}
	size := 0
	next := it.After
	for _, change := range ddbStreamChanges.Read(arn, it.After, limit) {
		record, recordSize := ddbStreamRecord(stream, change)
		if len(records) > 0 && size+recordSize > ddbStreamGetRecordsBytes {
			break
		}
		records = append(records, record)
		size += recordSize
		next = change.Seq
	}
	out := map[string]any{"Records": records}
	// "If set to null, the shard has been closed and the requested iterator
	// will not return any more data."
	if stream.EndingSequence == 0 || len(ddbStreamChanges.Read(arn, next, 1)) > 0 {
		out["NextShardIterator"] = ddbEncodeStreamIterator(arn, ddbStreamIterator{Shard: it.Shard, After: next, IssuedAt: now.UnixMilli()})
	}
	writeDDBJSON(w, http.StatusOK, out)
}

// ddbStreamRecord renders a change as a Record of GetRecords and gives its
// SizeBytes.
func ddbStreamRecord(stream DDBStream, change ddbStreamChange) (map[string]any, int) {
	body, size := ddbChangeBody(stream.KeySchema, stream.StreamViewType, change)
	// "rounded down to the closest second"
	body["ApproximateCreationDateTime"] = float64(change.At.Unix())
	body["SequenceNumber"] = ddbStreamSequence(change.Seq)
	body["StreamViewType"] = stream.StreamViewType
	id := md5.Sum([]byte(stream.StreamArn + "/" + ddbStreamSequence(change.Seq)))
	record := ddbChangeRecord(change, body)
	record["eventID"] = hex.EncodeToString(id[:])
	record["eventVersion"] = "1.0"
	return record, size
}

// ddbChangeBody is the dynamodb member of a change's record: the item's keys
// and the images viewType names, and its SizeBytes.
func ddbChangeBody(keySchema []DDBKeySchemaEntry, viewType string, change ddbStreamChange) (map[string]any, int) {
	image := change.Previous
	if change.Current != nil {
		image = change.Current
	}
	keys := map[string]any{}
	for _, k := range keySchema {
		if v, ok := (*image)[k.AttributeName]; ok {
			keys[k.AttributeName] = v
		}
	}
	size := ddbItemSizeBytes(keys)
	body := map[string]any{"Keys": keys}
	if change.Current != nil && (viewType == "NEW_IMAGE" || viewType == "NEW_AND_OLD_IMAGES") {
		body["NewImage"] = *change.Current
		size += ddbItemSizeBytes(*change.Current)
	}
	if change.Previous != nil && (viewType == "OLD_IMAGE" || viewType == "NEW_AND_OLD_IMAGES") {
		body["OldImage"] = *change.Previous
		size += ddbItemSizeBytes(*change.Previous)
	}
	body["SizeBytes"] = size
	return body, size
}

// ddbChangeRecord wraps a change's dynamodb member in the record's envelope.
func ddbChangeRecord(change ddbStreamChange, body map[string]any) map[string]any {
	eventName := map[kvstore.ChangeOp]string{kvstore.OpCreate: "INSERT", kvstore.OpReplace: "MODIFY", kvstore.OpDelete: "REMOVE"}[change.Op]
	record := map[string]any{
		"awsRegion":   awsRegion(),
		"dynamodb":    body,
		"eventName":   eventName,
		"eventSource": "aws:dynamodb",
	}
	if change.Expired {
		record["userIdentity"] = map[string]any{"PrincipalId": "dynamodb.amazonaws.com", "Type": "Service"}
	}
	return record
}
