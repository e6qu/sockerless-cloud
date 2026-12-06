package main

import (
	"log"
	"math"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
)

// storageDeletions holds the expiry of every soft-deleted blob, snapshot,
// container and file share. The retention period in force at the deletion
// fixes it, and Azure Storage deletes the object permanently when it passes
// (storage-blob-soft-delete.md.gz, storage-container-soft-delete.md.gz,
// storage-files-soft-delete.md.gz).
var storageDeletions *deadline.Queue

const (
	storageExpireBlob      = "blob/"
	storageExpireContainer = "container/"
	storageExpireShare     = "share/"
)

// startStorageDeletions runs once the blob and file stores exist.
func startStorageDeletions(srv *sim.Server) {
	storageDeletions = deadline.New(sim.MakeStore[deadline.Entry](srv.DB(), "storage_soft_delete_expiries"), storageSettleExpiry)
	err := sim.Migrate(srv.DB(), "storage/soft-delete-expiries", func() error {
		for _, row := range blobContainersData.ListPrefix("") {
			c := row.Item
			if !c.Deleted {
				continue
			}
			// An earlier build left a deleted container's blobs under its
			// name; a live container of that name now owns them.
			if _, live := blobContainersData.Get(blobContainerKey(c.Account, c.Name)); !live {
				blobMoveContainerContents(c.Account, c.Name, blobDeletedContainerLabel(c.Name, c.Version))
			}
			blobScheduleContainerExpiry(row.ID, c)
		}
		for _, row := range blobObjects.ListPrefix("") {
			blobScheduleExpiry(row.Item)
		}
		days := map[string]int{}
		for _, row := range fileDeletedShares.ListPrefix("") {
			d := row.Item
			if d.RetentionDays == 0 {
				if _, seen := days[d.Account]; !seen {
					days[d.Account] = filesSoftDeleteRetentionDays(d.Account)
				}
				d.RetentionDays = days[d.Account]
				if d.RetentionDays == 0 {
					d.RetentionDays = filesDefaultShareRetentionDays
				}
				fileDeletedShares.Put(row.ID, d)
			}
			filesScheduleShareExpiry(row.ID, d)
		}
		return nil
	})
	if err != nil {
		log.Fatalf("storage: %v", err)
	}
	storageDeletions.Start()
}

// storageExpiry is when an object deleted at deletedTime, an HTTP date, under
// a retention period of days is deleted permanently.
func storageExpiry(deletedTime string, days int) (time.Time, bool) {
	at, err := time.Parse(http.TimeFormat, deletedTime)
	if err != nil || days <= 0 {
		return time.Time{}, false
	}
	return at.AddDate(0, 0, days), true
}

// storageRemainingRetentionDays counts the days, a part day as a whole one,
// until an object deleted at deletedTime expires.
func storageRemainingRetentionDays(deletedTime string, days int32, now time.Time) int32 {
	expiry, ok := storageExpiry(deletedTime, int(days))
	if !ok || !now.Before(expiry) {
		return 0
	}
	return int32(math.Ceil(expiry.Sub(now).Hours() / 24))
}

func blobScheduleExpiry(b BlobObject) {
	if !b.Deleted {
		return
	}
	if expiry, ok := storageExpiry(b.DeletedTime, int(b.RetentionDays)); ok {
		storageDeletions.Schedule(storageExpireBlob+blobObjectKeyOf(b), expiry)
	}
}

func blobScheduleContainerExpiry(deletedKey string, c BlobContainerData) {
	if expiry, ok := storageExpiry(c.DeletedTime, int(c.RetentionDays)); ok {
		storageDeletions.Schedule(storageExpireContainer+deletedKey, expiry)
	}
}

func filesScheduleShareExpiry(deletedKey string, d FileDeletedShareData) {
	if expiry, ok := storageExpiry(d.Deleted, d.RetentionDays); ok {
		storageDeletions.Schedule(storageExpireShare+deletedKey, expiry)
	}
}

func storageSettleExpiry(entry string, due time.Time) {
	switch {
	case strings.HasPrefix(entry, storageExpireBlob):
		blobSettleExpiry(strings.TrimPrefix(entry, storageExpireBlob), due)
	case strings.HasPrefix(entry, storageExpireContainer):
		blobSettleContainerExpiry(strings.TrimPrefix(entry, storageExpireContainer), due)
	case strings.HasPrefix(entry, storageExpireShare):
		filesSettleShareExpiry(strings.TrimPrefix(entry, storageExpireShare), due)
	}
}

func blobExpiresAt(b BlobObject, due time.Time) bool {
	expiry, ok := storageExpiry(b.DeletedTime, int(b.RetentionDays))
	return b.Deleted && ok && expiry.Equal(due)
}

// blobSettleExpiry deletes a soft-deleted blob or snapshot whose retention
// period has ended; a base blob takes its blocks with it.
func blobSettleExpiry(key string, due time.Time) {
	b, ok := blobObjects.Get(key)
	if !ok {
		return
	}
	defer blobWriters.Lock(blobObjectKey(b.Account, b.Container, b.Name))()
	if b, ok = blobObjects.Get(key); !ok || !blobExpiresAt(b, due) {
		return
	}
	deleteBlobSnapshot(b.Account, b.Container, b.Name, b.Snapshot)
	if b.Snapshot == "" {
		for _, key := range blockKeysForBlob(b.Account, b.Container, b.Name) {
			if block, ok := blobBlocks.Get(key); ok {
				deleteBlobBlock(block.Account, block.Container, block.Blob, block.BlockID)
			}
		}
	}
}

// blobSettleContainerExpiry deletes a soft-deleted container whose retention
// period has ended, with every blob and block it held.
func blobSettleContainerExpiry(deletedKey string, due time.Time) {
	c, ok := blobContainersData.Get(deletedKey)
	if !ok || !c.Deleted {
		return
	}
	if expiry, ok := storageExpiry(c.DeletedTime, int(c.RetentionDays)); !ok || !expiry.Equal(due) {
		return
	}
	label := blobDeletedContainerLabel(c.Name, c.Version)
	for _, b := range blobsInContainer(c.Account, label) {
		deleteBlobSnapshot(b.Account, b.Container, b.Name, b.Snapshot)
		storageDeletions.Cancel(storageExpireBlob + blobObjectKeyOf(b))
	}
	for _, key := range blockKeysInContainer(c.Account, label) {
		if bl, ok := blobBlocks.Get(key); ok {
			deleteBlobBlock(bl.Account, bl.Container, bl.Blob, bl.BlockID)
		}
	}
	blobContainersData.Delete(deletedKey)
}

// filesSettleShareExpiry deletes a soft-deleted share whose retention period
// has ended, with the contents kept under the account's deleted-share root.
func filesSettleShareExpiry(deletedKey string, due time.Time) {
	d, ok := fileDeletedShares.Get(deletedKey)
	if !ok {
		return
	}
	if expiry, ok := storageExpiry(d.Deleted, d.RetentionDays); !ok || !expiry.Equal(due) {
		return
	}
	if err := os.RemoveAll(fileDeletedShareHostDir(d.Account, d.Share, d.Version)); err != nil {
		log.Printf("azure files: deleting the expired share %s/%s: %v", d.Account, d.Share, err)
		return
	}
	label := filesDeletedShareLabel(d.Share, d.Version)
	deleteFileObjectProperties(d.Account, label)
	if err := filesDeleteShareContents(d.Account, label); err != nil {
		log.Printf("azure files: deleting the expired share %s/%s's snapshots: %v", d.Account, d.Share, err)
		return
	}
	fileDeletedShares.Delete(deletedKey)
}

// blobKeepOverwrittenState keeps what an overwrite replaces while blob soft
// delete is on (storage-blob-soft-delete.md.gz): Put Blob, Put Block List and
// Copy Blob over an active blob, or over a soft-deleted one of the same type,
// file its prior state as a soft-deleted snapshot that Undelete Blob restores
// and the retention period expires; over a soft-deleted blob of another type
// they delete the blob's soft-deleted data permanently.
func blobKeepOverwrittenState(account, container, blob, blobType string) error {
	days, soft := blobSoftDeleteDays(account)
	if !soft || !blobOverwriteKeepsSnapshots(account) {
		return nil
	}
	prior, ok := blobObjects.Get(blobObjectKey(account, container, blob))
	if !ok {
		return nil
	}
	storageDeletions.Cancel(storageExpireBlob + blobObjectKeyOf(prior))
	if prior.Deleted && prior.BlobType != blobType {
		for _, b := range blobRecords(account, container, blob) {
			if b.Deleted {
				storageDeletions.Cancel(storageExpireBlob + blobObjectKeyOf(b))
				deleteBlobSnapshot(b.Account, b.Container, b.Name, b.Snapshot)
			}
		}
		return nil
	}
	snap := prior
	snap.Snapshot = blobSnapshotStamp(time.Now())
	_, copied, digests, err := blobCopyContents(prior)
	if err != nil {
		return err
	}
	snap.Body, snap.Size = copied, digests.Size
	snap.PageRanges = append([]BlobPageRange(nil), prior.PageRanges...)
	snap.Metadata = cloneBlobMetadata(prior.Metadata)
	snap.Tags = cloneBlobMetadata(prior.Tags)
	snap.Lease = BlobLease{}
	if !prior.Deleted {
		snap.Deleted = true
		snap.DeletedTime = blobNowHTTP()
		snap.RetentionDays = days
	}
	putBlobObject(snap)
	blobScheduleExpiry(snap)
	return nil
}

// blobOverwriteKeepsSnapshots: Azure keeps an overwritten blob's prior state as
// a soft-deleted snapshot only in a flat namespace without blob versioning; with
// versioning on, the prior state becomes a version instead.
func blobOverwriteKeepsSnapshots(account string) bool {
	acct, ok := azureStorageAccountByName(account)
	if !ok {
		return true
	}
	if acct.Properties.IsHnsEnabled != nil && *acct.Properties.IsHnsEnabled {
		return false
	}
	if blobARMServiceProps == nil {
		return true
	}
	props, _ := blobARMServiceProps.Get(acct.ID)
	versioning, _ := props["isVersioningEnabled"].(bool)
	return !versioning
}
