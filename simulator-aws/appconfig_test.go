package main

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The embedded schema is the one the vendored type reference prints first.
func TestAppConfigFeatureFlagsSchemaMatchesTheTypeReference(t *testing.T) {
	f, err := os.Open("../specs/cloud-api/aws/appconfig-type-reference-feature-flags.md.gz")
	require.NoError(t, err)
	defer f.Close()
	zr, err := gzip.NewReader(f)
	require.NoError(t, err)
	page, err := io.ReadAll(zr)
	require.NoError(t, err)
	_, rest, ok := strings.Cut(string(page), "```json\n")
	require.True(t, ok)
	block, _, ok := strings.Cut(rest, "```")
	require.True(t, ok)
	var vendored, embedded any
	require.NoError(t, json.Unmarshal([]byte(block), &vendored))
	require.NoError(t, json.Unmarshal([]byte(appconfigFeatureFlagsSchemaJSON), &embedded))
	assert.Equal(t, vendored, embedded)
}

// A 10-hour linear deployment at 20% reaches 20% after 2 hours and every
// target after 10, as the User Guide's timeline shows; exponential growth
// doubles the growth factor.
func TestAppConfigSteps(t *testing.T) {
	linear := appconfigSteps(appconfigDeployment{DeploymentDurationInMinutes: 600, GrowthType: "LINEAR", GrowthFactor: 20})
	require.Len(t, linear, 5)
	assert.Equal(t, appconfigStep{at: 2 * time.Hour, percent: 20}, linear[0])
	assert.Equal(t, appconfigStep{at: 10 * time.Hour, percent: 100}, linear[4])

	exponential := appconfigSteps(appconfigDeployment{DeploymentDurationInMinutes: 20, GrowthType: "EXPONENTIAL", GrowthFactor: 10})
	var percents []float64
	for _, s := range exponential {
		percents = append(percents, s.percent)
	}
	assert.Equal(t, []float64{10, 20, 40, 80, 100}, percents)

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	d := appconfigDeployment{DeploymentDurationInMinutes: 600, GrowthType: "LINEAR", GrowthFactor: 20, FinalBakeTimeInMinutes: 30, StartedAt: start}
	st := appconfigProgress(d, start.Add(5*time.Hour))
	assert.Equal(t, "DEPLOYING", st.State)
	assert.Equal(t, float64(40), st.Percentage)
	assert.Equal(t, "BAKING", appconfigProgress(d, start.Add(10*time.Hour+time.Minute)).State)
	done := appconfigProgress(d, start.Add(11*time.Hour))
	assert.Equal(t, "COMPLETE", done.State)
	assert.Equal(t, start.Add(10*time.Hour+30*time.Minute), done.CompletedAt)
	assert.Equal(t, "DEPLOYMENT_COMPLETED", done.Events[0].EventType)
}

func TestAppConfigEvaluateFlags(t *testing.T) {
	out, err := appconfigEvaluateFlags([]byte(`{"version":"1","flags":{"a":{"name":"A"},"b":{"name":"B"}},` +
		`"values":{"a":{"enabled":true,"limit":3,"_createdAt":"x"},"b":{"enabled":false,"limit":4}}}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"a":{"enabled":true,"limit":3},"b":{"enabled":false}}`, string(out))
}
