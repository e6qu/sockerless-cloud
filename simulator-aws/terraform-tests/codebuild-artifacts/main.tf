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
    codebuild = var.endpoint
    iam       = var.endpoint
    kms       = var.endpoint
    s3        = var.endpoint
    sts       = var.endpoint
  }
}

# force_destroy empties the bucket of the build's artifact before deleting it.
resource "aws_s3_bucket" "artifacts" {
  bucket        = "tf-codebuild-artifacts"
  force_destroy = true
}

resource "aws_iam_role" "build" {
  name = "tf-codebuild-artifacts-role"

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "codebuild.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_kms_key" "artifacts" {
  description             = "tf-codebuild-artifacts"
  deletion_window_in_days = 7
}

# CodeBuild uploads the artifacts as the project's service role, which
# generates their data keys under the project's encryption key.
resource "aws_iam_role_policy" "upload" {
  name = "upload-artifacts"
  role = aws_iam_role.build.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect   = "Allow"
        Action   = "s3:PutObject"
        Resource = "${aws_s3_bucket.artifacts.arn}/*"
      },
      {
        Effect   = "Allow"
        Action   = "kms:GenerateDataKey"
        Resource = aws_kms_key.artifacts.arn
      },
    ]
  })
}

resource "aws_codebuild_project" "artifacts" {
  name           = "tf-codebuild-artifacts"
  service_role   = aws_iam_role.build.arn
  encryption_key = aws_kms_key.artifacts.arn

  source {
    type      = "NO_SOURCE"
    buildspec = "version: 0.2\nphases:\n  build:\n    commands:\n      - mkdir -p target\n      - printf release > target/app.jar\nartifacts:\n  files:\n    - target/app.jar\n  discard-paths: yes\n  secondary-artifacts:\n    plain:\n      files:\n        - target/app.jar\n      discard-paths: yes\n"
  }

  artifacts {
    type           = "S3"
    location       = aws_s3_bucket.artifacts.bucket
    path           = "releases"
    namespace_type = "BUILD_ID"
    name           = "app.zip"
    packaging      = "ZIP"
  }

  secondary_artifacts {
    type                = "S3"
    location            = aws_s3_bucket.artifacts.bucket
    name                = "plain"
    artifact_identifier = "plain"
    encryption_disabled = true
  }

  environment {
    type         = "LINUX_CONTAINER"
    image        = "mirror.gcr.io/library/alpine:3.21"
    compute_type = "BUILD_GENERAL1_SMALL"
  }

  depends_on = [aws_iam_role_policy.upload]
}

output "project_name" {
  value = aws_codebuild_project.artifacts.name
}
output "artifacts_packaging" {
  value = aws_codebuild_project.artifacts.artifacts[0].packaging
}
output "artifacts_namespace_type" {
  value = aws_codebuild_project.artifacts.artifacts[0].namespace_type
}
output "encryption_key" {
  value = aws_kms_key.artifacts.arn
}
