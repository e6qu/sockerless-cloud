terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.75.0"
    }
  }
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_requesting_account_id  = true
}

variable "backend" {
  type        = string
  description = "The URL of the HTTP endpoint the blobs method integrates with."
}

variable "lambda_architecture" {
  type = string
}

resource "aws_api_gateway_rest_api" "greeter" {
  name               = "tf-execute"
  binary_media_types = ["application/octet-stream"]
}

resource "aws_api_gateway_resource" "blobs" {
  rest_api_id = aws_api_gateway_rest_api.greeter.id
  parent_id   = aws_api_gateway_rest_api.greeter.root_resource_id
  path_part   = "blobs"
}

resource "aws_api_gateway_method" "blobs" {
  rest_api_id   = aws_api_gateway_rest_api.greeter.id
  resource_id   = aws_api_gateway_resource.blobs.id
  http_method   = "POST"
  authorization = "NONE"
}

resource "aws_api_gateway_integration" "blobs" {
  rest_api_id             = aws_api_gateway_rest_api.greeter.id
  resource_id             = aws_api_gateway_resource.blobs.id
  http_method             = aws_api_gateway_method.blobs.http_method
  type                    = "HTTP"
  integration_http_method = "POST"
  uri                     = "${var.backend}/blobs"
  content_handling        = "CONVERT_TO_TEXT"
}

resource "aws_api_gateway_method_response" "blobs" {
  rest_api_id = aws_api_gateway_rest_api.greeter.id
  resource_id = aws_api_gateway_resource.blobs.id
  http_method = aws_api_gateway_method.blobs.http_method
  status_code = "200"
}

resource "aws_api_gateway_integration_response" "blobs" {
  rest_api_id      = aws_api_gateway_rest_api.greeter.id
  resource_id      = aws_api_gateway_resource.blobs.id
  http_method      = aws_api_gateway_method.blobs.http_method
  status_code      = aws_api_gateway_method_response.blobs.status_code
  content_handling = "CONVERT_TO_BINARY"
  depends_on       = [aws_api_gateway_integration.blobs]
}

resource "aws_api_gateway_resource" "name" {
  rest_api_id = aws_api_gateway_rest_api.greeter.id
  parent_id   = aws_api_gateway_rest_api.greeter.root_resource_id
  path_part   = "{name}"
}

resource "aws_api_gateway_method" "get" {
  rest_api_id        = aws_api_gateway_rest_api.greeter.id
  resource_id        = aws_api_gateway_resource.name.id
  http_method        = "GET"
  authorization      = "NONE"
  request_parameters = { "method.request.path.name" = true }
}

resource "aws_api_gateway_integration" "mock" {
  rest_api_id = aws_api_gateway_rest_api.greeter.id
  resource_id = aws_api_gateway_resource.name.id
  http_method = aws_api_gateway_method.get.http_method
  type        = "MOCK"
  request_templates = {
    "application/json" = "{\"statusCode\": 200}"
  }
  cache_key_parameters = ["method.request.path.name"]
}

resource "aws_api_gateway_method_response" "ok" {
  rest_api_id         = aws_api_gateway_rest_api.greeter.id
  resource_id         = aws_api_gateway_resource.name.id
  http_method         = aws_api_gateway_method.get.http_method
  status_code         = "200"
  response_parameters = { "method.response.header.X-Name" = false }
}

resource "aws_api_gateway_integration_response" "ok" {
  rest_api_id         = aws_api_gateway_rest_api.greeter.id
  resource_id         = aws_api_gateway_resource.name.id
  http_method         = aws_api_gateway_method.get.http_method
  status_code         = aws_api_gateway_method_response.ok.status_code
  response_parameters = { "method.response.header.X-Name" = "method.request.path.name" }
  response_templates = {
    "application/json" = "{\"greeting\": \"$stageVariables.salutation, $util.urlDecode($input.params('name'))!\", \"request\": \"$context.requestId\"}"
  }
  depends_on = [aws_api_gateway_integration.mock]
}

resource "aws_iam_role" "function" {
  name = "tf-execute-function"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "lambda.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_iam_role_policy" "function_tracing" {
  name = "tracing"
  role = aws_iam_role.function.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["xray:PutTraceSegments", "xray:PutTelemetryRecords"]
      Resource = "*"
    }]
  })
}

# The function grants API Gateway nothing: the caller's own credentials
# invoke it.
resource "aws_lambda_function" "echo" {
  function_name = "tf-execute-echo"
  role          = aws_iam_role.function.arn
  package_type  = "Image"
  image_uri     = "123456789012.dkr.ecr.us-east-1.amazonaws.com/sockerless-lambda-runtime-handler:aws-terraform"
  architectures = [var.lambda_architecture]
  timeout       = 30

  tracing_config {
    mode = "Active"
  }
  depends_on = [aws_iam_role_policy.function_tracing]
}

resource "aws_api_gateway_resource" "whoami" {
  rest_api_id = aws_api_gateway_rest_api.greeter.id
  parent_id   = aws_api_gateway_rest_api.greeter.root_resource_id
  path_part   = "whoami"
}

resource "aws_api_gateway_method" "whoami" {
  rest_api_id   = aws_api_gateway_rest_api.greeter.id
  resource_id   = aws_api_gateway_resource.whoami.id
  http_method   = "GET"
  authorization = "AWS_IAM"
}

resource "aws_api_gateway_integration" "whoami" {
  rest_api_id             = aws_api_gateway_rest_api.greeter.id
  resource_id             = aws_api_gateway_resource.whoami.id
  http_method             = aws_api_gateway_method.whoami.http_method
  type                    = "AWS"
  integration_http_method = "POST"
  uri                     = aws_lambda_function.echo.invoke_arn
  credentials             = "arn:aws:iam::*:user/*"
  request_templates = {
    "application/json" = "{\"caller\": \"$context.identity.userArn\"}"
  }
}

resource "aws_api_gateway_method_response" "whoami" {
  rest_api_id = aws_api_gateway_rest_api.greeter.id
  resource_id = aws_api_gateway_resource.whoami.id
  http_method = aws_api_gateway_method.whoami.http_method
  status_code = "200"
}

resource "aws_api_gateway_integration_response" "whoami" {
  rest_api_id = aws_api_gateway_rest_api.greeter.id
  resource_id = aws_api_gateway_resource.whoami.id
  http_method = aws_api_gateway_method.whoami.http_method
  status_code = aws_api_gateway_method_response.whoami.status_code
  depends_on  = [aws_api_gateway_integration.whoami]
}

resource "aws_api_gateway_model" "greeting" {
  rest_api_id  = aws_api_gateway_rest_api.greeter.id
  name         = "Greeting"
  content_type = "application/json"
  schema = jsonencode({
    type       = "object"
    required   = ["salutation"]
    properties = { salutation = { type = "string", maxLength = 12 } }
  })
}

resource "aws_api_gateway_request_validator" "body" {
  rest_api_id           = aws_api_gateway_rest_api.greeter.id
  name                  = "body"
  validate_request_body = true
}

resource "aws_api_gateway_method" "post" {
  rest_api_id          = aws_api_gateway_rest_api.greeter.id
  resource_id          = aws_api_gateway_resource.name.id
  http_method          = "POST"
  authorization        = "NONE"
  request_validator_id = aws_api_gateway_request_validator.body.id
  request_models       = { "application/json" = aws_api_gateway_model.greeting.name }
}

resource "aws_api_gateway_integration" "post" {
  rest_api_id = aws_api_gateway_rest_api.greeter.id
  resource_id = aws_api_gateway_resource.name.id
  http_method = aws_api_gateway_method.post.http_method
  type        = "MOCK"
  request_templates = {
    "application/json" = "{\"statusCode\": 200}"
  }
}

resource "aws_api_gateway_method_response" "post" {
  rest_api_id = aws_api_gateway_rest_api.greeter.id
  resource_id = aws_api_gateway_resource.name.id
  http_method = aws_api_gateway_method.post.http_method
  status_code = "200"
}

resource "aws_api_gateway_integration_response" "post" {
  rest_api_id = aws_api_gateway_rest_api.greeter.id
  resource_id = aws_api_gateway_resource.name.id
  http_method = aws_api_gateway_method.post.http_method
  status_code = aws_api_gateway_method_response.post.status_code
  response_templates = {
    "application/json" = "{\"saved\": true}"
  }
  depends_on = [aws_api_gateway_integration.post]
}

resource "aws_api_gateway_gateway_response" "missing" {
  rest_api_id   = aws_api_gateway_rest_api.greeter.id
  response_type = "MISSING_AUTHENTICATION_TOKEN"
  status_code   = "404"
  response_templates = {
    "application/json" = "{\"missing\": \"$context.path\"}"
  }
}

resource "aws_api_gateway_deployment" "live" {
  rest_api_id = aws_api_gateway_rest_api.greeter.id
  triggers = {
    redeployment = sha1(jsonencode([
      aws_api_gateway_integration.mock.request_templates,
      aws_api_gateway_integration.mock.cache_key_parameters,
      aws_api_gateway_integration_response.ok.response_templates,
      aws_api_gateway_gateway_response.missing.response_templates,
      aws_api_gateway_method.post.request_models,
      aws_api_gateway_integration_response.post.response_templates,
      aws_api_gateway_integration.blobs.content_handling,
      aws_api_gateway_integration_response.blobs.content_handling,
      aws_api_gateway_integration.whoami.credentials,
    ]))
  }
  lifecycle {
    create_before_destroy = true
  }
  depends_on = [aws_api_gateway_integration_response.ok, aws_api_gateway_integration_response.post, aws_api_gateway_integration_response.blobs, aws_api_gateway_integration_response.whoami, aws_api_gateway_gateway_response.missing]
}

resource "aws_api_gateway_stage" "live" {
  rest_api_id   = aws_api_gateway_rest_api.greeter.id
  deployment_id = aws_api_gateway_deployment.live.id
  stage_name    = "live"
  variables     = { salutation = "Hello" }

  cache_cluster_enabled = true
  cache_cluster_size    = "0.5"
}

resource "aws_api_gateway_method_settings" "get" {
  rest_api_id = aws_api_gateway_rest_api.greeter.id
  stage_name  = aws_api_gateway_stage.live.stage_name
  method_path = "${trimprefix(aws_api_gateway_resource.name.path, "/")}/GET"
  settings {
    caching_enabled      = true
    cache_ttl_in_seconds = 300
  }
}

resource "aws_api_gateway_method_settings" "post" {
  rest_api_id = aws_api_gateway_rest_api.greeter.id
  stage_name  = aws_api_gateway_stage.live.stage_name
  method_path = "${trimprefix(aws_api_gateway_resource.name.path, "/")}/POST"
  settings {
    throttling_burst_limit = 2
    throttling_rate_limit  = 0.001
  }
}

output "invoke_url" {
  value = aws_api_gateway_stage.live.invoke_url
}
