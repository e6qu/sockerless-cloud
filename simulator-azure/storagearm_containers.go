package main

import (
	"net/http"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

func registerBlobContainersARM(srv *sim.Server, armBase string, storageAccounts sim.Store[StorageAccount]) {
	// Sockerless runner artifact / cache flows store blobs in
	// `Microsoft.Storage/storageAccounts/{a}/blobServices/default/containers/{c}`.
	// The ARM control plane creates the container entity; the data plane
	// (subdomain-routed below) handles blob upload/download. Without this
	// surface, terraform's `azurerm_storage_container` and the SDK's
	// `armstorage.NewBlobContainersClient` 404.
	blobContainers := sim.MakeStore[BlobContainer](srv.DB(), "blob_containers")
	azBlobContainers = blobContainers
	containerBasePath := armBase + "/storageAccounts/{accountName}/blobServices/default/containers"

	srv.HandleFunc("PUT "+containerBasePath+"/{containerName}", func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		rg := sim.PathParam(r, "resourceGroupName")
		acct := sim.PathParam(r, "accountName")
		name := sim.PathParam(r, "containerName")

		var req BlobContainer
		if err := sim.ReadJSON(r, &req); err != nil {
			AzureErrorf(w, "BadRequest", http.StatusBadRequest, "invalid request body: %v", err)
			return
		}

		resourceID := armResourceID(sub, rg, "Microsoft.Storage", "storageAccounts", acct, "blobServices", "default", "containers", name)

		container := BlobContainer{
			ID:   resourceID,
			Name: name,
			Type: "Microsoft.Storage/storageAccounts/blobServices/containers",
			Properties: BlobContainerProps{
				PublicAccess:     req.Properties.PublicAccess,
				LeaseStatus:      "Unlocked",
				LeaseState:       "Available",
				HasImmutability:  false,
				HasLegalHold:     false,
				Metadata:         req.Properties.Metadata,
				LastModifiedTime: time.Now().UTC().Format(time.RFC3339),
			},
		}
		if container.Properties.PublicAccess == "" {
			container.Properties.PublicAccess = "None"
		}
		if existing, ok := blobContainers.Get(resourceID); ok {
			container.Properties.HasImmutability = existing.Properties.HasImmutability
			container.Properties.HasLegalHold = existing.Properties.HasLegalHold
			container.Properties.ImmutableStorageWithVersioning = existing.Properties.ImmutableStorageWithVersioning
		} else if inherited := blobContainerVersionLevelSupport(acct); inherited != nil {
			container.Properties.ImmutableStorageWithVersioning = inherited
		} else if vlw := req.Properties.ImmutableStorageWithVersioning; vlw != nil && vlw.Enabled {
			container.Properties.ImmutableStorageWithVersioning = &ImmutableStorageWithVersioning{
				Enabled:   true,
				TimeStamp: time.Now().UTC().Format(time.RFC3339),
			}
		}
		blobContainers.Put(resourceID, container)
		// A blob container is ONE object with two management surfaces: the
		// container the Azure Resource Manager plane creates here is the same
		// container the Blob data plane serves, so it comes into being on both.
		// Without this a container created through Microsoft.Storage — which is
		// how terraform-provider-azurerm creates every container — is invisible
		// to every client that addresses it at the account's blob endpoint.
		mirrorARMContainerToBlobPlane(acct, name, container.Properties.PublicAccess, container.Properties.Metadata)
		sim.WriteJSON(w, http.StatusOK, container)
	})

	srv.HandleFunc("GET "+containerBasePath+"/{containerName}", func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		rg := sim.PathParam(r, "resourceGroupName")
		acct := sim.PathParam(r, "accountName")
		name := sim.PathParam(r, "containerName")
		resourceID := armResourceID(sub, rg, "Microsoft.Storage", "storageAccounts", acct, "blobServices", "default", "containers", name)
		container, ok := blobContainers.Get(resourceID)
		if !ok {
			AzureErrorf(w, "ResourceNotFound", http.StatusNotFound,
				"Blob container %q not found in storage account %q", name, acct)
			return
		}
		sim.WriteJSON(w, http.StatusOK, armContainerLeaseNow(acct, container, time.Now()))
	})

	srv.HandleFunc("DELETE "+containerBasePath+"/{containerName}", func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		rg := sim.PathParam(r, "resourceGroupName")
		acct := sim.PathParam(r, "accountName")
		name := sim.PathParam(r, "containerName")
		resourceID := armResourceID(sub, rg, "Microsoft.Storage", "storageAccounts", acct, "blobServices", "default", "containers", name)
		blobContainers.Delete(resourceID)
		// The same one object goes on both surfaces.
		removeARMContainerFromBlobPlane(acct, name)
		w.WriteHeader(http.StatusOK)
	})

	srv.HandleFunc("GET "+containerBasePath, func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		rg := sim.PathParam(r, "resourceGroupName")
		acct := sim.PathParam(r, "accountName")
		base := armResourceID(sub, rg, "Microsoft.Storage", "storageAccounts", acct, "blobServices", "default", "containers")
		namePrefix := r.URL.Query().Get("$filter")
		all := blobContainers.Filter(func(c BlobContainer) bool {
			return strings.HasPrefix(c.ID, base+"/") && strings.HasPrefix(c.Name, namePrefix)
		})
		now := time.Now()
		for i := range all {
			all[i] = armContainerLeaseNow(acct, all[i], now)
		}
		if strings.EqualFold(r.URL.Query().Get("$include"), "deleted") {
			all = append(all, armDeletedBlobContainers(acct, base, namePrefix, now)...)
		}
		page, next, ok := azurePage(w, r, azureKeyAll(all, func(c BlobContainer) string {
			return azureNameIDKey(c.Name, c.Properties.Version)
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

// storageARMListPageSize is the Blob and Files data planes' own page cap, which
// the resource provider's container and share lists enumerate through.
const storageARMListPageSize = 5000

// armDeletedBlobContainers lists the soft-deleted containers of account the
// Blob data plane retains, as the resource provider reports them under
// `$include=deleted`: the container's own resource ID and name, with the
// version Restore Container takes.
func armDeletedBlobContainers(account, base, namePrefix string, now time.Time) []BlobContainer {
	var out []BlobContainer
	for _, row := range blobContainersData.ListPrefix(account + "/") {
		c := row.Item
		if !c.Deleted || c.Account != account || !strings.HasPrefix(c.Name, namePrefix) {
			continue
		}
		deleted := true
		remaining := storageRemainingRetentionDays(c.DeletedTime, c.RetentionDays, now)
		state := blobLeaseState(c.Lease, now)
		out = append(out, BlobContainer{
			ID:   base + "/" + c.Name,
			Name: c.Name,
			Type: "Microsoft.Storage/storageAccounts/blobServices/containers",
			Etag: c.ETag,
			Properties: BlobContainerProps{
				PublicAccess:           armContainerPublicAccess(c.PublicAccess),
				LeaseStatus:            armLeaseWord(blobLeaseStatus(state)),
				LeaseState:             armLeaseWord(state),
				Metadata:               c.Metadata,
				LastModifiedTime:       storageARMTime(c.Created),
				Version:                c.Version,
				Deleted:                &deleted,
				DeletedTime:            storageARMTime(c.DeletedTime),
				RemainingRetentionDays: &remaining,
			},
		})
	}
	return out
}

// storageARMTime renders a data-plane RFC 1123 timestamp in the RFC 3339 form
// the resource provider's date-time properties carry.
func storageARMTime(httpTime string) string {
	t, err := http.ParseTime(httpTime)
	if err != nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// BlobContainer is a `Microsoft.Storage/storageAccounts/blobServices/
// containers/{name}` resource — the ARM control-plane entity that
// terraform's `azurerm_storage_container` and the SDK's
// `armstorage.NewBlobContainersClient` create. Sockerless runner
// artifact / cache flows store blobs in containers; without ARM
// container CRUD, every cache step 404s.
type BlobContainer struct {
	ID         string             `json:"id"`
	Name       string             `json:"name"`
	Type       string             `json:"type"`
	Etag       string             `json:"etag,omitempty"`
	Properties BlobContainerProps `json:"properties"`
}

// BlobContainerProps mirrors the ARM `BlobContainerProperties` shape
// the SDK round-trips on Get/List.
type BlobContainerProps struct {
	PublicAccess     string            `json:"publicAccess,omitempty"`
	LeaseStatus      string            `json:"leaseStatus,omitempty"`
	LeaseState       string            `json:"leaseState,omitempty"`
	HasImmutability  bool              `json:"hasImmutabilityPolicy,omitempty"`
	HasLegalHold     bool              `json:"hasLegalHold,omitempty"`
	Metadata         map[string]string `json:"metadata,omitempty"`
	LastModifiedTime string            `json:"lastModifiedTime,omitempty"`

	Version                string `json:"version,omitempty"`
	Deleted                *bool  `json:"deleted,omitempty"`
	DeletedTime            string `json:"deletedTime,omitempty"`
	RemainingRetentionDays *int32 `json:"remainingRetentionDays,omitempty"`

	ImmutableStorageWithVersioning *ImmutableStorageWithVersioning `json:"immutableStorageWithVersioning,omitempty"`
}

// armContainerPublicAccess spells a data-plane access level as the resource
// provider's PublicAccess enum, whose "None" the data plane spells as no
// header at all.
func armContainerPublicAccess(access string) string {
	switch strings.ToLower(access) {
	case "container":
		return "Container"
	case "blob":
		return "Blob"
	default:
		return "None"
	}
}

// armLeaseWord capitalises a data-plane lease word ("available", "unlocked")
// as the resource provider's LeaseState and LeaseStatus enums spell it.
func armLeaseWord(word string) string {
	if word == "" {
		return ""
	}
	return strings.ToUpper(word[:1]) + word[1:]
}

// upsertBlobContainerARMProjection mirrors a data-plane container onto ARM, so
// a container `az storage container create` made is the resource
// `az storage container-rm show` and `armstorage.NewBlobContainersClient` read.
// The immutability and legal-hold flags stay ARM's own.
func upsertBlobContainerARMProjection(c BlobContainerData) {
	if azBlobContainers == nil {
		return
	}
	acct, ok := azureStorageAccountByName(c.Account)
	if !ok {
		return
	}
	id := armChildID(acct.ID, "blobServices", "default", "containers", c.Name)
	projected := BlobContainer{
		ID:   id,
		Name: c.Name,
		Type: "Microsoft.Storage/storageAccounts/blobServices/containers",
		Etag: c.ETag,
		Properties: BlobContainerProps{
			PublicAccess:     armContainerPublicAccess(c.PublicAccess),
			Metadata:         c.Metadata,
			LastModifiedTime: storageARMTime(c.Created),
		},
	}
	if existing, ok := azBlobContainers.Get(id); ok {
		projected.Properties.HasImmutability = existing.Properties.HasImmutability
		projected.Properties.HasLegalHold = existing.Properties.HasLegalHold
		projected.Properties.ImmutableStorageWithVersioning = existing.Properties.ImmutableStorageWithVersioning
	} else {
		projected.Properties.ImmutableStorageWithVersioning = blobContainerVersionLevelSupport(c.Account)
	}
	azBlobContainers.Put(id, projected)
}

// armContainerLeaseNow reports a container's lease as the Blob data plane holds
// it at now: a lease expires or finishes breaking on its own clock, with no
// write to project.
func armContainerLeaseNow(account string, c BlobContainer, now time.Time) BlobContainer {
	data, ok := blobContainersData.Get(blobContainerKey(account, c.Name))
	if !ok {
		return c
	}
	state := blobLeaseState(data.Lease, now)
	c.Properties.LeaseStatus = armLeaseWord(blobLeaseStatus(state))
	c.Properties.LeaseState = armLeaseWord(state)
	return c
}

// deleteBlobContainerARMProjection removes the ARM container a data-plane
// delete or rename took away.
func deleteBlobContainerARMProjection(account, container string) {
	if azBlobContainers == nil {
		return
	}
	if acct, ok := azureStorageAccountByName(account); ok {
		azBlobContainers.Delete(armChildID(acct.ID, "blobServices", "default", "containers", container))
	}
}
