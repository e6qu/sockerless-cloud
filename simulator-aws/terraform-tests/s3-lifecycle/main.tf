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
    s3  = var.endpoint
    sqs = var.endpoint
  }
}

resource "aws_s3_bucket" "logs" {
  bucket = "tf-lifecycle-logs"
}

resource "aws_sqs_queue" "events" {
  name = "tf-lifecycle-events"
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
      Condition = { ArnLike = { "aws:SourceArn" = aws_s3_bucket.logs.arn } }
    }]
  })
}

resource "aws_s3_bucket_notification" "logs" {
  bucket = aws_s3_bucket.logs.id

  queue {
    queue_arn = aws_sqs_queue.events.arn
    events    = ["s3:LifecycleExpiration:*", "s3:LifecycleTransition"]
  }

  depends_on = [aws_sqs_queue_policy.events]
}

resource "aws_s3_object" "stale" {
  bucket  = aws_s3_bucket.logs.id
  key     = "stale/app.log"
  content = "stale"
}

resource "aws_s3_object" "archive" {
  bucket  = aws_s3_bucket.logs.id
  key     = "archive/app.log"
  content = "archive"
}

# The rules' dates have passed, so S3 Lifecycle acts on the objects above as
# soon as the configuration is written.
resource "aws_s3_bucket_lifecycle_configuration" "logs" {
  bucket = aws_s3_bucket.logs.id

  rule {
    id     = "expire-stale"
    status = "Enabled"
    filter {
      prefix = "stale/"
    }
    expiration {
      date = "2024-01-01T00:00:00Z"
    }
  }

  rule {
    id     = "archive"
    status = "Enabled"
    filter {
      and {
        prefix                   = "archive/"
        object_size_greater_than = 0
      }
    }
    transition {
      date          = "2024-01-01T00:00:00Z"
      storage_class = "DEEP_ARCHIVE"
    }
  }

  rule {
    id     = "expire-recent"
    status = "Enabled"
    filter {
      prefix = "recent/"
    }
    expiration {
      days = 30
    }
  }

  depends_on = [aws_s3_bucket_notification.logs, aws_s3_object.stale, aws_s3_object.archive]
}

resource "aws_s3_object" "recent" {
  bucket     = aws_s3_bucket.logs.id
  key        = "recent/app.log"
  content    = "recent"
  depends_on = [aws_s3_bucket_lifecycle_configuration.logs]
}

data "aws_s3_object" "recent" {
  bucket = aws_s3_bucket.logs.id
  key    = aws_s3_object.recent.key
}

output "recent_expiration" {
  value = data.aws_s3_object.recent.expiration
}

output "queue_url" {
  value = aws_sqs_queue.events.url
}
