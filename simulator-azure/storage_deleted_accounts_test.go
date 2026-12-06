package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A deleted account's data stays through its 14-day recovery period and goes
// when the period ends.
func TestStorageDeletedAccountDataGoesWhenRecoveryEnds(t *testing.T) {
	srv := buildStorageTestSim(t)
	const account, queue = "deletedacct", "kept"
	assertStatus(t, storagePlaneReq(t, srv, http.MethodPut, account, "queue", "/"+queue, nil, nil), http.StatusCreated, "CreateQueue")
	assertStatus(t, storagePlaneReq(t, srv, http.MethodPut, account, "blob", "/kept?restype=container", nil, nil), http.StatusCreated, "CreateContainer")

	acct, ok := azureStorageAccountByName(account)
	if !ok {
		t.Fatal("the account does not exist")
	}
	now := time.Now().UTC()
	token, err := mintBootstrapSimJWT("https://management.azure.com/", now, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodDelete, acct.ID+"?api-version=2023-05-01", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	assertStatus(t, rec, http.StatusOK, "delete the account")

	record, ok := storageDeletedAccounts.Get(storageDeletedAccountKey(account))
	if !ok || record.Properties.StorageAccountResourceID != acct.ID {
		t.Fatalf("the deleted account is recorded as %+v (found %v)", record, ok)
	}
	deleted, err := time.Parse(time.RFC3339, record.Properties.DeletionTime)
	if err != nil {
		t.Fatal(err)
	}
	held := func() bool {
		_, q := queueData.Get(queueKey(account, queue))
		_, c := blobContainersData.Get(blobContainerKey(account, "kept"))
		return q && c
	}

	storageSettleDeletedAccount(storageDeletedAccountKey(account), deleted.AddDate(0, 0, storageAccountRecoveryDays-1))
	if !held() {
		t.Fatal("the data went before the recovery period ended")
	}
	storageSettleDeletedAccount(storageDeletedAccountKey(account), deleted.AddDate(0, 0, storageAccountRecoveryDays))
	if held() {
		t.Fatal("the data outlived the recovery period")
	}
	if _, ok := storageDeletedAccounts.Get(storageDeletedAccountKey(account)); ok {
		t.Fatal("the deleted account is still listed after its recovery period")
	}
}
