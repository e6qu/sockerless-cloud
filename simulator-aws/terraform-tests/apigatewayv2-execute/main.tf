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

resource "aws_cloudwatch_log_group" "access" {
  name = "/tf/v2-access"
}

resource "aws_apigatewayv2_stage" "live" {
  api_id      = aws_apigatewayv2_api.pets.id
  name        = "live"
  auto_deploy = true
  stage_variables = {
    flavor = "mint"
  }
  access_log_settings {
    destination_arn = aws_cloudwatch_log_group.access.arn
    format = jsonencode({
      requestId = "$context.requestId"
      routeKey  = "$context.routeKey"
      status    = "$context.status"
    })
  }
  default_route_settings {
    detailed_metrics_enabled = true
    throttling_burst_limit   = 50
    throttling_rate_limit    = 100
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

resource "aws_apigatewayv2_api" "imported" {
  name          = "tf-v2-imported"
  protocol_type = "HTTP"
  version       = "1.0"
  body = jsonencode({
    openapi = "3.0.1"
    info    = { title = "tf-v2-imported", version = "1.0" }
    paths = {
      "/books/{id}" = {
        get = {
          "x-amazon-apigateway-integration" = {
            type                 = "HTTP_PROXY"
            httpMethod           = "GET"
            uri                  = "${var.backend}/books/{id}"
            payloadFormatVersion = "1.0"
          }
        }
      }
    }
  })
}

resource "aws_apigatewayv2_stage" "imported" {
  api_id      = aws_apigatewayv2_api.imported.id
  name        = "$default"
  auto_deploy = true
}

data "aws_apigatewayv2_export" "imported" {
  api_id        = aws_apigatewayv2_api.imported.id
  specification = "OAS30"
  output_type   = "JSON"
  depends_on    = [aws_apigatewayv2_stage.imported]
}

output "imported_endpoint" {
  value = aws_apigatewayv2_api.imported.api_endpoint
}

output "imported_export" {
  value = data.aws_apigatewayv2_export.imported.body
}

# A user that may manage API Gateway but holds none of the log delivery
# permissions http-api-logging requires to turn on access logging.
resource "aws_iam_user" "gateway_only" {
  name = "tf-v2-gateway-only"
}

resource "aws_iam_user_policy" "gateway_only" {
  name = "gateway"
  user = aws_iam_user.gateway_only.name
  policy = jsonencode({
    Version   = "2012-10-17"
    Statement = [{ Effect = "Allow", Action = "apigateway:*", Resource = "*" }]
  })
}

resource "aws_iam_access_key" "gateway_only" {
  user = aws_iam_user.gateway_only.name
}

output "gateway_only_access_key" {
  value = aws_iam_access_key.gateway_only.id
}

output "gateway_only_secret_key" {
  value     = aws_iam_access_key.gateway_only.secret
  sensitive = true
}
