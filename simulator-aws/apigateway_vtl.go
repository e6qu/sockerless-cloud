package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/e6qu/sockerless-cloud/sim/jsonpath"
	"github.com/e6qu/sockerless-cloud/sim/velocity"
)

// Amazon API Gateway's mapping templates run on Velocity with the variables
// apigw-mapping-template-reference lists: $input over a payload, $util,
// $context and $stageVariables.

// apigwJSONObject is a decoded JSON object that keeps its members' order,
// as JSONPath and $input.json read them.
type apigwJSONObject struct {
	keys   []string
	values map[string]any
}

func (o *apigwJSONObject) Keys() []string { return o.keys }

func (o *apigwJSONObject) Get(key string) (any, bool) {
	v, ok := o.values[key]
	return v, ok
}

// apigwDecodeJSON decodes a document into objects that keep their order,
// arrays as []any and numbers as json.Number.
func apigwDecodeJSON(data []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := apigwDecodeValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("unexpected data after the JSON value")
	}
	return v, nil
}

func apigwDecodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			obj := &apigwJSONObject{values: map[string]any{}}
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, fmt.Errorf("unexpected %v where a member name belongs", keyTok)
				}
				v, err := apigwDecodeValue(dec)
				if err != nil {
					return nil, err
				}
				if _, seen := obj.values[key]; !seen {
					obj.keys = append(obj.keys, key)
				}
				obj.values[key] = v
			}
			_, err := dec.Token()
			return obj, err
		case '[':
			list := []any{}
			for dec.More() {
				v, err := apigwDecodeValue(dec)
				if err != nil {
					return nil, err
				}
				list = append(list, v)
			}
			_, err := dec.Token()
			return list, err
		}
	}
	return tok, nil
}

// apigwEncodeJSON writes a decoded value back as JSON, members in order and
// numbers as written.
func apigwEncodeJSON(b *strings.Builder, v any) {
	switch t := v.(type) {
	case *apigwJSONObject:
		b.WriteByte('{')
		for i, k := range t.keys {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(apigwJSONString(k))
			b.WriteByte(':')
			apigwEncodeJSON(b, t.values[k])
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, item := range t {
			if i > 0 {
				b.WriteByte(',')
			}
			apigwEncodeJSON(b, item)
		}
		b.WriteByte(']')
	case json.Number:
		b.WriteString(t.String())
	case string:
		b.WriteString(apigwJSONString(t))
	case bool:
		b.WriteString(strconv.FormatBool(t))
	case nil:
		b.WriteString("null")
	default:
		out, _ := json.Marshal(t)
		b.Write(out)
	}
}

// apigwVelocityValue converts a decoded value into the template's values: a
// LinkedHashMap, an ArrayList, an Integer or Long, a Double.
func apigwVelocityValue(v any) any {
	switch t := v.(type) {
	case *apigwJSONObject:
		m := velocity.NewMap()
		for _, k := range t.keys {
			m.Put(k, apigwVelocityValue(t.values[k]))
		}
		return m
	case []any:
		items := make([]any, len(t))
		for i, item := range t {
			items[i] = apigwVelocityValue(item)
		}
		return velocity.NewList(items...)
	case json.Number:
		if n, err := t.Int64(); err == nil {
			return n
		}
		f, _ := t.Float64()
		return f
	}
	return v
}

// apigwJSONPathSelect evaluates a JSONPath over a payload: a definite path
// selects its value, any other path the list of its matches.
func apigwJSONPathSelect(body []byte, expr string) (any, bool, error) {
	path, err := jsonpath.Compile(expr)
	if err != nil {
		return nil, false, err
	}
	doc, err := apigwDecodeJSON(body)
	if err != nil {
		if len(bytes.TrimSpace(body)) == 0 {
			doc = &apigwJSONObject{values: map[string]any{}}
		} else {
			return nil, false, fmt.Errorf("the payload is not JSON: %w", err)
		}
	}
	found := path.Find(doc)
	if path.Definite() {
		if len(found) == 0 {
			return nil, false, nil
		}
		return found[0], true, nil
	}
	if found == nil {
		found = []any{}
	}
	return found, true, nil
}

// apigwBodyJSONPath reads a parameter mapping's body JSONPath as a string:
// a string as it is, anything else as JSON.
func apigwBodyJSONPath(body []byte, expr string) (string, bool) {
	v, ok, err := apigwJSONPathSelect(body, expr)
	if err != nil || !ok {
		return "", false
	}
	if s, isString := v.(string); isString {
		return s, true
	}
	var b strings.Builder
	apigwEncodeJSON(&b, v)
	return b.String(), true
}

// apigwInput is $input over one payload; params are the method request's
// whichever payload it reads.
type apigwInput struct {
	x    *apigwExecution
	body []byte
}

func (in apigwInput) Get(name string) (any, bool) {
	if name == "body" {
		return string(in.body), true
	}
	return nil, false
}

func (in apigwInput) Method(name string, args []any) (any, bool, error) {
	switch {
	case name == "json" && len(args) == 1:
		v, ok, err := apigwJSONPathSelect(in.body, fmt.Sprint(args[0]))
		if err != nil {
			return nil, true, err
		}
		if !ok {
			return "", true, nil
		}
		var b strings.Builder
		apigwEncodeJSON(&b, v)
		return b.String(), true, nil
	case name == "path" && len(args) == 1:
		v, ok, err := apigwJSONPathSelect(in.body, fmt.Sprint(args[0]))
		if err != nil || !ok {
			return nil, true, err
		}
		return apigwVelocityValue(v), true, nil
	case name == "params" && len(args) == 0:
		return apigwParamsMap(in.x), true, nil
	case name == "params" && len(args) == 1:
		key := fmt.Sprint(args[0])
		if v, ok := in.x.pathParams[key]; ok {
			return v, true, nil
		}
		if values, ok := in.x.query[key]; ok && len(values) > 0 {
			return values[len(values)-1], true, nil
		}
		if values := in.x.header.Values(key); len(values) > 0 {
			return values[len(values)-1], true, nil
		}
		return "", true, nil
	case name == "getBody" && len(args) == 0:
		return string(in.body), true, nil
	}
	return nil, false, nil
}

func apigwParamsMap(x *apigwExecution) *velocity.Map {
	path := velocity.NewMap()
	for _, k := range apigwSortedKeys(x.pathParams) {
		path.Put(k, x.pathParams[k])
	}
	query := velocity.NewMap()
	for _, k := range apigwSortedKeys(x.query) {
		if values := x.query[k]; len(values) > 0 {
			query.Put(k, values[len(values)-1])
		}
	}
	header := velocity.NewMap()
	for _, k := range apigwSortedKeys(x.header) {
		if values := x.header[k]; len(values) > 0 {
			header.Put(k, values[len(values)-1])
		}
	}
	params := velocity.NewMap()
	params.Put("path", path)
	params.Put("querystring", query)
	params.Put("header", header)
	return params
}

// apigwUtil is $util.
type apigwUtil struct{}

func (apigwUtil) Method(name string, args []any) (any, bool, error) {
	if len(args) != 1 {
		return nil, false, nil
	}
	s := fmt.Sprint(args[0])
	switch name {
	case "escapeJavaScript":
		return apigwEscapeJavaScript(s), true, nil
	case "parseJson":
		v, err := apigwDecodeJSON([]byte(s))
		if err != nil {
			return nil, true, fmt.Errorf("$util.parseJson: %w", err)
		}
		return apigwVelocityValue(v), true, nil
	case "urlEncode":
		return apigwURLEncode(s), true, nil
	case "urlDecode":
		decoded, err := url.QueryUnescape(s)
		if err != nil {
			return nil, true, fmt.Errorf("$util.urlDecode: %w", err)
		}
		return decoded, true, nil
	case "base64Encode":
		return base64.StdEncoding.EncodeToString([]byte(s)), true, nil
	case "base64Decode":
		decoded, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return nil, true, fmt.Errorf("$util.base64Decode: %w", err)
		}
		return string(decoded), true, nil
	}
	return nil, false, nil
}

// apigwEscapeJavaScript escapes a string by JavaScript string rules, as
// Apache Commons Lang's StringEscapeUtils.escapeJavaScript does: quotes,
// backslash and slash take a backslash, control characters their escape
// and every character past ASCII its \u form.
func apigwEscapeJavaScript(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\'', '"', '\\', '/':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\b':
			b.WriteString(`\b`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			switch {
			case r < 0x20:
				fmt.Fprintf(&b, `\u%04X`, r)
			case r > 0x7f:
				if r > 0xffff {
					hi, lo := apigwSurrogates(r)
					fmt.Fprintf(&b, `\u%04X\u%04X`, hi, lo)
				} else {
					fmt.Fprintf(&b, `\u%04X`, r)
				}
			default:
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func apigwSurrogates(r rune) (rune, rune) {
	r -= 0x10000
	return 0xD800 + (r>>10)&0x3ff, 0xDC00 + r&0x3ff
}

// apigwURLEncode encodes as Java's URLEncoder does in UTF-8: letters, digits
// and ".-*_" stay, a space becomes "+", every other byte "%XX".
func apigwURLEncode(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-', c == '*', c == '_':
			b.WriteByte(c)
		case c == ' ':
			b.WriteByte('+')
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// apigwContextVariable is $context as a template sees it, with the
// requestOverride and responseOverride maps a template sets.
func apigwContextVariable(x *apigwExecution) *velocity.Map {
	ctx := apigwMapValue(apigwContext(x))
	request := velocity.NewMap()
	request.Put("header", velocity.NewMap())
	request.Put("path", velocity.NewMap())
	request.Put("querystring", velocity.NewMap())
	ctx.Put("requestOverride", request)
	response := velocity.NewMap()
	response.Put("header", velocity.NewMap())
	ctx.Put("responseOverride", response)
	return ctx
}

func apigwMapValue(m map[string]any) *velocity.Map {
	out := velocity.NewMap()
	for _, k := range apigwSortedKeys(m) {
		switch v := m[k].(type) {
		case map[string]any:
			out.Put(k, apigwMapValue(v))
		case map[string]string:
			inner := velocity.NewMap()
			for _, ik := range apigwSortedKeys(v) {
				inner.Put(ik, v[ik])
			}
			out.Put(k, inner)
		default:
			out.Put(k, v)
		}
	}
	return out
}

var apigwTemplates sync.Map // template source → *velocity.Template

func apigwParseTemplate(src string) (*velocity.Template, error) {
	if cached, ok := apigwTemplates.Load(src); ok {
		if t, ok := cached.(*velocity.Template); ok {
			return t, nil
		}
	}
	t, err := velocity.Parse("mapping template", src)
	if err != nil {
		return nil, err
	}
	apigwTemplates.Store(src, t)
	return t, nil
}

// apigwRender renders a mapping template over a payload and returns the
// $context it ran with, whose override maps the template may have set.
func apigwRender(x *apigwExecution, src string, body []byte) (string, *velocity.Map, error) {
	tmpl, err := apigwParseTemplate(src)
	if err != nil {
		return "", nil, err
	}
	stageVars := velocity.NewMap()
	for _, k := range apigwSortedKeys(x.stageVars) {
		stageVars.Put(k, x.stageVars[k])
	}
	ctx := apigwContextVariable(x)
	var out strings.Builder
	err = tmpl.Execute(&out, map[string]any{
		"input":          apigwInput{x: x, body: body},
		"util":           apigwUtil{},
		"context":        ctx,
		"stageVariables": stageVars,
	})
	return out.String(), ctx, err
}

// apigwOverrideMap reads one of the override maps a template set under
// $context.
func apigwOverrideMap(ctx *velocity.Map, section, name string) map[string]string {
	out := map[string]string{}
	s, _ := ctx.Get(section)
	sm, ok := s.(*velocity.Map)
	if !ok {
		return out
	}
	m, _ := sm.Get(name)
	mm, ok := m.(*velocity.Map)
	if !ok {
		return out
	}
	for _, k := range mm.Keys() {
		v, _ := mm.Get(k)
		out[k] = fmt.Sprint(v)
	}
	return out
}

// apigwRequestOverrides are the integration request values a request
// template set under $context.requestOverride.
type apigwRequestOverrides struct {
	header, query, path map[string]string
}

func apigwRenderRequestTemplate(x *apigwExecution, src string, body []byte) (string, apigwRequestOverrides, error) {
	out, ctx, err := apigwRender(x, src, body)
	if err != nil {
		return "", apigwRequestOverrides{}, err
	}
	return out, apigwRequestOverrides{
		header: apigwOverrideMap(ctx, "requestOverride", "header"),
		query:  apigwOverrideMap(ctx, "requestOverride", "querystring"),
		path:   apigwOverrideMap(ctx, "requestOverride", "path"),
	}, nil
}

func apigwRenderResponseTemplate(x *apigwExecution, src string, body []byte, overrides *apigwOverrides) (string, error) {
	out, ctx, err := apigwRender(x, src, body)
	if err != nil {
		return "", err
	}
	overrides.header = apigwOverrideMap(ctx, "responseOverride", "header")
	if s, ok := ctx.Get("responseOverride"); ok {
		if sm, ok := s.(*velocity.Map); ok {
			if status, ok := sm.Get("status"); ok {
				if code, err := strconv.Atoi(fmt.Sprint(status)); err == nil {
					overrides.status = code
				}
			}
		}
	}
	return out, nil
}
