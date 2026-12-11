package main

import (
	"encoding/json"
	"fmt"
	"io"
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
		var settings kvVaultSettings
		if err := kvReadVaultBody(r, &req, &settings); err != nil {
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
		existing, exists := keyVaults.Get(resourceID)
		var current *KeyVaultProperties
		if exists {
			current = &existing.Properties
		}
		if msg := settings.refusal(current); msg != "" {
			AzureError(w, "BadRequest", msg, http.StatusBadRequest)
			return
		}
		settings.apply(&req.Properties, current)
		if req.Properties.Sku == nil {
			req.Properties.Sku = &KeyVaultSku{Family: "A", Name: "standard"}
		}
		if req.Properties.TenantID == "" {
			req.Properties.TenantID = "00000000-0000-0000-0000-000000000000"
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
				SoftDeleteRetentionInDays    *int                    `json:"softDeleteRetentionInDays,omitempty"`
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
		settings := kvVaultSettings{
			softDelete:      req.Properties.EnableSoftDelete,
			purgeProtection: req.Properties.EnablePurgeProtection,
			retentionDays:   req.Properties.SoftDeleteRetentionInDays,
		}
		if msg := settings.refusal(&v.Properties); msg != "" {
			AzureError(w, "BadRequest", msg, http.StatusBadRequest)
			return
		}
		settings.apply(&v.Properties, &v.Properties)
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
			if v.Properties.PurgeProtectionEnabled {
				AzureError(w, "MethodNotAllowed", "Operation 'DeletedVaultPurge' is not allowed.", http.StatusBadRequest)
				return
			}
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

// kvVaultSettings holds the soft-delete settings a vault create or update
// names, nil where the request leaves one out.
type kvVaultSettings struct {
	softDelete      *bool
	purgeProtection *bool
	retentionDays   *int
}

// kvReadVaultBody decodes a vault PUT, keeping apart the soft-delete settings
// the request names from those it leaves out.
func kvReadVaultBody(r *http.Request, req *KeyVault, settings *kvVaultSettings) error {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, req); err != nil {
		return err
	}
	var named struct {
		Properties struct {
			EnableSoftDelete          *bool `json:"enableSoftDelete"`
			EnablePurgeProtection     *bool `json:"enablePurgeProtection"`
			SoftDeleteRetentionInDays *int  `json:"softDeleteRetentionInDays"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(body, &named); err != nil {
		return err
	}
	*settings = kvVaultSettings{
		softDelete:      named.Properties.EnableSoftDelete,
		purgeProtection: named.Properties.EnablePurgeProtection,
		retentionDays:   named.Properties.SoftDeleteRetentionInDays,
	}
	return nil
}

// kvRetentionDays is the soft-delete retention a vault holds, 90 days when it
// was created without one.
func kvRetentionDays(p KeyVaultProperties) int {
	if p.SoftDeleteRetentionInDays > 0 {
		return p.SoftDeleteRetentionInDays
	}
	return kvDefaultSoftDeleteRetentionInDays
}

// refusal answers the BadRequest message Key Vault gives a request that would
// undo a setting it keeps for good: purge protection never turns off, soft
// delete never turns off, and the retention is fixed at creation. current is
// nil for a create.
func (s kvVaultSettings) refusal(current *KeyVaultProperties) string {
	switch {
	case s.purgeProtection != nil && !*s.purgeProtection:
		return `The property "enablePurgeProtection" cannot be set to false. Enabling the purge protection for a vault is an irreversible action.`
	case s.softDelete != nil && !*s.softDelete && current != nil:
		return `The property "enableSoftDelete" can be set to false only for creating new vault. Enabling the 'soft delete' functionality is an irreversible action.`
	case s.softDelete != nil && !*s.softDelete:
		return `The property "enableSoftDelete" must be set to true.`
	case s.retentionDays != nil && current != nil && *s.retentionDays != kvRetentionDays(*current):
		return `The property "softDeleteRetentionInDays" has been set already and it can't be modified.`
	}
	return ""
}

// apply sets the soft-delete settings onto props: those the request names,
// else what the vault already holds, else a new vault's defaults.
func (s kvVaultSettings) apply(props, current *KeyVaultProperties) {
	soft := true
	props.EnableSoftDelete = &soft
	if s.purgeProtection != nil {
		props.EnablePurgeProtection = *s.purgeProtection
	} else if current != nil {
		props.EnablePurgeProtection = current.EnablePurgeProtection
	}
	switch {
	case s.retentionDays != nil:
		props.SoftDeleteRetentionInDays = *s.retentionDays
	case current != nil:
		props.SoftDeleteRetentionInDays = kvRetentionDays(*current)
	default:
		props.SoftDeleteRetentionInDays = kvDefaultSoftDeleteRetentionInDays
	}
}
