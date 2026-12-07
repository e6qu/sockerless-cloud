package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/idem"
)

// glueClientTokenOperations are the served AWS Glue operations whose input
// carries a ClientToken the Smithy model marks or documents as an idempotency
// token.
var glueClientTokenOperations = []string{
	"AssociateGlossaryTerms", "CreateDataQualityRuleset", "CreateGlossary", "CreateGlossaryTerm",
	"DisassociateGlossaryTerms", "PublishDataQualityResultV2", "PutAsset", "PutAttachment",
	"PutDataCatalogExportConfiguration", "PutFormType", "StartDataQualityRuleRecommendationRun",
	"StartDataQualityRulesetEvaluationRun", "UpdateAsset", "UpdateGlossary", "UpdateGlossaryTerm",
}

// GlueClientTokenAnswer is the first answer to a request under a client token.
type GlueClientTokenAnswer struct {
	ContentType string `json:"contentType"`
	Body        string `json:"body"`
}

var glueClientTokens *idem.Ledger[GlueClientTokenAnswer]

var errGlueNotRecorded = errors.New("the request failed")

// registerGlueClientTokens puts each listed operation on the ledger: a retry
// with the same parameters answers the first answer, and one with other
// parameters answers IdempotentParameterMismatchException.
func registerGlueClientTokens(r *AWSRouter, srv *sim.Server) {
	glueClientTokens = idem.New[GlueClientTokenAnswer](srv.DB(), "glue_client_tokens", 0)
	for _, operation := range glueClientTokenOperations {
		target := "AWSGlue." + operation
		if _, ok := r.Handler(target); !ok {
			panic("AWS Glue client-token operation " + operation + " has no handler")
		}
		r.Wrap(target, func(next http.HandlerFunc) http.HandlerFunc {
			return glueWithClientToken(operation, next)
		})
	}
}

func glueWithClientToken(operation string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			glueWriteError(w, "InvalidInputException", "read request: "+err.Error())
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		var params map[string]any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if decoder.Decode(&params) != nil {
			next(w, r)
			return
		}
		token, _ := params["ClientToken"].(string)
		if token == "" {
			next(w, r)
			return
		}
		delete(params, "ClientToken")
		answer, replayed, err := glueClientTokens.Do(operation, token, params, func() (GlueClientTokenAnswer, error) {
			capture := &awsCapturingWriter{ResponseWriter: w}
			next(capture, r)
			if capture.status < 200 || capture.status > 299 {
				return GlueClientTokenAnswer{}, errGlueNotRecorded
			}
			return GlueClientTokenAnswer{ContentType: w.Header().Get("Content-Type"), Body: capture.body.String()}, nil
		})
		switch {
		case errors.Is(err, idem.ErrMismatch):
			glueWriteError(w, "IdempotentParameterMismatchException",
				"ClientToken "+token+" was already used with different parameters")
		case err != nil || !replayed:
		default:
			if answer.ContentType != "" {
				w.Header().Set("Content-Type", answer.ContentType)
			}
			_, _ = w.Write([]byte(answer.Body))
		}
	}
}
