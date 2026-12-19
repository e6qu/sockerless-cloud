terraform {
  required_providers {
    azurerm = {
      source  = "hashicorp/azurerm"
      version = "5.16.0"
    }
  }
}

# Run by TestTerraformAPIManagementGateway: an API Management service whose
# API forwards to the test's backend through global, API and operation
# policies, reached with an API-scoped subscription's key.

variable "endpoint" {
  description = "Simulator endpoint URL"
  type        = string
}

variable "backend_url" {
  description = "The URL the API forwards to"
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

resource "azurerm_resource_group" "gw" {
  name     = "tf-azrm-apimgw-rg"
  location = "eastus"
}

resource "azurerm_api_management" "gw" {
  name                = "tf-azrm-apimgw"
  resource_group_name = azurerm_resource_group.gw.name
  location            = azurerm_resource_group.gw.location
  publisher_name      = "Sockerless CI"
  publisher_email     = "ci@sockerless.test"
  sku_name            = "Consumption_0"
}

resource "azurerm_api_management_named_value" "greeting" {
  name                = "greeting"
  resource_group_name = azurerm_resource_group.gw.name
  api_management_name = azurerm_api_management.gw.name
  display_name        = "greeting"
  value               = "hello"
}

resource "azurerm_api_management_policy" "global" {
  api_management_id = azurerm_api_management.gw.id
  xml_content       = <<XML
<policies>
  <inbound>
    <set-header name="X-Greeting" exists-action="override">
      <value>{{greeting}}</value>
    </set-header>
  </inbound>
  <backend>
    <forward-request timeout="30" />
  </backend>
  <outbound />
  <on-error />
</policies>
XML

  depends_on = [azurerm_api_management_named_value.greeting]
}

resource "azurerm_api_management_api" "items" {
  name                  = "items"
  resource_group_name   = azurerm_resource_group.gw.name
  api_management_name   = azurerm_api_management.gw.name
  revision              = "1"
  display_name          = "Items"
  path                  = "items"
  protocols             = ["http", "https"]
  service_url           = "${var.backend_url}/store"
  subscription_required = true
}

resource "azurerm_api_management_api_policy" "items" {
  api_name            = azurerm_api_management_api.items.name
  resource_group_name = azurerm_resource_group.gw.name
  api_management_name = azurerm_api_management.gw.name
  xml_content         = <<XML
<policies>
  <inbound>
    <base />
    <set-query-parameter name="source" exists-action="override">
      <value>terraform</value>
    </set-query-parameter>
  </inbound>
  <backend>
    <base />
  </backend>
  <outbound>
    <base />
    <set-header name="X-Api" exists-action="override">
      <value>@(context.Api.Name)</value>
    </set-header>
  </outbound>
  <on-error>
    <base />
  </on-error>
</policies>
XML
}

resource "azurerm_api_management_api_operation" "get_item" {
  operation_id        = "get-item"
  api_name            = azurerm_api_management_api.items.name
  api_management_name = azurerm_api_management.gw.name
  resource_group_name = azurerm_resource_group.gw.name
  display_name        = "Get item"
  method              = "GET"
  url_template        = "/{itemId}"

  template_parameter {
    name     = "itemId"
    type     = "string"
    required = true
  }
}

resource "azurerm_api_management_api_operation_policy" "get_item" {
  api_name            = azurerm_api_management_api.items.name
  api_management_name = azurerm_api_management.gw.name
  resource_group_name = azurerm_resource_group.gw.name
  operation_id        = azurerm_api_management_api_operation.get_item.operation_id
  xml_content         = <<XML
<policies>
  <inbound>
    <base />
    <rewrite-uri template="/catalog/{itemId}" />
  </inbound>
</policies>
XML
}

resource "azurerm_api_management_subscription" "items" {
  resource_group_name = azurerm_resource_group.gw.name
  api_management_name = azurerm_api_management.gw.name
  api_id              = azurerm_api_management_api.items.id
  display_name        = "Items"
  state               = "active"
}

output "gateway_url" {
  value = azurerm_api_management.gw.gateway_url
}

output "primary_key" {
  value     = azurerm_api_management_subscription.items.primary_key
  sensitive = true
}
