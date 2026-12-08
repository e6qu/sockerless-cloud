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

  endpoints {
    s3        = var.endpoint
    s3control = var.endpoint
    sts       = var.endpoint
  }
}

data "aws_caller_identity" "current" {}

resource "aws_s3_account_public_access_block" "account" {
  account_id          = data.aws_caller_identity.current.account_id
  block_public_acls   = true
  block_public_policy = true
}

resource "aws_s3_bucket" "data" {
  bucket = "tf-account-public-access"
}

resource "aws_s3_access_point" "open" {
  bucket = aws_s3_bucket.data.id
  name   = "tf-account-pab-open"

  public_access_block_configuration {
    block_public_acls       = false
    block_public_policy     = false
    ignore_public_acls      = false
    restrict_public_buckets = false
  }
}

resource "aws_s3_access_point" "guarded" {
  bucket = aws_s3_bucket.data.id
  name   = "tf-account-pab-guarded"
}

output "account_block_public_policy" {
  value = aws_s3_account_public_access_block.account.block_public_policy
}

output "open_block_public_policy" {
  value = aws_s3_access_point.open.public_access_block_configuration[0].block_public_policy
}
