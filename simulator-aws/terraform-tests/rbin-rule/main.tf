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

variable "retention_days" {
  type    = number
  default = 7
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true

  endpoints {
    rbin = var.endpoint
    sts  = var.endpoint
  }
}

# The provider composes the rule's ARN from the caller's account, so it asks
# AWS STS for it.
resource "aws_rbin_rule" "tagged_snapshots" {
  description   = "Retain production snapshots"
  resource_type = "EBS_SNAPSHOT"

  resource_tags {
    resource_tag_key   = "purpose"
    resource_tag_value = "production"
  }

  retention_period {
    retention_period_value = var.retention_days
    retention_period_unit  = "DAYS"
  }

  tags = {
    team = "storage"
  }
}

resource "aws_rbin_rule" "region_volumes" {
  description   = "Retain every volume but scratch ones"
  resource_type = "EBS_VOLUME"

  exclude_resource_tags {
    resource_tag_key   = "scratch"
    resource_tag_value = "true"
  }

  retention_period {
    retention_period_value = 1
    retention_period_unit  = "DAYS"
  }
}

output "tagged_arn" {
  value = aws_rbin_rule.tagged_snapshots.arn
}

output "tagged_status" {
  value = aws_rbin_rule.tagged_snapshots.status
}

output "tagged_retention" {
  value = tostring(one(aws_rbin_rule.tagged_snapshots.retention_period).retention_period_value)
}

output "region_lock_state" {
  value = aws_rbin_rule.region_volumes.lock_state
}
