package main

import (
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"encoding/csv"
	"encoding/json"
	"io"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// glueCrawlSampleBytes bounds how much of an object a built-in classifier
// reads: the JSON and CSV classifiers read the beginning of the file.
const glueCrawlSampleBytes = 1 << 20

// glueClassification is what a classifier makes of one object: the
// classification string, the compression the whole object carries, and the
// schema.
type glueClassification struct {
	Classification string
	Compression    string
	Delimiter      string
	Header         bool
	Array          bool
	Columns        []glueCrawlColumn
	Records        int
	Size           int64
}

type glueCrawlColumn struct {
	Name string
	Type string
}

// glueDecompress reads the compression an entire object carries from its
// magic bytes, as the crawler does before it classifies the object.
func glueDecompress(sample []byte) ([]byte, string) {
	switch {
	case bytes.HasPrefix(sample, []byte{0x1f, 0x8b}):
		r, err := gzip.NewReader(bytes.NewReader(sample))
		if err != nil {
			return sample, "none"
		}
		out, _ := io.ReadAll(io.LimitReader(r, glueCrawlSampleBytes))
		return out, "gzip"
	case bytes.HasPrefix(sample, []byte("BZh")):
		out, _ := io.ReadAll(io.LimitReader(bzip2.NewReader(bytes.NewReader(sample)), glueCrawlSampleBytes))
		return out, "bzip2"
	}
	return sample, "none"
}

// glueClassify runs the built-in classifiers the vendored glue-add-classifier
// page lists, in its order, on the beginning of an object. The first with
// certainty 1.0 names the classification; with none, the classification is
// UNKNOWN.
func glueClassify(sample []byte, truncated bool) glueClassification {
	data, compression := glueDecompress(sample)
	for _, classify := range []func([]byte, bool) (glueClassification, bool){glueClassifyJSON, glueClassifyCSV} {
		if c, ok := classify(data, truncated); ok {
			c.Compression = compression
			return c
		}
	}
	return glueClassification{Classification: "UNKNOWN", Compression: compression}
}

// glueClassifyJSON recognises JSON records, one after another, or a document
// whose top level is an array, which becomes the single column array.
func glueClassifyJSON(data []byte, truncated bool) (glueClassification, bool) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return glueClassification{}, false
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var schema glueType
	records := 0
	for {
		var v any
		err := dec.Decode(&v)
		if err == io.EOF {
			break
		}
		if err != nil {
			if truncated && records > 0 {
				break
			}
			return glueClassification{}, false
		}
		if trimmed[0] == '[' {
			if records > 0 {
				return glueClassification{}, false
			}
			schema = glueTypeOf(v)
			records++
			continue
		}
		if _, ok := v.(map[string]any); !ok {
			return glueClassification{}, false
		}
		schema = glueMergeTypes(schema, glueTypeOf(v))
		records++
	}
	if records == 0 {
		return glueClassification{}, false
	}
	c := glueClassification{Classification: "json", Records: records}
	if trimmed[0] == '[' {
		c.Array = true
		c.Columns = []glueCrawlColumn{{Name: "array", Type: schema.String()}}
		return c, true
	}
	for _, f := range schema.Fields {
		c.Columns = append(c.Columns, glueCrawlColumn{Name: f.Name, Type: f.Type.String()})
	}
	return c, true
}

// glueType is a Hive type the classifiers infer: a primitive, a struct of
// named fields, or an array of one element type. A zero glueType is a null
// whose type is not yet known.
type glueType struct {
	Kind   string
	Fields []glueField
	Elem   *glueType
}

type glueField struct {
	Name string
	Type glueType
}

func glueTypeOf(v any) glueType {
	switch x := v.(type) {
	case json.Number:
		if i, err := strconv.ParseInt(string(x), 10, 64); err == nil {
			if i >= math.MinInt32 && i <= math.MaxInt32 {
				return glueType{Kind: "int"}
			}
			return glueType{Kind: "bigint"}
		}
		return glueType{Kind: "double"}
	case bool:
		return glueType{Kind: "boolean"}
	case string:
		return glueType{Kind: "string"}
	case map[string]any:
		t := glueType{Kind: "struct"}
		names := make([]string, 0, len(x))
		for name := range x {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			t.Fields = append(t.Fields, glueField{Name: strings.ToLower(name), Type: glueTypeOf(x[name])})
		}
		return t
	case []any:
		var elem glueType
		for _, e := range x {
			elem = glueMergeTypes(elem, glueTypeOf(e))
		}
		return glueType{Kind: "array", Elem: &elem}
	}
	return glueType{}
}

// glueMergeTypes widens two inferred types to one that holds both: int to
// bigint to double, structs to the union of their fields, and anything else
// that disagrees to string.
func glueMergeTypes(a, b glueType) glueType {
	switch {
	case a.Kind == "":
		return b
	case b.Kind == "":
		return a
	case a.Kind == "struct" && b.Kind == "struct":
		out := glueType{Kind: "struct", Fields: slices.Clone(a.Fields)}
		for _, f := range b.Fields {
			i := slices.IndexFunc(out.Fields, func(g glueField) bool { return g.Name == f.Name })
			if i < 0 {
				out.Fields = append(out.Fields, f)
				continue
			}
			out.Fields[i].Type = glueMergeTypes(out.Fields[i].Type, f.Type)
		}
		return out
	case a.Kind == "array" && b.Kind == "array":
		elem := glueMergeTypes(*a.Elem, *b.Elem)
		return glueType{Kind: "array", Elem: &elem}
	case a.Kind == b.Kind:
		return a
	}
	rank := map[string]int{"int": 1, "bigint": 2, "double": 3}
	if rank[a.Kind] > 0 && rank[b.Kind] > 0 {
		if rank[a.Kind] > rank[b.Kind] {
			return a
		}
		return b
	}
	return glueType{Kind: "string"}
}

func (t glueType) String() string {
	switch t.Kind {
	case "":
		return "string"
	case "struct":
		parts := make([]string, len(t.Fields))
		for i, f := range t.Fields {
			parts[i] = f.Name + ":" + f.Type.String()
		}
		return "struct<" + strings.Join(parts, ",") + ">"
	case "array":
		return "array<" + t.Elem.String() + ">"
	}
	return t.Kind
}

// glueCSVDelimiters are the delimiters the built-in CSV classifier checks, in
// the vendored page's order.
var glueCSVDelimiters = []rune{',', '|', '\t', ';', '\x01'}

// glueColumnName is the AWS Glue regex a CSV header's column names must meet.
var glueColumnName = regexp.MustCompile("^[ -퟿-�\t]*$")

// glueClassifyCSV recognises delimited text with at least two columns and two
// rows of data, and reads a header by the heuristics the vendored
// glue-add-classifier page lists.
func glueClassifyCSV(data []byte, truncated bool) (glueClassification, bool) {
	if truncated {
		if i := bytes.LastIndexByte(data, '\n'); i > 0 {
			data = data[:i+1]
		}
	}
	for _, delim := range glueCSVDelimiters {
		rows, ok := glueReadDelimited(data, delim)
		if !ok {
			continue
		}
		header := glueCSVHasHeader(rows)
		body := rows
		if header {
			body = rows[1:]
		}
		if len(body) < 2 {
			continue
		}
		c := glueClassification{Classification: "csv", Delimiter: string(delim), Header: header, Records: len(body)}
		for i := range rows[0] {
			name := "col" + strconv.Itoa(i+1)
			if header && strings.TrimSpace(rows[0][i]) != "" {
				name = strings.ToLower(strings.TrimSpace(rows[0][i]))
			}
			kind := ""
			for _, row := range body {
				kind = glueWidenCSV(kind, glueCSVValueType(row[i]))
			}
			if kind == "" {
				kind = "string"
			}
			c.Columns = append(c.Columns, glueCrawlColumn{Name: name, Type: kind})
		}
		return c, true
	}
	return glueClassification{}, false
}

// glueReadDelimited reads rows split on delim and answers whether every row
// has the same number of columns, at least two.
func glueReadDelimited(data []byte, delim rune) ([][]string, bool) {
	if !bytes.ContainsRune(data, delim) {
		return nil, false
	}
	r := csv.NewReader(bufio.NewReader(bytes.NewReader(data)))
	r.Comma = delim
	r.LazyQuotes = true
	r.FieldsPerRecord = 0
	rows, err := r.ReadAll()
	if err != nil || len(rows) < 2 || len(rows[0]) < 2 {
		return nil, false
	}
	return rows, true
}

// glueCSVHasHeader applies the vendored page's header test: every column of
// the first row parses as STRING, every column but the last is shorter than
// 150 characters, every name meets the column-name regex, and one or more
// later rows parse as other than STRING.
func glueCSVHasHeader(rows [][]string) bool {
	first := rows[0]
	for i, v := range first {
		if i == len(first)-1 && strings.TrimSpace(v) == "" {
			continue
		}
		if glueCSVValueType(v) != "string" || !glueColumnName.MatchString(v) {
			return false
		}
		if i < len(first)-1 && (len(v) >= 150 || strings.TrimSpace(v) == "") {
			return false
		}
	}
	for _, row := range rows[1:] {
		for _, v := range row {
			if t := glueCSVValueType(v); t != "string" && t != "" {
				return true
			}
		}
	}
	return false
}

// glueCSVValueType reads one delimited value: bigint, double, boolean or
// string, or empty for an empty value.
func glueCSVValueType(v string) string {
	v = strings.TrimSpace(v)
	switch {
	case v == "":
		return ""
	case strings.EqualFold(v, "true") || strings.EqualFold(v, "false"):
		return "boolean"
	}
	if _, err := strconv.ParseInt(v, 10, 64); err == nil {
		return "bigint"
	}
	if _, err := strconv.ParseFloat(v, 64); err == nil {
		return "double"
	}
	return "string"
}

func glueWidenCSV(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "" || a == b:
		return a
	case (a == "bigint" && b == "double") || (a == "double" && b == "bigint"):
		return "double"
	}
	return "string"
}
