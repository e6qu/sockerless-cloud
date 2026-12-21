package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"

	sim "github.com/e6qu/sockerless-cloud/sim"
)

// API Gateway lists each enum in its own order, not the model's.
var (
	apigwPatchOpEnum        = []string{"add", "remove", "move", "test", "replace", "copy"}
	apigwIntegrationTypeSet = []string{"HTTP", "MOCK", "AWS_PROXY", "HTTP_PROXY", "AWS"}
	apigwEndpointTypeSet    = []string{"PRIVATE", "EDGE", "REGIONAL"}
	apigwIPAddressTypeSet   = []string{"ipv4", "dualstack"}
	apigwDocLocationTypeSet = []string{"RESPONSE_BODY", "RESPONSE", "METHOD", "MODEL", "AUTHORIZER", "RESPONSE_HEADER",
		"RESOURCE", "PATH_PARAMETER", "REQUEST_BODY", "QUERY_PARAMETER", "API", "REQUEST_HEADER"}
	apigwGatewayResponseTypeSet = []string{"REQUEST_TOO_LARGE", "RESOURCE_NOT_FOUND", "AUTHORIZER_CONFIGURATION_ERROR",
		"MISSING_AUTHENTICATION_TOKEN", "BAD_REQUEST_BODY", "INVALID_SIGNATURE", "INVALID_API_KEY", "BAD_REQUEST_PARAMETERS",
		"AUTHORIZER_FAILURE", "UNAUTHORIZED", "INTEGRATION_TIMEOUT", "ACCESS_DENIED", "DEFAULT_4XX", "DEFAULT_5XX",
		"WAF_FILTERED", "QUOTA_EXCEEDED", "THROTTLED", "API_CONFIGURATION_ERROR", "UNSUPPORTED_MEDIA_TYPE",
		"INTEGRATION_FAILURE", "EXPIRED_TOKEN"}
	apigwStatusCodePattern = regexp.MustCompile(`^[1-5]\d\d$`)
)

// apigwInvalid collects the input constraint violations API Gateway reports
// together, in one ValidationException, before it looks anything up.
type apigwInvalid []string

func (v *apigwInvalid) enum(value, at string, set []string) {
	if !slices.Contains(set, value) {
		*v = append(*v, fmt.Sprintf("Value '%s' at '%s' failed to satisfy constraint: Member must satisfy enum value set: [%s]",
			value, at, strings.Join(set, ", ")))
	}
}

// enumList reports a list member whose elements stray from the enum, the list
// written as Java's List.toString writes it.
func (v *apigwInvalid) enumList(values []string, at string, set []string) {
	if slices.ContainsFunc(values, func(s string) bool { return !slices.Contains(set, s) }) {
		*v = append(*v, fmt.Sprintf("Value '[%s]' at '%s' failed to satisfy constraint: Member must satisfy constraint: [Member must satisfy enum value set: [%s]]",
			strings.Join(values, ", "), at, strings.Join(set, ", ")))
	}
}

func (v *apigwInvalid) statusCode(value string) {
	if !apigwStatusCodePattern.MatchString(value) {
		*v = append(*v, fmt.Sprintf(`Value '%s' at 'statusCode' failed to satisfy constraint: Member must satisfy regular expression pattern: [1-5]\d\d`, value))
	}
}

func (v apigwInvalid) write(w http.ResponseWriter) bool {
	switch len(v) {
	case 0:
		return false
	case 1:
		AWSError(w, "ValidationException", "1 validation error detected: "+v[0], http.StatusBadRequest)
	default:
		AWSError(w, "ValidationException", fmt.Sprintf("%d validation errors detected: %s", len(v), strings.Join(v, "; ")), http.StatusBadRequest)
	}
	return true
}

// apigwBodyChecks checks the body members whose constraints the operations
// enforce; input names the operation's input shape, as in createRestApiInput.
var apigwBodyChecks = map[string]func(body []byte, input string, v *apigwInvalid){
	"CreateRestApi": func(body []byte, input string, v *apigwInvalid) {
		var req struct {
			EndpointConfiguration *struct {
				Types         []string `json:"types"`
				IpAddressType *string  `json:"ipAddressType"`
			} `json:"endpointConfiguration"`
		}
		if json.Unmarshal(body, &req) != nil || req.EndpointConfiguration == nil {
			return
		}
		cfg := req.EndpointConfiguration
		v.enumList(cfg.Types, input+".endpointConfiguration.types", apigwEndpointTypeSet)
		if cfg.IpAddressType != nil {
			v.enum(*cfg.IpAddressType, input+".endpointConfiguration.ipAddressType", apigwIPAddressTypeSet)
		}
	},
	"PutIntegration": func(body []byte, input string, v *apigwInvalid) {
		var req struct {
			Type *string `json:"type"`
		}
		if json.Unmarshal(body, &req) == nil && req.Type != nil {
			v.enum(*req.Type, input+".type", apigwIntegrationTypeSet)
		}
	},
	"CreateDocumentationPart": func(body []byte, input string, v *apigwInvalid) {
		var req struct {
			Location *struct {
				Type *string `json:"type"`
			} `json:"location"`
		}
		if json.Unmarshal(body, &req) == nil && req.Location != nil && req.Location.Type != nil {
			v.enum(*req.Location.Type, input+".location.type", apigwDocLocationTypeSet)
		}
	},
}

// apigwValidated runs the operation's input constraint checks ahead of its
// handler: the patch operations' op enum, the body members of
// apigwBodyChecks, then the statusCode and responseType URI labels.
func apigwValidated(operation string, h http.HandlerFunc) http.HandlerFunc {
	input := string(unicode.ToLower(rune(operation[0]))) + operation[1:] + "Input"
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			AWSError(w, "BadRequestException", err.Error(), http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var v apigwInvalid
		if r.Method == http.MethodPatch {
			var req struct {
				PatchOperations []struct {
					Op string `json:"op"`
				} `json:"patchOperations"`
			}
			if json.Unmarshal(body, &req) == nil {
				for i, op := range req.PatchOperations {
					v.enum(op.Op, fmt.Sprintf("%s.patchOperations.%d.member.op", input, i+1), apigwPatchOpEnum)
				}
			}
		}
		if check, ok := apigwBodyChecks[operation]; ok {
			check(body, input, &v)
		}
		if code := r.PathValue("statusCode"); code != "" {
			v.statusCode(code)
		}
		if t := r.PathValue("responseType"); t != "" {
			v.enum(t, "responseType", apigwGatewayResponseTypeSet)
		}
		if !v.write(w) {
			h(w, r)
		}
	}
}

// apigwReadJSON decodes a request body as API Gateway's JSON protocol does:
// a scalar where a string belongs is a SerializationException naming the
// Java class the service read it as.
func apigwReadJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	err := sim.ReadJSON(r, v)
	if err == nil {
		return true
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) && typeErr.Type.Kind() == reflect.String {
		class, ok := map[string]string{
			"bool":   "java.lang.Boolean",
			"number": "com.amazon.coral.value.json.numbers.TruncatingBigNumber",
		}[typeErr.Value]
		if ok {
			AWSError(w, "SerializationException", "class "+class+" can not be converted to an String", http.StatusBadRequest)
			return false
		}
	}
	AWSError(w, "BadRequestException", err.Error(), http.StatusBadRequest)
	return false
}

// apigwMissingApi answers a request naming a REST API the account does not
// hold.
func apigwMissingApi(w http.ResponseWriter, apiID string) {
	AWSError(w, "NotFoundException", fmt.Sprintf("Invalid API identifier specified %s:%s", awsAccountID(), apiID), http.StatusNotFound)
}
