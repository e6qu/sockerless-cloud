package main

import (
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
)

type GlueEventBatchingCondition struct {
	BatchSize   int  `json:"BatchSize"`
	BatchWindow *int `json:"BatchWindow,omitempty"`
}

type GlueStartingEventBatchCondition struct {
	BatchSize   int `json:"BatchSize,omitempty"`
	BatchWindow int `json:"BatchWindow,omitempty"`
}

// glueEventBatch holds the events an EVENT trigger has received toward its
// next run. TriggerID ties it to one incarnation of the trigger, so a trigger
// recreated under the same name starts an empty batch.
type glueEventBatch struct {
	TriggerID string    `json:"TriggerId"`
	EventIDs  []string  `json:"EventIds"`
	Due       time.Time `json:"Due"`
}

const glueDefaultBatchWindow = 900

var (
	glueEventBatches sim.Store[glueEventBatch]
	glueEventWindows *deadline.Queue
)

func startGlueEventTriggers(srv *sim.Server) {
	glueEventBatches = sim.MakeStore[glueEventBatch](srv.DB(), "glue_event_batches")
	glueEventWindows = deadline.New(sim.MakeStore[deadline.Entry](srv.DB(), "glue_event_batch_windows"), glueSettleEventWindow)
	glueEventWindows.Start()
}

func glueCheckEventBatchingCondition(c *GlueEventBatchingCondition) string {
	if c == nil {
		return ""
	}
	if c.BatchSize < 1 || c.BatchSize > 100 {
		return "EventBatchingCondition.BatchSize must be between 1 and 100"
	}
	if c.BatchWindow != nil && (*c.BatchWindow < 1 || *c.BatchWindow > 900) {
		return "EventBatchingCondition.BatchWindow must be between 1 and 900"
	}
	return ""
}

// glueEventBatching reads a trigger's batch size and window. A trigger without
// a batching condition fires on each event.
func glueEventBatching(trigger GlueTrigger) (int, time.Duration) {
	size, window := 1, glueDefaultBatchWindow
	if c := trigger.EventBatchingCondition; c != nil {
		size = c.BatchSize
		if c.BatchWindow != nil {
			window = *c.BatchWindow
		}
	}
	return size, time.Duration(window) * time.Second
}

// glueNotifyEvent hands an Amazon EventBridge event to each activated EVENT
// trigger of the workflow. A trigger starts a run once its batch holds
// BatchSize events; the batch window, which opens with the batch's first
// event, starts one with the events received so far.
func glueNotifyEvent(workflow, eventID string) (string, string) {
	glueMu.Lock()
	defer glueMu.Unlock()
	if _, ok := glueWorkflows.Get(workflow); !ok {
		return "EntityNotFoundException", "Workflow not found: " + workflow
	}
	for _, trigger := range glueTriggers.List() {
		if trigger.WorkflowName != workflow || trigger.Type != "EVENT" || trigger.State != "ACTIVATED" {
			continue
		}
		batch, ok := glueEventBatches.Get(trigger.Name)
		if !ok || batch.TriggerID != trigger.ID {
			batch = glueEventBatch{TriggerID: trigger.ID}
		}
		batch.EventIDs = append(batch.EventIDs, eventID)
		size, window := glueEventBatching(trigger)
		if len(batch.EventIDs) >= size {
			glueDropEventBatch(trigger.Name)
			glueStartEventRunLocked(trigger, batch.EventIDs, GlueStartingEventBatchCondition{BatchSize: len(batch.EventIDs)})
			continue
		}
		if len(batch.EventIDs) == 1 {
			batch.Due = time.Now().Add(window).UTC()
			glueEventWindows.Schedule(trigger.Name, batch.Due)
		}
		glueEventBatches.Put(trigger.Name, batch)
	}
	return "", ""
}

func glueSettleEventWindow(name string, due time.Time) {
	glueMu.Lock()
	defer glueMu.Unlock()
	batch, ok := glueEventBatches.Get(name)
	if !ok || !batch.Due.Equal(due) {
		return
	}
	glueEventBatches.Delete(name)
	trigger, ok := glueTriggers.Get(name)
	if !ok || trigger.ID != batch.TriggerID || trigger.State != "ACTIVATED" {
		return
	}
	_, window := glueEventBatching(trigger)
	glueStartEventRunLocked(trigger, batch.EventIDs, GlueStartingEventBatchCondition{BatchWindow: int(window / time.Second)})
}

func glueDropEventBatch(name string) {
	glueEventBatches.Delete(name)
	glueEventWindows.Cancel(name)
}

// glueStartEventRunLocked starts a run of the trigger's workflow from the
// trigger, with the batch's event IDs under the aws:eventIds run property.
// The caller holds glueMu.
func glueStartEventRunLocked(trigger GlueTrigger, eventIDs []string, condition GlueStartingEventBatchCondition) {
	props := map[string]string{"aws:eventIds": "[" + strings.Join(eventIDs, ", ") + "]"}
	runID, code, _ := glueStartWorkflowRunLocked(trigger.WorkflowName, props, trigger.Name, false)
	if code != "" {
		return
	}
	key := glueWfRunKey(trigger.WorkflowName, runID)
	if run, ok := glueWfRuns.Get(key); ok {
		run.StartingEventBatchCondition = &condition
		glueWfRuns.Put(key, run)
	}
}
