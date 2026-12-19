terraform {
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "8.12.0"
    }
    google-beta = {
      source  = "hashicorp/google-beta"
      version = "8.12.0"
    }
  }
}

provider "google" {
  project = "test-project"
  region  = "us-central1"

  credentials           = var.credentials
  user_project_override = false

  cloud_run_v2_custom_endpoint = "${var.endpoint}/v2/"
  iam_beta_custom_endpoint     = "${var.endpoint}/v1/"
}

provider "google-beta" {
  project = "test-project"
  region  = "us-central1"

  credentials           = var.credentials
  user_project_override = false

  api_gateway_custom_endpoint = "${var.endpoint}/v1beta/"
}

variable "endpoint" {
  description = "Simulator endpoint URL"
  type        = string
}

variable "credentials" {
  type = string
}

variable "image" {
  description = "Workload image that answers every request with its method and path"
  type        = string
}

variable "grant_invoker" {
  description = "Whether the gateway's backend service account holds roles/run.invoker on the service"
  type        = bool
  default     = true
}

resource "google_cloud_run_v2_service" "backend" {
  name                = "tf-apigw-backend"
  location            = "us-central1"
  deletion_protection = false

  template {
    containers {
      image = var.image
      args  = ["echo-request"]
    }
  }
}

resource "google_service_account" "gateway" {
  account_id   = "tf-apigw-backend"
  display_name = "API Gateway backend authentication"
}

resource "google_cloud_run_v2_service_iam_member" "gateway" {
  count    = var.grant_invoker ? 1 : 0
  project  = google_cloud_run_v2_service.backend.project
  location = google_cloud_run_v2_service.backend.location
  name     = google_cloud_run_v2_service.backend.name
  role     = "roles/run.invoker"
  member   = "serviceAccount:${google_service_account.gateway.email}"
}

resource "google_api_gateway_api" "api" {
  provider = google-beta
  api_id   = "tf-apigw-serve"
}

resource "google_api_gateway_api_iam_member" "viewer" {
  provider = google-beta
  api      = google_api_gateway_api.api.api_id
  role     = "roles/apigateway.viewer"
  member   = "serviceAccount:${google_service_account.gateway.email}"
}

resource "google_api_gateway_api_config" "config" {
  provider      = google-beta
  api           = google_api_gateway_api.api.api_id
  api_config_id = "tf-apigw-serve-v1"

  gateway_config {
    backend_config {
      google_service_account = google_service_account.gateway.email
    }
  }

  openapi_documents {
    document {
      path = "openapi.yaml"
      contents = base64encode(<<-EOT
        swagger: "2.0"
        info:
          title: tf-apigw-serve
          version: "1.0.0"
        schemes:
          - https
        produces:
          - application/json
        x-google-backend:
          address: ${google_cloud_run_v2_service.backend.uri}
        paths:
          /items/{id}:
            get:
              operationId: getItem
              parameters:
                - name: id
                  in: path
                  required: true
                  type: string
              responses:
                "200":
                  description: ok
      EOT
      )
    }
  }

  lifecycle {
    create_before_destroy = true
  }
}

resource "google_api_gateway_gateway" "gateway" {
  provider   = google-beta
  gateway_id = "tf-apigw-serve"
  api_config = google_api_gateway_api_config.config.id
  region     = "us-central1"
}

output "viewer_member" {
  value = google_api_gateway_api_iam_member.viewer.member
}

output "default_hostname" {
  value = google_api_gateway_gateway.gateway.default_hostname
}
