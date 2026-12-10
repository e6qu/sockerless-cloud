package aws_cli_test

import (
	"encoding/json"
	"testing"
)

// cliCloudTrailRecordWith returns the CloudTrailEvent record of the named event
// whose requestParameters hold member with value.
func cliCloudTrailRecordWith(t *testing.T, eventName, member, value string) map[string]any {
	t.Helper()
	var records []string
	out := runCLI(t, awsCLI("cloudtrail", "lookup-events",
		"--lookup-attributes", "AttributeKey=EventName,AttributeValue="+eventName,
		"--query", "Events[].CloudTrailEvent", "--output", "json"))
	if err := json.Unmarshal([]byte(out), &records); err != nil {
		t.Fatalf("lookup-events %s: %v: %s", eventName, err, out)
	}
	for _, raw := range records {
		var record map[string]any
		if err := json.Unmarshal([]byte(raw), &record); err != nil {
			t.Fatalf("CloudTrailEvent: %v: %s", err, raw)
		}
		if params, _ := record["requestParameters"].(map[string]any); params[member] == value {
			return record
		}
	}
	t.Fatalf("no %s event whose requestParameters.%s is %q", eventName, member, value)
	return nil
}

// TestCloudTrailRecordsRequestParametersCLI expects the record of an aws CLI
// call to carry its request members in lower camel case with the sensitive
// parameter value withheld, and a failed call to record null
// responseElements.
func TestCloudTrailRecordsRequestParametersCLI(t *testing.T) {
	t.Parallel()
	const parameter = "/cli-ct-elements/db-password"
	runCLI(t, awsCLI("ssm", "put-parameter", "--name", parameter, "--value", "hunter2", "--type", "String"))
	t.Cleanup(func() { _ = awsCLI("ssm", "delete-parameter", "--name", parameter).Run() })
	put := cliCloudTrailRecordWith(t, "PutParameter", "name", parameter)
	params := put["requestParameters"].(map[string]any)
	if params["value"] != "****" || params["type"] != "String" {
		t.Fatalf("PutParameter requestParameters: got %v, want the value withheld and type String", params)
	}
	if elements, _ := put["responseElements"].(map[string]any); elements["version"] != float64(1) {
		t.Fatalf("PutParameter responseElements: got %v, want version 1", put["responseElements"])
	}

	const trail = "cli-ct-elements-missing-trail"
	runCLIExpectError(t, awsCLI("cloudtrail", "update-trail", "--name", trail, "--is-multi-region-trail"))
	failed := cliCloudTrailRecordWith(t, "UpdateTrail", "name", trail)
	if failed["errorCode"] != "TrailNotFoundException" || failed["requestParameters"].(map[string]any)["isMultiRegionTrail"] != true {
		t.Fatalf("UpdateTrail record: got %v", failed)
	}
	if elements, present := failed["responseElements"]; !present || elements != nil {
		t.Fatalf("UpdateTrail responseElements: got %v (present %v), want null", elements, present)
	}
}
