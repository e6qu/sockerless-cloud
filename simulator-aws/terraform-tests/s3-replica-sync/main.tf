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
    iam = var.endpoint
    s3  = var.endpoint
    sts = var.endpoint
  }
}

locals {
  buckets = {
    east = "tf-replica-sync-east"
    west = "tf-replica-sync-west"
  }
  peer = {
    east = "west"
    west = "east"
  }
}

resource "aws_s3_bucket" "this" {
  for_each = local.buckets
  bucket   = each.value
}

resource "aws_s3_bucket_versioning" "this" {
  for_each = local.buckets
  bucket   = aws_s3_bucket.this[each.key].id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_iam_role" "replication" {
  name = "tf-replica-sync"
  assume_role_policy = jsonencode({
    Version   = "2012-10-17"
    Statement = [{ Effect = "Allow", Principal = { Service = "s3.amazonaws.com" }, Action = "sts:AssumeRole" }]
  })
}

resource "aws_iam_role_policy" "replication" {
  role = aws_iam_role.replication.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect = "Allow"
      Action = [
        "s3:GetObjectVersionForReplication", "s3:GetObjectVersionAcl", "s3:GetObjectVersionTagging",
        "s3:ReplicateObject", "s3:ReplicateTags", "s3:ObjectOwnerOverrideToBucketOwner",
      ]
      Resource = "*"
    }]
  })
}

resource "aws_s3_bucket_replication_configuration" "this" {
  for_each = local.buckets
  bucket   = aws_s3_bucket.this[each.key].id
  role     = aws_iam_role.replication.arn

  rule {
    id       = "sync"
    priority = 1
    status   = "Enabled"
    filter {}
    delete_marker_replication {
      status = "Disabled"
    }
    source_selection_criteria {
      replica_modifications {
        status = "Enabled"
      }
    }
    destination {
      bucket = aws_s3_bucket.this[local.peer[each.key]].arn
    }
  }

  depends_on = [aws_s3_bucket_versioning.this, aws_iam_role_policy.replication]
}

data "aws_caller_identity" "current" {}

locals {
  owner_buckets = {
    source = "tf-replica-owner-source"
    dest   = "tf-replica-owner-dest"
  }
}

resource "aws_s3_bucket" "owner" {
  for_each = local.owner_buckets
  bucket   = each.value
}

resource "aws_s3_bucket_ownership_controls" "owner" {
  for_each = local.owner_buckets
  bucket   = aws_s3_bucket.owner[each.key].id
  rule {
    object_ownership = "BucketOwnerPreferred"
  }
}

resource "aws_s3_bucket_public_access_block" "owner" {
  for_each = local.owner_buckets
  bucket   = aws_s3_bucket.owner[each.key].id
}

resource "aws_s3_bucket_versioning" "owner" {
  for_each = local.owner_buckets
  bucket   = aws_s3_bucket.owner[each.key].id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_replication_configuration" "owner" {
  bucket = aws_s3_bucket.owner["source"].id
  role   = aws_iam_role.replication.arn

  rule {
    id       = "owner"
    priority = 1
    status   = "Enabled"
    filter {}
    delete_marker_replication {
      status = "Disabled"
    }
    destination {
      bucket  = aws_s3_bucket.owner["dest"].arn
      account = data.aws_caller_identity.current.account_id
      access_control_translation {
        owner = "Destination"
      }
    }
  }

  depends_on = [aws_s3_bucket_versioning.owner, aws_iam_role_policy.replication]
}
