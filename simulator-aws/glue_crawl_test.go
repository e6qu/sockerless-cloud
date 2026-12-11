package main

import (
	"bytes"
	"compress/gzip"
	"slices"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/sim/bg"
)

func TestGlueClassifyCSV(t *testing.T) {
	c := glueClassify([]byte("id,name,score\n1,ann,2.5\n2,bob,3\n"), false)
	if c.Classification != "csv" || !c.Header || c.Delimiter != "," || c.Records != 2 {
		t.Fatalf("header CSV = %+v", c)
	}
	want := []glueCrawlColumn{{"id", "bigint"}, {"name", "string"}, {"score", "double"}}
	if !slices.Equal(c.Columns, want) {
		t.Fatalf("columns = %v, want %v", c.Columns, want)
	}

	c = glueClassify([]byte("a|b\nc|d\ne|f\n"), false)
	if c.Classification != "csv" || c.Header || c.Delimiter != "|" {
		t.Fatalf("all-string pipe CSV = %+v, want no header: the first row is not different enough", c)
	}
	if c.Columns[0].Name != "col1" || c.Columns[1].Name != "col2" {
		t.Fatalf("headerless columns = %v, want col1 and col2", c.Columns)
	}

	if c := glueClassify([]byte("only,one\n"), false); c.Classification != "UNKNOWN" {
		t.Fatalf("one row = %+v, want UNKNOWN: CSV needs two rows of data", c)
	}
}

func TestGlueClassifyJSON(t *testing.T) {
	c := glueClassify([]byte(`{"id":1,"tags":["a"],"user":{"Name":"x"}}`+"\n"+`{"id":5000000000,"price":1.5}`), false)
	if c.Classification != "json" || c.Records != 2 {
		t.Fatalf("JSON lines = %+v", c)
	}
	want := []glueCrawlColumn{{"id", "bigint"}, {"tags", "array<string>"}, {"user", "struct<name:string>"}, {"price", "double"}}
	if !slices.Equal(c.Columns, want) {
		t.Fatalf("columns = %v, want %v", c.Columns, want)
	}

	c = glueClassify([]byte(`[{"a":1},{"a":2,"b":true}]`), false)
	if !c.Array || len(c.Columns) != 1 || c.Columns[0] != (glueCrawlColumn{"array", "array<struct<a:int,b:boolean>>"}) {
		t.Fatalf("top-level array = %+v", c)
	}

	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write([]byte(`{"a":1}`))
	_ = zw.Close()
	if c := glueClassify(gz.Bytes(), false); c.Classification != "json" || c.Compression != "gzip" {
		t.Fatalf("gzip JSON = %+v", c)
	}
}

func glueTestFile(key string, columns ...string) *glueCrawlFile {
	class := glueClassification{Classification: "json", Compression: "none", Records: 1, Size: 10}
	for _, c := range columns {
		class.Columns = append(class.Columns, glueCrawlColumn{Name: c, Type: "int"})
	}
	parts := bytes.Split([]byte(key), []byte("/"))
	f := &glueCrawlFile{Bucket: "b", Key: key, Name: string(parts[len(parts)-1]), Class: class}
	for _, p := range parts[:len(parts)-1] {
		f.Folders = append(f.Folders, string(p))
	}
	return f
}

// TestGlueGroupTablesPartitions follows the vendored glue-add-crawler page's
// sales example: files of one schema under year/month/day folders make one
// table with three partition keys and four partitions.
func TestGlueGroupTablesPartitions(t *testing.T) {
	var files []*glueCrawlFile
	for _, p := range []string{"year=2019/month=Jan/day=1", "year=2019/month=Jan/day=2", "year=2019/month=Feb/day=1", "year=2019/month=Feb/day=2"} {
		files = append(files, glueTestFile(p+"/a.json", "id", "v"), glueTestFile(p+"/b.json", "id", "v"))
	}
	tables := glueGroupTables("b", []string{"sales"}, files, glueCrawlGrouping{})
	if len(tables) != 1 {
		t.Fatalf("tables = %d, want 1", len(tables))
	}
	tb := tables[0]
	if tb.Name != "sales" || tb.Location != "s3://b/sales/" || !slices.Equal(tb.PartitionKeys, []string{"year", "month", "day"}) || len(tb.Partitions) != 4 {
		t.Fatalf("table = %+v", tb)
	}
	if p := tb.Partitions[0]; !slices.Equal(p.Values, []string{"2019", "Jan", "1"}) || p.Location != "s3://b/sales/year=2019/month=Jan/day=1/" {
		t.Fatalf("partition = %+v", p)
	}
}

// TestGlueGroupTablesGroupingPolicy follows the vendored
// glue-crawler-grouping-policy page: two files with unlike schemas make the
// tables year_2017 and year_2018, or with CombineCompatibleSchemas one table
// with every column and the partition key year.
func TestGlueGroupTablesGroupingPolicy(t *testing.T) {
	files := []*glueCrawlFile{glueTestFile("year=2017/data1.json", "a", "b"), glueTestFile("year=2018/data2.json", "c", "d")}
	tables := glueGroupTables("b", []string{"table1"}, files, glueCrawlGrouping{})
	if len(tables) != 2 || tables[0].Name != "year_2017" || tables[1].Name != "year_2018" {
		t.Fatalf("default grouping = %+v", tables)
	}
	tables = glueGroupTables("b", []string{"table1"}, files, glueCrawlGrouping{CombineCompatibleSchemas: true})
	if len(tables) != 1 || tables[0].Name != "table1" || !slices.Equal(tables[0].PartitionKeys, []string{"year"}) || len(tables[0].Class.Columns) != 4 {
		t.Fatalf("combined grouping = %+v", tables)
	}
}

// TestGlueGroupTablesTableLevel follows the vendored glue-crawler-table-level
// page: for mydataset/year/month/day/hour with level 3 the table sits at
// mydataset/year/month, the bucket being level 1.
func TestGlueGroupTablesTableLevel(t *testing.T) {
	files := []*glueCrawlFile{glueTestFile("year/month/day/hour/a.json", "a"), glueTestFile("year/month/day/hour2/b.json", "zz")}
	tables := glueGroupTables("mydataset", nil, files, glueCrawlGrouping{TableLevel: 3})
	if len(tables) != 1 || tables[0].Location != "s3://mydataset/year/month/" || len(tables[0].PartitionKeys) != 2 {
		t.Fatalf("table level 3 = %+v", tables)
	}
}

func TestGlueNameTables(t *testing.T) {
	tables := []glueCrawlTable{{Name: "data_csv", Location: "s3://b/x/data.csv"}, {Name: "data_csv", Location: "s3://b/y/data.csv"}}
	glueNameTables(tables, "raw_")
	if tables[0].Name != "raw_data_csv" || tables[1].Name == tables[0].Name || len(tables[1].Name) != len("raw_data_csv")+9 {
		t.Fatalf("names = %q, %q", tables[0].Name, tables[1].Name)
	}
	if got := glueCrawlTableName("My-Folder.v2"); got != "my_folder_v2" {
		t.Fatalf("name = %q", got)
	}
}

func TestGlueExclusionPattern(t *testing.T) {
	for pattern, cases := range map[string]map[string]bool{
		"*.csv":           {"a.csv": true, "x/a.csv": false},
		"**.csv":          {"x/a.csv": true, "a.json": false},
		"logs/**":         {"logs/2020/a.json": true, "data/a.json": false},
		"{a,b}/?.json":    {"a/1.json": true, "b/2.json": true, "c/1.json": false},
		"[!_]*/data.json": {"x/data.json": true, "_tmp/data.json": false},
	} {
		re, err := glueExclusionPattern(pattern)
		if err != nil {
			t.Fatalf("%s: %v", pattern, err)
		}
		for path, want := range cases {
			if re.MatchString(path) != want {
				t.Fatalf("%s matching %s = %v, want %v", pattern, path, !want, want)
			}
		}
	}
}

// TestGlueStopCrawl holds a crawl as it begins, sees a second start refused,
// stops it, and sees the crawl end cancelled: the crawler returns to READY, LastCrawl and the crawl's
// history record read CANCELLED and STOPPED, and a trigger watching for the
// crawler's CANCELLED state starts the next crawler.
func TestGlueStopCrawl(t *testing.T) {
	buildConformanceSimulator(t)
	began := make(chan string, 2)
	gates := map[string]chan struct{}{"held": make(chan struct{}), "next": make(chan struct{})}
	glueCrawlHook = func(crawler string) {
		began <- crawler
		<-gates[crawler]
	}
	t.Cleanup(func() { glueCrawlHook = nil })

	glueMu.Lock()
	for name := range gates {
		glueCrawlers.Put(name, glueNewCrawler(name))
	}
	glueTriggers.Put("on-cancel", GlueTrigger{
		Name: "on-cancel", Type: "CONDITIONAL", State: "ACTIVATED",
		Predicate: map[string]any{"Conditions": []any{map[string]any{"LogicalOperator": "EQUALS", "CrawlerName": "held", "CrawlState": "CANCELLED"}}},
		Actions:   []map[string]any{{"CrawlerName": "next"}},
	})
	key, started := glueStartTriggerAction("start-held", glueTriggerAction{CrawlerName: "held"}, nil)
	glueMu.Unlock()
	if !started {
		t.Fatal("the on-demand action did not start held")
	}
	id := strings.TrimPrefix(key, "held/")
	if got := <-began; got != "held" {
		t.Fatalf("hook saw crawler %s, want held", got)
	}

	glueMu.Lock()
	if running, _ := glueCrawlers.Get("held"); running.State != "RUNNING" {
		t.Fatalf("held while crawling = %s, want RUNNING", running.State)
	}
	if _, code, _ := glueStartCrawlLocked("held"); code != "CrawlerRunningException" {
		t.Fatalf("second start: %q, want CrawlerRunningException", code)
	}
	if code, _ := glueStopCrawlLocked("held"); code != "" {
		t.Fatalf("stop: %s", code)
	}
	if code, _ := glueStopCrawlLocked("held"); code != "CrawlerStoppingException" {
		t.Fatalf("second stop: %q, want CrawlerStoppingException", code)
	}
	if state := glueCrawlState(glueCrawlRecord("held", id)); state != "CANCELLING" {
		t.Fatalf("crawl state while stopping = %s, want CANCELLING", state)
	}
	glueMu.Unlock()
	close(gates["held"])

	if got := <-began; got != "next" {
		t.Fatalf("hook saw crawler %s, want next", got)
	}
	glueMu.Lock()
	crawler, _ := glueCrawlers.Get("held")
	if crawler.State != "READY" || crawler.LastCrawl == nil || crawler.LastCrawl.Status != "CANCELLED" || crawler.LastCrawl.MessagePrefix != id {
		t.Fatalf("held = %+v, LastCrawl = %+v", crawler, crawler.LastCrawl)
	}
	if rec := glueCrawlRecord("held", id); rec.State != "STOPPED" || rec.EndTime == 0 {
		t.Fatalf("crawl record = %+v", rec)
	}
	if code, _ := glueStopCrawlLocked("next"); code != "" {
		t.Fatalf("stop next: %s", code)
	}
	glueMu.Unlock()
	close(gates["next"])
	bg.Await()
	if next, _ := glueCrawlers.Get("next"); next.State != "READY" || next.LastCrawl.Status != "CANCELLED" {
		t.Fatalf("next = %+v", next)
	}
}
