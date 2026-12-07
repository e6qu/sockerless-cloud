package main

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// KeyVaultSecret is the data-plane secret resource. Real Azure stores
// per-version material; the sim collapses to the single current
// version (matches the read-most pattern runners use).
//
// This is the wire shape only — what handler responses serialise.
// The persistence shape (kvSecretStored) wraps it with Vault+Name
// fields needed for List filters; those fields must not appear on
// the wire so they live on the wrapper, not here.
type KeyVaultSecret struct {
	ID          string            `json:"id"` // Full URL `<vault>/secrets/{name}/<version>`
	Value       string            `json:"value"`
	Attributes  KeyVaultAttrs     `json:"attributes"`
	Tags        map[string]string `json:"tags,omitempty"`
	ContentType string            `json:"contentType,omitempty"`
}

// kvSecretVersion is one row in the per-secret version chain. Real
// Key Vault stores a separate immutable version per Put; clients can
// list them via `GET /secrets/{name}/versions` and read a specific
// one via `GET /secrets/{name}/{version}`. The latest version is the
// default read target on `GET /secrets/{name}`.
type kvSecretVersion struct {
	Version     string            `json:"version"`
	Value       string            `json:"value"`
	Attributes  KeyVaultAttrs     `json:"attributes"`
	Tags        map[string]string `json:"tags,omitempty"`
	ContentType string            `json:"contentType,omitempty"`
	// Managed marks the version of a certificate's addressable secret, whose
	// KeyID names the certificate's key version.
	Managed bool   `json:"managed,omitempty"`
	KeyID   string `json:"kid,omitempty"`
}

// kvSecretStored is the persistence record for a Key Vault secret —
// the chain of versions plus soft-delete state.
//
// State machine:
//
//	(SetSecret)            → active (versions appended)
//	(DeleteSecret)         → soft-deleted (DeletedAt set; row still
//	                         in primary store but reads via /secrets
//	                         404, reads via /deletedsecrets succeed)
//	(POST /deletedsecrets/{name}/recover)   → active again
//	(DELETE /deletedsecrets/{name})         → purged (row removed)
//
// See `.claude/skills/sim-state-machine-completeness/SKILL.md` for the
// rationale: the state field must exist + the canonical transitions
// must be implemented so SDKs that read DeletedAt / RecoveryId get
// real values instead of zero-string.
type kvSecretStored struct {
	Vault            string            `json:"vault"`
	Name             string            `json:"name"`
	Versions         []kvSecretVersion `json:"versions"`
	DeletedAt        int64             `json:"deletedAt,omitempty"`
	ScheduledPurgeAt int64             `json:"scheduledPurgeAt,omitempty"`
	RecoveryID       string            `json:"recoveryId,omitempty"`
}

// latest returns the most recently appended version. Empty struct
// when Versions is empty (shouldn't happen for an active secret —
// guarded at the handler level).
func (s kvSecretStored) latest() kvSecretVersion {
	if len(s.Versions) == 0 {
		return kvSecretVersion{}
	}
	return s.Versions[len(s.Versions)-1]
}

func (s kvSecretStored) findVersion(version string) (kvSecretVersion, bool) {
	for _, v := range s.Versions {
		if v.Version == version {
			return v, true
		}
	}
	return kvSecretVersion{}, false
}

// isDeleted reports whether the secret is in the soft-deleted state.
func (s kvSecretStored) isDeleted() bool { return s.DeletedAt > 0 }

func keyVaultSecretKey(vault, name string) string { return vault + "/" + name }

// kvMaxSecretBytes is the 25 KB a secret value holds.
const kvMaxSecretBytes = 25 * 1024

// kvSecretBundle is the canonical SecretBundle wire shape KV emits
// on a single-secret read. Distinct from kvSecretVersion (which is
// the persistence row): adds the full URL `id` and omits the
// version-only fields.
type kvSecretBundle struct {
	ID          string            `json:"id"`
	Value       string            `json:"value"`
	Attributes  KeyVaultAttrs     `json:"attributes"`
	Tags        map[string]string `json:"tags,omitempty"`
	ContentType string            `json:"contentType,omitempty"`
	KeyID       string            `json:"kid,omitempty"`
	Managed     bool              `json:"managed,omitempty"`
}

func secretBundle(r *http.Request, vault, name string, v kvSecretVersion) kvSecretBundle {
	return kvSecretBundle{
		ID:          buildKVURL(r, vault, "secrets", name, v.Version),
		Value:       v.Value,
		Attributes:  v.Attributes.inVault(vault),
		Tags:        v.Tags,
		ContentType: v.ContentType,
		KeyID:       v.KeyID,
		Managed:     v.Managed,
	}
}

// kvSecretItem is the SecretItem shape used inside SecretListResult.
// No Value (real KV doesn't include value bytes in list responses).
type kvSecretItem struct {
	ID          string            `json:"id"`
	Attributes  KeyVaultAttrs     `json:"attributes"`
	Tags        map[string]string `json:"tags,omitempty"`
	ContentType string            `json:"contentType,omitempty"`
	Managed     bool              `json:"managed,omitempty"`
}

// kvSecretListResult is the paged wrapper SDKs deserialise.
// `nextLink` is empty when there's only one page; this matches real
// KV for any sim that doesn't actually paginate.
type kvSecretListResult struct {
	Value    []kvSecretItem `json:"value"`
	NextLink string         `json:"nextLink,omitempty"`
}

// kvDeletedSecretBundle is the wire shape returned by `/deletedsecrets/...`
// reads — extends the SecretBundle with recovery metadata.
type kvDeletedSecretBundle struct {
	kvSecretBundle
	RecoveryID         string `json:"recoveryId"`
	DeletedDate        int64  `json:"deletedDate"`
	ScheduledPurgeDate int64  `json:"scheduledPurgeDate"`
}

func handleKVSetSecret(w http.ResponseWriter, r *http.Request, vault, name string) {
	var body struct {
		Value       string            `json:"value"`
		Tags        map[string]string `json:"tags,omitempty"`
		ContentType string            `json:"contentType,omitempty"`
		Attributes  *kvAttrsPatch     `json:"attributes,omitempty"`
	}
	if err := azureReadRequiredJSON(r, &body); err != nil {
		AzureError(w, "InvalidRequest",
			"Failed to parse request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if len(body.Value) > kvMaxSecretBytes {
		AzureErrorf(w, "BadParameter", http.StatusBadRequest,
			"The secret value is %d bytes; a secret holds at most %d.", len(body.Value), kvMaxSecretBytes)
		return
	}
	now := time.Now().Unix()
	attrs := KeyVaultAttrs{Enabled: true, Created: now, Updated: now}
	body.Attributes.apply(&attrs)
	newVersion := kvSecretVersion{
		Version:     sim.NewUUID(),
		Value:       body.Value,
		Attributes:  attrs,
		Tags:        body.Tags,
		ContentType: body.ContentType,
	}
	if kvCertNameHeldByDeletedCertificate(vault, name) {
		AzureErrorf(w, "Conflict", http.StatusConflict,
			"The name %q belongs to a certificate in a deleted state.", name)
		return
	}
	deleted, managed := false, false
	keyVaultData.Upsert(keyVaultSecretKey(vault, name), func(rec *kvSecretStored) {
		if rec.isDeleted() {
			deleted = true
			return
		}
		if kvSecretRecordManaged(*rec) {
			managed = true
			return
		}
		rec.Vault, rec.Name = vault, name
		rec.Versions = append(rec.Versions, newVersion)
	})
	if deleted {
		AzureErrorf(w, "Conflict", http.StatusConflict,
			"Secret %q is currently in a deleted state and must be purged or recovered before re-creating.", name)
		return
	}
	if managed {
		kvManagedRefusal(w, "Secret", "set")
		return
	}
	sim.WriteJSON(w, http.StatusOK, secretBundle(r, vault, name, newVersion))
}

func handleKVGetSecret(w http.ResponseWriter, r *http.Request, vault, name string) {
	rec, ok := keyVaultData.Get(keyVaultSecretKey(vault, name))
	if !ok || rec.isDeleted() || len(rec.Versions) == 0 {
		AzureErrorf(w, "SecretNotFound", http.StatusNotFound,
			"A secret with (name/id) %q was not found in this key vault.", name)
		return
	}
	kvWriteSecretRead(w, r, vault, name, rec.latest())
}

// kvWriteSecretRead answers a read of a secret version, which Key Vault
// refuses while the version is disabled whatever its nbf and exp.
func kvWriteSecretRead(w http.ResponseWriter, r *http.Request, vault, name string, v kvSecretVersion) {
	if !v.Attributes.Enabled {
		kvForbidden(w, "SecretDisabled", "Operation get is not allowed on a disabled secret.")
		return
	}
	sim.WriteJSON(w, http.StatusOK, secretBundle(r, vault, name, v))
}

// handleKVGetSecretVersion reads a specific version. Path:
// `/secrets/{name}/{version}`.
func handleKVGetSecretVersion(w http.ResponseWriter, r *http.Request, vault, name, version string) {
	rec, ok := keyVaultData.Get(keyVaultSecretKey(vault, name))
	if !ok || rec.isDeleted() {
		AzureErrorf(w, "SecretNotFound", http.StatusNotFound,
			"A secret with (name/id) %q was not found in this key vault.", name)
		return
	}
	v, found := rec.findVersion(version)
	if !found {
		AzureErrorf(w, "SecretNotFound", http.StatusNotFound,
			"Version %q of secret %q was not found.", version, name)
		return
	}
	kvWriteSecretRead(w, r, vault, name, v)
}

// handleKVPatchSecret updates a specific version's attributes /
// tags / contentType. Value is immutable per version; PATCH on the
// secret never changes value. Path: `/secrets/{name}/{version}`.
func handleKVPatchSecret(w http.ResponseWriter, r *http.Request, vault, name, version string) {
	var body struct {
		Tags        map[string]string `json:"tags,omitempty"`
		ContentType *string           `json:"contentType,omitempty"`
		Attributes  *kvAttrsPatch     `json:"attributes,omitempty"`
	}
	if err := azureReadRequiredJSON(r, &body); err != nil {
		AzureError(w, "InvalidRequest",
			"Failed to parse request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	var (
		patched      kvSecretVersion
		secretFound  bool
		versionFound bool
	)
	if rec, ok := keyVaultData.Get(keyVaultSecretKey(vault, name)); ok && !rec.isDeleted() && kvSecretRecordManaged(rec) {
		kvManagedRefusal(w, "Secret", "update")
		return
	}
	keyVaultData.Update(keyVaultSecretKey(vault, name), func(rec *kvSecretStored) {
		if rec.isDeleted() {
			return
		}
		secretFound = true
		for i := range rec.Versions {
			v := &rec.Versions[i]
			if v.Version != version {
				continue
			}
			versionFound = true
			if body.Tags != nil {
				v.Tags = body.Tags
			}
			if body.ContentType != nil {
				v.ContentType = *body.ContentType
			}
			body.Attributes.apply(&v.Attributes)
			v.Attributes.Updated = time.Now().Unix()
			patched = *v
			return
		}
	})
	switch {
	case !secretFound:
		AzureErrorf(w, "SecretNotFound", http.StatusNotFound,
			"A secret with (name/id) %q was not found in this key vault.", name)
	case !versionFound:
		AzureErrorf(w, "SecretNotFound", http.StatusNotFound,
			"Version %q of secret %q was not found.", version, name)
	default:
		sim.WriteJSON(w, http.StatusOK, secretBundle(r, vault, name, patched))
	}
}

func handleKVDeleteSecret(w http.ResponseWriter, r *http.Request, vault, name string) {
	key := keyVaultSecretKey(vault, name)
	rec, ok := keyVaultData.Get(key)
	if !ok || rec.isDeleted() {
		AzureErrorf(w, "SecretNotFound", http.StatusNotFound,
			"A secret with (name/id) %q was not found in this key vault.", name)
		return
	}
	if kvSecretRecordManaged(rec) {
		kvManagedRefusal(w, "Secret", "delete")
		return
	}
	now := time.Now().Unix()
	rec.DeletedAt = now
	rec.ScheduledPurgeAt = kvScheduledPurgeAt(vault, now)
	rec.RecoveryID = buildKVURL(r, vault, "deletedsecrets", name, "")
	keyVaultData.Put(key, rec)
	kvSchedulePurge(kvPurgeSecret, key, rec.ScheduledPurgeAt)
	emitDeletedSecretBundle(w, r, vault, name, rec)
}

func emitDeletedSecretBundle(w http.ResponseWriter, r *http.Request, vault, name string, rec kvSecretStored) {
	if len(rec.Versions) == 0 {
		AzureErrorf(w, "SecretNotFound", http.StatusNotFound,
			"A secret with (name/id) %q has no versions.", name)
		return
	}
	bundle := kvDeletedSecretBundle{
		kvSecretBundle:     secretBundle(r, vault, name, rec.latest()),
		RecoveryID:         rec.RecoveryID,
		DeletedDate:        rec.DeletedAt,
		ScheduledPurgeDate: rec.ScheduledPurgeAt,
	}
	sim.WriteJSON(w, http.StatusOK, bundle)
}

func handleKVListSecrets(w http.ResponseWriter, r *http.Request, vault string) {
	all := keyVaultData.Filter(func(s kvSecretStored) bool {
		return s.Vault == vault && !s.isDeleted() && len(s.Versions) > 0
	})
	recs, next, pageOK := kvPage(w, r, all, func(s kvSecretStored) string { return s.Name })
	if !pageOK {
		return
	}
	page := make([]kvSecretItem, 0, len(recs))
	for _, s := range recs {
		latest := s.latest()
		page = append(page, kvSecretItem{
			ID:          buildKVURL(r, s.Vault, "secrets", s.Name, ""),
			Attributes:  latest.Attributes.inVault(s.Vault),
			Tags:        latest.Tags,
			ContentType: latest.ContentType,
			Managed:     latest.Managed,
		})
	}
	out := kvSecretListResult{Value: page}
	if next != "" {
		out.NextLink = kvNextLink(r, next)
	}
	sim.WriteJSON(w, http.StatusOK, out)
}

// handleKVListSecretVersions returns the canonical paged
// SecretListResult of every version of a named secret.
// Path: `/secrets/{name}/versions`.
func handleKVListSecretVersions(w http.ResponseWriter, r *http.Request, vault, name string) {
	rec, ok := keyVaultData.Get(keyVaultSecretKey(vault, name))
	if !ok || rec.isDeleted() {
		AzureErrorf(w, "SecretNotFound", http.StatusNotFound,
			"A secret with (name/id) %q was not found in this key vault.", name)
		return
	}
	type ordered struct {
		order   string
		version kvSecretVersion
	}
	versions := make([]ordered, len(rec.Versions))
	for i, v := range rec.Versions {
		versions[i] = ordered{kvVersionOrder(v.Attributes.Created, i), v}
	}
	got, next, pageOK := kvPage(w, r, versions, func(o ordered) string { return o.order })
	if !pageOK {
		return
	}
	page := make([]kvSecretItem, 0, len(got))
	for _, o := range got {
		page = append(page, kvSecretItem{
			ID:          buildKVURL(r, vault, "secrets", name, o.version.Version),
			Attributes:  o.version.Attributes.inVault(vault),
			Tags:        o.version.Tags,
			ContentType: o.version.ContentType,
			Managed:     o.version.Managed,
		})
	}
	out := kvSecretListResult{Value: page}
	if next != "" {
		out.NextLink = kvNextLink(r, next)
	}
	sim.WriteJSON(w, http.StatusOK, out)
}

// handleKVGetDeletedSecret reads a soft-deleted secret. Path:
// `/deletedsecrets/{name}`.
func handleKVGetDeletedSecret(w http.ResponseWriter, r *http.Request, vault, name string) {
	rec, ok := keyVaultData.Get(keyVaultSecretKey(vault, name))
	if !ok || !rec.isDeleted() {
		AzureErrorf(w, "SecretNotFound", http.StatusNotFound,
			"Deleted secret %q was not found.", name)
		return
	}
	emitDeletedSecretBundle(w, r, vault, name, rec)
}

// handleKVListDeletedSecrets returns the paged list of soft-deleted
// secrets in the vault. Path: `/deletedsecrets`.
func handleKVListDeletedSecrets(w http.ResponseWriter, r *http.Request, vault string) {
	all := keyVaultData.Filter(func(s kvSecretStored) bool {
		return s.Vault == vault && s.isDeleted() && len(s.Versions) > 0
	})
	type deletedItem struct {
		kvSecretItem
		RecoveryID         string `json:"recoveryId"`
		DeletedDate        int64  `json:"deletedDate"`
		ScheduledPurgeDate int64  `json:"scheduledPurgeDate"`
	}
	recs, next, pageOK := kvPage(w, r, all, func(s kvSecretStored) string { return s.Name })
	if !pageOK {
		return
	}
	page := make([]deletedItem, 0, len(recs))
	for _, s := range recs {
		latest := s.latest()
		page = append(page, deletedItem{
			kvSecretItem: kvSecretItem{
				ID:          buildKVURL(r, s.Vault, "secrets", s.Name, ""),
				Attributes:  latest.Attributes.inVault(s.Vault),
				Tags:        latest.Tags,
				ContentType: latest.ContentType,
			},
			RecoveryID:         s.RecoveryID,
			DeletedDate:        s.DeletedAt,
			ScheduledPurgeDate: s.ScheduledPurgeAt,
		})
	}
	out := struct {
		Value    []deletedItem `json:"value"`
		NextLink string        `json:"nextLink,omitempty"`
	}{Value: page}
	if next != "" {
		out.NextLink = kvNextLink(r, next)
	}
	sim.WriteJSON(w, http.StatusOK, out)
}

func handleKVBackupSecret(w http.ResponseWriter, r *http.Request, vault, name string) {
	rec, ok := keyVaultData.Get(keyVaultSecretKey(vault, name))
	if !ok || rec.isDeleted() {
		AzureErrorf(w, "SecretNotFound", http.StatusNotFound,
			"A secret with (name/id) %q was not found in this key vault.", name)
		return
	}
	blob, err := json.Marshal(rec)
	if err != nil {
		AzureError(w, "InternalServerError", err.Error(), http.StatusInternalServerError)
		return
	}
	writeKVBackupBlob(w, blob)
}

func handleKVRestoreSecret(w http.ResponseWriter, r *http.Request, vault string) {
	blob, err := readKVBackupBlob(r)
	if err != nil {
		AzureError(w, "BadParameter", err.Error(), http.StatusBadRequest)
		return
	}
	var rec kvSecretStored
	if err := json.Unmarshal(blob, &rec); err != nil {
		AzureError(w, "BadParameter", "invalid secret backup blob: "+err.Error(), http.StatusBadRequest)
		return
	}
	if rec.Name == "" {
		AzureError(w, "BadParameter", "secret backup blob is missing secret name", http.StatusBadRequest)
		return
	}
	if _, exists := keyVaultData.Get(keyVaultSecretKey(vault, rec.Name)); exists {
		AzureErrorf(w, "Conflict", http.StatusConflict,
			"Secret %q already exists in this key vault.", rec.Name)
		return
	}
	rec.Vault = vault
	rec.DeletedAt = 0
	rec.ScheduledPurgeAt = 0
	rec.RecoveryID = ""
	keyVaultData.Put(keyVaultSecretKey(vault, rec.Name), rec)
	if len(rec.Versions) == 0 {
		AzureError(w, "BadParameter", "secret backup blob does not contain any secret versions", http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, secretBundle(r, vault, rec.Name, rec.latest()))
}

// handleKVRecoverDeletedSecret transitions a soft-deleted secret
// back to active. Path: `POST /deletedsecrets/{name}/recover`.
func handleKVRecoverDeletedSecret(w http.ResponseWriter, r *http.Request, vault, name string) {
	key := keyVaultSecretKey(vault, name)
	rec, ok := keyVaultData.Get(key)
	if !ok || !rec.isDeleted() {
		AzureErrorf(w, "SecretNotFound", http.StatusNotFound,
			"Deleted secret %q was not found.", name)
		return
	}
	rec.DeletedAt = 0
	rec.ScheduledPurgeAt = 0
	rec.RecoveryID = ""
	keyVaultData.Put(key, rec)
	kvCancelPurge(kvPurgeSecret, key)
	sim.WriteJSON(w, http.StatusOK, secretBundle(r, vault, name, rec.latest()))
}

// handleKVPurgeDeletedSecret permanently removes a soft-deleted
// secret. Path: `DELETE /deletedsecrets/{name}`.
func handleKVPurgeDeletedSecret(w http.ResponseWriter, r *http.Request, vault, name string) {
	key := keyVaultSecretKey(vault, name)
	rec, ok := keyVaultData.Get(key)
	if !ok || !rec.isDeleted() {
		AzureErrorf(w, "SecretNotFound", http.StatusNotFound,
			"Deleted secret %q was not found.", name)
		return
	}
	if kvPurgeRefused(w, vault) {
		return
	}
	keyVaultData.Delete(key)
	kvCancelPurge(kvPurgeSecret, key)
	w.WriteHeader(http.StatusNoContent)
}
