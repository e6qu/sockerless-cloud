// Package mergepatch applies an RFC 7396 JSON Merge Patch: an object patch
// merges member by member, a null member removes the target's member, and any
// other value replaces the target whole.
package mergepatch

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Apply merges patch into target and returns the result. A target that is
// not a JSON object merges as an empty one, as RFC 7396 specifies.
func Apply(target, patch []byte) ([]byte, error) {
	if !json.Valid(patch) {
		return nil, fmt.Errorf("request body is not valid JSON")
	}
	return merge(target, patch), nil
}

// Into applies patch to the JSON encoding of *v and decodes the merge back
// into *v, so members v's type does not model drop as a full replacement
// would drop them.
func Into[T any](v *T, patch []byte) error {
	base, err := json.Marshal(v)
	if err != nil {
		return err
	}
	merged, err := Apply(base, patch)
	if err != nil {
		return err
	}
	var out T
	if err := json.Unmarshal(merged, &out); err != nil {
		return err
	}
	*v = out
	return nil
}

func merge(target, patch json.RawMessage) json.RawMessage {
	if isNull(patch) {
		return patch
	}
	var patchObj map[string]json.RawMessage
	if json.Unmarshal(patch, &patchObj) != nil {
		return patch
	}
	var targetObj map[string]json.RawMessage
	if json.Unmarshal(target, &targetObj) != nil || targetObj == nil {
		targetObj = map[string]json.RawMessage{}
	}
	for name, value := range patchObj {
		if isNull(value) {
			delete(targetObj, name)
			continue
		}
		targetObj[name] = merge(targetObj[name], value)
	}
	merged, err := json.Marshal(targetObj)
	if err != nil {
		// Every member came from a successful Unmarshal, so marshaling it again
		// cannot fail.
		panic(err)
	}
	return merged
}

func isNull(v json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(v), []byte("null"))
}
