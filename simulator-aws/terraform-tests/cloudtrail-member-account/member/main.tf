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

variable "member_account_id" {
  type = string
}

variable "bucket" {
  type = string
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_requesting_account_id  = true

  endpoints {
    cloudtrail = var.endpoint
    sts        = var.endpoint
  }

  # The provider works in the member account as the management account's
  # administrator.
  assume_role {
    role_arn     = "arn:aws:iam::${var.member_account_id}:role/OrganizationAccountAccessRole"
    session_name = "tf-cloudtrail-member"
  }
}

# The member account's trail delivers to the management account's bucket,
# as cloudtrail-receive-logs-from-multiple-accounts sets it up.
resource "aws_cloudtrail" "member" {
  name           = "tf-member-trail"
  s3_bucket_name = var.bucket
  tags           = { owner = "member" }
}

output "trail_arn" {
  value = aws_cloudtrail.member.arn
}
