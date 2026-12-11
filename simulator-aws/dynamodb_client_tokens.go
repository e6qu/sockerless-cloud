package main

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/idem"
)

// A ClientToken of ImportTable or ExportTableToPointInTime stays in force for
// the 8 hours the members' documentation gives.
const ddbClientTokenWindow = 8 * time.Hour

var ddbExportTokens, ddbImportTokens *idem.Ledger[string]

// errDDBAnswered marks a start that wrote its own refusal.
var errDDBAnswered = errors.New("answered")

// ddbIdempotent records a job once per ClientToken and answers its ARN, or the
// ARN of the job a retry repeats, with replayed true; false when it answered
// the request itself.
// A retry with other parameters is refused with conflict, the exception the
// operation's error list names. The ledger compares the request without its
// ClientToken, which clientToken locates.
func ddbIdempotent[R any](w http.ResponseWriter, r *http.Request, ledger *idem.Ledger[string], conflict string, clientToken func(*R) *string,
	start func(http.ResponseWriter, *http.Request, R) (string, error)) (arn string, replayed, ok bool) {
	var req R
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return "", false, false
	}
	request := req
	token := *clientToken(&request)
	*clientToken(&request) = ""
	arn, replayed, err := ledger.Do("", token, request, func() (string, error) { return start(w, r, req) })
	switch {
	case errors.Is(err, idem.ErrMismatch):
		AWSError(w, conflict, fmt.Sprintf("ClientToken %s was used with different parameters", token), http.StatusBadRequest)
		return "", false, false
	case err != nil:
		return "", false, false
	}
	return arn, replayed, true
}
