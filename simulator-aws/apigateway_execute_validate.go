package main

import (
	"bytes"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim/gateway"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// apigwModelURLPrefix is how one model's schema names another in a $ref, as
// models-mappings-models gives it:
// https://apigateway.amazonaws.com/restapis/<api-id>/models/<model-name>.
const apigwModelURLPrefix = "https://apigateway.amazonaws.com/restapis/"

// apigwValidateBody checks the request body against the JSON Schema draft 4
// model the method's requestModels name for its content type, or for
// $default. A content type no model covers is not validated.
func apigwValidateBody(x *apigwExecution) error {
	contentType, _, err := mime.ParseMediaType(x.header.Get("Content-Type"))
	if err != nil {
		contentType = ""
	}
	name, ok := x.method.RequestModels[strings.ToLower(contentType)]
	if !ok {
		name, ok = x.method.RequestModels["$default"]
	}
	if !ok {
		return nil
	}
	schema, err := apigwCompileModel(x.api.Id, name, x.deployed.Models)
	if err != nil {
		return &gateway.Refusal{Kind: "DEFAULT_5XX", Status: http.StatusInternalServerError, Message: "Internal server error", Err: err}
	}
	invalid := func(reason string) error {
		x.validationError = reason
		x.logf("Request body does not match model schema for content type %s: %s", contentType, reason)
		return &gateway.Refusal{Kind: "BAD_REQUEST_BODY", Status: http.StatusBadRequest, Message: "Invalid request body"}
	}
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(x.body))
	if err != nil {
		return invalid("Invalid JSON: " + err.Error())
	}
	var ve *jsonschema.ValidationError
	if err := schema.Validate(instance); errors.As(err, &ve) {
		var reasons []string
		for _, unit := range ve.BasicOutput().Errors {
			if unit.Error != nil {
				reasons = append(reasons, fmt.Sprintf("%s: %s", unit.InstanceLocation, unit.Error))
			}
		}
		return invalid("[" + strings.Join(reasons, ", ") + "]")
	} else if err != nil {
		return invalid(err.Error())
	}
	return nil
}

// apigwModelLoader resolves a $ref to another model: one of the deployed API
// from the deployment's models, one of another API from its current models.
type apigwModelLoader struct {
	apiID  string
	models []APIGWModel
}

func (l apigwModelLoader) Load(url string) (any, error) {
	rest, ok := strings.CutPrefix(url, apigwModelURLPrefix)
	apiID, name, found := strings.Cut(rest, "/models/")
	if !ok || !found {
		return nil, fmt.Errorf("%s names no API Gateway model", url)
	}
	models := l.models
	if apiID != l.apiID {
		models = nil
		for _, k := range apigwModels.ListPrefix(apiID + "/") {
			models = append(models, k.Item)
		}
	}
	for _, m := range models {
		if m.Name == name {
			return jsonschema.UnmarshalJSON(strings.NewReader(m.Schema))
		}
	}
	return nil, fmt.Errorf("model %s not found in API %s", name, apiID)
}

func apigwCompileModel(apiID, name string, models []APIGWModel) (*jsonschema.Schema, error) {
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft4)
	c.UseLoader(apigwModelLoader{apiID: apiID, models: models})
	return c.Compile(apigwModelURLPrefix + apiID + "/models/" + name)
}
