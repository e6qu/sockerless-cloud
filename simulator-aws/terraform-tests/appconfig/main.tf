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
}

resource "aws_appconfig_application" "shop" {
  name        = "tf-shop"
  description = "storefront settings"
  tags        = { team = "web" }
}

resource "aws_appconfig_environment" "live" {
  application_id = aws_appconfig_application.shop.id
  name           = "live"
  description    = "production fleet"
}

resource "aws_appconfig_configuration_profile" "settings" {
  application_id = aws_appconfig_application.shop.id
  name           = "settings"
  location_uri   = "hosted"
  validator {
    type = "JSON_SCHEMA"
    content = jsonencode({
      "$schema" = "http://json-schema.org/draft-04/schema#"
      type      = "object"
      required  = ["theme"]
    })
  }
}

resource "aws_appconfig_hosted_configuration_version" "v1" {
  application_id           = aws_appconfig_application.shop.id
  configuration_profile_id = aws_appconfig_configuration_profile.settings.configuration_profile_id
  content_type             = "application/json"
  description              = "dark theme"
  content                  = jsonencode({ theme = "dark" })
}

resource "aws_appconfig_deployment_strategy" "immediate" {
  name                           = "tf-immediate"
  deployment_duration_in_minutes = 0
  final_bake_time_in_minutes     = 0
  growth_factor                  = 100
  growth_type                    = "LINEAR"
  replicate_to                   = "NONE"
}

variable "queue_arn" {
  type = string
}

resource "aws_appconfig_extension" "notify" {
  name        = "tf-notify"
  description = "deployment notices"
  action_point {
    point = "ON_DEPLOYMENT_COMPLETE"
    action {
      name = "completed"
      uri  = var.queue_arn
    }
  }
  parameter {
    name     = "OWNER"
    required = true
  }
  tags = { team = "web" }
}

resource "aws_appconfig_extension_association" "notify" {
  extension_arn = aws_appconfig_extension.notify.arn
  resource_arn  = aws_appconfig_application.shop.arn
  parameters    = { OWNER = "web" }
}

resource "aws_appconfig_extension_association" "authored" {
  extension_arn = "arn:aws:appconfig:us-east-1::extension/AWS.AppConfig.DeploymentNotificationsToSqs/1"
  resource_arn  = aws_appconfig_environment.live.arn
  parameters    = { queueArn = var.queue_arn }
}

resource "aws_appconfig_deployment" "v1" {
  application_id           = aws_appconfig_application.shop.id
  environment_id           = aws_appconfig_environment.live.environment_id
  configuration_profile_id = aws_appconfig_configuration_profile.settings.configuration_profile_id
  configuration_version    = aws_appconfig_hosted_configuration_version.v1.version_number
  deployment_strategy_id   = aws_appconfig_deployment_strategy.immediate.id
  description              = "first rollout"
  depends_on               = [aws_appconfig_extension_association.notify, aws_appconfig_extension_association.authored]
}

resource "aws_iam_role" "gateway" {
  name = "tf-appconfig-gateway"
  assume_role_policy = jsonencode({
    Version   = "2012-10-17"
    Statement = [{ Effect = "Allow", Principal = { Service = "apigateway.amazonaws.com" }, Action = "sts:AssumeRole" }]
  })
}

resource "aws_iam_role_policy" "gateway" {
  role = aws_iam_role.gateway.id
  policy = jsonencode({
    Version   = "2012-10-17"
    Statement = [{ Effect = "Allow", Action = "appconfig:GetConfiguration", Resource = "*" }]
  })
}

resource "aws_apigatewayv2_api" "config" {
  name          = "tf-appconfig-api"
  protocol_type = "HTTP"
}

resource "aws_apigatewayv2_integration" "config" {
  api_id                 = aws_apigatewayv2_api.config.id
  integration_type       = "AWS_PROXY"
  integration_subtype    = "AppConfig-GetConfiguration"
  payload_format_version = "1.0"
  credentials_arn        = aws_iam_role.gateway.arn
  request_parameters = {
    Application   = aws_appconfig_application.shop.id
    Environment   = aws_appconfig_environment.live.name
    Configuration = aws_appconfig_configuration_profile.settings.name
    ClientId      = "$request.header.client-id"
  }
  depends_on = [aws_iam_role_policy.gateway]
}

resource "aws_apigatewayv2_route" "config" {
  api_id    = aws_apigatewayv2_api.config.id
  route_key = "GET /config"
  target    = "integrations/${aws_apigatewayv2_integration.config.id}"
}

resource "aws_apigatewayv2_stage" "default" {
  api_id      = aws_apigatewayv2_api.config.id
  name        = "$default"
  auto_deploy = true
  depends_on  = [aws_apigatewayv2_route.config, aws_appconfig_deployment.v1]
}

output "api_endpoint" {
  value = aws_apigatewayv2_api.config.api_endpoint
}

output "deployment_state" {
  value = aws_appconfig_deployment.v1.state
}

output "extension_version" {
  value = tostring(aws_appconfig_extension.notify.version)
}

output "application_id" {
  value = aws_appconfig_application.shop.id
}
