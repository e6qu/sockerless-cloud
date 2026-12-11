package azure_sdk_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appcontainers/armappcontainers/v3"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An event-driven job starts executions from its azure-queue rule on its
// polling interval: one per queueLength messages, less the executions already
// running, and no more than maxExecutions running in all.
func TestSDK_ContainerAppsJobs_EventJobStartsExecutionsForItsQueue(t *testing.T) {
	t.Parallel()
	rg, name := uniquename.New("sdk-aca-event-rg"), uniquename.New("acaevent")
	ensureRG(t, rg)
	account := uniquename.Alnum("acaevent")
	key := storageAccountPrimaryKey(account)
	require.NotEmpty(t, key)
	queues := queueSDKService(t, account)
	_, err := queues.CreateQueue(ctx, "work", nil)
	require.NoError(t, err)
	queue := queues.NewQueueClient("work")

	client, err := armappcontainers.NewJobsClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	poller, err := client.BeginCreateOrUpdate(ctx, rg, name, armappcontainers.Job{
		Location: to.Ptr("eastus"),
		Properties: &armappcontainers.JobProperties{
			EnvironmentID: to.Ptr(acaLogsEnvironmentID(t)),
			Configuration: &armappcontainers.JobConfiguration{
				TriggerType:    to.Ptr(armappcontainers.TriggerTypeEvent),
				ReplicaTimeout: to.Ptr[int32](600),
				Secrets: []*armappcontainers.Secret{{
					Name:  to.Ptr("queue-connection"),
					Value: to.Ptr("DefaultEndpointsProtocol=https;AccountName=" + account + ";AccountKey=" + key + ";EndpointSuffix=core.windows.net"),
				}},
				EventTriggerConfig: &armappcontainers.JobConfigurationEventTriggerConfig{
					Parallelism:            to.Ptr[int32](1),
					ReplicaCompletionCount: to.Ptr[int32](1),
					Scale: &armappcontainers.JobScale{
						PollingInterval: to.Ptr[int32](1),
						MinExecutions:   to.Ptr[int32](0),
						MaxExecutions:   to.Ptr[int32](4),
						Rules: []*armappcontainers.JobScaleRule{{
							Name:     to.Ptr("queue"),
							Type:     to.Ptr("azure-queue"),
							Metadata: map[string]any{"accountName": account, "queueName": "work", "queueLength": "1"},
							Auth:     []*armappcontainers.ScaleRuleAuth{{SecretRef: to.Ptr("queue-connection"), TriggerParameter: to.Ptr("connection")}},
						}},
					},
				},
			},
			Template: &armappcontainers.JobTemplate{
				Containers: []*armappcontainers.Container{{
					Name:    to.Ptr("worker"),
					Image:   to.Ptr("mirror.gcr.io/library/alpine:latest"),
					Command: []*string{to.Ptr("sleep"), to.Ptr("600")},
				}},
			},
		},
	}, nil)
	require.NoError(t, err)
	created, err := poller.PollUntilDone(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		if del, err := client.BeginDelete(ctx, rg, name, nil); err == nil {
			_, _ = del.PollUntilDone(ctx, nil)
		}
	})
	scale := created.Properties.Configuration.EventTriggerConfig.Scale
	require.NotNil(t, scale)
	assert.Equal(t, int32(4), *scale.MaxExecutions)
	require.Len(t, scale.Rules, 1)
	assert.Equal(t, "azure-queue", *scale.Rules[0].Type)
	assert.Equal(t, map[string]any{"accountName": account, "queueName": "work", "queueLength": "1"}, scale.Rules[0].Metadata)

	executions, err := armappcontainers.NewJobsExecutionsClient(subscriptionID, &clientCredential{}, clientOpts())
	require.NoError(t, err)
	running := func() int {
		count := 0
		pager := executions.NewListPager(rg, name, nil)
		for pager.More() {
			page, err := pager.NextPage(ctx)
			require.NoError(t, err)
			for _, e := range page.Value {
				if e.Properties != nil && e.Properties.Status != nil && *e.Properties.Status == armappcontainers.JobExecutionRunningStateRunning {
					count++
				}
			}
		}
		return count
	}
	assert.Zero(t, running(), "an empty queue starts no execution")

	enqueue := func(n int) {
		for i := range n {
			_, err := queue.EnqueueMessage(ctx, "message "+strconv.Itoa(i), nil)
			require.NoError(t, err)
		}
	}
	enqueue(3)
	// Container Apps reports what the rule started only through the execution
	// list, which the job changes on its polling interval.
	require.Eventually(t, func() bool { return running() == 3 }, 2*time.Minute, time.Second,
		"three messages at one per execution start three executions")
	enqueue(2)
	require.Eventually(t, func() bool { return running() == 4 }, 2*time.Minute, time.Second,
		"five messages ask for five executions, held to four, of which three already run")
}
