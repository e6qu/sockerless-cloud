package cloudwatch_alarm_settings_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/simulator-aws/terraform-tests/internal/tfsim"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudWatchAlarmSettingsTerraform applies an aws_cloudwatch_metric_alarm
// with evaluate_low_sample_count_percentiles, a wall clock evaluation_window
// and a warm_up_configuration, plans no drift, lengthens the warm-up in place,
// and sees CloudWatch refuse a wall clock window over a 120-second period.
func TestCloudWatchAlarmSettingsTerraform(t *testing.T) {
	env := tfsim.Start(t, ".")
	env.Terraform(t, "init")

	for _, minutes := range []string{"30", "90"} {
		vars := []string{"-var", "warm_up_minutes=" + minutes}
		env.Terraform(t, append([]string{"apply", "-auto-approve"}, vars...)...)
		env.Terraform(t, append([]string{"apply", "-auto-approve", "-refresh-only"}, vars...)...)
		var raw map[string]struct {
			Value json.RawMessage `json:"value"`
		}
		require.NoError(t, json.Unmarshal(env.Terraform(t, "output", "-json"), &raw))
		assert.JSONEq(t, `"ignore"`, string(raw["low_sample"].Value))
		assert.JSONEq(t, `"America/New_York"`, string(raw["timezone"].Value))
		assert.JSONEq(t, minutes, string(raw["warm_up_minutes"].Value))
		env.Terraform(t, append([]string{"plan", "-detailed-exitcode"}, vars...)...)
	}

	out := env.TerraformFails(t, "apply", "-auto-approve", "-no-color", "-var", "warm_up_minutes=90", "-var", "with_refused=true")
	assert.Contains(t, strings.Join(strings.Fields(strings.ReplaceAll(string(out), "│", " ")), " "), "InvalidParameterValue")

	env.Terraform(t, "destroy", "-auto-approve", "-var", "warm_up_minutes=90")
}
