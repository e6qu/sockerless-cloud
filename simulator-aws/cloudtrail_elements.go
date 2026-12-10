package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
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

type cloudTrailQueryKind byte

const (
	ctqString cloudTrailQueryKind = iota + 1
	ctqNumber
	ctqBoolean
	ctqTimestamp
	ctqStructure
	ctqList
	ctqMap
)

// cloudTrailQueryMember is a member of an awsQuery shape: a structure's
// member, a list's element, or a map's key or value. Wire is the name on the
// wire when the model's xmlName gives one other than Name; Shape names the
// structure, list or map a member of that kind holds.
type cloudTrailQueryMember struct {
	Name, Wire string
	Kind       cloudTrailQueryKind
	Shape      string
	Sensitive  bool
}

func (m cloudTrailQueryMember) wire() string {
	if m.Wire != "" {
		return m.Wire
	}
	return m.Name
}

type cloudTrailQueryModel struct {
	Operations map[string][2]string
	Shapes     map[string][]cloudTrailQueryMember
}

// cloudTrailWithheld is what organizations-cloudtrail.md.gz shows in place of a
// sensitive value.
const cloudTrailWithheld = "****"

// cloudTrailElementMaxBytes is the size past which
// cloudtrail-event-reference-record-contents says CloudTrail omits a record's
// requestParameters or responseElements.
const cloudTrailElementMaxBytes = 100 << 10

func cloudTrailElementLimit(elements json.RawMessage) json.RawMessage {
	if len(elements) > cloudTrailElementMaxBytes {
		return nil
	}
	return elements
}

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

// cloudTrailQueryElements returns an awsQuery call's requestParameters and
// responseElements as the IAM records of cloudtrail-log-file-examples show
// them: the form's members, and the members of the response's
// <Operation>Result, under lower camel case names. ok is false for a request
// whose Version names no vendored awsQuery model.
func cloudTrailQueryElements(r *http.Request, eventName string, reqBody []byte, status int, respBody []byte) (request, response json.RawMessage, ok bool) {
	form := r.URL.Query()
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") {
		body, err := url.ParseQuery(string(reqBody))
		if err != nil {
			return nil, nil, false
		}
		for k, v := range body {
			form[k] = append(form[k], v...)
		}
	}
	model, known := cloudTrailQueryModels[form.Get("Version")]
	if !known {
		return nil, nil, false
	}
	shapes := model.Operations[eventName]
	if shapes[0] != "" {
		if members, found := cloudTrailQueryForm(form, "", cloudTrailQueryMember{Kind: ctqStructure, Shape: shapes[0]}, model); found {
			request = cloudTrailMarshalElements(members)
		}
	}
	if status < 300 && shapes[1] != "" {
		if result := cloudTrailQueryResult(respBody, eventName+"Result"); result != nil {
			if members := cloudTrailQueryXML(result, cloudTrailQueryMember{Kind: ctqStructure, Shape: shapes[1]}, model); members != nil {
				response = cloudTrailMarshalElements(members)
			}
		}
	}
	return request, response, true
}

func cloudTrailMarshalElements(members any) json.RawMessage {
	if object, isObject := members.(map[string]any); isObject && len(object) == 0 {
		return nil
	}
	elements, err := json.Marshal(members)
	if err != nil {
		return nil
	}
	return elements
}

// cloudTrailQueryForm reads the value at key from an awsQuery form: a
// structure's members at key.Member, a list's elements at key.member.N and a
// map's entries at key.entry.N.key and key.entry.N.value, where the model's
// xmlName renames a segment. An empty list arrives as key with an empty value.
func cloudTrailQueryForm(form url.Values, key string, m cloudTrailQueryMember, model cloudTrailQueryModel) (any, bool) {
	join := func(segment string) string {
		if key == "" {
			return segment
		}
		return key + "." + segment
	}
	switch m.Kind {
	case ctqStructure:
		out := map[string]any{}
		for _, member := range model.Shapes[m.Shape] {
			if value, found := cloudTrailQueryForm(form, join(member.wire()), member, model); found {
				out[cloudTrailMemberName(member.Name)] = value
			}
		}
		if len(out) == 0 {
			return nil, false
		}
		if m.Sensitive {
			return cloudTrailWithheld, true
		}
		return out, true
	case ctqList:
		element := model.Shapes[m.Shape][0]
		out := []any{}
		for i := 1; ; i++ {
			value, found := cloudTrailQueryForm(form, join(element.wire()+"."+strconv.Itoa(i)), element, model)
			if !found {
				break
			}
			out = append(out, value)
		}
		if len(out) == 0 {
			if values, present := form[key]; !present || len(values) == 0 || values[0] != "" {
				return nil, false
			}
		}
		if m.Sensitive {
			return cloudTrailWithheld, true
		}
		return out, true
	case ctqMap:
		entry := model.Shapes[m.Shape]
		out := map[string]any{}
		for i := 1; ; i++ {
			prefix := join("entry." + strconv.Itoa(i))
			k, found := form[prefix+"."+entry[0].wire()]
			if !found || len(k) == 0 {
				break
			}
			value, _ := cloudTrailQueryForm(form, prefix+"."+entry[1].wire(), entry[1], model)
			out[k[0]] = value
		}
		if len(out) == 0 {
			return nil, false
		}
		if m.Sensitive {
			return cloudTrailWithheld, true
		}
		return out, true
	}
	values, found := form[key]
	if !found || len(values) == 0 {
		return nil, false
	}
	return cloudTrailQueryScalar(values[0], m), true
}

func cloudTrailQueryScalar(text string, m cloudTrailQueryMember) any {
	if m.Sensitive {
		return cloudTrailWithheld
	}
	switch m.Kind {
	case ctqNumber:
		if _, err := strconv.ParseFloat(text, 64); err == nil {
			return json.Number(text)
		}
	case ctqBoolean:
		if b, err := strconv.ParseBool(text); err == nil {
			return b
		}
	case ctqTimestamp:
		return cloudTrailTimestamp(text)
	}
	return text
}

type cloudTrailXMLNode struct {
	name     string
	text     strings.Builder
	children []*cloudTrailXMLNode
}

func (n *cloudTrailXMLNode) child(name string) *cloudTrailXMLNode {
	for _, c := range n.children {
		if c.name == name {
			return c
		}
	}
	return nil
}

// cloudTrailQueryResult returns the element named result in an awsQuery
// response, or nil when the response carries none.
func cloudTrailQueryResult(body []byte, result string) *cloudTrailXMLNode {
	decoder := xml.NewDecoder(bytes.NewReader(body))
	var stack []*cloudTrailXMLNode
	for {
		token, err := decoder.Token()
		if err != nil {
			return nil
		}
		switch t := token.(type) {
		case xml.StartElement:
			node := &cloudTrailXMLNode{name: t.Name.Local}
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.children = append(parent.children, node)
			}
			stack = append(stack, node)
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text.Write(t)
			}
		case xml.EndElement:
			node := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if node.name == result && len(stack) == 1 {
				return node
			}
		}
	}
}

// cloudTrailQueryXML reads node as m: a list's elements are its children
// named for the element, a map's are its entry children.
func cloudTrailQueryXML(node *cloudTrailXMLNode, m cloudTrailQueryMember, model cloudTrailQueryModel) any {
	if m.Sensitive {
		return cloudTrailWithheld
	}
	switch m.Kind {
	case ctqStructure:
		out := map[string]any{}
		for _, member := range model.Shapes[m.Shape] {
			if c := node.child(member.wire()); c != nil {
				out[cloudTrailMemberName(member.Name)] = cloudTrailQueryXML(c, member, model)
			}
		}
		return out
	case ctqList:
		element := model.Shapes[m.Shape][0]
		out := []any{}
		for _, c := range node.children {
			if c.name == element.wire() {
				out = append(out, cloudTrailQueryXML(c, element, model))
			}
		}
		return out
	case ctqMap:
		entry := model.Shapes[m.Shape]
		out := map[string]any{}
		for _, c := range node.children {
			key, value := c.child(entry[0].wire()), c.child(entry[1].wire())
			if c.name != "entry" || key == nil {
				continue
			}
			if value == nil {
				out[key.text.String()] = nil
				continue
			}
			out[key.text.String()] = cloudTrailQueryXML(value, entry[1], model)
		}
		return out
	}
	return cloudTrailQueryScalar(node.text.String(), m)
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
