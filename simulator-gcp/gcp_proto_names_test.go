package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestRenameProtoFields(t *testing.T) {
	schemas := map[string]*discoverySchema{
		"Secret": {Properties: map[string]*discoverySchema{
			"versionAliases": {AdditionalProperties: &discoverySchema{}},
			"labels":         {AdditionalProperties: &discoverySchema{}},
			"rotation":       {Ref: "Rotation"},
			"topics":         {Items: &discoverySchema{Ref: "Topic"}},
		}},
		"Rotation": {Properties: map[string]*discoverySchema{"nextRotationTime": {}}},
		"Topic":    {Properties: map[string]*discoverySchema{"name": {}, "pubsubTopic": {}}},
	}
	var v any
	if err := json.Unmarshal([]byte(`{"version_aliases":{"my_alias":"1"},"labels":{"team_name":"x"},
		"rotation":{"next_rotation_time":"t"},"topics":[{"pubsub_topic":"p"}],"unknown_field":1}`), &v); err != nil {
		t.Fatal(err)
	}
	if !renameProtoFields(v, &discoverySchema{Ref: "Secret"}, schemas) {
		t.Fatal("renamed nothing")
	}
	got, _ := json.Marshal(v)
	want := `{"labels":{"team_name":"x"},"rotation":{"nextRotationTime":"t"},"topics":[{"pubsubTopic":"p"}],"unknown_field":1,"versionAliases":{"my_alias":"1"}}`
	if !bytes.Equal(got, []byte(want)) {
		t.Fatalf("renamed to %s, want %s", got, want)
	}
}

func TestProtoJSONName(t *testing.T) {
	for in, want := range map[string]string{"version_aliases": "versionAliases", "name": "name", "a_b_c": "aBC", "x509_der": "x509Der"} {
		if got := protoJSONName(in); got != want {
			t.Errorf("protoJSONName(%q) = %q, want %q", in, got, want)
		}
	}
}
