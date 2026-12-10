package aws_sdk_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/stretchr/testify/require"
)

func registerECSServiceDeploymentTask(
	t *testing.T,
	client *ecs.Client,
	family string,
	command []string,
) string {
	t.Helper()
	output, err := client.RegisterTaskDefinition(ctx, &ecs.RegisterTaskDefinitionInput{
		Family: aws.String(family),
		ContainerDefinitions: []ecstypes.ContainerDefinition{{
			StopTimeout: aws.Int32(2),
			Name:        aws.String("app"),
			Image:       aws.String(containerCommandImage),
			Command:     command,
			Essential:   aws.Bool(true),
		}},
	})
	require.NoError(t, err)
	return aws.ToString(output.TaskDefinition.TaskDefinitionArn)
}

func waitForECSServiceTaskDefinition(
	t *testing.T,
	client *ecs.Client,
	cluster, serviceName, taskDefinition string,
) ecstypes.Service {
	t.Helper()
	// ServicesStable (one deployment at the desired count) holds before a rollback
	// begins as well as after it ends, so also require the expected task definition
	// and a COMPLETED rollout.
	out, err := ecs.NewServicesStableWaiter(client, func(o *ecs.ServicesStableWaiterOptions) {
		o.MinDelay = waiterMinDelay
		o.MaxDelay = waiterMaxDelay
		o.Retryable = func(_ context.Context, _ *ecs.DescribeServicesInput, out *ecs.DescribeServicesOutput, err error) (bool, error) {
			if err != nil {
				return false, err
			}
			if len(out.Services) != 1 {
				return false, fmt.Errorf("DescribeServices returned %d services", len(out.Services))
			}
			service := out.Services[0]
			return aws.ToString(service.TaskDefinition) != taskDefinition ||
				service.RunningCount != service.DesiredCount || service.PendingCount != 0 ||
				len(service.Deployments) != 1 ||
				service.Deployments[0].RolloutState != ecstypes.DeploymentRolloutStateCompleted, nil
		}
	}).WaitForOutput(ctx, &ecs.DescribeServicesInput{
		Cluster: aws.String(cluster), Services: []string{serviceName},
	}, 30*time.Second)
	if err != nil {
		last, describeErr := client.DescribeServices(ctx, &ecs.DescribeServicesInput{
			Cluster: aws.String(cluster), Services: []string{serviceName},
		})
		require.NoError(t, describeErr)
		require.Len(t, last.Services, 1)
		require.NoError(t, err, "service %s never settled on task definition %s: %s",
			serviceName, taskDefinition, describeECSService(last.Services[0]))
	}
	return out.Services[0]
}

func describeECSService(service ecstypes.Service) string {
	rollout := "none"
	if len(service.Deployments) > 0 {
		rollout = string(service.Deployments[0].RolloutState)
		if reason := aws.ToString(service.Deployments[0].RolloutStateReason); reason != "" {
			rollout += " (" + reason + ")"
		}
	}
	return fmt.Sprintf("task definition %s, running %d of %d desired, %d pending, rollout %s; events %v",
		aws.ToString(service.TaskDefinition), service.RunningCount, service.DesiredCount,
		service.PendingCount, rollout, serviceEventMessages(service))
}

func createRollbackTestService(
	t *testing.T,
	client *ecs.Client,
	cluster, serviceName, family string,
) string {
	t.Helper()
	_, err := client.CreateCluster(ctx, &ecs.CreateClusterInput{ClusterName: aws.String(cluster)})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = client.DeleteService(ctx, &ecs.DeleteServiceInput{
			Cluster: aws.String(cluster), Service: aws.String(serviceName), Force: aws.Bool(true),
		})
		_, _ = client.DeleteCluster(ctx, &ecs.DeleteClusterInput{Cluster: aws.String(cluster)})
	})
	stable := registerECSServiceDeploymentTask(t, client, family, []string{"hold"})
	_, err = client.CreateService(ctx, &ecs.CreateServiceInput{
		Cluster:        aws.String(cluster),
		ServiceName:    aws.String(serviceName),
		TaskDefinition: aws.String(stable),
		DesiredCount:   aws.Int32(1),
	})
	require.NoError(t, err)
	waitForECSServiceTaskDefinition(t, client, cluster, serviceName, stable)
	return stable
}

func serviceEventsContain(service ecstypes.Service, fragment string) bool {
	for _, event := range service.Events {
		if strings.Contains(aws.ToString(event.Message), fragment) {
			return true
		}
	}
	return false
}

// serviceEventCount counts the service events carrying fragment. The store
// write that marks the rollout COMPLETED also writes the rollback completion
// event, so exactly one exists and no client can see the rollout completed
// without it.
func serviceEventCount(service ecstypes.Service, fragment string) int {
	count := 0
	for _, event := range service.Events {
		if strings.Contains(aws.ToString(event.Message), fragment) {
			count++
		}
	}
	return count
}

func serviceEventMessages(service ecstypes.Service) []string {
	messages := make([]string, 0, len(service.Events))
	for _, event := range service.Events {
		messages = append(messages, aws.ToString(event.Message))
	}
	return messages
}

// TestECS_ServiceDeploymentCircuitBreakerRollsBack expects real task failures
// to feed the persisted failure counter and restore the last completed task
// definition at the threshold.
func TestECS_ServiceDeploymentCircuitBreakerRollsBack(t *testing.T) {
	t.Parallel()
	client := ecsClient()
	const (
		cluster     = "circuit-breaker-cluster"
		serviceName = "circuit-breaker-service"
		family      = "circuit-breaker-task"
	)
	stable := createRollbackTestService(t, client, cluster, serviceName, family)
	failing := registerECSServiceDeploymentTask(t, client, family, []string{"not-a-supported-command"})

	_, err := client.UpdateService(ctx, &ecs.UpdateServiceInput{
		Cluster:        aws.String(cluster),
		Service:        aws.String(serviceName),
		TaskDefinition: aws.String(failing),
		DeploymentConfiguration: &ecstypes.DeploymentConfiguration{
			DeploymentCircuitBreaker: &ecstypes.DeploymentCircuitBreaker{
				Enable:   true,
				Rollback: true,
				ThresholdConfiguration: &ecstypes.ThresholdConfiguration{
					Type:  ecstypes.ThresholdTypeCount,
					Value: 1,
				},
			},
		},
	})
	require.NoError(t, err)

	rolledBack := waitForECSServiceTaskDefinition(t, client, cluster, serviceName, stable)
	require.True(t, serviceEventsContain(rolledBack, "was unable to place a task"))
	require.True(t, serviceEventsContain(rolledBack, "began rolling back"))
	require.Equal(t, 1, serviceEventCount(rolledBack, "deployment rollback completed"),
		"the rollback completion event must be written exactly once, by the write "+
			"that publishes the rollout as COMPLETED: %v", serviceEventMessages(rolledBack))
	// Amazon ECS drops the drained FAILED deployment, so the SDK's own
	// ServicesStable waiter succeeds on the rolled-back service.
	require.Len(t, rolledBack.Deployments, 1)
	require.Equal(t, stable, aws.ToString(rolledBack.Deployments[0].TaskDefinition))
	require.NoError(t, ecs.NewServicesStableWaiter(client, func(o *ecs.ServicesStableWaiterOptions) {
		o.MinDelay = waiterMinDelay
		o.MaxDelay = waiterMaxDelay
	}).Wait(ctx, &ecs.DescribeServicesInput{
		Cluster: aws.String(cluster), Services: []string{serviceName},
	}, 30*time.Second))
}

// TestECS_ServiceDeploymentCloudWatchAlarmRollsBack expects the scheduler to
// read the CloudWatch alarm's state and roll the deployment back through the
// same state machine.
func TestECS_ServiceDeploymentCloudWatchAlarmRollsBack(t *testing.T) {
	t.Parallel()
	client := ecsClient()
	cloudWatch := cloudwatchClient()
	const (
		cluster     = "alarm-rollback-cluster"
		serviceName = "alarm-rollback-service"
		family      = "alarm-rollback-task"
		alarmName   = "alarm-rollback-deployment"
	)
	stable := createRollbackTestService(t, client, cluster, serviceName, family)
	next := registerECSServiceDeploymentTask(t, client, family, []string{"hold"})

	_, err := cloudWatch.PutMetricAlarm(ctx, &cloudwatch.PutMetricAlarmInput{
		AlarmName:          aws.String(alarmName),
		Namespace:          aws.String("Sockerless/ECSDeployment"),
		MetricName:         aws.String("DeploymentFailure"),
		ComparisonOperator: cwtypes.ComparisonOperatorGreaterThanThreshold,
		EvaluationPeriods:  aws.Int32(1),
		Period:             aws.Int32(60),
		Statistic:          cwtypes.StatisticSum,
		Threshold:          aws.Float64(0),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = cloudWatch.DeleteAlarms(ctx, &cloudwatch.DeleteAlarmsInput{
			AlarmNames: []string{alarmName},
		})
	})
	_, err = cloudWatch.PutMetricData(ctx, &cloudwatch.PutMetricDataInput{
		Namespace: aws.String("Sockerless/ECSDeployment"),
		MetricData: []cwtypes.MetricDatum{{
			MetricName: aws.String("DeploymentFailure"), Value: aws.Float64(1), Timestamp: aws.Time(completedMinute()),
		}},
	})
	require.NoError(t, err)

	_, err = client.UpdateService(ctx, &ecs.UpdateServiceInput{
		Cluster:        aws.String(cluster),
		Service:        aws.String(serviceName),
		TaskDefinition: aws.String(next),
		DeploymentConfiguration: &ecstypes.DeploymentConfiguration{
			Alarms: &ecstypes.DeploymentAlarms{
				AlarmNames: []string{alarmName},
				Enable:     true,
				Rollback:   true,
			},
		},
	})
	require.NoError(t, err)

	rolledBack := waitForECSServiceTaskDefinition(t, client, cluster, serviceName, stable)
	require.Truef(t, serviceEventsContain(rolledBack, "entered the ALARM state"),
		"service events: %#v", serviceEventMessages(rolledBack))
	require.Truef(t, serviceEventsContain(rolledBack, "began rolling back"),
		"service events: %#v", serviceEventMessages(rolledBack))
}
