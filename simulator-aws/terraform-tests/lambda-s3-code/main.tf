terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.75.0"
    }
    archive = {
      source  = "hashicorp/archive"
      version = "2.8.1"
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
    iam    = var.endpoint
    lambda = var.endpoint
    s3     = var.endpoint
  }
}

data "archive_file" "code" {
  type        = "zip"
  output_path = "${path.module}/.terraform/function.zip"

  source {
    filename = "index.js"
    content  = "exports.handler = async () => \"copied\";"
  }
}

resource "aws_s3_bucket" "code" {
  bucket        = "tf-lambda-s3-code"
  force_destroy = true
}

resource "aws_s3_bucket_versioning" "code" {
  bucket = aws_s3_bucket.code.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_object" "code" {
  bucket     = aws_s3_bucket.code.id
  key        = "function.zip"
  source     = data.archive_file.code.output_path
  etag       = data.archive_file.code.output_md5
  depends_on = [aws_s3_bucket_versioning.code]
}

resource "aws_iam_role" "function" {
  name = "tf-lambda-s3-code"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "lambda.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_lambda_function" "from_s3" {
  function_name     = "tf-lambda-s3-code"
  role              = aws_iam_role.function.arn
  runtime           = "nodejs20.x"
  handler           = "index.handler"
  s3_bucket         = aws_s3_object.code.bucket
  s3_key            = aws_s3_object.code.key
  s3_object_version = aws_s3_object.code.version_id
  source_code_hash  = data.archive_file.code.output_base64sha256
}

output "bucket" {
  value = aws_s3_bucket.code.id
}

output "function_name" {
  value = aws_lambda_function.from_s3.function_name
}

output "code_sha256" {
  value = aws_lambda_function.from_s3.code_sha256
}

output "archive_sha256" {
  value = data.archive_file.code.output_base64sha256
}

output "archive_path" {
  value = data.archive_file.code.output_path
}
