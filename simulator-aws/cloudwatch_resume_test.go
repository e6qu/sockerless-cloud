package main

import (
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/stretchr/testify/assert"
)

func TestCWResumeFilterSkipsTheLinesAStreamHolds(t *testing.T) {
	useLogMemoryStores(t)
	const group, stream = "/aws/resume", "app/1"
	cwEnsureLogStream(group, stream)
	base := time.UnixMilli(1_700_000_000_000)
	replay := []sim.LogLine{
		{Text: "one", Timestamp: base},
		{Text: "two", Timestamp: base.Add(time.Millisecond)},
		{Text: "three", Timestamp: base.Add(time.Millisecond + 300*time.Microsecond)},
		{Text: "four", Timestamp: base.Add(time.Millisecond + 600*time.Microsecond)},
		{Text: "five", Timestamp: base.Add(2 * time.Millisecond)},
	}
	// The stream holds the first three lines when the workload is adopted;
	// "four" shares the last held millisecond with "two" and "three".
	for _, line := range replay[:3] {
		cwIngestWorkloadLogLine(group, stream, line.Text, line.Timestamp)
	}

	sink := (&cwLogSink{logGroup: group, logStream: stream}).resuming()
	for _, line := range replay {
		sink.WriteLog(line)
	}

	events, _ := cwStreamEvents(cwEventsKey(group, stream))
	var messages []string
	for _, e := range events {
		messages = append(messages, e.Message)
	}
	assert.Equal(t, []string{"one", "two", "three", "four", "five"}, messages)
}
