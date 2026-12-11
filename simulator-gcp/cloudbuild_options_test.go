package main

import (
	"encoding/json"
	"testing"
)

// BuildOptions enums read back as their names whether the request sent the
// number or the name, and an undeclared number is refused.
func TestCloudBuildOptionsHoldEnumNames(t *testing.T) {
	t.Parallel()
	var options cbBuildOptions
	if err := json.Unmarshal([]byte(`{"substitutionOption":1,"machineType":"E2_HIGHCPU_8","sourceProvenanceHash":[1],"dynamicSubstitutions":true}`), &options); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(options)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"dynamicSubstitutions":true,"machineType":"E2_HIGHCPU_8","sourceProvenanceHash":["SHA256"],"substitutionOption":"ALLOW_LOOSE"}`; string(out) != want {
		t.Errorf("options write as %s, want %s", out, want)
	}
	if err := json.Unmarshal([]byte(`{"logging":99}`), &options); err == nil {
		t.Error("an undeclared enum number was accepted")
	}
}
