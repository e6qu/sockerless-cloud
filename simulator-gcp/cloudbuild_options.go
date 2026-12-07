package main

import (
	"encoding/json"

	"cloud.google.com/go/cloudbuild/apiv1/v2/cloudbuildpb"
)

// cbBuildOptions is a build's BuildOptions as the request sent them, with
// every enum held by its name: the Go client's REST transport sends an enum's
// number and gcloud its name, and Cloud Build answers the name to both.
type cbBuildOptions map[string]any

var cbOptionEnums = map[string]map[int32]string{
	"requestedVerifyOption":     cloudbuildpb.BuildOptions_VerifyOption_name,
	"machineType":               cloudbuildpb.BuildOptions_MachineType_name,
	"substitutionOption":        cloudbuildpb.BuildOptions_SubstitutionOption_name,
	"logStreamingOption":        cloudbuildpb.BuildOptions_LogStreamingOption_name,
	"logging":                   cloudbuildpb.BuildOptions_LoggingMode_name,
	"defaultLogsBucketBehavior": cloudbuildpb.BuildOptions_DefaultLogsBucketBehavior_name,
}

func (o *cbBuildOptions) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw == nil {
		*o = nil
		return nil
	}
	out := make(cbBuildOptions, len(raw))
	for key, value := range raw {
		if names, ok := cbOptionEnums[key]; ok {
			name, err := protoEnumNameOf(value, names, "BuildOptions."+key, "unknown BuildOptions."+key)
			if err != nil {
				return err
			}
			if name != "" {
				out[key] = name
			}
			continue
		}
		if key == "sourceProvenanceHash" {
			var items []json.RawMessage
			if err := json.Unmarshal(value, &items); err != nil {
				return err
			}
			hashes := make([]any, 0, len(items))
			for _, item := range items {
				name, err := protoEnumNameOf(item, cloudbuildpb.Hash_HashType_name, "BuildOptions.sourceProvenanceHash", "unknown BuildOptions.sourceProvenanceHash")
				if err != nil {
					return err
				}
				hashes = append(hashes, name)
			}
			out[key] = hashes
			continue
		}
		var v any
		if err := json.Unmarshal(value, &v); err != nil {
			return err
		}
		out[key] = v
	}
	*o = out
	return nil
}
