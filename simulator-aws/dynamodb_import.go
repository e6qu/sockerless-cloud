package main

import (
	"bufio"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"

	"github.com/e6qu/sockerless-cloud/sim"
)

// A table import creates a new table and loads it from every Amazon S3 object
// under a bucket and key prefix, in CSV, DynamoDB JSON or Amazon Ion, each
// object compressed with GZIP, ZSTD or not at all (ddb-import-how.md.gz,
// ddb-import-format.md.gz). DynamoDB reads the objects through Amazon S3's
// API with the requester's credential. An item that fails validation is
// skipped, counted and logged to the /aws-dynamodb/imports log group, and
// the import ends FAILED with ItemValidationError; a source DynamoDB cannot
// reach fails the import before the table is created
// (ddb-import-validation.md.gz).

const ddbImportLogGroup = "/aws-dynamodb/imports"

type DDBImport struct {
	ImportArn               string          `json:"ImportArn"`
	ImportStatus            string          `json:"ImportStatus"`
	TableArn                string          `json:"TableArn"`
	TableId                 string          `json:"TableId"`
	ClientToken             string          `json:"ClientToken,omitempty"`
	S3Bucket                string          `json:"S3Bucket"`
	S3BucketOwner           string          `json:"S3BucketOwner,omitempty"`
	S3KeyPrefix             string          `json:"S3KeyPrefix,omitempty"`
	InputFormat             string          `json:"InputFormat"`
	InputFormatOptions      json.RawMessage `json:"InputFormatOptions,omitempty"`
	InputCompressionType    string          `json:"InputCompressionType"`
	TableCreationParameters json.RawMessage `json:"TableCreationParameters"`
	StartTime               float64         `json:"StartTime"`
	EndTime                 float64         `json:"EndTime,omitempty"`
	ProcessedSizeBytes      int64           `json:"ProcessedSizeBytes"`
	ProcessedItemCount      int64           `json:"ProcessedItemCount"`
	ImportedItemCount       int64           `json:"ImportedItemCount"`
	ErrorCount              int64           `json:"ErrorCount"`
	FailureCode             string          `json:"FailureCode,omitempty"`
	FailureMessage          string          `json:"FailureMessage,omitempty"`
	Requester               ddbJobRequester `json:"Requester"`
}

// ddbTableCreation is what an import reads of its TableCreationParameters;
// the description echoes the parameters as the request gave them.
type ddbTableCreation struct {
	TableName              string                    `json:"TableName"`
	KeySchema              []DDBKeySchemaEntry       `json:"KeySchema"`
	AttributeDefinitions   []DDBAttributeDef         `json:"AttributeDefinitions"`
	BillingMode            string                    `json:"BillingMode"`
	GlobalSecondaryIndexes []DDBGlobalSecondaryIndex `json:"GlobalSecondaryIndexes"`
}

type ddbCSVOptions struct {
	Csv *struct {
		Delimiter  string   `json:"Delimiter"`
		HeaderList []string `json:"HeaderList"`
	} `json:"Csv"`
}

func (im DDBImport) creation() ddbTableCreation {
	var tc ddbTableCreation
	_ = json.Unmarshal(im.TableCreationParameters, &tc)
	return tc
}

func (im DDBImport) id() string { return im.ImportArn[strings.LastIndex(im.ImportArn, "/")+1:] }

func ddbImportLogGroupArn() string { return cwLogGroupArn(ddbImportLogGroup) + ":*" }

func ddbImportSource(im DDBImport) map[string]any {
	source := map[string]any{"S3Bucket": im.S3Bucket}
	if im.S3BucketOwner != "" {
		source["S3BucketOwner"] = im.S3BucketOwner
	}
	if im.S3KeyPrefix != "" {
		source["S3KeyPrefix"] = im.S3KeyPrefix
	}
	return source
}

func ddbImportDescription(im DDBImport) map[string]any {
	d := map[string]any{
		"ImportArn":               im.ImportArn,
		"ImportStatus":            im.ImportStatus,
		"TableArn":                im.TableArn,
		"TableId":                 im.TableId,
		"S3BucketSource":          ddbImportSource(im),
		"ErrorCount":              im.ErrorCount,
		"CloudWatchLogGroupArn":   ddbImportLogGroupArn(),
		"InputFormat":             im.InputFormat,
		"InputCompressionType":    im.InputCompressionType,
		"TableCreationParameters": im.TableCreationParameters,
		"StartTime":               im.StartTime,
		"ProcessedSizeBytes":      im.ProcessedSizeBytes,
		"ProcessedItemCount":      im.ProcessedItemCount,
		"ImportedItemCount":       im.ImportedItemCount,
	}
	if len(im.InputFormatOptions) > 0 {
		d["InputFormatOptions"] = im.InputFormatOptions
	}
	if im.ClientToken != "" {
		d["ClientToken"] = im.ClientToken
	}
	if im.EndTime > 0 {
		d["EndTime"] = im.EndTime
	}
	if im.FailureCode != "" {
		d["FailureCode"] = im.FailureCode
		d["FailureMessage"] = im.FailureMessage
	}
	return d
}

func handleDDBImportTable(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ClientToken          string          `json:"ClientToken"`
		InputFormat          string          `json:"InputFormat"`
		InputFormatOptions   json.RawMessage `json:"InputFormatOptions"`
		InputCompressionType string          `json:"InputCompressionType"`
		S3BucketSource       struct {
			S3Bucket      string `json:"S3Bucket"`
			S3BucketOwner string `json:"S3BucketOwner"`
			S3KeyPrefix   string `json:"S3KeyPrefix"`
		} `json:"S3BucketSource"`
		TableCreationParameters json.RawMessage `json:"TableCreationParameters"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	var tc ddbTableCreation
	if err := json.Unmarshal(req.TableCreationParameters, &tc); err != nil || tc.TableName == "" {
		AWSError(w, "ValidationException", "TableCreationParameters.TableName is required", http.StatusBadRequest)
		return
	}
	switch req.InputFormat {
	case "CSV", "DYNAMODB_JSON", "ION":
	default:
		AWSErrorf(w, "ValidationException", http.StatusBadRequest, "Unknown InputFormat %s", req.InputFormat)
		return
	}
	compression := cmp.Or(req.InputCompressionType, "NONE")
	switch compression {
	case "GZIP", "ZSTD", "NONE":
	default:
		AWSErrorf(w, "ValidationException", http.StatusBadRequest, "Unknown InputCompressionType %s", compression)
		return
	}
	if req.ClientToken != "" {
		for _, existing := range ddbImports.List() {
			if existing.ClientToken != req.ClientToken {
				continue
			}
			if existing.creation().TableName != tc.TableName || existing.S3Bucket != req.S3BucketSource.S3Bucket ||
				existing.S3KeyPrefix != req.S3BucketSource.S3KeyPrefix || existing.InputFormat != req.InputFormat {
				AWSErrorf(w, "ImportConflictException", http.StatusBadRequest,
					"An import with client token %s exists with different parameters", req.ClientToken)
				return
			}
			writeDDBJSON(w, http.StatusOK, map[string]any{"ImportTableDescription": ddbImportDescription(existing)})
			return
		}
	}
	if _, exists := ddbTables.Get(tc.TableName); exists || ddbImportInProgress(tc.TableName) {
		AWSErrorf(w, "ResourceInUseException", http.StatusBadRequest, "Table already exists: %s", tc.TableName)
		return
	}
	now := time.Now().UTC()
	tableArn := ddbTableArn(tc.TableName)
	im := DDBImport{
		ImportArn:               ddbImportArn(tableArn, ddbJobID(now)),
		ImportStatus:            "IN_PROGRESS",
		TableArn:                tableArn,
		TableId:                 sim.NewUUID(),
		ClientToken:             req.ClientToken,
		S3Bucket:                req.S3BucketSource.S3Bucket,
		S3BucketOwner:           req.S3BucketSource.S3BucketOwner,
		S3KeyPrefix:             req.S3BucketSource.S3KeyPrefix,
		InputFormat:             req.InputFormat,
		InputFormatOptions:      req.InputFormatOptions,
		InputCompressionType:    compression,
		TableCreationParameters: req.TableCreationParameters,
		StartTime:               ddbEpochSeconds(now),
		Requester:               ddbRequesterOf(r),
	}
	ddbImports.Put(im.ImportArn, im)
	ddbScheduleJob("Amazon DynamoDB table import", func(ctx context.Context) { ddbRunImport(ctx, im.ImportArn) })
	writeDDBJSON(w, http.StatusOK, map[string]any{"ImportTableDescription": ddbImportDescription(im)})
}

func ddbImportInProgress(table string) bool {
	for _, im := range ddbImports.List() {
		if im.ImportStatus == "IN_PROGRESS" && im.creation().TableName == table {
			return true
		}
	}
	return false
}

func handleDDBDescribeImport(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ImportArn string `json:"ImportArn"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	im, ok := ddbImports.Get(req.ImportArn)
	if !ok {
		AWSErrorf(w, "ImportNotFoundException", http.StatusBadRequest, "Import not found: %s", req.ImportArn)
		return
	}
	writeDDBJSON(w, http.StatusOK, map[string]any{"ImportTableDescription": ddbImportDescription(im)})
}

func handleDDBListImports(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TableArn  string `json:"TableArn"`
		PageSize  int    `json:"PageSize"`
		NextToken string `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	all := ddbImports.List()
	filtered := all[:0:0]
	for _, im := range all {
		if req.TableArn == "" || im.TableArn == req.TableArn {
			filtered = append(filtered, im)
		}
	}
	page, next, pageOK := awsKeyPage(w, ddbBadToken, filtered, func(it DDBImport) string { return it.ImportArn }, req.NextToken, req.PageSize, 0)
	if !pageOK {
		return
	}
	summaries := make([]map[string]any, 0, len(page))
	for _, im := range page {
		summary := map[string]any{
			"ImportArn":             im.ImportArn,
			"ImportStatus":          im.ImportStatus,
			"TableArn":              im.TableArn,
			"S3BucketSource":        ddbImportSource(im),
			"CloudWatchLogGroupArn": ddbImportLogGroupArn(),
			"InputFormat":           im.InputFormat,
			"StartTime":             im.StartTime,
		}
		if im.EndTime > 0 {
			summary["EndTime"] = im.EndTime
		}
		summaries = append(summaries, summary)
	}
	out := map[string]any{"ImportSummaryList": summaries}
	if next != "" {
		out["NextToken"] = next
	}
	writeDDBJSON(w, http.StatusOK, out)
}

func ddbRunImport(ctx context.Context, arn string) {
	im, ok := ddbImports.Get(arn)
	if !ok || im.ImportStatus != "IN_PROGRESS" {
		return
	}
	finish := func(mutate func(*DDBImport)) {
		ddbImports.Update(arn, func(stored *DDBImport) {
			mutate(stored)
			stored.EndTime = ddbEpochSeconds(time.Now().UTC())
		})
	}
	fail := func(err error) {
		finish(func(stored *DDBImport) {
			stored.ImportStatus = "FAILED"
			stored.FailureCode, stored.FailureMessage = ddbS3Failure(err)
		})
	}
	keys, err := ddbImportObjectKeys(ctx, im)
	if err != nil {
		fail(err)
		return
	}
	tc := im.creation()
	t := ddbRecreateTable(tc.TableName, tc.KeySchema, tc.AttributeDefinitions, tc.GlobalSecondaryIndexes, nil, cmp.Or(tc.BillingMode, "PROVISIONED"))
	t.TableId = im.TableId
	t.TableStatus = "CREATING"
	ddbTables.Put(tc.TableName, t)
	loader := &ddbImportLoader{im: im, table: t}
	for _, key := range keys {
		response, err := ddbS3Call(ctx, im.Requester, http.MethodGet, ddbS3ObjectPath(im.S3Bucket, key), ddbImportHeader(im), nil)
		if err != nil {
			ddbImportActivate(tc.TableName)
			fail(err)
			return
		}
		loader.object(key, response.Body.Bytes())
	}
	ddbImportActivate(tc.TableName)
	finish(func(stored *DDBImport) {
		stored.ProcessedSizeBytes = loader.processedBytes
		stored.ProcessedItemCount = loader.processed
		stored.ImportedItemCount = loader.imported
		stored.ErrorCount = loader.errors
		stored.ImportStatus = "COMPLETED"
		if loader.errors > 0 {
			stored.ImportStatus = "FAILED"
			stored.FailureCode = "ItemValidationError"
			stored.FailureMessage = "Some of the items failed validation checks and were not imported. Please check CloudWatch error logs for more details."
		}
	})
}

func ddbImportActivate(table string) {
	ddbTables.Update(table, func(t *DDBTable) { t.TableStatus = "ACTIVE" })
}

func ddbImportHeader(im DDBImport) http.Header {
	header := http.Header{}
	if im.S3BucketOwner != "" {
		header.Set("X-Amz-Expected-Bucket-Owner", im.S3BucketOwner)
	}
	return header
}

// ddbImportObjectKeys lists the source objects: the one the prefix names, or
// every object under it.
func ddbImportObjectKeys(ctx context.Context, im DDBImport) ([]string, error) {
	var keys []string
	token := ""
	for {
		query := url.Values{"list-type": {"2"}, "prefix": {im.S3KeyPrefix}}
		if token != "" {
			query.Set("continuation-token", token)
		}
		response, err := ddbS3Call(ctx, im.Requester, http.MethodGet, "/"+im.S3Bucket+"?"+query.Encode(), ddbImportHeader(im), nil)
		if err != nil {
			return nil, err
		}
		var page struct {
			Contents []struct {
				Key string `xml:"Key"`
			} `xml:"Contents"`
			IsTruncated           bool   `xml:"IsTruncated"`
			NextContinuationToken string `xml:"NextContinuationToken"`
		}
		if err := xml.Unmarshal(response.Body.Bytes(), &page); err != nil {
			return nil, err
		}
		for _, object := range page.Contents {
			if !strings.HasSuffix(object.Key, "/") {
				keys = append(keys, object.Key)
			}
		}
		if !page.IsTruncated {
			return keys, nil
		}
		token = page.NextContinuationToken
	}
}

// ddbImportLoader loads one import's objects into its table.
type ddbImportLoader struct {
	im                          DDBImport
	table                       DDBTable
	processedBytes              int64
	processed, imported, errors int64
	logStreamOpen               bool
}

func (l *ddbImportLoader) object(key string, raw []byte) {
	data, err := ddbDecompress(l.im.InputCompressionType, raw)
	if err != nil {
		l.reject(key, 0, err.Error())
		return
	}
	l.processedBytes += int64(len(data))
	index := 0
	each := func(item map[string]any, err error) {
		defer func() { index++ }()
		l.processed++
		if err != nil {
			l.reject(key, index, err.Error())
			return
		}
		l.load(key, index, item)
	}
	var whole error
	switch l.im.InputFormat {
	case "DYNAMODB_JSON":
		whole = ddbJSONLines(data, each)
	case "ION":
		whole = ddbIonItems(data, each)
	case "CSV":
		whole = l.csvItems(data, each)
	}
	if whole != nil {
		l.reject(key, index, whole.Error())
	}
}

func (l *ddbImportLoader) load(key string, index int, item map[string]any) {
	for _, k := range l.table.KeySchema {
		if _, ok := item[k.AttributeName]; !ok {
			l.reject(key, index, "One or more parameter values were invalid: Missing the key "+k.AttributeName+" in the item")
			return
		}
	}
	if message := ddbItemKeyError(l.table, item); message != "" {
		l.reject(key, index, message)
		return
	}
	unlock := ddbItemLocks.Lock(true, l.table.TableName)
	ddbPutItem(l.table, ddbItemKey(l.table, item), item)
	unlock()
	l.imported++
}

// reject counts an item that failed and logs it to the import's error stream.
func (l *ddbImportLoader) reject(key string, index int, message string) {
	l.errors++
	stream := l.im.id() + "/error"
	if !l.logStreamOpen {
		cwEnsureLogStream(ddbImportLogGroup, stream)
		l.logStreamOpen = true
	}
	entry, _ := json.Marshal(map[string]any{
		"itemS3Pointer": map[string]any{"bucket": l.im.S3Bucket, "key": key, "itemIndex": index},
		"importArn":     l.im.ImportArn,
		"errorMessages": []string{message},
	})
	cwIngestWorkloadLogLine(ddbImportLogGroup, stream, string(entry), time.Time{})
}

func ddbDecompress(compression string, raw []byte) ([]byte, error) {
	switch compression {
	case "GZIP":
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		return io.ReadAll(zr)
	case "ZSTD":
		decoder, err := zstd.NewReader(nil)
		if err != nil {
			return nil, err
		}
		defer decoder.Close()
		return decoder.DecodeAll(raw, nil)
	}
	return raw, nil
}

// ddbJSONLines reads DynamoDB JSON: one {"Item": {...}} per line.
func ddbJSONLines(data []byte, each func(map[string]any, error)) error {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var envelope struct {
			Item map[string]any `json:"Item"`
		}
		if err := json.Unmarshal(line, &envelope); err != nil {
			each(nil, err)
			continue
		}
		if envelope.Item == nil {
			each(nil, errors.New("the line holds no Item"))
			continue
		}
		each(envelope.Item, nil)
	}
	return scanner.Err()
}

// csvItems reads CSV: the first line names the columns unless HeaderList
// does; key attributes take their declared type and every other column is
// a string; an empty column is left out of the item.
func (l *ddbImportLoader) csvItems(data []byte, each func(map[string]any, error)) error {
	var options ddbCSVOptions
	_ = json.Unmarshal(l.im.InputFormatOptions, &options)
	reader := csv.NewReader(bytes.NewReader(data))
	reader.FieldsPerRecord = -1
	var header []string
	if options.Csv != nil {
		if d := options.Csv.Delimiter; d != "" {
			reader.Comma, _ = utf8.DecodeRuneInString(d)
		}
		header = options.Csv.HeaderList
	}
	keyTypes := map[string]string{}
	for _, def := range l.table.AttributeDefinitions {
		keyTypes[def.AttributeName] = def.AttributeType
	}
	for {
		record, err := reader.Read()
		if err == io.EOF {
			return nil
		}
		var parseErr *csv.ParseError
		if errors.As(err, &parseErr) {
			each(nil, err)
			continue
		}
		if err != nil {
			return err
		}
		if header == nil {
			header = record
			continue
		}
		item := map[string]any{}
		for i, column := range header {
			if i >= len(record) || record[i] == "" {
				continue
			}
			item[column] = map[string]any{cmp.Or(keyTypes[column], "S"): record[i]}
		}
		each(item, nil)
	}
}
