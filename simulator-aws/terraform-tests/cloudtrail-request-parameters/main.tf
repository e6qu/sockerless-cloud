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
    efs        = var.endpoint
    iam        = var.endpoint
    logs       = var.endpoint
    route53    = var.endpoint
    ssm        = var.endpoint
    sts        = var.endpoint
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

resource "aws_iam_user" "auditor" {
  name = "tf-cloudtrail-auditor"
}

resource "aws_iam_group" "auditors" {
  name = "tf-cloudtrail-auditors"
}

resource "aws_iam_user_group_membership" "auditor" {
  user   = aws_iam_user.auditor.name
  groups = [aws_iam_group.auditors.name]
}

resource "aws_efs_file_system" "trail" {
  creation_token = "tf-cloudtrail-request-parameters"
  tags = {
    Team = "storage"
  }
}

output "file_system_token" {
  value = aws_efs_file_system.trail.creation_token
}

output "file_system_id" {
  value = aws_efs_file_system.trail.id
}

output "user_name" {
  value = aws_iam_user.auditor.name
}

output "group_name" {
  value = aws_iam_group.auditors.name
}

output "parameter_name" {
  value = aws_ssm_parameter.secret.name
}

output "log_group" {
  value = aws_cloudwatch_log_group.tagged.name
}

resource "aws_route53_zone" "trail" {
  name = "tf-cloudtrail-request-parameters.example.com"
}

resource "aws_route53_record" "trail" {
  zone_id = aws_route53_zone.trail.zone_id
  name    = "prod.tf-cloudtrail-request-parameters.example.com"
  type    = "A"
  ttl     = 300
  records = ["192.0.1.1"]
}

output "zone_id" {
  value = aws_route53_zone.trail.zone_id
}

resource "aws_cloudfront_distribution" "trail" {
  enabled = false # CloudFront deletes only a disabled distribution.
  comment = "kept out of the trail"

  origin {
    domain_name = "tf-cloudtrail.example.com"
    origin_id   = "tf-cloudtrail-origin"

    custom_origin_config {
      http_port              = 80
      https_port             = 443
      origin_protocol_policy = "https-only"
      origin_ssl_protocols   = ["TLSv1.2"]
    }
  }

  default_cache_behavior {
    target_origin_id       = "tf-cloudtrail-origin"
    viewer_protocol_policy = "redirect-to-https"
    allowed_methods        = ["GET", "HEAD"]
    cached_methods         = ["GET", "HEAD"]

    forwarded_values {
      query_string = false
      cookies {
        forward = "none"
      }
    }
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

output "distribution_id" {
  value = aws_cloudfront_distribution.trail.id
}

output "distribution_arn" {
  value = aws_cloudfront_distribution.trail.arn
}
