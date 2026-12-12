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

data "aws_ami" "al2023" {
  most_recent = true
  owners      = ["amazon"]

  filter {
    name   = "name"
    values = ["al2023-ami-2023.*-kernel-6.1-x86_64"]
  }

  filter {
    name   = "architecture"
    values = ["x86_64"]
  }
}

resource "aws_vpc" "main" {
  cidr_block = "10.228.0.0/16"
}

resource "aws_subnet" "main" {
  vpc_id     = aws_vpc.main.id
  cidr_block = "10.228.1.0/24"
}

resource "aws_launch_template" "fleet" {
  name          = "tf-ec2-fleet"
  image_id      = data.aws_ami.al2023.id
  instance_type = "t3.micro"
}

# The instant fleet launches two instances of the launch template into the
# subnet its override names.
resource "aws_ec2_fleet" "fleet" {
  type                = "instant"
  terminate_instances = true

  launch_template_config {
    launch_template_specification {
      launch_template_id = aws_launch_template.fleet.id
      version            = aws_launch_template.fleet.latest_version
    }

    override {
      instance_type = "t3.small"
      subnet_id     = aws_subnet.main.id
    }
  }

  target_capacity_specification {
    default_target_capacity_type = "on-demand"
    total_target_capacity        = 2
  }
}

data "aws_instances" "fleet" {
  filter {
    name   = "tag:aws:ec2:fleet-id"
    values = [aws_ec2_fleet.fleet.id]
  }

  instance_state_names = ["pending", "running"]
}

data "aws_instance" "fleet" {
  instance_id = data.aws_instances.fleet.ids[0]
}

resource "aws_iam_role" "spot_fleet" {
  name = "tf-ec2-spot-fleet"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "spotfleet.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_spot_fleet_request" "fleet" {
  iam_fleet_role                      = aws_iam_role.spot_fleet.arn
  target_capacity                     = 1
  wait_for_fulfillment                = true
  terminate_instances_on_delete       = true
  terminate_instances_with_expiration = true

  launch_specification {
    ami           = data.aws_ami.al2023.id
    instance_type = "t3.micro"
    subnet_id     = aws_subnet.main.id
    spot_price    = "0.0104"
  }
}

resource "aws_spot_instance_request" "worker" {
  ami                  = data.aws_ami.al2023.id
  instance_type        = "t3.micro"
  subnet_id            = aws_subnet.main.id
  wait_for_fulfillment = true
}

output "fleet_state" {
  value = aws_ec2_fleet.fleet.fleet_state
}

output "fleet_fulfilled_capacity" {
  value = tostring(aws_ec2_fleet.fleet.fulfilled_capacity)
}

output "fleet_instance_count" {
  value = tostring(length(data.aws_instances.fleet.ids))
}

output "fleet_instance_type" {
  value = data.aws_instance.fleet.instance_type
}

output "fleet_instance_ami" {
  value = data.aws_instance.fleet.ami
}

output "fleet_instance_subnet" {
  value = data.aws_instance.fleet.subnet_id
}

output "subnet_id" {
  value = aws_subnet.main.id
}

output "ami_id" {
  value = data.aws_ami.al2023.id
}

output "spot_fleet_state" {
  value = aws_spot_fleet_request.fleet.spot_request_state
}

output "spot_request_state" {
  value = aws_spot_instance_request.worker.spot_request_state
}

output "spot_instance_id" {
  value = aws_spot_instance_request.worker.spot_instance_id
}
