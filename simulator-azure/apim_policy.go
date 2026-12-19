package main

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/e6qu/sockerless-cloud/sim"
)

// A policy document (apim-policies.md.gz) is <policies> with the inbound,
// backend, outbound and on-error sections. PolicyContractProperties carries
// it as `xml`, an XML document whose expressions are XML-escaped, or as
// `rawxml`, whose expressions are written as C# and need no escaping.

type apimPolicyNode struct {
	Name     string
	Attrs    []xml.Attr
	Children []*apimPolicyNode
	Text     string
	Line     int
	Column   int
}

func (n *apimPolicyNode) attr(name string) (string, bool) {
	for _, a := range n.Attrs {
		if a.Name.Local == name {
			return a.Value, true
		}
	}
	return "", false
}

type apimPolicyDoc struct {
	// Sections maps each section the document declares to its statements; a
	// section the document leaves out inherits its parent scope's.
	Sections map[string][]*apimPolicyNode
}

var apimPolicySections = []string{"inbound", "backend", "outbound", "on-error"}

// apimPolicyRule is where a policy may appear and what it requires.
type apimPolicyRule struct {
	sections string
	check    func(n *apimPolicyNode, section string, v *apimPolicyValidator) error
}

// apimPolicyRules holds the sections each policy's Usage lists
// (apim-<policy>-policy.md.gz). choose checks its branches against it, so
// init builds it.
var apimPolicyRules map[string]apimPolicyRule

func init() {
	apimPolicyRules = map[string]apimPolicyRule{
		"base":                {"inbound backend outbound on-error", nil},
		"forward-request":     {"backend", apimCheckForwardRequest},
		"set-backend-service": {"inbound backend", apimCheckSetBackendService},
		"rewrite-uri":         {"inbound", apimRequireAttrs("template")},
		"set-header":          {"inbound outbound backend on-error", apimCheckSetNamed("set-header")},
		"set-query-parameter": {"inbound backend", apimCheckSetNamed("set-query-parameter")},
		"set-method":          {"inbound on-error", apimCheckText},
		"set-body":            {"inbound outbound backend", apimCheckSetBody},
		"set-status":          {"inbound outbound backend on-error", apimRequireAttrs("code", "reason")},
		"set-variable":        {"inbound outbound backend on-error", apimRequireAttrs("name", "value")},
		"choose":              {"inbound outbound backend on-error", apimCheckChoose},
		"return-response":     {"inbound outbound backend on-error", apimCheckReturnResponse},
		"mock-response":       {"inbound outbound on-error", apimCheckMockResponse},
		"check-header":        {"inbound", apimRequireAttrs("name", "failed-check-httpcode", "failed-check-error-message", "ignore-case")},
	}
}

// apimPolicyToXML turns a rawxml document into XML: it escapes each policy
// expression and every character XML reserves outside markup.
func apimPolicyToXML(raw string) (string, error) {
	var b strings.Builder
	i := 0
	for i < len(raw) {
		switch {
		case strings.HasPrefix(raw[i:], "<!--"):
			end := strings.Index(raw[i:], "-->")
			if end < 0 {
				return "", errors.New("unterminated comment")
			}
			b.WriteString(raw[i : i+end+3])
			i += end + 3
		case strings.HasPrefix(raw[i:], "<![CDATA["):
			end := strings.Index(raw[i:], "]]>")
			if end < 0 {
				return "", errors.New("unterminated CDATA section")
			}
			b.WriteString(raw[i : i+end+3])
			i += end + 3
		case raw[i] == '<':
			n, err := apimRawTag(raw, i, &b)
			if err != nil {
				return "", err
			}
			i = n
		default:
			n, err := apimRawText(raw, i, &b)
			if err != nil {
				return "", err
			}
			i = n
		}
	}
	return b.String(), nil
}

// apimRawTag copies one tag, escaping its attribute values.
func apimRawTag(raw string, i int, b *strings.Builder) (int, error) {
	for i < len(raw) {
		c := raw[i]
		if c == '>' {
			b.WriteByte(c)
			return i + 1, nil
		}
		if c == '"' || c == '\'' {
			b.WriteByte(c)
			i++
			if strings.HasPrefix(raw[i:], "@(") || strings.HasPrefix(raw[i:], "@{") {
				close := byte(')')
				if raw[i+1] == '{' {
					close = '}'
				}
				end, err := scanBalanced(raw, i+2, close)
				if err != nil {
					return 0, err
				}
				b.WriteString(apimXMLEscape(raw[i : end+1]))
				i = end + 1
			}
			for i < len(raw) && raw[i] != c {
				b.WriteString(apimEscapeLoose(raw, i))
				i++
			}
			if i == len(raw) {
				return 0, errors.New("unterminated attribute value")
			}
			b.WriteByte(c)
			i++
			continue
		}
		b.WriteByte(c)
		i++
	}
	return 0, errors.New("unterminated tag")
}

// apimRawText copies character data up to the next markup, escaping an
// expression that starts it.
func apimRawText(raw string, i int, b *strings.Builder) (int, error) {
	j := i
	for j < len(raw) && (raw[j] == ' ' || raw[j] == '\t' || raw[j] == '\r' || raw[j] == '\n') {
		j++
	}
	b.WriteString(raw[i:j])
	i = j
	if strings.HasPrefix(raw[i:], "@(") || strings.HasPrefix(raw[i:], "@{") {
		close := byte(')')
		if raw[i+1] == '{' {
			close = '}'
		}
		end, err := scanBalanced(raw, i+2, close)
		if err != nil {
			return 0, err
		}
		b.WriteString(apimXMLEscape(raw[i : end+1]))
		i = end + 1
	}
	for i < len(raw) && raw[i] != '<' {
		b.WriteString(apimEscapeLoose(raw, i))
		i++
	}
	return i, nil
}

var apimEntity = regexp.MustCompile(`^&(#[0-9]+|#x[0-9a-fA-F]+|[A-Za-z][A-Za-z0-9]*);`)

// apimEscapeLoose escapes a reserved character that is not already markup:
// an ampersand that begins no entity, and a bare < or >.
func apimEscapeLoose(raw string, i int) string {
	switch raw[i] {
	case '&':
		if apimEntity.MatchString(raw[i:]) {
			return "&"
		}
		return "&amp;"
	case '<':
		return "&lt;"
	case '>':
		return "&gt;"
	}
	return raw[i : i+1]
}

func apimXMLEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;").Replace(s)
}

// apimPolicyToRaw renders an XML document as rawxml: each expression with
// its XML escaping undone.
func apimPolicyToRaw(doc string) string {
	var b strings.Builder
	i := 0
	for i < len(doc) {
		switch {
		case strings.HasPrefix(doc[i:], "<!--") || strings.HasPrefix(doc[i:], "<![CDATA["):
			term := "-->"
			if doc[i+1] == '!' && doc[i+2] == '[' {
				term = "]]>"
			}
			end := strings.Index(doc[i:], term)
			if end < 0 {
				b.WriteString(doc[i:])
				return b.String()
			}
			b.WriteString(doc[i : i+end+len(term)])
			i += end + len(term)
		case doc[i] == '<':
			for i < len(doc) && doc[i] != '>' {
				c := doc[i]
				b.WriteByte(c)
				i++
				if c != '"' && c != '\'' {
					continue
				}
				end := strings.IndexByte(doc[i:], c)
				if end < 0 {
					b.WriteString(doc[i:])
					return b.String()
				}
				value := doc[i : i+end]
				if decoded := apimXMLUnescape(value); strings.HasPrefix(decoded, "@(") || strings.HasPrefix(decoded, "@{") {
					value = decoded
				}
				b.WriteString(value)
				b.WriteByte(c)
				i += end + 1
			}
			if i < len(doc) {
				b.WriteByte('>')
				i++
			}
		default:
			end := strings.IndexByte(doc[i:], '<')
			if end < 0 {
				end = len(doc) - i
			}
			text := doc[i : i+end]
			if decoded := apimXMLUnescape(text); strings.HasPrefix(strings.TrimSpace(decoded), "@(") || strings.HasPrefix(strings.TrimSpace(decoded), "@{") {
				text = decoded
			}
			b.WriteString(text)
			i += end
		}
	}
	return b.String()
}

func apimXMLUnescape(s string) string {
	var out strings.Builder
	d := xml.NewDecoder(strings.NewReader("<x>" + s + "</x>"))
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		if cd, ok := tok.(xml.CharData); ok {
			out.Write(cd)
		}
	}
	return out.String()
}

// apimPolicyError is a document the service refuses, at the element it
// names.
type apimPolicyError struct {
	line, column int
	element      string
	msg          string
}

func (e *apimPolicyError) Error() string {
	if e.element == "" {
		return e.msg
	}
	return fmt.Sprintf("Error in element '%s' on line %d, column %d: %s", e.element, e.line, e.column, e.msg)
}

func apimNodeError(n *apimPolicyNode, format string, args ...any) error {
	return &apimPolicyError{line: n.Line, column: n.Column, element: n.Name, msg: fmt.Sprintf(format, args...)}
}

// parseApimPolicyXML reads a policy document's element tree.
func parseApimPolicyXML(doc string) (*apimPolicyNode, error) {
	d := xml.NewDecoder(strings.NewReader(doc))
	var stack []*apimPolicyNode
	var root *apimPolicyNode
	for {
		offset := d.InputOffset()
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, &apimPolicyError{msg: err.Error()}
		}
		switch t := tok.(type) {
		case xml.StartElement:
			line, col := apimLineColumn(doc, int(offset))
			n := &apimPolicyNode{Name: t.Name.Local, Attrs: t.Attr, Line: line, Column: col}
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.Children = append(parent.Children, n)
			} else if root != nil {
				return nil, &apimPolicyError{msg: "the document has more than one root element"}
			} else {
				root = n
			}
			stack = append(stack, n)
		case xml.EndElement:
			n := stack[len(stack)-1]
			n.Text = strings.TrimSpace(n.Text)
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].Text += string(t)
			}
		}
	}
	if root == nil {
		return nil, &apimPolicyError{msg: "the document has no root element"}
	}
	return root, nil
}

func apimLineColumn(doc string, offset int) (int, int) {
	if offset > len(doc) {
		offset = len(doc)
	}
	line := strings.Count(doc[:offset], "\n") + 1
	col := offset - strings.LastIndex(doc[:offset], "\n")
	return line, col
}

// apimPolicyValidator checks a document as the service saves it, with the
// named values its expressions and values reference.
type apimPolicyValidator struct {
	serviceID string
}

// compileApimPolicy parses and checks a document in the given format.
func compileApimPolicy(serviceID, value, format string) (*apimPolicyDoc, error) {
	doc := value
	if format == "rawxml" {
		converted, err := apimPolicyToXML(value)
		if err != nil {
			return nil, &apimPolicyError{msg: err.Error()}
		}
		doc = converted
	}
	root, err := parseApimPolicyXML(doc)
	if err != nil {
		return nil, err
	}
	if root.Name != "policies" {
		return nil, apimNodeError(root, "the root element must be 'policies'")
	}
	v := &apimPolicyValidator{serviceID: serviceID}
	out := &apimPolicyDoc{Sections: map[string][]*apimPolicyNode{}}
	for _, section := range root.Children {
		if !strings.Contains(" "+strings.Join(apimPolicySections, " ")+" ", " "+section.Name+" ") {
			return nil, apimNodeError(section, "'%s' is not a policy section", section.Name)
		}
		if _, dup := out.Sections[section.Name]; dup {
			return nil, apimNodeError(section, "the section is declared more than once")
		}
		if err := v.statements(section.Children, section.Name); err != nil {
			return nil, err
		}
		out.Sections[section.Name] = section.Children
		if out.Sections[section.Name] == nil {
			out.Sections[section.Name] = []*apimPolicyNode{}
		}
	}
	return out, nil
}

func (v *apimPolicyValidator) statements(nodes []*apimPolicyNode, section string) error {
	for _, n := range nodes {
		rule, ok := apimPolicyRules[n.Name]
		if !ok {
			return apimNodeError(n, "the policy '%s' is not supported", n.Name)
		}
		if !strings.Contains(" "+rule.sections+" ", " "+section+" ") {
			return apimNodeError(n, "the policy is not allowed in the '%s' section", section)
		}
		if rule.check != nil {
			if err := rule.check(n, section, v); err != nil {
				return err
			}
		}
		for _, a := range n.Attrs {
			if err := v.value(n, a.Value); err != nil {
				return err
			}
		}
		switch {
		case len(n.Children) == 0:
			if err := v.value(n, n.Text); err != nil {
				return err
			}
		case n.Name == "set-header" || n.Name == "set-query-parameter" || n.Name == "check-header":
			for _, c := range n.Children {
				if err := v.value(c, c.Text); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// value checks an attribute or element value: each named value it names
// exists, and an expression compiles.
func (v *apimPolicyValidator) value(n *apimPolicyNode, raw string) error {
	substituted, err := apimSubstituteNamedValues(v.serviceID, raw)
	if err != nil {
		return apimNodeError(n, "%s", err.Error())
	}
	if _, _, err := apimCompileValue(substituted); err != nil {
		return apimNodeError(n, "%s", err.Error())
	}
	return nil
}

func apimRequireAttrs(names ...string) func(*apimPolicyNode, string, *apimPolicyValidator) error {
	return func(n *apimPolicyNode, _ string, _ *apimPolicyValidator) error {
		for _, name := range names {
			if _, ok := n.attr(name); !ok {
				return apimNodeError(n, "the '%s' attribute is required", name)
			}
		}
		return nil
	}
}

func apimCheckText(n *apimPolicyNode, _ string, _ *apimPolicyValidator) error {
	if n.Text == "" || len(n.Children) > 0 {
		return apimNodeError(n, "the element requires a value")
	}
	return nil
}

func apimCheckForwardRequest(n *apimPolicyNode, _ string, _ *apimPolicyValidator) error {
	_, timeout := n.attr("timeout")
	_, timeoutMs := n.attr("timeout-ms")
	if timeout && timeoutMs {
		return apimNodeError(n, "specify either 'timeout' or 'timeout-ms', not both")
	}
	if version, ok := n.attr("http-version"); ok && version != "1" {
		return apimNodeError(n, "the 'http-version' value '%s' is not supported", version)
	}
	for _, name := range []string{"fail-on-error-status-code", "buffer-response"} {
		if value, ok := n.attr(name); ok && strings.HasPrefix(value, "@") {
			return apimNodeError(n, "policy expressions aren't allowed in the '%s' attribute", name)
		}
	}
	return nil
}

func apimCheckSetBackendService(n *apimPolicyNode, _ string, _ *apimPolicyValidator) error {
	_, base := n.attr("base-url")
	_, id := n.attr("backend-id")
	if base == id {
		return apimNodeError(n, "one of 'base-url' or 'backend-id' must be present")
	}
	for _, a := range n.Attrs {
		if strings.HasPrefix(a.Name.Local, "sf-") {
			return apimNodeError(n, "the '%s' attribute is not supported", a.Name.Local)
		}
	}
	return nil
}

func apimCheckSetNamed(policy string) func(*apimPolicyNode, string, *apimPolicyValidator) error {
	return func(n *apimPolicyNode, _ string, _ *apimPolicyValidator) error {
		if _, ok := n.attr("name"); !ok {
			return apimNodeError(n, "the 'name' attribute is required")
		}
		action, _ := n.attr("exists-action")
		switch action {
		case "", "override", "skip", "append", "delete":
		default:
			if !strings.HasPrefix(action, "@") {
				return apimNodeError(n, "'%s' is not a valid 'exists-action'", action)
			}
		}
		for _, c := range n.Children {
			if c.Name != "value" {
				return apimNodeError(c, "'%s' is not allowed in '%s'", c.Name, policy)
			}
		}
		if policy == "set-query-parameter" && len(n.Children) == 0 && action != "delete" {
			return apimNodeError(n, "the 'value' element is required")
		}
		return nil
	}
}

func apimCheckSetBody(n *apimPolicyNode, _ string, _ *apimPolicyValidator) error {
	if template, ok := n.attr("template"); ok {
		return apimNodeError(n, "the template '%s' is not supported", template)
	}
	return nil
}

func apimCheckChoose(n *apimPolicyNode, section string, v *apimPolicyValidator) error {
	whens := 0
	for i, c := range n.Children {
		switch c.Name {
		case "when":
			if i > 0 && n.Children[i-1].Name == "otherwise" {
				return apimNodeError(c, "'when' must precede 'otherwise'")
			}
			if _, ok := c.attr("condition"); !ok {
				return apimNodeError(c, "the 'condition' attribute is required")
			}
			whens++
		case "otherwise":
			if i != len(n.Children)-1 {
				return apimNodeError(c, "only one 'otherwise' is allowed, after every 'when'")
			}
		default:
			return apimNodeError(c, "'%s' is not allowed in 'choose'", c.Name)
		}
		for _, a := range c.Attrs {
			if err := v.value(c, a.Value); err != nil {
				return err
			}
		}
		if err := v.statements(c.Children, section); err != nil {
			return err
		}
	}
	if whens == 0 {
		return apimNodeError(n, "the policy must contain at least one 'when' element")
	}
	return nil
}

func apimCheckReturnResponse(n *apimPolicyNode, _ string, v *apimPolicyValidator) error {
	if _, ok := n.attr("response-variable-name"); ok {
		return apimNodeError(n, "the 'response-variable-name' attribute is not supported")
	}
	for _, c := range n.Children {
		switch c.Name {
		case "set-status", "set-header", "set-body":
		default:
			return apimNodeError(c, "'%s' is not allowed in 'return-response'", c.Name)
		}
	}
	// The children run against the response being returned, in any section
	// their own policies allow.
	for _, c := range n.Children {
		rule := apimPolicyRules[c.Name]
		if err := rule.check(c, "outbound", v); err != nil {
			return err
		}
		for _, a := range c.Attrs {
			if err := v.value(c, a.Value); err != nil {
				return err
			}
		}
		if len(c.Children) == 0 {
			if err := v.value(c, c.Text); err != nil {
				return err
			}
		}
		for _, value := range c.Children {
			if err := v.value(value, value.Text); err != nil {
				return err
			}
		}
	}
	return nil
}

func apimCheckMockResponse(n *apimPolicyNode, _ string, _ *apimPolicyValidator) error {
	for _, a := range n.Attrs {
		if strings.HasPrefix(a.Value, "@") {
			return apimNodeError(n, "policy expressions can't be used in attribute values for this policy")
		}
	}
	if code, ok := n.attr("status-code"); ok {
		if _, err := strconv.Atoi(code); err != nil {
			return apimNodeError(n, "'%s' is not a status code", code)
		}
	}
	return nil
}

var apimNamedValueRef = regexp.MustCompile(`\{\{([^{}]+)\}\}`)

// apimSubstituteNamedValues replaces each {{name}} with the named value
// whose display name or identifier it gives.
func apimSubstituteNamedValues(serviceID, s string) (string, error) {
	if !strings.Contains(s, "{{") {
		return s, nil
	}
	var missing error
	out := apimNamedValueRef.ReplaceAllStringFunc(s, func(ref string) string {
		name := strings.TrimSpace(ref[2 : len(ref)-2])
		value, ok := apimNamedValueByName(serviceID, name)
		if !ok && missing == nil {
			missing = fmt.Errorf("cannot find a property '%s'", name)
		}
		return value
	})
	return out, missing
}

func apimNamedValueByName(serviceID, name string) (string, bool) {
	prefix := strings.ToLower(serviceID + "/namedValues/")
	for _, nv := range apimNamedValues.List() {
		if !strings.HasPrefix(strings.ToLower(nv.ID), prefix) {
			continue
		}
		display, _ := nv.Properties["displayName"].(string)
		if !strings.EqualFold(display, name) && !strings.EqualFold(nv.Name, name) {
			continue
		}
		value, ok := nv.Properties["value"].(string)
		return value, ok
	}
	return "", false
}

// apimExprCache holds compiled expressions by source. A named value's new
// value yields new sources, so the cache starts over once it holds
// apimExprCacheLimit of them rather than growing with every edit.
const apimExprCacheLimit = 4096

var (
	apimExprCache     sync.Map // source → *apimExpr
	apimExprCacheSize atomic.Int64
)

// apimCompileValue compiles a value that is a policy expression; a literal
// value compiles to nil.
func apimCompileValue(raw string) (*apimExpr, bool, error) {
	s := strings.TrimSpace(raw)
	block := strings.HasPrefix(s, "@{")
	if !block && !strings.HasPrefix(s, "@(") {
		return nil, false, nil
	}
	if cached, ok := apimExprCache.Load(s); ok {
		if e, isExpr := cached.(*apimExpr); isExpr {
			return e, true, nil
		}
	}
	close := byte(')')
	if block {
		close = '}'
	}
	end, err := scanBalanced(s, 2, close)
	if err != nil {
		return nil, true, err
	}
	if end != len(s)-1 {
		return nil, true, errors.New("when expressions are used, the whole value must be an expression")
	}
	e, err := compileApimExpr(s[2:end], block)
	if err != nil {
		return nil, true, err
	}
	if err := checkApimExpr(e); err != nil {
		return nil, true, err
	}
	if apimExprCacheSize.Add(1) > apimExprCacheLimit {
		apimExprCache.Clear()
		apimExprCacheSize.Store(1)
	}
	apimExprCache.Store(s, e)
	return e, true, nil
}

// The policy documents a service keeps, parsed once per stored version.
var apimPolicyDocs sync.Map // lowercased policy ID → apimCachedPolicy

type apimCachedPolicy struct {
	format, value string
	doc           *apimPolicyDoc
}

// apimStoredPolicy returns the parsed document at the policy resource path,
// or false when the scope has none.
func apimStoredPolicy(serviceID, policyPath string) (*apimPolicyDoc, bool, error) {
	c, ok := apimChildren.Get(strings.ToLower(policyPath))
	if !ok {
		return nil, false, nil
	}
	value, _ := c.Properties["value"].(string)
	format, _ := c.Properties["format"].(string)
	key := strings.ToLower(policyPath)
	if cached, ok := apimPolicyDocs.Load(key); ok {
		if c, isPolicy := cached.(apimCachedPolicy); isPolicy && c.format == format && c.value == value {
			return c.doc, true, nil
		}
	}
	doc, err := compileApimPolicy(serviceID, value, format)
	if err != nil {
		return nil, true, err
	}
	apimPolicyDocs.Store(key, apimCachedPolicy{format: format, value: value, doc: doc})
	return doc, true, nil
}

func apimRegisterPolicies(srv *sim.Server, parent, typeStr string) {
	item := parent + "/{policy}"
	srv.HandleFunc("PUT "+item, apimPolicyPut(typeStr))
	srv.HandleFunc("GET "+item, apimPolicyGet)
	srv.HandleFunc("HEAD "+item, apimChildHead)
	srv.HandleFunc("DELETE "+item, apimChildDelete)
	srv.HandleFunc("GET "+parent, apimChildList)
}

func apimPolicyPut(typeStr string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if sim.PathParam(r, "policy") != "policy" {
			AzureErrorf(w, "ValidationError", http.StatusBadRequest, "'%s' is not a valid policy identifier; the only identifier is 'policy'.", sim.PathParam(r, "policy"))
			return
		}
		serviceID := apimServiceID(sim.PathParam(r, "subscriptionId"), sim.PathParam(r, "resourceGroupName"), sim.PathParam(r, "name"))
		if _, ok := apimServices.Get(serviceID); !ok {
			AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "service not found")
			return
		}
		var req struct {
			Properties map[string]any `json:"properties"`
		}
		if err := sim.ReadJSON(r, &req); err != nil {
			AzureError(w, "BadRequest", err.Error(), http.StatusBadRequest)
			return
		}
		value, ok := req.Properties["value"].(string)
		if !ok {
			AzureErrorf(w, "ValidationError", http.StatusBadRequest, "Property \"value\" is required for %s.", typeStr)
			return
		}
		format, _ := req.Properties["format"].(string)
		switch format {
		case "":
			format = "xml"
		case "xml", "rawxml":
		case "xml-link", "rawxml-link":
			AzureErrorf(w, "ValidationError", http.StatusBadRequest, "The policy format '%s' is not supported.", format)
			return
		default:
			AzureErrorf(w, "ValidationError", http.StatusBadRequest, "'%s' is not a valid policy format.", format)
			return
		}
		if _, err := compileApimPolicy(serviceID, value, format); err != nil {
			apimPolicyValidationError(w, err)
			return
		}
		path := apimReqPath(r)
		c := apimChild{ID: path, Name: apimLastSeg(path), Type: typeStr, Properties: map[string]any{"format": format, "value": value}}
		_, existed := apimChildren.Get(strings.ToLower(path))
		apimChildren.Put(strings.ToLower(path), c)
		status := http.StatusCreated
		if existed {
			status = http.StatusOK
		}
		sim.WriteJSON(w, status, apimPolicyView(c, r.URL.Query().Get("format")))
	}
}

// apimPolicyView renders a stored policy in the export format asked for.
func apimPolicyView(c apimChild, format string) apimChild {
	if format == "" {
		format = "xml"
	}
	value, _ := c.Properties["value"].(string)
	stored, _ := c.Properties["format"].(string)
	switch {
	case stored == "rawxml" && format == "xml":
		if converted, err := apimPolicyToXML(value); err == nil {
			value = converted
		}
	case stored != "rawxml" && format == "rawxml":
		value = apimPolicyToRaw(value)
	}
	props := map[string]any{"format": format, "value": value}
	return apimChild{ID: c.ID, Name: c.Name, Type: c.Type, Properties: props}
}

func apimPolicyGet(w http.ResponseWriter, r *http.Request) {
	path := apimReqPath(r)
	c, ok := apimChildren.Get(strings.ToLower(path))
	if !ok {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "resource %q not found", apimLastSeg(path))
		return
	}
	format := r.URL.Query().Get("format")
	if format != "" && format != "xml" && format != "rawxml" {
		AzureErrorf(w, "ValidationError", http.StatusBadRequest, "'%s' is not a valid policy export format.", format)
		return
	}
	sim.WriteJSON(w, http.StatusOK, apimPolicyView(c, format))
}

// apimPolicyValidationError writes the ValidationError the service answers
// a document it refuses with.
func apimPolicyValidationError(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"code":    "ValidationError",
			"message": "One or more fields contain incorrect values:",
			"details": []map[string]string{{"code": "ValidationError", "target": "representation", "message": err.Error()}},
		},
	})
}
