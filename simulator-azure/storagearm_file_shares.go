package main

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

func registerFileSharesARM(srv *sim.Server, armBase string, storageAccounts sim.Store[StorageAccount], fileShares sim.Store[FileShare]) {
	// PUT - Create or update file share
	srv.HandleFunc("PUT "+armBase+"/storageAccounts/{accountName}/fileServices/default/shares/{shareName}", func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		rg := sim.PathParam(r, "resourceGroupName")
		account := sim.PathParam(r, "accountName")
		shareName := sim.PathParam(r, "shareName")

		var req FileShare
		if err := sim.ReadJSON(r, &req); err != nil {
			AzureError(w, "InvalidRequestContent", "Failed to parse request body: "+err.Error(), http.StatusBadRequest)
			return
		}

		// Verify storage account exists
		acctID := armResourceID(sub, rg, "Microsoft.Storage", "storageAccounts", account)
		if _, ok := storageAccounts.Get(acctID); !ok {
			AzureErrorf(w, "ResourceNotFound", http.StatusNotFound,
				"The Resource 'Microsoft.Storage/storageAccounts/%s' under resource group '%s' was not found.", account, rg)
			return
		}

		shareID := fmt.Sprintf("%s/fileServices/default/shares/%s", acctID, shareName)

		if armExpands(r, "snapshots") {
			existing, ok := fileShares.Get(shareID)
			if !ok {
				AzureErrorf(w, "ShareNotFound", http.StatusNotFound, "The specified share %q does not exist.", shareName)
				return
			}
			snap, err := filesCreateShareSnapshot(account, shareName, req.Properties.Metadata)
			if err != nil {
				writeARMFilesRefusal(w, err)
				return
			}
			existing.Etag = snap.ETag
			existing.Properties.Metadata = snap.Metadata
			existing.Properties.LastModifiedTime = storageARMTime(snap.Created)
			existing.Properties.SnapshotTime = snap.Snapshot
			sim.WriteJSON(w, http.StatusCreated, armFileShareLeaseNow(account, existing, filesSnapshotLeasePath(snap.Snapshot)))
			return
		}

		quota := req.Properties.ShareQuota
		if quota == 0 {
			quota = 5120
		}

		accessTier := req.Properties.AccessTier
		if accessTier == "" {
			accessTier = "TransactionOptimized"
		}

		protocols := req.Properties.EnabledProtocols
		if protocols == "" {
			protocols = "SMB"
		}

		signedIdentifiers := req.Properties.SignedIdentifiers
		if existing, ok := fileShares.Get(shareID); ok && signedIdentifiers == nil {
			signedIdentifiers = existing.Properties.SignedIdentifiers
		}

		share := FileShare{
			ID:   shareID,
			Name: shareName,
			Type: "Microsoft.Storage/storageAccounts/fileServices/shares",
			Etag: fmt.Sprintf("\"0x%s\"", randomSuffix(16)),
			Properties: FileShareProperties{
				ShareQuota:        quota,
				AccessTier:        accessTier,
				EnabledProtocols:  protocols,
				LastModifiedTime:  time.Now().UTC().Format(time.RFC3339),
				LeaseStatus:       "Unlocked",
				LeaseState:        "Available",
				Metadata:          req.Properties.Metadata,
				SignedIdentifiers: signedIdentifiers,
			},
		}

		fileShares.Put(shareID, share)
		// A share is one resource with two faces: the ARM entity created here
		// and the Files data-plane share a client reads and writes. Project the
		// ARM create onto the data plane so a file written to it lands in the
		// share's backing directory — the directory a Container Apps workload
		// mounting this share reads.
		if err := upsertFileShareDataPlaneProjection(account, shareName, quota, req.Properties.Metadata); err != nil {
			AzureErrorf(w, "InternalError", http.StatusInternalServerError,
				"Failed to materialize file share %q: %v", shareName, err)
			return
		}
		data, _ := fileShareData.Get(fileShareKey(account, shareName))
		data.ACLs = signedIdentifiers
		fileShareData.Put(fileShareKey(account, shareName), data)

		// go-azure-sdk expects 200 for sync creates
		sim.WriteJSON(w, http.StatusOK, armFileShareLeaseNow(account, share, ""))
	})

	// GET - Get file share
	srv.HandleFunc("GET "+armBase+"/storageAccounts/{accountName}/fileServices/default/shares/{shareName}", func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		rg := sim.PathParam(r, "resourceGroupName")
		account := sim.PathParam(r, "accountName")
		shareName := sim.PathParam(r, "shareName")

		shareID := armResourceID(sub, rg, "Microsoft.Storage", "storageAccounts", account, "fileServices", "default", "shares", shareName)

		share, ok := fileShares.Get(shareID)
		if !ok {
			AzureErrorf(w, "ResourceNotFound", http.StatusNotFound,
				"The file share '%s' was not found.", shareName)
			return
		}
		if snapshot := r.Header.Get("x-ms-snapshot"); snapshot != "" {
			snap, ok := fileShareSnapshots.Get(fileShareSnapshotKey(account, shareName, snapshot))
			if !ok {
				AzureErrorf(w, "ShareNotFound", http.StatusNotFound, "The specified share snapshot %q does not exist.", snapshot)
				return
			}
			share.Etag = snap.ETag
			share.Properties.ShareQuota = snap.Quota
			share.Properties.Metadata = snap.Metadata
			share.Properties.LastModifiedTime = storageARMTime(snap.Created)
			share.Properties.SnapshotTime = snap.Snapshot
			sim.WriteJSON(w, http.StatusOK, armFileShareLeaseNow(account, share, filesSnapshotLeasePath(snapshot)))
			return
		}

		sim.WriteJSON(w, http.StatusOK, armFileShareLeaseNow(account, share, ""))
	})

	// DELETE - Delete file share
	srv.HandleFunc("DELETE "+armBase+"/storageAccounts/{accountName}/fileServices/default/shares/{shareName}", func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		rg := sim.PathParam(r, "resourceGroupName")
		account := sim.PathParam(r, "accountName")
		shareName := sim.PathParam(r, "shareName")

		shareID := armResourceID(sub, rg, "Microsoft.Storage", "storageAccounts", account, "fileServices", "default", "shares", shareName)

		if snapshot := r.Header.Get("x-ms-snapshot"); snapshot != "" {
			if err := filesDeleteShareSnapshot(account, shareName, snapshot, ""); err != nil {
				writeARMFilesRefusal(w, err)
				return
			}
			w.WriteHeader(http.StatusOK)
			return
		}
		var deleteSnapshots string
		switch include := r.URL.Query().Get("$include"); include {
		case "", "snapshots":
			deleteSnapshots = "include"
		case "leased-snapshots":
			deleteSnapshots = "include-leased"
		case "none":
		default:
			AzureErrorf(w, "InvalidQueryParameterValue", http.StatusBadRequest,
				"The value %q of query parameter '$include' is not one of snapshots, leased-snapshots or none.", include)
			return
		}
		if _, live := fileShareData.Get(fileShareKey(account, shareName)); live {
			if err := filesShareDeletable(account, shareName, "", deleteSnapshots); err != nil {
				writeARMFilesRefusal(w, err)
				return
			}
		}
		if fileShares.Delete(shareID) {
			if err := deleteFileShareDataPlaneProjection(account, shareName); err != nil {
				AzureErrorf(w, "InternalError", http.StatusInternalServerError,
					"Failed to delete file share %q contents: %v", shareName, err)
				return
			}
			w.WriteHeader(http.StatusOK)
		} else {
			w.WriteHeader(http.StatusNoContent)
		}
	})

	// GET - List file shares
	srv.HandleFunc("GET "+armBase+"/storageAccounts/{accountName}/fileServices/default/shares", func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		rg := sim.PathParam(r, "resourceGroupName")
		account := sim.PathParam(r, "accountName")

		base := armResourceID(sub, rg, "Microsoft.Storage", "storageAccounts", account, "fileServices", "default", "shares")
		namePrefix := r.URL.Query().Get("$filter")
		all := fileShares.Filter(func(s FileShare) bool {
			return strings.HasPrefix(s.ID, base+"/") && strings.HasPrefix(s.Name, namePrefix)
		})
		for i := range all {
			all[i] = armFileShareLeaseNow(account, all[i], "")
		}
		if armExpands(r, "deleted") {
			all = append(all, armDeletedFileShares(account, base, namePrefix, time.Now())...)
		}
		if armExpands(r, "snapshots") {
			all = append(all, armFileShareSnapshots(account, base, namePrefix)...)
		}
		page, next, ok := azurePage(w, r, azureKeyAll(all, func(s FileShare) string {
			return s.Name + "\x00" + s.Properties.SnapshotTime + "\x00" + s.Properties.Version
		}), "$maxpagesize", storageARMListPageSize, "BadRequest")
		if !ok {
			return
		}
		out := map[string]any{"value": page}
		if next != "" {
			out["nextLink"] = armNextLink(r, next)
		}
		sim.WriteJSON(w, http.StatusOK, out)
	})
}

// armExpands reports whether the request's comma-delimited $expand names word.
func armExpands(r *http.Request, word string) bool {
	for _, w := range strings.Split(r.URL.Query().Get("$expand"), ",") {
		if strings.EqualFold(strings.TrimSpace(w), word) {
			return true
		}
	}
	return false
}

// armDeletedFileShares lists the soft-deleted shares of account the Files data
// plane retains, as the resource provider reports them under `$expand=deleted`:
// the share's own resource ID and name, with the version Restore Share takes.
func armDeletedFileShares(account, base, namePrefix string, now time.Time) []FileShare {
	var out []FileShare
	for _, row := range fileDeletedShares.ListPrefix(account + "/") {
		d := row.Item
		if d.Account != account || !strings.HasPrefix(d.Share, namePrefix) {
			continue
		}
		deleted := true
		remaining := storageRemainingRetentionDays(d.Deleted, int32(d.RetentionDays), now)
		out = append(out, FileShare{
			ID:   base + "/" + d.Share,
			Name: d.Share,
			Type: "Microsoft.Storage/storageAccounts/fileServices/shares",
			Properties: FileShareProperties{
				ShareQuota:             d.Quota,
				Metadata:               d.Metadata,
				Version:                d.Version,
				Deleted:                &deleted,
				DeletedTime:            storageARMTime(d.Deleted),
				RemainingRetentionDays: &remaining,
			},
		})
	}
	return out
}

// armFileShareSnapshots lists the share snapshots of account, as the resource
// provider reports them under `$expand=snapshots`: each under its share's
// resource ID and name, told apart by its snapshotTime.
func armFileShareSnapshots(account, base, namePrefix string) []FileShare {
	var out []FileShare
	for _, row := range fileShareSnapshots.ListPrefix(account + "/") {
		snap := row.Item
		if snap.Account != account || !strings.HasPrefix(snap.Share, namePrefix) {
			continue
		}
		if _, live := fileShareData.Get(fileShareKey(account, snap.Share)); !live {
			continue
		}
		out = append(out, FileShare{
			ID:   base + "/" + snap.Share,
			Name: snap.Share,
			Type: "Microsoft.Storage/storageAccounts/fileServices/shares",
			Etag: snap.ETag,
			Properties: FileShareProperties{
				ShareQuota:       snap.Quota,
				Metadata:         snap.Metadata,
				LastModifiedTime: storageARMTime(snap.Created),
				SnapshotTime:     snap.Snapshot,
			},
		})
		out[len(out)-1] = armFileShareLeaseNow(account, out[len(out)-1], filesSnapshotLeasePath(snap.Snapshot))
	}
	return out
}

type FileShare struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	Type       string              `json:"type"`
	Etag       string              `json:"etag,omitempty"`
	Properties FileShareProperties `json:"properties"`
}

type FileShareProperties struct {
	ShareQuota        int                     `json:"shareQuota,omitempty"`
	AccessTier        string                  `json:"accessTier,omitempty"`
	EnabledProtocols  string                  `json:"enabledProtocols,omitempty"`
	LastModifiedTime  string                  `json:"lastModifiedTime,omitempty"`
	LeaseStatus       string                  `json:"leaseStatus,omitempty"`
	LeaseState        string                  `json:"leaseState,omitempty"`
	LeaseDuration     string                  `json:"leaseDuration,omitempty"`
	Metadata          map[string]string       `json:"metadata,omitempty"`
	SignedIdentifiers []TableSignedIdentifier `json:"signedIdentifiers,omitempty"`

	Version                string `json:"version,omitempty"`
	Deleted                *bool  `json:"deleted,omitempty"`
	DeletedTime            string `json:"deletedTime,omitempty"`
	RemainingRetentionDays *int32 `json:"remainingRetentionDays,omitempty"`
	SnapshotTime           string `json:"snapshotTime,omitempty"`
}

// upsertFileShareDataPlaneProjection makes an ARM-created share readable and
// writable on the Files data plane: the share row the data plane resolves, and
// the backing directory its files live in.
func upsertFileShareDataPlaneProjection(account, share string, quota int, metadata map[string]string) error {
	if !isStoragePathSegment(account) || !isStoragePathSegment(share) {
		return fmt.Errorf("invalid storage account or share name")
	}
	key := fileShareKey(account, share)
	if existing, ok := fileShareData.Get(key); ok {
		existing.Quota = quota
		existing.Metadata = metadata
		fileShareData.Put(key, existing)
		return nil
	}
	if err := resetFileShareHostDir(account, share); err != nil {
		return err
	}
	fileShareData.Put(key, FileShareData{
		Account:  account,
		Name:     share,
		Quota:    quota,
		Metadata: metadata,
		Created:  time.Now().UTC().Format(http.TimeFormat),
		ETag:     `"` + sim.NewUUID() + `"`,
	})
	return nil
}

// deleteFileShareDataPlaneProjection deletes the data-plane share of a share
// an ARM delete removed, under the account's share delete-retention policy as
// Delete Share would.
func deleteFileShareDataPlaneProjection(account, share string) error {
	if !isStoragePathSegment(account) || !isStoragePathSegment(share) {
		return fmt.Errorf("invalid storage account or share name")
	}
	data, ok := fileShareData.Get(fileShareKey(account, share))
	if !ok {
		return removeFileShareHostDir(account, share)
	}
	return filesDeleteShare(account, share, data)
}

// fileShareResourceIDForAccount builds the ARM resource ID of a share on an
// ARM-known storage account. A share created on the data plane of an account
// that ARM has never seen has no ARM identity to project onto.
func fileShareResourceIDForAccount(account, share string) (string, bool) {
	acct, ok := azureStorageAccountByName(account)
	if !ok {
		return "", false
	}
	return acct.ID + "/fileServices/default/shares/" + share, true
}

// upsertFileShareARMProjection mirrors a data-plane share onto ARM, so a share
// created with `az storage share create` is the same resource
// `armstorage.NewFileSharesClient` reads back.
func upsertFileShareARMProjection(account, share string, quota int, metadata map[string]string) {
	if azFileShares == nil {
		return
	}
	resourceID, ok := fileShareResourceIDForAccount(account, share)
	if !ok {
		return
	}
	azFileShares.Put(resourceID, FileShare{
		ID:   resourceID,
		Name: share,
		Type: "Microsoft.Storage/storageAccounts/fileServices/shares",
		Etag: fmt.Sprintf("\"0x%s\"", randomSuffix(16)),
		Properties: FileShareProperties{
			ShareQuota:       quota,
			AccessTier:       "TransactionOptimized",
			EnabledProtocols: "SMB",
			LastModifiedTime: time.Now().UTC().Format(time.RFC3339),
			LeaseStatus:      "Unlocked",
			LeaseState:       "Available",
			Metadata:         metadata,
		},
	})
}

// deleteFileShareARMProjection removes the ARM share a data-plane delete
// destroyed.
func deleteFileShareARMProjection(account, share string) {
	if azFileShares == nil {
		return
	}
	if resourceID, ok := fileShareResourceIDForAccount(account, share); ok {
		azFileShares.Delete(resourceID)
	}
}

// updateFileShareARMAccessPolicies keeps the ARM and Azure Files data-plane
// representations of one share consistent. Azure exposes the same stored
// access policies through both File Shares APIs.
func updateFileShareARMAccessPolicies(account, share string, policies []TableSignedIdentifier) {
	if azFileShares == nil {
		return
	}
	resourceID, ok := fileShareResourceIDForAccount(account, share)
	if !ok {
		return
	}
	resource, ok := azFileShares.Get(resourceID)
	if !ok {
		return
	}
	resource.Properties.SignedIdentifiers = policies
	azFileShares.Put(resourceID, resource)
}

// armFileShareLeaseNow reports a share's or snapshot's lease as the Files data
// plane holds it now, in the resource provider's LeaseStatus, LeaseState and
// LeaseDuration spellings.
func armFileShareLeaseNow(account string, s FileShare, leasePath string) FileShare {
	lease, state := filesLease(account, s.Name, leasePath)
	s.Properties.LeaseState = armLeaseWord(state)
	s.Properties.LeaseStatus = "Unlocked"
	s.Properties.LeaseDuration = ""
	if filesLeaseLocks(state) {
		s.Properties.LeaseStatus = "Locked"
		s.Properties.LeaseDuration = armLeaseWord(filesLeaseDurationWord(lease))
	}
	return s
}
