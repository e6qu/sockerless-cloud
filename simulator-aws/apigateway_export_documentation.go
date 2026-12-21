package main

import (
	"encoding/json"
	"strings"
)

// apigwDocAttributes lists, per documentation part type, the content
// attributes the OpenAPI object the part documents defines. API Gateway
// propagates those and `x-` extensions into an export and drops the rest.
var apigwDocAttributes = map[string][]string{
	"API":             {"info", "tags", "externalDocs"},
	"RESOURCE":        {"summary", "description"},
	"METHOD":          {"tags", "summary", "description", "externalDocs", "deprecated"},
	"QUERY_PARAMETER": {"description", "required", "deprecated", "allowEmptyValue", "example"},
	"REQUEST_HEADER":  {"description", "required", "deprecated", "example"},
	"PATH_PARAMETER":  {"description", "deprecated", "example"},
	"REQUEST_BODY":    {"description", "required"},
	"RESPONSE":        {"description"},
	"RESPONSE_HEADER": {"description"},
	"MODEL":           {"title", "description"},
	"AUTHORIZER":      {"description"},
}

// apigwDocInheritable marks the types whose parts a more specific entity
// inherits when it has no part of its own.
var apigwDocInheritable = map[string]bool{
	"METHOD": true, "QUERY_PARAMETER": true, "REQUEST_BODY": true, "REQUEST_HEADER": true,
	"PATH_PARAMETER": true, "RESPONSE": true, "RESPONSE_HEADER": true, "RESPONSE_BODY": true,
}

// apigwDocPropagation injects a documentation version's parts into an
// exported definition, as api-gateway-documenting-api-content-representation
// describes.
type apigwDocPropagation struct {
	parts   []APIGWDocumentationPart
	swagger bool
}

// part is the documentation part an entity at loc takes: its own, or for an
// inheritable type the part whose location pattern matches it with the most
// specific path, then the most specific status code.
func (d apigwDocPropagation) part(loc APIGWDocumentationPartLocation) (map[string]any, bool) {
	var best *APIGWDocumentationPart
	for i, p := range d.parts {
		if p.Location == loc {
			best = &d.parts[i]
			break
		}
		if !apigwDocInheritable[loc.Type] || !apigwDocMatches(p.Location, loc) {
			continue
		}
		if best == nil || apigwDocMoreSpecific(p.Location, best.Location) {
			best = &d.parts[i]
		}
	}
	if best == nil {
		return nil, false
	}
	var props map[string]any
	if json.Unmarshal([]byte(best.Properties), &props) != nil {
		return nil, false
	}
	return props, true
}

func apigwDocMatches(pattern, loc APIGWDocumentationPartLocation) bool {
	wild := func(p, v string) bool { return p == "*" || p == v }
	return pattern.Type == loc.Type && pattern.Name == loc.Name &&
		(pattern.Path == "/" || pattern.Path == loc.Path || strings.HasPrefix(loc.Path, pattern.Path+"/")) &&
		wild(pattern.Method, loc.Method) && wild(pattern.StatusCode, loc.StatusCode)
}

func apigwDocMoreSpecific(a, b APIGWDocumentationPartLocation) bool {
	if len(a.Path) != len(b.Path) {
		return len(a.Path) > len(b.Path)
	}
	if (a.StatusCode == "*") != (b.StatusCode == "*") {
		return b.StatusCode == "*"
	}
	return b.Method == "*" && a.Method != "*"
}

// apply copies into target the attributes of loc's part that its OpenAPI
// object defines, and its extensions.
func (d apigwDocPropagation) apply(target map[string]any, loc APIGWDocumentationPartLocation) {
	props, ok := d.part(loc)
	if !ok {
		return
	}
	for key, value := range props {
		if !strings.HasPrefix(key, "x-") && !apigwDocCompliant(loc.Type, key) {
			continue
		}
		switch {
		case loc.Type == "API" && key == "info":
			info, _ := target["info"].(map[string]any)
			if fields, ok := value.(map[string]any); ok && info != nil {
				for k, v := range fields {
					info[k] = v
				}
			}
		default:
			target[key] = value
		}
	}
}

func apigwDocCompliant(partType, key string) bool {
	for _, attribute := range apigwDocAttributes[partType] {
		if attribute == key {
			return true
		}
	}
	return false
}

var apigwDocParameterTypes = map[string]string{"query": "QUERY_PARAMETER", "header": "REQUEST_HEADER", "path": "PATH_PARAMETER"}

// document walks an exported definition's entities and documents each.
func (d apigwDocPropagation) document(doc map[string]any) {
	d.apply(doc, APIGWDocumentationPartLocation{Type: "API"})
	paths, _ := doc["paths"].(map[string]any)
	for path, raw := range paths {
		item, _ := raw.(map[string]any)
		if !d.swagger {
			d.apply(item, APIGWDocumentationPartLocation{Type: "RESOURCE", Path: path})
		}
		for key, rawOp := range item {
			op, ok := rawOp.(map[string]any)
			if !ok || key == "summary" || key == "description" || strings.HasPrefix(key, "x-") && key != "x-amazon-apigateway-any-method" {
				continue
			}
			method := strings.ToUpper(key)
			if key == "x-amazon-apigateway-any-method" {
				method = "ANY"
			}
			d.operation(op, path, method)
		}
	}
	d.models(doc)
	d.authorizers(doc)
}

func (d apigwDocPropagation) operation(op map[string]any, path, method string) {
	d.apply(op, APIGWDocumentationPartLocation{Type: "METHOD", Path: path, Method: method})
	params, _ := op["parameters"].([]any)
	for _, raw := range params {
		p, _ := raw.(map[string]any)
		in, _ := p["in"].(string)
		name, _ := p["name"].(string)
		if in == "body" {
			d.apply(p, APIGWDocumentationPartLocation{Type: "REQUEST_BODY", Path: path, Method: method})
			continue
		}
		if partType, ok := apigwDocParameterTypes[in]; ok {
			d.apply(p, APIGWDocumentationPartLocation{Type: partType, Path: path, Method: method, Name: name})
		}
	}
	if body, ok := op["requestBody"].(map[string]any); ok {
		d.apply(body, APIGWDocumentationPartLocation{Type: "REQUEST_BODY", Path: path, Method: method})
	}
	responses, _ := op["responses"].(map[string]any)
	for status, raw := range responses {
		r, _ := raw.(map[string]any)
		d.apply(r, APIGWDocumentationPartLocation{Type: "RESPONSE", Path: path, Method: method, StatusCode: status})
		headers, _ := r["headers"].(map[string]any)
		for name, rawHeader := range headers {
			if h, ok := rawHeader.(map[string]any); ok {
				d.apply(h, APIGWDocumentationPartLocation{Type: "RESPONSE_HEADER", Path: path, Method: method, StatusCode: status, Name: name})
			}
		}
	}
}

func (d apigwDocPropagation) models(doc map[string]any) {
	schemas, _ := doc["definitions"].(map[string]any)
	if !d.swagger {
		components, _ := doc["components"].(map[string]any)
		schemas, _ = components["schemas"].(map[string]any)
	}
	for name, raw := range schemas {
		if schema, ok := raw.(map[string]any); ok {
			d.apply(schema, APIGWDocumentationPartLocation{Type: "MODEL", Name: name})
		}
	}
}

func (d apigwDocPropagation) authorizers(doc map[string]any) {
	schemes, _ := doc["securityDefinitions"].(map[string]any)
	if !d.swagger {
		components, _ := doc["components"].(map[string]any)
		schemes, _ = components["securitySchemes"].(map[string]any)
	}
	for name, raw := range schemes {
		if scheme, ok := raw.(map[string]any); ok {
			d.apply(scheme, APIGWDocumentationPartLocation{Type: "AUTHORIZER", Name: name})
		}
	}
}
