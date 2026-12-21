package main

import (
	"io"
	"net/http"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// The @connections API a backend reaches a WebSocket client through, the API
// Gateway Management API: POST sends the request body to the client as a
// message, GET describes the connection and DELETE closes it. Every call is
// signed with Signature Version 4 and needs execute-api:ManageConnections on
// arn:aws:execute-api:<region>:<account>:<api-id>/<stage>/<method>/@connections/<id>.

func apigwWSServeConnections(w http.ResponseWriter, r *http.Request, apiID, stage, connectionID string) {
	switch r.Method {
	case http.MethodPost, http.MethodGet, http.MethodDelete:
	default:
		sim.WriteJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, apigwWSMaxMessage+1))
	if err != nil {
		AWSErrorf(w, "BadRequestException", http.StatusBadRequest, "%v", err)
		return
	}
	if iamAccessKeyIDFromRequest(r) == "" {
		AWSErrorf(w, "ForbiddenException", http.StatusForbidden, "Missing Authentication Token")
		return
	}
	result, sigErr := sigv4Verify(r, body)
	if sigErr != nil {
		AWSErrorf(w, "ForbiddenException", http.StatusForbidden, "%s", sigErr.message)
		return
	}
	if result == sigv4NoCredential {
		AWSErrorf(w, "ForbiddenException", http.StatusForbidden, "Missing Authentication Token")
		return
	}
	resource := awsRegionalARN("execute-api", apiID+"/"+stage+"/"+r.Method+"/@connections/"+connectionID)
	denial, allowed, registered := iamAuthorizeDenial(r, "execute-api:ManageConnections", resource, nil)
	if !registered {
		AWSErrorf(w, "ForbiddenException", http.StatusForbidden, "The security token included in the request is invalid.")
		return
	}
	if denial.Explicit || !allowed {
		AWSErrorf(w, "ForbiddenException", http.StatusForbidden, "User: %s is not authorized to perform: execute-api:ManageConnections on resource: %s", denial.Principal, resource)
		return
	}
	value, ok := apigwWSConnections.Load(connectionID)
	c, _ := value.(*apigwWSConnection)
	if !ok || c.apiID() != apiID || c.stage.StageName != stage || c.closedByServer() != nil {
		AWSError(w, "GoneException", "", http.StatusGone)
		return
	}
	switch r.Method {
	case http.MethodPost:
		if len(body) > apigwWSMaxMessage {
			AWSErrorf(w, "PayloadTooLargeException", http.StatusRequestEntityTooLarge, "Message too long")
			return
		}
		if err := c.ws.writeText(body); err != nil {
			AWSError(w, "GoneException", "", http.StatusGone)
			return
		}
		apigwWSCountCallback(c)
		w.WriteHeader(http.StatusOK)
	case http.MethodGet:
		sim.WriteJSON(w, http.StatusOK, map[string]any{
			"connectedAt":  apigwWSTimestamp(c.connectedAt),
			"identity":     map[string]string{"sourceIp": c.sourceIP, "userAgent": c.userAgent},
			"lastActiveAt": apigwWSTimestamp(c.lastActive()),
		})
	case http.MethodDelete:
		c.close(wsCloseNormal, "")
		w.WriteHeader(http.StatusNoContent)
	}
}

// apigwWSTimestamp is the Management API's date-time timestamp format.
func apigwWSTimestamp(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }
