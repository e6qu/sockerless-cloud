terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.75.0"
    }
  }
}

variable "backend" {
  type = string
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_requesting_account_id  = true
}

resource "aws_iam_role" "cloudwatch" {
  name = "api-gateway-cloudwatch"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "apigateway.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_api_gateway_account" "account" {
  cloudwatch_role_arn = aws_iam_role.cloudwatch.arn
}

resource "aws_cloudwatch_log_group" "access" {
  name = "/aws/apigateway/chat-access"
}

resource "aws_apigatewayv2_api" "chat" {
  name                       = "tf-websocket"
  protocol_type              = "WEBSOCKET"
  route_selection_expression = "$request.body.action"
}

resource "aws_apigatewayv2_integration" "mock" {
  api_id                        = aws_apigatewayv2_api.chat.id
  integration_type              = "MOCK"
  template_selection_expression = "\\$default"
  request_templates = {
    "$default" = "{\"statusCode\": 200}"
  }
}

resource "aws_apigatewayv2_integration_response" "mock" {
  api_id                        = aws_apigatewayv2_api.chat.id
  integration_id                = aws_apigatewayv2_integration.mock.id
  integration_response_key      = "$default"
  template_selection_expression = "\\$default"
  response_templates = {
    "$default" = "{\"route\":\"$context.routeKey\",\"stage\":\"$context.stage\",\"room\":\"$stageVariables.room\"}"
  }
}

resource "aws_apigatewayv2_model" "join" {
  api_id       = aws_apigatewayv2_api.chat.id
  name         = "Join"
  content_type = "application/json"
  schema = jsonencode({
    type       = "object"
    required   = ["action", "nick"]
    properties = { nick = { type = "string" } }
  })
}

resource "aws_apigatewayv2_route" "connect" {
  api_id           = aws_apigatewayv2_api.chat.id
  route_key        = "$connect"
  target           = "integrations/${aws_apigatewayv2_integration.mock.id}"
  api_key_required = true
}

resource "aws_apigatewayv2_integration" "blob" {
  api_id                    = aws_apigatewayv2_api.chat.id
  integration_type          = "HTTP"
  integration_method        = "POST"
  integration_uri           = "${var.backend}/blob"
  content_handling_strategy = "CONVERT_TO_BINARY"
}

resource "aws_apigatewayv2_integration_response" "blob" {
  api_id                    = aws_apigatewayv2_api.chat.id
  integration_id            = aws_apigatewayv2_integration.blob.id
  integration_response_key  = "$default"
  content_handling_strategy = "CONVERT_TO_TEXT"
}

resource "aws_apigatewayv2_route" "blob" {
  api_id    = aws_apigatewayv2_api.chat.id
  route_key = "$default"
  target    = "integrations/${aws_apigatewayv2_integration.blob.id}"
}

resource "aws_apigatewayv2_route_response" "blob" {
  api_id             = aws_apigatewayv2_api.chat.id
  route_id           = aws_apigatewayv2_route.blob.id
  route_response_key = "$default"
}

resource "aws_apigatewayv2_route" "join" {
  api_id    = aws_apigatewayv2_api.chat.id
  route_key = "join"
  target    = "integrations/${aws_apigatewayv2_integration.mock.id}"

  model_selection_expression = "$${request.body.action}"
  request_models = {
    join = aws_apigatewayv2_model.join.name
  }
}

resource "aws_apigatewayv2_route_response" "join" {
  api_id             = aws_apigatewayv2_api.chat.id
  route_id           = aws_apigatewayv2_route.join.id
  route_response_key = "$default"
}

resource "aws_apigatewayv2_stage" "prod" {
  api_id      = aws_apigatewayv2_api.chat.id
  name        = "prod"
  auto_deploy = true
  stage_variables = {
    room = "lobby"
  }
  access_log_settings {
    destination_arn = aws_cloudwatch_log_group.access.arn
    format          = jsonencode({ requestId = "$context.requestId", eventType = "$context.eventType", routeKey = "$context.routeKey" })
  }
  default_route_settings {
    detailed_metrics_enabled = true
    throttling_burst_limit   = 50
    throttling_rate_limit    = 100
  }
  depends_on = [
    aws_api_gateway_account.account, aws_apigatewayv2_integration_response.mock, aws_apigatewayv2_route_response.join,
    aws_apigatewayv2_route.connect, aws_apigatewayv2_integration_response.blob, aws_apigatewayv2_route_response.blob,
  ]
}

resource "aws_api_gateway_api_key" "client" {
  name = "tf-websocket-client"
}

resource "aws_api_gateway_usage_plan" "chat" {
  name = "tf-websocket-plan"
  api_stages {
    api_id = aws_apigatewayv2_api.chat.id
    stage  = aws_apigatewayv2_stage.prod.name
  }
}

resource "aws_api_gateway_usage_plan_key" "client" {
  key_id        = aws_api_gateway_api_key.client.id
  key_type      = "API_KEY"
  usage_plan_id = aws_api_gateway_usage_plan.chat.id
}

output "api_endpoint" {
  value = aws_apigatewayv2_api.chat.api_endpoint
}

output "api_id" {
  value = aws_apigatewayv2_api.chat.id
}

output "invoke_url" {
  value = aws_apigatewayv2_stage.prod.invoke_url
}

output "api_key" {
  value     = aws_api_gateway_api_key.client.value
  sensitive = true
}
