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

variable "force_destroy" {
  type    = bool
  default = false
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_requesting_account_id  = true

  endpoints {
    s3 = var.endpoint
  }
}

# Object Lock at creation turns versioning on with it. force_destroy deletes
# every version bypassing governance retention, lifting legal holds first.
resource "aws_s3_bucket" "locked" {
  bucket              = "tf-s3-object-lock"
  object_lock_enabled = true
  force_destroy       = true
}

resource "aws_s3_bucket_object_lock_configuration" "locked" {
  bucket = aws_s3_bucket.locked.id
  rule {
    default_retention {
      mode = "GOVERNANCE"
      days = 1
    }
  }
}

resource "aws_s3_object" "defaulted" {
  bucket        = aws_s3_bucket.locked.id
  key           = "defaulted.txt"
  content       = "takes the default retention"
  force_destroy = true

  depends_on = [aws_s3_bucket_object_lock_configuration.locked]
}

resource "aws_s3_object" "governed" {
  bucket                        = aws_s3_bucket.locked.id
  key                           = "governed.txt"
  content                       = "governance retention"
  object_lock_mode              = "GOVERNANCE"
  object_lock_retain_until_date = "2999-01-01T00:00:00Z"
  force_destroy                 = var.force_destroy
}

resource "aws_s3_object" "held" {
  bucket                        = aws_s3_bucket.locked.id
  key                           = "held.txt"
  content                       = "legal hold"
  object_lock_legal_hold_status = "ON"
  force_destroy                 = true
}

# An event hold keeps the object locked until it is released, its
# retain-until date the current time plus the hold's duration meanwhile.
resource "aws_s3_object" "event_held" {
  bucket                               = aws_s3_bucket.locked.id
  key                                  = "event-held.txt"
  content                              = "variable retention"
  object_lock_mode                     = "GOVERNANCE"
  object_lock_event_hold               = "ON"
  object_lock_event_hold_duration_days = 30
  force_destroy                        = true
}

resource "aws_s3_bucket" "event_hold_default" {
  bucket              = "tf-s3-object-lock-event-hold"
  object_lock_enabled = true
  force_destroy       = true
}

resource "aws_s3_bucket_object_lock_configuration" "event_hold_default" {
  bucket = aws_s3_bucket.event_hold_default.id
  rule {
    default_retention {
      mode = "GOVERNANCE"
      default_event_hold {
        years = 1
      }
    }
  }
}

resource "aws_s3_object" "held_by_default" {
  bucket        = aws_s3_bucket.event_hold_default.id
  key           = "held-by-default.txt"
  content       = "takes the default event hold"
  force_destroy = true

  # The bucket's default retention sets the mode HeadObject reports.
  lifecycle {
    ignore_changes = [object_lock_mode]
  }

  depends_on = [aws_s3_bucket_object_lock_configuration.event_hold_default]
}

data "aws_s3_object" "held_by_default" {
  bucket = aws_s3_bucket.event_hold_default.id
  key    = aws_s3_object.held_by_default.key
}

data "aws_s3_object" "defaulted" {
  bucket = aws_s3_bucket.locked.id
  key    = aws_s3_object.defaulted.key
}

output "defaulted_version_id" {
  value = aws_s3_object.defaulted.version_id
}

output "default_mode" {
  value = data.aws_s3_object.defaulted.object_lock_mode
}

output "default_retain_until" {
  value = data.aws_s3_object.defaulted.object_lock_retain_until_date
}

output "governed_mode" {
  value = aws_s3_object.governed.object_lock_mode
}

output "held_status" {
  value = aws_s3_object.held.object_lock_legal_hold_status
}

output "event_hold" {
  value = aws_s3_object.event_held.object_lock_event_hold
}

output "event_hold_days" {
  value = tostring(aws_s3_object.event_held.object_lock_event_hold_duration_days)
}

output "default_event_hold" {
  value = data.aws_s3_object.held_by_default.object_lock_event_hold
}

output "default_event_hold_years" {
  value = tostring(data.aws_s3_object.held_by_default.object_lock_event_hold_duration_years)
}
