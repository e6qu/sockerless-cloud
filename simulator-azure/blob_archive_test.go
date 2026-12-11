package main

import (
	"net/http"
	"testing"
	"time"
)

// An archived blob refuses reads until a rehydration ends: Set Blob Tier's
// rehydration ends at its priority's bound, and a copy to an online tier
// completes with it.
func TestBlobRehydrationEndsAtItsPriorityBound(t *testing.T) {
	srv := buildStorageSoftDeleteSimulator(t)
	const account, container = "rehydrateacct", "cold"
	req := func(method, target string, body []byte, headers map[string]string, want int) http.Header {
		t.Helper()
		rec := storagePlaneReq(t, srv, method, account, "blob", target, body, headers)
		assertStatus(t, rec, want, method+" "+target)
		return rec.Header()
	}
	req(http.MethodPut, "/"+container+"?restype=container", nil, nil, http.StatusCreated)
	req(http.MethodPut, "/"+container+"/old.txt", []byte("old"), map[string]string{"x-ms-blob-type": "BlockBlob"}, http.StatusCreated)
	req(http.MethodPut, "/"+container+"/old.txt?comp=tier", nil, map[string]string{"x-ms-access-tier": "Archive"}, http.StatusOK)
	req(http.MethodGet, "/"+container+"/old.txt", nil, nil, http.StatusConflict)
	req(http.MethodPut, "/"+container+"/old.txt?comp=metadata", nil, map[string]string{"x-ms-meta-k": "v"}, http.StatusConflict)

	started := time.Now()
	req(http.MethodPut, "/"+container+"/old.txt?comp=tier", nil, map[string]string{"x-ms-access-tier": "Hot"}, http.StatusAccepted)
	key := blobObjectKey(account, container, "old.txt")
	due, ok := blobRehydrations.Due(key)
	if !ok || due.Before(started.Add(15*time.Hour)) || due.After(time.Now().Add(15*time.Hour)) {
		t.Fatalf("standard rehydration ends at %v, want 15 hours on", due)
	}
	h := req(http.MethodHead, "/"+container+"/old.txt", nil, nil, http.StatusOK)
	if h.Get("x-ms-archive-status") != "rehydrate-pending-to-hot" || h.Get("x-ms-rehydrate-priority") != "Standard" || h.Get("x-ms-access-tier") != "Archive" {
		t.Fatalf("pending rehydration headers: %v", h)
	}
	req(http.MethodPut, "/"+container+"/old.txt?comp=tier", nil, map[string]string{"x-ms-access-tier": "Cool"}, http.StatusConflict)
	req(http.MethodPut, "/"+container+"/old.txt?comp=tier", nil,
		map[string]string{"x-ms-access-tier": "Hot", "x-ms-rehydrate-priority": "High"}, http.StatusAccepted)
	due, _ = blobRehydrations.Due(key)
	if due.After(time.Now().Add(time.Hour)) {
		t.Fatalf("raising the priority left the end at %v", due)
	}
	blobRehydrations.Settle(due.Add(-time.Second))
	req(http.MethodGet, "/"+container+"/old.txt", nil, nil, http.StatusConflict)
	blobRehydrations.Settle(due)
	h = req(http.MethodGet, "/"+container+"/old.txt", nil, nil, http.StatusOK)
	if h.Get("x-ms-access-tier") != "Hot" || h.Get("x-ms-archive-status") != "" {
		t.Fatalf("after rehydration: %v", h)
	}

	req(http.MethodPut, "/"+container+"/old.txt?comp=tier", nil, map[string]string{"x-ms-access-tier": "Archive"}, http.StatusOK)
	source := "http://" + account + ".blob.core.windows.net/" + container + "/old.txt"
	req(http.MethodPut, "/"+container+"/copy.txt", nil, map[string]string{"x-ms-copy-source": source}, http.StatusConflict)
	h = req(http.MethodPut, "/"+container+"/copy.txt", nil,
		map[string]string{"x-ms-copy-source": source, "x-ms-access-tier": "Cool"}, http.StatusAccepted)
	if h.Get("x-ms-copy-status") != "pending" {
		t.Fatalf("a rehydrating copy answered x-ms-copy-status %q", h.Get("x-ms-copy-status"))
	}
	req(http.MethodGet, "/"+container+"/copy.txt", nil, nil, http.StatusConflict)
	copyDue, _ := blobRehydrations.Due(blobObjectKey(account, container, "copy.txt"))
	blobRehydrations.Settle(copyDue)
	h = req(http.MethodGet, "/"+container+"/copy.txt", nil, nil, http.StatusOK)
	if h.Get("x-ms-access-tier") != "Cool" || h.Get("x-ms-copy-status") != "success" {
		t.Fatalf("after the copy's rehydration: %v", h)
	}
	if b, _ := blobObjects.Get(key); b.AccessTier != "Archive" {
		t.Fatalf("the copy changed its source's tier to %q", b.AccessTier)
	}
}
