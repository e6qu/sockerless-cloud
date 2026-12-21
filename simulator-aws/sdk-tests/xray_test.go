package aws_sdk_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/xray"
	xraytypes "github.com/aws/aws-sdk-go-v2/service/xray/types"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func xrayClient() *xray.Client {
	return xray.NewFromConfig(sdkConfig(), func(o *xray.Options) { o.BaseEndpoint = aws.String(baseURL) })
}

func requireXRayInvalid(t *testing.T, err error, message string) {
	t.Helper()
	var invalid *xraytypes.InvalidRequestException
	require.True(t, errors.As(err, &invalid), "want InvalidRequestException, got %v", err)
	assert.Contains(t, aws.ToString(invalid.Message), message)
}

// TestXRay_SamplingRulesGroupsAndTags covers the account's Default rule and
// group, custom rules and groups through their life, the refusals of the
// defaults' deletion, and tags on both.
func TestXRay_SamplingRulesGroupsAndTags(t *testing.T) {
	t.Parallel()
	c := xrayClient()

	rules, err := c.GetSamplingRules(ctx, &xray.GetSamplingRulesInput{})
	require.NoError(t, err)
	var defaultRule *xraytypes.SamplingRule
	for _, rec := range rules.SamplingRuleRecords {
		if aws.ToString(rec.SamplingRule.RuleName) == "Default" {
			defaultRule = rec.SamplingRule
		}
	}
	require.NotNil(t, defaultRule)
	assert.Equal(t, int32(10000), aws.ToInt32(defaultRule.Priority))
	assert.Equal(t, "*", aws.ToString(defaultRule.ServiceName))
	assert.Equal(t, "arn:aws:xray:us-east-1:123456789012:sampling-rule/Default", aws.ToString(defaultRule.RuleARN))

	name := uniquename.New("rule")
	created, err := c.CreateSamplingRule(ctx, &xray.CreateSamplingRuleInput{
		SamplingRule: &xraytypes.SamplingRule{
			RuleName: aws.String(name), ResourceARN: aws.String("*"), Priority: aws.Int32(9000), FixedRate: 0.1,
			ReservoirSize: 5, ServiceName: aws.String("Scorekeep"), ServiceType: aws.String("*"), Host: aws.String("*"),
			HTTPMethod: aws.String("*"), URLPath: aws.String("*"), Version: aws.Int32(1),
		},
		Tags: []xraytypes.Tag{{Key: aws.String("team"), Value: aws.String("blue")}},
	})
	require.NoError(t, err)
	ruleARN := aws.ToString(created.SamplingRuleRecord.SamplingRule.RuleARN)
	assert.Equal(t, "arn:aws:xray:us-east-1:123456789012:sampling-rule/"+name, ruleARN)
	assert.Equal(t, int32(5), created.SamplingRuleRecord.SamplingRule.ReservoirSize)
	assert.Empty(t, created.SamplingRuleRecord.SamplingRule.Attributes)
	assert.WithinDuration(t, time.Now(), aws.ToTime(created.SamplingRuleRecord.CreatedAt), time.Minute)

	_, err = c.CreateSamplingRule(ctx, &xray.CreateSamplingRuleInput{SamplingRule: created.SamplingRuleRecord.SamplingRule})
	requireXRayInvalid(t, err, "already exists")
	_, err = c.CreateSamplingRule(ctx, &xray.CreateSamplingRuleInput{SamplingRule: &xraytypes.SamplingRule{
		RuleName: aws.String(uniquename.New("rule")), ResourceARN: aws.String("*"), Priority: aws.Int32(10000), FixedRate: 0.1,
		ServiceName: aws.String("*"), ServiceType: aws.String("*"), Host: aws.String("*"), HTTPMethod: aws.String("*"),
		URLPath: aws.String("*"), Version: aws.Int32(1),
	}})
	requireXRayInvalid(t, err, "Priority")

	updated, err := c.UpdateSamplingRule(ctx, &xray.UpdateSamplingRuleInput{SamplingRuleUpdate: &xraytypes.SamplingRuleUpdate{
		RuleARN: aws.String(ruleARN), FixedRate: aws.Float64(0.5), URLPath: aws.String("/api/*"),
	}})
	require.NoError(t, err)
	assert.Equal(t, 0.5, updated.SamplingRuleRecord.SamplingRule.FixedRate)
	assert.Equal(t, "/api/*", aws.ToString(updated.SamplingRuleRecord.SamplingRule.URLPath))
	assert.Equal(t, "Scorekeep", aws.ToString(updated.SamplingRuleRecord.SamplingRule.ServiceName))

	_, err = c.UpdateSamplingRule(ctx, &xray.UpdateSamplingRuleInput{SamplingRuleUpdate: &xraytypes.SamplingRuleUpdate{
		RuleName: aws.String("Default"), ServiceName: aws.String("only-this"),
	}})
	requireXRayInvalid(t, err, "Default rule")
	_, err = c.DeleteSamplingRule(ctx, &xray.DeleteSamplingRuleInput{RuleName: aws.String("Default")})
	requireXRayInvalid(t, err, "cannot be deleted")

	tags, err := c.ListTagsForResource(ctx, &xray.ListTagsForResourceInput{ResourceARN: aws.String(ruleARN)})
	require.NoError(t, err)
	require.Len(t, tags.Tags, 1)
	assert.Equal(t, "blue", aws.ToString(tags.Tags[0].Value))
	_, err = c.UntagResource(ctx, &xray.UntagResourceInput{ResourceARN: aws.String(ruleARN), TagKeys: []string{"team"}})
	require.NoError(t, err)
	tags, err = c.ListTagsForResource(ctx, &xray.ListTagsForResourceInput{ResourceARN: aws.String(ruleARN)})
	require.NoError(t, err)
	assert.Empty(t, tags.Tags)

	deleted, err := c.DeleteSamplingRule(ctx, &xray.DeleteSamplingRuleInput{RuleName: aws.String(name)})
	require.NoError(t, err)
	assert.Equal(t, name, aws.ToString(deleted.SamplingRuleRecord.SamplingRule.RuleName))
	_, err = c.DeleteSamplingRule(ctx, &xray.DeleteSamplingRuleInput{RuleName: aws.String(name)})
	requireXRayInvalid(t, err, "Sampling rule does not exist")
	_, err = c.ListTagsForResource(ctx, &xray.ListTagsForResourceInput{ResourceARN: aws.String(ruleARN)})
	var notFound *xraytypes.ResourceNotFoundException
	require.True(t, errors.As(err, &notFound), "%v", err)

	groups, err := c.GetGroups(ctx, &xray.GetGroupsInput{})
	require.NoError(t, err)
	var defaultGroup string
	for _, g := range groups.Groups {
		if aws.ToString(g.GroupName) == "Default" {
			defaultGroup = aws.ToString(g.GroupARN)
		}
	}
	require.NotEmpty(t, defaultGroup)
	assert.True(t, strings.HasPrefix(defaultGroup, "arn:aws:xray:us-east-1:123456789012:group/Default/"), defaultGroup)
	_, err = c.DeleteGroup(ctx, &xray.DeleteGroupInput{GroupName: aws.String("Default")})
	requireXRayInvalid(t, err, "cannot be deleted")

	groupName := uniquename.New("admins")
	_, err = c.CreateGroup(ctx, &xray.CreateGroupInput{GroupName: aws.String(groupName), FilterExpression: aws.String(`service("x") {`)})
	requireXRayInvalid(t, err, "Invalid filter expression")
	_, err = c.CreateGroup(ctx, &xray.CreateGroupInput{GroupName: aws.String("not valid!"), FilterExpression: aws.String("fault")})
	requireXRayInvalid(t, err, "group name")
	group, err := c.CreateGroup(ctx, &xray.CreateGroupInput{
		GroupName:        aws.String(groupName),
		FilterExpression: aws.String(`service("mydomain.com") {fault OR error}`),
		Tags:             []xraytypes.Tag{{Key: aws.String("owner"), Value: aws.String("sre")}},
	})
	require.NoError(t, err)
	groupARN := aws.ToString(group.Group.GroupARN)
	assert.True(t, strings.HasPrefix(groupARN, "arn:aws:xray:us-east-1:123456789012:group/"+groupName+"/"), groupARN)
	assert.False(t, aws.ToBool(group.Group.InsightsConfiguration.InsightsEnabled))

	changed, err := c.UpdateGroup(ctx, &xray.UpdateGroupInput{
		GroupARN: aws.String(groupARN), FilterExpression: aws.String(`service("mydomain.com") {fault}`),
		InsightsConfiguration: &xraytypes.InsightsConfiguration{InsightsEnabled: aws.Bool(true)},
	})
	require.NoError(t, err)
	assert.Equal(t, `service("mydomain.com") {fault}`, aws.ToString(changed.Group.FilterExpression))
	assert.True(t, aws.ToBool(changed.Group.InsightsConfiguration.InsightsEnabled))
	got, err := c.GetGroup(ctx, &xray.GetGroupInput{GroupName: aws.String(groupName)})
	require.NoError(t, err)
	assert.Equal(t, groupARN, aws.ToString(got.Group.GroupARN))

	_, err = c.TagResource(ctx, &xray.TagResourceInput{ResourceARN: aws.String(groupARN), Tags: []xraytypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}}})
	require.NoError(t, err)
	tags, err = c.ListTagsForResource(ctx, &xray.ListTagsForResourceInput{ResourceARN: aws.String(groupARN)})
	require.NoError(t, err)
	assert.Len(t, tags.Tags, 2)

	_, err = c.DeleteGroup(ctx, &xray.DeleteGroupInput{GroupARN: aws.String(groupARN)})
	require.NoError(t, err)
	_, err = c.GetGroup(ctx, &xray.GetGroupInput{GroupARN: aws.String(groupARN)})
	requireXRayInvalid(t, err, "Group not found")
}

func xrayTraceID(now time.Time) string {
	return fmt.Sprintf("1-%08x-%016x%s", now.Unix(), time.Now().UnixNano(), uniquename.Alnum(""))
}

func xraySegmentID(n int) string { return fmt.Sprintf("%016x", time.Now().UnixNano()+int64(n)) }

func xrayDoc(t *testing.T, fields map[string]any) string {
	t.Helper()
	b, err := json.Marshal(fields)
	require.NoError(t, err)
	return string(b)
}

// TestXRay_TraceSegmentsSummariesAndFilters sends segment documents and reads
// them back: an in-progress segment the complete one replaces, a subsegment
// sent on its own joining its parent, inferred segments for downstream calls
// no segment answers, and trace summaries a filter expression selects.
func TestXRay_TraceSegmentsSummariesAndFilters(t *testing.T) {
	t.Parallel()
	c := xrayClient()
	now := time.Now()
	start := float64(now.UnixMilli()) / 1000
	frontend := uniquename.New("frontend")
	backend := uniquename.New("backend")

	first := xrayTraceID(now)
	root, call := xraySegmentID(1), xraySegmentID(2)
	second := xrayTraceID(now)
	failing := xraySegmentID(3)

	documents := []string{
		xrayDoc(t, map[string]any{"name": frontend, "id": root, "trace_id": first, "start_time": start, "in_progress": true}),
		xrayDoc(t, map[string]any{
			"name": frontend, "id": root, "trace_id": first, "start_time": start, "end_time": start + 0.8,
			"user": "alice", "annotations": map[string]any{"color": "blue", "size": 3},
			"http": map[string]any{"request": map[string]any{"url": "https://" + frontend + "/cart", "method": "POST"}, "response": map[string]any{"status": 200}},
			"subsegments": []any{map[string]any{
				"id": call, "name": backend, "start_time": start + 0.1, "end_time": start + 0.7, "namespace": "remote",
				"http": map[string]any{"request": map[string]any{"url": "https://" + backend + "/", "method": "GET"}, "response": map[string]any{"status": 200}},
			}},
		}),
		xrayDoc(t, map[string]any{
			"name": "cache", "id": xraySegmentID(4), "trace_id": first, "start_time": start + 0.2, "end_time": start + 0.3,
			"type": "subsegment", "parent_id": call, "annotations": map[string]any{"hit": true},
		}),
		xrayDoc(t, map[string]any{
			"name": frontend, "id": failing, "trace_id": second, "start_time": start, "end_time": start + 0.1,
			"fault": true, "http": map[string]any{"response": map[string]any{"status": 503}},
			"annotations": map[string]any{"color": "red"},
		}),
		`{"name": "broken", "id": "short", "trace_id": "` + second + `", "start_time": 1}`,
	}
	put, err := c.PutTraceSegments(ctx, &xray.PutTraceSegmentsInput{TraceSegmentDocuments: documents})
	require.NoError(t, err)
	require.Len(t, put.UnprocessedTraceSegments, 1)
	assert.Equal(t, "short", aws.ToString(put.UnprocessedTraceSegments[0].Id))

	traces, err := c.BatchGetTraces(ctx, &xray.BatchGetTracesInput{TraceIds: []string{first, "1-00000000-000000000000000000000000"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"1-00000000-000000000000000000000000"}, traces.UnprocessedTraceIds)
	require.Len(t, traces.Traces, 1)
	trace := traces.Traces[0]
	assert.InDelta(t, 0.8, aws.ToFloat64(trace.Duration), 0.001)
	require.Len(t, trace.Segments, 2, "the frontend's segment and the backend's inferred one")
	var segment, inferred map[string]any
	for _, s := range trace.Segments {
		var doc map[string]any
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(s.Document)), &doc))
		if doc["inferred"] == true {
			inferred = doc
		} else {
			segment = doc
		}
	}
	require.NotNil(t, segment)
	require.NotNil(t, inferred)
	assert.Nil(t, segment["in_progress"], "the complete segment replaced the in-progress one")
	subs := segment["subsegments"].([]any)
	require.Len(t, subs, 1)
	nested := subs[0].(map[string]any)["subsegments"].([]any)
	require.Len(t, nested, 1, "the independent subsegment joined the subsegment its parent_id names")
	assert.Equal(t, "cache", nested[0].(map[string]any)["name"])
	assert.Equal(t, backend, inferred["name"])
	assert.Equal(t, call, inferred["parent_id"])

	summaries := func(filter string) []xraytypes.TraceSummary {
		t.Helper()
		out, err := c.GetTraceSummaries(ctx, &xray.GetTraceSummariesInput{
			StartTime: aws.Time(now.Add(-time.Minute)), EndTime: aws.Time(now.Add(time.Minute)),
			FilterExpression: aws.String(filter),
		})
		require.NoError(t, err)
		return out.TraceSummaries
	}
	ids := func(list []xraytypes.TraceSummary) []string {
		var out []string
		for _, s := range list {
			out = append(out, aws.ToString(s.Id))
		}
		return out
	}
	assert.ElementsMatch(t, []string{first, second}, ids(summaries(`service("`+frontend+`")`)))
	assert.Equal(t, []string{second}, ids(summaries(`service("`+frontend+`") AND fault`)))
	assert.Equal(t, []string{first}, ids(summaries(`service("`+frontend+`") !fault responsetime > 0.5`)))
	assert.Equal(t, []string{first}, ids(summaries(`annotation.color = "blue" AND service("`+frontend+`")`)))
	assert.Equal(t, []string{first}, ids(summaries(`annotation[hit] AND user = "alice" AND service("`+frontend+`")`)))
	assert.Equal(t, []string{first}, ids(summaries(`edge("`+frontend+`", "`+backend+`") {ok}`)))
	assert.Equal(t, []string{second}, ids(summaries(`service("`+frontend+`") {http.status = 503}`)))
	assert.Empty(t, summaries(`service("`+frontend+`") AND http.url CONTAINS "/nowhere"`))

	found := summaries(`annotation.color = "blue" AND service("` + frontend + `")`)
	require.Len(t, found, 1)
	s := found[0]
	assert.False(t, aws.ToBool(s.HasFault))
	assert.InDelta(t, 0.8, aws.ToFloat64(s.ResponseTime), 0.001)
	assert.Equal(t, "https://"+frontend+"/cart", aws.ToString(s.Http.HttpURL))
	assert.Equal(t, frontend, aws.ToString(s.EntryPoint.Name))
	require.Len(t, s.Users, 1)
	assert.Equal(t, "alice", aws.ToString(s.Users[0].UserName))
	color := s.Annotations["color"]
	require.Len(t, color, 1)
	assert.Equal(t, &xraytypes.AnnotationValueMemberStringValue{Value: "blue"}, color[0].AnnotationValue)
	size := s.Annotations["size"]
	require.Len(t, size, 1)
	assert.Equal(t, &xraytypes.AnnotationValueMemberNumberValue{Value: 3}, size[0].AnnotationValue)

	_, err = c.GetTraceSummaries(ctx, &xray.GetTraceSummariesInput{
		StartTime: aws.Time(now.Add(-time.Minute)), EndTime: aws.Time(now), FilterExpression: aws.String("responsetime >"),
	})
	requireXRayInvalid(t, err, "Invalid filter expression")
}

// TestXRay_APIGatewayStageTracing traces a REST API stage: a sampling rule
// for the stage's service name samples every request, the integration
// receives the tracing header naming its subsegment as parent, and X-Ray
// holds the stage's segment with the Lambda subsegment. A stage with tracing
// off still records a request an upstream service sampled.
func TestXRay_APIGatewayStageTracing(t *testing.T) {
	t.Parallel()
	events := make(chan map[string]any, 4)
	functionARN := apigwFunction(t, func(event map[string]any) string {
		events <- event
		return `{"statusCode": 200, "body": "traced"}`
	})
	c := apigwClient()
	apiName := uniquename.New("traced")
	api, err := c.CreateRestApi(ctx, &apigateway.CreateRestApiInput{Name: aws.String(apiName)})
	require.NoError(t, err)
	apiID := aws.ToString(api.Id)
	t.Cleanup(func() { _, _ = c.DeleteRestApi(ctx, &apigateway.DeleteRestApiInput{RestApiId: aws.String(apiID)}) })
	invocationURI := "arn:aws:apigateway:us-east-1:lambda:path/2015-03-31/functions/" + functionARN + "/invocations"
	_, err = c.PutMethod(ctx, &apigateway.PutMethodInput{
		RestApiId: aws.String(apiID), ResourceId: api.RootResourceId, HttpMethod: aws.String("GET"), AuthorizationType: aws.String("NONE"),
	})
	require.NoError(t, err)
	_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
		RestApiId: aws.String(apiID), ResourceId: api.RootResourceId, HttpMethod: aws.String("GET"),
		Type: apigwtypes.IntegrationTypeAwsProxy, IntegrationHttpMethod: aws.String("POST"), Uri: aws.String(invocationURI),
	})
	require.NoError(t, err)
	_, err = lambdaClient().AddPermission(ctx, &lambda.AddPermissionInput{
		FunctionName: aws.String(functionARN), StatementId: aws.String("apigateway"), Action: aws.String("lambda:InvokeFunction"),
		Principal: aws.String("apigateway.amazonaws.com"), SourceArn: aws.String("arn:aws:execute-api:us-east-1:123456789012:" + apiID + "/*"),
	})
	require.NoError(t, err)
	apigwDeploy(t, c, apiID, "traced", nil)
	apigwDeploy(t, c, apiID, "plain", nil)
	_, err = c.UpdateStage(ctx, &apigateway.UpdateStageInput{
		RestApiId: aws.String(apiID), StageName: aws.String("traced"),
		PatchOperations: []apigwtypes.PatchOperation{{Op: apigwtypes.OpReplace, Path: aws.String("/tracingEnabled"), Value: aws.String("true")}},
	})
	require.NoError(t, err)

	xc := xrayClient()
	ruleName := uniquename.New("stage")
	_, err = xc.CreateSamplingRule(ctx, &xray.CreateSamplingRuleInput{SamplingRule: &xraytypes.SamplingRule{
		RuleName: aws.String(ruleName), ResourceARN: aws.String("*"), Priority: aws.Int32(1), FixedRate: 1,
		ServiceName: aws.String(apiName + "/traced"), ServiceType: aws.String("AWS::APIGateway::Stage"), Host: aws.String("*"),
		HTTPMethod: aws.String("GET"), URLPath: aws.String("*"), Version: aws.Int32(1),
	}})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = xc.DeleteSamplingRule(ctx, &xray.DeleteSamplingRuleInput{RuleName: aws.String(ruleName)})
	})

	headerOf := func(event map[string]any) map[string]string {
		fields := map[string]string{}
		headers, _ := event["headers"].(map[string]any)
		value, _ := headers["X-Amzn-Trace-Id"].(string)
		for _, field := range strings.Split(value, ";") {
			k, v, _ := strings.Cut(field, "=")
			fields[k] = v
		}
		return fields
	}

	traced := apigwInvoke(t, apiID, http.MethodGet, "/traced", "", nil)
	require.Equal(t, http.StatusOK, traced.status, traced.body)
	header := headerOf(<-events)
	require.Equal(t, "1", header["Sampled"], "%v", header)
	traceID := header["Root"]
	require.Regexp(t, `^1-[0-9a-f]{8}-[0-9a-f]{24}$`, traceID)

	traces, err := xc.BatchGetTraces(ctx, &xray.BatchGetTracesInput{TraceIds: []string{traceID}})
	require.NoError(t, err)
	require.Len(t, traces.Traces, 1)
	var stage map[string]any
	for _, s := range traces.Traces[0].Segments {
		var doc map[string]any
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(s.Document)), &doc))
		if doc["origin"] == "AWS::ApiGateway::Stage" {
			stage = doc
		}
	}
	require.NotNil(t, stage, "the stage recorded its segment")
	assert.Equal(t, apiName+"/traced", stage["name"])
	assert.Equal(t, "arn:aws:apigateway:us-east-1::/restapis/"+apiID+"/stages/traced", stage["resource_arn"])
	assert.Equal(t, map[string]any{"aws:api_id": apiID, "aws:api_stage": "traced"}, stage["annotations"])
	awsBlock := stage["aws"].(map[string]any)
	assert.Equal(t, ruleName, awsBlock["xray"].(map[string]any)["sampling_rule_name"])
	assert.Equal(t, apiID, awsBlock["api_gateway"].(map[string]any)["rest_api_id"])
	subs := stage["subsegments"].([]any)
	require.Len(t, subs, 1)
	lambdaSub := subs[0].(map[string]any)
	assert.Equal(t, "Lambda", lambdaSub["name"])
	assert.Equal(t, header["Parent"], lambdaSub["id"], "the integration's header names the Lambda subsegment as parent")
	assert.Equal(t, "Invoke", lambdaSub["aws"].(map[string]any)["operation"])

	summaries, err := xc.GetTraceSummaries(ctx, &xray.GetTraceSummariesInput{
		StartTime: aws.Time(time.Now().Add(-time.Minute)), EndTime: aws.Time(time.Now().Add(time.Minute)),
		FilterExpression: aws.String(`annotation[aws:api_id] = "` + apiID + `"`),
	})
	require.NoError(t, err)
	require.Len(t, summaries.TraceSummaries, 1)
	assert.Equal(t, traceID, aws.ToString(summaries.TraceSummaries[0].Id))

	plain := apigwInvoke(t, apiID, http.MethodGet, "/plain", "", nil)
	require.Equal(t, http.StatusOK, plain.status, plain.body)
	untraced := headerOf(<-events)
	assert.Regexp(t, `^1-[0-9a-f]{8}-[0-9a-f]{24}$`, untraced["Root"], "the stage adds a tracing header to a request without one")
	assert.NotContains(t, untraced, "Sampled")
	traces, err = xc.BatchGetTraces(ctx, &xray.BatchGetTracesInput{TraceIds: []string{untraced["Root"]}})
	require.NoError(t, err)
	assert.Empty(t, traces.Traces, "a stage with tracing off records no request it was not asked to")

	upstream := fmt.Sprintf("1-%08x-%024x", time.Now().Unix(), time.Now().UnixNano())
	parent := xraySegmentID(9)
	sampled := apigwInvoke(t, apiID, http.MethodGet, "/plain", "", map[string]string{
		"X-Amzn-Trace-Id": "Root=" + upstream + ";Parent=" + parent + ";Sampled=1",
	})
	require.Equal(t, http.StatusOK, sampled.status, sampled.body)
	assert.Equal(t, upstream, headerOf(<-events)["Root"])
	traces, err = xc.BatchGetTraces(ctx, &xray.BatchGetTracesInput{TraceIds: []string{upstream}})
	require.NoError(t, err)
	require.Len(t, traces.Traces, 1, "the stage honours the upstream sampling decision")
	var joined map[string]any
	for _, s := range traces.Traces[0].Segments {
		var doc map[string]any
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(s.Document)), &doc))
		if doc["origin"] == "AWS::ApiGateway::Stage" {
			joined = doc
		}
	}
	require.NotNil(t, joined)
	assert.Equal(t, parent, joined["parent_id"])
	assert.Nil(t, joined["aws"].(map[string]any)["xray"], "no rule made the decision")
	for _, s := range traces.Traces[0].Segments {
		assert.NotContains(t, aws.ToString(s.Document), `"origin":"AWS::Lambda`,
			"a PassThrough function records nothing, even for a sampled request")
	}
}

// TestXRay_LambdaActiveTracing covers a function with Active tracing: it
// joins a sampled caller's trace with its AWS::Lambda and
// AWS::Lambda::Function segments, hands its code the function segment as
// parent, records nothing for a caller that decided not to sample, and
// samples a request that carries no decision.
func TestXRay_LambdaActiveTracing(t *testing.T) {
	t.Parallel()
	headers := make(chan string, 4)
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	require.NoError(t, err)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers <- r.Header.Get("X-Amzn-Trace-Id")
		_, _ = io.WriteString(w, `{"ok": true}`)
	})}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })

	lc := lambdaClient()
	name := uniquename.New("traced-fn")
	created, err := lc.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName:  aws.String(name),
		Role:          aws.String(lambdaRole(t, "xray:PutTraceSegments", "xray:PutTelemetryRecords")),
		PackageType:   lambdatypes.PackageTypeImage,
		Code:          &lambdatypes.FunctionCode{ImageUri: aws.String(lambdaHandlerImageName)},
		Architectures: nativeLambdaArchitectures(),
		Timeout:       aws.Int32(30),
		TracingConfig: &lambdatypes.TracingConfig{Mode: lambdatypes.TracingModeActive},
		Environment: &lambdatypes.Environment{Variables: map[string]string{
			"INVOCATION_CALLBACK_URL": fmt.Sprintf("http://host.docker.internal:%d/invoke", ln.Addr().(*net.TCPAddr).Port),
		}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = lc.DeleteFunction(ctx, &lambda.DeleteFunctionInput{FunctionName: aws.String(name)}) })
	require.NoError(t, lambda.NewFunctionActiveV2Waiter(lc, func(o *lambda.FunctionActiveV2WaiterOptions) {
		o.MinDelay, o.MaxDelay = waiterMinDelay, waiterMaxDelay
	}).Wait(ctx, &lambda.GetFunctionInput{FunctionName: aws.String(name)}, 2*time.Minute))
	assert.Equal(t, lambdatypes.TracingModeActive, created.TracingConfig.Mode)

	fieldsOf := func(header string) map[string]string {
		fields := map[string]string{}
		for _, field := range strings.Split(header, ";") {
			k, v, _ := strings.Cut(field, "=")
			fields[k] = v
		}
		return fields
	}
	invoke := func(traceHeader string) map[string]string {
		t.Helper()
		var options []func(*lambda.Options)
		if traceHeader != "" {
			options = append(options, func(o *lambda.Options) {
				o.APIOptions = append(o.APIOptions, smithyhttp.SetHeaderValue("X-Amzn-Trace-Id", traceHeader))
			})
		}
		out, err := lc.Invoke(ctx, &lambda.InvokeInput{FunctionName: aws.String(name), Payload: []byte(`{}`)}, options...)
		require.NoError(t, err)
		require.Nil(t, out.FunctionError, string(out.Payload))
		return fieldsOf(<-headers)
	}
	segmentsOf := func(traceID string) map[string]map[string]any {
		t.Helper()
		traces, err := xrayClient().BatchGetTraces(ctx, &xray.BatchGetTracesInput{TraceIds: []string{traceID}})
		require.NoError(t, err)
		byOrigin := map[string]map[string]any{}
		for _, trace := range traces.Traces {
			for _, s := range trace.Segments {
				var doc map[string]any
				require.NoError(t, json.Unmarshal([]byte(aws.ToString(s.Document)), &doc))
				origin, _ := doc["origin"].(string)
				byOrigin[origin] = doc
			}
		}
		return byOrigin
	}

	root := fmt.Sprintf("1-%08x-%024x", time.Now().Unix(), time.Now().UnixNano())
	caller := xraySegmentID(1)
	runtime := invoke("Root=" + root + ";Parent=" + caller + ";Sampled=1")
	assert.Equal(t, root, runtime["Root"], "the function joins the caller's trace")
	assert.Equal(t, "1", runtime["Sampled"])
	segments := segmentsOf(root)
	service, function := segments["AWS::Lambda"], segments["AWS::Lambda::Function"]
	require.NotNil(t, service, "%v", segments)
	require.NotNil(t, function, "%v", segments)
	assert.Equal(t, name, service["name"])
	assert.Equal(t, name, function["name"])
	assert.Equal(t, caller, service["parent_id"], "the service segment hangs under the caller's")
	assert.Equal(t, service["id"], function["parent_id"])
	assert.Equal(t, function["id"], runtime["Parent"], "the function's code records under the function segment")
	subs, _ := function["subsegments"].([]any)
	require.Len(t, subs, 1, "the first invocation initialises the environment")
	assert.Equal(t, "Init", subs[0].(map[string]any)["name"])

	declined := fmt.Sprintf("1-%08x-%024x", time.Now().Unix(), time.Now().UnixNano()+1)
	runtime = invoke("Root=" + declined + ";Parent=" + caller + ";Sampled=0")
	assert.Equal(t, "0", runtime["Sampled"])
	assert.Empty(t, segmentsOf(declined), "the caller's decision not to sample wins")

	runtime = invoke("")
	assert.Regexp(t, `^1-[0-9a-f]{8}-[0-9a-f]{24}$`, runtime["Root"])
	assert.Equal(t, "1", runtime["Sampled"], "the second's first undecided request takes the reservoir")
	segments = segmentsOf(runtime["Root"])
	require.NotNil(t, segments["AWS::Lambda"])
	assert.NotContains(t, segments["AWS::Lambda"], "parent_id", "a request without a caller starts the trace")
	assert.NotContains(t, segments["AWS::Lambda::Function"], "subsegments", "a warm environment has no Init")

	summaries, err := xrayClient().GetTraceSummaries(ctx, &xray.GetTraceSummariesInput{
		StartTime: aws.Time(time.Now().Add(-time.Minute)), EndTime: aws.Time(time.Now().Add(time.Minute)),
		FilterExpression: aws.String(`service(id(name: "` + name + `", type: "AWS::Lambda::Function"))`),
	})
	require.NoError(t, err)
	assert.Len(t, summaries.TraceSummaries, 2)
}
