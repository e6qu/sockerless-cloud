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

  kms_custom_endpoint = "${var.endpoint}/v1/"
}

variable "endpoint" {
  description = "Simulator endpoint URL"
  type        = string
}

variable "credentials" {
  type = string
}

resource "google_kms_key_ring" "pqc" {
  name     = "tf-kms-pqc-ring"
  location = "global"
}

# A key-encapsulation key: the provider re-reads the version template, so an
# algorithm the create dropped or rewrote shows up as drift.
resource "google_kms_crypto_key" "ml_kem" {
  name     = "tf-ml-kem-768"
  key_ring = google_kms_key_ring.pqc.id
  purpose  = "KEY_ENCAPSULATION"

  version_template {
    algorithm        = "ML_KEM_768"
    protection_level = "SOFTWARE"
  }
}

resource "google_kms_crypto_key" "ed25519" {
  name     = "tf-ed25519"
  key_ring = google_kms_key_ring.pqc.id
  purpose  = "ASYMMETRIC_SIGN"

  version_template {
    algorithm = "EC_SIGN_ED25519"
  }
}

data "google_kms_crypto_key_version" "ed25519" {
  crypto_key = google_kms_crypto_key.ed25519.id
}

resource "google_kms_crypto_key" "secp256k1" {
  name     = "tf-secp256k1"
  key_ring = google_kms_key_ring.pqc.id
  purpose  = "ASYMMETRIC_SIGN"

  version_template {
    algorithm = "EC_SIGN_SECP256K1_SHA256"
  }
}

data "google_kms_crypto_key_version" "secp256k1" {
  crypto_key = google_kms_crypto_key.secp256k1.id
}

resource "google_kms_crypto_key" "ml_dsa" {
  name     = "tf-ml-dsa-65"
  key_ring = google_kms_key_ring.pqc.id
  purpose  = "ASYMMETRIC_SIGN"

  version_template {
    algorithm = "PQ_SIGN_ML_DSA_65"
  }
}

data "google_kms_crypto_key_version" "ml_dsa" {
  crypto_key = google_kms_crypto_key.ml_dsa.id
}

resource "google_kms_crypto_key" "slh_dsa" {
  name     = "tf-slh-dsa"
  key_ring = google_kms_key_ring.pqc.id
  purpose  = "ASYMMETRIC_SIGN"

  version_template {
    algorithm = "PQ_SIGN_SLH_DSA_SHA2_128S"
  }
}

# Autokey provisions the key the handle names; the test enables Autokey on the
# project before the apply.
resource "google_kms_key_handle" "bucket" {
  name                   = "tf-bucket-handle"
  location               = "us-central1"
  resource_type_selector = "storage.googleapis.com/Bucket"
}

output "ml_kem_algorithm" {
  value = google_kms_crypto_key.ml_kem.version_template[0].algorithm
}

output "ml_kem_purpose" {
  value = google_kms_crypto_key.ml_kem.purpose
}

output "ed25519_public_key_pem" {
  value = data.google_kms_crypto_key_version.ed25519.public_key[0].pem
}

output "ed25519_public_key_algorithm" {
  value = data.google_kms_crypto_key_version.ed25519.public_key[0].algorithm
}

output "key_handle_kms_key" {
  value = google_kms_key_handle.bucket.kms_key
}

output "secp256k1_public_key_pem" {
  value = data.google_kms_crypto_key_version.secp256k1.public_key[0].pem
}

output "ml_dsa_public_key_pem" {
  value = data.google_kms_crypto_key_version.ml_dsa.public_key[0].pem
}

output "ml_dsa_public_key_algorithm" {
  value = data.google_kms_crypto_key_version.ml_dsa.public_key[0].algorithm
}

output "slh_dsa_algorithm" {
  value = google_kms_crypto_key.slh_dsa.version_template[0].algorithm
}
