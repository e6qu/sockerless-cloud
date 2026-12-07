package gcp_tf_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestTerraformCloudSchedulerJobs creates two Pub/Sub jobs, one on an
// English-like schedule, and a paused HTTP job through
// google_cloud_scheduler_job: the provider reads them back without drift,
// and the jobs Cloud Scheduler holds carry the configuration.
func TestTerraformCloudSchedulerJobs(t *testing.T) {
	outputs := applyFixture(t, "cloud-scheduler")
	require.Equal(t, "projects/test-project/locations/us-central1/jobs/tf-scheduler-publish", outputs.must(t, "publish_id"))
	require.Equal(t, "ENABLED", outputs.must(t, "publish_state"))
	require.Equal(t, "PAUSED", outputs.must(t, "call_state"))
	require.Equal(t, "60s", outputs.must(t, "call_deadline"))
	require.Equal(t, "1st,third monday of month 04:00", outputs.must(t, "report_schedule"))
	requireNoDrift(t, "cloud-scheduler")

	var job struct {
		TimeZone     string `json:"timeZone"`
		PubsubTarget struct {
			TopicName  string            `json:"topicName"`
			Attributes map[string]string `json:"attributes"`
		} `json:"pubsubTarget"`
		RetryConfig struct {
			RetryCount   int `json:"retryCount"`
			MaxDoublings int `json:"maxDoublings"`
		} `json:"retryConfig"`
	}
	require.NoError(t, json.Unmarshal(simCall(t, "GET", "/v1/projects/test-project/locations/us-central1/jobs/tf-scheduler-publish", ""), &job))
	require.Equal(t, "Europe/London", job.TimeZone)
	require.Equal(t, "projects/test-project/topics/tf-scheduler-ticks", job.PubsubTarget.TopicName)
	require.Equal(t, "terraform", job.PubsubTarget.Attributes["origin"])
	require.Equal(t, 3, job.RetryConfig.RetryCount)
	require.Equal(t, 2, job.RetryConfig.MaxDoublings)

	var report struct {
		ScheduleTime time.Time `json:"scheduleTime"`
	}
	require.NoError(t, json.Unmarshal(simCall(t, "GET", "/v1/projects/test-project/locations/us-central1/jobs/tf-scheduler-report", ""), &report))
	sydney, err := time.LoadLocation("Australia/Sydney")
	require.NoError(t, err)
	next := report.ScheduleTime.In(sydney)
	require.Equal(t, time.Monday, next.Weekday(), "next run %v", next)
	require.Contains(t, []int{1, 3}, (next.Day()-1)/7+1, "next run %v is the month's first or third Monday", next)
	require.Equal(t, []int{4, 0, 0}, []int{next.Hour(), next.Minute(), next.Second()}, "next run %v", next)
	require.True(t, next.After(time.Now()) && next.Before(time.Now().AddDate(0, 0, 22)), "next run %v", next)
}
