package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// An event ingested between a rule's enable and disable counts and one
// ingested after the disable does not, even within one millisecond.
func TestInsightRuleWindowOrdersEventsBySequence(t *testing.T) {
	var ir CWInsightRule
	ir.setState("ENABLED")
	during := cwNextIngestSeq()
	ir.setState("DISABLED")
	after := cwNextIngestSeq()
	assert.True(t, ir.enabledAt(during))
	assert.False(t, ir.enabledAt(after))

	ir.setState("ENABLED")
	assert.True(t, ir.enabledAt(cwNextIngestSeq()))
	assert.False(t, ir.enabledAt(after), "a closed window stays closed when another opens")

	stored := CWInsightRule{EnabledWindows: []CWInsightWindow{{From: 1000, To: 2000}}}
	assert.True(t, stored.enabledAt(CWLogEvent{IngestionTime: 1500}.ingestedSeq()))
	assert.False(t, stored.enabledAt(CWLogEvent{IngestionTime: 2000}.ingestedSeq()))
}
