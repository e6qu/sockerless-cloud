package main

import (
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

// registerGlueClientTokens puts each listed operation on the ledger: a retry
// with the same parameters answers the first answer, and one with other
// parameters answers IdempotentParameterMismatchException.
func registerGlueClientTokens(r *AWSRouter, srv *sim.Server) {
	ledger := idem.New[AWSClientTokenAnswer](srv.DB(), "glue_client_tokens", 0)
	for _, operation := range glueClientTokenOperations {
		target := "AWSGlue." + operation
		if _, ok := r.Handler(target); !ok {
			panic("AWS Glue client-token operation " + operation + " has no handler")
		}
		r.Wrap(target, awsJSONClientToken{
			ledger: ledger,
			member: "ClientToken",
			scope:  func(map[string]any) string { return operation },
			refuse: func(w http.ResponseWriter, problem string) {
				glueWriteError(w, "IdempotentParameterMismatchException", problem)
			},
		}.wrap)
	}
}
