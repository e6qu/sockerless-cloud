terraform {
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "6.75.0"
    }
    archive = {
      source  = "hashicorp/archive"
      version = "2.8.1"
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
    iam            = var.endpoint
    lambda         = var.endpoint
    secretsmanager = var.endpoint
    sts            = var.endpoint
  }
}

resource "aws_iam_role" "rotation" {
  name = "tf-secrets-rotation"

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "lambda.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_iam_role_policy" "rotation" {
  role = aws_iam_role.rotation.name
  name = "rotate"

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect = "Allow"
        Action = [
          "secretsmanager:DescribeSecret",
          "secretsmanager:GetSecretValue",
          "secretsmanager:PutSecretValue",
          "secretsmanager:UpdateSecretVersionStage",
        ]
        Resource = aws_secretsmanager_secret.rotated.arn
      },
      {
        Effect   = "Allow"
        Action   = "secretsmanager:GetRandomPassword"
        Resource = "*"
      },
    ]
  })
}

# A rotation function in the shape of AWS's generic template.
data "archive_file" "rotation" {
  type        = "zip"
  output_path = "${path.module}/.terraform/rotation.zip"

  source {
    filename = "index.py"
    content  = <<-PY
      import boto3

      def handler(event, context):
          sm = boto3.client("secretsmanager")
          arn, token, step = event["SecretId"], event["ClientRequestToken"], event["Step"]
          stages = sm.describe_secret(SecretId=arn)["VersionIdsToStages"]
          if "AWSCURRENT" in stages[token]:
              return
          if step == "createSecret":
              try:
                  sm.get_secret_value(SecretId=arn, VersionId=token, VersionStage="AWSPENDING")
              except sm.exceptions.ResourceNotFoundException:
                  password = sm.get_random_password(ExcludePunctuation=True)["RandomPassword"]
                  sm.put_secret_value(SecretId=arn, ClientRequestToken=token, SecretString=password, VersionStages=["AWSPENDING"])
          elif step == "finishSecret":
              current = [v for v, s in stages.items() if "AWSCURRENT" in s][0]
              sm.update_secret_version_stage(SecretId=arn, VersionStage="AWSCURRENT", MoveToVersionId=token, RemoveFromVersionId=current)
    PY
  }
}

resource "aws_lambda_function" "rotation" {
  function_name    = "tf-secrets-rotation"
  role             = aws_iam_role.rotation.arn
  runtime          = "python3.12"
  handler          = "index.handler"
  filename         = data.archive_file.rotation.output_path
  source_code_hash = data.archive_file.rotation.output_base64sha256
  timeout          = 30
}

resource "aws_lambda_permission" "secrets_manager" {
  statement_id  = "SecretsManagerRotation"
  action        = "lambda:InvokeFunction"
  function_name = aws_lambda_function.rotation.function_name
  principal     = "secretsmanager.amazonaws.com"
}

resource "aws_secretsmanager_secret" "rotated" {
  name                    = "tf-secrets-rotation"
  recovery_window_in_days = 0
}

resource "aws_secretsmanager_secret_version" "initial" {
  secret_id     = aws_secretsmanager_secret.rotated.id
  secret_string = "initial"
}

resource "aws_secretsmanager_secret_rotation" "rotated" {
  secret_id           = aws_secretsmanager_secret.rotated.id
  rotation_lambda_arn = aws_lambda_function.rotation.arn

  rotation_rules {
    automatically_after_days = 30
  }

  depends_on = [
    aws_lambda_permission.secrets_manager,
    aws_iam_role_policy.rotation,
    aws_secretsmanager_secret_version.initial,
  ]
}

output "rotation_enabled" {
  value = tostring(aws_secretsmanager_secret_rotation.rotated.rotation_enabled)
}

output "rotation_lambda_arn" {
  value = aws_secretsmanager_secret_rotation.rotated.rotation_lambda_arn
}

output "function_arn" {
  value = aws_lambda_function.rotation.arn
}

output "automatically_after_days" {
  value = tostring(aws_secretsmanager_secret_rotation.rotated.rotation_rules[0].automatically_after_days)
}

resource "aws_secretsmanager_secret" "scheduled" {
  name                    = "tf-secrets-rotation-scheduled"
  recovery_window_in_days = 0
}

resource "aws_secretsmanager_secret_version" "scheduled" {
  secret_id     = aws_secretsmanager_secret.scheduled.id
  secret_string = "initial"
}

resource "aws_secretsmanager_secret_rotation" "scheduled" {
  secret_id           = aws_secretsmanager_secret.scheduled.id
  rotation_lambda_arn = aws_lambda_function.rotation.arn
  rotate_immediately  = false

  rotation_rules {
    schedule_expression = "cron(0 10 * * ? *)"
    duration            = "2h"
  }

  depends_on = [
    aws_lambda_permission.secrets_manager,
    aws_iam_role_policy.rotation,
    aws_secretsmanager_secret_version.scheduled,
  ]
}

output "schedule_expression" {
  value = aws_secretsmanager_secret_rotation.scheduled.rotation_rules[0].schedule_expression
}

output "duration" {
  value = aws_secretsmanager_secret_rotation.scheduled.rotation_rules[0].duration
}
