package main

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
)

// A table export writes the table's items, as they stood at a time in the
// point-in-time recovery window, to Amazon S3 (ddb-export-output.md.gz):
// prefix/AWSDynamoDB/<export ID>/ holds _started, the manifests and their
// checksums, and the data files a full export writes; an incremental
// export's data files go to prefix/AWSDynamoDB/data/. DynamoDB writes the
// objects through Amazon S3's own API with the credential of the principal
// that requested the export, so the bucket's and the principal's policies
// decide whether it may.

type DDBExport struct {
	ExportArn                      string                    `json:"ExportArn"`
	TableArn                       string                    `json:"TableArn"`
	TableId                        string                    `json:"TableId"`
	ExportStatus                   string                    `json:"ExportStatus"`
	ExportFormat                   string                    `json:"ExportFormat"`
	ExportType                     string                    `json:"ExportType"`
	ExportTime                     float64                   `json:"ExportTime"`
	StartTime                      float64                   `json:"StartTime"`
	EndTime                        float64                   `json:"EndTime"`
	S3Bucket                       string                    `json:"S3Bucket"`
	S3BucketOwner                  string                    `json:"S3BucketOwner,omitempty"`
	S3Prefix                       string                    `json:"S3Prefix"`
	S3SseAlgorithm                 string                    `json:"S3SseAlgorithm,omitempty"`
	S3SseKmsKeyId                  string                    `json:"S3SseKmsKeyId,omitempty"`
	ItemCount                      int64                     `json:"ItemCount"`
	BilledSizeBytes                int64                     `json:"BilledSizeBytes"`
	ExportManifest                 string                    `json:"ExportManifest,omitempty"`
	FailureCode                    string                    `json:"FailureCode,omitempty"`
	FailureMessage                 string                    `json:"FailureMessage,omitempty"`
	ClientToken                    string                    `json:"ClientToken"`
	IncrementalExportSpecification *DDBIncrementalExportSpec `json:"IncrementalExportSpecification,omitempty"`
	FilterSpecification            *DDBExportFilter          `json:"FilterSpecification,omitempty"`
	Requester                      ddbJobRequester           `json:"Requester"`
	// ExportInstant is the export time to the nanosecond, as the change log
	// keeps its changes: ExportTime holds the milliseconds the wire carries,
	// and an export of now must not undo a write earlier in its millisecond.
	ExportInstant time.Time `json:"ExportInstant"`
}

type DDBIncrementalExportSpec struct {
	ExportFromTime float64 `json:"ExportFromTime"`
	ExportToTime   float64 `json:"ExportToTime"`
	ExportViewType string  `json:"ExportViewType"`
}

type DDBExportFilter struct {
	FilterExpression          string            `json:"FilterExpression,omitempty"`
	ProjectionExpression      string            `json:"ProjectionExpression,omitempty"`
	KeyConditionExpression    string            `json:"KeyConditionExpression,omitempty"`
	ExpressionAttributeNames  map[string]string `json:"ExpressionAttributeNames,omitempty"`
	ExpressionAttributeValues map[string]any    `json:"ExpressionAttributeValues,omitempty"`
}

// ddbJobRequester is the credential an export or import reaches Amazon S3
// with: the one that signed the request.
type ddbJobRequester struct {
	AccessKeyID  string `json:"AccessKeyID"`
	SessionToken string `json:"SessionToken,omitempty"`
}

func ddbRequesterOf(r *http.Request) ddbJobRequester {
	return ddbJobRequester{AccessKeyID: iamAccessKeyIDFromRequest(r), SessionToken: sigv4PresentedSessionToken(r)}
}

func (q ddbJobRequester) actor() awsActor {
	return awsActor{AccessKeyID: q.AccessKeyID, SessionToken: q.SessionToken}
}

const (
	ddbIncrementalMinPeriod = 15 * time.Minute
	ddbIncrementalMaxPeriod = 24 * time.Hour
)

var ddbJobServer *sim.Server

// ddbJobID is the <milliseconds>-<8 hex digits> token exports and imports
// carry, which makes two jobs on one bucket and prefix not collide.
func ddbJobID(now time.Time) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%014d-%s", now.UnixMilli(), hex.EncodeToString(b[:]))
}

// ddbDataFileName is a data file's 26-character lowercase name.
func ddbDataFileName() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	var b [26]byte
	_, _ = rand.Read(b[:])
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b[:])
}

func ddbExportDescription(e DDBExport) map[string]any {
	d := map[string]any{
		"ExportArn":       e.ExportArn,
		"ExportStatus":    e.ExportStatus,
		"ExportFormat":    e.ExportFormat,
		"ExportType":      e.ExportType,
		"TableArn":        e.TableArn,
		"TableId":         e.TableId,
		"StartTime":       e.StartTime,
		"S3Bucket":        e.S3Bucket,
		"S3SseAlgorithm":  e.S3SseAlgorithm,
		"ItemCount":       e.ItemCount,
		"BilledSizeBytes": e.BilledSizeBytes,
	}
	optional := map[string]string{
		"S3BucketOwner":  e.S3BucketOwner,
		"S3Prefix":       e.S3Prefix,
		"S3SseKmsKeyId":  e.S3SseKmsKeyId,
		"ExportManifest": e.ExportManifest,
		"FailureCode":    e.FailureCode,
		"FailureMessage": e.FailureMessage,
		"ClientToken":    e.ClientToken,
	}
	for name, value := range optional {
		if value != "" {
			d[name] = value
		}
	}
	if e.EndTime > 0 {
		d["EndTime"] = e.EndTime
	}
	if e.ExportTime > 0 {
		d["ExportTime"] = e.ExportTime
	}
	if e.IncrementalExportSpecification != nil {
		d["IncrementalExportSpecification"] = e.IncrementalExportSpecification
	}
	if e.FilterSpecification != nil {
		d["FilterSpecification"] = e.FilterSpecification
	}
	return d
}

func handleDDBExportTableToPointInTime(w http.ResponseWriter, r *http.Request) {
	var req ddbExportRequest
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	token := req.ClientToken
	request := req
	request.ClientToken = ""
	arn, ok := ddbIdempotent(w, ddbExportTokens, token, request, "ExportConflictException",
		func() (string, error) { return ddbStartExport(w, r, req) })
	if !ok {
		return
	}
	e, _ := ddbExports.Get(arn)
	writeDDBJSON(w, http.StatusOK, map[string]any{"ExportDescription": ddbExportDescription(e)})
}

type ddbExportRequest struct {
	TableArn                       string                    `json:"TableArn"`
	S3Bucket                       string                    `json:"S3Bucket"`
	S3BucketOwner                  string                    `json:"S3BucketOwner"`
	S3Prefix                       string                    `json:"S3Prefix"`
	S3SseAlgorithm                 string                    `json:"S3SseAlgorithm"`
	S3SseKmsKeyId                  string                    `json:"S3SseKmsKeyId"`
	ExportFormat                   string                    `json:"ExportFormat"`
	ExportType                     string                    `json:"ExportType"`
	ExportTime                     *float64                  `json:"ExportTime"`
	ClientToken                    string                    `json:"ClientToken"`
	IncrementalExportSpecification *DDBIncrementalExportSpec `json:"IncrementalExportSpecification"`
	FilterSpecification            *DDBExportFilter          `json:"FilterSpecification"`
}

// ddbStartExport validates an export and starts it, answering its ARN, or
// writes the refusal and answers errDDBAnswered.
func ddbStartExport(w http.ResponseWriter, r *http.Request, req ddbExportRequest) (string, error) {
	name, t, ok := ddbTableByArn(req.TableArn)
	if !ok {
		AWSErrorf(w, "TableNotFoundException", http.StatusBadRequest, "Table not found: %s", req.TableArn)
		return "", errDDBAnswered
	}
	now := time.Now().UTC()
	settings, _ := ddbTableSettings.Get(name)
	earliest, latest, enabled := ddbPITRWindow(t, settings, now)
	if !enabled {
		AWSErrorf(w, "PointInTimeRecoveryUnavailableException", http.StatusBadRequest,
			"Point in time recovery is not enabled for table '%s'", name)
		return "", errDDBAnswered
	}
	e := DDBExport{
		ExportArn:      ddbExportArn(t.TableArn, ddbJobID(now)),
		TableArn:       t.TableArn,
		TableId:        t.TableId,
		ExportStatus:   "IN_PROGRESS",
		ExportFormat:   cmp.Or(req.ExportFormat, "DYNAMODB_JSON"),
		ExportType:     cmp.Or(req.ExportType, "FULL_EXPORT"),
		StartTime:      ddbEpochSeconds(now),
		S3Bucket:       req.S3Bucket,
		S3BucketOwner:  req.S3BucketOwner,
		S3Prefix:       req.S3Prefix,
		S3SseAlgorithm: cmp.Or(req.S3SseAlgorithm, "AES256"),
		S3SseKmsKeyId:  req.S3SseKmsKeyId,
		ClientToken:    req.ClientToken,
		Requester:      ddbRequesterOf(r),
	}
	if f := req.FilterSpecification; f != nil && (f.FilterExpression != "" || f.KeyConditionExpression != "" || f.ProjectionExpression != "") {
		e.FilterSpecification = f
	}
	inWindow := func(at time.Time) bool { return !at.Before(earliest) && !at.After(latest) }
	switch e.ExportType {
	case "FULL_EXPORT":
		at := latest
		if req.ExportTime != nil {
			at = ddbTimeOfEpochSeconds(*req.ExportTime)
		}
		if !inWindow(at) {
			AWSErrorf(w, "InvalidExportTimeException", http.StatusBadRequest,
				"Export time %s is outside the point in time recovery window %s to %s",
				at.Format(time.RFC3339), earliest.Format(time.RFC3339), latest.Format(time.RFC3339))
			return "", errDDBAnswered
		}
		e.ExportTime, e.ExportInstant = ddbEpochSeconds(at), at
	case "INCREMENTAL_EXPORT":
		spec := req.IncrementalExportSpecification
		if spec == nil || spec.ExportFromTime == 0 {
			AWSError(w, "ValidationException", "IncrementalExportSpecification.ExportFromTime is required for an INCREMENTAL_EXPORT", http.StatusBadRequest)
			return "", errDDBAnswered
		}
		if spec.ExportToTime == 0 {
			spec.ExportToTime = ddbEpochSeconds(latest)
		}
		spec.ExportViewType = cmp.Or(spec.ExportViewType, "NEW_AND_OLD_IMAGES")
		from, to := ddbTimeOfEpochSeconds(spec.ExportFromTime), ddbTimeOfEpochSeconds(spec.ExportToTime)
		if period := to.Sub(from); period < ddbIncrementalMinPeriod || period > ddbIncrementalMaxPeriod {
			AWSError(w, "ValidationException", "The export period duration must be at least 15 minutes and be no longer than 24 hours", http.StatusBadRequest)
			return "", errDDBAnswered
		}
		if !inWindow(from) || !inWindow(to) {
			AWSErrorf(w, "InvalidExportTimeException", http.StatusBadRequest,
				"Export period %s to %s is outside the point in time recovery window %s to %s",
				from.Format(time.RFC3339), to.Format(time.RFC3339), earliest.Format(time.RFC3339), latest.Format(time.RFC3339))
			return "", errDDBAnswered
		}
		e.IncrementalExportSpecification = spec
	default:
		AWSErrorf(w, "ValidationException", http.StatusBadRequest, "Unknown ExportType %s", e.ExportType)
		return "", errDDBAnswered
	}
	if e.ExportFormat != "DYNAMODB_JSON" && e.ExportFormat != "ION" {
		AWSErrorf(w, "ValidationException", http.StatusBadRequest, "Unknown ExportFormat %s", e.ExportFormat)
		return "", errDDBAnswered
	}
	ddbExports.Put(e.ExportArn, e)
	ddbScheduleJob("Amazon DynamoDB table export", func(ctx context.Context) { ddbRunExport(ctx, e.ExportArn) })
	return e.ExportArn, nil
}

// ddbScheduleJob runs an export or import on the server's background
// workers, which outlive the request and stop with the simulator; a job a
// stopping simulator interrupts resumes in the next process.
func ddbScheduleJob(name string, job func(context.Context)) {
	var workerCtx context.Context
	run, ok := bg.Handoff(func() { job(workerCtx) })
	if !ok {
		return
	}
	ddbJobServer.StartBackground(name, func(ctx context.Context) {
		workerCtx = ctx
		run()
	})
}

func ddbRecoverJobs() {
	for _, e := range ddbExports.List() {
		if e.ExportStatus == "IN_PROGRESS" {
			arn := e.ExportArn
			ddbScheduleJob("Amazon DynamoDB table export", func(ctx context.Context) { ddbRunExport(ctx, arn) })
		}
	}
	for _, im := range ddbImports.List() {
		if im.ImportStatus == "IN_PROGRESS" {
			arn := im.ImportArn
			ddbScheduleJob("Amazon DynamoDB table import", func(ctx context.Context) { ddbRunImport(ctx, arn) })
		}
	}
}

// ddbExportPaths are an export's object keys.
type ddbExportPaths struct {
	root, data string
}

func ddbExportKeys(e DDBExport) ddbExportPaths {
	prefix := e.S3Prefix
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	id := e.ExportArn[strings.LastIndex(e.ExportArn, "/")+1:]
	paths := ddbExportPaths{root: prefix + "AWSDynamoDB/" + id + "/", data: prefix + "AWSDynamoDB/" + id + "/data/"}
	if e.ExportType == "INCREMENTAL_EXPORT" {
		paths.data = prefix + "AWSDynamoDB/data/"
	}
	return paths
}

func ddbRunExport(ctx context.Context, arn string) {
	e, ok := ddbExports.Get(arn)
	if !ok || e.ExportStatus != "IN_PROGRESS" {
		return
	}
	finish := func(mutate func(*DDBExport)) {
		ddbExports.Update(arn, func(stored *DDBExport) {
			mutate(stored)
			stored.EndTime = ddbEpochSeconds(time.Now().UTC())
		})
	}
	lines, items, billed, err := ddbExportLines(e)
	if err != nil {
		finish(func(stored *DDBExport) {
			stored.ExportStatus, stored.FailureCode, stored.FailureMessage = "FAILED", "TableNotFound", err.Error()
		})
		return
	}
	manifest, err := ddbWriteExport(ctx, e, lines, items, billed)
	if err != nil {
		finish(func(stored *DDBExport) {
			stored.ExportStatus = "FAILED"
			stored.FailureCode, stored.FailureMessage = ddbS3Failure(err)
		})
		return
	}
	finish(func(stored *DDBExport) {
		stored.ExportStatus = "COMPLETED"
		stored.ItemCount = items
		stored.BilledSizeBytes = billed
		stored.ExportManifest = manifest
	})
}

// ddbExportLines renders the export's data file lines from the table as it
// stood at the export time, or from the items that changed over the
// incremental export's period.
func ddbExportLines(e DDBExport) (lines [][]byte, items, billed int64, err error) {
	name, t, ok := ddbTableByArn(e.TableArn)
	if !ok || t.TableId != e.TableId {
		return nil, 0, 0, fmt.Errorf("table %s no longer exists", e.TableArn)
	}
	settings, _ := ddbTableSettings.Get(name)
	if _, _, enabled := ddbPITRWindow(t, settings, time.Now().UTC()); !enabled {
		return nil, 0, 0, fmt.Errorf("point in time recovery is no longer enabled for table '%s'", name)
	}
	if e.IncrementalExportSpecification == nil {
		at := e.ExportInstant
		if at.IsZero() {
			at = ddbTimeOfEpochSeconds(e.ExportTime)
		}
		snapshot := ddbItemsAt(t, at)
		keys := make([]string, 0, len(snapshot))
		for key := range snapshot {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			item := snapshot[key]
			billed += int64(ddbItemSizeBytes(item))
			item, keep, err := ddbExportFiltered(e.FilterSpecification, item)
			if err != nil {
				return nil, 0, 0, err
			}
			if !keep {
				continue
			}
			line, err := ddbExportItemLine(e.ExportFormat, item)
			if err != nil {
				return nil, 0, 0, err
			}
			lines = append(lines, line)
			items++
		}
		return lines, items, billed, nil
	}
	spec := e.IncrementalExportSpecification
	for _, change := range ddbChangesBetween(t, ddbTimeOfEpochSeconds(spec.ExportFromTime), ddbTimeOfEpochSeconds(spec.ExportToTime)) {
		latestImage := change.Current
		if latestImage == nil {
			latestImage = change.Previous
		}
		billed += int64(ddbItemSizeBytes(*latestImage))
		if _, keep, err := ddbExportFiltered(e.FilterSpecification, *latestImage); err != nil {
			return nil, 0, 0, err
		} else if !keep {
			continue
		}
		line, err := ddbIncrementalLine(e, t, change)
		if err != nil {
			return nil, 0, 0, err
		}
		lines = append(lines, line)
		items++
	}
	return lines, items, billed, nil
}

// ddbExportFiltered applies a filtered export's key condition and filter to
// the item and its projection to what is kept (ddb-export-filtered.md.gz).
func ddbExportFiltered(f *DDBExportFilter, item map[string]any) (map[string]any, bool, error) {
	if f == nil {
		return item, true, nil
	}
	for _, expr := range []string{f.KeyConditionExpression, f.FilterExpression} {
		if expr == "" {
			continue
		}
		matched, err := ddbEvalCondition(item, true, expr, f.ExpressionAttributeNames, f.ExpressionAttributeValues)
		if err != nil {
			return nil, false, err
		}
		if !matched {
			return nil, false, nil
		}
	}
	if f.ProjectionExpression != "" {
		item = ddbProjectItem(item, f.ProjectionExpression, f.ExpressionAttributeNames)
	}
	return item, true, nil
}

func ddbExportItemLine(format string, item map[string]any) ([]byte, error) {
	if format == "ION" {
		return ddbIonLine(ddbIonAttributes("Item", item))
	}
	return json.Marshal(map[string]any{"Item": item})
}

// ddbIncrementalLine is one changed item: Metadata, Keys and the images its
// view type keeps, as the incremental export output table lays them out.
func ddbIncrementalLine(e DDBExport, t DDBTable, change ddbStreamChange) ([]byte, error) {
	latestImage := change.Current
	if latestImage == nil {
		latestImage = change.Previous
	}
	keys := map[string]any{}
	for _, k := range t.KeySchema {
		keys[k.AttributeName] = (*latestImage)[k.AttributeName]
	}
	project := func(image map[string]any) map[string]any {
		if e.FilterSpecification != nil && e.FilterSpecification.ProjectionExpression != "" {
			return ddbProjectItem(image, e.FilterSpecification.ProjectionExpression, e.FilterSpecification.ExpressionAttributeNames)
		}
		return image
	}
	micros := change.At.UnixMicro()
	withOld := e.IncrementalExportSpecification.ExportViewType == "NEW_AND_OLD_IMAGES" && change.Previous != nil
	if e.ExportFormat == "ION" {
		fields := []ddbIonNamedValue{
			ddbIonAttributes("Keys", keys),
			ddbIonAttributes("Metadata", map[string]any{"WriteTimestampMicros": map[string]any{"N": strconv.FormatInt(micros, 10)}}),
		}
		if withOld {
			fields = append(fields, ddbIonAttributes("OldImage", project(*change.Previous)))
		}
		if change.Current != nil {
			fields = append(fields, ddbIonAttributes("NewImage", project(*change.Current)))
		}
		return ddbIonLine(ddbIonStruct("Record", fields...))
	}
	line := struct {
		Metadata map[string]any `json:"Metadata"`
		Keys     map[string]any `json:"Keys"`
		OldImage map[string]any `json:"OldImage,omitempty"`
		NewImage map[string]any `json:"NewImage,omitempty"`
	}{
		Metadata: map[string]any{"WriteTimestampMicros": map[string]any{"N": strconv.FormatInt(micros, 10)}},
		Keys:     keys,
	}
	if withOld {
		line.OldImage = project(*change.Previous)
	}
	if change.Current != nil {
		line.NewImage = project(*change.Current)
	}
	return json.Marshal(line)
}

// ddbWriteExport writes the export's objects and returns the summary
// manifest's key.
func ddbWriteExport(ctx context.Context, e DDBExport, lines [][]byte, items, billed int64) (string, error) {
	paths := ddbExportKeys(e)
	if _, err := ddbS3Put(ctx, e, paths.root+"_started", nil); err != nil {
		return "", err
	}
	var data bytes.Buffer
	zw := gzip.NewWriter(&data)
	for _, line := range lines {
		_, _ = zw.Write(line)
		_, _ = zw.Write([]byte("\n"))
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	extension := ".json.gz"
	if e.ExportFormat == "ION" {
		extension = ".ion.gz"
	}
	dataKey := paths.data + ddbDataFileName() + extension
	etag, err := ddbS3Put(ctx, e, dataKey, data.Bytes())
	if err != nil {
		return "", err
	}
	sum := md5.Sum(data.Bytes())
	filesManifest, _ := json.Marshal(map[string]any{
		"itemCount":     items,
		"md5Checksum":   base64.StdEncoding.EncodeToString(sum[:]),
		"etag":          etag,
		"dataFileS3Key": dataKey,
	})
	filesManifest = append(filesManifest, '\n')
	filesKey := paths.root + "manifest-files.json"
	if err := ddbS3PutWithChecksum(ctx, e, filesKey, paths.root+"manifest-files.checksum", filesManifest); err != nil {
		return "", err
	}
	summary := ddbExportSummary(e, filesKey, items, billed)
	summaryJSON, _ := json.Marshal(summary)
	summaryKey := paths.root + "manifest-summary.json"
	if err := ddbS3PutWithChecksum(ctx, e, summaryKey, paths.root+"manifest-summary.checksum", summaryJSON); err != nil {
		return "", err
	}
	return summaryKey, nil
}

func ddbS3PutWithChecksum(ctx context.Context, e DDBExport, key, checksumKey string, body []byte) error {
	if _, err := ddbS3Put(ctx, e, key, body); err != nil {
		return err
	}
	sum := md5.Sum(body)
	_, err := ddbS3Put(ctx, e, checksumKey, []byte(hex.EncodeToString(sum[:])))
	return err
}

func ddbExportTimestamp(seconds float64) string {
	return ddbTimeOfEpochSeconds(seconds).Format("2006-01-02T15:04:05.000Z")
}

// ddbExportSummary is manifest-summary.json. exportType appears only for an
// incremental export.
func ddbExportSummary(e DDBExport, filesKey string, items, billed int64) map[string]any {
	var kmsKey any
	if e.S3SseKmsKeyId != "" {
		kmsKey = e.S3SseKmsKeyId
	}
	summary := map[string]any{
		"exportArn":          e.ExportArn,
		"startTime":          ddbExportTimestamp(e.StartTime),
		"endTime":            ddbExportTimestamp(ddbEpochSeconds(time.Now().UTC())),
		"tableArn":           e.TableArn,
		"tableId":            e.TableId,
		"s3Bucket":           e.S3Bucket,
		"s3Prefix":           e.S3Prefix,
		"s3SseAlgorithm":     e.S3SseAlgorithm,
		"s3SseKmsKeyId":      kmsKey,
		"manifestFilesS3Key": filesKey,
		"billedSizeBytes":    billed,
		"itemCount":          items,
		"outputFormat":       e.ExportFormat,
	}
	if spec := e.IncrementalExportSpecification; spec != nil {
		summary["version"] = "2023-08-01"
		summary["exportFromTime"] = ddbExportTimestamp(spec.ExportFromTime)
		summary["exportToTime"] = ddbExportTimestamp(spec.ExportToTime)
		summary["outputView"] = spec.ExportViewType
		summary["exportType"] = "INCREMENTAL_EXPORT"
	} else {
		summary["version"] = "2020-06-30"
		summary["exportTime"] = ddbExportTimestamp(e.ExportTime)
	}
	if e.FilterSpecification != nil {
		summary["filterSpecification"] = e.FilterSpecification
	}
	return summary
}

// ddbS3Error is a refusal Amazon S3 answered a job's call with.
type ddbS3Error struct {
	Status    int
	Code      string `xml:"Code"`
	Message   string `xml:"Message"`
	RequestID string `xml:"RequestId"`
}

func (e *ddbS3Error) Error() string {
	return fmt.Sprintf("%s (Service: Amazon S3; Status Code: %d; Error Code: %s; Request ID: %s; Proxy: null)",
		e.Message, e.Status, e.Code, e.RequestID)
}

// ddbS3Failure is the FailureCode and FailureMessage of a job Amazon S3
// refused: S3 and the error code, then S3's message with the call's details
// (ddb-import-validation.md.gz).
func ddbS3Failure(err error) (string, string) {
	if refused, ok := err.(*ddbS3Error); ok {
		return "S3" + refused.Code, refused.Error()
	}
	return "S3Error", err.Error()
}

func ddbS3Call(ctx context.Context, q ddbJobRequester, method, path string, header http.Header, body []byte) (*sim.CallResponse, error) {
	response, err := awsCallResponse(ctx, q.actor(), "s3", method, path, header, body)
	if err != nil {
		return nil, err
	}
	if response.StatusCode >= http.StatusMultipleChoices {
		refused := &ddbS3Error{Status: response.StatusCode}
		_ = xml.Unmarshal(response.Body.Bytes(), refused)
		return nil, refused
	}
	return response, nil
}

func ddbS3ObjectPath(bucket, key string) string {
	return "/" + bucket + "/" + (&url.URL{Path: key}).EscapedPath()
}

// ddbS3Put writes one export object and returns its ETag.
func ddbS3Put(ctx context.Context, e DDBExport, key string, body []byte) (string, error) {
	header := http.Header{"X-Amz-Server-Side-Encryption": {strings.ToLower(e.S3SseAlgorithm)}}
	if e.S3SseAlgorithm == "KMS" {
		header.Set("X-Amz-Server-Side-Encryption", "aws:kms")
		if e.S3SseKmsKeyId != "" {
			header.Set("X-Amz-Server-Side-Encryption-Aws-Kms-Key-Id", e.S3SseKmsKeyId)
		}
	} else {
		header.Set("X-Amz-Server-Side-Encryption", "AES256")
	}
	if e.S3BucketOwner != "" {
		header.Set("X-Amz-Expected-Bucket-Owner", e.S3BucketOwner)
	}
	response, err := ddbS3Call(ctx, e.Requester, http.MethodPut, ddbS3ObjectPath(e.S3Bucket, key), header, body)
	if err != nil {
		return "", err
	}
	return strings.Trim(response.Header().Get("ETag"), `"`), nil
}
