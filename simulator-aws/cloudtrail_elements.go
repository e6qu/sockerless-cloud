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
	// Withheld replaces a sensitive value where the service's records show
	// other than cloudTrailWithheld.
	Withheld string
}

func (m cloudTrailQueryModel) withheld() string {
	if m.Withheld != "" {
		return m.Withheld
	}
	return cloudTrailWithheld
}

type cloudTrailRESTBinding byte

const (
	ctrBody cloudTrailRESTBinding = iota + 1
	ctrLabel
	ctrQuery
	ctrHeader
	ctrPayload
)

// cloudTrailRESTMember is a member of a restJson1 operation's input or output:
// where it travels, its query parameter or header name, and the kind of its
// value or, for a list, of its elements.
type cloudTrailRESTMember struct {
	Name, Wire string
	Binding    cloudTrailRESTBinding
	Kind       cloudTrailQueryKind
	List       bool
}

type cloudTrailRESTOperation struct {
	Path              string
	In, Out           []cloudTrailRESTMember
	InPaths, OutPaths map[string]cloudTrailElementKind
}

// cloudTrailRESTModelBySource names the restJson1 or restXml model the
// recorder reads for an event source.
var cloudTrailRESTModelBySource = map[string]string{
	"lambda.amazonaws.com":            "lambda",
	"elasticfilesystem.amazonaws.com": "efs",
	"route53.amazonaws.com":           "route-53",
	"cloudfront.amazonaws.com":        "cloudfront",
}

// cloudTrailWithheldBySource is what cloudfront-logging-using-cloudtrail shows
// in place of a sensitive value, such as a distribution's comment.
var cloudTrailWithheldBySource = map[string]string{
	"cloudfront.amazonaws.com": "HIDDEN_DUE_TO_SECURITY_REASONS",
}

// cloudTrailRESTOmitted lists, per event source and operation, the members
// lambda-logging-using-cloudtrail says CloudTrail leaves out of
// requestParameters; a dot steps into a structure.
var cloudTrailRESTOmitted = map[string]map[string][]string{
	"lambda.amazonaws.com": {
		"CreateFunction":              {"Environment", "Code.ZipFile"},
		"PublishLayerVersion":         {"Content.ZipFile"},
		"UpdateFunctionCode":          {"ZipFile"},
		"UpdateFunctionConfiguration": {"Environment"},
	},
}

// cloudTrailEventNames is, per event source, the eventName CloudTrail records
// for an operation where the two differ (lambda-logging-using-cloudtrail).
var cloudTrailEventNames = map[string]map[string]string{
	"lambda.amazonaws.com": {
		"AddPermission":               "AddPermission20150331v2",
		"CreateAlias":                 "CreateAlias20150331",
		"CreateEventSourceMapping":    "CreateEventSourceMapping20150331",
		"CreateFunction":              "CreateFunction20150331",
		"DeleteAlias":                 "DeleteAlias20150331",
		"DeleteEventSourceMapping":    "DeleteEventSourceMapping20150331",
		"DeleteFunction":              "DeleteFunction20150331",
		"DeleteFunctionConcurrency":   "DeleteFunctionConcurrency20171031",
		"GetAlias":                    "GetAlias20150331",
		"PublishLayerVersion":         "PublishLayerVersion20181031",
		"PublishVersion":              "PublishVersion20150331",
		"PutFunctionConcurrency":      "PutFunctionConcurrency20171031",
		"RemovePermission":            "RemovePermission20150331v2",
		"TagResource":                 "TagResource20170331v2",
		"UntagResource":               "UntagResource20170331v2",
		"UpdateAlias":                 "UpdateAlias20150331",
		"UpdateEventSourceMapping":    "UpdateEventSourceMapping20150331",
		"UpdateFunctionCode":          "UpdateFunctionCode20150331v2",
		"UpdateFunctionConfiguration": "UpdateFunctionConfiguration20150331v2",
	},
}

func cloudTrailEventName(source, operation string) string {
	if name, renamed := cloudTrailEventNames[source][operation]; renamed {
		return name
	}
	return operation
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

// cloudTrailRESTElements returns a restJson1 or restXml call's
// requestParameters and responseElements as lambda-logging-using-cloudtrail,
// efs-logging-using-cloudtrail and route53-logging-using-cloudtrail show them:
// every member, whether it travels in the path, the query string, a header or
// the body, under its lower camel case name, a wrapped XML list as an array.
// ok is false for a source whose model the recorder does not read.
func cloudTrailRESTElements(r *http.Request, source, operation string, reqBody []byte, status int, respHeader http.Header, respBody []byte) (request, response json.RawMessage, ok bool) {
	model, known := cloudTrailRESTModelBySource[source]
	if !known {
		return nil, nil, false
	}
	op, known := cloudTrailRESTOperations[model][operation]
	if !known {
		return nil, nil, false
	}
	labels := cloudTrailRESTLabels(op.Path, r.URL.EscapedPath())
	query := r.URL.Query()
	in := map[string]any{}
	for _, m := range op.In {
		switch m.Binding {
		case ctrLabel:
			if value, found := labels[m.Name]; found {
				in[m.Name] = cloudTrailQueryScalar(value, cloudTrailQueryMember{Kind: m.Kind})
			}
		case ctrQuery:
			if values, found := query[m.Wire]; found {
				in[m.Name] = cloudTrailRESTValues(values, m)
			}
		case ctrHeader:
			if value := r.Header.Get(m.Wire); value != "" {
				in[m.Name] = cloudTrailRESTValues(strings.Split(value, ","), m)
			}
		}
	}
	xmlModel, isXML := cloudTrailRESTXMLModels[model]
	xmlModel.Withheld = cloudTrailWithheldBySource[source]
	shapes := xmlModel.Operations[operation]
	if !isXML {
		cloudTrailRESTBody(in, op.In, reqBody)
	}
	for _, path := range cloudTrailRESTOmitted[source][operation] {
		cloudTrailOmit(in, strings.Split(path, "."))
	}
	request = cloudTrailMarshalElements(cloudTrailRESTXMLBody(cloudTrailElement(in, "", op.InPaths), op.In, reqBody, shapes[0], xmlModel))
	if status < 300 {
		out := map[string]any{}
		for _, m := range op.Out {
			if value := respHeader.Get(m.Wire); m.Binding == ctrHeader && value != "" {
				out[m.Name] = cloudTrailRESTValues(strings.Split(value, ","), m)
			}
		}
		if !isXML {
			cloudTrailRESTBody(out, op.Out, respBody)
		}
		response = cloudTrailMarshalElements(cloudTrailRESTXMLBody(cloudTrailElement(out, "", op.OutPaths), op.Out, respBody, shapes[1], xmlModel))
	}
	return request, response, true
}

// cloudTrailRESTXMLBody adds to members, already under their CloudTrail names,
// the XML body whose root element carries structure shape: under the payload
// member's name when bound names one, as cloudfront-logging-using-cloudtrail
// records distributionConfig, otherwise member by member.
func cloudTrailRESTXMLBody(members any, bound []cloudTrailRESTMember, body []byte, shape string, model cloudTrailQueryModel) any {
	object, isObject := members.(map[string]any)
	if shape == "" || !isObject {
		return members
	}
	root := cloudTrailXMLRoot(body)
	if root == nil {
		return members
	}
	read, _ := cloudTrailQueryXML(root, cloudTrailQueryMember{Kind: ctqStructure, Shape: shape}, model).(map[string]any)
	for _, m := range bound {
		if m.Binding == ctrPayload {
			object[cloudTrailMemberName(m.Name)] = read
			return object
		}
	}
	for name, value := range read {
		object[name] = value
	}
	return object
}

// cloudTrailRESTLabels matches path, as the request escaped it, against an
// operation's URI pattern and returns each label's value; a greedy label
// ({Name+}) takes the rest of the path.
func cloudTrailRESTLabels(pattern, path string) map[string]string {
	want := strings.Split(strings.Trim(pattern, "/"), "/")
	have := strings.Split(strings.Trim(path, "/"), "/")
	labels := map[string]string{}
	for i, segment := range want {
		if i >= len(have) {
			break
		}
		if !strings.HasPrefix(segment, "{") || !strings.HasSuffix(segment, "}") {
			continue
		}
		name := strings.Trim(segment, "{}")
		value := have[i]
		if greedy := strings.TrimSuffix(name, "+"); greedy != name {
			name, value = greedy, strings.Join(have[i:], "/")
		}
		if unescaped, err := url.PathUnescape(value); err == nil {
			labels[name] = unescaped
		}
	}
	return labels
}

func cloudTrailRESTValues(values []string, m cloudTrailRESTMember) any {
	member := cloudTrailQueryMember{Kind: m.Kind}
	if !m.List {
		return cloudTrailQueryScalar(strings.TrimSpace(values[0]), member)
	}
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = cloudTrailQueryScalar(strings.TrimSpace(value), member)
	}
	return out
}

// cloudTrailRESTBody adds to members the body members of a JSON body and a
// structure payload; a payload of raw bytes is data CloudTrail does not copy.
func cloudTrailRESTBody(members map[string]any, bound []cloudTrailRESTMember, body []byte) {
	if len(bytes.TrimSpace(body)) == 0 {
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return
	}
	object, _ := value.(map[string]any)
	for _, m := range bound {
		switch {
		case m.Binding == ctrPayload && m.Kind == ctqStructure:
			members[m.Name] = value
		case m.Binding == ctrBody && object != nil:
			if member, found := object[m.Name]; found {
				members[m.Name] = member
			}
		}
	}
}

func cloudTrailOmit(members map[string]any, path []string) {
	if len(path) == 1 {
		delete(members, path[0])
		return
	}
	if inner, isObject := members[path[0]].(map[string]any); isObject {
		cloudTrailOmit(inner, path[1:])
	}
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
	if root := cloudTrailXMLRoot(body); root != nil {
		return root.child(result)
	}
	return nil
}

// cloudTrailXMLRoot reads an XML document into its root element, or nil when
// body is no well-formed document.
func cloudTrailXMLRoot(body []byte) *cloudTrailXMLNode {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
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
			if len(stack) == 0 {
				return node
			}
		}
	}
}

// cloudTrailQueryXML reads node as m: a list's elements are its children
// named for the element, a map's are its entry children.
func cloudTrailQueryXML(node *cloudTrailXMLNode, m cloudTrailQueryMember, model cloudTrailQueryModel) any {
	if m.Sensitive {
		return model.withheld()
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
