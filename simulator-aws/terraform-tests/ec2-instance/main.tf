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

# The instance profile lets SSM Agent register the instance as a managed node,
# as AmazonSSMManagedInstanceCore does on AWS.
resource "aws_iam_role" "ssm" {
  name = "tf-ec2-instance-ssm"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "ec2.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_iam_role_policy" "ssm" {
  name = "ssm-managed-node"
  role = aws_iam_role.ssm.name
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["ssm:UpdateInstanceInformation", "ssmmessages:*", "ec2messages:*"]
      Resource = "*"
    }]
  })
}

resource "aws_iam_instance_profile" "ssm" {
  name = "tf-ec2-instance-ssm"
  role = aws_iam_role.ssm.name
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
  cidr_block = "10.218.0.0/16"
}

resource "aws_subnet" "main" {
  vpc_id     = aws_vpc.main.id
  cidr_block = "10.218.1.0/24"
}

resource "aws_instance" "golden" {
  ami                  = data.aws_ami.al2023.id
  instance_type        = "t3.micro"
  subnet_id            = aws_subnet.main.id
  iam_instance_profile = aws_iam_instance_profile.ssm.name
  user_data            = "#!/bin/sh\necho terraform-user-data-ran\n"

  depends_on = [aws_iam_role_policy.ssm]

  tags = {
    Name = "golden"
  }
}

resource "aws_ssm_association" "golden" {
  name = "AWS-RunShellScript"

  targets {
    key    = "InstanceIds"
    values = [aws_instance.golden.id]
  }

  parameters = {
    commands = "echo association-ran"
  }
}

output "association_id" {
  value = aws_ssm_association.golden.association_id
}

# An AMI over the same root filesystem that boots UEFI with a NitroTPM and
# seeds its instances' UEFI variable stores.
resource "aws_ami" "nitrotpm" {
  name                = "golden-nitrotpm"
  image_location      = data.aws_ami.al2023.image_location
  architecture        = "x86_64"
  root_device_name    = "/dev/xvda"
  virtualization_type = "hvm"
  boot_mode           = "uefi"
  tpm_support         = "v2.0"
  uefi_data           = "eJwFwQEKACAIA8Cv7GsWEyJDmNb7u6ucmwpWoSmZpw4ufeGZlo0gqlP8RX0PrQ=="
}

resource "aws_instance" "nitrotpm" {
  ami           = aws_ami.nitrotpm.id
  instance_type = "t3.micro"
  subnet_id     = aws_subnet.main.id
}

resource "aws_ami_from_instance" "golden" {
  name               = "golden-from-instance"
  source_instance_id = aws_instance.golden.id
}

# The clone runs in a targeted Capacity Reservation, taking its one slot.
resource "aws_ec2_capacity_reservation" "clone" {
  instance_type           = "t3.micro"
  instance_platform       = "Linux/UNIX"
  availability_zone       = aws_subnet.main.availability_zone
  instance_count          = 1
  instance_match_criteria = "targeted"
}

resource "aws_instance" "clone" {
  ami           = aws_ami_from_instance.golden.id
  instance_type = "t3.micro"
  subnet_id     = aws_subnet.main.id

  instance_initiated_shutdown_behavior = "terminate"

  capacity_reservation_specification {
    capacity_reservation_target {
      capacity_reservation_id = aws_ec2_capacity_reservation.clone.id
    }
  }
}

output "capacity_reservation_id" {
  value = aws_ec2_capacity_reservation.clone.id
}

output "clone_capacity_reservation_id" {
  value = aws_instance.clone.capacity_reservation_specification[0].capacity_reservation_target[0].capacity_reservation_id
}

output "ami_name" {
  value = data.aws_ami.al2023.name
}

output "ami_owner_alias" {
  value = data.aws_ami.al2023.image_owner_alias
}

# aws_instance exports no architecture; the image the instance booted from
# carries it.
output "golden_architecture" {
  value = data.aws_ami.al2023.architecture
}

output "golden_state" {
  value = aws_instance.golden.instance_state
}

output "captured_architecture" {
  value = aws_ami_from_instance.golden.architecture
}

output "clone_state" {
  value = aws_instance.clone.instance_state
}

output "clone_shutdown_behavior" {
  value = aws_instance.clone.instance_initiated_shutdown_behavior
}

output "golden_shutdown_behavior" {
  value = aws_instance.golden.instance_initiated_shutdown_behavior
}

output "clone_ami" {
  value = aws_instance.clone.ami
}

output "captured_ami" {
  value = aws_ami_from_instance.golden.id
}

output "nitrotpm_ami_boot_mode" {
  value = aws_ami.nitrotpm.boot_mode
}

output "nitrotpm_ami_tpm_support" {
  value = aws_ami.nitrotpm.tpm_support
}

output "nitrotpm_state" {
  value = aws_instance.nitrotpm.instance_state
}
