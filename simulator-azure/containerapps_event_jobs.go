package main

import (
	"context"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/cron"
)

// An event-driven job evaluates its scale rules every pollingInterval as a
// KEDA ScaledJob with the default scaling strategy and the max calculation over
// several scalers (app-containerapps-jobs.md.gz, keda-scaledjob-spec.md.gz,
// keda-scaledjob-metrics.go.gz, keda-scale-jobs.go.gz):
//
//   - Each active rule (length above its activation threshold) asks for
//     length / target executions, held to maxExecutions; the rule with the
//     longest queue decides.
//   - Below minExecutions running executions, the job starts the shortfall.
//   - Otherwise it starts the lesser of the queue length and the asked-for
//     count minus the executions running beyond the minimum.
const (
	acaJobDefaultMaxExecutions = 100
	acaAzureQueueScaler        = "azure-queue"
)

func startACAEventJobs(srv *sim.Server, jobs sim.Store[ContainerAppJob], executions sim.Store[JobExecution]) {
	records := sim.MakeStore[cron.Record](srv.DB(), "aca_event_job_polls")
	cron.NewTicker(records, func() []cron.Entry { return acaEventJobEntries(jobs, executions) }).
		Start(srv, "Container Apps event-driven jobs", time.Second)
}

func acaEventJobScale(job ContainerAppJob) *JobScale {
	config := job.Properties.Configuration
	if config == nil || !strings.EqualFold(config.TriggerType, "Event") || config.EventTrigger == nil {
		return nil
	}
	return config.EventTrigger.Scale
}

func acaEventJobEntries(jobs sim.Store[ContainerAppJob], executions sim.Store[JobExecution]) []cron.Entry {
	var entries []cron.Entry
	for _, job := range jobs.List() {
		scale := acaEventJobScale(job)
		if scale == nil || job.Properties.ProvisioningState != "Succeeded" {
			continue
		}
		interval := acaDefaultPollingSeconds * time.Second
		if scale.PollingInterval != nil && *scale.PollingInterval > 0 {
			interval = time.Duration(*scale.PollingInterval) * time.Second
		}
		entries = append(entries, cron.Entry{
			Key:   job.ID,
			Spec:  interval.String(),
			First: func(now time.Time) (time.Time, bool) { return now, true },
			Next:  func(after time.Time) (time.Time, bool) { return after.Add(interval), true },
			Fire: func(time.Time) {
				if current, ok := jobs.Get(job.ID); ok {
					acaPollEventJob(executions, current)
				}
			},
		})
	}
	return entries
}

func acaPollEventJob(executions sim.Store[JobExecution], job ContainerAppJob) {
	scale := acaEventJobScale(job)
	if scale == nil {
		return
	}
	maxExecutions := int64(acaJobDefaultMaxExecutions)
	if scale.MaxExecutions != nil {
		maxExecutions = int64(*scale.MaxExecutions)
	}
	var minExecutions int64
	if scale.MinExecutions != nil {
		minExecutions = min(int64(*scale.MinExecutions), maxExecutions)
	}

	var queueLength, maxValue float64
	active := false
	if len(scale.Rules) > 0 {
		secrets, err := acaResolveSecrets(job.Identity, acaJobSecrets(job))
		if err != nil {
			log.Printf("Container Apps: event-driven job %s: %v", job.ID, err)
		} else {
			reader := acaQueueReader{appID: job.ID, identity: job.Identity, secrets: secrets}
			for _, rule := range scale.Rules {
				length, target, activation, err := acaJobRuleMetric(context.Background(), reader, rule)
				if err != nil {
					log.Printf("Container Apps: event-driven job %s: scale rule %q: %v", job.ID, rule.Name, err)
					continue
				}
				if length <= activation || float64(length) <= queueLength {
					continue
				}
				queueLength, active = float64(length), true
				maxValue = min(float64(length)/float64(target), float64(maxExecutions))
			}
		}
	}
	if minExecutions > 0 {
		active = true
	}
	if !active {
		return
	}
	scaleTo, maxScale := int64(math.Ceil(queueLength)), int64(math.Ceil(min(maxValue, float64(maxExecutions))))

	running := int64(len(executions.Filter(func(e JobExecution) bool {
		return strings.HasPrefix(e.ID, job.ID+"/executions/") && e.Properties.Status == "Running"
	})))
	effective := maxScale - (running - minExecutions)
	if running < minExecutions {
		scaleTo, effective = minExecutions-running, minExecutions-running
	}
	for range min(scaleTo, effective) {
		acaStartJobExecution(executions, job, job.Properties.Template)
	}
}

// acaJobRuleMetric reads a rule's queue length, the length one execution
// takes, and the length above which the rule is active. The defaults follow
// keda-scaler-azure-storage-queue.md.gz and keda-scaler-azure-service-bus.md.gz;
// messageCount takes the app scaler's default.
func acaJobRuleMetric(ctx context.Context, reader acaQueueReader, rule JobScaleRule) (length, target, activation int, err error) {
	metadata := make(map[string]string, len(rule.Metadata))
	for name, value := range rule.Metadata {
		metadata[name] = fmt.Sprint(value)
	}
	number := func(name string, fallback int) (int, error) {
		raw, ok := metadata[name]
		if !ok || raw == "" {
			return fallback, nil
		}
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return 0, fmt.Errorf("metadata %s is not a number: %q", name, raw)
		}
		return int(v), nil
	}
	switch strings.ToLower(rule.Type) {
	case acaAzureQueueScaler:
		if target, err = number("queueLength", acaDefaultQueueLength); err != nil {
			return
		}
		if activation, err = number("activationQueueLength", 0); err != nil {
			return
		}
		queue := ContainerAppQueueScaleRule{AccountName: metadata["accountName"], QueueName: metadata["queueName"], Auth: rule.Auth, Identity: rule.Identity}
		switch strings.ToLower(metadata["queueLengthStrategy"]) {
		case "", "all":
			length, err = reader.length(ctx, queue)
		case "visibleonly":
			length, err = reader.visibleLength(ctx, queue)
		default:
			err = fmt.Errorf("queueLengthStrategy %q is neither all nor visibleonly", metadata["queueLengthStrategy"])
		}
	case acaServiceBusScaler:
		if target, err = number("messageCount", acaDefaultQueueLength); err != nil {
			return
		}
		if activation, err = number("activationMessageCount", 0); err != nil {
			return
		}
		length, err = reader.serviceBusLength(ctx, ContainerAppCustomScaleRule{Type: rule.Type, Metadata: metadata, Auth: rule.Auth, Identity: rule.Identity})
	default:
		err = fmt.Errorf("the simulator does not run %q scale rules", rule.Type)
	}
	if err == nil && target <= 0 {
		err = fmt.Errorf("the rule's target length is %d", target)
	}
	return
}
