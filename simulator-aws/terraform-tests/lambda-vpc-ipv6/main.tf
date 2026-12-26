terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.75.0"
    }
  }
}

variable "lambda_architecture" {
  type = string
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_requesting_account_id  = true
}

resource "aws_vpc" "this" {
  cidr_block                       = "10.231.0.0/16"
  assign_generated_ipv6_cidr_block = true
}

resource "aws_subnet" "this" {
  vpc_id          = aws_vpc.this.id
  cidr_block      = "10.231.1.0/24"
  ipv6_cidr_block = cidrsubnet(aws_vpc.this.ipv6_cidr_block, 8, 1)
}

resource "aws_security_group" "this" {
  name   = "tf-lambda-vpc-ipv6"
  vpc_id = aws_vpc.this.id
}

resource "aws_iam_role" "function" {
  name = "tf-lambda-vpc-ipv6"

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "lambda.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_lambda_function" "this" {
  function_name = "tf-lambda-vpc-ipv6"
  role          = aws_iam_role.function.arn
  package_type  = "Image"
  image_uri     = "123456789012.dkr.ecr.us-east-1.amazonaws.com/sockerless-lambda-runtime-handler:aws-terraform"
  architectures = [var.lambda_architecture]

  vpc_config {
    subnet_ids                  = [aws_subnet.this.id]
    security_group_ids          = [aws_security_group.this.id]
    ipv6_allowed_for_dual_stack = true
  }
}

output "ipv6_allowed_for_dual_stack" {
  value = tostring(aws_lambda_function.this.vpc_config[0].ipv6_allowed_for_dual_stack)
}

output "vpc_id" {
  value = aws_lambda_function.this.vpc_config[0].vpc_id
}

output "expected_vpc_id" {
  value = aws_vpc.this.id
}
