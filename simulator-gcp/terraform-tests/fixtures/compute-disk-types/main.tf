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

  compute_custom_endpoint = "${var.endpoint}/compute/v1/"
}

variable "endpoint" {
  description = "Simulator endpoint URL"
  type        = string
}

variable "credentials" {
  type = string
}

variable "undersized_extreme" {
  description = "Also ask for an Extreme Persistent Disk below its 500 GiB minimum."
  type        = bool
  default     = false
}

# Neither disk names a size, so each takes its type's default.
resource "google_compute_disk" "extreme" {
  name = "tf-disk-types-extreme"
  zone = "us-central1-a"
  type = "pd-extreme"
}

resource "google_compute_region_disk" "balanced" {
  name          = "tf-disk-types-regional"
  region        = "us-central1"
  type          = "pd-balanced"
  replica_zones = ["us-central1-a", "us-central1-b"]
}

resource "google_compute_disk" "undersized" {
  count = var.undersized_extreme ? 1 : 0
  name  = "tf-disk-types-undersized"
  zone  = "us-central1-a"
  type  = "pd-extreme"
  size  = 100
}

output "extreme_size" {
  value = google_compute_disk.extreme.size
}

output "regional_size" {
  value = google_compute_region_disk.balanced.size
}

# Seoul's zone carries none of the N1 series' Intel processors.
data "google_compute_machine_types" "seoul" {
  zone = "asia-southeast3-a"
}

output "seoul_machine_types" {
  value = join(",", sort([for mt in data.google_compute_machine_types.seoul.machine_types : mt.name]))
}
