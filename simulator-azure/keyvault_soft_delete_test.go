package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
)

func resetKVSoftDeleteStores(t *testing.T) {
	t.Helper()
	bg.Await()
	keyVaults = sim.MakeStore[KeyVault](nil, "keyvaults")
	deletedVaults = sim.MakeStore[DeletedKeyVault](nil, "keyvault_deleted_vaults")
	deletedVaultStates = sim.MakeStore[KeyVault](nil, "keyvault_deleted_vault_states")
	keyVaultData = sim.MakeStore[kvSecretStored](nil, "keyvault_secrets")
	keyVaultKeys = sim.MakeStore[kvKeyStored](nil, "keyvault_keys")
	keyVaultCertificates = sim.MakeStore[kvCertStored](nil, "keyvault_certificates")
	keyVaultCertContacts = sim.MakeStore[kvCertContacts](nil, "keyvault_certificate_contacts")
	keyVaultCertIssuers = sim.MakeStore[kvCertIssuerStored](nil, "keyvault_certificate_issuers")
	deletedManagedHSMs = sim.MakeStore[DeletedManagedHSM](nil, "keyvault_deleted_managed_hsms")
	kvPurges = deadline.New(sim.MakeStore[deadline.Entry](nil, "keyvault_scheduled_purges"), kvSettlePurge)
}

// A deleted key is purged softDeleteRetentionInDays after its deletion, the
// retention its vault declares.
func TestKVDeletedKeyIsPurgedAfterItsVaultsRetention(t *testing.T) {
	resetKVSoftDeleteStores(t)
	vaultID := keyVaultResourceID("sub", "rg", "retains")
	keyVaults.Put(vaultID, KeyVault{ID: vaultID, Name: "retains", Properties: KeyVaultProperties{SoftDeleteRetentionInDays: 7}})
	keyVaultKeys.Put(keyVaultKeyKey("retains", "k1"), kvKeyStored{Vault: "retains", Name: "k1"})

	r := httptest.NewRequest(http.MethodDelete, "https://retains.vault.azure.net/keys/k1", nil)
	handleKVDeleteKey(httptest.NewRecorder(), r, "retains", "k1")
	rec, _ := keyVaultKeys.Get(keyVaultKeyKey("retains", "k1"))
	if !rec.isDeleted() {
		t.Fatal("the key is not soft-deleted")
	}
	purgeAt := time.Unix(rec.DeletedAt, 0).AddDate(0, 0, 7)
	if rec.ScheduledPurgeAt != purgeAt.Unix() {
		t.Fatalf("scheduledPurgeDate %v, want the vault's seven days later, %v", time.Unix(rec.ScheduledPurgeAt, 0), purgeAt)
	}

	kvPurges.Settle(purgeAt.Add(-time.Second))
	if _, ok := keyVaultKeys.Get(keyVaultKeyKey("retains", "k1")); !ok {
		t.Fatal("the key was purged before its scheduledPurgeDate")
	}
	kvPurges.Settle(purgeAt)
	if _, ok := keyVaultKeys.Get(keyVaultKeyKey("retains", "k1")); ok {
		t.Fatal("the key outlived its scheduledPurgeDate")
	}
}

func TestKVRecoveredKeyIsNotPurged(t *testing.T) {
	resetKVSoftDeleteStores(t)
	keyVaultKeys.Put(keyVaultKeyKey("v", "k"), kvKeyStored{Vault: "v", Name: "k",
		Versions: []kvKeyVersion{{KeyVaultKey: KeyVaultKey{Attributes: KeyVaultAttrs{Enabled: true}}}}})
	r := httptest.NewRequest(http.MethodDelete, "https://v.vault.azure.net/keys/k", nil)
	handleKVDeleteKey(httptest.NewRecorder(), r, "v", "k")
	rec, _ := keyVaultKeys.Get(keyVaultKeyKey("v", "k"))
	handleKVRecoverDeletedKey(httptest.NewRecorder(), r, "v", "k")
	kvPurges.Settle(time.Unix(rec.ScheduledPurgeAt, 0).AddDate(1, 0, 0))
	rec, ok := keyVaultKeys.Get(keyVaultKeyKey("v", "k"))
	if !ok || rec.isDeleted() {
		t.Fatalf("the recovered key is %v (present %v)", rec, ok)
	}
}

// Purging a deleted vault destroys what it held, so a vault created later
// under its name starts empty.
func TestKVPurgedVaultTakesItsContents(t *testing.T) {
	resetKVSoftDeleteStores(t)
	keyVaultKeys.Put(keyVaultKeyKey("gone", "k"), kvKeyStored{Vault: "gone", Name: "k"})
	keyVaultData.Put(keyVaultSecretKey("gone", "s"), kvSecretStored{Name: "s"})
	keyVaultKeys.Put(keyVaultKeyKey("gone2", "k"), kvKeyStored{Vault: "gone2", Name: "k"})
	purgeAt := time.Now().UTC().Truncate(time.Second).AddDate(0, 0, 90)
	id := deletedVaultID("sub", "westeurope", "gone")
	deletedVaults.Put(id, DeletedKeyVault{ID: id, Name: "gone",
		Properties: DeletedKeyVaultProperties{ScheduledPurgeDate: purgeAt.Format(time.RFC3339)}})
	kvPurges.Schedule(kvPurgeVault+id, purgeAt)

	kvPurges.Settle(purgeAt)
	if _, ok := deletedVaults.Get(id); ok {
		t.Fatal("the deleted vault outlived its scheduledPurgeDate")
	}
	if _, ok := keyVaultKeys.Get(keyVaultKeyKey("gone", "k")); ok {
		t.Fatal("the purged vault's key survived")
	}
	if _, ok := keyVaultData.Get(keyVaultSecretKey("gone", "s")); ok {
		t.Fatal("the purged vault's secret survived")
	}
	if _, ok := keyVaultKeys.Get(keyVaultKeyKey("gone2", "k")); !ok {
		t.Fatal("a vault whose name extends the purged vault's lost its key")
	}
}
