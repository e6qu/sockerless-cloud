terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.75.0"
    }
  }
}

variable "quota_limit" {
  type    = number
  default = 5000
}

variable "method_rate_limit" {
  type    = number
  default = 5
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_requesting_account_id  = true
}

resource "aws_iam_role" "tf_cloudwatch" {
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

resource "aws_api_gateway_account" "tf_account" {
  cloudwatch_role_arn = aws_iam_role.tf_cloudwatch.arn
}

resource "aws_cloudwatch_log_group" "tf_access" {
  name = "/aws/apigateway/orders-access"
}

resource "aws_api_gateway_rest_api" "tf_api" {
  name = "orders"
}

resource "aws_api_gateway_method" "tf_get" {
  rest_api_id   = aws_api_gateway_rest_api.tf_api.id
  resource_id   = aws_api_gateway_rest_api.tf_api.root_resource_id
  http_method   = "GET"
  authorization = "NONE"
}

resource "aws_api_gateway_model" "tf_order" {
  rest_api_id  = aws_api_gateway_rest_api.tf_api.id
  name         = "Order"
  content_type = "application/json"
  schema       = jsonencode({ type = "object", properties = { id = { type = "string" } } })
}

# Destroy removes the method response before the model it names, since
# API Gateway refuses to delete a model a method still references.
resource "aws_api_gateway_method_response" "tf_get_200" {
  rest_api_id = aws_api_gateway_rest_api.tf_api.id
  resource_id = aws_api_gateway_rest_api.tf_api.root_resource_id
  http_method = aws_api_gateway_method.tf_get.http_method
  status_code = "200"
  response_models = {
    "application/json" = aws_api_gateway_model.tf_order.name
  }
}

resource "aws_api_gateway_integration" "tf_get" {
  rest_api_id = aws_api_gateway_rest_api.tf_api.id
  resource_id = aws_api_gateway_rest_api.tf_api.root_resource_id
  http_method = aws_api_gateway_method.tf_get.http_method
  type        = "MOCK"
}

resource "aws_api_gateway_deployment" "tf_deployment" {
  rest_api_id = aws_api_gateway_rest_api.tf_api.id
  depends_on  = [aws_api_gateway_integration.tf_get]
}

resource "aws_api_gateway_documentation_part" "tf_get" {
  rest_api_id = aws_api_gateway_rest_api.tf_api.id
  properties  = jsonencode({ description = "Lists the orders." })

  location {
    type   = "METHOD"
    path   = "/"
    method = "GET"
  }
}

resource "aws_api_gateway_documentation_version" "tf_v1" {
  rest_api_id = aws_api_gateway_rest_api.tf_api.id
  version     = "v1"
  description = "first release"
  depends_on  = [aws_api_gateway_documentation_part.tf_get]
}

data "aws_api_gateway_export" "tf_documented" {
  rest_api_id = aws_api_gateway_rest_api.tf_api.id
  stage_name  = aws_api_gateway_stage.tf_prod.stage_name
  export_type = "oas30"
}

resource "aws_api_gateway_client_certificate" "tf_backend" {
  description = "orders backend"
}

resource "aws_api_gateway_stage" "tf_prod" {
  rest_api_id           = aws_api_gateway_rest_api.tf_api.id
  deployment_id         = aws_api_gateway_deployment.tf_deployment.id
  stage_name            = "prod"
  client_certificate_id = aws_api_gateway_client_certificate.tf_backend.id
  description           = "production"
  documentation_version = aws_api_gateway_documentation_version.tf_v1.version
  xray_tracing_enabled  = true
  cache_cluster_enabled = true
  cache_cluster_size    = "0.5"
  variables = {
    backend = "blue"
  }

  access_log_settings {
    destination_arn = aws_cloudwatch_log_group.tf_access.arn
    format          = jsonencode({ requestId = "$context.requestId" })
  }

  tags = {
    env = "prod"
  }

  depends_on = [aws_api_gateway_account.tf_account]
}

resource "aws_api_gateway_method_settings" "tf_all" {
  rest_api_id = aws_api_gateway_rest_api.tf_api.id
  stage_name  = aws_api_gateway_stage.tf_prod.stage_name
  method_path = "*/*"

  settings {
    metrics_enabled        = true
    logging_level          = "INFO"
    throttling_burst_limit = 100
    throttling_rate_limit  = 50
  }
}

resource "aws_api_gateway_usage_plan" "tf_plan" {
  name         = "orders-plan"
  product_code = "orders"

  api_stages {
    api_id = aws_api_gateway_rest_api.tf_api.id
    stage  = aws_api_gateway_stage.tf_prod.stage_name

    throttle {
      path        = "//GET"
      burst_limit = 10
      rate_limit  = var.method_rate_limit
    }
  }

  quota_settings {
    limit  = var.quota_limit
    offset = 2
    period = "WEEK"
  }

  throttle_settings {
    burst_limit = 20
    rate_limit  = 10
  }
}

resource "aws_xray_sampling_rule" "tf_orders" {
  rule_name      = "tf-orders"
  priority       = 100
  version        = 1
  reservoir_size = 0
  fixed_rate     = 1
  url_path       = "*"
  host           = "*"
  http_method    = "GET"
  service_type   = "AWS::APIGateway::Stage"
  service_name   = "orders/prod"
  resource_arn   = "*"

  tags = {
    team = "orders"
  }
}

resource "aws_xray_group" "tf_orders" {
  group_name        = "tf-orders"
  filter_expression = "annotation[aws:api_stage] = \"prod\""

  insights_configuration {
    insights_enabled      = true
    notifications_enabled = false
  }

  tags = {
    team = "orders"
  }
}

output "sampling_rule_arn" {
  value = aws_xray_sampling_rule.tf_orders.arn
}

output "usage_plan_id" {
  value = aws_api_gateway_usage_plan.tf_plan.id
}

output "stage_arn" {
  value = aws_api_gateway_stage.tf_prod.arn
}

output "invoke_url" {
  value = aws_api_gateway_stage.tf_prod.invoke_url
}

output "exported_get_description" {
  value = jsondecode(data.aws_api_gateway_export.tf_documented.body).paths["/"].get.description
}

output "api_id" {
  value = aws_api_gateway_rest_api.tf_api.id
}

output "root_resource_id" {
  value = aws_api_gateway_rest_api.tf_api.root_resource_id
}

output "model_id" {
  value = aws_api_gateway_model.tf_order.id
}

output "deployment_id" {
  value = aws_api_gateway_deployment.tf_deployment.id
}

output "client_certificate_id" {
  value = aws_api_gateway_client_certificate.tf_backend.id
}

output "client_certificate_pem" {
  value = aws_api_gateway_client_certificate.tf_backend.pem_encoded_certificate
}
