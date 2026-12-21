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

resource "aws_route53_zone" "tf_zone" {
  name = "example.test"
}

resource "aws_acm_certificate" "tf_cert" {
  domain_name               = "api.example.test"
  subject_alternative_names = ["http.example.test", "ws.example.test"]
  validation_method         = "DNS"

  lifecycle {
    create_before_destroy = true
  }
}

resource "aws_route53_record" "tf_validation" {
  for_each = {
    for dvo in aws_acm_certificate.tf_cert.domain_validation_options : dvo.domain_name => {
      name   = dvo.resource_record_name
      type   = dvo.resource_record_type
      record = dvo.resource_record_value
    }
  }

  zone_id = aws_route53_zone.tf_zone.zone_id
  name    = each.value.name
  type    = each.value.type
  ttl     = 60
  records = [each.value.record]
}

resource "aws_acm_certificate_validation" "tf_cert_val" {
  certificate_arn         = aws_acm_certificate.tf_cert.arn
  validation_record_fqdns = [for r in aws_route53_record.tf_validation : r.fqdn]
}

# API Gateway refuses a certificate that is not ISSUED, so the domain name
# takes its ARN from the validation.
resource "aws_api_gateway_domain_name" "tf_domain" {
  domain_name              = "api.example.test"
  regional_certificate_arn = aws_acm_certificate_validation.tf_cert_val.certificate_arn
  security_policy          = "TLS_1_2"
  routing_mode             = "ROUTING_RULE_THEN_BASE_PATH_MAPPING"

  endpoint_configuration {
    types = ["REGIONAL"]
  }

  tags = {
    team = "api"
  }
}

resource "aws_route53_record" "tf_api_alias" {
  zone_id = aws_route53_zone.tf_zone.zone_id
  name    = aws_api_gateway_domain_name.tf_domain.domain_name
  type    = "A"

  alias {
    name                   = aws_api_gateway_domain_name.tf_domain.regional_domain_name
    zone_id                = aws_api_gateway_domain_name.tf_domain.regional_zone_id
    evaluate_target_health = false
  }
}

resource "aws_api_gateway_rest_api" "tf_api" {
  name = "tf-domain-api"
}

resource "aws_api_gateway_method" "tf_root_get" {
  rest_api_id   = aws_api_gateway_rest_api.tf_api.id
  resource_id   = aws_api_gateway_rest_api.tf_api.root_resource_id
  http_method   = "GET"
  authorization = "NONE"
}

resource "aws_api_gateway_integration" "tf_root_get" {
  rest_api_id       = aws_api_gateway_rest_api.tf_api.id
  resource_id       = aws_api_gateway_rest_api.tf_api.root_resource_id
  http_method       = aws_api_gateway_method.tf_root_get.http_method
  type              = "MOCK"
  request_templates = { "application/json" = jsonencode({ statusCode = 200 }) }
}

resource "aws_api_gateway_method_response" "tf_root_get" {
  rest_api_id = aws_api_gateway_rest_api.tf_api.id
  resource_id = aws_api_gateway_rest_api.tf_api.root_resource_id
  http_method = aws_api_gateway_method.tf_root_get.http_method
  status_code = "200"
}

resource "aws_api_gateway_integration_response" "tf_root_get" {
  rest_api_id = aws_api_gateway_rest_api.tf_api.id
  resource_id = aws_api_gateway_rest_api.tf_api.root_resource_id
  http_method = aws_api_gateway_method.tf_root_get.http_method
  status_code = aws_api_gateway_method_response.tf_root_get.status_code
  response_templates = {
    "application/json" = "{\"path\": \"$context.path\", \"domain\": \"$context.domainName\", \"stage\": \"$context.stage\"}"
  }
  depends_on = [aws_api_gateway_integration.tf_root_get]
}

resource "aws_api_gateway_deployment" "tf_deployment" {
  rest_api_id = aws_api_gateway_rest_api.tf_api.id
  depends_on  = [aws_api_gateway_integration_response.tf_root_get]
}

resource "aws_api_gateway_stage" "tf_stage" {
  rest_api_id   = aws_api_gateway_rest_api.tf_api.id
  deployment_id = aws_api_gateway_deployment.tf_deployment.id
  stage_name    = "v1"
}

resource "aws_api_gateway_base_path_mapping" "tf_mapping" {
  domain_name = aws_api_gateway_domain_name.tf_domain.domain_name
  api_id      = aws_api_gateway_rest_api.tf_api.id
  stage_name  = aws_api_gateway_stage.tf_stage.stage_name
  base_path   = "orders"
}

# A request carrying x-tenant: blue* under /tenant reaches the stage before
# any base path mapping, with /tenant stripped.
resource "aws_apigatewayv2_routing_rule" "tf_tenant" {
  domain_name = aws_api_gateway_domain_name.tf_domain.domain_name
  priority    = 10

  condition {
    match_headers {
      any_of {
        header     = "x-tenant"
        value_glob = "blue*"
      }
    }
  }

  condition {
    match_base_paths {
      any_of = ["tenant"]
    }
  }

  action {
    invoke_api {
      api_id          = aws_api_gateway_rest_api.tf_api.id
      stage           = aws_api_gateway_stage.tf_stage.stage_name
      strip_base_path = true
    }
  }
}

resource "aws_vpc" "tf_vpc" {
  cidr_block = "10.91.0.0/16"
}

resource "aws_subnet" "tf_subnet" {
  vpc_id            = aws_vpc.tf_vpc.id
  cidr_block        = "10.91.1.0/24"
  availability_zone = "us-east-1a"
}

resource "aws_lb" "tf_nlb" {
  name               = "tf-vpclink-nlb"
  load_balancer_type = "network"
  internal           = true
  subnets            = [aws_subnet.tf_subnet.id]
}

# The provider waits for the link to leave PENDING.
resource "aws_api_gateway_vpc_link" "tf_link" {
  name        = "tf-private-backends"
  description = "Network Load Balancer behind the REST API"
  target_arns = [aws_lb.tf_nlb.arn]

  tags = {
    team = "network"
  }
}

resource "aws_apigatewayv2_api" "tf_http" {
  name          = "tf-domain-http-api"
  protocol_type = "HTTP"
}

resource "aws_apigatewayv2_stage" "tf_http_default" {
  api_id      = aws_apigatewayv2_api.tf_http.id
  name        = "$default"
  auto_deploy = true
}

resource "aws_apigatewayv2_domain_name" "tf_http_domain" {
  domain_name = "http.example.test"

  domain_name_configuration {
    certificate_arn = aws_acm_certificate_validation.tf_cert_val.certificate_arn
    endpoint_type   = "REGIONAL"
    security_policy = "TLS_1_2"
  }

  tags = {
    team = "http"
  }
}

resource "aws_apigatewayv2_api_mapping" "tf_http_mapping" {
  api_id      = aws_apigatewayv2_api.tf_http.id
  domain_name = aws_apigatewayv2_domain_name.tf_http_domain.id
  stage       = aws_apigatewayv2_stage.tf_http_default.id
}

resource "aws_apigatewayv2_api" "tf_ws" {
  name                       = "tf-domain-websocket-api"
  protocol_type              = "WEBSOCKET"
  route_selection_expression = "$request.body.action"
}

resource "aws_apigatewayv2_integration" "tf_ws" {
  api_id                        = aws_apigatewayv2_api.tf_ws.id
  integration_type              = "MOCK"
  template_selection_expression = "\\$default"
  request_templates = {
    "$default" = "{\"statusCode\": 200}"
  }
}

resource "aws_apigatewayv2_integration_response" "tf_ws" {
  api_id                        = aws_apigatewayv2_api.tf_ws.id
  integration_id                = aws_apigatewayv2_integration.tf_ws.id
  integration_response_key      = "$default"
  template_selection_expression = "\\$default"
  response_templates = {
    "$default" = "{\"domain\":\"$context.domainName\",\"stage\":\"$context.stage\"}"
  }
}

resource "aws_apigatewayv2_route" "tf_ws" {
  api_id    = aws_apigatewayv2_api.tf_ws.id
  route_key = "whoami"
  target    = "integrations/${aws_apigatewayv2_integration.tf_ws.id}"
}

resource "aws_apigatewayv2_route_response" "tf_ws" {
  api_id             = aws_apigatewayv2_api.tf_ws.id
  route_id           = aws_apigatewayv2_route.tf_ws.id
  route_response_key = "$default"
}

resource "aws_apigatewayv2_stage" "tf_ws" {
  api_id      = aws_apigatewayv2_api.tf_ws.id
  name        = "live"
  auto_deploy = true
  depends_on  = [aws_apigatewayv2_integration_response.tf_ws, aws_apigatewayv2_route_response.tf_ws]
}

resource "aws_apigatewayv2_domain_name" "tf_ws_domain" {
  domain_name = "ws.example.test"

  domain_name_configuration {
    certificate_arn = aws_acm_certificate_validation.tf_cert_val.certificate_arn
    endpoint_type   = "REGIONAL"
    security_policy = "TLS_1_2"
  }
}

resource "aws_apigatewayv2_api_mapping" "tf_ws_mapping" {
  api_id          = aws_apigatewayv2_api.tf_ws.id
  domain_name     = aws_apigatewayv2_domain_name.tf_ws_domain.id
  stage           = aws_apigatewayv2_stage.tf_ws.id
  api_mapping_key = "chat"
}

output "http_target_domain_name" {
  value = aws_apigatewayv2_domain_name.tf_http_domain.domain_name_configuration[0].target_domain_name
}

output "http_hosted_zone_id" {
  value = aws_apigatewayv2_domain_name.tf_http_domain.domain_name_configuration[0].hosted_zone_id
}

output "regional_domain_name" {
  value = aws_api_gateway_domain_name.tf_domain.regional_domain_name
}

output "regional_zone_id" {
  value = aws_api_gateway_domain_name.tf_domain.regional_zone_id
}

output "domain_arn" {
  value = aws_api_gateway_domain_name.tf_domain.arn
}

output "alias_fqdn" {
  value = aws_route53_record.tf_api_alias.fqdn
}

output "base_path" {
  value = aws_api_gateway_base_path_mapping.tf_mapping.base_path
}

output "vpc_link_id" {
  value = aws_api_gateway_vpc_link.tf_link.id
}
