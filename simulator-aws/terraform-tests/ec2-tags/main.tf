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
    ec2 = var.endpoint
  }
}

resource "aws_vpc" "tagged" {
  cidr_block = "10.216.0.0/16"
  tags       = var.tags
}

resource "aws_subnet" "tagged" {
  vpc_id     = aws_vpc.tagged.id
  cidr_block = "10.216.1.0/24"
  tags       = var.tags
}

resource "aws_security_group" "tagged" {
  name   = "tf-ec2-tags"
  vpc_id = aws_vpc.tagged.id
  tags   = var.tags
}

output "tags" {
  value = {
    vpc            = aws_vpc.tagged.tags_all
    subnet         = aws_subnet.tagged.tags_all
    security_group = aws_security_group.tagged.tags_all
  }
}
