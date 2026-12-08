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
    ec2 = var.endpoint
    iam = var.endpoint
    s3  = var.endpoint
  }
}

resource "aws_s3_bucket" "images" {
  bucket        = "tf-vmimport-images"
  force_destroy = true
}

resource "aws_s3_object" "disk" {
  bucket  = aws_s3_bucket.images.id
  key     = "disk.raw"
  content = join("", [for i in range(256) : "sockerless-disk-"])
}

# The service role required-permissions describes: VM Import/Export assumes it
# as vmie.amazonaws.com with the external ID vmimport.
resource "aws_iam_role" "vmimport" {
  name = "tf-vmimport"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "vmie.amazonaws.com" }
      Action    = "sts:AssumeRole"
      Condition = { StringEquals = { "sts:Externalid" = "vmimport" } }
    }]
  })
}

resource "aws_iam_role_policy" "vmimport" {
  role = aws_iam_role.vmimport.id
  name = "read-disk-images"
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["s3:GetBucketLocation", "s3:GetObject", "s3:ListBucket"]
      Resource = [aws_s3_bucket.images.arn, "${aws_s3_bucket.images.arn}/*"]
    }]
  })
}

resource "aws_ebs_snapshot_import" "disk" {
  role_name = aws_iam_role.vmimport.name

  disk_container {
    format = "RAW"
    user_bucket {
      s3_bucket = aws_s3_bucket.images.id
      s3_key    = aws_s3_object.disk.key
    }
  }

  depends_on = [aws_iam_role_policy.vmimport]
}

output "snapshot_id" {
  value = aws_ebs_snapshot_import.disk.id
}

output "volume_size" {
  value = tostring(aws_ebs_snapshot_import.disk.volume_size)
}
