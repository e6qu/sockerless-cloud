package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// An API config's OpenAPI documents, read into what its gateways serve. The
// extensions follow api-gateway-oasv2-extensions.md.gz and
// api-gateway-oasv3-extensions.md.gz; the path templates follow
// api-gateway-path-templating.md.gz.

const (
	apigwAppendPath    = "APPEND_PATH_TO_ADDRESS"
	apigwConstantPath  = "CONSTANT_ADDRESS"
	apigwMaxDeadline   = 600.0
	apigwDefaultDeadln = 15.0 // endpoints-openapi-extensions.md.gz, espv2-util.go.gz
)

type apigwBackend struct {
	Address         string  `json:"address"`
	JWTAudience     string  `json:"jwtAudience,omitempty"`
	DisableAuth     bool    `json:"disableAuth,omitempty"`
	PathTranslation string  `json:"pathTranslation,omitempty"`
	Deadline        float64 `json:"deadline"`
}

type apigwJWTLocation struct {
	Header      string `json:"header,omitempty"`
	Query       string `json:"query,omitempty"`
	ValuePrefix string `json:"valuePrefix,omitempty"`
}

type apigwJWTProvider struct {
	Issuer    string             `json:"issuer"`
	JWKSURI   string             `json:"jwksUri"`
	Audiences []string           `json:"audiences,omitempty"`
	Locations []apigwJWTLocation `json:"locations,omitempty"`
}

type apigwAPIKeyScheme struct {
	Name string `json:"name"`
	In   string `json:"in"`
}

type apigwOperation struct {
	Method   string        `json:"method"`
	Template string        `json:"template"`
	Backend  *apigwBackend `json:"backend,omitempty"`
	// Security lists the alternatives a caller may satisfy, each the schemes
	// it needs together; an empty list requires nothing.
	Security [][]string `json:"security"`
}

// apigwService is what a gateway serving an API config routes by.
type apigwService struct {
	Host       string                       `json:"host,omitempty"`
	AllowAll   bool                         `json:"allowAll,omitempty"`
	TopBackend *apigwBackend                `json:"topBackend,omitempty"`
	Providers  map[string]apigwJWTProvider  `json:"providers,omitempty"`
	APIKeys    map[string]apigwAPIKeyScheme `json:"apiKeys,omitempty"`
	Operations []apigwOperation             `json:"operations"`
}

type apigwConfigFile struct {
	Document struct {
		Path     string `json:"path"`
		Contents string `json:"contents"`
	} `json:"document"`
}

var apigwHTTPMethods = []string{"get", "put", "post", "delete", "options", "head", "patch"}

// apigwParseOpenAPIDocuments reads the documents of an API config. A document
// whose contents are not an OpenAPI 2.0 or 3.x specification the gateway can
// serve fails the config.
func apigwParseOpenAPIDocuments(raw json.RawMessage) (apigwService, error) {
	var files []apigwConfigFile
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &files); err != nil {
			return apigwService{}, fmt.Errorf("openapiDocuments: %v", err)
		}
	}
	if len(files) == 0 {
		return apigwService{}, fmt.Errorf("an API config needs openapiDocuments or grpcServices")
	}
	service := apigwService{Providers: map[string]apigwJWTProvider{}, APIKeys: map[string]apigwAPIKeyScheme{}}
	for _, file := range files {
		contents, err := base64.StdEncoding.DecodeString(file.Document.Contents)
		if err != nil {
			return apigwService{}, fmt.Errorf("document %s: contents are not base64: %v", file.Document.Path, err)
		}
		var doc map[string]any
		if err := yaml.Unmarshal(contents, &doc); err != nil {
			return apigwService{}, fmt.Errorf("document %s: %v", file.Document.Path, err)
		}
		if err := service.add(doc); err != nil {
			return apigwService{}, fmt.Errorf("document %s: %v", file.Document.Path, err)
		}
	}
	if len(service.Operations) == 0 {
		return apigwService{}, fmt.Errorf("the documents define no operations")
	}
	return service, nil
}

func (s *apigwService) add(doc map[string]any) error {
	version3 := false
	switch {
	case fmt.Sprint(doc["swagger"]) == "2.0":
	case strings.HasPrefix(fmt.Sprint(doc["openapi"]), "3."):
		version3 = true
	default:
		return fmt.Errorf("the document is neither OpenAPI 2.0 (swagger: \"2.0\") nor OpenAPI 3.x")
	}
	if host, ok := doc["host"].(string); ok && s.Host == "" {
		s.Host = host
	}
	if allow, ok := doc["x-google-allow"].(string); ok {
		switch allow {
		case "all":
			s.AllowAll = true
		case "configured":
		default:
			return fmt.Errorf("x-google-allow is %q, not configured or all", allow)
		}
	}
	basePath := ""
	if !version3 {
		basePath, _ = doc["basePath"].(string)
		basePath = strings.TrimSuffix(basePath, "/")
	}

	backends := map[string]any{}
	if management, ok := doc["x-google-api-management"].(map[string]any); ok {
		backends, _ = management["backends"].(map[string]any)
	}
	readBackend := func(value any, topLevel bool) (*apigwBackend, error) {
		if version3 {
			name, ok := value.(string)
			if !ok {
				return nil, fmt.Errorf("x-google-backend must name a backend of x-google-api-management.backends")
			}
			declared, ok := backends[name].(map[string]any)
			if !ok {
				return nil, fmt.Errorf("x-google-backend names %q, which x-google-api-management.backends does not declare", name)
			}
			return apigwReadBackend(declared, topLevel, "jwtAudience", "disableAuth", "pathTranslation")
		}
		declared, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("x-google-backend must be an object")
		}
		return apigwReadBackend(declared, topLevel, "jwt_audience", "disable_auth", "path_translation")
	}
	if value, ok := doc["x-google-backend"]; ok {
		backend, err := readBackend(value, true)
		if err != nil {
			return err
		}
		s.TopBackend = backend
	}

	if err := s.addSecuritySchemes(doc, version3); err != nil {
		return err
	}
	topSecurity, err := apigwReadSecurity(doc["security"])
	if err != nil {
		return err
	}

	paths, _ := doc["paths"].(map[string]any)
	names := make([]string, 0, len(paths))
	for name := range paths {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, path := range names {
		item, ok := paths[path].(map[string]any)
		if !ok {
			continue
		}
		for _, method := range apigwHTTPMethods {
			operation, ok := item[method].(map[string]any)
			if !ok {
				continue
			}
			template, err := apigwTemplate(basePath+path, operation, item, version3)
			if err != nil {
				return err
			}
			op := apigwOperation{Method: strings.ToUpper(method), Template: template, Security: topSecurity}
			if value, ok := operation["x-google-backend"]; ok {
				if op.Backend, err = readBackend(value, false); err != nil {
					return fmt.Errorf("%s %s: %v", strings.ToUpper(method), path, err)
				}
			}
			if value, ok := operation["security"]; ok {
				if op.Security, err = apigwReadSecurity(value); err != nil {
					return fmt.Errorf("%s %s: %v", strings.ToUpper(method), path, err)
				}
			}
			for _, alternative := range op.Security {
				for _, scheme := range alternative {
					_, jwt := s.Providers[scheme]
					_, key := s.APIKeys[scheme]
					if !jwt && !key {
						return fmt.Errorf("%s %s: security names %q, which no security definition declares", strings.ToUpper(method), path, scheme)
					}
				}
			}
			s.Operations = append(s.Operations, op)
		}
	}
	return nil
}

// apigwReadBackend reads an x-google-backend in either version's spelling.
// When it sets neither a JWT audience nor disable_auth, the audience is the
// address; without an address, authentication is off.
func apigwReadBackend(declared map[string]any, topLevel bool, audienceKey, disableKey, translationKey string) (*apigwBackend, error) {
	backend := &apigwBackend{Deadline: apigwDefaultDeadln}
	backend.Address, _ = declared["address"].(string)
	backend.JWTAudience, _ = declared[audienceKey].(string)
	backend.DisableAuth, _ = declared[disableKey].(bool)
	if backend.JWTAudience != "" && backend.DisableAuth {
		return nil, fmt.Errorf("x-google-backend sets both %s and %s", audienceKey, disableKey)
	}
	if backend.Address == "" {
		backend.DisableAuth = true
	} else {
		u, err := url.Parse(backend.Address)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("x-google-backend address %q is not an http or https URL", backend.Address)
		}
		if backend.JWTAudience == "" && !backend.DisableAuth {
			backend.JWTAudience = backend.Address
		}
		backend.PathTranslation = apigwConstantPath
		if topLevel {
			backend.PathTranslation = apigwAppendPath
		}
	}
	if value, ok := declared[translationKey].(string); ok && backend.Address != "" {
		if value != apigwAppendPath && value != apigwConstantPath {
			return nil, fmt.Errorf("x-google-backend %s is %q, not %s or %s", translationKey, value, apigwAppendPath, apigwConstantPath)
		}
		backend.PathTranslation = value
	}
	if value, ok := declared["deadline"]; ok {
		deadline, err := strconv.ParseFloat(fmt.Sprint(value), 64)
		if err != nil {
			return nil, fmt.Errorf("x-google-backend deadline %v is not a number", value)
		}
		if deadline > 0 {
			backend.Deadline = deadline
		}
	}
	return backend, nil
}

func (s *apigwService) addSecuritySchemes(doc map[string]any, version3 bool) error {
	var schemes map[string]any
	if version3 {
		components, _ := doc["components"].(map[string]any)
		schemes, _ = components["securitySchemes"].(map[string]any)
	} else {
		schemes, _ = doc["securityDefinitions"].(map[string]any)
	}
	for name, value := range schemes {
		scheme, ok := value.(map[string]any)
		if !ok {
			continue
		}
		if scheme["type"] == "apiKey" {
			key := apigwAPIKeyScheme{}
			key.Name, _ = scheme["name"].(string)
			key.In, _ = scheme["in"].(string)
			if key.Name == "" || (key.In != "query" && key.In != "header") {
				return fmt.Errorf("security definition %s needs a name and an in of query or header", name)
			}
			s.APIKeys[name] = key
			continue
		}
		var provider apigwJWTProvider
		var locations []any
		if version3 {
			auth, ok := scheme["x-google-auth"].(map[string]any)
			if !ok {
				continue
			}
			provider.Issuer, _ = auth["issuer"].(string)
			provider.JWKSURI, _ = auth["jwksUri"].(string)
			provider.Audiences = apigwStrings(auth["audiences"])
			locations, _ = auth["jwtLocations"].([]any)
		} else {
			issuer, ok := scheme["x-google-issuer"].(string)
			if !ok {
				continue
			}
			provider.Issuer = issuer
			provider.JWKSURI, _ = scheme["x-google-jwks_uri"].(string)
			if audiences, ok := scheme["x-google-audiences"].(string); ok && audiences != "" {
				provider.Audiences = strings.Split(audiences, ",")
			}
			locations, _ = scheme["x-google-jwt-locations"].([]any)
		}
		if provider.JWKSURI == "" {
			return fmt.Errorf("security definition %s names no JWKS URI", name)
		}
		for _, value := range locations {
			entry, _ := value.(map[string]any)
			var location apigwJWTLocation
			location.Header, _ = entry["header"].(string)
			location.Query, _ = entry["query"].(string)
			location.ValuePrefix, _ = entry["value_prefix"].(string)
			if prefix, ok := entry["valuePrefix"].(string); ok {
				location.ValuePrefix = prefix
			}
			if (location.Header == "") == (location.Query == "") {
				return fmt.Errorf("security definition %s: a JWT location names one header or one query parameter", name)
			}
			provider.Locations = append(provider.Locations, location)
		}
		s.Providers[name] = provider
	}
	return nil
}

func apigwStrings(value any) []string {
	items, _ := value.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			out = append(out, text)
		}
	}
	return out
}

// apigwReadSecurity reads a security requirement list: alternatives, each
// the schemes it needs together.
func apigwReadSecurity(value any) ([][]string, error) {
	if value == nil {
		return nil, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("security must be a list of requirements")
	}
	out := make([][]string, 0, len(items))
	for _, item := range items {
		requirement, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("a security requirement must map scheme names to scopes")
		}
		names := make([]string, 0, len(requirement))
		for name := range requirement {
			names = append(names, name)
		}
		sort.Strings(names)
		out = append(out, names)
	}
	return out, nil
}

var apigwVariableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)

// apigwTemplate checks an OpenAPI path against the template syntax rules and
// writes it as a sim/gateway template. OpenAPI 3.x spells a double wildcard
// as a parameter whose x-google-parameter pattern is `**`.
func apigwTemplate(path string, operation, item map[string]any, version3 bool) (string, error) {
	if !strings.HasPrefix(path, "/") {
		return "", fmt.Errorf("path %q does not start with /", path)
	}
	anyPattern := map[string]bool{}
	if version3 {
		for _, list := range []any{item["parameters"], operation["parameters"]} {
			params, _ := list.([]any)
			for _, value := range params {
				param, _ := value.(map[string]any)
				extension, _ := param["x-google-parameter"].(map[string]any)
				if name, ok := param["name"].(string); ok && extension["pattern"] == "**" {
					anyPattern[name] = true
				}
			}
		}
	}
	segments := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, segment := range segments {
		open := strings.Count(segment, "{")
		if open == 0 && !strings.Contains(segment, "}") {
			continue
		}
		if open != 1 || !strings.HasPrefix(segment, "{") || !strings.HasSuffix(segment, "}") {
			return "", fmt.Errorf("path %q mixes a parameter and literal characters in one segment", path)
		}
		inner := segment[1 : len(segment)-1]
		name, pattern, hasPattern := strings.Cut(inner, "=")
		if !apigwVariableName.MatchString(name) {
			return "", fmt.Errorf("path %q has an invalid variable name %q", path, name)
		}
		if hasPattern && version3 {
			return "", fmt.Errorf("path %q uses {%s}, which OpenAPI 3.x does not support", path, inner)
		}
		if anyPattern[name] {
			pattern, hasPattern = "**", true
		}
		switch {
		case !hasPattern || pattern == "*":
			segments[i] = "{" + name + "}"
		case pattern == "**":
			if i != len(segments)-1 {
				return "", fmt.Errorf("path %q uses a double wildcard before its last segment", path)
			}
			segments[i] = "{" + name + "=**}"
		default:
			return "", fmt.Errorf("path %q has an unsupported pattern %q", path, pattern)
		}
	}
	return "/" + strings.Join(segments, "/"), nil
}

// apigwTemplateVariables lists a template's variables in order.
func apigwTemplateVariables(template string) []string {
	var names []string
	for _, segment := range strings.Split(template, "/") {
		if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
			name, _, _ := strings.Cut(segment[1:len(segment)-1], "=")
			names = append(names, name)
		}
	}
	return names
}

// apigwLongestDeadline is the longest backend deadline a config names, which
// a gateway refuses past its maximum.
func (s apigwService) longestDeadline() float64 {
	longest := 0.0
	if s.TopBackend != nil {
		longest = s.TopBackend.Deadline
	}
	for _, op := range s.Operations {
		if op.Backend != nil && op.Backend.Deadline > longest {
			longest = op.Backend.Deadline
		}
	}
	return longest
}
