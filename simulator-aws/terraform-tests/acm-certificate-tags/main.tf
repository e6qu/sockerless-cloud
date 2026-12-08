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

variable "tags" {
  type = map(string)
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_requesting_account_id  = true

  endpoints {
    acm = var.endpoint
  }
}

resource "aws_acm_certificate" "tagged" {
  domain_name       = "tags.example.test"
  validation_method = "DNS"
  tags              = var.tags
}

output "tags" {
  value = aws_acm_certificate.tagged.tags_all
}
