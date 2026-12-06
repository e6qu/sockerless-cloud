package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// A deleted storage account stays recoverable for 14 days unless a new account
// takes its name (storage-account-recover.md.gz), so its data outlives it for
// that long and goes when the period ends or the name is reused. The
// deletedAccounts list shows it meanwhile.
const (
	storageAccountRecoveryDays = 14
	storageExpireAccount       = "account/"
)

type storageDeletedAccount struct {
	ID         string                     `json:"id"`
	Name       string                     `json:"name"`
	Type       string                     `json:"type"`
	Properties storageDeletedAccountProps `json:"properties"`
}

type storageDeletedAccountProps struct {
	StorageAccountResourceID string `json:"storageAccountResourceId"`
	Location                 string `json:"location"`
	RestoreReference         string `json:"restoreReference"`
	CreationTime             string `json:"creationTime"`
	DeletionTime             string `json:"deletionTime"`
}

var storageDeletedAccounts sim.Store[storageDeletedAccount]

func registerStorageDeletedAccounts(srv *sim.Server) {
	storageDeletedAccounts = sim.MakeStore[storageDeletedAccount](srv.DB(), "storage_deleted_accounts")
	srv.HandleFunc("GET /subscriptions/{subscriptionId}/providers/Microsoft.Storage/deletedAccounts", handleStorageDeletedAccountsList)
	srv.HandleFunc("GET /subscriptions/{subscriptionId}/providers/Microsoft.Storage/locations/{location}/deletedAccounts/{deletedAccountName}", handleStorageDeletedAccountGet)
}

func storageDeletedAccountKey(name string) string { return strings.ToLower(name) }

// storageRecordDeletedAccount keeps the account's data and lists the account as
// deleted until its recovery period ends.
func storageRecordDeletedAccount(acct StorageAccount, now time.Time) {
	sub := azureSubscriptionOfID(acct.ID)
	deleted := now.UTC()
	storageDeletedAccounts.Put(storageDeletedAccountKey(acct.Name), storageDeletedAccount{
		ID:   fmt.Sprintf("/subscriptions/%s/providers/Microsoft.Storage/locations/%s/deletedAccounts/%s", sub, acct.Location, acct.Name),
		Name: acct.Name,
		Type: "Microsoft.Storage/deletedAccounts",
		Properties: storageDeletedAccountProps{
			StorageAccountResourceID: acct.ID,
			Location:                 acct.Location,
			RestoreReference:         fmt.Sprintf("%s|%s", acct.Name, deleted.Format(time.RFC3339Nano)),
			CreationTime:             acct.Properties.CreationTime,
			DeletionTime:             deleted.Format(time.RFC3339),
		},
	})
	storageDeletions.Schedule(storageExpireAccount+storageDeletedAccountKey(acct.Name), deleted.AddDate(0, 0, storageAccountRecoveryDays))
}

// storageForgetDeletedAccount ends a deleted account's recovery: its data goes.
func storageForgetDeletedAccount(name string) {
	key := storageDeletedAccountKey(name)
	d, ok := storageDeletedAccounts.Get(key)
	if !ok {
		return
	}
	storageDeletions.Cancel(storageExpireAccount + key)
	storagePurgeAccountData(d)
	storageDeletedAccounts.Delete(key)
}

func storageSettleDeletedAccount(key string, due time.Time) {
	d, ok := storageDeletedAccounts.Get(key)
	if !ok {
		return
	}
	deleted, err := time.Parse(time.RFC3339, d.Properties.DeletionTime)
	if err != nil || deleted.AddDate(0, 0, storageAccountRecoveryDays).After(due) {
		return
	}
	storagePurgeAccountData(d)
	storageDeletedAccounts.Delete(key)
}

// storagePurgeAccountData deletes everything the account's Blob, Files, Queue
// and Table services hold, retained deletions included, and the containers,
// shares and tables Azure Resource Manager listed under it.
func storagePurgeAccountData(d storageDeletedAccount) {
	account, prefix := d.Name, d.Name+"/"
	for _, row := range blobObjects.ListPrefix(prefix) {
		deleteBlobRecord(row.Item)
		storageDeletions.Cancel(storageExpireBlob + row.ID)
	}
	for _, row := range blobBlocks.ListPrefix(prefix) {
		deleteBlobBlock(row.Item.Account, row.Item.Container, row.Item.Blob, row.Item.BlockID)
	}
	for _, row := range blobContainersData.ListPrefix(prefix) {
		blobContainersData.Delete(row.ID)
		storageDeletions.Cancel(storageExpireContainer + row.ID)
	}
	for _, row := range fileShareData.ListPrefix(prefix) {
		share := row.Item.Name
		deleteFileObjectProperties(account, share)
		if err := filesDeleteShareContents(account, share); err != nil {
			log.Printf("azure files: purging share %s/%s: %v", account, share, err)
		}
		if err := removeFileShareHostDir(account, share); err != nil {
			log.Printf("azure files: purging share %s/%s: %v", account, share, err)
		}
		fileShareData.Delete(row.ID)
	}
	for _, row := range fileDeletedShares.ListPrefix(prefix) {
		d := row.Item
		if err := os.RemoveAll(fileDeletedShareHostDir(d.Account, d.Share, d.Version)); err != nil {
			log.Printf("azure files: purging deleted share %s/%s: %v", d.Account, d.Share, err)
		}
		label := filesDeletedShareLabel(d.Share, d.Version)
		deleteFileObjectProperties(account, label)
		if err := filesDeleteShareContents(account, label); err != nil {
			log.Printf("azure files: purging deleted share %s/%s: %v", d.Account, d.Share, err)
		}
		fileDeletedShares.Delete(row.ID)
		storageDeletions.Cancel(storageExpireShare + row.ID)
	}
	for _, row := range queueData.ListPrefix(prefix) {
		queueData.Delete(row.ID)
	}
	for _, row := range tableData.ListPrefix(prefix) {
		deleteTableDataPlaneProjection(row.Item.Account, row.Item.Name)
	}
	armPrefix := d.Properties.StorageAccountResourceID + "/"
	for _, row := range azBlobContainers.ListPrefix(armPrefix) {
		azBlobContainers.Delete(row.ID)
	}
	for _, row := range azFileShares.ListPrefix(armPrefix) {
		azFileShares.Delete(row.ID)
	}
	for _, row := range storageTables.ListPrefix(armPrefix) {
		storageTables.Delete(row.ID)
	}
}

func handleStorageDeletedAccountsList(w http.ResponseWriter, r *http.Request) {
	prefix := "/subscriptions/" + strings.ToLower(sim.PathParam(r, "subscriptionId")) + "/"
	value := storageDeletedAccounts.Filter(func(d storageDeletedAccount) bool {
		return strings.HasPrefix(strings.ToLower(d.ID), prefix)
	})
	if value == nil {
		value = []storageDeletedAccount{}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"value": value})
}

func handleStorageDeletedAccountGet(w http.ResponseWriter, r *http.Request) {
	name := sim.PathParam(r, "deletedAccountName")
	d, ok := storageDeletedAccounts.Get(storageDeletedAccountKey(name))
	if !ok || !strings.EqualFold(d.Properties.Location, sim.PathParam(r, "location")) ||
		!strings.HasPrefix(strings.ToLower(d.ID), "/subscriptions/"+strings.ToLower(sim.PathParam(r, "subscriptionId"))+"/") {
		AzureErrorf(w, "ResourceNotFound", http.StatusNotFound, "The deleted account %q was not found.", name)
		return
	}
	sim.WriteJSON(w, http.StatusOK, d)
}
