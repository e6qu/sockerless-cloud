package main

import (
	"net/http"
	"net/url"
	"time"
)

// Blob versioning follows storage-blob-versioning.md.gz. With
// isVersioningEnabled on an account's blob service, Put Blob, Put Block List,
// Copy Blob, Set Blob Metadata and Snapshot Blob each turn the current version
// into a previous version and mint a new current one, and Delete Blob turns
// the current version into a previous version and leaves none current. The
// base row is the current version and carries its ID; each previous version is
// a row of its own at `?versionid=<id>`, which is how Azure addresses one.

func blobVersionKey(account, container, name, versionID string) string {
	return blobObjectKey(account, container, name) + "?versionid=" + versionID
}

// isCurrent reports whether b is the base blob rather than a snapshot or a
// previous version.
func (b BlobObject) isCurrent() bool {
	return b.Snapshot == "" && !b.PreviousVersion
}

// blobVersioningEnabled reads the account's blob service setting. A
// hierarchical namespace account never versions its blobs.
func blobVersioningEnabled(account string) bool {
	acct, ok := azureStorageAccountByName(account)
	if !ok || blobARMServiceProps == nil {
		return false
	}
	if acct.Properties.IsHnsEnabled != nil && *acct.Properties.IsHnsEnabled {
		return false
	}
	props, _ := blobARMServiceProps.Get(acct.ID)
	versioning, _ := props["isVersioningEnabled"].(bool)
	return versioning
}

// blobAddressedKey is the store key of the record a request addresses: a
// snapshot by `snapshot`, a version by `versionid`, the base blob otherwise. A
// version ID naming the current version addresses the base blob.
func blobAddressedKey(q url.Values, account, container, name string) string {
	if versionID := q.Get("versionid"); versionID != "" {
		base := blobObjectKey(account, container, name)
		if b, ok := blobObjects.Get(base); ok && b.VersionID == versionID {
			return base
		}
		return blobVersionKey(account, container, name, versionID)
	}
	return blobSnapshotKey(account, container, name, q.Get("snapshot"))
}

// blobMintVersionID is a version ID later than every version the blob has
// had, so a version's ID orders it among its blob's versions.
func blobMintVersionID(account, container, name string) string {
	latest := ""
	for _, b := range blobRecords(account, container, name) {
		if b.VersionID > latest {
			latest = b.VersionID
		}
	}
	at := time.Now().UTC()
	if prev, err := time.Parse(blobSnapshotLayout, latest); err == nil && !at.After(prev) {
		at = prev.Add(100 * time.Nanosecond)
	}
	return blobSnapshotStamp(at)
}

// blobAsPreviousVersion files b as a previous version. A blob written before
// versioning was enabled has no version ID; the state it leaves behind takes
// its last modification time as one.
func blobAsPreviousVersion(b *BlobObject) {
	if b.VersionID == "" {
		at, err := http.ParseTime(b.LastModified)
		if err != nil {
			at = time.Now()
		}
		b.VersionID = blobSnapshotStamp(at)
	}
	b.PreviousVersion = true
	b.Lease = BlobLease{}
	b.ArchiveStatus, b.RehydratePriority = "", ""
}

// blobVersionWrite readies a write that replaces the blob's current version.
// With versioning on it files a copy of the current version as a previous
// version and returns the ID of the version the write creates; with it off it
// returns "" and the write overwrites the blob without keeping its state.
func blobVersionWrite(account, container, name string) (string, error) {
	if !blobVersioningEnabled(account) {
		return "", nil
	}
	if current, ok := blobObjects.Get(blobObjectKey(account, container, name)); ok && !current.Deleted {
		prior := current
		_, copied, digests, err := blobCopyContents(current)
		if err != nil {
			return "", err
		}
		prior.Body, prior.Size = copied, digests.Size
		prior.PageRanges = append([]BlobPageRange(nil), current.PageRanges...)
		prior.Metadata = cloneBlobMetadata(current.Metadata)
		prior.Tags = cloneBlobMetadata(current.Tags)
		blobAsPreviousVersion(&prior)
		putBlobObject(prior)
	}
	return blobMintVersionID(account, container, name), nil
}

// blobRetireCurrentVersion is Delete Blob on a versioned blob: the current
// version becomes a previous version, contents and all, and no version is
// current.
func blobRetireCurrentVersion(b BlobObject) {
	if _, ok := removeBlobRecord(b.Account, b.Container, b.Name, ""); !ok {
		return
	}
	blobAsPreviousVersion(&b)
	putBlobObject(b)
}

// writeBlobVersionHeader answers a write with the ID of the version it
// created.
func writeBlobVersionHeader(w http.ResponseWriter, versionID string) {
	if versionID != "" {
		w.Header().Set("x-ms-version-id", versionID)
	}
}
