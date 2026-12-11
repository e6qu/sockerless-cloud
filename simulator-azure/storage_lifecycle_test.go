package main

import (
	"net/http"
	"testing"
	"time"
)

func storageLifecyclePolicyID(account string) string {
	acctID := armResourceID("00000000-0000-0000-0000-000000000001", "storage-plane-rg", "Microsoft.Storage", "storageAccounts", account)
	return armChildID(acctID, "managementPolicies", "default")
}

func storageLifecycleNextRun(t *testing.T, account string) time.Time {
	t.Helper()
	due, ok := storageLifecycleRuns.Due(storageLifecyclePolicyID(account))
	if !ok {
		t.Fatalf("%s's policy has no run scheduled", account)
	}
	return due
}

// A policy first runs a day after it is written and daily after that; each run
// tiers and deletes the objects whose conditions have passed, cheapest action
// first, and deletes a current version only once its snapshots are gone.
func TestStorageLifecyclePolicyRunsDaily(t *testing.T) {
	srv := buildStorageSoftDeleteSimulator(t)
	const account = "lifecycleacct"
	put := func(target string, headers map[string]string, want int) {
		t.Helper()
		assertStatus(t, storagePlaneReq(t, srv, http.MethodPut, account, "blob", target, []byte("data"), headers), want, "PUT "+target)
	}
	block := map[string]string{"x-ms-blob-type": "BlockBlob"}
	written := time.Now()
	storageSoftDeleteARM(t, srv, account, "/managementPolicies/default", `{"properties":{"policy":{"rules":[
		{"name":"cool-logs","enabled":true,"type":"Lifecycle","definition":{
			"filters":{"blobTypes":["blockBlob"],"prefixMatch":["logs/app"]},
			"actions":{"baseBlob":{"tierToCool":{"daysAfterModificationGreaterThan":0},"delete":{"daysAfterModificationGreaterThan":3}},
				"snapshot":{"delete":{"daysAfterCreationGreaterThan":2}}}}},
		{"name":"archive-tagged","type":"Lifecycle","definition":{
			"filters":{"blobTypes":["blockBlob","appendBlob"],"blobIndexMatch":[{"name":"keep","op":"==","value":"cold"}]},
			"actions":{"baseBlob":{"tierToArchive":{"daysAfterCreationGreaterThan":0},"tierToCool":{"daysAfterCreationGreaterThan":0}}}}},
		{"name":"disabled","enabled":false,"type":"Lifecycle","definition":{
			"filters":{"blobTypes":["blockBlob"]},"actions":{"baseBlob":{"delete":{"daysAfterModificationGreaterThan":0}}}}}]}}}`)
	put("/logs?restype=container", nil, http.StatusCreated)
	put("/logs/app-1.txt", block, http.StatusCreated)
	put("/logs/other.txt", block, http.StatusCreated)
	put("/logs/tagged.txt", map[string]string{"x-ms-blob-type": "BlockBlob", "x-ms-tags": "keep=cold"}, http.StatusCreated)
	put("/logs/app-1.txt?comp=snapshot", nil, http.StatusCreated)

	first := storageLifecycleNextRun(t, account)
	if first.Before(written.Add(24*time.Hour)) || first.After(time.Now().Add(24*time.Hour)) {
		t.Fatalf("first run at %v, want 24 hours after the policy was written", first)
	}
	storageLifecycleRuns.Settle(first.Add(-time.Second))
	if b, _ := blobObjects.Get(blobObjectKey(account, "logs", "app-1.txt")); b.AccessTier != "Hot" {
		t.Fatalf("the policy ran before its first run: tier %q", b.AccessTier)
	}

	storageLifecycleRuns.Settle(first)
	tiers := map[string]string{"app-1.txt": "Cool", "other.txt": "Hot", "tagged.txt": "Archive"}
	for name, want := range tiers {
		if b, _ := blobObjects.Get(blobObjectKey(account, "logs", name)); b.AccessTier != want {
			t.Fatalf("%s after the first run: tier %q, want %q", name, b.AccessTier, want)
		}
	}
	second := storageLifecycleNextRun(t, account)
	if !second.Equal(first.Add(24 * time.Hour)) {
		t.Fatalf("second run at %v, want a day after the first", second)
	}

	// Runs fall whole days after the policy was written, and the objects date
	// from the same second, so day N's run is the edge of an N-day condition:
	// assert one day either side of it.
	snapshots := func() int {
		n := 0
		for _, b := range blobRecords(account, "logs", "app-1.txt") {
			if b.Snapshot != "" {
				n++
			}
		}
		return n
	}
	if snapshots() != 1 {
		t.Fatal("the snapshot went before its two days had passed")
	}
	storageLifecycleRuns.Settle(second)
	if _, ok := blobObjects.Get(blobObjectKey(account, "logs", "app-1.txt")); !ok {
		t.Fatal("the base blob went before three days had passed")
	}
	storageLifecycleRuns.Settle(storageLifecycleNextRun(t, account))
	if n := snapshots(); n != 0 {
		t.Fatalf("%d snapshots survived the run after their two days", n)
	}
	storageLifecycleRuns.Settle(storageLifecycleNextRun(t, account))
	storageLifecycleRuns.Settle(storageLifecycleNextRun(t, account))
	if _, ok := blobObjects.Get(blobObjectKey(account, "logs", "app-1.txt")); ok {
		t.Fatal("the base blob outlived its three days")
	}
	if _, ok := blobObjects.Get(blobObjectKey(account, "logs", "other.txt")); !ok {
		t.Fatal("the disabled rule deleted a blob")
	}
}

// With access time tracking on, a read sets the blob's last access time, and
// a blob a rule cooled with enableAutoTierToHotFromCool returns to hot on its
// next read.
func TestStorageLifecycleAutoTiersAReadBlobToHot(t *testing.T) {
	srv := buildStorageSoftDeleteSimulator(t)
	const account = "lifecycleaccess"
	storageSoftDeleteARM(t, srv, account, "/blobServices/default",
		`{"properties":{"lastAccessTimeTrackingPolicy":{"enable":true}}}`)
	storageSoftDeleteARM(t, srv, account, "/managementPolicies/default", `{"properties":{"policy":{"rules":[
		{"name":"idle","type":"Lifecycle","definition":{"filters":{"blobTypes":["blockBlob"]},
			"actions":{"baseBlob":{"enableAutoTierToHotFromCool":true,"tierToCool":{"daysAfterLastAccessTimeGreaterThan":0}}}}}]}}}`)
	assertStatus(t, storagePlaneReq(t, srv, http.MethodPut, account, "blob", "/data?restype=container", nil, nil), http.StatusCreated, "CreateContainer")
	assertStatus(t, storagePlaneReq(t, srv, http.MethodPut, account, "blob", "/data/report.csv", []byte("a,b"),
		map[string]string{"x-ms-blob-type": "BlockBlob"}), http.StatusCreated, "PutBlob")
	key := blobObjectKey(account, "data", "report.csv")
	if b, _ := blobObjects.Get(key); b.LastAccessTime == "" {
		t.Fatal("a write under access time tracking set no last access time")
	}

	storageLifecycleRuns.Settle(storageLifecycleNextRun(t, account))
	if b, _ := blobObjects.Get(key); b.AccessTier != "Cool" || !b.AutoTierToHot {
		t.Fatalf("after the run: tier %q, auto-tier %v", b.AccessTier, b.AutoTierToHot)
	}
	rec := storagePlaneReq(t, srv, http.MethodGet, account, "blob", "/data/report.csv", nil, nil)
	assertStatus(t, rec, http.StatusOK, "GetBlob")
	if rec.Header().Get("x-ms-last-access-time") == "" {
		t.Fatal("Get Blob answered no x-ms-last-access-time")
	}
	if b, _ := blobObjects.Get(key); b.AccessTier != "Hot" || b.AutoTierToHot {
		t.Fatalf("after a read: tier %q, auto-tier %v", b.AccessTier, b.AutoTierToHot)
	}
}
