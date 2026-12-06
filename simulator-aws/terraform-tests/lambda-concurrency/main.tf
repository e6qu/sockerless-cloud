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

variable "lambda_architecture" {
  type = string
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_requesting_account_id  = true

  endpoints {
    dynamodb = var.endpoint
    iam      = var.endpoint
    kinesis  = var.endpoint
    lambda   = var.endpoint
    sts      = var.endpoint
  }
}

resource "aws_iam_role" "function" {
  name = "tf-lambda-concurrency"

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "lambda.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_iam_role_policy" "stream_reader" {
  name = "tf-lambda-concurrency-stream"
  role = aws_iam_role.function.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["kinesis:GetShardIterator", "kinesis:GetRecords", "kinesis:DescribeStream", "kinesis:ListShards", "kinesis:SubscribeToShard"]
      Resource = [aws_kinesis_stream.records.arn, "${aws_kinesis_stream.records.arn}/consumer/*"]
      }, {
      Effect   = "Allow"
      Action   = ["dynamodb:DescribeStream", "dynamodb:GetShardIterator", "dynamodb:GetRecords", "dynamodb:ListStreams"]
      Resource = aws_dynamodb_table.changes.stream_arn
    }]
  })
}

resource "aws_lambda_function" "counter" {
  function_name                  = "tf-lambda-concurrency"
  role                           = aws_iam_role.function.arn
  package_type                   = "Image"
  image_uri                      = "123456789012.dkr.ecr.us-east-1.amazonaws.com/sockerless-lambda-runtime-handler:aws-terraform"
  architectures                  = [var.lambda_architecture]
  timeout                        = 30
  publish                        = true
  reserved_concurrent_executions = 2
}

resource "aws_lambda_alias" "live" {
  name             = "live"
  function_name    = aws_lambda_function.counter.function_name
  function_version = aws_lambda_function.counter.version
}

# The provider waits for READY: every provisioned execution environment
# initialised.
resource "aws_lambda_provisioned_concurrency_config" "live" {
  function_name                     = aws_lambda_function.counter.function_name
  qualifier                         = aws_lambda_alias.live.name
  provisioned_concurrent_executions = 1
}

data "aws_lambda_invocation" "warm" {
  function_name = aws_lambda_function.counter.function_name
  qualifier     = aws_lambda_alias.live.name

  input = jsonencode({
    action = "count"
  })

  depends_on = [aws_lambda_provisioned_concurrency_config.live]
}

resource "aws_kinesis_stream" "records" {
  name        = "tf-lambda-concurrency"
  shard_count = 1
}

resource "aws_lambda_event_source_mapping" "records" {
  function_name     = aws_lambda_function.counter.arn
  event_source_arn  = aws_kinesis_stream.records.arn
  starting_position = "TRIM_HORIZON"
  batch_size        = 50

  parallelization_factor     = 2
  tumbling_window_in_seconds = 30

  tags = {
    stream = "records"
  }

  depends_on = [aws_iam_role_policy.stream_reader]
}

# A second mapping reads the same stream through an enhanced fan-out consumer.
resource "aws_kinesis_stream_consumer" "fan_out" {
  name       = "tf-lambda-concurrency"
  stream_arn = aws_kinesis_stream.records.arn
}

resource "aws_lambda_event_source_mapping" "fan_out" {
  function_name     = aws_lambda_function.counter.arn
  event_source_arn  = aws_kinesis_stream_consumer.fan_out.arn
  starting_position = "LATEST"

  depends_on = [aws_iam_role_policy.stream_reader]
}

# A third mapping reads a table's item modifications from its stream.
resource "aws_dynamodb_table" "changes" {
  name             = "tf-lambda-concurrency"
  billing_mode     = "PAY_PER_REQUEST"
  hash_key         = "pk"
  stream_enabled   = true
  stream_view_type = "NEW_AND_OLD_IMAGES"

  attribute {
    name = "pk"
    type = "S"
  }
}

resource "aws_lambda_event_source_mapping" "changes" {
  function_name          = aws_lambda_function.counter.arn
  event_source_arn       = aws_dynamodb_table.changes.stream_arn
  starting_position      = "LATEST"
  maximum_retry_attempts = 2

  depends_on = [aws_iam_role_policy.stream_reader]
}

# The table also replicates its item modifications to the Kinesis data stream.
resource "aws_dynamodb_kinesis_streaming_destination" "changes" {
  table_name                               = aws_dynamodb_table.changes.name
  stream_arn                               = aws_kinesis_stream.records.arn
  approximate_creation_date_time_precision = "MICROSECOND"
}

output "kinesis_destination_precision" {
  value = aws_dynamodb_kinesis_streaming_destination.changes.approximate_creation_date_time_precision
}

output "table_stream_arn" {
  value = aws_dynamodb_table.changes.stream_arn
}

output "table_stream_label" {
  value = aws_dynamodb_table.changes.stream_label
}

output "changes_mapping_source" {
  value = aws_lambda_event_source_mapping.changes.event_source_arn
}

output "changes_mapping_state" {
  value = aws_lambda_event_source_mapping.changes.state
}

output "consumer_arn" {
  value = aws_kinesis_stream_consumer.fan_out.arn
}

output "fan_out_mapping_source" {
  value = aws_lambda_event_source_mapping.fan_out.event_source_arn
}

output "fan_out_mapping_state" {
  value = aws_lambda_event_source_mapping.fan_out.state
}

output "warm_invocation" {
  value = data.aws_lambda_invocation.warm.result
}

output "reserved_concurrent_executions" {
  value = tostring(aws_lambda_function.counter.reserved_concurrent_executions)
}

output "mapping_state" {
  value = aws_lambda_event_source_mapping.records.state
}

output "mapping_maximum_retry_attempts" {
  value = tostring(aws_lambda_event_source_mapping.records.maximum_retry_attempts)
}

output "mapping_parallelization_factor" {
  value = tostring(aws_lambda_event_source_mapping.records.parallelization_factor)
}

output "mapping_tumbling_window_in_seconds" {
  value = tostring(aws_lambda_event_source_mapping.records.tumbling_window_in_seconds)
}
