package main

import (
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
)

// kvPurges holds the scheduledPurgeDate of every soft-deleted vault, Managed
// HSM, key, secret and certificate; Key Vault purges each when its date comes.
var kvPurges *deadline.Queue

const (
	kvPurgeVault       = "vault/"
	kvPurgeManagedHSM  = "managedhsm/"
	kvPurgeKey         = "key/"
	kvPurgeSecret      = "secret/"
	kvPurgeCertificate = "certificate/"

	kvDefaultSoftDeleteRetentionInDays = 90
)

// registerKVPurges makes the queue; registerManagedHSMTail starts it, with
// startKVPurges, once the last store a purge settles exists.
func registerKVPurges(srv *sim.Server) {
	kvPurges = deadline.New(sim.MakeStore[deadline.Entry](srv.DB(), "keyvault_scheduled_purges"), kvSettlePurge)
}

// kvScheduledPurgeAt is when an object deleted from vault at deletedAt is
// purged: the vault's softDeleteRetentionInDays later.
func startKVPurges(srv *sim.Server) {
	err := sim.Migrate(srv.DB(), "keyvault/scheduled-purges", func() error {
		for _, row := range keyVaultKeys.ListPrefix("") {
			if row.Item.isDeleted() {
				kvSchedulePurge(kvPurgeKey, row.ID, row.Item.ScheduledPurgeAt)
			}
		}
		for _, row := range keyVaultData.ListPrefix("") {
			if row.Item.isDeleted() {
				kvSchedulePurge(kvPurgeSecret, row.ID, row.Item.ScheduledPurgeAt)
			}
		}
		for _, row := range keyVaultCertificates.ListPrefix("") {
			if row.Item.isDeleted() {
				kvSchedulePurge(kvPurgeCertificate, row.ID, row.Item.ScheduledPurgeAt)
			}
		}
		for _, row := range deletedVaults.ListPrefix("") {
			if at, err := time.Parse(time.RFC3339, row.Item.Properties.ScheduledPurgeDate); err == nil {
				kvPurges.Schedule(kvPurgeVault+row.ID, at)
			}
		}
		for _, row := range deletedManagedHSMs.ListPrefix("") {
			if at, err := time.Parse(time.RFC3339, row.Item.Properties.ScheduledPurge); err == nil {
				kvPurges.Schedule(kvPurgeManagedHSM+row.ID, at)
			}
		}
		return nil
	})
	if err != nil {
		log.Fatalf("key vault: %v", err)
	}
	kvPurges.Start()
}

func kvScheduledPurgeAt(vault string, deletedAt int64) int64 {
	days := kvDefaultSoftDeleteRetentionInDays
	if v, ok := keyVaultByName(vault); ok && v.Properties.SoftDeleteRetentionInDays > 0 {
		days = v.Properties.SoftDeleteRetentionInDays
	}
	return time.Unix(deletedAt, 0).AddDate(0, 0, days).Unix()
}

func kvSchedulePurge(kind, key string, at int64) {
	kvPurges.Schedule(kind+key, time.Unix(at, 0))
}

func kvCancelPurge(kind, key string) {
	kvPurges.Cancel(kind + key)
}

func kvSettlePurge(entry string, due time.Time) {
	switch {
	case strings.HasPrefix(entry, kvPurgeKey):
		key := strings.TrimPrefix(entry, kvPurgeKey)
		if rec, ok := keyVaultKeys.Get(key); ok && rec.isDeleted() && rec.ScheduledPurgeAt == due.Unix() {
			keyVaultKeys.Delete(key)
		}
	case strings.HasPrefix(entry, kvPurgeSecret):
		key := strings.TrimPrefix(entry, kvPurgeSecret)
		if rec, ok := keyVaultData.Get(key); ok && rec.isDeleted() && rec.ScheduledPurgeAt == due.Unix() {
			keyVaultData.Delete(key)
		}
	case strings.HasPrefix(entry, kvPurgeCertificate):
		key := strings.TrimPrefix(entry, kvPurgeCertificate)
		if rec, ok := keyVaultCertificates.Get(key); ok && rec.isDeleted() && rec.ScheduledPurgeAt == due.Unix() {
			keyVaultCertificates.Delete(key)
		}
	case strings.HasPrefix(entry, kvPurgeVault):
		id := strings.TrimPrefix(entry, kvPurgeVault)
		if v, ok := deletedVaults.Get(id); ok && kvSameInstant(v.Properties.ScheduledPurgeDate, due) {
			kvPurgeDeletedVault(v)
		}
	case strings.HasPrefix(entry, kvPurgeManagedHSM):
		id := strings.TrimPrefix(entry, kvPurgeManagedHSM)
		if h, ok := deletedManagedHSMs.Get(id); ok && kvSameInstant(h.Properties.ScheduledPurge, due) {
			deletedManagedHSMs.Delete(id)
		}
	}
}

func kvSameInstant(rfc3339 string, due time.Time) bool {
	at, err := time.Parse(time.RFC3339, rfc3339)
	return err == nil && at.Equal(due)
}

// kvPurgeDeletedVault destroys a soft-deleted vault with the keys, secrets and
// certificates it held, unless a vault of its name lives again.
func kvPurgeDeletedVault(v DeletedKeyVault) {
	deletedVaults.Delete(v.ID)
	deletedVaultStates.Delete(v.ID)
	kvCancelPurge(kvPurgeVault, v.ID)
	if _, live := keyVaultByName(v.Name); live {
		return
	}
	labels := []string{v.Name}
	if lower := strings.ToLower(v.Name); lower != v.Name {
		labels = append(labels, lower)
	}
	for _, label := range labels {
		kvPurgeVaultContents(label)
	}
}

func kvPurgeVaultContents(vault string) {
	prefix := vault + "/"
	for _, keyed := range keyVaultKeys.ListPrefix(prefix) {
		keyVaultKeys.Delete(keyed.ID)
		kvCancelPurge(kvPurgeKey, keyed.ID)
	}
	for _, keyed := range keyVaultData.ListPrefix(prefix) {
		keyVaultData.Delete(keyed.ID)
		kvCancelPurge(kvPurgeSecret, keyed.ID)
	}
	for _, keyed := range keyVaultCertificates.ListPrefix(prefix) {
		keyVaultCertificates.Delete(keyed.ID)
		kvCancelPurge(kvPurgeCertificate, keyed.ID)
	}
	keyVaultCertContacts.Delete(vault)
	for _, keyed := range keyVaultCertIssuers.ListPrefix(prefix) {
		keyVaultCertIssuers.Delete(keyed.ID)
	}
}

// kvPurgeRefused refuses a data-plane purge in a purge-protected vault, whose
// deleted objects only the service's own purge at the end of the retention
// period removes.
func kvPurgeRefused(w http.ResponseWriter, vault string) bool {
	v, ok := keyVaultByName(vault)
	if !ok || !v.Properties.EnablePurgeProtection {
		return false
	}
	AzureErrorf(w, "Forbidden", http.StatusForbidden,
		"Operation \"purge\" is not allowed because purge protection is enabled for this vault. Key Vault service will automatically purge it after the retention period has passed.\r\nVault: %s;location=%s",
		vault, v.Location)
	return true
}
