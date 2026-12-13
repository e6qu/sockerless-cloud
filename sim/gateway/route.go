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
	greedySegment segmentKind = iota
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
// slash-separated paths whose segments are literals, `{name}` for one
// segment, or `{name+}` (Amazon API Gateway) or `{*name}` (Azure API
// Management) for the rest of the path, at least one segment of it.
type Table[T any] struct {
	routes []Route[T]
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
		case strings.HasSuffix(name, "+"):
			name, kind = strings.TrimSuffix(name, "+"), greedySegment
		case strings.HasPrefix(name, "*"):
			name, kind = strings.TrimPrefix(name, "*"), greedySegment
		}
		if name == "" {
			return nil, fmt.Errorf("path template %q names an empty parameter", template)
		}
		if kind == greedySegment && i != len(parts)-1 {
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
// captured, decoded.
type Match[T any] struct {
	Route  Route[T]
	Params map[string]string
}

// Match finds the route for method on the escaped path. Among the templates
// that match the path, the most specific wins segment by segment — a
// literal over a parameter, a parameter over a greedy capture — and among a
// template's methods an exact method wins over AnyMethod. pathMatched
// reports a path some template matched although none of its methods did.
func (t *Table[T]) Match(method, escapedPath string) (match Match[T], ok, pathMatched bool) {
	method = strings.ToUpper(method)
	parts := splitPath(escapedPath)
	var best *Route[T]
	var bestParams map[string]string
	for i := range t.routes {
		route := &t.routes[i]
		params, matched := matchSegments(route.segments, parts)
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
	return Match[T]{Route: *best, Params: bestParams}, true, true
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

func matchSegments(segments []segment, parts []string) (map[string]string, bool) {
	params := map[string]string{}
	for i, s := range segments {
		if s.kind == greedySegment {
			if i >= len(parts) {
				return nil, false
			}
			rest := make([]string, 0, len(parts)-i)
			for _, part := range parts[i:] {
				rest = append(rest, unescape(part))
			}
			params[s.value] = strings.Join(rest, "/")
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
			params[s.value] = unescape(parts[i])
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
		name, greedy := strings.TrimSuffix(strings.TrimPrefix(raw, "*"), "+"), strings.HasSuffix(raw, "+") || strings.HasPrefix(raw, "*")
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
