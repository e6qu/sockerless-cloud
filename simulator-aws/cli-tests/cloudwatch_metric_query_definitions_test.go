package aws_cli_test

import (
	"strings"
	"testing"
)

func TestCloudWatchCLI_MetricDataQueryDefinitions(t *testing.T) {
	t.Parallel()
	id := strings.TrimSpace(runCLI(t, awsCLI("cloudwatch", "put-metric-data-query-definition",
		"--path", "cli-mdqd/errors", "--expression", "SUM(m1)", "--type", "METRIC_MATH",
		"--query", "Id", "--output", "text")))
	if id == "" {
		t.Fatal("put-metric-data-query-definition returned no Id")
	}
	defer func() { _ = awsCLI("cloudwatch", "delete-metric-data-query-definition", "--id", id).Run() }()

	runCLI(t, awsCLI("cloudwatch", "put-metric-data-query-definition", "--id", id,
		"--path", "cli-mdqd/errors-total", "--expression", "up", "--type", "PROMQL"))
	got := strings.TrimSpace(runCLI(t, awsCLI("cloudwatch", "get-metric-data-query-definition", "--id", id,
		"--query", "[Path, Type, Expression]", "--output", "text")))
	if got != "cli-mdqd/errors-total\tPROMQL\tup" {
		t.Fatalf("get-metric-data-query-definition = %q", got)
	}

	listed := strings.TrimSpace(runCLI(t, awsCLI("cloudwatch", "list-metric-data-query-definitions",
		"--query", "Items[?Id=='"+id+"'].Path", "--output", "text")))
	if listed != "cli-mdqd/errors-total" {
		t.Fatalf("list-metric-data-query-definitions Path = %q", listed)
	}

	conflict := runCLIExpectError(t, awsCLI("cloudwatch", "put-metric-data-query-definition",
		"--path", "cli-mdqd/errors-total", "--expression", "up", "--type", "PROMQL"))
	if !strings.Contains(conflict, "ConflictException") {
		t.Fatalf("a taken path answered %q, want ConflictException", conflict)
	}

	runCLI(t, awsCLI("cloudwatch", "delete-metric-data-query-definition", "--id", id))
	runCLI(t, awsCLI("cloudwatch", "delete-metric-data-query-definition", "--id", id))
	gone := runCLIExpectError(t, awsCLI("cloudwatch", "get-metric-data-query-definition", "--id", id))
	if !strings.Contains(gone, "ResourceNotFoundException") {
		t.Fatalf("a deleted definition answered %q, want ResourceNotFoundException", gone)
	}
}
