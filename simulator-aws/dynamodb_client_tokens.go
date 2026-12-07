package main

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/e6qu/sockerless-cloud/sim/idem"
)

// A ClientToken of ImportTable or ExportTableToPointInTime stays in force for
// the 8 hours the members' documentation gives.
const ddbClientTokenWindow = 8 * time.Hour

var ddbExportTokens, ddbImportTokens *idem.Ledger[string]

// errDDBAnswered marks a start that wrote its own refusal.
var errDDBAnswered = errors.New("answered")

// ddbIdempotent starts a job once per ClientToken and answers its ARN, or the
// ARN of the job a retry repeats; false when it answered the request itself.
// A retry with other parameters is refused with conflict, the exception the
// operation's error list names.
func ddbIdempotent(w http.ResponseWriter, ledger *idem.Ledger[string], token string, request any, conflict string, start func() (string, error)) (string, bool) {
	arn, _, err := ledger.Do("", token, request, start)
	switch {
	case errors.Is(err, idem.ErrMismatch):
		AWSError(w, conflict, fmt.Sprintf("ClientToken %s was used with different parameters", token), http.StatusBadRequest)
		return "", false
	case err != nil:
		return "", false
	}
	return arn, true
}
