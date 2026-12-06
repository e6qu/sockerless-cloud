package main

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
)

// storage-blob-archive-rehydrate-overview.md.gz: a standard-priority
// rehydration "might take up to 15 hours", a high-priority one "might complete
// in less than one hour". The simulator completes each at that bound.
var blobRehydrationTimes = map[string]time.Duration{
	"Standard": 15 * time.Hour,
	"High":     time.Hour,
}

const blobArchivedMessage = "This operation is not permitted on an archived blob."

// blobRehydrations holds each pending rehydration's completion, keyed by the
// blob record's key.
var blobRehydrations *deadline.Queue

func registerBlobRehydration(srv *sim.Server) {
	blobRehydrations = deadline.New(sim.MakeStore[deadline.Entry](srv.DB(), "blob_rehydrations"), blobSettleRehydration)
}

// startBlobRehydration runs once the blob stores a settle reads exist.
func startBlobRehydration() {
	blobRehydrations.Start()
}

// blobArchived reports whether b is offline in the archive tier, rehydrating
// or not, and writes BlobArchived when it is.
func blobArchived(w http.ResponseWriter, b BlobObject) bool {
	if b.AccessTier != "Archive" {
		return false
	}
	writeStorageError(w, "BlobArchived", blobArchivedMessage, http.StatusConflict)
	return true
}

func blobRehydrationPriority(w http.ResponseWriter, r *http.Request) (string, bool) {
	priority := r.Header.Get("x-ms-rehydrate-priority")
	if priority == "" {
		return "Standard", true
	}
	if _, ok := blobRehydrationTimes[priority]; !ok {
		writeStorageError(w, "InvalidHeaderValue",
			"The value for one of the HTTP headers is not in the correct format: x-ms-rehydrate-priority.",
			http.StatusBadRequest)
		return "", false
	}
	return priority, true
}

// blobStartRehydration marks b archived and on its way to tier, and schedules
// the rehydration's end.
func blobStartRehydration(b *BlobObject, tier, priority string) {
	b.AccessTier = "Archive"
	b.AccessTierInferred = false
	b.ArchiveStatus = "rehydrate-pending-to-" + strings.ToLower(tier)
	b.RehydratePriority = priority
	blobRehydrations.Schedule(blobObjectKeyOf(*b), time.Now().Add(blobRehydrationTimes[priority]))
}

// blobRehydrationTarget is the online tier a pending rehydration of b brings
// it to, and false when none is pending.
func blobRehydrationTarget(b BlobObject) (string, bool) {
	target, ok := strings.CutPrefix(b.ArchiveStatus, "rehydrate-pending-to-")
	if !ok {
		return "", false
	}
	for tier := range blobOnlineTiers {
		if strings.EqualFold(tier, target) {
			return tier, true
		}
	}
	return "", false
}

var blobOnlineTiers = map[string]bool{"Hot": true, "Cool": true, "Cold": true}

// blobSetArchivedTier is Set Blob Tier on an archived block blob, answering by
// the Set Blob Tier reference's table: archive again is 200, an online tier
// starts a rehydration (202), the tier a rehydration already heads for raises
// its priority (202), and any other tier during a rehydration is refused.
func blobSetArchivedTier(w http.ResponseWriter, r *http.Request, b BlobObject, tier string) {
	priority, ok := blobRehydrationPriority(w, r)
	if !ok {
		return
	}
	target, pending := blobRehydrationTarget(b)
	switch {
	case pending && tier == target:
		if priority == "High" && b.RehydratePriority != "High" {
			key := blobObjectKeyOf(b)
			due := time.Now().Add(blobRehydrationTimes["High"])
			if current, ok := blobRehydrations.Due(key); ok && current.Before(due) {
				due = current
			}
			b.RehydratePriority = "High"
			putBlobObject(b)
			blobRehydrations.Schedule(key, due)
		}
		w.WriteHeader(http.StatusAccepted)
	case pending:
		writeStorageError(w, "BlobBeingRehydrated",
			"This operation is not permitted because the blob is being rehydrated.", http.StatusConflict)
	case tier == "Archive":
		w.WriteHeader(http.StatusOK)
	case !b.isCurrent():
		// The Set Blob Tier reference: an archived snapshot or version cannot
		// be brought back online; only a copy retrieves its data.
		writeStorageError(w, "BlobArchived", blobArchivedMessage, http.StatusConflict)
	case !blobOnlineTiers[tier]:
		writeStorageError(w, "InvalidBlobTier", "The specified blob tier is invalid.", http.StatusBadRequest)
	default:
		blobStartRehydration(&b, tier, priority)
		putBlobObject(b)
		w.WriteHeader(http.StatusAccepted)
	}
}

// blobSettleRehydration brings a rehydrated blob online in its target tier,
// and completes the copy that rehydrated it, if one did. A blob overwritten,
// deleted or aborted meanwhile no longer awaits it.
func blobSettleRehydration(key string, _ time.Time) {
	b, ok := blobObjects.Get(key)
	if !ok || b.Deleted || b.CopyStatus == "aborted" {
		return
	}
	target, pending := blobRehydrationTarget(b)
	if !pending {
		return
	}
	now := blobNowHTTP()
	blobObjects.Update(key, func(cur *BlobObject) {
		cur.AccessTier = target
		cur.AccessTierChangeTime = now
		cur.ArchiveStatus = ""
		cur.RehydratePriority = ""
		if cur.CopyStatus == "pending" {
			cur.CopyStatus = "success"
			cur.CopyProgress = fmt.Sprintf("%d/%d", cur.Size, cur.Size)
			cur.CopyCompletionTime = now
		}
	})
}

// blobCopyArchivedSource readies a copy of an archived source: the
// destination must name an online tier and another blob, and takes the
// source's bytes now, archived until its rehydration ends.
func blobCopyArchivedSource(w http.ResponseWriter, r *http.Request, source BlobObject, dst *BlobObject, sync bool) bool {
	tier := r.Header.Get("x-ms-access-tier")
	if sync || !blobOnlineTiers[tier] || source.isCurrent() &&
		source.Account == dst.Account && source.Container == dst.Container && source.Name == dst.Name {
		writeStorageError(w, "BlobArchived", blobArchivedMessage, http.StatusConflict)
		return false
	}
	priority, ok := blobRehydrationPriority(w, r)
	if !ok {
		return false
	}
	dst.CopyStatus = "pending"
	dst.CopyProgress = fmt.Sprintf("0/%d", dst.Size)
	dst.CopyCompletionTime = ""
	dst.AccessTierChangeTime = ""
	blobStartRehydration(dst, tier, priority)
	return true
}
