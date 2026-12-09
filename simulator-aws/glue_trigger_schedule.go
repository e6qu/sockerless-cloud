package main

import (
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/cron"
)

func startGlueScheduledTriggers(srv *sim.Server) {
	records := sim.MakeStore[cron.Record](srv.DB(), "glue_trigger_schedule_runs")
	cron.NewTicker(records, glueScheduledTriggerEntries).Start(srv, "AWS Glue scheduled triggers", time.Second)
}

// glueParseSchedule reads a trigger's Schedule. AWS Glue takes only the
// six-field cron() form, in UTC.
func glueParseSchedule(expr string) (cron.Schedule, error) {
	inner, ok := strings.CutPrefix(strings.TrimSpace(expr), "cron(")
	if !ok || !strings.HasSuffix(inner, ")") {
		return cron.Schedule{}, fmt.Errorf("invalid schedule expression %q: AWS Glue schedules are cron() expressions", expr)
	}
	schedule, err := cron.Parse(strings.TrimSuffix(inner, ")"), cron.AWS, time.UTC)
	if err != nil {
		return cron.Schedule{}, fmt.Errorf("invalid schedule expression %q: %v", expr, err)
	}
	return schedule, nil
}

// glueScheduledTriggerEntries schedules each activated SCHEDULED trigger
// outside a workflow. A deactivated trigger drops out, so activating it again
// starts from its next occurrence rather than firing one it missed.
func glueScheduledTriggerEntries() []cron.Entry {
	var entries []cron.Entry
	for _, trigger := range glueTriggers.List() {
		if trigger.Type != "SCHEDULED" || trigger.State != "ACTIVATED" || trigger.WorkflowName != "" {
			continue
		}
		schedule, err := glueParseSchedule(trigger.Schedule)
		if err != nil {
			continue
		}
		name := trigger.Name
		entries = append(entries, cron.Entry{
			Key:  name,
			Spec: trigger.ID + "|" + trigger.Schedule,
			Next: schedule.Next,
			Fire: func(time.Time) { glueFireScheduledTrigger(name) },
		})
	}
	return entries
}

func glueFireScheduledTrigger(name string) {
	glueMu.Lock()
	defer glueMu.Unlock()
	trigger, ok := glueTriggers.Get(name)
	if !ok || trigger.State != "ACTIVATED" {
		return
	}
	actions, err := glueTriggerActions(trigger)
	if err != nil {
		log.Printf("glue: trigger %s has unreadable actions: %v", name, err)
		return
	}
	for _, a := range actions {
		glueStartTriggerAction(name, a)
	}
}
