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

resource "aws_api_gateway_rest_api" "greeter" {
  name = "tf-execute"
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
    "application/json" = "{\"greeting\": \"$stageVariables.salutation, $util.urlDecode($input.params('name'))!\"}"
  }
  depends_on = [aws_api_gateway_integration.mock]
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
      aws_api_gateway_integration_response.ok.response_templates,
      aws_api_gateway_gateway_response.missing.response_templates,
    ]))
  }
  lifecycle {
    create_before_destroy = true
  }
  depends_on = [aws_api_gateway_integration_response.ok, aws_api_gateway_gateway_response.missing]
}

resource "aws_api_gateway_stage" "live" {
  rest_api_id   = aws_api_gateway_rest_api.greeter.id
  deployment_id = aws_api_gateway_deployment.live.id
  stage_name    = "live"
  variables     = { salutation = "Hello" }
}

output "invoke_url" {
  value = aws_api_gateway_stage.live.invoke_url
}
