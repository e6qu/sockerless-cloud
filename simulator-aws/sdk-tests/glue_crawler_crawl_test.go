package aws_sdk_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// awaitGlueCrawl polls GetCrawler, the only view AWS Glue gives of a crawl in
// progress, until the crawler is READY again after a crawl.
func awaitGlueCrawl(t *testing.T, c *glue.Client, name string) gluetypes.Crawler {
	t.Helper()
	var crawler gluetypes.Crawler
	require.Eventually(t, func() bool {
		out, err := c.GetCrawler(ctx, &glue.GetCrawlerInput{Name: aws.String(name)})
		require.NoError(t, err)
		crawler = *out.Crawler
		return crawler.State == gluetypes.CrawlerStateReady && crawler.LastCrawl != nil
	}, 2*time.Minute, waiterMinDelay, "crawler %s never finished a crawl", name)
	return crawler
}

func glueCrawlData(t *testing.T, objects map[string]string) string {
	t.Helper()
	bucket := uniquename.New("glue-crawl")
	s3c := s3Client()
	_, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	for key, body := range objects {
		_, err := s3c.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), Body: strings.NewReader(body)})
		require.NoError(t, err)
	}
	return bucket
}

func glueCrawlDatabase(t *testing.T, c *glue.Client) string {
	t.Helper()
	name := strings.ReplaceAll(uniquename.New("glue_crawl_db"), "-", "_")
	_, err := c.CreateDatabase(ctx, &glue.CreateDatabaseInput{DatabaseInput: &gluetypes.DatabaseInput{Name: aws.String(name)}})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteDatabase(ctx, &glue.DeleteDatabaseInput{Name: aws.String(name)}) })
	return name
}

func glueCrawlerRole(t *testing.T, actions ...string) string {
	t.Helper()
	return createServiceRole(t, uniquename.New("glue-crawler"), "glue.amazonaws.com", actions...)
}

var glueCrawlerActions = []string{"s3:GetObject", "s3:ListBucket", "glue:*", "logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents"}

func createGlueCrawler(t *testing.T, c *glue.Client, in *glue.CreateCrawlerInput) string {
	t.Helper()
	_, err := c.CreateCrawler(ctx, in)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteCrawler(ctx, &glue.DeleteCrawlerInput{Name: in.Name}) })
	return aws.ToString(in.Name)
}

func glueTableColumns(table *gluetypes.Table) map[string]string {
	out := map[string]string{}
	for _, col := range table.StorageDescriptor.Columns {
		out[aws.ToString(col.Name)] = aws.ToString(col.Type)
	}
	return out
}

// TestGlue_CrawlerCrawlsS3_SDK crawls partitioned JSON and a headed CSV file
// as the crawler's role, reads back the tables, partitions, crawl history,
// metrics and log stream, and recrawls after the CSV file goes, so the
// DELETE_FROM_DATABASE policy drops its table. A crawl an ON_DEMAND trigger
// starts then starts, on success, the crawler a CONDITIONAL trigger watches;
// a crawl StartCrawler began does not.
func TestGlue_CrawlerCrawlsS3_SDK(t *testing.T) {
	t.Parallel()
	c := glueClient()
	bucket := glueCrawlData(t, map[string]string{
		"sales/year=2019/month=01/part-0.json": `{"id":1,"item":"pen","price":1.5}` + "\n" + `{"id":2,"item":"ink","price":3.25}` + "\n",
		"sales/year=2019/month=02/part-0.json": `{"id":3,"item":"pad","price":2.0}` + "\n",
		"sales/year=2020/month=01/part-0.json": `{"id":4,"item":"pen","price":1.75}` + "\n",
		"inventory/stock.csv":                  "sku,qty,price\nA1,3,2.5\nB2,4,1.25\n",
	})
	database := glueCrawlDatabase(t, c)
	role := glueCrawlerRole(t, glueCrawlerActions...)

	crawler := createGlueCrawler(t, c, &glue.CreateCrawlerInput{
		Name: aws.String(uniquename.New("glue-crawl")), Role: aws.String(role), DatabaseName: aws.String(database),
		TablePrefix: aws.String("crawled_"),
		Targets: &gluetypes.CrawlerTargets{S3Targets: []gluetypes.S3Target{
			{Path: aws.String("s3://" + bucket + "/sales/")},
			{Path: aws.String("s3://" + bucket + "/inventory/")},
		}},
		SchemaChangePolicy: &gluetypes.SchemaChangePolicy{
			UpdateBehavior: gluetypes.UpdateBehaviorUpdateInDatabase, DeleteBehavior: gluetypes.DeleteBehaviorDeleteFromDatabase,
		},
	})
	followDB := glueCrawlDatabase(t, c)
	follow := createGlueCrawler(t, c, &glue.CreateCrawlerInput{
		Name: aws.String(uniquename.New("glue-crawl-follow")), Role: aws.String(role), DatabaseName: aws.String(followDB),
		Targets: &gluetypes.CrawlerTargets{S3Targets: []gluetypes.S3Target{{Path: aws.String("s3://" + bucket + "/sales/")}}},
	})

	_, err := c.StartCrawler(ctx, &glue.StartCrawlerInput{Name: aws.String(crawler)})
	require.NoError(t, err)

	done := awaitGlueCrawl(t, c, crawler)
	require.Equal(t, gluetypes.LastCrawlStatusSucceeded, done.LastCrawl.Status, aws.ToString(done.LastCrawl.ErrorMessage))
	assert.Equal(t, "/aws-glue/crawlers", aws.ToString(done.LastCrawl.LogGroup))
	assert.Equal(t, crawler, aws.ToString(done.LastCrawl.LogStream))

	sales, err := c.GetTable(ctx, &glue.GetTableInput{DatabaseName: aws.String(database), Name: aws.String("crawled_sales")})
	require.NoError(t, err)
	assert.Equal(t, "s3://"+bucket+"/sales/", aws.ToString(sales.Table.StorageDescriptor.Location))
	assert.Equal(t, map[string]string{"id": "int", "item": "string", "price": "double"}, glueTableColumns(sales.Table))
	assert.Equal(t, "json", sales.Table.Parameters["classification"])
	assert.Equal(t, crawler, sales.Table.Parameters["UPDATED_BY_CRAWLER"])
	assert.Equal(t, "org.openx.data.jsonserde.JsonSerDe", aws.ToString(sales.Table.StorageDescriptor.SerdeInfo.SerializationLibrary))
	var keys []string
	for _, k := range sales.Table.PartitionKeys {
		keys = append(keys, aws.ToString(k.Name))
	}
	assert.Equal(t, []string{"year", "month"}, keys)

	parts, err := c.GetPartitions(ctx, &glue.GetPartitionsInput{DatabaseName: aws.String(database), TableName: aws.String("crawled_sales")})
	require.NoError(t, err)
	var values []string
	for _, p := range parts.Partitions {
		values = append(values, strings.Join(p.Values, "/"))
	}
	assert.ElementsMatch(t, []string{"2019/01", "2019/02", "2020/01"}, values)

	inventory, err := c.GetTable(ctx, &glue.GetTableInput{DatabaseName: aws.String(database), Name: aws.String("crawled_inventory")})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"sku": "string", "qty": "bigint", "price": "double"}, glueTableColumns(inventory.Table))
	assert.Equal(t, "csv", inventory.Table.Parameters["classification"])
	assert.Equal(t, "1", inventory.Table.Parameters["skip.header.line.count"])
	assert.Equal(t, ",", inventory.Table.Parameters["delimiter"])

	crawls, err := c.ListCrawls(ctx, &glue.ListCrawlsInput{CrawlerName: aws.String(crawler)})
	require.NoError(t, err)
	require.Len(t, crawls.Crawls, 1)
	assert.Equal(t, gluetypes.CrawlerHistoryStateCompleted, crawls.Crawls[0].State)
	assert.Equal(t, aws.ToString(done.LastCrawl.MessagePrefix), aws.ToString(crawls.Crawls[0].CrawlId))
	assert.Contains(t, aws.ToString(crawls.Crawls[0].Summary), `"TABLE":{"ADD":{"Count":2}}`)

	metrics, err := c.GetCrawlerMetrics(ctx, &glue.GetCrawlerMetricsInput{CrawlerNameList: []string{crawler}})
	require.NoError(t, err)
	require.Len(t, metrics.CrawlerMetricsList, 1)
	assert.Equal(t, int32(2), metrics.CrawlerMetricsList[0].TablesCreated)
	assert.False(t, metrics.CrawlerMetricsList[0].StillEstimating)

	events, err := cwLogsClient().GetLogEvents(ctx, &cloudwatchlogs.GetLogEventsInput{
		LogGroupName: aws.String("/aws-glue/crawlers"), LogStreamName: aws.String(crawler), StartFromHead: aws.Bool(true),
	})
	require.NoError(t, err)
	var lines []string
	for _, e := range events.Events {
		lines = append(lines, aws.ToString(e.Message))
	}
	assert.Contains(t, strings.Join(lines, "\n"), "Created table crawled_sales in database "+database)

	trigger := uniquename.New("glue-crawl-trigger")
	_, err = c.CreateTrigger(ctx, &glue.CreateTriggerInput{
		Name: aws.String(trigger), Type: gluetypes.TriggerTypeConditional, StartOnCreation: true,
		Predicate: &gluetypes.Predicate{Conditions: []gluetypes.Condition{{
			LogicalOperator: gluetypes.LogicalOperatorEquals, CrawlerName: aws.String(crawler), CrawlState: gluetypes.CrawlStateSucceeded,
		}}},
		Actions: []gluetypes.Action{{CrawlerName: aws.String(follow)}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteTrigger(ctx, &glue.DeleteTriggerInput{Name: aws.String(trigger)}) })

	_, err = s3Client().DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String("inventory/stock.csv")})
	require.NoError(t, err)
	_, err = c.StartCrawler(ctx, &glue.StartCrawlerInput{Name: aws.String(crawler)})
	require.NoError(t, err)
	done = awaitGlueCrawl(t, c, crawler)
	require.Equal(t, gluetypes.LastCrawlStatusSucceeded, done.LastCrawl.Status, aws.ToString(done.LastCrawl.ErrorMessage))
	_, err = c.GetTable(ctx, &glue.GetTableInput{DatabaseName: aws.String(database), Name: aws.String("crawled_inventory")})
	var missing *gluetypes.EntityNotFoundException
	require.ErrorAs(t, err, &missing, "DELETE_FROM_DATABASE drops the table whose data went")
	crawls, err = c.ListCrawls(ctx, &glue.ListCrawlsInput{CrawlerName: aws.String(crawler),
		Filters: []gluetypes.CrawlsFilter{{FieldName: gluetypes.FieldNameState, FilterOperator: gluetypes.FilterOperatorEq, FieldValue: aws.String("COMPLETED")}}})
	require.NoError(t, err)
	require.Len(t, crawls.Crawls, 2)
	assert.Contains(t, aws.ToString(crawls.Crawls[0].Summary), `"DELETE":{"Count":1}`)
	followCrawls, err := c.ListCrawls(ctx, &glue.ListCrawlsInput{CrawlerName: aws.String(follow)})
	require.NoError(t, err)
	assert.Empty(t, followCrawls.Crawls, "a crawl StartCrawler began starts no dependent crawler")

	onDemand := uniquename.New("glue-crawl-start")
	_, err = c.CreateTrigger(ctx, &glue.CreateTriggerInput{
		Name: aws.String(onDemand), Type: gluetypes.TriggerTypeOnDemand,
		Actions: []gluetypes.Action{{CrawlerName: aws.String(crawler)}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteTrigger(ctx, &glue.DeleteTriggerInput{Name: aws.String(onDemand)}) })
	_, err = c.StartTrigger(ctx, &glue.StartTriggerInput{Name: aws.String(onDemand)})
	require.NoError(t, err)
	done = awaitGlueCrawl(t, c, crawler)
	require.Equal(t, gluetypes.LastCrawlStatusSucceeded, done.LastCrawl.Status, aws.ToString(done.LastCrawl.ErrorMessage))

	followed := awaitGlueCrawl(t, c, follow)
	require.Equal(t, gluetypes.LastCrawlStatusSucceeded, followed.LastCrawl.Status, aws.ToString(followed.LastCrawl.ErrorMessage))
	_, err = c.GetTable(ctx, &glue.GetTableInput{DatabaseName: aws.String(followDB), Name: aws.String("sales")})
	require.NoError(t, err)
}

// TestGlue_CrawlerRefusalsAndFailures_SDK sees CreateCrawler refuse a policy
// and a configuration AWS Glue does not accept, and crawls fail when the role
// may not list the bucket and when the crawl finds more tables than the
// configuration's TableThreshold, writing nothing to the Data Catalog.
func TestGlue_CrawlerRefusalsAndFailures_SDK(t *testing.T) {
	t.Parallel()
	c := glueClient()
	bucket := glueCrawlData(t, map[string]string{
		"a/one.json": `{"x":1}` + "\n",
		"b/two.csv":  "p,q\n1,2\n3,4\n",
	})
	database := glueCrawlDatabase(t, c)
	role := glueCrawlerRole(t, glueCrawlerActions...)
	targets := &gluetypes.CrawlerTargets{S3Targets: []gluetypes.S3Target{{Path: aws.String("s3://" + bucket + "/")}}}

	var invalid *gluetypes.InvalidInputException
	_, err := c.CreateCrawler(ctx, &glue.CreateCrawlerInput{
		Name: aws.String(uniquename.New("glue-crawl-refused")), Role: aws.String(role), DatabaseName: aws.String(database), Targets: targets,
		RecrawlPolicy: &gluetypes.RecrawlPolicy{RecrawlBehavior: gluetypes.RecrawlBehaviorCrawlNewFoldersOnly},
	})
	require.ErrorAs(t, err, &invalid, "crawling new folders only needs LOG update and delete behaviors")
	_, err = c.CreateCrawler(ctx, &glue.CreateCrawlerInput{
		Name: aws.String(uniquename.New("glue-crawl-refused")), Role: aws.String(role), DatabaseName: aws.String(database), Targets: targets,
		Configuration: aws.String(`{"Version":1.0,"Grouping":{"TableGroupingPolicy":"Everything"}}`),
	})
	require.ErrorAs(t, err, &invalid)

	blind := createGlueCrawler(t, c, &glue.CreateCrawlerInput{
		Name: aws.String(uniquename.New("glue-crawl-blind")), DatabaseName: aws.String(database), Targets: targets,
		Role: aws.String(glueCrawlerRole(t, "s3:GetObject", "glue:*")),
	})
	_, err = c.StartCrawler(ctx, &glue.StartCrawlerInput{Name: aws.String(blind)})
	require.NoError(t, err)
	failed := awaitGlueCrawl(t, c, blind)
	assert.Equal(t, gluetypes.LastCrawlStatusFailed, failed.LastCrawl.Status)
	assert.Contains(t, aws.ToString(failed.LastCrawl.ErrorMessage), "s3://"+bucket+"/")

	capped := createGlueCrawler(t, c, &glue.CreateCrawlerInput{
		Name: aws.String(uniquename.New("glue-crawl-capped")), Role: aws.String(role), DatabaseName: aws.String(database), Targets: targets,
		Configuration: aws.String(`{"Version":1.0,"CrawlerOutput":{"Tables":{"TableThreshold":1}}}`),
	})
	_, err = c.StartCrawler(ctx, &glue.StartCrawlerInput{Name: aws.String(capped)})
	require.NoError(t, err)
	failed = awaitGlueCrawl(t, c, capped)
	assert.Equal(t, gluetypes.LastCrawlStatusFailed, failed.LastCrawl.Status)
	assert.Equal(t, fmt.Sprintf("The number of tables detected by crawler: %d is greater than the table threshold value provided: %d. Failing crawler without writing to Data Catalog.", 2, 1),
		aws.ToString(failed.LastCrawl.ErrorMessage))
	tables, err := c.GetTables(ctx, &glue.GetTablesInput{DatabaseName: aws.String(database)})
	require.NoError(t, err)
	assert.Empty(t, tables.TableList)
	crawls, err := c.ListCrawls(ctx, &glue.ListCrawlsInput{CrawlerName: aws.String(capped)})
	require.NoError(t, err)
	require.Len(t, crawls.Crawls, 1)
	assert.Equal(t, gluetypes.CrawlerHistoryStateFailed, crawls.Crawls[0].State)
}
