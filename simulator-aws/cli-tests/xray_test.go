package aws_cli_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestXRayCLI drives AWS X-Ray through the aws CLI: a sampling rule from a
// --cli-input-json file, a group whose filter expression selects traces,
// tags on both, segment documents in and traces and summaries out.
func TestXRayCLI(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ruleFile := filepath.Join(dir, "rule.json")
	require.NoError(t, os.WriteFile(ruleFile, []byte(`{"SamplingRule": {"RuleName": "cli-scorekeep", "ResourceARN": "*",
		"Priority": 9000, "FixedRate": 0.1, "ReservoirSize": 5, "ServiceName": "Scorekeep", "ServiceType": "*",
		"Host": "*", "HTTPMethod": "*", "URLPath": "*", "Version": 1}}`), 0o600))
	var created struct {
		SamplingRuleRecord struct {
			SamplingRule struct {
				RuleARN       string
				ReservoirSize int
			}
		}
	}
	parseJSON(t, runCLI(t, awsCLI("xray", "create-sampling-rule", "--cli-input-json", "file://"+ruleFile, "--output", "json")), &created)
	ruleARN := created.SamplingRuleRecord.SamplingRule.RuleARN
	assert.Equal(t, "arn:aws:xray:us-east-1:123456789012:sampling-rule/cli-scorekeep", ruleARN)
	assert.Equal(t, 5, created.SamplingRuleRecord.SamplingRule.ReservoirSize)

	var rules struct {
		SamplingRuleRecords []struct{ SamplingRule struct{ RuleName string } }
	}
	parseJSON(t, runCLI(t, awsCLI("xray", "get-sampling-rules", "--output", "json")), &rules)
	var names []string
	for _, rec := range rules.SamplingRuleRecords {
		names = append(names, rec.SamplingRule.RuleName)
	}
	assert.Contains(t, names, "Default")
	assert.Contains(t, names, "cli-scorekeep")

	var updated struct {
		SamplingRuleRecord struct{ SamplingRule struct{ FixedRate float64 } }
	}
	parseJSON(t, runCLI(t, awsCLI("xray", "update-sampling-rule", "--sampling-rule-update", "RuleName=cli-scorekeep,FixedRate=0.25", "--output", "json")), &updated)
	assert.Equal(t, 0.25, updated.SamplingRuleRecord.SamplingRule.FixedRate)

	runCLI(t, awsCLI("xray", "tag-resource", "--resource-arn", ruleARN, "--tags", "Key=team,Value=blue"))
	var tags struct{ Tags []struct{ Key, Value string } }
	parseJSON(t, runCLI(t, awsCLI("xray", "list-tags-for-resource", "--resource-arn", ruleARN, "--output", "json")), &tags)
	require.Len(t, tags.Tags, 1)
	assert.Equal(t, "blue", tags.Tags[0].Value)
	runCLI(t, awsCLI("xray", "untag-resource", "--resource-arn", ruleARN, "--tag-keys", "team"))

	var group struct {
		Group struct{ GroupName, GroupARN, FilterExpression string }
	}
	parseJSON(t, runCLI(t, awsCLI("xray", "create-group", "--group-name", "cli-faults",
		"--filter-expression", `service("cli-frontend") {fault OR error}`, "--output", "json")), &group)
	assert.Equal(t, "cli-faults", group.Group.GroupName)
	parseJSON(t, runCLI(t, awsCLI("xray", "update-group", "--group-arn", group.Group.GroupARN,
		"--filter-expression", `service("cli-frontend") {fault}`, "--output", "json")), &group)
	assert.Equal(t, `service("cli-frontend") {fault}`, group.Group.FilterExpression)
	var groups struct{ Groups []struct{ GroupName string } }
	parseJSON(t, runCLI(t, awsCLI("xray", "get-groups", "--output", "json")), &groups)
	var groupNames []string
	for _, g := range groups.Groups {
		groupNames = append(groupNames, g.GroupName)
	}
	assert.Contains(t, groupNames, "Default")
	assert.Contains(t, groupNames, "cli-faults")
	runCLI(t, awsCLI("xray", "get-group", "--group-name", "cli-faults"))

	now := time.Now()
	start := float64(now.UnixMilli()) / 1000
	ok := fmt.Sprintf("1-%08x-%024x", now.Unix(), now.UnixNano())
	failed := fmt.Sprintf("1-%08x-%024x", now.Unix(), now.UnixNano()+1)
	segment := func(trace, id string, status int) string {
		doc, err := json.Marshal(map[string]any{
			"name": "cli-frontend", "id": id, "trace_id": trace, "start_time": start, "end_time": start + 0.2,
			"http": map[string]any{"response": map[string]any{"status": status}}, "fault": status >= 500,
		})
		require.NoError(t, err)
		return string(doc)
	}
	var put struct{ UnprocessedTraceSegments []any }
	parseJSON(t, runCLI(t, awsCLI("xray", "put-trace-segments", "--trace-segment-documents",
		segment(ok, "70de5b6f19ff9a0a", 200), segment(failed, "70de5b6f19ff9a0b", 502), "--output", "json")), &put)
	assert.Empty(t, put.UnprocessedTraceSegments)

	var traces struct {
		Traces []struct {
			Id       string
			Segments []struct{ Id, Document string }
		}
	}
	parseJSON(t, runCLI(t, awsCLI("xray", "batch-get-traces", "--trace-ids", ok, "--output", "json")), &traces)
	require.Len(t, traces.Traces, 1)
	require.Len(t, traces.Traces[0].Segments, 1)
	assert.Equal(t, "70de5b6f19ff9a0a", traces.Traces[0].Segments[0].Id)

	var summaries struct {
		TraceSummaries []struct {
			Id       string
			HasFault bool
		}
	}
	window := []string{"--start-time", strconv.FormatInt(now.Add(-time.Minute).Unix(), 10), "--end-time", strconv.FormatInt(now.Add(time.Minute).Unix(), 10)}
	parseJSON(t, runCLI(t, awsCLI(append(append([]string{"xray", "get-trace-summaries"}, window...),
		"--filter-expression", `group.name = "cli-faults"`, "--output", "json")...)), &summaries)
	require.Len(t, summaries.TraceSummaries, 1, "the group's filter selects the faulted trace")
	assert.Equal(t, failed, summaries.TraceSummaries[0].Id)
	assert.True(t, summaries.TraceSummaries[0].HasFault)

	out := runCLIExpectError(t, awsCLI("xray", "delete-group", "--group-name", "Default"))
	assert.Contains(t, out, "InvalidRequestException")
	runCLI(t, awsCLI("xray", "delete-group", "--group-name", "cli-faults"))
	runCLI(t, awsCLI("xray", "delete-sampling-rule", "--rule-name", "cli-scorekeep"))
	out = runCLIExpectError(t, awsCLI("xray", "delete-sampling-rule", "--rule-name", "cli-scorekeep"))
	assert.Contains(t, out, "Sampling rule does not exist")
}

// TestXRayCLI_LambdaActiveTracing turns a function's Active tracing on and
// off through the aws CLI: with it on, Lambda samples an invocation that
// carries no decision and records its segments; with it back at
// PassThrough, Lambda records nothing.
func TestXRayCLI_LambdaActiveTracing(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("cli-traced-%d", time.Now().UnixNano())
	var created struct{ TracingConfig struct{ Mode string } }
	parseJSON(t, runCLI(t, awsCLI("lambda", "create-function",
		"--function-name", name,
		"--package-type", "Image",
		"--role", cliRoleAllowing(t, "lambda.amazonaws.com", "xray:PutTraceSegments", "xray:PutTelemetryRecords"),
		"--code", "ImageUri="+lambdaHandlerImageName,
		"--architectures", nativeLambdaArchitecture(),
		"--timeout", "30",
		"--tracing-config", "Mode=Active",
		"--output", "json")), &created)
	t.Cleanup(func() { runCLI(t, awsCLI("lambda", "delete-function", "--function-name", name)) })
	assert.Equal(t, "Active", created.TracingConfig.Mode)
	runCLI(t, awsCLI("lambda", "wait", "function-active-v2", "--function-name", name))

	dir := t.TempDir()
	payload := filepath.Join(dir, "payload.json")
	require.NoError(t, os.WriteFile(payload, []byte(`{"action":"count"}`), 0o600))
	invoke := func() {
		t.Helper()
		runCLI(t, awsCLI("lambda", "invoke", "--function-name", name, "--payload", "fileb://"+payload,
			"--cli-binary-format", "raw-in-base64-out", filepath.Join(dir, "out.json")))
	}
	summaries := func() []map[string]any {
		t.Helper()
		var out struct{ TraceSummaries []map[string]any }
		parseJSON(t, runCLI(t, awsCLI("xray", "get-trace-summaries",
			"--start-time", strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10),
			"--end-time", strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10),
			"--filter-expression", `service(id(name: "`+name+`", type: "AWS::Lambda::Function"))`,
			"--output", "json")), &out)
		return out.TraceSummaries
	}

	invoke()
	recorded := summaries()
	require.Len(t, recorded, 1, "Active tracing samples the second's first undecided invocation")
	var traces struct {
		Traces []struct{ Segments []struct{ Document string } }
	}
	parseJSON(t, runCLI(t, awsCLI("xray", "batch-get-traces", "--trace-ids", recorded[0]["Id"].(string), "--output", "json")), &traces)
	require.Len(t, traces.Traces, 1)
	origins := map[string]string{}
	for _, s := range traces.Traces[0].Segments {
		var doc map[string]any
		require.NoError(t, json.Unmarshal([]byte(s.Document), &doc))
		origins[doc["origin"].(string)] = doc["name"].(string)
	}
	assert.Equal(t, map[string]string{"AWS::Lambda": name, "AWS::Lambda::Function": name}, origins)

	runCLI(t, awsCLI("lambda", "update-function-configuration", "--function-name", name, "--tracing-config", "Mode=PassThrough"))
	runCLI(t, awsCLI("lambda", "wait", "function-updated-v2", "--function-name", name))
	invoke()
	assert.Len(t, summaries(), 1, "a PassThrough function records nothing")
}
