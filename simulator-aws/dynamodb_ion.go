package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"math/big"
	"sort"
	"strings"

	"github.com/amazon-ion/ion-go/ion"
)

// DynamoDB's Amazon Ion mapping (ddb-export-output.md.gz,
// ddb-import-format.md.gz): S is a string, N a decimal, B a blob, BOOL a
// bool, L a list, M a struct, and a set a list annotated $dynamodb_SS,
// $dynamodb_NS or $dynamodb_BS. Each line of a file is the version marker
// and one value.

const ddbIonVersionMarker = "$ion_1_0"

var ddbIonSetAnnotations = map[string]string{
	"SS": "$dynamodb_SS",
	"NS": "$dynamodb_NS",
	"BS": "$dynamodb_BS",
}

func ddbIonField(w ion.Writer, name string) error {
	return w.FieldName(ion.NewSymbolTokenFromString(name))
}

// ddbIonLine renders fields as one line: $ion_1_0 {Name:...,...}.
func ddbIonLine(fields ...ddbIonNamedValue) ([]byte, error) {
	var buf bytes.Buffer
	w := ion.NewTextWriter(&buf)
	if err := ddbIonWriteFields(w, fields); err != nil {
		return nil, err
	}
	if err := w.Finish(); err != nil {
		return nil, err
	}
	return append([]byte(ddbIonVersionMarker+" "), bytes.TrimRight(buf.Bytes(), "\n")...), nil
}

func ddbIonWriteFields(w ion.Writer, fields []ddbIonNamedValue) error {
	if err := w.BeginStruct(); err != nil {
		return err
	}
	for _, f := range fields {
		if err := ddbIonField(w, f.name); err != nil {
			return err
		}
		if err := f.write(w); err != nil {
			return err
		}
	}
	return w.EndStruct()
}

// ddbIonStruct is a field holding a struct of fields.
func ddbIonStruct(name string, fields ...ddbIonNamedValue) ddbIonNamedValue {
	return ddbIonNamedValue{name: name, write: func(w ion.Writer) error { return ddbIonWriteFields(w, fields) }}
}

// ddbIonNamedValue is one field of a line's outer struct.
type ddbIonNamedValue struct {
	name  string
	write func(ion.Writer) error
}

func ddbIonAttributes(name string, attrs map[string]any) ddbIonNamedValue {
	return ddbIonNamedValue{name: name, write: func(w ion.Writer) error { return ddbIonWriteMap(w, attrs) }}
}

func ddbIonWriteMap(w ion.Writer, attrs map[string]any) error {
	if err := w.BeginStruct(); err != nil {
		return err
	}
	names := make([]string, 0, len(attrs))
	for name := range attrs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		value, ok := attrs[name].(map[string]any)
		if !ok {
			return fmt.Errorf("attribute %s is not an attribute value", name)
		}
		if err := ddbIonField(w, name); err != nil {
			return err
		}
		if err := ddbIonWriteValue(w, value); err != nil {
			return err
		}
	}
	return w.EndStruct()
}

func ddbIonDecimal(n string) (*ion.Decimal, error) {
	return ion.ParseDecimal(strings.NewReplacer("e", "d", "E", "d").Replace(n))
}

func ddbIonWriteValue(w ion.Writer, av map[string]any) error {
	for typ, v := range av {
		switch typ {
		case "S":
			return w.WriteString(fmt.Sprint(v))
		case "N":
			d, err := ddbIonDecimal(fmt.Sprint(v))
			if err != nil {
				return err
			}
			return w.WriteDecimal(d)
		case "B":
			raw, err := base64.StdEncoding.DecodeString(fmt.Sprint(v))
			if err != nil {
				return err
			}
			return w.WriteBlob(raw)
		case "BOOL":
			b, _ := v.(bool)
			return w.WriteBool(b)
		case "NULL":
			return w.WriteNull()
		case "M":
			m, _ := v.(map[string]any)
			return ddbIonWriteMap(w, m)
		case "L":
			list, _ := v.([]any)
			if err := w.BeginList(); err != nil {
				return err
			}
			for _, element := range list {
				m, _ := element.(map[string]any)
				if err := ddbIonWriteValue(w, m); err != nil {
					return err
				}
			}
			return w.EndList()
		case "SS", "NS", "BS":
			if err := w.Annotation(ion.NewSymbolTokenFromString(ddbIonSetAnnotations[typ])); err != nil {
				return err
			}
			if err := w.BeginList(); err != nil {
				return err
			}
			members, _ := v.([]any)
			for _, member := range members {
				if err := ddbIonWriteValue(w, map[string]any{typ[:1]: member}); err != nil {
					return err
				}
			}
			return w.EndList()
		}
		return fmt.Errorf("unknown attribute type %s", typ)
	}
	return fmt.Errorf("empty attribute value")
}

// ddbIonItems reads the items of an Ion import file: each top-level value is
// a struct holding Item, or a list of them.
func ddbIonItems(data []byte, each func(item map[string]any, err error)) error {
	r := ion.NewReaderBytes(data)
	for r.Next() {
		switch r.Type() {
		case ion.SymbolType:
			if sym, err := r.SymbolValue(); err == nil && sym != nil && sym.Text != nil && *sym.Text == ddbIonVersionMarker {
				continue
			}
			each(nil, fmt.Errorf("expected a struct holding Item, found a symbol"))
		case ion.ListType:
			if err := r.StepIn(); err != nil {
				return err
			}
			for r.Next() {
				each(ddbIonItemOf(r))
			}
			if err := r.StepOut(); err != nil {
				return err
			}
		default:
			each(ddbIonItemOf(r))
		}
	}
	return r.Err()
}

func ddbIonItemOf(r ion.Reader) (map[string]any, error) {
	if r.Type() != ion.StructType {
		return nil, fmt.Errorf("expected a struct holding Item, found %s", r.Type())
	}
	outer, err := ddbIonReadStruct(r)
	if err != nil {
		return nil, err
	}
	fields, _ := outer["M"].(map[string]any)
	item, ok := fields["Item"].(map[string]any)
	attributes, isStruct := item["M"].(map[string]any)
	if !ok || !isStruct {
		return nil, fmt.Errorf("the struct holds no Item")
	}
	return attributes, nil
}

func ddbIonReadStruct(r ion.Reader) (map[string]any, error) {
	if err := r.StepIn(); err != nil {
		return nil, err
	}
	fields := map[string]any{}
	for r.Next() {
		name, err := r.FieldName()
		if err != nil || name == nil || name.Text == nil {
			return nil, fmt.Errorf("a struct field has no name")
		}
		value, err := ddbIonReadValue(r)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", *name.Text, err)
		}
		fields[*name.Text] = value
	}
	if err := r.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"M": fields}, r.StepOut()
}

func ddbIonReadValue(r ion.Reader) (map[string]any, error) {
	if r.IsNull() {
		return map[string]any{"NULL": true}, nil
	}
	switch r.Type() {
	case ion.StringType:
		s, err := r.StringValue()
		if err != nil || s == nil {
			return nil, fmt.Errorf("unreadable string")
		}
		return map[string]any{"S": *s}, nil
	case ion.BoolType:
		b, err := r.BoolValue()
		if err != nil || b == nil {
			return nil, fmt.Errorf("unreadable bool")
		}
		return map[string]any{"BOOL": *b}, nil
	case ion.DecimalType:
		d, err := r.DecimalValue()
		if err != nil || d == nil {
			return nil, fmt.Errorf("unreadable decimal")
		}
		coefficient, exponent := d.CoEx()
		return map[string]any{"N": ddbDecimalString(coefficient, exponent)}, nil
	case ion.IntType:
		i, err := r.BigIntValue()
		if err != nil || i == nil {
			return nil, fmt.Errorf("unreadable int")
		}
		return map[string]any{"N": i.String()}, nil
	case ion.BlobType:
		b, err := r.ByteValue()
		if err != nil {
			return nil, err
		}
		return map[string]any{"B": base64.StdEncoding.EncodeToString(b)}, nil
	case ion.StructType:
		return ddbIonReadStruct(r)
	case ion.ListType:
		return ddbIonReadList(r)
	}
	return nil, fmt.Errorf("the Ion type %s has no DynamoDB representation", r.Type())
}

func ddbIonReadList(r ion.Reader) (map[string]any, error) {
	annotations, err := r.Annotations()
	if err != nil {
		return nil, err
	}
	set := ""
	for _, a := range annotations {
		for typ, annotation := range ddbIonSetAnnotations {
			if a.Text != nil && *a.Text == annotation {
				set = typ
			}
		}
	}
	if err := r.StepIn(); err != nil {
		return nil, err
	}
	var elements []any
	for r.Next() {
		v, err := ddbIonReadValue(r)
		if err != nil {
			return nil, err
		}
		if set == "" {
			elements = append(elements, v)
			continue
		}
		member, ok := v[set[:1]]
		if !ok {
			return nil, fmt.Errorf("a %s member is not of type %s", set, set[:1])
		}
		elements = append(elements, member)
	}
	if err := r.Err(); err != nil {
		return nil, err
	}
	if err := r.StepOut(); err != nil {
		return nil, err
	}
	if set == "" {
		if elements == nil {
			elements = []any{}
		}
		return map[string]any{"L": elements}, nil
	}
	return map[string]any{set: elements}, nil
}

// ddbDecimalString writes coefficient × 10^exponent as a DynamoDB number.
func ddbDecimalString(coefficient *big.Int, exponent int32) string {
	digits := new(big.Int).Abs(coefficient).String()
	sign := ""
	if coefficient.Sign() < 0 {
		sign = "-"
	}
	if exponent >= 0 {
		if coefficient.Sign() == 0 {
			return "0"
		}
		return sign + digits + strings.Repeat("0", int(exponent))
	}
	point := len(digits) + int(exponent)
	if point <= 0 {
		digits = strings.Repeat("0", 1-point) + digits
		point = 1
	}
	whole, fraction := digits[:point], strings.TrimRight(digits[point:], "0")
	if fraction == "" {
		return sign + whole
	}
	return sign + whole + "." + fraction
}
