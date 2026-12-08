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

data "aws_sqs_queue" "events" {
  name = "tf-notify-events"
}

# A key under images/ satisfies both filters for every ObjectCreated event, so
# Amazon S3 refuses the configuration.
resource "aws_s3_bucket_notification" "overlapping" {
  bucket = "tf-notify-source"

  queue {
    id            = "images"
    queue_arn     = data.aws_sqs_queue.events.arn
    events        = ["s3:ObjectCreated:*"]
    filter_prefix = "images/"
  }

  queue {
    id            = "jpg"
    queue_arn     = data.aws_sqs_queue.events.arn
    events        = ["s3:ObjectCreated:Put"]
    filter_suffix = ".jpg"
  }
}
