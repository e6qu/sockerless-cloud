package main

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

type KMSGrant struct {
	GrantId           string         `json:"GrantId"`
	KeyId             string         `json:"KeyId"`
	Name              string         `json:"Name,omitempty"`
	GranteePrincipal  string         `json:"GranteePrincipal"`
	RetiringPrincipal string         `json:"RetiringPrincipal,omitempty"`
	Operations        []string       `json:"Operations"`
	Constraints       map[string]any `json:"Constraints,omitempty"`
	CreationDate      float64        `json:"CreationDate"`
	IssuingAccount    string         `json:"IssuingAccount"`
}

var kmsGrants sim.Store[KMSGrant]

func registerKMSGrants(r *AWSRouter, srv *sim.Server) {
	kmsGrants = sim.MakeStore[KMSGrant](srv.DB(), "kms_grants")
	r.Register("TrentService.CreateGrant", handleKMSCreateGrant)
	r.Register("TrentService.ListGrants", handleKMSListGrants)
	r.Register("TrentService.RevokeGrant", handleKMSRevokeGrant)
	r.Register("TrentService.GenerateDataKeyWithoutPlaintext", handleKMSGenerateDataKeyWithoutPlaintext)
	r.Register("TrentService.ReEncrypt", handleKMSReEncrypt)
}

func handleKMSCreateGrant(w http.ResponseWriter, r *http.Request) {
	var req struct {
		KeyId             string         `json:"KeyId"`
		GranteePrincipal  string         `json:"GranteePrincipal"`
		RetiringPrincipal string         `json:"RetiringPrincipal"`
		Operations        []string       `json:"Operations"`
		Constraints       map[string]any `json:"Constraints"`
		Name              string         `json:"Name"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	keyId, ok := resolveKMSKey(req.KeyId)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusBadRequest, "Key %q does not exist", req.KeyId)
		return
	}
	if key, _ := kmsKeys.Get(keyId); kmsRefusePendingDeletion(w, keyId, key) {
		return
	}
	if req.GranteePrincipal == "" {
		AWSError(w, "ValidationException", "GranteePrincipal is required", http.StatusBadRequest)
		return
	}
	grant := KMSGrant{
		GrantId:           sim.NewUUID(),
		KeyId:             keyId,
		Name:              req.Name,
		GranteePrincipal:  req.GranteePrincipal,
		RetiringPrincipal: req.RetiringPrincipal,
		Operations:        req.Operations,
		Constraints:       req.Constraints,
		CreationDate:      float64(time.Now().Unix()),
		IssuingAccount:    "arn:aws:iam::" + awsAccountID() + ":root",
	}
	kmsGrants.Put(grant.GrantId, grant)
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"GrantId":    grant.GrantId,
		"GrantToken": kmsGrantToken(),
	})
}

func handleKMSListGrants(w http.ResponseWriter, r *http.Request) {
	var req struct {
		KeyId            string `json:"KeyId"`
		GrantId          string `json:"GrantId"`
		GranteePrincipal string `json:"GranteePrincipal"`
		Limit            int    `json:"Limit"`
		Marker           string `json:"Marker"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	keyId, ok := resolveKMSKey(req.KeyId)
	if !ok {
		AWSErrorf(w, "NotFoundException", http.StatusBadRequest, "Key %q does not exist", req.KeyId)
		return
	}
	var matched []KMSGrant
	for _, g := range kmsGrants.List() {
		if g.KeyId != keyId {
			continue
		}
		if req.GrantId != "" && g.GrantId != req.GrantId {
			continue
		}
		if req.GranteePrincipal != "" && g.GranteePrincipal != req.GranteePrincipal {
			continue
		}
		matched = append(matched, g)
	}
	page, next, pageOK := awsKeyPage(w, kmsBadToken, matched, func(it KMSGrant) string { return it.GrantId }, req.Marker, req.Limit, 100)
	if !pageOK {
		return
	}
	out := map[string]any{
		"Grants":    page,
		"Truncated": next != "",
	}
	if next != "" {
		out["NextMarker"] = next
	}
	sim.WriteJSON(w, http.StatusOK, out)
}

func handleKMSRevokeGrant(w http.ResponseWriter, r *http.Request) {
	var req struct {
		KeyId   string `json:"KeyId"`
		GrantId string `json:"GrantId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	if _, ok := resolveKMSKey(req.KeyId); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusBadRequest, "Key %q does not exist", req.KeyId)
		return
	}
	if _, ok := kmsGrants.Get(req.GrantId); !ok {
		AWSErrorf(w, "NotFoundException", http.StatusBadRequest, "Grant %q does not exist", req.GrantId)
		return
	}
	kmsGrants.Delete(req.GrantId)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func kmsGrantToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}
