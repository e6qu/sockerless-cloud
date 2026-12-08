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
    eventbridge = var.endpoint
    iam         = var.endpoint
    s3          = var.endpoint
    sqs         = var.endpoint
  }
}

resource "aws_s3_bucket" "source" {
  bucket        = "tf-notify-source"
  force_destroy = true
}

resource "aws_s3_bucket" "destination" {
  bucket        = "tf-notify-destination"
  force_destroy = true
}

resource "aws_s3_bucket_versioning" "source" {
  bucket = aws_s3_bucket.source.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_versioning" "destination" {
  bucket = aws_s3_bucket.destination.id
  versioning_configuration {
    status = "Enabled"
  }
}

# The role may read the source but not replicate into the destination, so
# every replication fails with DstPutObjectNotPermitted.
resource "aws_iam_role" "replication" {
  name = "tf-notify-replication"
  assume_role_policy = jsonencode({
    Version   = "2012-10-17"
    Statement = [{ Effect = "Allow", Principal = { Service = "s3.amazonaws.com" }, Action = "sts:AssumeRole" }]
  })
}

resource "aws_iam_role_policy" "replication" {
  role = aws_iam_role.replication.id
  name = "replication"
  policy = jsonencode({
    Version   = "2012-10-17"
    Statement = [{ Effect = "Allow", Action = ["s3:GetObjectVersionForReplication", "s3:GetObjectVersionAcl"], Resource = "*" }]
  })
}

resource "aws_s3_bucket_replication_configuration" "source" {
  bucket = aws_s3_bucket.source.id
  role   = aws_iam_role.replication.arn

  rule {
    id       = "metered"
    priority = 1
    status   = "Enabled"
    filter {}
    delete_marker_replication {
      status = "Disabled"
    }
    destination {
      bucket = aws_s3_bucket.destination.arn
      metrics {
        status = "Enabled"
      }
    }
  }

  depends_on = [aws_s3_bucket_versioning.source, aws_s3_bucket_versioning.destination]
}

resource "aws_sqs_queue" "events" {
  name = "tf-notify-events"
}

resource "aws_sqs_queue_policy" "events" {
  queue_url = aws_sqs_queue.events.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "s3.amazonaws.com" }
      Action    = "sqs:SendMessage"
      Resource  = aws_sqs_queue.events.arn
      Condition = { ArnLike = { "aws:SourceArn" = aws_s3_bucket.source.arn } }
    }]
  })
}

resource "aws_s3_bucket_notification" "source" {
  bucket      = aws_s3_bucket.source.id
  eventbridge = true

  queue {
    queue_arn     = aws_sqs_queue.events.arn
    events        = ["s3:ObjectCreated:Copy"]
    filter_prefix = "in/"
  }

  queue {
    id            = "tagging"
    queue_arn     = aws_sqs_queue.events.arn
    events        = ["s3:ObjectTagging:*", "s3:MultipartUpload:Aborted"]
    filter_prefix = "tagged/"
  }

  queue {
    id        = "replication-failures"
    queue_arn = aws_sqs_queue.events.arn
    events    = ["s3:Replication:OperationFailedReplication"]
  }

  depends_on = [aws_sqs_queue_policy.events]
}

resource "aws_cloudwatch_event_rule" "s3" {
  name = "tf-notify-s3-events"
  event_pattern = jsonencode({
    source = ["aws.s3"]
    detail = { bucket = { name = [aws_s3_bucket.source.id] } }
  })
}

resource "aws_sqs_queue" "bus" {
  name = "tf-notify-bus-events"
}

resource "aws_sqs_queue_policy" "bus" {
  queue_url = aws_sqs_queue.bus.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "events.amazonaws.com" }
      Action    = "sqs:SendMessage"
      Resource  = aws_sqs_queue.bus.arn
      Condition = { ArnEquals = { "aws:SourceArn" = aws_cloudwatch_event_rule.s3.arn } }
    }]
  })
}

resource "aws_cloudwatch_event_target" "s3" {
  rule = aws_cloudwatch_event_rule.s3.name
  arn  = aws_sqs_queue.bus.arn

  depends_on = [aws_sqs_queue_policy.bus]
}

output "bus_queue_url" {
  value = aws_sqs_queue.bus.id
}

output "queue_url" {
  value = aws_sqs_queue.events.id
}

output "assigned_id" {
  value = aws_s3_bucket_notification.source.queue[0].id
}
