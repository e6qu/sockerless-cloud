terraform {
  required_providers {
    azurerm = {
      source  = "hashicorp/azurerm"
      version = "5.16.0"
    }
  }
}

# Run by TestTerraformContainerRegistryCacheRule: a registry whose cache rule
# maps every repository under cache/ onto the Amazon ECR Public Gallery's
# Docker library.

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

  features {}
}

resource "azurerm_resource_group" "cache" {
  name     = "tf-azrm-acr-cache-rg"
  location = "eastus"
}

resource "azurerm_container_registry" "cache" {
  name                = "tfazrmacrcache"
  resource_group_name = azurerm_resource_group.cache.name
  location            = azurerm_resource_group.cache.location
  sku                 = "Standard"
  admin_enabled       = true
}

resource "azurerm_container_registry_cache_rule" "library" {
  name                  = "ecr-public-library"
  container_registry_id = azurerm_container_registry.cache.id
  source_repo           = "public.ecr.aws/docker/library/*"
  target_repo           = "cache/*"
}

output "login_server" {
  value = azurerm_container_registry.cache.login_server
}

output "admin_username" {
  value = azurerm_container_registry.cache.admin_username
}

output "admin_password" {
  value     = azurerm_container_registry.cache.admin_password
  sensitive = true
}

output "source_repo" {
  value = azurerm_container_registry_cache_rule.library.source_repo
}
