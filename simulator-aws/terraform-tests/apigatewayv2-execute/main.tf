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
  type = string
}

resource "aws_apigatewayv2_api" "pets" {
  name          = "tf-v2-execute"
  protocol_type = "HTTP"
  cors_configuration {
    allow_origins  = ["https://app.example.com"]
    allow_methods  = ["GET"]
    expose_headers = ["x-backend"]
    max_age        = 120
  }
}

resource "aws_apigatewayv2_integration" "pets" {
  api_id                 = aws_apigatewayv2_api.pets.id
  integration_type       = "HTTP_PROXY"
  integration_method     = "GET"
  integration_uri        = "${var.backend}/pets/{petId}"
  payload_format_version = "1.0"
  request_parameters = {
    "overwrite:querystring.flavor" = "$stageVariables.flavor"
  }
  response_parameters {
    status_code = "200"
    mappings = {
      "append:header.x-route" = "$context.routeKey"
    }
  }
}

resource "aws_apigatewayv2_route" "pet" {
  api_id    = aws_apigatewayv2_api.pets.id
  route_key = "GET /pets/{petId}"
  target    = "integrations/${aws_apigatewayv2_integration.pets.id}"
}

resource "aws_apigatewayv2_route" "signed" {
  api_id             = aws_apigatewayv2_api.pets.id
  route_key          = "GET /signed"
  target             = "integrations/${aws_apigatewayv2_integration.pets.id}"
  authorization_type = "AWS_IAM"
}

resource "aws_apigatewayv2_stage" "live" {
  api_id      = aws_apigatewayv2_api.pets.id
  name        = "live"
  auto_deploy = true
  stage_variables = {
    flavor = "mint"
  }
  default_route_settings {
    throttling_burst_limit = 50
    throttling_rate_limit  = 100
  }
  route_settings {
    route_key              = aws_apigatewayv2_route.signed.route_key
    throttling_burst_limit = 5
    throttling_rate_limit  = 10
  }
}

output "invoke_url" {
  value = aws_apigatewayv2_stage.live.invoke_url
}
