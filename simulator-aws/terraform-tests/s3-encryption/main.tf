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

# CreateKey runs the policy lockout safety check on this policy, which leaves
# the account able to manage the key.
resource "aws_kms_key" "objects" {
  description             = "tf-s3-encryption"
  deletion_window_in_days = 7
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "Enable IAM User Permissions"
      Effect    = "Allow"
      Principal = { AWS = "arn:aws:iam::123456789012:root" }
      Action    = "kms:*"
      Resource  = "*"
    }]
  })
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

resource "aws_s3_bucket" "managed_key" {
  bucket        = "tf-s3-encryption-managed-key"
  force_destroy = true
}

# Names aws:kms without a key, so Amazon S3 uses the AWS managed key aws/s3.
resource "aws_s3_object" "managed_key" {
  bucket                 = aws_s3_bucket.managed_key.id
  key                    = "managed.txt"
  content                = "managed"
  server_side_encryption = "aws:kms"
}

data "aws_kms_key" "aws_s3" {
  key_id     = "alias/aws/s3"
  depends_on = [aws_s3_object.managed_key]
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
output "managed_key_kms_key_id" {
  value = aws_s3_object.managed_key.kms_key_id
}
output "aws_s3_key_arn" {
  value = data.aws_kms_key.aws_s3.arn
}
output "aws_s3_key_manager" {
  value = data.aws_kms_key.aws_s3.key_manager
}
