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
    logs = var.endpoint
    ssm  = var.endpoint
    sts  = var.endpoint
  }
}

resource "aws_ssm_parameter" "secret" {
  name  = "/tf/cloudtrail/request-parameters"
  type  = "String"
  value = "kept-out-of-the-trail"
}

resource "aws_cloudwatch_log_group" "tagged" {
  name = "tf-cloudtrail-request-parameters"
  tags = {
    "Cost-Center" = "trail"
  }
}

output "parameter_name" {
  value = aws_ssm_parameter.secret.name
}

output "log_group" {
  value = aws_cloudwatch_log_group.tagged.name
}
