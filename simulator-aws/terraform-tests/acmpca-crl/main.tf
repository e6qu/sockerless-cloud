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
    acmpca = var.endpoint
    s3     = var.endpoint
  }
}

resource "aws_s3_bucket" "crl" {
  bucket        = "tf-acmpca-crl"
  force_destroy = true
}

# AWS Private CA writes the CRL as acm-pca.amazonaws.com; the bucket admits it
# for CAs of this account.
resource "aws_s3_bucket_policy" "crl" {
  bucket = aws_s3_bucket.crl.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "acm-pca.amazonaws.com" }
      Action    = ["s3:PutObject", "s3:PutObjectAcl", "s3:GetBucketAcl", "s3:GetBucketLocation"]
      Resource  = [aws_s3_bucket.crl.arn, "${aws_s3_bucket.crl.arn}/*"]
      Condition = { StringEquals = { "aws:SourceAccount" = "123456789012" } }
    }]
  })
}

resource "aws_acmpca_certificate_authority" "root" {
  type                            = "ROOT"
  permanent_deletion_time_in_days = 7

  certificate_authority_configuration {
    key_algorithm     = "RSA_2048"
    signing_algorithm = "SHA256WITHRSA"

    subject {
      common_name = "Terraform CRL Root"
    }
  }

  revocation_configuration {
    crl_configuration {
      enabled            = true
      expiration_in_days = 7
      s3_bucket_name     = aws_s3_bucket.crl.id
      s3_object_acl      = "BUCKET_OWNER_FULL_CONTROL"
    }
  }

  depends_on = [aws_s3_bucket_policy.crl]
}

resource "aws_acmpca_certificate" "root" {
  certificate_authority_arn   = aws_acmpca_certificate_authority.root.arn
  certificate_signing_request = aws_acmpca_certificate_authority.root.certificate_signing_request
  signing_algorithm           = "SHA256WITHRSA"
  template_arn                = "arn:aws:acm-pca:::template/RootCACertificate/V1"

  validity {
    type  = "YEARS"
    value = 10
  }
}

resource "aws_acmpca_certificate_authority_certificate" "root" {
  certificate_authority_arn = aws_acmpca_certificate_authority.root.arn
  certificate               = aws_acmpca_certificate.root.certificate
  certificate_chain         = aws_acmpca_certificate.root.certificate_chain
}

data "aws_acmpca_certificate_authority" "root" {
  arn        = aws_acmpca_certificate_authority.root.arn
  depends_on = [aws_acmpca_certificate_authority_certificate.root]
}

# Activation publishes the CA's first CRL to crl/<CA-ID>.crl.
data "aws_s3_object" "crl" {
  bucket     = aws_s3_bucket.crl.id
  key        = "crl/${element(split("/", aws_acmpca_certificate_authority.root.arn), 1)}.crl"
  depends_on = [aws_acmpca_certificate_authority_certificate.root]
}

output "crl_content_type" {
  value = data.aws_s3_object.crl.content_type
}

output "status" {
  value = data.aws_acmpca_certificate_authority.root.status
}

output "crl_bucket" {
  value = data.aws_acmpca_certificate_authority.root.revocation_configuration[0].crl_configuration[0].s3_bucket_name
}

output "crl_object_acl" {
  value = data.aws_acmpca_certificate_authority.root.revocation_configuration[0].crl_configuration[0].s3_object_acl
}
