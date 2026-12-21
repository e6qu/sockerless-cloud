terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.75.0"
    }
  }
}

variable "access_key" {
  type = string
}

variable "secret_key" {
  type      = string
  sensitive = true
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = var.access_key
  secret_key                  = var.secret_key
  skip_credentials_validation = true
  skip_requesting_account_id  = true
}

resource "aws_apigatewayv2_api" "logged" {
  name          = "tf-v2-gateway-only"
  protocol_type = "HTTP"
}

resource "aws_apigatewayv2_stage" "logged" {
  api_id = aws_apigatewayv2_api.logged.id
  name   = "logged"
  access_log_settings {
    destination_arn = "arn:aws:logs:us-east-1:123456789012:log-group:/tf/v2-gateway-only"
    format          = jsonencode({ requestId = "$context.requestId" })
  }
}
