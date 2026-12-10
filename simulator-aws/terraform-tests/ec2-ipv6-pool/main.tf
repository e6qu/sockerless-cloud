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

variable "ipv6_pool" {
  type = string
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_requesting_account_id  = true

  endpoints {
    ec2 = var.endpoint
  }
}

resource "aws_vpc" "main" {
  cidr_block = "10.124.0.0/16"

  # The provider reads the VPC's first IPv6 association into these attributes,
  # including one aws_vpc_ipv6_cidr_block_association manages.
  lifecycle {
    ignore_changes = [ipv6_ipam_pool_id, ipv6_netmask_length]
  }
}

resource "aws_vpc_ipv6_cidr_block_association" "chosen" {
  vpc_id    = aws_vpc.main.id
  ipv6_pool = var.ipv6_pool
}

resource "aws_vpc_ipv6_cidr_block_association" "named" {
  vpc_id          = aws_vpc.main.id
  ipv6_pool       = var.ipv6_pool
  ipv6_cidr_block = "2001:db8:4121:ff00::/56"
  depends_on      = [aws_vpc_ipv6_cidr_block_association.chosen]
}

output "chosen_block" {
  value = aws_vpc_ipv6_cidr_block_association.chosen.ipv6_cidr_block
}

output "named_block" {
  value = aws_vpc_ipv6_cidr_block_association.named.ipv6_cidr_block
}

output "vpc_id" {
  value = aws_vpc.main.id
}
