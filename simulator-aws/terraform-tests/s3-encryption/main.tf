terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.75.0"
    }
  }
}

variable "endpoint" {
  type = string
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_requesting_account_id  = true

  endpoints {
    kms = var.endpoint
    s3  = var.endpoint
  }
}

resource "aws_kms_key" "objects" {
  description             = "tf-s3-encryption"
  deletion_window_in_days = 7
}

resource "aws_s3_bucket" "encrypted" {
  bucket        = "tf-s3-encryption"
  force_destroy = true
}

resource "aws_s3_bucket_server_side_encryption_configuration" "encrypted" {
  bucket = aws_s3_bucket.encrypted.id

  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm     = "aws:kms"
      kms_master_key_id = aws_kms_key.objects.arn
    }
    bucket_key_enabled = true
  }
}

# Takes the bucket's default encryption.
resource "aws_s3_object" "by_default" {
  bucket     = aws_s3_bucket.encrypted.id
  key        = "by-default.txt"
  content    = "default"
  depends_on = [aws_s3_bucket_server_side_encryption_configuration.encrypted]
}

resource "aws_s3_object" "sse_s3" {
  bucket                 = aws_s3_bucket.encrypted.id
  key                    = "sse-s3.txt"
  content                = "sse-s3"
  server_side_encryption = "AES256"
  depends_on             = [aws_s3_bucket_server_side_encryption_configuration.encrypted]
}

output "key_arn" {
  value = aws_kms_key.objects.arn
}
output "by_default_encryption" {
  value = aws_s3_object.by_default.server_side_encryption
}
output "by_default_kms_key_id" {
  value = aws_s3_object.by_default.kms_key_id
}
output "by_default_bucket_key_enabled" {
  value = tostring(aws_s3_object.by_default.bucket_key_enabled)
}
output "sse_s3_encryption" {
  value = aws_s3_object.sse_s3.server_side_encryption
}
