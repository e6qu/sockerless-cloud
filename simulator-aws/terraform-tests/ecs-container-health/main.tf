terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.75.0"
    }
  }
}

variable "endpoint" {
  type = string
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true

  endpoints {
    ecs = var.endpoint
    sts = var.endpoint
  }
}

resource "aws_ecs_cluster" "health" {
  name = "tf-container-health"
}

resource "aws_ecs_task_definition" "health" {
  family = "tf-container-health"
  container_definitions = jsonencode([{
    name        = "app"
    image       = "mirror.gcr.io/library/busybox:latest"
    memory      = 64
    essential   = true
    stopTimeout = 2
    command     = ["sleep", "3600"]
    healthCheck = {
      command  = ["CMD-SHELL", "exit 1"]
      interval = 5
      timeout  = 2
      retries  = 1
    }
  }])
}

resource "aws_ecs_service" "health" {
  name            = "tf-container-health"
  cluster         = aws_ecs_cluster.health.id
  task_definition = aws_ecs_task_definition.health.arn
  desired_count   = 1
}

output "cluster" {
  value = aws_ecs_cluster.health.name
}

output "service" {
  value = aws_ecs_service.health.name
}
