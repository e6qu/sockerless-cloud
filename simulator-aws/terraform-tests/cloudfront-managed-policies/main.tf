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
    cloudfront = var.endpoint
  }
}

data "aws_cloudfront_cache_policy" "optimized" {
  name = "Managed-CachingOptimized"
}

data "aws_cloudfront_cache_policy" "origin_headers" {
  id = "83da9c7e-98b4-4e11-a168-04f0df8e2c65"
}

data "aws_cloudfront_origin_request_policy" "cors_s3" {
  name = "Managed-CORS-S3Origin"
}

data "aws_cloudfront_response_headers_policy" "security" {
  name = "Managed-SecurityHeadersPolicy"
}

output "optimized_id" {
  value = data.aws_cloudfront_cache_policy.optimized.id
}

output "optimized_default_ttl" {
  value = data.aws_cloudfront_cache_policy.optimized.default_ttl
}

output "origin_headers_name" {
  value = data.aws_cloudfront_cache_policy.origin_headers.name
}

output "origin_headers_cookies" {
  value = data.aws_cloudfront_cache_policy.origin_headers.parameters_in_cache_key_and_forwarded_to_origin[0].cookies_config[0].cookie_behavior
}

output "cors_s3_id" {
  value = data.aws_cloudfront_origin_request_policy.cors_s3.id
}

output "cors_s3_headers" {
  value = sort(tolist(data.aws_cloudfront_origin_request_policy.cors_s3.headers_config[0].headers[0].items))
}

output "security_id" {
  value = data.aws_cloudfront_response_headers_policy.security.id
}

output "security_frame_option" {
  value = data.aws_cloudfront_response_headers_policy.security.security_headers_config[0].frame_options[0].frame_option
}
