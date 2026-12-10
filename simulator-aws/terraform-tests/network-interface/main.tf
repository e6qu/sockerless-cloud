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
  skip_requesting_account_id  = true

  endpoints {
    ec2 = var.endpoint
  }
}

resource "aws_vpc" "main" {
  cidr_block = "10.78.0.0/16"
}

resource "aws_subnet" "main" {
  vpc_id     = aws_vpc.main.id
  cidr_block = "10.78.1.0/24"
}

# The fck-nat floating ENI with source/dest check disabled. The SDK test
# covers attach and detach.
resource "aws_network_interface" "nat" {
  subnet_id         = aws_subnet.main.id
  description       = "fck-nat floating ENI"
  source_dest_check = false
}

output "eni_id" {
  value = aws_network_interface.nat.id
}

output "source_dest_check" {
  value = aws_network_interface.nat.source_dest_check
}

resource "aws_subnet" "server" {
  vpc_id     = aws_vpc.main.id
  cidr_block = "10.78.2.0/24"
}

resource "aws_security_group" "client" {
  name   = "nia-client"
  vpc_id = aws_vpc.main.id

  egress {
    from_port   = 0
    to_port     = 0
    protocol    = "-1"
    cidr_blocks = ["0.0.0.0/0"]
  }
}

resource "aws_security_group" "server" {
  name   = "nia-server"
  vpc_id = aws_vpc.main.id

  ingress {
    from_port       = 443
    to_port         = 443
    protocol        = "tcp"
    security_groups = [aws_security_group.client.id]
  }
}

resource "aws_network_interface" "client" {
  subnet_id       = aws_subnet.main.id
  security_groups = [aws_security_group.client.id]
}

resource "aws_network_interface" "server" {
  subnet_id       = aws_subnet.server.id
  security_groups = [aws_security_group.server.id]
}

# Reachability Analyzer traces each path through the security groups, the
# subnets' network ACLs and the route table.
resource "aws_ec2_network_insights_path" "https" {
  source           = aws_network_interface.client.id
  destination      = aws_network_interface.server.id
  protocol         = "tcp"
  destination_port = 443
}

resource "aws_ec2_network_insights_path" "ssh" {
  source           = aws_network_interface.client.id
  destination      = aws_network_interface.server.id
  protocol         = "tcp"
  destination_port = 22
}

resource "aws_ec2_network_insights_analysis" "https" {
  network_insights_path_id = aws_ec2_network_insights_path.https.id
}

data "aws_route_table" "main" {
  route_table_id = aws_vpc.main.main_route_table_id
}

resource "aws_ec2_network_insights_analysis" "https_through_main" {
  network_insights_path_id = aws_ec2_network_insights_path.https.id
  filter_in_arns           = [data.aws_route_table.main.arn]
}

resource "aws_ec2_network_insights_analysis" "ssh" {
  network_insights_path_id = aws_ec2_network_insights_path.ssh.id
}

output "https_path_found" {
  value = aws_ec2_network_insights_analysis.https.path_found
}

output "https_last_hop" {
  value = aws_ec2_network_insights_analysis.https.forward_path_components[length(aws_ec2_network_insights_analysis.https.forward_path_components) - 1].component[0].id
}

output "https_return_first_hop" {
  value = aws_ec2_network_insights_analysis.https.return_path_components[0].component[0].id
}

output "https_return_last_hop" {
  value = aws_ec2_network_insights_analysis.https.return_path_components[length(aws_ec2_network_insights_analysis.https.return_path_components) - 1].component[0].id
}

output "https_through_main_found" {
  value = aws_ec2_network_insights_analysis.https_through_main.path_found
}

output "client_eni_id" {
  value = aws_network_interface.client.id
}

output "server_eni_id" {
  value = aws_network_interface.server.id
}

output "ssh_path_found" {
  value = aws_ec2_network_insights_analysis.ssh.path_found
}

output "ssh_explanation" {
  value = aws_ec2_network_insights_analysis.ssh.explanations[0].explanation_code
}
