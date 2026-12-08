# AWS Behavioral Patterns

This registry lists the asynchronous / background / dispatch patterns the AWS
simulator implements. Every persistent background evaluator, listener, or
fan-out dispatch path must be classified here, and each entry must point to a
behavioral test that proves the pattern end-to-end through a canonical SDK
client.

The `scripts/check-behavioral-coverage.sh` pre-commit check enforces that:

1. Every registry row uses an allowed classification and has existing source
   and test files.
2. Every `simulator-aws/sdk-tests/*behavioral*_test.go` file is registered.
3. Every persistent background loop or listener in `simulator-aws/*.go` —
   whether it launches a raw `go func()` goroutine or hands its loop to the
   server-owned `StartBackground` worker lifecycle — is either registered or
   explicitly marked out-of-scope. The scan covers the whole tree on every
   run, so a worker stays registered across refactors of its launch shape.

Allowed classifications:

- `background-evaluator` — periodic loop that re-evaluates cloud state and
  applies side effects (alarms, scaling, scheduling).
- `listener` — long-running network listener that clients reach directly
  (DNS server, runtime sidecar, proxy listener).
- `dispatch` — synchronous or asynchronous fan-out of an event to downstream
  targets (SNS fan-out, S3 notification, DLQ redrive, metric-filter on ingest).
- `audit` — cross-cutting behavioral assertions that do not map to a single
  background pattern (e.g., idempotency, error-code fidelity). Source may be a
  directory.

| Pattern | Classification | Source file | Behavioral test file |
| ------- | -------------- | ----------- | -------------------- |
| `cloudwatch-alarm-evaluator` | background-evaluator | `simulator-aws/cloudwatch_alarm_evaluator.go` | `simulator-aws/sdk-tests/behavioral_gate_test.go` |
| `application-autoscaling-evaluator` | background-evaluator | `simulator-aws/application_autoscaling_eval.go` | `simulator-aws/sdk-tests/behavioral_gate_test.go` |
| `eventbridge-scheduler-firing` | background-evaluator | `simulator-aws/scheduler_firing.go` | `simulator-aws/sdk-tests/scheduler_test.go` |
| `route53-dns-server` | listener | `simulator-aws/route53_dns.go` | `simulator-aws/sdk-tests/behavioral_gate_test.go` |
| `route53-health` | background-evaluator | `simulator-aws/route53_health.go` | `simulator-aws/sdk-tests/route53_dns_test.go` |
| `cloudwatch-logs-metric-filter` | dispatch | `simulator-aws/cloudwatch_logs_ops.go` | `simulator-aws/sdk-tests/behavioral_gate_test.go` |
| `cloudwatch-anomaly-model` | background-evaluator | `simulator-aws/cloudwatch_anomaly_model.go` | `simulator-aws/sdk-tests/cloudwatch_anomaly_test.go` |
| `aws-usage-metrics` | background-evaluator | `simulator-aws/aws_usage_metrics.go` | `simulator-aws/sdk-tests/servicequotas_test.go` |
| `rds-performance-insights` | background-evaluator | `simulator-aws/rds_performance_insights.go` | `simulator-aws/sdk-tests/rds_performance_insights_test.go` |
| `cloudwatch-logs-anomaly` | background-evaluator | `simulator-aws/cloudwatch_logs_anomaly.go` | `simulator-aws/sdk-tests/cloudwatch_logs_anomaly_test.go` |
| `cloudwatch-logs-scheduled-runs` | background-evaluator | `simulator-aws/cloudwatch_logs_scheduled_runs.go` | `simulator-aws/sdk-tests/cloudwatch_logs_anomaly_test.go` |
| `cloudwatch-logs-import` | background-evaluator | `simulator-aws/cloudwatch_logs_import.go` | `simulator-aws/sdk-tests/cloudwatch_logs_anomaly_test.go` |
| `sqs-dead-letter-redrive` | dispatch | `simulator-aws/sqs.go` | `simulator-aws/sdk-tests/behavioral_gate_test.go` |
| `sns-topic-fanout` | dispatch | `simulator-aws/sns.go` | `simulator-aws/sdk-tests/cloudwatch_alarm_sns_sqs_process_test.go` |
| `dynamodb-ttl-sweeper` | background-evaluator | `simulator-aws/dynamodb_ttl.go` | `simulator-aws/sdk-tests/behavioral_gate_test.go` |
| `lambda-runtime-sidecar` | listener | `simulator-aws/lambda_runtime.go` | `simulator-aws/sdk-tests/lambda_test.go` |
| `lambda-event-source-runtime` | background-evaluator | `simulator-aws/lambda_event_source_runtime.go` | `simulator-aws/sdk-tests/lambda_sqs_event_source_runtime_test.go` |
| `elbv2-target-health-checker` | background-evaluator | `simulator-aws/elbv2_target_health.go` | `simulator-aws/sdk-tests/elbv2_test.go` |
| `ecs-stopped-task-sweeper` | background-evaluator | `simulator-aws/ecs.go` | `simulator-aws/sdk-tests/ecs_task_retention_test.go` |
| `elasticache-replication` | listener | `simulator-aws/elasticache_replication.go` | `simulator-aws/sdk-tests/elasticache_serverless_migration_test.go` |
| `rds-aurora` | listener | `simulator-aws/rds_aurora.go` | `simulator-aws/sdk-tests/rds_aurora_test.go` |
| `s3-replication-metrics` | background-evaluator | `simulator-aws/s3_replication_metrics.go` | `simulator-aws/sdk-tests/s3_replication_test.go` |
| `store-sweep` | background-evaluator | `simulator-aws/store_sweep.go` | `simulator-aws/sdk-tests/ecs_task_role_credentials_test.go` |
| `behavioral-audit-misc` | audit | `simulator-aws` | `simulator-aws/sdk-tests/behavioral_audit_test.go` |
