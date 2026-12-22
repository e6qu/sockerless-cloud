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

resource "aws_vpc" "private" {
  cidr_block           = "10.128.0.0/16"
  enable_dns_support   = true
  enable_dns_hostnames = true
}

resource "aws_subnet" "a" {
  vpc_id            = aws_vpc.private.id
  cidr_block        = "10.128.1.0/24"
  availability_zone = "us-east-1a"
}

resource "aws_vpc_endpoint" "execute_api" {
  vpc_id              = aws_vpc.private.id
  service_name        = "com.amazonaws.us-east-1.execute-api"
  vpc_endpoint_type   = "Interface"
  subnet_ids          = [aws_subnet.a.id]
  private_dns_enabled = true
}

resource "aws_api_gateway_rest_api" "private" {
  name = "tf-private-api"
  endpoint_configuration {
    types            = ["PRIVATE"]
    vpc_endpoint_ids = [aws_vpc_endpoint.execute_api.id]
  }
}

resource "aws_api_gateway_rest_api_policy" "private" {
  rest_api_id = aws_api_gateway_rest_api.private.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = "*"
      Action    = "execute-api:Invoke"
      Resource  = "execute-api:/*"
      Condition = { StringEquals = { "aws:SourceVpce" = aws_vpc_endpoint.execute_api.id } }
    }]
  })
}

resource "aws_api_gateway_method" "get" {
  rest_api_id   = aws_api_gateway_rest_api.private.id
  resource_id   = aws_api_gateway_rest_api.private.root_resource_id
  http_method   = "GET"
  authorization = "NONE"
}

resource "aws_api_gateway_integration" "get" {
  rest_api_id       = aws_api_gateway_rest_api.private.id
  resource_id       = aws_api_gateway_rest_api.private.root_resource_id
  http_method       = aws_api_gateway_method.get.http_method
  type              = "MOCK"
  request_templates = { "application/json" = jsonencode({ statusCode = 200 }) }
}

resource "aws_api_gateway_method_response" "ok" {
  rest_api_id = aws_api_gateway_rest_api.private.id
  resource_id = aws_api_gateway_rest_api.private.root_resource_id
  http_method = aws_api_gateway_method.get.http_method
  status_code = "200"
}

resource "aws_api_gateway_integration_response" "ok" {
  rest_api_id        = aws_api_gateway_rest_api.private.id
  resource_id        = aws_api_gateway_rest_api.private.root_resource_id
  http_method        = aws_api_gateway_method.get.http_method
  status_code        = aws_api_gateway_method_response.ok.status_code
  response_templates = { "application/json" = "{\"vpce\": \"$context.identity.vpceId\", \"stage\": \"$context.stage\"}" }
  depends_on         = [aws_api_gateway_integration.get]
}

resource "aws_api_gateway_deployment" "private" {
  rest_api_id = aws_api_gateway_rest_api.private.id
  depends_on  = [aws_api_gateway_rest_api_policy.private, aws_api_gateway_integration_response.ok]
}

resource "aws_api_gateway_stage" "prod" {
  rest_api_id   = aws_api_gateway_rest_api.private.id
  deployment_id = aws_api_gateway_deployment.private.id
  stage_name    = "prod"
}

resource "aws_route53_zone" "public" {
  name = "private-api.example.test"
}

resource "aws_acm_certificate" "orders" {
  domain_name       = "orders.private-api.example.test"
  validation_method = "DNS"

  lifecycle {
    create_before_destroy = true
  }
}

resource "aws_route53_record" "orders_validation" {
  for_each = {
    for dvo in aws_acm_certificate.orders.domain_validation_options : dvo.domain_name => {
      name   = dvo.resource_record_name
      type   = dvo.resource_record_type
      record = dvo.resource_record_value
    }
  }

  zone_id = aws_route53_zone.public.zone_id
  name    = each.value.name
  type    = each.value.type
  ttl     = 60
  records = [each.value.record]
}

resource "aws_acm_certificate_validation" "orders" {
  certificate_arn         = aws_acm_certificate.orders.arn
  validation_record_fqdns = [for r in aws_route53_record.orders_validation : r.fqdn]
}

resource "aws_api_gateway_domain_name" "orders" {
  domain_name     = "orders.private-api.example.test"
  certificate_arn = aws_acm_certificate_validation.orders.certificate_arn
  endpoint_configuration {
    types = ["PRIVATE"]
  }
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect    = "Allow"
        Principal = "*"
        Action    = "execute-api:Invoke"
        Resource  = ["execute-api:/*"]
      },
      {
        Effect    = "Deny"
        Principal = "*"
        Action    = "execute-api:Invoke"
        Resource  = ["execute-api:/*"]
        Condition = { StringNotEquals = { "aws:SourceVpce" = aws_vpc_endpoint.execute_api.id } }
      },
    ]
  })
}

resource "aws_api_gateway_base_path_mapping" "orders" {
  api_id         = aws_api_gateway_rest_api.private.id
  stage_name     = aws_api_gateway_stage.prod.stage_name
  domain_name    = aws_api_gateway_domain_name.orders.domain_name
  domain_name_id = aws_api_gateway_domain_name.orders.domain_name_id
  base_path      = "v1"
}

resource "aws_api_gateway_domain_name_access_association" "orders" {
  access_association_source      = aws_vpc_endpoint.execute_api.id
  access_association_source_type = "VPCE"
  domain_name_arn                = aws_api_gateway_domain_name.orders.arn
}

# The endpoint's names and the API's Route 53 alias lead to the endpoint's
# private addresses, so an Amazon ECS task in the VPC makes the calls; its
# exit code names the first check that failed.
resource "aws_ecs_cluster" "callers" {
  name = "tf-private-api-callers"
}

locals {
  api_alias = "${aws_api_gateway_rest_api.private.id}-${aws_vpc_endpoint.execute_api.id}.execute-api.us-east-1.amazonaws.com"
  answered  = "'\"vpce\": \"${aws_vpc_endpoint.execute_api.id}\", \"stage\": \"prod\"'"
  vpce_name = aws_vpc_endpoint.execute_api.dns_entry[0].dns_name
  checks = [
    "curl -s --max-time 20 https://${local.api_alias}/prod | grep -qF ${local.answered}",
    "curl -s --max-time 20 -H 'x-apigw-api-id: ${aws_api_gateway_rest_api.private.id}' https://${local.vpce_name}/prod | grep -qF ${local.answered}",
    "curl -s --max-time 20 https://${aws_api_gateway_rest_api.private.id}.execute-api.us-east-1.amazonaws.com/prod | grep -qF ${local.answered}",
    "curl -s --max-time 20 -H 'Host: ${aws_api_gateway_domain_name.orders.domain_name}' https://${local.vpce_name}/v1 | grep -qF ${local.answered}",
  ]
}

resource "aws_ecs_task_definition" "caller" {
  family                   = "tf-private-api-caller"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = "256"
  memory                   = "512"
  container_definitions = jsonencode([{
    name       = "caller"
    image      = "mirror.gcr.io/amazon/aws-cli:2.27.49"
    entryPoint = ["sh", "-c"]
    command    = [join("\n", [for i, c in local.checks : "${c} || exit ${10 + i}"])]
  }])
}

output "cluster" {
  value = aws_ecs_cluster.callers.name
}

output "caller_task_definition" {
  value = aws_ecs_task_definition.caller.arn
}

output "subnet_id" {
  value = aws_subnet.a.id
}

output "domain_name_arn" {
  value = aws_api_gateway_domain_name.orders.arn
}

output "access_association_arn" {
  value = aws_api_gateway_domain_name_access_association.orders.arn
}

output "api_id" {
  value = aws_api_gateway_rest_api.private.id
}

output "vpce_id" {
  value = aws_vpc_endpoint.execute_api.id
}

output "vpce_dns_name" {
  value = aws_vpc_endpoint.execute_api.dns_entry[0].dns_name
}

output "stage" {
  value = aws_api_gateway_stage.prod.stage_name
}
