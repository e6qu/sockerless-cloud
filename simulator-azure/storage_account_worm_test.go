package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

func storageAccountWormARM(t *testing.T, srv *sim.Server, method, path, body string) map[string]any {
	t.Helper()
	now := time.Now().UTC()
	token, err := mintBootstrapSimJWT("https://management.azure.com/", now, now.Add(time.Hour))
	if err != nil {
		t.Fatalf("mint an ARM token: %v", err)
	}
	target := "/subscriptions/00000000-0000-0000-0000-000000000001/resourceGroups/storage-plane-rg" + path
	if strings.Contains(target, "?") {
		target += "&api-version=2024-01-01"
	} else {
		target += "?api-version=2024-01-01"
	}
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK && rec.Code != http.StatusCreated {
		t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s answered no JSON: %v", method, path, err)
	}
	return out
}

func jsonPath(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// An account created with version-level immutability turns versioning on,
// gives every container version-level support, and stamps each new version
// with its default policy unless the container has one of its own; the
// support outlives any update, the default policy follows it.
func TestStorageAccountVersionLevelImmutabilityStampsItsDefault(t *testing.T) {
	srv := buildStorageSoftDeleteSimulator(t)
	const account = "accountwormacct"
	accountPath := "/providers/Microsoft.Storage/storageAccounts/" + account
	storageAccountWormARM(t, srv, http.MethodPut, "", `{"location":"eastus"}`)
	storageAccountWormARM(t, srv, http.MethodPut, accountPath, `{"location":"eastus","kind":"StorageV2","sku":{"name":"Standard_LRS"},
		"properties":{"immutableStorageWithVersioning":{"enabled":true,"immutabilityPolicy":{
			"immutabilityPeriodSinceCreationInDays":3,"state":"Unlocked","allowProtectedAppendWrites":false}}}}`)

	acct := storageAccountWormARM(t, srv, http.MethodGet, accountPath, "")
	if got := jsonPath(acct, "properties", "immutableStorageWithVersioning", "immutabilityPolicy", "immutabilityPeriodSinceCreationInDays"); got != float64(3) {
		t.Fatalf("account reports a default policy of %v days", got)
	}
	service := storageAccountWormARM(t, srv, http.MethodGet, accountPath+"/blobServices/default", "")
	if jsonPath(service, "properties", "isVersioningEnabled") != true {
		t.Fatalf("versioning is off on the account: %v", service)
	}

	put := func(target string, headers map[string]string, want int) *httptest.ResponseRecorder {
		t.Helper()
		rec := storagePlaneReq(t, srv, http.MethodPut, account, "blob", target, []byte("data"), headers)
		assertStatus(t, rec, want, "PUT "+target)
		return rec
	}
	block := map[string]string{"x-ms-blob-type": "BlockBlob"}
	put("/ledger?restype=container", nil, http.StatusCreated)
	props := storagePlaneReq(t, srv, http.MethodGet, account, "blob", "/ledger?restype=container", nil, nil)
	if props.Header().Get("x-ms-immutable-storage-with-versioning-enabled") != "true" {
		t.Fatal("a container of the account lacks version-level support")
	}
	container := storageAccountWormARM(t, srv, http.MethodGet, accountPath+"/blobServices/default/containers/ledger", "")
	if jsonPath(container, "properties", "immutableStorageWithVersioning", "enabled") != true {
		t.Fatalf("the container's resource reports no version-level support: %v", container)
	}

	expiry := func(target string) time.Time {
		t.Helper()
		rec := storagePlaneReq(t, srv, http.MethodHead, account, "blob", target, nil, nil)
		assertStatus(t, rec, http.StatusOK, "HEAD "+target)
		raw := rec.Header().Get("x-ms-immutability-policy-until-date")
		if raw == "" {
			return time.Time{}
		}
		at, err := http.ParseTime(raw)
		if err != nil {
			t.Fatalf("%s: until-date %q: %v", target, raw, err)
		}
		return at
	}
	written := time.Now()
	put("/ledger/2026.csv", block, http.StatusCreated)
	if until := expiry("/ledger/2026.csv"); until.Before(written.AddDate(0, 0, 3).Add(-time.Second)) || until.After(time.Now().AddDate(0, 0, 3)) {
		t.Fatalf("the version is protected until %v, want three days from its write", until)
	}
	del := storagePlaneReq(t, srv, http.MethodDelete, account, "blob", "/ledger/2026.csv", nil, nil)
	assertStatus(t, del, http.StatusConflict, "DELETE a protected version")
	if code := del.Header().Get("x-ms-error-code"); code != "BlobImmutableDueToPolicy" {
		t.Fatalf("Delete Blob refused with %q", code)
	}

	put("/scratch?restype=container", nil, http.StatusCreated)
	storageAccountWormARM(t, srv, http.MethodPut, accountPath+"/blobServices/default/containers/scratch/immutabilityPolicies/default",
		`{"properties":{"immutabilityPeriodSinceCreationInDays":1}}`)
	put("/scratch/draft.txt", block, http.StatusCreated)
	if until := expiry("/scratch/draft.txt"); until.After(time.Now().AddDate(0, 0, 1)) {
		t.Fatalf("the container's one-day default yielded to the account's: protected until %v", until)
	}

	storageAccountWormARM(t, srv, http.MethodPatch, accountPath, `{"properties":{"immutableStorageWithVersioning":{"enabled":false,
		"immutabilityPolicy":{"immutabilityPeriodSinceCreationInDays":3,"state":"Disabled"}}}}`)
	acct = storageAccountWormARM(t, srv, http.MethodGet, accountPath, "")
	if jsonPath(acct, "properties", "immutableStorageWithVersioning", "enabled") != true {
		t.Fatal("an update turned the account's version-level support off")
	}
	put("/ledger/2027.csv", block, http.StatusCreated)
	if until := expiry("/ledger/2027.csv"); !until.IsZero() {
		t.Fatalf("a disabled default policy protected a version until %v", until)
	}
	if until := expiry("/ledger/2026.csv"); until.IsZero() {
		t.Fatal("disabling the default policy lifted the policy a version inherited")
	}
}
