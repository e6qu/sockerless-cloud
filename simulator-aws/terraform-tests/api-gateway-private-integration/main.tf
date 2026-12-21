terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.75.0"
    }
  }
}

variable "target_ip" {
  type = string
}

variable "target_port" {
  type = number
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_requesting_account_id  = true
}

resource "aws_vpc" "private" {
  cidr_block = "10.125.0.0/16"
}

resource "aws_subnet" "a" {
  vpc_id            = aws_vpc.private.id
  cidr_block        = "10.125.1.0/24"
  availability_zone = "us-east-1a"
}

resource "aws_subnet" "b" {
  vpc_id            = aws_vpc.private.id
  cidr_block        = "10.125.2.0/24"
  availability_zone = "us-east-1b"
}

resource "aws_security_group" "link" {
  name   = "tf-vpc-link"
  vpc_id = aws_vpc.private.id
}

resource "aws_lb" "private" {
  name               = "tf-vpclink-alb"
  load_balancer_type = "application"
  internal           = true
  subnets            = [aws_subnet.a.id, aws_subnet.b.id]
}

resource "aws_lb_target_group" "echo" {
  name        = "tf-vpclink-tg"
  port        = 80
  protocol    = "HTTP"
  vpc_id      = aws_vpc.private.id
  target_type = "ip"

  health_check {
    protocol = "HTTP"
    interval = 5
    timeout  = 2
  }
}

resource "aws_lb_target_group_attachment" "echo" {
  target_group_arn = aws_lb_target_group.echo.arn
  target_id        = var.target_ip
  port             = var.target_port
}

resource "aws_lb_listener" "http" {
  load_balancer_arn = aws_lb.private.arn
  port              = 80
  protocol          = "HTTP"

  default_action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.echo.arn
  }
}

resource "aws_apigatewayv2_vpc_link" "link" {
  name               = "tf-vpc-link"
  subnet_ids         = [aws_subnet.a.id, aws_subnet.b.id]
  security_group_ids = [aws_security_group.link.id]
}

resource "aws_apigatewayv2_api" "http" {
  name          = "tf-private-http"
  protocol_type = "HTTP"
}

resource "aws_apigatewayv2_integration" "alb" {
  api_id                 = aws_apigatewayv2_api.http.id
  integration_type       = "HTTP_PROXY"
  integration_method     = "ANY"
  connection_type        = "VPC_LINK"
  connection_id          = aws_apigatewayv2_vpc_link.link.id
  integration_uri        = aws_lb_listener.http.arn
  payload_format_version = "1.0"
}

resource "aws_apigatewayv2_route" "items" {
  api_id    = aws_apigatewayv2_api.http.id
  route_key = "GET /items"
  target    = "integrations/${aws_apigatewayv2_integration.alb.id}"
}

resource "aws_apigatewayv2_stage" "test" {
  api_id      = aws_apigatewayv2_api.http.id
  name        = "test"
  auto_deploy = true
  depends_on  = [aws_apigatewayv2_route.items]
}

resource "aws_api_gateway_rest_api" "rest" {
  name = "tf-private-rest"
}

resource "aws_api_gateway_resource" "orders" {
  rest_api_id = aws_api_gateway_rest_api.rest.id
  parent_id   = aws_api_gateway_rest_api.rest.root_resource_id
  path_part   = "orders"
}

resource "aws_api_gateway_method" "orders" {
  rest_api_id   = aws_api_gateway_rest_api.rest.id
  resource_id   = aws_api_gateway_resource.orders.id
  http_method   = "GET"
  authorization = "NONE"
}

resource "aws_api_gateway_integration" "orders" {
  rest_api_id             = aws_api_gateway_rest_api.rest.id
  resource_id             = aws_api_gateway_resource.orders.id
  http_method             = aws_api_gateway_method.orders.http_method
  type                    = "HTTP_PROXY"
  integration_http_method = "GET"
  uri                     = "http://orders.example.internal/backend/orders"
  connection_type         = "VPC_LINK"
  connection_id           = "$${stageVariables.vpcLinkV2Id}"
  integration_target      = aws_lb.private.arn
}

resource "aws_api_gateway_deployment" "rest" {
  rest_api_id = aws_api_gateway_rest_api.rest.id
  depends_on  = [aws_api_gateway_integration.orders]
}

resource "aws_api_gateway_stage" "prod" {
  rest_api_id   = aws_api_gateway_rest_api.rest.id
  deployment_id = aws_api_gateway_deployment.rest.id
  stage_name    = "prod"
  variables = {
    vpcLinkV2Id = aws_apigatewayv2_vpc_link.link.id
  }
}

output "http_invoke_url" {
  value = aws_apigatewayv2_stage.test.invoke_url
}

output "rest_invoke_url" {
  value = aws_api_gateway_stage.prod.invoke_url
}

output "vpc_link_id" {
  value = aws_apigatewayv2_vpc_link.link.id
}

output "target_group_arn" {
  value = aws_lb_target_group.echo.arn
}
