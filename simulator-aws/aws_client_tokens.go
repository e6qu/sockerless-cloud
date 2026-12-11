package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/e6qu/sockerless-cloud/sim/idem"
)

// AWSClientTokenAnswer is the first answer to a JSON request under a client
// token.
type AWSClientTokenAnswer struct {
	ContentType string `json:"contentType"`
	Body        string `json:"body"`
}

var errAWSClientTokenNotRecorded = errors.New("the request failed")

// awsJSONClientToken names where a JSON operation keeps its client token and
// how its service holds and refuses one.
type awsJSONClientToken struct {
	ledger *idem.Ledger[AWSClientTokenAnswer]
	// member is the request member that carries the token.
	member string
	// scope holds a token apart from the same token in another scope.
	scope func(params map[string]any) string
	// invalid reports why the service refuses a token, or "".
	invalid func(token string) string
	// refuse answers a token that is invalid or was used with other
	// parameters.
	refuse func(w http.ResponseWriter, problem string)
	// ignoreMismatch answers a token used with other parameters with the
	// first answer, for a service that ignores such a retry without an error.
	ignoreMismatch bool
}

// wrap answers a retry that carries the same token and parameters with the
// first answer, and one with other parameters through refuse.
func (c awsJSONClientToken) wrap(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			AWSError(w, "SerializationException", "read request: "+err.Error(), http.StatusBadRequest)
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
		token, _ := params[c.member].(string)
		if token == "" {
			next(w, r)
			return
		}
		if c.invalid != nil {
			if problem := c.invalid(token); problem != "" {
				c.refuse(w, problem)
				return
			}
		}
		delete(params, c.member)
		answer, replayed, err := c.ledger.Do(c.scope(params), token, params, func() (AWSClientTokenAnswer, error) {
			capture := &awsCapturingWriter{ResponseWriter: w}
			next(capture, r)
			if capture.status < 200 || capture.status > 299 {
				return AWSClientTokenAnswer{}, errAWSClientTokenNotRecorded
			}
			return AWSClientTokenAnswer{ContentType: w.Header().Get("Content-Type"), Body: capture.body.String()}, nil
		})
		switch {
		case errors.Is(err, idem.ErrMismatch) && !c.ignoreMismatch:
			c.refuse(w, c.member+" "+token+" was already used with different parameters")
			return
		case errors.Is(err, idem.ErrMismatch):
		case err != nil || !replayed:
			return
		}
		if answer.ContentType != "" {
			w.Header().Set("Content-Type", answer.ContentType)
		}
		_, _ = w.Write([]byte(answer.Body))
	}
}

// awsTokenOfPrintableASCII reports why token is not 1 to limit characters in
// the range 33-126, as Amazon ECS bounds its client tokens, or "".
func awsTokenOfPrintableASCII(limit int) func(string) string {
	return func(token string) string {
		if len(token) > limit {
			return fmt.Sprintf("The client token must be at most %d characters.", limit)
		}
		for i := 0; i < len(token); i++ {
			if token[i] < 33 || token[i] > 126 {
				return "The client token must contain only ASCII characters in the range 33-126."
			}
		}
		return ""
	}
}
