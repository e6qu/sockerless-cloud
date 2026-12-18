// Package gateway holds the mechanism the clouds' API gateways share: a
// route table that matches a method and a path against path templates, an
// invocation pipeline whose stages each cloud supplies, backend calls with
// the failures a gateway tells apart, and a trace of each stage with its
// measured duration. Each cloud keeps its own wire shapes, its
// transformation language and its error responses; the host-routed front
// end is lbplane.HostRouter.
package gateway

import (
	"fmt"
	"net/url"
	"strings"
)

// AnyMethod matches every HTTP method a route does not name exactly, as
// Amazon API Gateway's ANY method and Azure API Management's `*` do.
const AnyMethod = "ANY"

type segmentKind int

const (
	anySegments segmentKind = iota
	greedySegment
	paramSegment
	literalSegment
)

type segment struct {
	kind  segmentKind
	value string // the literal, or the parameter's name
}

// Route is one method on one path template.
type Route[T any] struct {
	Method   string
	Template string
	Target   T
	segments []segment
}

// Table matches requests against the routes added to it. Templates are
// slash-separated paths whose segments are literals; `{name}` or
// `{name=*}` (Google's path templates) for one segment; `{name+}` (Amazon
// API Gateway) or `{*name}` (Azure API Management) for the rest of the
// path, at least one segment of it; or `{name=**}` (Google) for the rest of
// the path, which may be empty.
type Table[T any] struct {
	// KeepSlashes matches a path's slashes as written, as the Envoy routes
	// Google's gateways generate do: adjacent slashes are not merged, so an
	// empty segment matches no parameter, and one trailing slash is admitted.
	KeepSlashes bool
	routes      []Route[T]
}

// Add puts a route in the table. It refuses a template whose greedy segment
// is not the last.
func (t *Table[T]) Add(method, template string, target T) error {
	segments, err := parseTemplate(template)
	if err != nil {
		return err
	}
	t.routes = append(t.routes, Route[T]{Method: strings.ToUpper(method), Template: template, Target: target, segments: segments})
	return nil
}

func parseTemplate(template string) ([]segment, error) {
	parts := splitPath(template)
	segments := make([]segment, 0, len(parts))
	for i, part := range parts {
		if !strings.HasPrefix(part, "{") || !strings.HasSuffix(part, "}") {
			segments = append(segments, segment{kind: literalSegment, value: part})
			continue
		}
		name := part[1 : len(part)-1]
		kind := paramSegment
		switch {
		case strings.HasSuffix(name, "=**"):
			name, kind = strings.TrimSuffix(name, "=**"), anySegments
		case strings.HasSuffix(name, "=*"):
			name = strings.TrimSuffix(name, "=*")
		case strings.HasSuffix(name, "+"):
			name, kind = strings.TrimSuffix(name, "+"), greedySegment
		case strings.HasPrefix(name, "*"):
			name, kind = strings.TrimPrefix(name, "*"), greedySegment
		}
		if name == "" {
			return nil, fmt.Errorf("path template %q names an empty parameter", template)
		}
		if (kind == greedySegment || kind == anySegments) && i != len(parts)-1 {
			return nil, fmt.Errorf("path template %q has a greedy parameter before its last segment", template)
		}
		segments = append(segments, segment{kind: kind, value: name})
	}
	return segments, nil
}

// splitPath splits an escaped path into its segments; the root has none.
func splitPath(path string) []string {
	path = strings.Trim(path, "/")
	if path == "" {
		return nil
	}
	return strings.Split(path, "/")
}

// Match is the route a request reached and the parameters its template
// captured, decoded in Params and as the path escaped them in RawParams.
type Match[T any] struct {
	Route     Route[T]
	Params    map[string]string
	RawParams map[string]string
}

// Match finds the route for method on the escaped path. Among the templates
// that match the path, the most specific wins segment by segment — a
// literal over a parameter, a parameter over a greedy capture — and among a
// template's methods an exact method wins over AnyMethod. pathMatched
// reports a path some template matched although none of its methods did.
func (t *Table[T]) Match(method, escapedPath string) (match Match[T], ok, pathMatched bool) {
	method = strings.ToUpper(method)
	parts := splitPath(escapedPath)
	var trimmed []string
	if t.KeepSlashes {
		parts = strings.Split(strings.TrimPrefix(escapedPath, "/"), "/")
		if last := len(parts) - 1; parts[last] == "" {
			trimmed = parts[:last]
		}
	}
	var best *Route[T]
	var bestParams map[string]string
	for i := range t.routes {
		route := &t.routes[i]
		params, matched := matchSegments(route.segments, parts)
		if !matched && trimmed != nil {
			params, matched = matchSegments(route.segments, trimmed)
		}
		if !matched {
			continue
		}
		pathMatched = true
		if route.Method != method && route.Method != AnyMethod {
			continue
		}
		if best == nil || moreSpecific(route, best, method) {
			best, bestParams = route, params
		}
	}
	if best == nil {
		return Match[T]{}, false, pathMatched
	}
	decoded := make(map[string]string, len(bestParams))
	for name, raw := range bestParams {
		decoded[name] = unescape(raw)
	}
	return Match[T]{Route: *best, Params: decoded, RawParams: bestParams}, true, true
}

func moreSpecific[T any](a, b *Route[T], method string) bool {
	for i := 0; i < len(a.segments) && i < len(b.segments); i++ {
		if a.segments[i].kind != b.segments[i].kind {
			return a.segments[i].kind > b.segments[i].kind
		}
	}
	if len(a.segments) != len(b.segments) {
		return len(a.segments) > len(b.segments)
	}
	return a.Method == method && b.Method != method
}

// matchSegments captures each parameter as the path escapes it.
func matchSegments(segments []segment, parts []string) (map[string]string, bool) {
	params := map[string]string{}
	for i, s := range segments {
		if s.kind == greedySegment || s.kind == anySegments {
			if i >= len(parts) || (s.kind == greedySegment && parts[i] == "") {
				return nil, false
			}
			params[s.value] = strings.Join(parts[i:], "/")
			return params, true
		}
		if i >= len(parts) {
			return nil, false
		}
		switch s.kind {
		case literalSegment:
			if unescape(parts[i]) != s.value {
				return nil, false
			}
		case paramSegment:
			if parts[i] == "" {
				return nil, false
			}
			params[s.value] = parts[i]
		}
	}
	return params, len(segments) == len(parts)
}

func unescape(segment string) string {
	if decoded, err := url.PathUnescape(segment); err == nil {
		return decoded
	}
	return segment
}

// Expand fills a template's parameters from params, escaping each value as a
// path segment; a greedy parameter keeps its slashes. A parameter params
// lacks stays as written.
func Expand(template string, params map[string]string) string {
	var b strings.Builder
	for i := 0; i < len(template); i++ {
		if template[i] != '{' {
			b.WriteByte(template[i])
			continue
		}
		end := strings.IndexByte(template[i:], '}')
		if end < 0 {
			b.WriteString(template[i:])
			break
		}
		raw := template[i+1 : i+end]
		greedy := strings.HasSuffix(raw, "+") || strings.HasPrefix(raw, "*") || strings.HasSuffix(raw, "=**")
		name := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(raw, "*"), "+"), "=**"), "=*")
		value, ok := params[name]
		switch {
		case !ok:
			b.WriteString(template[i : i+end+1])
		case greedy:
			parts := strings.Split(value, "/")
			for j, part := range parts {
				parts[j] = url.PathEscape(part)
			}
			b.WriteString(strings.Join(parts, "/"))
		default:
			b.WriteString(url.PathEscape(value))
		}
		i += end
	}
	return b.String()
}
