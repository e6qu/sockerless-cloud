package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
)

func buildStorageSoftDeleteSimulator(t *testing.T) *sim.Server {
	t.Helper()
	t.Setenv("SIM_RUNTIME", "process")
	srv, err := buildSimulator(sim.Config{Provider: "azure", ListenAddr: ":0", LogLevel: "error"})
	if err != nil {
		t.Fatalf("build simulator: %v", err)
	}
	t.Cleanup(bg.Await)
	t.Cleanup(srv.StopBackground)
	return srv
}

func storageSoftDeleteARM(t *testing.T, srv *sim.Server, account, path, body string) {
	t.Helper()
	storageTestEnsureAccount(t, srv, account)
	now := time.Now().UTC()
	token, err := mintBootstrapSimJWT("https://management.azure.com/", now, now.Add(time.Hour))
	if err != nil {
		t.Fatalf("mint an ARM token: %v", err)
	}
	target := "/subscriptions/00000000-0000-0000-0000-000000000001/resourceGroups/storage-plane-rg" +
		"/providers/Microsoft.Storage/storageAccounts/" + account + path + "?api-version=2024-01-01"
	req := httptest.NewRequest(http.MethodPut, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT %s: %d %s", path, rec.Code, rec.Body.String())
	}
}

func storageDueFor(t *testing.T, entry string) time.Time {
	t.Helper()
	due, ok := storageDeletions.Due(entry)
	if !ok {
		t.Fatalf("%s has no expiry", entry)
	}
	return due
}

// A soft-deleted blob is deleted permanently when the retention period that
// was in force at its deletion ends; a later change to the policy does not
// move it.
func TestBlobSoftDeleteExpiresAfterTheRetentionAtDeletion(t *testing.T) {
	srv := buildStorageSoftDeleteSimulator(t)
	const account, container = "softexpiryacct", "expiring"
	put := func(target string, body []byte, headers map[string]string, want int) {
		t.Helper()
		assertStatus(t, storagePlaneReq(t, srv, http.MethodPut, account, "blob", target, body, headers), want, "PUT "+target)
	}
	put("/"+container+"?restype=container", nil, nil, http.StatusCreated)
	put("/"+container+"/doomed.txt", []byte("doomed"), map[string]string{"x-ms-blob-type": "BlockBlob"}, http.StatusCreated)
	put("/?restype=service&comp=properties",
		[]byte(`<StorageServiceProperties><DeleteRetentionPolicy><Enabled>true</Enabled><Days>2</Days></DeleteRetentionPolicy></StorageServiceProperties>`),
		nil, http.StatusAccepted)
	assertStatus(t, storagePlaneReq(t, srv, http.MethodDelete, account, "blob", "/"+container+"/doomed.txt", nil, nil),
		http.StatusAccepted, "DeleteBlob")
	put("/?restype=service&comp=properties",
		[]byte(`<StorageServiceProperties><DeleteRetentionPolicy><Enabled>true</Enabled><Days>30</Days></DeleteRetentionPolicy></StorageServiceProperties>`),
		nil, http.StatusAccepted)

	key := blobObjectKey(account, container, "doomed.txt")
	b, _ := blobObjects.Get(key)
	deletedAt, err := time.Parse(http.TimeFormat, b.DeletedTime)
	if err != nil {
		t.Fatal(err)
	}
	due := storageDueFor(t, storageExpireBlob+key)
	if want := deletedAt.AddDate(0, 0, 2); !due.Equal(want) {
		t.Fatalf("expiry = %v, want %v", due, want)
	}
	if got := storageRemainingRetentionDays(b.DeletedTime, b.RetentionDays, deletedAt.Add(30*time.Hour)); got != 1 {
		t.Fatalf("RemainingRetentionDays 30 hours after the delete = %d, want 1", got)
	}

	storageDeletions.Settle(due.Add(-time.Second))
	if _, ok := blobObjects.Get(key); !ok {
		t.Fatal("the blob was deleted before its retention period ended")
	}
	storageDeletions.Settle(due)
	if _, ok := blobObjects.Get(key); ok {
		t.Fatal("the blob outlived its retention period")
	}
	assertStatus(t, storagePlaneReq(t, srv, http.MethodPut, account, "blob", "/"+container+"/doomed.txt?comp=undelete", nil, nil),
		http.StatusNotFound, "UndeleteBlob after expiry")
}

// A soft-deleted container keeps its blobs apart from a new container of its
// name, and takes them with it when its retention period ends.
func TestContainerSoftDeleteExpiresWithItsBlobs(t *testing.T) {
	srv := buildStorageSoftDeleteSimulator(t)
	const account, container = "ctrexpiryacct", "expiring"
	storageSoftDeleteARM(t, srv, account, "/blobServices/default",
		`{"properties":{"containerDeleteRetentionPolicy":{"enabled":true,"days":3}}}`)
	assertStatus(t, storagePlaneReq(t, srv, http.MethodPut, account, "blob", "/"+container+"?restype=container", nil, nil),
		http.StatusCreated, "CreateContainer")
	assertStatus(t, storagePlaneReq(t, srv, http.MethodPut, account, "blob", "/"+container+"/inside.txt", []byte("inside"),
		map[string]string{"x-ms-blob-type": "BlockBlob"}), http.StatusCreated, "PutBlob")
	live, _ := blobContainersData.Get(blobContainerKey(account, container))
	assertStatus(t, storagePlaneReq(t, srv, http.MethodDelete, account, "blob", "/"+container+"?restype=container", nil, nil),
		http.StatusAccepted, "DeleteContainer")
	assertStatus(t, storagePlaneReq(t, srv, http.MethodPut, account, "blob", "/"+container+"?restype=container", nil, nil),
		http.StatusCreated, "CreateContainer over the deleted name")
	if got := blobsInContainer(account, container); len(got) != 0 {
		t.Fatalf("the new container holds %d blobs of the deleted one", len(got))
	}

	label := blobDeletedContainerLabel(container, live.Version)
	if got := blobsInContainer(account, label); len(got) != 1 {
		t.Fatalf("the deleted container holds %d blobs, want 1", len(got))
	}
	deletedKey := blobDeletedContainerKey(account, container, live.Version)
	storageDeletions.Settle(storageDueFor(t, storageExpireContainer+deletedKey))
	if _, ok := blobContainersData.Get(deletedKey); ok {
		t.Fatal("the deleted container outlived its retention period")
	}
	if got := blobsInContainer(account, label); len(got) != 0 {
		t.Fatalf("%d blobs outlived their deleted container", len(got))
	}
	if _, ok := blobContainersData.Get(blobContainerKey(account, container)); !ok {
		t.Fatal("the expiry removed the live container of the same name")
	}
}

// A share deleted through Azure Resource Manager is soft-deleted under the
// account's policy, and its contents go when its retention period ends.
func TestShareSoftDeleteThroughARMExpires(t *testing.T) {
	srv := buildStorageSoftDeleteSimulator(t)
	const account, share = "shareexpiryacct", "expiring-share"
	storageSoftDeleteARM(t, srv, account, "/fileServices/default",
		`{"properties":{"shareDeleteRetentionPolicy":{"enabled":true,"days":4}}}`)
	storageSoftDeleteARM(t, srv, account, "/fileServices/default/shares/"+share, `{"properties":{"shareQuota":5}}`)
	assertStatus(t, storagePlaneReq(t, srv, http.MethodPut, account, "file", "/"+share+"?restype=share&comp=snapshot", nil, nil),
		http.StatusCreated, "Snapshot Share")

	now := time.Now().UTC()
	token, err := mintBootstrapSimJWT("https://management.azure.com/", now, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodDelete, "/subscriptions/00000000-0000-0000-0000-000000000001/resourceGroups/storage-plane-rg"+
		"/providers/Microsoft.Storage/storageAccounts/"+account+"/fileServices/default/shares/"+share+"?api-version=2024-01-01", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE share: %d %s", rec.Code, rec.Body.String())
	}

	deleted := fileDeletedSharesUnder(account + "/")
	if len(deleted) != 1 || deleted[0].RetentionDays != 4 {
		t.Fatalf("deleted shares = %+v, want one kept for 4 days", deleted)
	}
	label := filesDeletedShareLabel(share, deleted[0].Version)
	if got := filesShareSnapshotsFor(account, label); len(got) != 1 {
		t.Fatalf("the deleted share keeps %d snapshots, want its one", len(got))
	}
	if got := filesShareSnapshotsFor(account, share); len(got) != 0 {
		t.Fatalf("the deleted share's snapshots stay under its live name: %+v", got)
	}
	key := fileDeletedShareKey(account, share, deleted[0].Version)
	storageDeletions.Settle(storageDueFor(t, storageExpireShare+key))
	if _, ok := fileDeletedShares.Get(key); ok {
		t.Fatal("the deleted share outlived its retention period")
	}
	if got := filesShareSnapshotsFor(account, label); len(got) != 0 {
		t.Fatalf("the expired share's snapshots outlived it: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(fileShareSnapshotRoot(account), label)); !os.IsNotExist(err) {
		t.Fatalf("the expired share's snapshot directory remains: %v", err)
	}
}

func blobDeletedSnapshots(account, container, blob string) []BlobObject {
	var out []BlobObject
	for _, b := range blobRecords(account, container, blob) {
		if b.Snapshot != "" && b.Deleted {
			out = append(out, b)
		}
	}
	return out
}

// An overwrite under blob soft delete keeps the blob's prior state as a
// soft-deleted snapshot that Undelete Blob restores and the retention period
// expires.
func TestBlobOverwriteUnderSoftDeleteKeepsThePriorState(t *testing.T) {
	srv := buildStorageSoftDeleteSimulator(t)
	const account, container = "overwriteacct", "kept"
	put := func(target string, body []byte, headers map[string]string, want int) {
		t.Helper()
		assertStatus(t, storagePlaneReq(t, srv, http.MethodPut, account, "blob", target, body, headers), want, "PUT "+target)
	}
	blockBlob := map[string]string{"x-ms-blob-type": "BlockBlob"}
	put("/"+container+"?restype=container", nil, nil, http.StatusCreated)
	put("/"+container+"/doc.txt", []byte("first"), blockBlob, http.StatusCreated)
	put("/?restype=service&comp=properties",
		[]byte(`<StorageServiceProperties><DeleteRetentionPolicy><Enabled>true</Enabled><Days>3</Days></DeleteRetentionPolicy></StorageServiceProperties>`),
		nil, http.StatusAccepted)

	put("/"+container+"/doc.txt", []byte("second"), blockBlob, http.StatusCreated)
	kept := blobDeletedSnapshots(account, container, "doc.txt")
	if len(kept) != 1 {
		t.Fatalf("Put Blob left %d soft-deleted snapshots, want 1", len(kept))
	}
	deletedAt, err := time.Parse(http.TimeFormat, kept[0].DeletedTime)
	if err != nil {
		t.Fatal(err)
	}
	if due := storageDueFor(t, storageExpireBlob+blobObjectKeyOf(kept[0])); !due.Equal(deletedAt.AddDate(0, 0, 3)) {
		t.Fatalf("the snapshot expires %v, want 3 days after the overwrite", due)
	}

	put("/"+container+"/source.txt", []byte("third"), blockBlob, http.StatusCreated)
	source := "http://" + account + ".blob.localhost/" + container + "/source.txt"
	put("/"+container+"/doc.txt", nil, map[string]string{"x-ms-copy-source": source}, http.StatusAccepted)
	if got := len(blobDeletedSnapshots(account, container, "doc.txt")); got != 2 {
		t.Fatalf("Copy Blob left %d soft-deleted snapshots, want 2", got)
	}

	assertStatus(t, storagePlaneReq(t, srv, http.MethodPut, account, "blob", "/"+container+"/doc.txt?comp=undelete", nil, nil),
		http.StatusOK, "UndeleteBlob")
	if got := len(blobDeletedSnapshots(account, container, "doc.txt")); got != 0 {
		t.Fatalf("Undelete Blob left %d snapshots deleted", got)
	}
	read := storagePlaneReq(t, srv, http.MethodGet, account, "blob", "/"+container+"/doc.txt?snapshot="+url.QueryEscape(kept[0].Snapshot), nil, nil)
	assertStatus(t, read, http.StatusOK, "GetBlob snapshot")
	if body := read.Body.String(); body != "first" {
		t.Fatalf("the restored snapshot reads %q, want the state before the first overwrite", body)
	}
	if body := storagePlaneReq(t, srv, http.MethodGet, account, "blob", "/"+container+"/doc.txt", nil, nil).Body.String(); body != "third" {
		t.Fatalf("the base blob reads %q, want the last write", body)
	}
}

// Replacing a soft-deleted blob with one of another type deletes its
// soft-deleted data permanently.
func TestBlobOfAnotherTypeOverASoftDeletedBlobPurgesIt(t *testing.T) {
	srv := buildStorageSoftDeleteSimulator(t)
	const account, container = "retypeacct", "retyped"
	put := func(target string, body []byte, headers map[string]string, want int) {
		t.Helper()
		assertStatus(t, storagePlaneReq(t, srv, http.MethodPut, account, "blob", target, body, headers), want, "PUT "+target)
	}
	put("/"+container+"?restype=container", nil, nil, http.StatusCreated)
	put("/?restype=service&comp=properties",
		[]byte(`<StorageServiceProperties><DeleteRetentionPolicy><Enabled>true</Enabled><Days>3</Days></DeleteRetentionPolicy></StorageServiceProperties>`),
		nil, http.StatusAccepted)
	put("/"+container+"/disk", []byte("block"), map[string]string{"x-ms-blob-type": "BlockBlob"}, http.StatusCreated)
	put("/"+container+"/disk", []byte("block again"), map[string]string{"x-ms-blob-type": "BlockBlob"}, http.StatusCreated)
	assertStatus(t, storagePlaneReq(t, srv, http.MethodDelete, account, "blob", "/"+container+"/disk",
		nil, map[string]string{"x-ms-delete-snapshots": "include"}), http.StatusAccepted, "DeleteBlob")
	if len(blobDeletedSnapshots(account, container, "disk")) == 0 {
		t.Fatal("deleting the blob kept no soft-deleted snapshot")
	}

	put("/"+container+"/disk", nil, map[string]string{"x-ms-blob-type": "PageBlob", "x-ms-blob-content-length": "512"}, http.StatusCreated)
	for _, b := range blobRecords(account, container, "disk") {
		if b.Deleted {
			t.Fatalf("soft-deleted record %q outlived its replacement by a page blob", b.Snapshot)
		}
	}
}
