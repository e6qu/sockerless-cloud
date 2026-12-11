package main

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
)

// A Google API's REST front end parses a request body as proto3 JSON, which
// takes a field under its proto name (version_aliases) as well as under its
// JSON name (versionAliases). The handlers decode JSON names, so
// gcpProtoNameMiddleware renames each field a body sends under its proto
// name, guided by the request schema the call's Discovery method names: map
// keys (a schema's additionalProperties) stay as sent.

// protoJSONName is the JSON name protoc derives from a proto field name:
// each underscore dropped and the letter after it upper-cased.
func protoJSONName(name string) string {
	if !strings.Contains(name, "_") {
		return name
	}
	var b strings.Builder
	upper := false
	for _, c := range name {
		if c == '_' {
			upper = true
			continue
		}
		if upper && c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		upper = false
		b.WriteRune(c)
	}
	return b.String()
}

// renameProtoFields renames, in place, the fields of v sent under a proto
// name to the JSON name s lists, and reports whether it renamed any.
func renameProtoFields(v any, s *discoverySchema, schemas map[string]*discoverySchema) bool {
	for depth := 0; s != nil && s.Ref != "" && depth < 8; depth++ {
		s = schemas[s.Ref]
	}
	if s == nil {
		return false
	}
	changed := false
	switch v := v.(type) {
	case map[string]any:
		if s.AdditionalProperties != nil {
			for _, value := range v {
				changed = renameProtoFields(value, s.AdditionalProperties, schemas) || changed
			}
			return changed
		}
		for key, value := range v {
			field, known := s.Properties[key]
			if !known {
				name := protoJSONName(key)
				if _, taken := v[name]; name == key || taken || s.Properties[name] == nil {
					continue
				}
				delete(v, key)
				v[name] = value
				field, changed = s.Properties[name], true
			}
			changed = renameProtoFields(value, field, schemas) || changed
		}
	case []any:
		for _, item := range v {
			changed = renameProtoFields(item, s.Items, schemas) || changed
		}
	}
	return changed
}

// gcpProtoNameBodyLimit bounds the bodies the rewrite reads; a larger body
// passes as sent.
const gcpProtoNameBodyLimit = 4 << 20

func gcpProtoNameMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && r.Body != http.NoBody && r.ContentLength <= gcpProtoNameBodyLimit {
			gcpRenameProtoFields(r)
		}
		next.ServeHTTP(w, r)
	})
}

func gcpRenameProtoFields(r *http.Request) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/json" {
		return
	}
	schema, schemas, ok := gcpRequestSchema(r)
	if !ok {
		return
	}
	original := r.Body
	body, err := io.ReadAll(io.LimitReader(original, gcpProtoNameBodyLimit+1))
	restore := func(b []byte) {
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(b), original), original}
	}
	if err != nil || len(body) > gcpProtoNameBodyLimit || !bytes.Contains(body, []byte("_")) {
		restore(body)
		return
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil || !renameProtoFields(v, schema, schemas) {
		restore(body)
		return
	}
	renamed, err := json.Marshal(v)
	if err != nil {
		restore(body)
		return
	}
	restore(renamed)
	r.ContentLength = int64(len(renamed))
}

// gcpRequestSchema resolves a call to the request schema of the Discovery
// method that serves it.
func gcpRequestSchema(r *http.Request) (*discoverySchema, map[string]*discoverySchema, bool) {
	candidates := gateMatchDiscovery(gcpServiceFromHost(r), r.Method, r.URL.EscapedPath())
	if len(candidates) == 0 {
		return nil, nil, false
	}
	chosen, ok := gateChooseDiscovery(r, candidates)
	if !ok || chosen.method.request == "" {
		return nil, nil, false
	}
	return &discoverySchema{Ref: chosen.method.request}, chosen.method.api.schemas, true
}
