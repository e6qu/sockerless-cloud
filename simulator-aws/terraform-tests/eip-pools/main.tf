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

resource "aws_vpc_ipam_pool" "amazon" {
  address_family   = "ipv4"
  ipam_scope_id    = aws_vpc_ipam.main.public_default_scope_id
  locale           = "us-east-1"
  aws_service      = "ec2"
  public_ip_source = "amazon"
}

resource "aws_vpc_ipam_pool_cidr" "amazon" {
  ipam_pool_id   = aws_vpc_ipam_pool.amazon.id
  netmask_length = 30
}

resource "aws_eip" "amazon_owned" {
  domain       = "vpc"
  ipam_pool_id = aws_vpc_ipam_pool.amazon.id
  depends_on   = [aws_vpc_ipam_pool_cidr.amazon]
}

resource "aws_vpc_ipam_pool" "parent" {
  address_family = "ipv4"
  ipam_scope_id  = aws_vpc_ipam.main.private_default_scope_id
}

resource "aws_vpc_ipam_pool_cidr" "parent" {
  ipam_pool_id = aws_vpc_ipam_pool.parent.id
  cidr         = "10.92.0.0/16"
}

resource "aws_vpc_ipam_pool" "child" {
  address_family      = "ipv4"
  ipam_scope_id       = aws_vpc_ipam.main.private_default_scope_id
  locale              = "us-east-1"
  source_ipam_pool_id = aws_vpc_ipam_pool.parent.id
}

resource "aws_vpc_ipam_pool_cidr" "child" {
  ipam_pool_id   = aws_vpc_ipam_pool.child.id
  netmask_length = 20
  depends_on     = [aws_vpc_ipam_pool_cidr.parent]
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

resource "aws_vpc" "nat" {
  cidr_block = "10.241.0.0/16"
}

resource "aws_internet_gateway" "nat" {
  vpc_id = aws_vpc.nat.id
}

resource "aws_subnet" "nat" {
  vpc_id     = aws_vpc.nat.id
  cidr_block = "10.241.1.0/24"
}

resource "aws_nat_gateway" "chosen" {
  subnet_id     = aws_subnet.nat.id
  allocation_id = aws_eip.chosen.allocation_id
  depends_on    = [aws_internet_gateway.nat]
}

data "aws_network_interface" "nat" {
  id = aws_nat_gateway.chosen.network_interface_id
}

output "nat_interface_type" {
  value = data.aws_network_interface.nat.interface_type
}

output "nat_attachment_owner" {
  value = data.aws_network_interface.nat.attachment[0].instance_owner_id
}

output "nat_public_ip" {
  value = data.aws_network_interface.nat.association[0].public_ip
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

output "amazon_cidr" {
  value = aws_vpc_ipam_pool_cidr.amazon.cidr
}

output "amazon_owned_ip" {
  value = aws_eip.amazon_owned.public_ip
}

output "child_cidr" {
  value = aws_vpc_ipam_pool_cidr.child.cidr
}
