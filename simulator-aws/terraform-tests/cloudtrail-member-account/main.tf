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
    organizations = var.endpoint
    s3            = var.endpoint
    sts           = var.endpoint
  }
}

resource "aws_organizations_account" "member" {
  name  = "tf-cloudtrail-member"
  email = "tf-cloudtrail-member@sim.invalid"
}

locals {
  member_trail_arn = "arn:aws:cloudtrail:us-east-1:${aws_organizations_account.member.id}:trail/tf-member-trail"
}

resource "aws_s3_bucket" "logs" {
  bucket        = "tf-cloudtrail-member-logs"
  force_destroy = true
}

# The bucket policy cloudtrail-set-bucket-policy-for-multiple-accounts gives
# a bucket that receives another account's log files.
resource "aws_s3_bucket_policy" "logs" {
  bucket = aws_s3_bucket.logs.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "AWSCloudTrailAclCheck20131101"
      Effect    = "Allow"
      Principal = { Service = "cloudtrail.amazonaws.com" }
      Action    = "s3:GetBucketAcl"
      Resource  = aws_s3_bucket.logs.arn
      Condition = { StringEquals = { "aws:SourceArn" = [local.member_trail_arn] } }
      }, {
      Sid       = "AWSCloudTrailWrite20131101"
      Effect    = "Allow"
      Principal = { Service = "cloudtrail.amazonaws.com" }
      Action    = "s3:PutObject"
      Resource  = ["${aws_s3_bucket.logs.arn}/AWSLogs/${aws_organizations_account.member.id}/*"]
      Condition = { StringEquals = { "s3:x-amz-acl" = "bucket-owner-full-control", "aws:SourceArn" = [local.member_trail_arn] } }
    }]
  })
}

output "member_account_id" {
  value = aws_organizations_account.member.id
}

output "bucket" {
  value = aws_s3_bucket.logs.id
}
