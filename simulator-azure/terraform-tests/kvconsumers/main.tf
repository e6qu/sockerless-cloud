terraform {
  required_providers {
    azurerm = {
      source  = "hashicorp/azurerm"
      version = "5.16.0"
    }
    azuread = {
      source  = "hashicorp/azuread"
      version = "3.10.0"
    }
  }
}

# Run by TestTerraformWebAppKeyVaultCertificateAndContainerAppSecrets: one
# vault granting three readers, each through its own
# azurerm_key_vault_access_policy. App Service imports a certificate as its
# first-party service principal, found in Microsoft Graph by application ID; a
# container app holds a secret referencing the vault, read as its
# user-assigned identity, and answers with the secret's value and the token its
# identity endpoint issues; a Container Apps job reads the same secret.

variable "endpoint" {
  description = "Simulator endpoint URL"
  type        = string
}

variable "certificate_pem" {
  description = "PEM bundle of the certificate App Service imports and its key"
  type        = string
  sensitive   = true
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

provider "azuread" {
  client_id     = "test-client-id"
  client_secret = "test-client-secret"
  tenant_id     = "11111111-1111-1111-1111-111111111111"

  metadata_host = trimprefix(trimprefix(var.endpoint, "https://"), "http://")
}

data "azurerm_client_config" "current" {}

data "azuread_service_principal" "app_service" {
  client_id = "abfa0a7c-a6b6-4736-8310-5855508787cd"
}

resource "azurerm_resource_group" "kv" {
  name     = "tf-azrm-kvconsumers-rg"
  location = "eastus"
}

resource "azurerm_user_assigned_identity" "reader" {
  name                = "tf-azrm-kvconsumers-reader"
  resource_group_name = azurerm_resource_group.kv.name
  location            = azurerm_resource_group.kv.location
}

resource "azurerm_key_vault" "kv" {
  name                       = "tf-azrm-kvconsumers"
  resource_group_name        = azurerm_resource_group.kv.name
  location                   = azurerm_resource_group.kv.location
  tenant_id                  = "11111111-1111-1111-1111-111111111111"
  sku_name                   = "standard"
  rbac_authorization_enabled = false
  purge_protection_enabled   = false
  soft_delete_retention_days = 7
}

resource "azurerm_key_vault_access_policy" "writer" {
  key_vault_id            = azurerm_key_vault.kv.id
  tenant_id               = data.azurerm_client_config.current.tenant_id
  object_id               = data.azurerm_client_config.current.object_id
  secret_permissions      = ["Get", "List", "Set", "Delete", "Purge"]
  certificate_permissions = ["Get", "List", "Create", "Update", "Delete", "Purge"]
}

resource "azurerm_key_vault_access_policy" "app_service" {
  key_vault_id       = azurerm_key_vault.kv.id
  tenant_id          = "11111111-1111-1111-1111-111111111111"
  object_id          = data.azuread_service_principal.app_service.object_id
  secret_permissions = ["Get"]
}

resource "azurerm_key_vault_access_policy" "reader" {
  key_vault_id       = azurerm_key_vault.kv.id
  tenant_id          = "11111111-1111-1111-1111-111111111111"
  object_id          = azurerm_user_assigned_identity.reader.principal_id
  secret_permissions = ["Get"]
}

resource "azurerm_key_vault_secret" "db" {
  name            = "db-password"
  value           = "hunter2"
  key_vault_id    = azurerm_key_vault.kv.id
  not_before_date = "2024-01-01T00:00:00Z"
  expiration_date = "2035-01-01T00:00:00Z"

  depends_on = [azurerm_key_vault_access_policy.writer]
}

resource "azurerm_key_vault_secret" "certificate" {
  name         = "site-certificate"
  value        = var.certificate_pem
  content_type = "application/x-pem-file"
  key_vault_id = azurerm_key_vault.kv.id

  depends_on = [azurerm_key_vault_access_policy.writer]
}

resource "azurerm_app_service_certificate" "kv" {
  name                = "tf-azrm-kvconsumers-cert"
  resource_group_name = azurerm_resource_group.kv.name
  location            = azurerm_resource_group.kv.location
  key_vault_secret_id = azurerm_key_vault_secret.certificate.id

  depends_on = [azurerm_key_vault_access_policy.app_service]
}

resource "azurerm_log_analytics_workspace" "kv" {
  name                = "tf-azrm-kvconsumers-law"
  resource_group_name = azurerm_resource_group.kv.name
  location            = azurerm_resource_group.kv.location
  sku                 = "PerGB2018"
  retention_in_days   = 30
}

resource "azurerm_container_app_environment" "kv" {
  name                       = "tf-azrm-kvconsumers-cae"
  resource_group_name        = azurerm_resource_group.kv.name
  location                   = azurerm_resource_group.kv.location
  logs_destination           = "log-analytics"
  log_analytics_workspace_id = azurerm_log_analytics_workspace.kv.id
}

# busybox nc answers on 8080, after reading the request headers, with the
# secret's value and then the identity endpoint's token for the user-assigned
# identity, in a body its Content-Length delimits.
resource "azurerm_container_app" "kv" {
  name                         = "tf-azrm-kvconsumers-ca"
  container_app_environment_id = azurerm_container_app_environment.kv.id
  resource_group_name          = azurerm_resource_group.kv.name
  revision_mode                = "Single"

  identity {
    type         = "SystemAssigned, UserAssigned"
    identity_ids = [azurerm_user_assigned_identity.reader.id]
  }

  secret {
    name                = "db"
    key_vault_secret_id = azurerm_key_vault_secret.db.versionless_id
    identity            = azurerm_user_assigned_identity.reader.id
  }

  ingress {
    external_enabled = true
    target_port      = 8080
    traffic_weight {
      latest_revision = true
      percentage      = 100
    }
  }

  template {
    min_replicas = 1
    max_replicas = 1

    container {
      name    = "main"
      image   = "mirror.gcr.io/library/alpine:latest"
      cpu     = 0.25
      memory  = "0.5Gi"
      command = ["sh", "-c", "nc -lk -p 8080 -e sh -c 'while read -r l && [ $${#l} -gt 1 ]; do :; done; b=$(echo $DB; wget -qO- --header X-IDENTITY-HEADER:$IDENTITY_HEADER \"$IDENTITY_ENDPOINT?api-version=2019-08-01&resource=https://vault.azure.net&client_id=$READER_CLIENT_ID\"); printf \"HTTP/1.1 200 OK\\r\\nContent-Length: %d\\r\\nConnection: close\\r\\n\\r\\n%s\" $${#b} \"$b\"'"]

      env {
        name        = "DB"
        secret_name = "db"
      }

      env {
        name  = "READER_CLIENT_ID"
        value = azurerm_user_assigned_identity.reader.client_id
      }
    }
  }

  depends_on = [azurerm_key_vault_access_policy.reader]
}

resource "azurerm_container_app_job" "kv" {
  name                         = "tf-azrm-kvconsumers-job"
  container_app_environment_id = azurerm_container_app_environment.kv.id
  resource_group_name          = azurerm_resource_group.kv.name
  location                     = azurerm_resource_group.kv.location

  replica_timeout_in_seconds = 60
  replica_retry_limit        = 1

  identity {
    type         = "UserAssigned"
    identity_ids = [azurerm_user_assigned_identity.reader.id]
  }

  secret {
    name                = "db"
    key_vault_secret_id = azurerm_key_vault_secret.db.versionless_id
    identity            = azurerm_user_assigned_identity.reader.id
  }

  manual_trigger_config {
    parallelism              = 1
    replica_completion_count = 1
  }

  template {
    container {
      name    = "main"
      image   = "mirror.gcr.io/library/alpine:latest"
      cpu     = 0.25
      memory  = "0.5Gi"
      command = ["sh", "-c", "test \"$DB\" = hunter2"]

      env {
        name        = "DB"
        secret_name = "db"
      }
    }
  }

  depends_on = [azurerm_key_vault_access_policy.reader]
}

output "app_service_principal_id" {
  value = data.azuread_service_principal.app_service.object_id
}

output "certificate_thumbprint" {
  value = azurerm_app_service_certificate.kv.thumbprint
}

output "app_fqdn" {
  value = azurerm_container_app.kv.ingress[0].fqdn
}

output "app_principal_id" {
  value = azurerm_container_app.kv.identity[0].principal_id
}

output "reader_principal_id" {
  value = azurerm_user_assigned_identity.reader.principal_id
}

output "job_identity_ids" {
  value = azurerm_container_app_job.kv.identity[0].identity_ids
}

# Each azurerm_key_vault_access_policy adds its own policy and leaves the
# others alone.
data "azurerm_key_vault" "granted" {
  name                = azurerm_key_vault.kv.name
  resource_group_name = azurerm_resource_group.kv.name

  depends_on = [
    azurerm_key_vault_access_policy.writer,
    azurerm_key_vault_access_policy.app_service,
    azurerm_key_vault_access_policy.reader,
  ]
}

output "access_policy_object_ids" {
  value = sort([for p in data.azurerm_key_vault.granted.access_policy : p.object_id])
}

output "db_secret_window" {
  value = "${azurerm_key_vault_secret.db.not_before_date}/${azurerm_key_vault_secret.db.expiration_date}"
}

resource "azurerm_key_vault_certificate" "managed" {
  name         = "managed-tls"
  key_vault_id = azurerm_key_vault.kv.id

  certificate_policy {
    issuer_parameters {
      name = "Self"
    }

    key_properties {
      exportable = true
      key_size   = 2048
      key_type   = "RSA"
      reuse_key  = false
    }

    secret_properties {
      content_type = "application/x-pkcs12"
    }

    x509_certificate_properties {
      subject            = "CN=managed.contoso.test"
      validity_in_months = 12
      key_usage          = ["digitalSignature", "keyEncipherment"]
    }
  }

  depends_on = [azurerm_key_vault_access_policy.writer]
}

data "azurerm_key_vault_secret" "managed" {
  name         = azurerm_key_vault_certificate.managed.name
  key_vault_id = azurerm_key_vault.kv.id
}

output "managed_certificate_thumbprint" {
  value = azurerm_key_vault_certificate.managed.thumbprint
}

output "managed_secret_pfx" {
  value     = data.azurerm_key_vault_secret.managed.value
  sensitive = true
}

output "managed_secret_content_type" {
  value = data.azurerm_key_vault_secret.managed.content_type
}
