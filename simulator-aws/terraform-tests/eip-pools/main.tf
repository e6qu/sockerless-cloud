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
    ec2 = var.endpoint
  }
}

resource "aws_vpc_ipam" "main" {
  operating_regions {
    region_name = "us-east-1"
  }
}

resource "aws_vpc_ipam_pool" "public" {
  address_family   = "ipv4"
  ipam_scope_id    = aws_vpc_ipam.main.public_default_scope_id
  locale           = "us-east-1"
  aws_service      = "ec2"
  public_ip_source = "byoip"
}

resource "aws_vpc_ipam_pool_cidr" "public" {
  ipam_pool_id = aws_vpc_ipam_pool.public.id
  cidr         = "198.18.44.0/29"
}

resource "aws_eip" "sequential" {
  domain       = "vpc"
  ipam_pool_id = aws_vpc_ipam_pool.public.id
  depends_on   = [aws_vpc_ipam_pool_cidr.public]
}

resource "aws_eip" "chosen" {
  domain       = "vpc"
  ipam_pool_id = aws_vpc_ipam_pool.public.id
  address      = "198.18.44.5"
  depends_on   = [aws_vpc_ipam_pool_cidr.public]
}

resource "aws_eip_domain_name" "sequential" {
  allocation_id = aws_eip.sequential.allocation_id
  domain_name   = "mail.example.com"
}

output "ptr_record" {
  value = aws_eip_domain_name.sequential.ptr_record
}

output "sequential_ip" {
  value = aws_eip.sequential.public_ip
}

output "sequential_pool" {
  value = aws_eip.sequential.public_ipv4_pool
}

output "chosen_ip" {
  value = aws_eip.chosen.public_ip
}

output "pool_id" {
  value = aws_vpc_ipam_pool.public.id
}
