package main

import (
	"log"
	"net/http"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
)

// kmsDeletions holds each PendingDeletion key's DeletionDate; when it passes,
// AWS KMS deletes the key, its key material and every alias that refers to it
// (ScheduleKeyDeletion in kms.smithy.json.gz).
var kmsDeletions *deadline.Queue

const (
	kmsDefaultPendingWindowInDays = 30
	kmsMinPendingWindowInDays     = 7
	kmsMaxPendingWindowInDays     = 30
)

func registerKMSDeletion(srv *sim.Server) {
	kmsDeletions = deadline.New(sim.MakeStore[deadline.Entry](srv.DB(), "kms_key_deletions"), kmsSettleKeyDeletion)
	// An earlier build recorded no DeletionDate; such a key waits the default
	// period from the upgrade.
	err := sim.Migrate(srv.DB(), "kms_keys/deletion-dates", func() error {
		for _, key := range kmsKeys.Filter(func(k KMSKey) bool { return k.KeyState == "PendingDeletion" }) {
			due := time.Unix(int64(key.DeletionDate), 0)
			if key.DeletionDate == 0 {
				due = time.Now().UTC().AddDate(0, 0, kmsDefaultPendingWindowInDays).Truncate(time.Second)
				kmsKeys.Update(key.KeyId, func(k *KMSKey) { k.DeletionDate = float64(due.Unix()) })
			}
			kmsDeletions.Schedule(key.KeyId, due)
		}
		return nil
	})
	if err != nil {
		log.Fatalf("kms: %v", err)
	}
	kmsDeletions.Start()
}

func kmsPendingDeletion(key KMSKey) bool {
	return key.KeyState == "PendingDeletion" || key.KeyState == "PendingReplicaDeletion"
}

// kmsRefusePendingDeletion answers the KMSInvalidStateException kms-key-state.md.gz
// lists (footnote 3) for an operation a key pending deletion refuses.
func kmsRefusePendingDeletion(w http.ResponseWriter, keyId string, key KMSKey) bool {
	if !kmsPendingDeletion(key) {
		return false
	}
	AWSErrorf(w, "KMSInvalidStateException", http.StatusBadRequest,
		"%s is pending deletion.", kmsKeyArn(keyId))
	return true
}

// kmsKeyStateError is the refusal of a cryptographic operation on a key that
// is not Enabled, worded as kms-key-state.md.gz's footnotes 1 and 2 word it.
func kmsKeyStateError(keyId string, key KMSKey) *kmsRequestError {
	if kmsIsUsable(key) {
		return nil
	}
	if kmsPendingDeletion(key) {
		return &kmsRequestError{"DisabledException", http.StatusConflict, kmsKeyArn(keyId) + " is pending deletion."}
	}
	return &kmsRequestError{"DisabledException", http.StatusConflict, kmsKeyArn(keyId) + " is disabled."}
}

func handleKMSScheduleKeyDeletion(w http.ResponseWriter, r *http.Request) {
	var req struct {
		KeyId               string `json:"KeyId"`
		PendingWindowInDays *int32 `json:"PendingWindowInDays"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	window := int32(kmsDefaultPendingWindowInDays)
	if req.PendingWindowInDays != nil {
		window = *req.PendingWindowInDays
		if window < kmsMinPendingWindowInDays || window > kmsMaxPendingWindowInDays {
			AWSErrorf(w, "ValidationException", http.StatusBadRequest,
				"1 validation error detected: Value '%d' at 'pendingWindowInDays' failed to satisfy constraint: Member must have value between %d and %d",
				window, kmsMinPendingWindowInDays, kmsMaxPendingWindowInDays)
			return
		}
	}
	keyId, ok := kmsResolveOr404(w, r, req.KeyId)
	if !ok {
		return
	}
	key, _ := kmsKeys.Get(keyId)
	if kmsRefusePendingDeletion(w, keyId, key) {
		return
	}
	resp := map[string]any{
		"KeyId":               kmsKeyArn(keyId),
		"PendingWindowInDays": window,
	}
	if key.MultiRegion && len(key.Replicas) > 0 {
		// The waiting period begins only once the last replica is deleted.
		kmsKeys.Update(keyId, func(k *KMSKey) {
			k.KeyState = "PendingReplicaDeletion"
			k.PendingDeletionWindowInDays = window
			k.DeletionDate = 0
		})
		resp["KeyState"] = "PendingReplicaDeletion"
		sim.WriteJSON(w, http.StatusOK, resp)
		return
	}
	due := time.Now().UTC().AddDate(0, 0, int(window)).Truncate(time.Second)
	kmsKeys.Update(keyId, func(k *KMSKey) {
		k.KeyState = "PendingDeletion"
		k.DeletionDate = float64(due.Unix())
		k.PendingDeletionWindowInDays = 0
	})
	kmsDeletions.Schedule(keyId, due)
	resp["KeyState"] = "PendingDeletion"
	resp["DeletionDate"] = float64(due.Unix())
	sim.WriteJSON(w, http.StatusOK, resp)
}

// handleKMSCancelKeyDeletion returns a key whose deletion is cancelled to
// Disabled (CancelKeyDeletion in kms.smithy.json.gz).
func handleKMSCancelKeyDeletion(w http.ResponseWriter, r *http.Request) {
	var req struct {
		KeyId string `json:"KeyId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	keyId, ok := kmsResolveOr404(w, r, req.KeyId)
	if !ok {
		return
	}
	key, _ := kmsKeys.Get(keyId)
	if !kmsPendingDeletion(key) {
		AWSErrorf(w, "KMSInvalidStateException", http.StatusBadRequest,
			"%s is not pending deletion.", kmsKeyArn(keyId))
		return
	}
	kmsKeys.Update(keyId, func(k *KMSKey) {
		k.KeyState = "Disabled"
		k.DeletionDate = 0
		k.PendingDeletionWindowInDays = 0
	})
	kmsDeletions.Cancel(keyId)
	sim.WriteJSON(w, http.StatusOK, map[string]any{"KeyId": kmsKeyArn(keyId)})
}

// kmsSettleKeyDeletion deletes a key whose waiting period has ended, with its
// key material, grants, pending imports and aliases.
func kmsSettleKeyDeletion(keyId string, due time.Time) {
	key, ok := kmsKeys.Get(keyId)
	if !ok || key.KeyState != "PendingDeletion" || int64(key.DeletionDate) != due.Unix() {
		return
	}
	for _, alias := range listAliasesForKey(keyId) {
		kmsAliases.Delete(alias)
		kmsAliasNames.Delete(alias)
	}
	for _, grant := range kmsGrants.Filter(func(g KMSGrant) bool { return g.KeyId == keyId }) {
		kmsGrants.Delete(grant.GrantId)
	}
	for _, params := range kmsImportTokens.Filter(func(p kmsImportParams) bool { return p.KeyId == keyId }) {
		kmsImportTokens.Delete(params.ImportToken)
	}
	kmsKeyMaterial.Delete(keyId)
	kmsAsymmetricKeyMaterial.Delete(keyId)
	iamDeleteResourcePolicy(kmsKeyPolicyArn(keyId))
	kmsKeys.Delete(keyId)
}
