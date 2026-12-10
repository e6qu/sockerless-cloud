package main

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"time"
	"unicode"
	"unicode/utf8"
)

type cloudTrailElementKind byte

const (
	ctSensitive cloudTrailElementKind = iota + 1
	ctMap
	ctDocument
	ctTimestamp
)

type cloudTrailElementPaths struct {
	In, Out map[string]cloudTrailElementKind
}

// cloudTrailWithheld is what organizations-cloudtrail.md.gz shows in place of a
// sensitive value.
const cloudTrailWithheld = "****"

// cloudTrailTimeLayout is how the examples write a timestamp inside an event's
// parameters and details: "Mar 18, 2022 6:16:58 PM".
const cloudTrailTimeLayout = "Jan 2, 2006 3:04:05 PM"

// cloudTrailJSONElements returns an awsJson call's requestParameters and
// responseElements as cloudtrail-log-file-examples shows them: the members
// under lower camel case names, map keys and documents as sent, the members
// the model marks sensitive withheld. A failed call, or one that answers no
// members, records null responseElements. ok is false for a request that
// speaks another protocol.
func cloudTrailJSONElements(r *http.Request, eventName string, reqBody []byte, status int, respBody []byte) (request, response json.RawMessage, ok bool) {
	target := r.Header.Get("X-Amz-Target")
	if target == "" {
		return nil, nil, false
	}
	model, known := awsModelByServiceShape[awsTargetService(target)]
	if !known {
		return nil, nil, false
	}
	paths := cloudTrailJSONElementPaths[model][eventName]
	request = cloudTrailElementsOf(reqBody, paths.In)
	if status < 300 {
		response = cloudTrailElementsOf(respBody, paths.Out)
	}
	return request, response, true
}

func cloudTrailElementsOf(body []byte, paths map[string]cloudTrailElementKind) json.RawMessage {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var members map[string]any
	if decoder.Decode(&members) != nil || len(members) == 0 {
		return nil
	}
	elements, err := json.Marshal(cloudTrailElement(members, "", paths))
	if err != nil {
		return nil
	}
	return elements
}

func cloudTrailElement(value any, path string, paths map[string]cloudTrailElementKind) any {
	switch paths[path] {
	case ctSensitive:
		return cloudTrailWithheld
	case ctDocument:
		return value
	case ctTimestamp:
		return cloudTrailTimestamp(value)
	case ctMap:
		entries, isMap := value.(map[string]any)
		if !isMap {
			return value
		}
		out := make(map[string]any, len(entries))
		for k, v := range entries {
			out[k] = cloudTrailElement(v, path+"{}", paths)
		}
		return out
	}
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for name, member := range v {
			child := name
			if path != "" {
				child = path + "." + name
			}
			out[cloudTrailMemberName(name)] = cloudTrailElement(member, child, paths)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, element := range v {
			out[i] = cloudTrailElement(element, path+"[]", paths)
		}
		return out
	}
	return value
}

// cloudTrailTimestamp writes an epoch-seconds or date-time timestamp under
// cloudTrailTimeLayout.
func cloudTrailTimestamp(value any) any {
	var at time.Time
	switch v := value.(type) {
	case json.Number:
		seconds, err := v.Float64()
		if err != nil {
			return value
		}
		whole := math.Floor(seconds)
		at = time.Unix(int64(whole), int64((seconds-whole)*1e9))
	case string:
		parsed, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			if parsed, err = http.ParseTime(v); err != nil {
				return value
			}
		}
		at = parsed
	default:
		return value
	}
	return at.UTC().Format(cloudTrailTimeLayout)
}

// cloudTrailMemberName lowers a member name's first letter, as the examples
// spell IsMultiRegionTrail isMultiRegionTrail.
func cloudTrailMemberName(name string) string {
	first, size := utf8.DecodeRuneInString(name)
	if first == utf8.RuneError {
		return name
	}
	return string(unicode.ToLower(first)) + name[size:]
}
