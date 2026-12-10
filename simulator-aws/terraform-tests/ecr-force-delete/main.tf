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

resource "aws_ecr_repository" "forced" {
  name         = "tf-ecr-forced"
  force_delete = true
}

resource "aws_ecr_repository" "guarded" {
  name = "tf-ecr-guarded"
}
