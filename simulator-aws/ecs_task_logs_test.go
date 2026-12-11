package main

import (
	"errors"
	"testing"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
)

func awslogsTaskDefinition(logGroup, streamPrefix string) ECSTaskDefinition {
	return ECSTaskDefinition{
		ContainerDefinitions: []ECSContainerDefinition{{
			Name: "app",
			LogConfiguration: &ECSLogConfiguration{
				LogDriver: "awslogs",
				Options: map[string]string{
					"awslogs-group":         logGroup,
					"awslogs-stream-prefix": streamPrefix,
					"awslogs-create-group":  "true",
				},
			},
		}},
	}
}

func resetCloudWatchLogStoresForTest() {
	// Let earlier background work finish before replacing its stores.
	bg.Await()
	cwLogGroups = sim.MakeStore[CWLogGroup](nil, "cw_log_groups")
	cwLogStreams = sim.MakeStore[CWLogStream](nil, "cw_log_streams")
	cwLogEvents = cwNewLogEvents(nil)
	cwSequences = sim.MakeStore[int64](nil, "cw_sequences")
	cwMetricFilters = sim.MakeStore[CWMetricFilter](nil, "cw_metric_filters")
	cwMetrics = newCWMetricStore(nil)
	cwMetricStreams = sim.MakeStore[CWMetricStream](nil, "cw_metric_streams")
	cwTransformers = sim.MakeStore[CWTransformer](nil, "cw_transformers")
	cwLogAnomalyModels = sim.MakeStore[CWLogAnomalyModel](nil, "cw_log_anomaly_models")
	cwLogAnomalies = sim.MakeStore[CWLogAnomaly](nil, "cw_log_anomalies")
	cwDataSourceSchemas = sim.MakeStore[CWDataSourceSchema](nil, "cw_data_source_schemas")
	cwAccountPolicies = sim.MakeStore[CWAccountPolicy](nil, "cw_account_policies")
	cwQueryDefinitions = sim.MakeStore[CWQueryDefinition](nil, "cw_query_definitions")
	cwResourcePolicies = sim.MakeStore[CWResourcePolicy](nil, "cw_resource_policies")
	cwDestinations = sim.MakeStore[CWDestination](nil, "cw_destinations")
	cwDeliveries = sim.MakeStore[CWDelivery](nil, "cw_deliveries")
	cwDeliverySources = sim.MakeStore[CWDeliverySource](nil, "cw_delivery_sources")
	cwDeliveryDests = sim.MakeStore[CWDeliveryDestination](nil, "cw_delivery_destinations")
	cwLogAnomalyDetectors = sim.MakeStore[CWLogAnomalyDetector](nil, "cw_log_anomaly_detectors")
	cwIndexPolicies = sim.MakeStore[CWIndexPolicy](nil, "cw_index_policies")
	cwIntegrations = sim.MakeStore[CWIntegration](nil, "cw_integrations")
	cwLookupTables = sim.MakeStore[CWLookupTable](nil, "cw_lookup_tables")
	cwScheduledQ = sim.MakeStore[CWScheduledQuery](nil, "cw_scheduled_queries")
	cwImportTasks = sim.MakeStore[CWImportTask](nil, "cw_import_tasks")
	cwS3TableSources = sim.MakeStore[CWS3TableSource](nil, "cw_s3_table_sources")
	cwBearerTokenAuth = sim.MakeStore[bool](nil, "cw_bearer_token_auth")
	cwFieldIndexStates = sim.MakeStore[CWFieldIndexState](nil, "cw_field_index_states")
	cwExportTasks = sim.MakeStore[CWExportTask](nil, "cw_export_tasks")
	cwDataProtection = sim.MakeStore[CWDataProtectionPolicy](nil, "cw_data_protection")
	cwScheduledQueryRuns = sim.MakeStore[CWScheduledQueryRun](nil, "cw_scheduled_query_runs")
	cwSubscriptionFilters = sim.MakeStore[CWSubscriptionFilter](nil, "cw_subscription_filters")
	cwStorageTierPolicies = sim.MakeStore[CWStorageTierPolicy](nil, "cw_storage_tier_policies")
	cwSyslogConfigurations = sim.MakeStore[CWSyslogConfiguration](nil, "cw_syslog_configurations")
}

// A service task never exits, so DescribeLogStreams is the only way to tell a
// writing task from a silent one; the sink must advance the stream record.
func TestECSTaskLogSinkAdvancesLogStreamIngestionState(t *testing.T) {
	resetCloudWatchLogStoresForTest()

	const (
		logGroup = "/edd-dev/control-plane"
		taskID   = "0af1c2d3e4f5"
	)
	sink, err := ecsTaskCloudWatchSink(awslogsTaskDefinition(logGroup, "app"), taskID)
	if err != nil {
		t.Fatal(err)
	}
	key := cwEventsKey(logGroup, "app/app/"+taskID)
	created, ok := cwLogStreams.Get(key)
	if !ok {
		t.Fatal("awslogs configuration did not create the task's log stream")
	}
	// Amazon ECS never seeds a task's stream.
	if seeded, _ := cwStreamEvents(key); len(seeded) != 0 {
		t.Fatalf("log stream holds %d events before the container wrote anything: %+v", len(seeded), seeded)
	}
	if created.FirstEventTimestamp != 0 || created.LastEventTimestamp != 0 {
		t.Fatalf("stream reports event timestamps (%d, %d) with no events", created.FirstEventTimestamp, created.LastEventTimestamp)
	}

	sink.For("app").WriteLog(sim.LogLine{Stream: "stdout", Text: "listening on :3000"})
	sink.For("app").WriteLog(sim.LogLine{Stream: "stderr", Text: "OAuthCallbackError"})

	events, _ := cwStreamEvents(key)
	if len(events) != 2 {
		t.Fatalf("log stream holds %d events, want exactly the two workload lines", len(events))
	}
	if events[0].Message != "listening on :3000" {
		t.Fatalf("first event message = %q, want the workload's first line", events[0].Message)
	}
	last := events[len(events)-1]
	if last.Message != "OAuthCallbackError" {
		t.Fatalf("last event message = %q, want the workload's stderr line", last.Message)
	}

	stream, ok := cwLogStreams.Get(key)
	if !ok {
		t.Fatal("log stream disappeared after the workload wrote to it")
	}
	if stream.FirstEventTimestamp != events[0].Timestamp {
		t.Errorf("stream FirstEventTimestamp = %d, want the first workload line's timestamp %d",
			stream.FirstEventTimestamp, events[0].Timestamp)
	}
	if stream.LastEventTimestamp != last.Timestamp {
		t.Errorf("stream LastEventTimestamp = %d, want the last ingested event's timestamp %d",
			stream.LastEventTimestamp, last.Timestamp)
	}
	if stream.LastIngestionTime != last.IngestionTime {
		t.Errorf("stream LastIngestionTime = %d, want the last ingestion time %d",
			stream.LastIngestionTime, last.IngestionTime)
	}
	if stream.UploadSequenceToken == created.UploadSequenceToken {
		t.Errorf("stream UploadSequenceToken = %q, want a token issued by the workload's ingestion",
			stream.UploadSequenceToken)
	}
}

// A filter that only saw PutLogEvents would never fire for awslogs output.
func TestECSTaskLogSinkFiresLogGroupMetricFilters(t *testing.T) {
	resetCloudWatchLogStoresForTest()

	const (
		logGroup = "/edd-dev/control-plane"
		taskID   = "9bc8a7d6e5f4"
	)
	cwMetricFilters.Put("control-plane-errors", CWMetricFilter{
		FilterName:    "control-plane-errors",
		FilterPattern: "OAuthCallbackError",
		LogGroupName:  logGroup,
		MetricTransformations: []CWMetricTransformation{{
			MetricName:      "ControlPlaneErrors",
			MetricNamespace: "EDD/Dev",
			MetricValue:     "1",
		}},
	})

	sink, err := ecsTaskCloudWatchSink(awslogsTaskDefinition(logGroup, "app"), taskID)
	if err != nil {
		t.Fatal(err)
	}
	sink.For("app").WriteLog(sim.LogLine{Stream: "stderr", Text: "OAuthCallbackError: state cookie missing"})

	data, ok := cwMetrics.Get(metricsKey("EDD/Dev", "ControlPlaneErrors", nil))
	if !ok || len(data) != 1 {
		t.Fatalf("metric filter published %d datapoints for the container's stderr line, want 1", len(data))
	}
	if data[0].Value != 1 {
		t.Errorf("metric datum value = %v, want 1", data[0].Value)
	}
}

func TestECSTaskLogSinkCreatesLogGroupOnlyWhenAsked(t *testing.T) {
	resetCloudWatchLogStoresForTest()
	const logGroup = "/ecs/not-created"
	td := awslogsTaskDefinition(logGroup, "app")
	delete(td.ContainerDefinitions[0].LogConfiguration.Options, "awslogs-create-group")

	_, err := ecsTaskCloudWatchSink(td, "1a2b3c")
	var resourceErr *ecsResourceInitializationError
	if !errors.As(err, &resourceErr) {
		t.Fatalf("a missing log group without awslogs-create-group returned %v, want a ResourceInitializationError", err)
	}
	if _, ok := cwLogGroups.Get(logGroup); ok {
		t.Fatal("the awslogs driver created a log group awslogs-create-group did not ask for")
	}

	cwLogGroups.Put(logGroup, CWLogGroup{LogGroupName: logGroup, Arn: cwLogGroupArn(logGroup)})
	if _, err := ecsTaskCloudWatchSink(td, "1a2b3c"); err != nil {
		t.Fatalf("an existing log group refused the task: %v", err)
	}
	if _, ok := cwLogStreams.Get(cwEventsKey(logGroup, "app/app/1a2b3c")); !ok {
		t.Fatal("the task's log stream was not created in the existing group")
	}
}
