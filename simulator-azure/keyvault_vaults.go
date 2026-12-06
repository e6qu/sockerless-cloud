package main

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

func registerKeyVaultVaults(srv *sim.Server, armBase string) {
	// ARM control plane — vault CRUD.
	srv.HandleFunc("PUT "+armBase+"/vaults/{name}", func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		rg := sim.PathParam(r, "resourceGroupName")
		name := sim.PathParam(r, "name")
		var req KeyVault
		if err := sim.ReadJSON(r, &req); err != nil {
			AzureError(w, "InvalidRequestContent",
				"Failed to parse request body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if req.Location == "" {
			AzureError(w, "InvalidRequestContent", "The 'location' property is required.", http.StatusBadRequest)
			return
		}
		resourceID := armResourceID(sub, rg, "Microsoft.KeyVault", "vaults", name)
		createMode := req.Properties.CreateMode
		req.Properties.CreateMode = ""
		deleted, hasDeleted := kvDeletedVaultNamed(sub, name)
		switch createMode {
		case "recover":
			if !hasDeleted {
				AzureErrorf(w, "VaultNotFound", http.StatusNotFound, "The vault %q was not found.", name)
				return
			}
			vault := kvRecoverDeletedVault(deleted, resourceID, req)
			vault.Properties.VaultURI = azureKeyVaultEndpointURL(r, name)
			sim.WriteJSON(w, http.StatusOK, vault)
			return
		case "", "default":
			if hasDeleted {
				AzureError(w, "ConflictError",
					"A vault with the same name already exists in deleted state. You need to either recover or purge existing key vault. Follow this link https://go.microsoft.com/fwlink/?linkid=2149745 for more information on soft delete.",
					http.StatusConflict)
				return
			}
		default:
			AzureErrorf(w, "InvalidRequestContent", http.StatusBadRequest,
				"The createMode %q is not one of recover or default.", createMode)
			return
		}
		if req.Properties.Sku == nil {
			req.Properties.Sku = &KeyVaultSku{Family: "A", Name: "standard"}
		}
		if req.Properties.TenantID == "" {
			req.Properties.TenantID = "00000000-0000-0000-0000-000000000000"
		}
		// soft-delete retention echoes the requested value; Azure
		// defaults it to 90 days only when the request omits it.
		if req.Properties.SoftDeleteRetentionInDays == 0 {
			req.Properties.SoftDeleteRetentionInDays = 90
		}
		if req.Properties.PublicNetworkAccess == "" {
			req.Properties.PublicNetworkAccess = "Enabled"
		}
		req.Properties.VaultURI = azureKeyVaultEndpointURL(r, name)
		req.Properties.ProvisioningState = "Succeeded"

		vault := KeyVault{
			ID:         resourceID,
			Name:       name,
			Type:       "Microsoft.KeyVault/vaults",
			Location:   req.Location,
			Tags:       req.Tags,
			Properties: req.Properties,
		}
		keyVaults.Put(resourceID, vault)
		sim.WriteJSON(w, http.StatusOK, vault)
	})

	srv.HandleFunc("PATCH "+armBase+"/vaults/{name}", func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		rg := sim.PathParam(r, "resourceGroupName")
		name := sim.PathParam(r, "name")
		resourceID := armResourceID(sub, rg, "Microsoft.KeyVault", "vaults", name)
		v, ok := keyVaults.Get(resourceID)
		if !ok {
			AzureErrorf(w, "ResourceNotFound", http.StatusNotFound,
				"Vault %q not found in resource group %q.", name, rg)
			return
		}
		var req struct {
			Tags       *map[string]string `json:"tags,omitempty"`
			Properties struct {
				TenantID                     string                  `json:"tenantId,omitempty"`
				Sku                          *KeyVaultSku            `json:"sku,omitempty"`
				AccessPolicies               *[]KeyVaultAccessPolicy `json:"accessPolicies,omitempty"`
				EnabledForDeployment         *bool                   `json:"enabledForDeployment,omitempty"`
				EnabledForDiskEncryption     *bool                   `json:"enabledForDiskEncryption,omitempty"`
				EnabledForTemplateDeployment *bool                   `json:"enabledForTemplateDeployment,omitempty"`
				EnableSoftDelete             *bool                   `json:"enableSoftDelete,omitempty"`
				EnablePurgeProtection        *bool                   `json:"enablePurgeProtection,omitempty"`
				EnableRbacAuthorization      *bool                   `json:"enableRbacAuthorization,omitempty"`
				NetworkAcls                  *KeyVaultNetworkAcls    `json:"networkAcls,omitempty"`
				PublicNetworkAccess          *string                 `json:"publicNetworkAccess,omitempty"`
			} `json:"properties,omitempty"`
		}
		if err := sim.ReadJSON(r, &req); err != nil {
			AzureError(w, "InvalidRequestContent",
				"Failed to parse request body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if req.Tags != nil {
			v.Tags = *req.Tags
		}
		if req.Properties.TenantID != "" {
			v.Properties.TenantID = req.Properties.TenantID
		}
		if req.Properties.Sku != nil {
			v.Properties.Sku = req.Properties.Sku
		}
		if req.Properties.AccessPolicies != nil {
			v.Properties.AccessPolicies = *req.Properties.AccessPolicies
		}
		if req.Properties.EnabledForDeployment != nil {
			v.Properties.EnabledForDeployment = *req.Properties.EnabledForDeployment
		}
		if req.Properties.EnabledForDiskEncryption != nil {
			v.Properties.EnabledForDiskEncryption = *req.Properties.EnabledForDiskEncryption
		}
		if req.Properties.EnabledForTemplateDeployment != nil {
			v.Properties.EnabledForTemplateDeployment = *req.Properties.EnabledForTemplateDeployment
		}
		if req.Properties.EnableSoftDelete != nil {
			v.Properties.EnableSoftDelete = *req.Properties.EnableSoftDelete
		}
		if req.Properties.EnablePurgeProtection != nil {
			v.Properties.EnablePurgeProtection = *req.Properties.EnablePurgeProtection
		}
		if req.Properties.EnableRbacAuthorization != nil {
			v.Properties.EnableRbacAuthorization = *req.Properties.EnableRbacAuthorization
		}
		if req.Properties.NetworkAcls != nil {
			v.Properties.NetworkAcls = req.Properties.NetworkAcls
		}
		if req.Properties.PublicNetworkAccess != nil {
			v.Properties.PublicNetworkAccess = *req.Properties.PublicNetworkAccess
		}
		v.Properties.VaultURI = azureKeyVaultEndpointURL(r, name)
		v.Properties.ProvisioningState = "Succeeded"
		keyVaults.Put(resourceID, v)
		sim.WriteJSON(w, http.StatusOK, v)
	})

	srv.HandleFunc("GET "+armBase+"/vaults/{name}", func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		rg := sim.PathParam(r, "resourceGroupName")
		name := sim.PathParam(r, "name")
		resourceID := armResourceID(sub, rg, "Microsoft.KeyVault", "vaults", name)
		v, ok := keyVaults.Get(resourceID)
		if !ok {
			AzureErrorf(w, "ResourceNotFound", http.StatusNotFound,
				"Vault %q not found in resource group %q.", name, rg)
			return
		}
		v.Properties.VaultURI = azureKeyVaultEndpointURL(r, name)
		sim.WriteJSON(w, http.StatusOK, v)
	})

	srv.HandleFunc("DELETE "+armBase+"/vaults/{name}", func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		rg := sim.PathParam(r, "resourceGroupName")
		name := sim.PathParam(r, "name")
		resourceID := armResourceID(sub, rg, "Microsoft.KeyVault", "vaults", name)
		if v, ok := keyVaults.Get(resourceID); ok {
			now := time.Now().UTC().Truncate(time.Second)
			retention := v.Properties.SoftDeleteRetentionInDays
			if retention <= 0 {
				retention = kvDefaultSoftDeleteRetentionInDays
			}
			purgeAt := now.AddDate(0, 0, retention)
			kvPurges.Schedule(kvPurgeVault+deletedVaultID(sub, v.Location, name), purgeAt)
			deletedVaults.Put(deletedVaultID(sub, v.Location, name), DeletedKeyVault{
				ID:   deletedVaultID(sub, v.Location, name),
				Name: name,
				Type: "Microsoft.KeyVault/deletedVaults",
				Properties: DeletedKeyVaultProperties{
					VaultID:                resourceID,
					Location:               v.Location,
					DeletionDate:           now.Format(time.RFC3339),
					ScheduledPurgeDate:     purgeAt.Format(time.RFC3339),
					Tags:                   v.Tags,
					PurgeProtectionEnabled: v.Properties.EnablePurgeProtection,
				},
			})
			deletedVaultStates.Put(deletedVaultID(sub, v.Location, name), v)
		}
		keyVaults.Delete(resourceID)
		w.WriteHeader(http.StatusOK)
	})

	srv.HandleFunc("GET "+armBase+"/vaults", func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		rg := sim.PathParam(r, "resourceGroupName")
		prefix := armResourceID(sub, rg, "Microsoft.KeyVault", "vaults") + "/"
		all := keyVaults.Filter(func(v KeyVault) bool {
			return strings.HasPrefix(v.ID, prefix)
		})
		if all == nil {
			all = []KeyVault{}
		}
		for i := range all {
			all[i].Properties.VaultURI = azureKeyVaultEndpointURL(r, all[i].Name)
		}
		page, next, pageOK := armQueryPage(w, r, all, func(x KeyVault) string { return x.ID })
		if !pageOK {
			return
		}
		out := map[string]any{"value": page}
		if next != "" {
			out["nextLink"] = armNextLink(r, next)
		}
		sim.WriteJSON(w, http.StatusOK, out)
	})

	// Subscription-scoped vault list — terraform-provider-azurerm
	// populates a per-subscription cache by walking this list when it
	// needs to map a vault URL back to a resource ID (e.g. resolving
	// azurerm_key_vault_secret's KV URI on every plan refresh).
	srv.HandleFunc("GET /subscriptions/{subscriptionId}/providers/Microsoft.KeyVault/vaults", func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		prefix := armSubscriptionID(sub) + "/"
		all := keyVaults.Filter(func(v KeyVault) bool {
			return strings.HasPrefix(v.ID, prefix)
		})
		if all == nil {
			all = []KeyVault{}
		}
		for i := range all {
			all[i].Properties.VaultURI = azureKeyVaultEndpointURL(r, all[i].Name)
		}
		page, next, pageOK := armQueryPage(w, r, all, func(x KeyVault) string { return x.ID })
		if !pageOK {
			return
		}
		out := map[string]any{"value": page}
		if next != "" {
			out["nextLink"] = armNextLink(r, next)
		}
		sim.WriteJSON(w, http.StatusOK, out)
	})

	srv.HandleFunc("PUT "+armBase+"/vaults/{name}/accessPolicies/{operationKind}", func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		rg := sim.PathParam(r, "resourceGroupName")
		name := sim.PathParam(r, "name")
		operation := sim.PathParam(r, "operationKind")
		resourceID := armResourceID(sub, rg, "Microsoft.KeyVault", "vaults", name)
		v, ok := keyVaults.Get(resourceID)
		if !ok {
			AzureErrorf(w, "ResourceNotFound", http.StatusNotFound,
				"Vault %q not found in resource group %q.", name, rg)
			return
		}
		var req struct {
			Properties struct {
				AccessPolicies []KeyVaultAccessPolicy `json:"accessPolicies"`
			} `json:"properties"`
		}
		if err := sim.ReadJSON(r, &req); err != nil {
			AzureError(w, "InvalidRequestContent",
				"Failed to parse request body: "+err.Error(), http.StatusBadRequest)
			return
		}
		var policies []KeyVaultAccessPolicy
		switch operation {
		case "add":
			policies = keyVaultAddAccessPolicies(v.Properties.AccessPolicies, req.Properties.AccessPolicies)
		case "replace":
			policies = keyVaultReplaceAccessPolicies(v.Properties.AccessPolicies, req.Properties.AccessPolicies)
		case "remove":
			policies = keyVaultRemoveAccessPolicies(v.Properties.AccessPolicies, req.Properties.AccessPolicies)
		default:
			AzureErrorf(w, "BadRequest", http.StatusBadRequest,
				"access policy operation %q is invalid", operation)
			return
		}
		v.Properties.AccessPolicies = policies
		keyVaults.Put(resourceID, v)
		sim.WriteJSON(w, http.StatusOK, map[string]any{
			"id":       resourceID + "/accessPolicies/" + operation,
			"name":     operation,
			"type":     "Microsoft.KeyVault/vaults/accessPolicies",
			"location": v.Location,
			"properties": map[string]any{
				"accessPolicies": v.Properties.AccessPolicies,
			},
		})
	})

	// terraform-provider-azurerm reads a location's deleted vault before
	// creating one, to find a soft-deleted vault it can recover; a vault
	// never deleted answers VaultNotFound in the ARM error envelope, which
	// the provider's error parser reads.
	srv.HandleFunc("GET /subscriptions/{subscriptionId}/providers/Microsoft.KeyVault/locations/{location}/deletedVaults/{name}", func(w http.ResponseWriter, r *http.Request) {
		id := deletedVaultID(sim.PathParam(r, "subscriptionId"), sim.PathParam(r, "location"), sim.PathParam(r, "name"))
		v, ok := deletedVaults.Get(id)
		if !ok {
			AzureErrorf(w, "VaultNotFound", http.StatusNotFound,
				"The vault %q was not found.", sim.PathParam(r, "name"))
			return
		}
		sim.WriteJSON(w, http.StatusOK, v)
	})

	// POST .../deletedVaults/{name}/purge accepts a purge operation. Azure
	// permits either immediate 200 completion or 202 with a Location poll URI;
	// use the latter so generated clients retain a truthful LRO lifecycle.
	srv.HandleFunc("POST /subscriptions/{subscriptionId}/providers/Microsoft.KeyVault/locations/{location}/deletedVaults/{name}/purge", func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		location := sim.PathParam(r, "location")
		name := sim.PathParam(r, "name")
		if v, ok := deletedVaults.Get(deletedVaultID(sub, location, name)); ok {
			kvPurgeDeletedVault(v)
		}
		operationPath := armSubscriptionResourceID(sub, "Microsoft.KeyVault", "locations", location, "deletedVaults", name, "purge", "operation")
		w.Header().Set("Location", azureRequestScheme(r)+"://"+r.Host+operationPath+"?api-version="+r.URL.Query().Get("api-version"))
		w.WriteHeader(http.StatusAccepted)
	})
	// GET .../purge/operation is the terminal Location returned by a completed
	// purge. A zero-length 200 is the Azure SDK's completion signal for this
	// documented Location-based LRO form.
	srv.HandleFunc("GET /subscriptions/{subscriptionId}/providers/Microsoft.KeyVault/locations/{location}/deletedVaults/{name}/purge/operation", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	srv.HandleFunc("GET /subscriptions/{subscriptionId}/providers/Microsoft.KeyVault/deletedVaults", func(w http.ResponseWriter, r *http.Request) {
		sub := sim.PathParam(r, "subscriptionId")
		prefix := armSubscriptionResourceID(sub, "Microsoft.KeyVault") + "/"
		all := deletedVaults.Filter(func(v DeletedKeyVault) bool {
			return strings.HasPrefix(v.ID, prefix)
		})
		if all == nil {
			all = []DeletedKeyVault{}
		}
		sim.WriteJSON(w, http.StatusOK, map[string]any{"value": all})
	})
}

func deletedVaultID(sub, location, name string) string {
	return armSubscriptionResourceID(sub, "Microsoft.KeyVault", "locations", location, "deletedVaults", name)
}

// kvDeletedVaultNamed finds the soft-deleted vault of name in the subscription,
// whichever location it was deleted from: a vault name is unique across them.
func kvDeletedVaultNamed(sub, name string) (DeletedKeyVault, bool) {
	prefix := armSubscriptionResourceID(sub, "Microsoft.KeyVault", "locations") + "/"
	for _, row := range deletedVaults.ListPrefix(prefix) {
		if strings.EqualFold(row.Item.Name, name) {
			return row.Item, true
		}
	}
	return DeletedKeyVault{}, false
}

// kvRecoverDeletedVault is `createMode: recover`: the soft-deleted vault comes
// back as it stood when deleted, under resourceID, with the keys, secrets and
// certificates it held, and its purge is cancelled. A vault an earlier build
// deleted kept no state, and takes the request's properties.
func kvRecoverDeletedVault(deleted DeletedKeyVault, resourceID string, req KeyVault) KeyVault {
	vault, ok := deletedVaultStates.Get(deleted.ID)
	if !ok {
		vault = KeyVault{
			Name:       deleted.Name,
			Type:       "Microsoft.KeyVault/vaults",
			Location:   deleted.Properties.Location,
			Tags:       deleted.Properties.Tags,
			Properties: req.Properties,
		}
		vault.Properties.EnablePurgeProtection = deleted.Properties.PurgeProtectionEnabled
	}
	vault.ID = resourceID
	vault.Properties.ProvisioningState = "Succeeded"
	deletedVaults.Delete(deleted.ID)
	deletedVaultStates.Delete(deleted.ID)
	kvCancelPurge(kvPurgeVault, deleted.ID)
	keyVaults.Put(resourceID, vault)
	return vault
}

func keyVaultResourceID(sub, rg, name string) string {
	return armResourceID(sub, rg, "Microsoft.KeyVault", "vaults", name)
}

// handleKeyVaultCheckNameAvailability reports whether a vault name is free.
// A name is taken when an active vault in the subscription already uses it.
func handleKeyVaultCheckNameAvailability(w http.ResponseWriter, r *http.Request) {
	sub := sim.PathParam(r, "subscriptionId")
	var req struct {
		Name string `json:"name"`
		Type string `json:"type"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AzureError(w, "InvalidRequestContent", "Failed to parse request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.Name == "" {
		AzureError(w, "BadRequest", "name is required", http.StatusBadRequest)
		return
	}
	prefix := armSubscriptionID(sub) + "/"
	taken := false
	for _, v := range keyVaults.List() {
		if strings.HasPrefix(v.ID, prefix) && strings.EqualFold(v.Name, req.Name) {
			taken = true
			break
		}
	}
	resp := map[string]any{"nameAvailable": !taken}
	if taken {
		resp["reason"] = "AlreadyExists"
		resp["message"] = fmt.Sprintf("The vault name %q is already in use.", req.Name)
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}
