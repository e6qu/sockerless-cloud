terraform {
  required_providers {
    azurerm = {
      source  = "hashicorp/azurerm"
      version = "5.16.0"
    }
  }
}

# Run by TestTerraformStorageAccountDeleteTakesItsPrivateEndpoints. The
# account depends on the subnet so a targeted destroy of the account leaves the
# subnet to the endpoint the test drops from state.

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
    resource_group {
      prevent_deletion_if_contains_resources = false
    }
  }
}

resource "azurerm_resource_group" "sapedelete" {
  name     = "tf-azrm-sapedelete-rg"
  location = "eastus"
}

resource "azurerm_virtual_network" "sapedelete" {
  name                = "tf-azrm-sapedelete-vnet"
  resource_group_name = azurerm_resource_group.sapedelete.name
  location            = azurerm_resource_group.sapedelete.location
  address_space       = ["10.117.0.0/16"]
}

resource "azurerm_subnet" "sapedelete" {
  name                 = "tf-azrm-sapedelete-subnet"
  resource_group_name  = azurerm_resource_group.sapedelete.name
  virtual_network_name = azurerm_virtual_network.sapedelete.name
  address_prefixes     = ["10.117.1.0/24"]
}

resource "azurerm_storage_account" "sapedelete" {
  name                     = "tfazrmsapedelete"
  resource_group_name      = azurerm_resource_group.sapedelete.name
  location                 = azurerm_resource_group.sapedelete.location
  account_tier             = "Standard"
  account_replication_type = "LRS"

  depends_on = [azurerm_subnet.sapedelete]
}

resource "azurerm_private_endpoint" "left_behind" {
  name                = "tf-azrm-sapedelete-pe"
  resource_group_name = azurerm_resource_group.sapedelete.name
  location            = azurerm_resource_group.sapedelete.location
  subnet_id           = azurerm_subnet.sapedelete.id

  private_service_connection {
    name                           = "tf-azrm-sapedelete-pe"
    is_manual_connection           = false
    private_connection_resource_id = azurerm_storage_account.sapedelete.id
    subresource_names              = ["blob"]
  }
}

output "private_endpoint_id" {
  value = azurerm_private_endpoint.left_behind.id
}
