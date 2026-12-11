terraform {
  required_providers {
    azurerm = {
      source  = "hashicorp/azurerm"
      version = "5.16.0"
    }
  }
}

# Run by TestTerraformKeyVaultRecoversASoftDeletedVault. A destroy leaves the
# purge-protected vault soft-deleted, so the next apply recovers it.

variable "endpoint" {
  description = "Simulator endpoint URL"
  type        = string
}

provider "azurerm" {
  client_id       = "test-client-id"
  client_secret   = "test-client-secret"
  tenant_id       = "11111111-1111-1111-1111-111111111111"
  subscription_id = "00000000-0000-0000-0000-000000000001"

  metadata_host = trimprefix(trimprefix(var.endpoint, "https://"), "http://")

  resource_provider_registrations = "none"

  features {
    key_vault {
      purge_soft_delete_on_destroy    = false
      recover_soft_deleted_key_vaults = true
    }
  }
}

resource "azurerm_resource_group" "kvrecover" {
  name     = "tf-azrm-kvrecover-rg"
  location = "eastus"
}

resource "azurerm_key_vault" "kvrecover" {
  name                       = "tf-azrm-kvrecover"
  resource_group_name        = azurerm_resource_group.kvrecover.name
  location                   = azurerm_resource_group.kvrecover.location
  tenant_id                  = "11111111-1111-1111-1111-111111111111"
  sku_name                   = "standard"
  rbac_authorization_enabled = false
  purge_protection_enabled   = true
  soft_delete_retention_days = 7

  tags = {
    generation = "first"
  }
}

output "vault_id" {
  value = azurerm_key_vault.kvrecover.id
}

output "purge_protection" {
  value = tostring(azurerm_key_vault.kvrecover.purge_protection_enabled)
}

output "soft_delete_retention_days" {
  value = tostring(azurerm_key_vault.kvrecover.soft_delete_retention_days)
}
