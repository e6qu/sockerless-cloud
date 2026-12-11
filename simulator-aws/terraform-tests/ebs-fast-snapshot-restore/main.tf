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

resource "aws_ebs_volume" "source" {
  availability_zone = "us-east-1a"
  size              = 8
}

resource "aws_ebs_snapshot" "source" {
  volume_id = aws_ebs_volume.source.id
}

resource "aws_ebs_fast_snapshot_restore" "a" {
  availability_zone = "us-east-1a"
  snapshot_id       = aws_ebs_snapshot.source.id
}

output "snapshot_id" {
  value = aws_ebs_snapshot.source.id
}

output "state" {
  value = aws_ebs_fast_snapshot_restore.a.state
}
