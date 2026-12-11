terraform {
  required_providers {
    google = {
      source  = "hashicorp/google"
      version = "8.12.0"
    }
  }
}

provider "google" {
  project = "test-project"
  region  = "us-central1"

  credentials           = var.credentials
  user_project_override = false

  cloud_run_v2_custom_endpoint    = "${var.endpoint}/v2/"
  iam_beta_custom_endpoint        = "${var.endpoint}/v1/"
  iam_credentials_custom_endpoint = "${var.endpoint}/v1/"
}

variable "endpoint" {
  description = "Simulator endpoint URL"
  type        = string
}

variable "credentials" {
  type = string
}

variable "image" {
  description = "Workload image whose /healthz endpoint fails once a request to /wedge wedges it"
  type        = string
}

resource "google_cloud_run_v2_service" "liveness" {
  name                = "tf-crv2-liveness"
  location            = "us-central1"
  deletion_protection = false

  template {
    containers {
      image = var.image
      args  = ["liveness"]

      liveness_probe {
        period_seconds    = 1
        timeout_seconds   = 1
        failure_threshold = 1

        http_get {
          path = "/healthz"
        }
      }
    }
  }
}

resource "google_service_account" "invoker" {
  account_id   = "tf-liveness-invoker"
  display_name = "Invokes the liveness-probed service"
}

resource "google_cloud_run_v2_service_iam_member" "invoker" {
  location = "us-central1"
  name     = google_cloud_run_v2_service.liveness.name
  role     = "roles/run.invoker"
  member   = "serviceAccount:${google_service_account.invoker.email}"
}

data "google_service_account_id_token" "liveness" {
  target_service_account = google_service_account.invoker.email
  target_audience        = google_cloud_run_v2_service.liveness.uri
}

output "liveness_id_token" {
  value     = data.google_service_account_id_token.liveness.id_token
  sensitive = true
}

output "liveness_uri" {
  value = google_cloud_run_v2_service.liveness.uri
}

output "liveness_probe_path" {
  value = google_cloud_run_v2_service.liveness.template[0].containers[0].liveness_probe[0].http_get[0].path
}
