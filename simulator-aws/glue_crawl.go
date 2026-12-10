package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
	"github.com/google/uuid"
)

// GlueLastCrawlInfo is the Crawler's LastCrawl member.
type GlueLastCrawlInfo struct {
	Status        string  `json:"Status,omitempty"`
	ErrorMessage  string  `json:"ErrorMessage,omitempty"`
	LogGroup      string  `json:"LogGroup,omitempty"`
	LogStream     string  `json:"LogStream,omitempty"`
	MessagePrefix string  `json:"MessagePrefix,omitempty"`
	StartTime     float64 `json:"StartTime,omitempty"`
}

// GlueCrawlRecord is one crawl of a crawler, keyed by crawler name and crawl
// ID: the CrawlerHistory ListCrawls returns, plus the counts the crawl's
// summary and GetCrawlerMetrics read.
type GlueCrawlRecord struct {
	CrawlerName     string   `json:"crawlerName"`
	CrawlId         string   `json:"CrawlId"`
	State           string   `json:"State"`
	StartTime       float64  `json:"StartTime"`
	EndTime         float64  `json:"EndTime,omitempty"`
	ErrorMessage    string   `json:"ErrorMessage,omitempty"`
	TablesCreated   int      `json:"tablesCreated"`
	TablesUpdated   int      `json:"tablesUpdated"`
	TablesDeleted   int      `json:"tablesDeleted"`
	PartitionsAdded int      `json:"partitionsAdded"`
	Folders         []string `json:"folders,omitempty"`
	Trigger         string   `json:"-"`
	// Seq orders a crawler's crawls: two crawls can start within one
	// millisecond.
	Seq int `json:"seq"`
}

const glueCrawlerLogGroup = "/aws-glue/crawlers"

var (
	glueCrawls sim.Store[GlueCrawlRecord]
	// glueCrawlCancels holds the cancel of each crawl in progress, keyed by
	// crawl ID. The caller holds glueMu.
	glueCrawlCancels = map[string]chan struct{}{}
	// glueCrawlHook, when a unit test sets it, runs as a crawl begins.
	glueCrawlHook func(crawler string)
)

func glueCrawlKey(crawler, crawlID string) string { return crawler + "/" + crawlID }

func registerGlueCrawls(srv *sim.Server) {
	glueCrawls = sim.MakeStore[GlueCrawlRecord](srv.DB(), "glue_crawls")
	startGlueScheduledCrawlers(srv)
	srv.StartBackground("AWS Glue crawls in progress", func(context.Context) { glueResumeCrawls() })
}

// glueResumeCrawls runs again each crawl a persistent simulator stopped in
// the middle of, and ends as cancelled each that was stopping.
func glueResumeCrawls() {
	glueMu.Lock()
	defer glueMu.Unlock()
	for _, c := range glueCrawlers.List() {
		if c.CurrentCrawl == "" {
			continue
		}
		if c.State == "STOPPING" {
			glueFinishCrawlLocked(c.Name, c.CurrentCrawl, "STOPPED", "", glueCrawlRecord(c.Name, c.CurrentCrawl))
			continue
		}
		cancel := make(chan struct{})
		glueCrawlCancels[c.CurrentCrawl] = cancel
		crawler, id := c, c.CurrentCrawl
		bg.Go(func() { glueRunCrawl(crawler, id, cancel) })
	}
}

func glueCrawlRecord(crawler, crawlID string) GlueCrawlRecord {
	rec, _ := glueCrawls.Get(glueCrawlKey(crawler, crawlID))
	return rec
}

// glueStartCrawlLocked starts a crawl and answers its ID, or the refusal
// StartCrawler gives a crawler already crawling. The caller holds glueMu.
func glueStartCrawlLocked(name string) (string, string, string) {
	crawler, ok := glueCrawlers.Get(name)
	if !ok {
		return "", "EntityNotFoundException", "Crawler not found: " + name
	}
	if crawler.State != "READY" {
		return "", "CrawlerRunningException", "Crawler is already running: " + name
	}
	crawlID := uuid.NewString()
	now := glueCrawlNow()
	crawler.State = "RUNNING"
	crawler.CurrentCrawl = crawlID
	crawler.CurrentCrawlStart = now
	glueCrawlers.Put(name, crawler)
	glueCrawls.Put(glueCrawlKey(name, crawlID), GlueCrawlRecord{CrawlerName: name, CrawlId: crawlID, State: "RUNNING", StartTime: now,
		Seq: len(glueCrawls.ListPrefix(name + "/"))})
	cancel := make(chan struct{})
	glueCrawlCancels[crawlID] = cancel
	bg.Go(func() { glueRunCrawl(crawler, crawlID, cancel) })
	return crawlID, "", ""
}

// glueStopCrawlLocked moves a running crawl to STOPPING; the crawl ends
// cancelled at its next step. The caller holds glueMu.
func glueStopCrawlLocked(name string) (string, string) {
	crawler, ok := glueCrawlers.Get(name)
	if !ok {
		return "EntityNotFoundException", "Crawler not found: " + name
	}
	switch crawler.State {
	case "STOPPING":
		return "CrawlerStoppingException", "Crawler is stopping: " + name
	case "RUNNING":
	default:
		return "CrawlerNotRunningException", "Crawler is not running: " + name
	}
	crawler.State = "STOPPING"
	glueCrawlers.Put(name, crawler)
	if cancel, ok := glueCrawlCancels[crawler.CurrentCrawl]; ok {
		close(cancel)
		delete(glueCrawlCancels, crawler.CurrentCrawl)
	}
	return "", ""
}

var errGlueCrawlCancelled = errors.New("crawl cancelled")

// glueCrawlTargets are the CrawlerTargets a crawl reads.
type glueCrawlTargets struct {
	S3Targets []struct {
		Path       string   `json:"Path"`
		Exclusions []string `json:"Exclusions"`
		SampleSize *int     `json:"SampleSize"`
	} `json:"S3Targets"`
	JdbcTargets     []any `json:"JdbcTargets"`
	MongoDBTargets  []any `json:"MongoDBTargets"`
	DynamoDBTargets []any `json:"DynamoDBTargets"`
	CatalogTargets  []any `json:"CatalogTargets"`
	DeltaTargets    []any `json:"DeltaTargets"`
	IcebergTargets  []any `json:"IcebergTargets"`
	HudiTargets     []any `json:"HudiTargets"`
}

// glueCrawlerConfiguration is the Configuration JSON the vendored
// customizing-crawler pages describe.
type glueCrawlerConfiguration struct {
	Version       *float64 `json:"Version"`
	CrawlerOutput struct {
		Partitions struct {
			AddOrUpdateBehavior string `json:"AddOrUpdateBehavior"`
		} `json:"Partitions"`
		Tables struct {
			AddOrUpdateBehavior string `json:"AddOrUpdateBehavior"`
			TableThreshold      *int   `json:"TableThreshold"`
		} `json:"Tables"`
	} `json:"CrawlerOutput"`
	Grouping struct {
		TableGroupingPolicy     string `json:"TableGroupingPolicy"`
		TableLevelConfiguration int    `json:"TableLevelConfiguration"`
	} `json:"Grouping"`
}

func glueParseCrawlerConfiguration(s string) (glueCrawlerConfiguration, error) {
	var c glueCrawlerConfiguration
	if s == "" {
		return c, nil
	}
	if err := json.Unmarshal([]byte(s), &c); err != nil {
		return c, glueCrawlFail("Crawler configuration not valid: %v", err)
	}
	if c.Version == nil || *c.Version != 1.0 {
		return c, glueCrawlFail("Crawler configuration not valid: Version must be 1.0")
	}
	if p := c.Grouping.TableGroupingPolicy; p != "" && p != "CombineCompatibleSchemas" {
		return c, glueCrawlFail("Crawler configuration not valid: TableGroupingPolicy %s is not CombineCompatibleSchemas", p)
	}
	if c.Grouping.TableLevelConfiguration < 0 {
		return c, glueCrawlFail("Crawler configuration not valid: TableLevelConfiguration must be a positive integer")
	}
	if t := c.CrawlerOutput.Tables.TableThreshold; t != nil && *t <= 0 {
		return c, glueCrawlFail("Crawler configuration not valid: TableThreshold must be greater than 0")
	}
	for _, b := range []string{c.CrawlerOutput.Tables.AddOrUpdateBehavior, c.CrawlerOutput.Partitions.AddOrUpdateBehavior} {
		if b != "" && b != "MergeNewColumns" && b != "InheritFromTable" {
			return c, glueCrawlFail("Crawler configuration not valid: AddOrUpdateBehavior %s is neither MergeNewColumns nor InheritFromTable", b)
		}
	}
	return c, nil
}

// glueCrawl is a crawl in progress: the crawler as it started, the role it
// acts as, and what it has done.
type glueCrawl struct {
	crawler GlueCrawler
	id      string
	cancel  chan struct{}
	actor   awsActor
	rec     GlueCrawlRecord
	config  glueCrawlerConfiguration
	logs    bool
}

func (c *glueCrawl) cancelled() bool {
	select {
	case <-c.cancel:
		return true
	default:
		return false
	}
}

// glueRunCrawl runs a crawl as the crawler's role and records how it ended.
// It reads Amazon S3 and writes the Data Catalog and the crawler's log stream
// through their APIs, so the role's policies decide what it may do.
func glueRunCrawl(crawler GlueCrawler, crawlID string, cancel chan struct{}) {
	c := &glueCrawl{
		crawler: crawler,
		id:      crawlID,
		cancel:  cancel,
		actor:   awsActor{Service: "glue.amazonaws.com", Source: glueGlueArn("crawler/" + crawler.Name), Role: crawler.Role},
		rec:     glueCrawlRecord(crawler.Name, crawlID),
	}
	c.rec.Folders = nil
	c.rec.TablesCreated, c.rec.TablesUpdated, c.rec.TablesDeleted, c.rec.PartitionsAdded = 0, 0, 0, 0
	c.log("BENCHMARK", "Running Start Crawl for Crawler "+crawler.Name)
	err := c.run()
	state, message := "COMPLETED", ""
	switch {
	case errors.Is(err, errGlueCrawlCancelled):
		state = "STOPPED"
	case err != nil:
		state, message = "FAILED", err.Error()
		c.log("ERROR", message)
	}
	c.log("BENCHMARK", "Crawler has finished running and is in state READY")
	glueMu.Lock()
	defer glueMu.Unlock()
	delete(glueCrawlCancels, crawlID)
	glueFinishCrawlLocked(crawler.Name, crawlID, state, message, c.rec)
}

// glueFinishCrawlLocked records a crawl's end, returns the crawler to READY,
// and fires what waits on the crawl. The caller holds glueMu.
func glueFinishCrawlLocked(name, crawlID, state, message string, rec GlueCrawlRecord) {
	now := glueCrawlNow()
	rec.CrawlerName, rec.CrawlId = name, crawlID
	rec.State, rec.ErrorMessage, rec.EndTime = state, message, now
	glueCrawls.Put(glueCrawlKey(name, crawlID), rec)
	crawler, ok := glueCrawlers.Get(name)
	if !ok || crawler.CurrentCrawl != crawlID {
		return
	}
	crawler.State = "READY"
	crawler.CurrentCrawl, crawler.CurrentCrawlStart = "", 0
	crawler.LastCrawl = &GlueLastCrawlInfo{
		Status:        map[string]string{"COMPLETED": "SUCCEEDED", "FAILED": "FAILED", "STOPPED": "CANCELLED"}[state],
		ErrorMessage:  message,
		LogGroup:      glueCrawlerLogGroup,
		LogStream:     name,
		MessagePrefix: crawlID,
		StartTime:     rec.StartTime,
	}
	glueCrawlers.Put(name, crawler)
	if !glueWorkflowCrawlEndedLocked(name, crawlID) && rec.Trigger != "" {
		glueFireConditionalTriggersLocked(glueCondition{CrawlerName: name, CrawlState: glueCrawlState(rec)})
	}
}

// glueCrawlState is a crawl's CrawlState, the state trigger conditions and
// workflow graphs name.
func glueCrawlState(rec GlueCrawlRecord) string {
	switch rec.State {
	case "COMPLETED":
		return "SUCCEEDED"
	case "FAILED":
		return "FAILED"
	case "STOPPED":
		return "CANCELLED"
	}
	if crawler, ok := glueCrawlers.Get(rec.CrawlerName); ok && crawler.CurrentCrawl == rec.CrawlId && crawler.State == "STOPPING" {
		return "CANCELLING"
	}
	return "RUNNING"
}

func (c *glueCrawl) run() error {
	if glueCrawlHook != nil {
		glueCrawlHook(c.crawler.Name)
	}
	if c.cancelled() {
		return errGlueCrawlCancelled
	}
	var targets glueCrawlTargets
	if err := glueRecode(c.crawler.Targets, &targets); err != nil {
		return glueCrawlFail("Crawler targets not valid: %v", err)
	}
	for kind, list := range map[string][]any{"JdbcTargets": targets.JdbcTargets, "MongoDBTargets": targets.MongoDBTargets,
		"DynamoDBTargets": targets.DynamoDBTargets, "CatalogTargets": targets.CatalogTargets, "DeltaTargets": targets.DeltaTargets,
		"IcebergTargets": targets.IcebergTargets, "HudiTargets": targets.HudiTargets} {
		if len(list) > 0 {
			return glueCrawlFail("The simulator crawls S3Targets only; this crawler has %s", kind)
		}
	}
	config, err := glueParseCrawlerConfiguration(c.crawler.Configuration)
	if err != nil {
		return err
	}
	c.config = config
	database := c.crawler.DatabaseName
	if database == "" {
		database = "default"
	}
	if _, err := c.glue("GetDatabase", map[string]any{"Name": database}); err != nil {
		return err
	}

	var seen map[string]bool
	if c.crawler.RecrawlPolicy != nil && c.crawler.RecrawlPolicy.RecrawlBehavior == "CRAWL_NEW_FOLDERS_ONLY" {
		seen = map[string]bool{}
		for _, rec := range glueCrawls.ListPrefix(c.crawler.Name + "/") {
			if rec.Item.State == "COMPLETED" {
				for _, f := range rec.Item.Folders {
					seen[f] = true
				}
			}
		}
	}

	var tables []glueCrawlTable
	var includes []string
	for _, target := range targets.S3Targets {
		bucket, prefix, ok := glueS3Path(target.Path)
		if !ok {
			return glueCrawlFail("Include path %s is not an Amazon S3 path", target.Path)
		}
		includes = append(includes, "s3://"+bucket+"/"+prefix)
		found, err := c.crawlS3(bucket, prefix, target.Exclusions, target.SampleSize, seen)
		if err != nil {
			return err
		}
		var prefixFolders []string
		if p := strings.Trim(prefix, "/"); p != "" {
			prefixFolders = strings.Split(p, "/")
		}
		tables = append(tables, glueGroupTables(bucket, prefixFolders, found, glueCrawlGrouping{
			CombineCompatibleSchemas: config.Grouping.TableGroupingPolicy == "CombineCompatibleSchemas",
			TableLevel:               config.Grouping.TableLevelConfiguration,
		})...)
	}
	glueNameTables(tables, c.crawler.TablePrefix)
	if t := config.CrawlerOutput.Tables.TableThreshold; t != nil && len(tables) > *t {
		return glueCrawlFail("The number of tables detected by crawler: %d is greater than the table threshold value provided: %d. Failing crawler without writing to Data Catalog.", len(tables), *t)
	}
	if c.cancelled() {
		return errGlueCrawlCancelled
	}
	for _, t := range tables {
		if err := c.writeTable(database, t); err != nil {
			return err
		}
		c.rec.Folders = append(c.rec.Folders, t.Location)
		for _, p := range t.Partitions {
			c.rec.Folders = append(c.rec.Folders, p.Location)
		}
	}
	for f := range seen {
		if !slices.Contains(c.rec.Folders, f) {
			c.rec.Folders = append(c.rec.Folders, f)
		}
	}
	c.log("BENCHMARK", "Finished writing to Catalog")
	return c.retireTables(database, includes, tables)
}

// glueS3Path splits an include path into its bucket and key prefix.
func glueS3Path(p string) (string, string, bool) {
	rest, ok := strings.CutPrefix(p, "s3://")
	if !ok || rest == "" {
		return "", "", false
	}
	bucket, prefix, _ := strings.Cut(rest, "/")
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	return bucket, prefix, bucket != ""
}

// crawlS3 lists the include path through ListObjectsV2 and classifies each
// object it keeps from the beginning GetObject returns, as the crawler's role.
func (c *glueCrawl) crawlS3(bucket, prefix string, exclusions []string, sampleSize *int, seen map[string]bool) ([]*glueCrawlFile, error) {
	keys, err := awsListObjectKeys(context.Background(), c.actor, bucket, prefix)
	if err != nil {
		return nil, glueCrawlFail("Unable to list s3://%s/%s: %v", bucket, prefix, err)
	}
	var excluded []*regexp.Regexp
	for _, pattern := range exclusions {
		re, err := glueExclusionPattern(pattern)
		if err != nil {
			return nil, glueCrawlFail("Exclusion pattern %s is not valid: %v", pattern, err)
		}
		excluded = append(excluded, re)
	}
	sampled := map[string]int{}
	var files []*glueCrawlFile
	for _, key := range keys {
		rel := strings.TrimPrefix(key, prefix)
		if rel == "" || strings.HasSuffix(key, "/") || slices.ContainsFunc(excluded, func(re *regexp.Regexp) bool { return re.MatchString(rel) }) {
			continue
		}
		dir := path.Dir(rel)
		if seen != nil && seen["s3://"+bucket+"/"+path.Dir(key)+"/"] {
			continue
		}
		if sampleSize != nil && *sampleSize > 0 && sampled[dir] >= *sampleSize {
			continue
		}
		sampled[dir]++
		if c.cancelled() {
			return nil, errGlueCrawlCancelled
		}
		sample := &glueSampleWriter{limit: glueCrawlSampleBytes}
		if _, err := awsGetObjectTo(context.Background(), c.actor, bucket, key, sample); err != nil {
			return nil, glueCrawlFail("Unable to read s3://%s/%s: %v", bucket, key, err)
		}
		class := glueClassify(sample.buf, sample.size > int64(len(sample.buf)))
		class.Size = sample.size
		f := &glueCrawlFile{Bucket: bucket, Key: key, Name: path.Base(rel), Class: class}
		if dir != "." {
			f.Folders = strings.Split(dir, "/")
		}
		files = append(files, f)
	}
	return files, nil
}

// glueSampleWriter keeps the beginning of an object and counts the rest.
type glueSampleWriter struct {
	buf   []byte
	limit int
	size  int64
}

func (s *glueSampleWriter) Write(p []byte) (int, error) {
	if room := s.limit - len(s.buf); room > 0 {
		s.buf = append(s.buf, p[:min(room, len(p))]...)
	}
	s.size += int64(len(p))
	return len(p), nil
}

// glueExclusionPattern compiles an exclude pattern: * matches within a
// folder, ** across folders, ? one character, [...] a class and {a,b} either
// alternative.
func glueExclusionPattern(pattern string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	depth := 0
	for i := 0; i < len(pattern); i++ {
		switch ch := pattern[i]; ch {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				b.WriteString(".*")
				i++
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '[':
			end := strings.IndexByte(pattern[i:], ']')
			if end < 0 {
				return nil, errors.New("unclosed [")
			}
			class := pattern[i+1 : i+end]
			if strings.HasPrefix(class, "!") {
				class = "^" + class[1:]
			}
			b.WriteString("[" + class + "]")
			i += end
		case '{':
			b.WriteString("(?:")
			depth++
		case '}':
			if depth == 0 {
				return nil, errors.New("unopened }")
			}
			b.WriteString(")")
			depth--
		case ',':
			if depth > 0 {
				b.WriteString("|")
			} else {
				b.WriteString(",")
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(ch)))
		}
	}
	if depth != 0 {
		return nil, errors.New("unclosed {")
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// glueTableInput is the TableInput a crawl writes for a table it detected.
func (c *glueCrawl) tableInput(t glueCrawlTable) (map[string]any, map[string]any) {
	params := glueCrawlParameters(c.crawler.Name, t.Class, t.Objects)
	sd := glueCrawlStorageDescriptor(t.Location, t.Class, params)
	input := map[string]any{
		"Name":              t.Name,
		"TableType":         "EXTERNAL_TABLE",
		"Parameters":        params,
		"StorageDescriptor": sd,
		"PartitionKeys":     []map[string]any{},
	}
	keys := []map[string]any{}
	for _, k := range t.PartitionKeys {
		keys = append(keys, map[string]any{"Name": k, "Type": "string"})
	}
	input["PartitionKeys"] = keys
	return input, sd
}

func glueCrawlParameters(crawler string, class glueClassification, objects int) map[string]string {
	params := map[string]string{
		"classification":                   class.Classification,
		"compressionType":                  class.Compression,
		"typeOfData":                       "file",
		"UPDATED_BY_CRAWLER":               crawler,
		"CrawlerSchemaSerializerVersion":   "1.0",
		"CrawlerSchemaDeserializerVersion": "1.0",
		"objectCount":                      strconv.Itoa(objects),
		"recordCount":                      strconv.Itoa(class.Records),
		"sizeKey":                          strconv.FormatInt(class.Size, 10),
	}
	if class.Records > 0 {
		params["averageRecordSize"] = strconv.FormatInt(class.Size/int64(class.Records), 10)
	}
	if class.Classification == "csv" {
		params["delimiter"] = class.Delimiter
		params["areColumnsQuoted"] = "false"
		params["columnsOrdered"] = "true"
		if class.Header {
			params["skip.header.line.count"] = "1"
		}
	}
	return params
}

func glueCrawlStorageDescriptor(location string, class glueClassification, params map[string]string) map[string]any {
	columns := []map[string]any{}
	names := make([]string, 0, len(class.Columns))
	for _, col := range class.Columns {
		columns = append(columns, map[string]any{"Name": col.Name, "Type": col.Type})
		names = append(names, col.Name)
	}
	sd := map[string]any{
		"Columns":                columns,
		"Location":               location,
		"Compressed":             class.Compression != "none",
		"NumberOfBuckets":        -1,
		"BucketColumns":          []string{},
		"SortColumns":            []any{},
		"Parameters":             params,
		"StoredAsSubDirectories": false,
	}
	switch class.Classification {
	case "json":
		sd["InputFormat"] = "org.apache.hadoop.mapred.TextInputFormat"
		sd["OutputFormat"] = "org.apache.hadoop.hive.ql.io.HiveIgnoreKeyTextOutputFormat"
		sd["SerdeInfo"] = map[string]any{"SerializationLibrary": "org.openx.data.jsonserde.JsonSerDe",
			"Parameters": map[string]string{"paths": strings.Join(names, ",")}}
	case "csv":
		sd["InputFormat"] = "org.apache.hadoop.mapred.TextInputFormat"
		sd["OutputFormat"] = "org.apache.hadoop.hive.ql.io.HiveIgnoreKeyTextOutputFormat"
		sd["SerdeInfo"] = map[string]any{"SerializationLibrary": "org.apache.hadoop.hive.serde2.lazy.LazySimpleSerDe",
			"Parameters": map[string]string{"field.delim": class.Delimiter}}
	default:
		sd["SerdeInfo"] = map[string]any{}
	}
	return sd
}

// writeTable creates the table, or updates the one the Data Catalog holds as
// the crawler's SchemaChangePolicy and Configuration allow, then adds the
// partitions the catalog lacks.
func (c *glueCrawl) writeTable(database string, t glueCrawlTable) error {
	input, sd := c.tableInput(t)
	existing, err := c.glue("GetTable", map[string]any{"DatabaseName": database, "Name": t.Name})
	var refused *glueCrawlCallError
	switch {
	case errors.As(err, &refused) && refused.code == "EntityNotFoundException":
		if _, err := c.glue("CreateTable", map[string]any{"DatabaseName": database, "TableInput": input}); err != nil {
			return err
		}
		c.rec.TablesCreated++
		c.log("INFO", "Created table "+t.Name+" in database "+database)
	case err != nil:
		return err
	default:
		if c.updateBehavior() == "LOG" {
			c.log("INFO", "Table "+t.Name+" in database "+database+" has changes the crawler logs and does not apply")
			break
		}
		var table struct {
			Table GlueTable `json:"Table"`
		}
		if err := json.Unmarshal(existing, &table); err != nil {
			return err
		}
		if c.config.CrawlerOutput.Tables.AddOrUpdateBehavior == "MergeNewColumns" {
			sd["Columns"] = glueMergeNewColumns(table.Table.StorageDescriptor, t.Class.Columns)
		}
		if glueSameTable(table.Table, input) {
			break
		}
		if _, err := c.glue("UpdateTable", map[string]any{"DatabaseName": database, "TableInput": input}); err != nil {
			return err
		}
		c.rec.TablesUpdated++
		c.log("INFO", "Updated table "+t.Name+" in database "+database)
	}
	return c.writePartitions(database, t, input)
}

func (c *glueCrawl) updateBehavior() string {
	if p := c.crawler.SchemaChangePolicy; p != nil && p.UpdateBehavior != "" {
		return p.UpdateBehavior
	}
	return "UPDATE_IN_DATABASE"
}

func (c *glueCrawl) deleteBehavior() string {
	if p := c.crawler.SchemaChangePolicy; p != nil && p.DeleteBehavior != "" {
		return p.DeleteBehavior
	}
	return "DEPRECATE_IN_DATABASE"
}

// glueMergeNewColumns keeps the table's columns and adds the crawl's new
// ones, as AddOrUpdateBehavior MergeNewColumns asks.
func glueMergeNewColumns(sd map[string]any, found []glueCrawlColumn) []map[string]any {
	var existing []struct {
		Name string `json:"Name"`
		Type string `json:"Type"`
	}
	_ = glueRecode(sd["Columns"], &existing)
	out := []map[string]any{}
	have := map[string]bool{}
	for _, col := range existing {
		out = append(out, map[string]any{"Name": col.Name, "Type": col.Type})
		have[col.Name] = true
	}
	for _, col := range found {
		if !have[col.Name] {
			out = append(out, map[string]any{"Name": col.Name, "Type": col.Type})
		}
	}
	return out
}

// glueSameTable reports whether the table already holds the columns,
// location, partition keys and classification the crawl found.
func glueSameTable(t GlueTable, input map[string]any) bool {
	var want struct {
		StorageDescriptor struct {
			Columns  any    `json:"Columns"`
			Location string `json:"Location"`
		} `json:"StorageDescriptor"`
		PartitionKeys any               `json:"PartitionKeys"`
		Parameters    map[string]string `json:"Parameters"`
	}
	if glueRecode(input, &want) != nil {
		return false
	}
	var have struct {
		Columns  any    `json:"Columns"`
		Location string `json:"Location"`
	}
	if glueRecode(t.StorageDescriptor, &have) != nil {
		return false
	}
	a, _ := json.Marshal([]any{have.Columns, have.Location, t.PartitionKeys, t.Parameters["classification"]})
	b, _ := json.Marshal([]any{want.StorageDescriptor.Columns, want.StorageDescriptor.Location, want.PartitionKeys, want.Parameters["classification"]})
	return string(a) == string(b)
}

// writePartitions adds each partition the table lacks through
// BatchCreatePartition. Under AddOrUpdateBehavior InheritFromTable a
// partition takes the table's schema.
func (c *glueCrawl) writePartitions(database string, t glueCrawlTable, table map[string]any) error {
	var missing []map[string]any
	for _, p := range t.Partitions {
		_, err := c.glue("GetPartition", map[string]any{"DatabaseName": database, "TableName": t.Name, "PartitionValues": p.Values})
		var refused *glueCrawlCallError
		if err == nil {
			continue
		}
		if !errors.As(err, &refused) || refused.code != "EntityNotFoundException" {
			return err
		}
		class := p.Class
		if c.config.CrawlerOutput.Partitions.AddOrUpdateBehavior == "InheritFromTable" {
			class.Columns = t.Class.Columns
		}
		params := glueCrawlParameters(c.crawler.Name, class, 0)
		delete(params, "objectCount")
		missing = append(missing, map[string]any{
			"Values":            p.Values,
			"Parameters":        params,
			"StorageDescriptor": glueCrawlStorageDescriptor(p.Location, class, params),
		})
	}
	for start := 0; start < len(missing); start += 100 {
		batch := missing[start:min(start+100, len(missing))]
		out, err := c.glue("BatchCreatePartition", map[string]any{"DatabaseName": database, "TableName": t.Name, "PartitionInputList": batch})
		if err != nil {
			return err
		}
		var result struct {
			Errors []struct {
				ErrorDetail struct {
					ErrorCode    string `json:"ErrorCode"`
					ErrorMessage string `json:"ErrorMessage"`
				} `json:"ErrorDetail"`
			} `json:"Errors"`
		}
		if err := json.Unmarshal(out, &result); err != nil {
			return err
		}
		if len(result.Errors) > 0 {
			return fmt.Errorf("%s: %s", result.Errors[0].ErrorDetail.ErrorCode, result.Errors[0].ErrorDetail.ErrorMessage)
		}
		c.rec.PartitionsAdded += len(batch)
	}
	return nil
}

// retireTables applies the DeleteBehavior to the tables this crawler wrote
// under its include paths that the crawl no longer found.
func (c *glueCrawl) retireTables(database string, includes []string, found []glueCrawlTable) error {
	behavior := c.deleteBehavior()
	if behavior == "LOG" || (c.crawler.RecrawlPolicy != nil && c.crawler.RecrawlPolicy.RecrawlBehavior == "CRAWL_NEW_FOLDERS_ONLY") {
		return nil
	}
	token := ""
	var stale []GlueTable
	for {
		input := map[string]any{"DatabaseName": database}
		if token != "" {
			input["NextToken"] = token
		}
		out, err := c.glue("GetTables", input)
		if err != nil {
			return err
		}
		var page struct {
			TableList []GlueTable `json:"TableList"`
			NextToken string      `json:"NextToken"`
		}
		if err := json.Unmarshal(out, &page); err != nil {
			return err
		}
		for _, t := range page.TableList {
			location, _ := t.StorageDescriptor["Location"].(string)
			if t.Parameters["UPDATED_BY_CRAWLER"] != c.crawler.Name || t.Parameters["DEPRECATED_BY_CRAWLER"] != "" ||
				!slices.ContainsFunc(includes, func(p string) bool { return strings.HasPrefix(location, p) }) ||
				slices.ContainsFunc(found, func(f glueCrawlTable) bool { return f.Name == t.Name }) {
				continue
			}
			stale = append(stale, t)
		}
		if page.NextToken == "" {
			break
		}
		token = page.NextToken
	}
	for _, t := range stale {
		if behavior == "DELETE_FROM_DATABASE" {
			if _, err := c.glue("DeleteTable", map[string]any{"DatabaseName": database, "Name": t.Name}); err != nil {
				return err
			}
			c.rec.TablesDeleted++
			c.log("INFO", "Deleted table "+t.Name+" in database "+database)
			continue
		}
		params := map[string]string{}
		for k, v := range t.Parameters {
			params[k] = v
		}
		params["DEPRECATED_BY_CRAWLER"] = strconv.Itoa(len(glueCrawls.ListPrefix(c.crawler.Name + "/")))
		input := map[string]any{"Name": t.Name, "StorageDescriptor": t.StorageDescriptor, "PartitionKeys": t.PartitionKeys,
			"Parameters": params, "TableType": t.TableType}
		if _, err := c.glue("UpdateTable", map[string]any{"DatabaseName": database, "TableInput": input}); err != nil {
			return err
		}
		c.rec.TablesUpdated++
		c.log("INFO", "Deprecated table "+t.Name+" in database "+database)
	}
	return nil
}

type glueCrawlCallError struct{ code, message string }

func (e *glueCrawlCallError) Error() string { return e.code + ": " + e.message }

// glue calls an AWS Glue operation as the crawler's role.
func (c *glueCrawl) glue(op string, input any) ([]byte, error) {
	status, header, body, err := awsCallJSON(context.Background(), c.actor, "glue", "AWSGlue."+op, "application/x-amz-json-1.1", input)
	if err != nil {
		return nil, err
	}
	if status >= http.StatusBadRequest {
		code, message := awsJSONError(header, body)
		return nil, &glueCrawlCallError{code: code, message: message}
	}
	return body, nil
}

// log writes one line to the crawler's log stream in /aws-glue/crawlers as
// the crawler's role, creating the group and the stream on the crawl's first
// line. A line the role may not write is dropped: the crawl does not depend
// on its log.
func (c *glueCrawl) log(level, message string) {
	ctx := context.Background()
	if !c.logs {
		for _, op := range []struct {
			target string
			input  map[string]any
		}{
			{"Logs_20140328.CreateLogGroup", map[string]any{"logGroupName": glueCrawlerLogGroup}},
			{"Logs_20140328.CreateLogStream", map[string]any{"logGroupName": glueCrawlerLogGroup, "logStreamName": c.crawler.Name}},
		} {
			status, header, body, err := awsCallJSON(ctx, c.actor, "logs", op.target, "application/x-amz-json-1.1", op.input)
			if err != nil {
				log.Printf("glue: crawler %s writes no log: %v", c.crawler.Name, err)
				return
			}
			if code, msg := awsJSONError(header, body); status >= http.StatusBadRequest && code != "ResourceAlreadyExistsException" {
				log.Printf("glue: crawler %s writes no log: %s: %s", c.crawler.Name, code, msg)
				return
			}
		}
		c.logs = true
	}
	line := "[" + c.id + "] " + level + " : " + message
	status, header, body, err := awsCallJSON(ctx, c.actor, "logs", "Logs_20140328.PutLogEvents", "application/x-amz-json-1.1",
		map[string]any{"logGroupName": glueCrawlerLogGroup, "logStreamName": c.crawler.Name,
			"logEvents": []map[string]any{{"timestamp": time.Now().UnixMilli(), "message": line}}})
	if err == nil && status >= http.StatusBadRequest {
		code, msg := awsJSONError(header, body)
		err = fmt.Errorf("%s: %s", code, msg)
	}
	if err != nil {
		log.Printf("glue: crawler %s drops a log line: %v", c.crawler.Name, err)
	}
}

// glueCrawlSummary is the Summary ListCrawls reports: the tables and
// partitions the crawl added, updated and deleted.
func glueCrawlSummary(rec GlueCrawlRecord) string {
	summary := map[string]map[string]map[string]int{}
	add := func(kind, action string, n int) {
		if n == 0 {
			return
		}
		if summary[kind] == nil {
			summary[kind] = map[string]map[string]int{}
		}
		summary[kind][action] = map[string]int{"Count": n}
	}
	add("TABLE", "ADD", rec.TablesCreated)
	add("TABLE", "UPDATE", rec.TablesUpdated)
	add("TABLE", "DELETE", rec.TablesDeleted)
	add("PARTITION", "ADD", rec.PartitionsAdded)
	b, _ := json.Marshal(summary)
	return string(b)
}

func glueCrawlHistory(rec GlueCrawlRecord) map[string]any {
	out := map[string]any{
		"CrawlId":       rec.CrawlId,
		"State":         rec.State,
		"StartTime":     rec.StartTime,
		"LogGroup":      glueCrawlerLogGroup,
		"LogStream":     rec.CrawlerName,
		"MessagePrefix": rec.CrawlId,
		"DPUHour":       0,
	}
	if rec.EndTime > 0 {
		out["EndTime"] = rec.EndTime
		out["Summary"] = glueCrawlSummary(rec)
	}
	if rec.ErrorMessage != "" {
		out["ErrorMessage"] = rec.ErrorMessage
	}
	return out
}

// glueCrawlFailure is a crawl's ErrorMessage, in AWS Glue's wording.
type glueCrawlFailure string

func (f glueCrawlFailure) Error() string { return string(f) }

func glueCrawlFail(format string, args ...any) error {
	return glueCrawlFailure(fmt.Sprintf(format, args...))
}

// glueCrawlNow is the time a crawl starts or ends, to the millisecond, so
// LastRuntimeSeconds and CrawlElapsedTime measure a crawl shorter than a
// second.
func glueCrawlNow() float64 { return float64(time.Now().UnixMilli()) / 1000 }

// glueCrawlsOf answers a crawler's crawls, the latest first.
func glueCrawlsOf(crawler string) []GlueCrawlRecord {
	var out []GlueCrawlRecord
	for _, kv := range glueCrawls.ListPrefix(crawler + "/") {
		out = append(out, kv.Item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq > out[j].Seq })
	return out
}

// glueCrawlerWithElapsed fills CrawlElapsedTime, the milliseconds since the
// crawl in progress began.
func glueCrawlerWithElapsed(c GlueCrawler) GlueCrawler {
	c.CrawlElapsedTime = 0
	if c.CurrentCrawl != "" && c.CurrentCrawlStart > 0 {
		c.CrawlElapsedTime = int64((glueCrawlNow() - c.CurrentCrawlStart) * 1000)
	}
	return c
}
