package aws_cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type cliGlueCrawler struct {
	State     string `json:"State"`
	LastCrawl struct {
		Status        string `json:"Status"`
		ErrorMessage  string `json:"ErrorMessage"`
		LogGroup      string `json:"LogGroup"`
		LogStream     string `json:"LogStream"`
		MessagePrefix string `json:"MessagePrefix"`
	} `json:"LastCrawl"`
}

// awaitCLIGlueCrawl polls get-crawler, the only view AWS Glue gives of a crawl
// in progress, until the crawler is READY again after a crawl.
func awaitCLIGlueCrawl(t *testing.T, name string) cliGlueCrawler {
	t.Helper()
	var out struct {
		Crawler cliGlueCrawler `json:"Crawler"`
	}
	require.Eventually(t, func() bool {
		parseJSON(t, runCLI(t, awsCLI("glue", "get-crawler", "--name", name)), &out)
		return out.Crawler.State == "READY" && out.Crawler.LastCrawl.Status != ""
	}, 2*time.Minute, 250*time.Millisecond, "crawler %s never finished a crawl", name)
	return out.Crawler
}

// TestGlue_CrawlerCrawlsS3_CLI crawls a headed CSV file under year= folders
// as the crawler's role and reads back the table, its partitions and the
// crawl through the AWS CLI.
func TestGlue_CrawlerCrawlsS3_CLI(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("glue-cli-crawl")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	dir := t.TempDir()
	for _, year := range []string{"2023", "2024"} {
		file := filepath.Join(dir, year+".csv")
		require.NoError(t, os.WriteFile(file, []byte("city,visits,share\nOslo,3,0.25\nLima,5,0.75\n"), 0o600))
		runCLI(t, awsCLI("s3api", "put-object", "--bucket", bucket, "--key", "visits/year="+year+"/data.csv", "--body", file))
	}
	database := strings.ReplaceAll(uniquename.New("glue_cli_crawl_db"), "-", "_")
	runCLI(t, awsCLI("glue", "create-database", "--database-input", `{"Name":"`+database+`"}`))
	t.Cleanup(func() { _ = awsCLI("glue", "delete-database", "--name", database).Run() })
	role := cliRoleAllowing(t, "glue.amazonaws.com", "s3:GetObject", "s3:ListBucket", "glue:*",
		"logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents")

	crawler := uniquename.New("glue-cli-crawl")
	runCLI(t, awsCLI("glue", "create-crawler", "--name", crawler, "--role", role, "--database-name", database,
		"--targets", `{"S3Targets":[{"Path":"s3://`+bucket+`/visits/"}]}`,
		"--schema-change-policy", `{"UpdateBehavior":"UPDATE_IN_DATABASE","DeleteBehavior":"DELETE_FROM_DATABASE"}`,
		"--configuration", `{"Version":1.0,"CrawlerOutput":{"Tables":{"AddOrUpdateBehavior":"MergeNewColumns"}}}`))
	t.Cleanup(func() { _ = awsCLI("glue", "delete-crawler", "--name", crawler).Run() })

	runCLI(t, awsCLI("glue", "start-crawler", "--name", crawler))
	done := awaitCLIGlueCrawl(t, crawler)
	require.Equal(t, "SUCCEEDED", done.LastCrawl.Status, done.LastCrawl.ErrorMessage)
	assert.Equal(t, "/aws-glue/crawlers", done.LastCrawl.LogGroup)

	var table struct {
		Table struct {
			Parameters        map[string]string       `json:"Parameters"`
			PartitionKeys     []struct{ Name string } `json:"PartitionKeys"`
			StorageDescriptor struct {
				Location string `json:"Location"`
				Columns  []struct {
					Name string `json:"Name"`
					Type string `json:"Type"`
				} `json:"Columns"`
			} `json:"StorageDescriptor"`
		} `json:"Table"`
	}
	parseJSON(t, runCLI(t, awsCLI("glue", "get-table", "--database-name", database, "--name", "visits")), &table)
	assert.Equal(t, "s3://"+bucket+"/visits/", table.Table.StorageDescriptor.Location)
	assert.Equal(t, "csv", table.Table.Parameters["classification"])
	require.Len(t, table.Table.StorageDescriptor.Columns, 3)
	assert.Equal(t, "visits", table.Table.StorageDescriptor.Columns[1].Name)
	assert.Equal(t, "bigint", table.Table.StorageDescriptor.Columns[1].Type)
	assert.Equal(t, "double", table.Table.StorageDescriptor.Columns[2].Type)
	require.Len(t, table.Table.PartitionKeys, 1)
	assert.Equal(t, "year", table.Table.PartitionKeys[0].Name)

	var partitions struct {
		Partitions []struct {
			Values []string `json:"Values"`
		} `json:"Partitions"`
	}
	parseJSON(t, runCLI(t, awsCLI("glue", "get-partitions", "--database-name", database, "--table-name", "visits")), &partitions)
	var years []string
	for _, p := range partitions.Partitions {
		years = append(years, strings.Join(p.Values, "/"))
	}
	assert.ElementsMatch(t, []string{"2023", "2024"}, years)

	var crawls struct {
		Crawls []struct {
			CrawlId string `json:"CrawlId"`
			State   string `json:"State"`
			Summary string `json:"Summary"`
		} `json:"Crawls"`
	}
	parseJSON(t, runCLI(t, awsCLI("glue", "list-crawls", "--crawler-name", crawler,
		"--filters", "FieldName=STATE,FilterOperator=EQ,FieldValue=COMPLETED")), &crawls)
	require.Len(t, crawls.Crawls, 1)
	assert.Equal(t, done.LastCrawl.MessagePrefix, crawls.Crawls[0].CrawlId)
	assert.Contains(t, crawls.Crawls[0].Summary, `"PARTITION":{"ADD":{"Count":2}}`)

	assert.Contains(t, runCLIExpectError(t, awsCLI("glue", "stop-crawler", "--name", crawler)), "CrawlerNotRunningException")
	assert.Contains(t, runCLIExpectError(t, awsCLI("glue", "update-crawler", "--name", crawler,
		"--recrawl-policy", "RecrawlBehavior=CRAWL_NEW_FOLDERS_ONLY")), "InvalidInputException")
}
