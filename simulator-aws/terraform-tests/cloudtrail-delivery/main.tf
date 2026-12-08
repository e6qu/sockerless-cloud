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

variable "enable_logging" {
  type    = bool
  default = true
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_requesting_account_id  = true

  endpoints {
    cloudtrail = var.endpoint
    iam        = var.endpoint
    logs       = var.endpoint
    s3         = var.endpoint
    sns        = var.endpoint
    sqs        = var.endpoint
  }
}

locals {
  account   = "123456789012"
  trail_arn = "arn:aws:cloudtrail:us-east-1:${local.account}:trail/tf-delivery-trail"
}

resource "aws_s3_bucket" "logs" {
  bucket        = "tf-cloudtrail-delivery"
  force_destroy = true
}

# The bucket policy cloudtrail-s3-bucket-policy gives a trail's bucket.
resource "aws_s3_bucket_policy" "logs" {
  bucket = aws_s3_bucket.logs.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "AWSCloudTrailAclCheck20150319"
      Effect    = "Allow"
      Principal = { Service = "cloudtrail.amazonaws.com" }
      Action    = "s3:GetBucketAcl"
      Resource  = aws_s3_bucket.logs.arn
      Condition = { StringEquals = { "aws:SourceArn" = local.trail_arn } }
      }, {
      Sid       = "AWSCloudTrailWrite20150319"
      Effect    = "Allow"
      Principal = { Service = "cloudtrail.amazonaws.com" }
      Action    = "s3:PutObject"
      Resource  = "${aws_s3_bucket.logs.arn}/AWSLogs/${local.account}/*"
      Condition = { StringEquals = { "s3:x-amz-acl" = "bucket-owner-full-control", "aws:SourceArn" = local.trail_arn } }
    }]
  })
}

resource "aws_sns_topic" "deliveries" {
  name = "tf-cloudtrail-deliveries"
}

# The topic policy cloudtrail-sns-topic-policy gives the trail's topic.
resource "aws_sns_topic_policy" "deliveries" {
  arn = aws_sns_topic.deliveries.arn
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid       = "AWSCloudTrailSNSPolicy20131101"
      Effect    = "Allow"
      Principal = { Service = "cloudtrail.amazonaws.com" }
      Action    = "SNS:Publish"
      Resource  = aws_sns_topic.deliveries.arn
      Condition = { StringEquals = { "aws:SourceArn" = local.trail_arn } }
    }]
  })
}

resource "aws_sqs_queue" "deliveries" {
  name = "tf-cloudtrail-deliveries"
}

resource "aws_sqs_queue_policy" "deliveries" {
  queue_url = aws_sqs_queue.deliveries.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "sns.amazonaws.com" }
      Action    = "sqs:SendMessage"
      Resource  = aws_sqs_queue.deliveries.arn
      Condition = { ArnEquals = { "aws:SourceArn" = aws_sns_topic.deliveries.arn } }
    }]
  })
}

resource "aws_sns_topic_subscription" "deliveries" {
  topic_arn            = aws_sns_topic.deliveries.arn
  protocol             = "sqs"
  endpoint             = aws_sqs_queue.deliveries.arn
  raw_message_delivery = true
  depends_on           = [aws_sqs_queue_policy.deliveries]
}

resource "aws_cloudwatch_log_group" "trail" {
  name = "tf-cloudtrail-delivery"
}

resource "aws_iam_role" "trail_logs" {
  name = "tf-cloudtrail-logs"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "cloudtrail.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

# The role policy cloudtrail-cloudwatch-logs-role-policy gives.
resource "aws_iam_role_policy" "trail_logs" {
  name = "cloudtrail-logs"
  role = aws_iam_role.trail_logs.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid      = "AWSCloudTrailCreateLogStream2014110"
      Effect   = "Allow"
      Action   = ["logs:CreateLogStream"]
      Resource = ["${aws_cloudwatch_log_group.trail.arn}:log-stream:${local.account}_CloudTrail_us-east-1*"]
      }, {
      Sid      = "AWSCloudTrailPutLogEvents20141101"
      Effect   = "Allow"
      Action   = ["logs:PutLogEvents"]
      Resource = ["${aws_cloudwatch_log_group.trail.arn}:log-stream:${local.account}_CloudTrail_us-east-1*"]
    }]
  })
}

resource "aws_cloudtrail" "delivery" {
  name                       = "tf-delivery-trail"
  s3_bucket_name             = aws_s3_bucket.logs.id
  sns_topic_name             = aws_sns_topic.deliveries.arn
  cloud_watch_logs_group_arn = "${aws_cloudwatch_log_group.trail.arn}:*"
  cloud_watch_logs_role_arn  = aws_iam_role.trail_logs.arn
  enable_logging             = var.enable_logging
  enable_log_file_validation = true

  include_global_service_events = false

  depends_on = [aws_s3_bucket_policy.logs, aws_sns_topic_policy.deliveries, aws_iam_role_policy.trail_logs]
}

output "trail_arn" {
  value = aws_cloudtrail.delivery.arn
}

output "queue_url" {
  value = aws_sqs_queue.deliveries.id
}

output "bucket" {
  value = aws_s3_bucket.logs.id
}

output "log_group" {
  value = aws_cloudwatch_log_group.trail.name
}

output "sns_topic_name" {
  value = aws_cloudtrail.delivery.sns_topic_name
}
