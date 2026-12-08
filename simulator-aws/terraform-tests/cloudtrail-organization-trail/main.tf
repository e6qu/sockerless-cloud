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
    cloudtrail    = var.endpoint
    organizations = var.endpoint
    s3            = var.endpoint
    sts           = var.endpoint
  }
}

data "aws_organizations_organization" "current" {}

locals {
  account   = data.aws_organizations_organization.current.master_account_id
  trail_arn = "arn:aws:cloudtrail:us-east-1:${local.account}:trail/tf-organization-trail"
}

resource "aws_s3_bucket" "logs" {
  bucket        = "tf-cloudtrail-organization-logs"
  force_destroy = true
}

# The bucket policy cloudtrail-organization-trail-cli gives an organization
# trail's bucket.
resource "aws_s3_bucket_policy" "logs" {
  bucket = aws_s3_bucket.logs.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "AWSCloudTrailAclCheck20150319"
      Effect    = "Allow"
      Principal = { Service = ["cloudtrail.amazonaws.com"] }
      Action    = "s3:GetBucketAcl"
      Resource  = aws_s3_bucket.logs.arn
      Condition = { StringEquals = { "aws:SourceArn" = local.trail_arn } }
      }, {
      Sid       = "AWSCloudTrailWrite20150319"
      Effect    = "Allow"
      Principal = { Service = ["cloudtrail.amazonaws.com"] }
      Action    = "s3:PutObject"
      Resource  = "${aws_s3_bucket.logs.arn}/AWSLogs/${local.account}/*"
      Condition = { StringEquals = { "s3:x-amz-acl" = "bucket-owner-full-control", "aws:SourceArn" = local.trail_arn } }
      }, {
      Sid       = "AWSCloudTrailOrganizationWrite20150319"
      Effect    = "Allow"
      Principal = { Service = ["cloudtrail.amazonaws.com"] }
      Action    = "s3:PutObject"
      Resource  = "${aws_s3_bucket.logs.arn}/AWSLogs/${data.aws_organizations_organization.current.id}/*"
      Condition = { StringEquals = { "s3:x-amz-acl" = "bucket-owner-full-control", "aws:SourceArn" = local.trail_arn } }
    }]
  })
}

resource "aws_cloudtrail" "organization" {
  depends_on = [aws_s3_bucket_policy.logs]

  name                  = "tf-organization-trail"
  s3_bucket_name        = aws_s3_bucket.logs.id
  is_organization_trail = true
  is_multi_region_trail = true
}

output "trail_arn" {
  value = aws_cloudtrail.organization.arn
}

output "organization_id" {
  value = data.aws_organizations_organization.current.id
}

output "bucket" {
  value = aws_s3_bucket.logs.id
}
