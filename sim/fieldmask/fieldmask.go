// Package fieldmask reads a google.protobuf.FieldMask the way Google Cloud's
// update methods do: a comma-separated updateMask whose paths may name fields
// in their proto snake_case or their JSON lowerCamelCase, as protojson's
// FieldMask parsing accepts, and a path names a field and everything below it.
package fieldmask

import "strings"

// Mask is a field mask's paths, each spelled in lowerCamelCase.
type Mask []string

// Parse reads a comma-separated updateMask, dropping empty paths.
func Parse(raw string) Mask {
	return FromPaths(strings.Split(raw, ","))
}

// FromPaths reads the paths of a FieldMask message, as a gRPC request
// carries them.
func FromPaths(paths []string) Mask {
	var m Mask
	for _, p := range paths {
		if p = strings.TrimSpace(p); p != "" {
			m = append(m, Camel(p))
		}
	}
	return m
}

// Camel spells each dot-separated segment of path in lowerCamelCase.
func Camel(path string) string {
	segments := strings.Split(path, ".")
	for i, seg := range segments {
		words := strings.Split(seg, "_")
		for j := 1; j < len(words); j++ {
			if words[j] != "" {
				words[j] = strings.ToUpper(words[j][:1]) + words[j][1:]
			}
		}
		segments[i] = strings.Join(words, "")
	}
	return strings.Join(segments, ".")
}

// Empty reports whether the mask names no path.
func (m Mask) Empty() bool { return len(m) == 0 }

// Has reports whether the mask names field, given in lowerCamelCase, or a
// path below it.
func (m Mask) Has(field string) bool {
	for _, p := range m {
		if p == field || strings.HasPrefix(p, field+".") {
			return true
		}
	}
	return false
}

// Fields lists the top-level field of each path, once each, in mask order.
func (m Mask) Fields() []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range m {
		top, _, _ := strings.Cut(p, ".")
		if !seen[top] {
			seen[top] = true
			out = append(out, top)
		}
	}
	return out
}

// Apply copies each masked path of src onto dst, the JSON objects of the
// stored resource and the update. A path src does not carry clears that path
// in dst, which is how an update unsets a field the mask names.
func (m Mask) Apply(dst, src map[string]any) {
	for _, p := range m {
		segments := strings.Split(p, ".")
		value, ok := lookup(src, segments)
		if ok {
			put(dst, segments, value)
		} else {
			remove(dst, segments)
		}
	}
}

func lookup(obj map[string]any, segments []string) (any, bool) {
	for i, seg := range segments {
		v, ok := obj[seg]
		if !ok {
			return nil, false
		}
		if i == len(segments)-1 {
			return v, true
		}
		if obj, ok = v.(map[string]any); !ok {
			return nil, false
		}
	}
	return nil, false
}

func put(obj map[string]any, segments []string, value any) {
	for _, seg := range segments[:len(segments)-1] {
		next, ok := obj[seg].(map[string]any)
		if !ok {
			next = map[string]any{}
			obj[seg] = next
		}
		obj = next
	}
	obj[segments[len(segments)-1]] = value
}

func remove(obj map[string]any, segments []string) {
	for _, seg := range segments[:len(segments)-1] {
		next, ok := obj[seg].(map[string]any)
		if !ok {
			return
		}
		obj = next
	}
	delete(obj, segments[len(segments)-1])
}
