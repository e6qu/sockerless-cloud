package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim/gateway"
)

func apigwv2APIModels(apiID string) []APIGWv2Model {
	var models []APIGWv2Model
	for _, k := range apigwv2Models.ListPrefix(apiID + "/") {
		models = append(models, k.Item)
	}
	return models
}

func apigwv2SchemaModels(models []APIGWv2Model) []APIGWModel {
	out := make([]APIGWModel, 0, len(models))
	for _, m := range models {
		out = append(out, APIGWModel{Name: m.Name, Schema: m.Schema})
	}
	return out
}

// apigwWSValidate checks a message against the model the route's
// requestModels name for the key its model selection expression selects,
// or for $default. apigateway-websocket-api-selection-expressions validates
// a route with a non-proxy integration only; a refused message gets the
// "Bad request body" reply apigateway-websocket-api-routes-integrations
// shows, and never reaches the backend.
func apigwWSValidate(e *apigwWSEvent) bool {
	route := e.route
	if len(route.RequestModels) == 0 {
		return true
	}
	id, _ := strings.CutPrefix(route.Target, "integrations/")
	switch e.conn.deployed.Integrations[id].IntegrationType {
	case "AWS_PROXY", "HTTP_PROXY":
		return true
	}
	key := "$default"
	if route.ModelSelectionExpression != "" {
		key, _ = apigwWSEvaluate(route.ModelSelectionExpression, e.body, nil)
	}
	name, ok := route.RequestModels[key]
	if !ok {
		name, ok = route.RequestModels["$default"]
	}
	if !ok {
		return true
	}
	apiID := e.conn.apiID()
	schema, err := apigwCompileModel(apiID, name, apigwv2SchemaModels(e.conn.deployed.Models), func(other string) []APIGWModel {
		return apigwv2SchemaModels(apigwv2APIModels(other))
	})
	if err != nil {
		e.refuse(&gateway.Refusal{Status: http.StatusInternalServerError, Message: "Internal server error", Err: err})
		e.reply = apigwWSGatewayMessage(e, "Internal server error")
		return false
	}
	reason, invalid := apigwSchemaViolation(schema, e.body)
	if !invalid {
		return true
	}
	e.validationError = reason
	e.refuse(&gateway.Refusal{Kind: "BAD_REQUEST_BODY", Status: http.StatusBadRequest, Message: "Bad request body", Err: errors.New(reason)})
	e.reply, _ = json.Marshal(struct {
		Message      string `json:"message"`
		ConnectionID string `json:"connectionId"`
		MessageID    string `json:"messageId"`
	}{"Bad request body", e.conn.id, e.messageID})
	return false
}

// apigwWSRequireAPIKey checks the API key of a $connect route that requires
// one: an enabled key, from the x-api-key header or the Lambda authorizer's
// usage identifier key as the API's key selection expression names, in a
// usage plan that covers the API's stage and meters the connection.
func apigwWSRequireAPIKey(c *apigwWSConnection) *gateway.Refusal {
	forbidden := &gateway.Refusal{Kind: "INVALID_API_KEY", Status: http.StatusForbidden, Message: "Forbidden"}
	value := c.header.Get("x-api-key")
	if c.deployed.Api.ApiKeySelectionExpression == "$context.authorizer.usageIdentifierKey" {
		value = c.usageIdentifierKey
	}
	if value == "" {
		return forbidden
	}
	key, ok := apigwKeysByValue.Lookup(apigwApiKeys, value, func(k APIGWApiKey) []string { return []string{k.Value} })
	if !ok || !key.Enabled {
		return forbidden
	}
	stageKey := c.apiID() + "/" + c.stage.StageName
	for _, up := range apigwPlansByStage.LookupAll(apigwUsagePlans, stageKey, apigwPlanStages) {
		if _, ok := apigwUsagePlanKeys.Get(up.Id + "/" + key.Id); !ok {
			continue
		}
		for _, stage := range up.ApiStages {
			if stage.ApiId+"/"+stage.Stage == stageKey {
				c.apiKey = &key
				if refusal := apigwMeterKey(up, stage, key.Id, ""); refusal != nil {
					return refusal
				}
				return nil
			}
		}
	}
	return forbidden
}
