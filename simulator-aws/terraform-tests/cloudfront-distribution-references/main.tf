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

variable "cache_policy_id" {
  type    = string
  default = ""
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_requesting_account_id  = true

  endpoints {
    cloudfront = var.endpoint
  }
}

data "aws_cloudfront_cache_policy" "optimized" {
  name = "Managed-CachingOptimized"
}

data "aws_cloudfront_origin_request_policy" "cors_s3" {
  name = "Managed-CORS-S3Origin"
}

data "aws_cloudfront_response_headers_policy" "simple_cors" {
  name = "Managed-SimpleCORS"
}

resource "aws_cloudfront_public_key" "signer" {
  name        = "tf-refs-signer"
  encoded_key = <<-EOT
    -----BEGIN PUBLIC KEY-----
    MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAxbqo9y9/bascHH7yEwaz
    10uS57NvaJEPNyYIUSvaogGvbk3DrAriF08j0GQufRnMxCc/4JkRyChwJWdL3XWj
    +me+q2D6zWBXrj/6ZpEHjf0hcKjrtHLOZCUJzezbBBxy/m53FSe4m2WG/ipDDDLf
    BB2aUJgNk9/869XYRS/qfKcvVTTsWNhusa76Pdw73VWTdIs75yI+9IFWK+2zFa0K
    bYaGNskjeNHY6Fu0Q14GtpZbZSfmE0jYTxoqUrJSIrQ5EIbgui0qfz/tDbvcNGfM
    MGo8rZptjKnypQKbMaRbotOVjprnGjG7iKi9zXWbICU0XjR9dVKKztjxR3N3NdPF
    KwIDAQAB
    -----END PUBLIC KEY-----
  EOT
}

resource "aws_cloudfront_key_group" "signers" {
  name  = "tf-refs-signers"
  items = [aws_cloudfront_public_key.signer.id]
}

resource "aws_cloudfront_distribution" "refs" {
  enabled = false # CloudFront deletes only a disabled distribution.
  comment = "tf distribution references"

  origin {
    domain_name = "tf-refs.example.com"
    origin_id   = "tf-refs-origin"

    custom_origin_config {
      http_port              = 80
      https_port             = 443
      origin_protocol_policy = "https-only"
      origin_ssl_protocols   = ["TLSv1.2"]
    }
  }

  default_cache_behavior {
    target_origin_id           = "tf-refs-origin"
    viewer_protocol_policy     = "redirect-to-https"
    allowed_methods            = ["GET", "HEAD"]
    cached_methods             = ["GET", "HEAD"]
    cache_policy_id            = var.cache_policy_id != "" ? var.cache_policy_id : data.aws_cloudfront_cache_policy.optimized.id
    origin_request_policy_id   = data.aws_cloudfront_origin_request_policy.cors_s3.id
    response_headers_policy_id = data.aws_cloudfront_response_headers_policy.simple_cors.id
    trusted_key_groups         = [aws_cloudfront_key_group.signers.id]
  }

  restrictions {
    geo_restriction {
      restriction_type = "none"
    }
  }

  viewer_certificate {
    cloudfront_default_certificate = true
  }
}

output "cache_policy_id" {
  value = aws_cloudfront_distribution.refs.default_cache_behavior[0].cache_policy_id
}

output "trusted_key_groups" {
  value = aws_cloudfront_distribution.refs.default_cache_behavior[0].trusted_key_groups
}
