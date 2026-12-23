terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.75.0"
    }
  }
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_requesting_account_id  = true
}

variable "ip_address_type" {
  type    = string
  default = "dualstack"
}

variable "dns_record_ip_type" {
  type    = string
  default = "ipv6"
}

resource "aws_vpc" "this" {
  cidr_block                       = "10.239.0.0/16"
  assign_generated_ipv6_cidr_block = true
}

resource "aws_subnet" "this" {
  vpc_id          = aws_vpc.this.id
  cidr_block      = "10.239.1.0/24"
  ipv6_cidr_block = cidrsubnet(aws_vpc.this.ipv6_cidr_block, 8, 1)
}

locals {
  designated_ipv6 = cidrhost(aws_subnet.this.ipv6_cidr_block, 64)
}

resource "aws_vpc_endpoint" "this" {
  vpc_id            = aws_vpc.this.id
  service_name      = "com.amazonaws.us-east-1.ecr.api"
  vpc_endpoint_type = "Interface"
  subnet_ids        = [aws_subnet.this.id]
  ip_address_type   = var.ip_address_type

  dns_options {
    dns_record_ip_type = var.dns_record_ip_type
  }

  subnet_configuration {
    subnet_id = aws_subnet.this.id
    ipv4      = "10.239.1.40"
    ipv6      = var.ip_address_type == "dualstack" ? local.designated_ipv6 : null
  }
}

data "aws_network_interface" "endpoint" {
  id = one(aws_vpc_endpoint.this.network_interface_ids)
}

output "ip_address_type" {
  value = aws_vpc_endpoint.this.ip_address_type
}

output "dns_record_ip_type" {
  value = aws_vpc_endpoint.this.dns_options[0].dns_record_ip_type
}

output "designated_ipv6" {
  value = local.designated_ipv6
}

output "interface_ipv4" {
  value = data.aws_network_interface.endpoint.private_ip
}

output "interface_ipv6" {
  value = join(",", data.aws_network_interface.endpoint.ipv6_addresses)
}
