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
    dynamodb = var.endpoint
    s3       = var.endpoint
  }
}

# force_destroy empties the bucket of the export's objects before deleting it.
resource "aws_s3_bucket" "transfer" {
  bucket        = "tf-dynamodb-transfer"
  force_destroy = true
}

resource "aws_s3_object" "orders" {
  bucket       = aws_s3_bucket.transfer.id
  key          = "source/orders.csv"
  content_type = "text/csv"
  content      = "order;total\nord-1;12\nord-2;30\nord-3;7\n"
}

# DynamoDB creates the table from the CSV in Amazon S3 and takes its key
# columns' types from the attribute definitions.
resource "aws_dynamodb_table" "orders" {
  name         = "tf-ddb-imported-orders"
  billing_mode = "PAY_PER_REQUEST"
  hash_key     = "order"

  attribute {
    name = "order"
    type = "S"
  }

  point_in_time_recovery {
    enabled                 = true
    recovery_period_in_days = 7
  }

  import_table {
    input_format = "CSV"
    input_format_options {
      csv {
        delimiter = ";"
      }
    }
    s3_bucket_source {
      bucket     = aws_s3_bucket.transfer.id
      key_prefix = "source/"
    }
  }

  depends_on = [aws_s3_object.orders]
}

resource "aws_dynamodb_table_export" "orders" {
  table_arn     = aws_dynamodb_table.orders.arn
  s3_bucket     = aws_s3_bucket.transfer.id
  s3_prefix     = "exports"
  export_format = "DYNAMODB_JSON"
}

output "table_arn" {
  value = aws_dynamodb_table.orders.arn
}
output "pitr_enabled" {
  value = tostring(aws_dynamodb_table.orders.point_in_time_recovery[0].enabled)
}
output "pitr_days" {
  value = tostring(aws_dynamodb_table.orders.point_in_time_recovery[0].recovery_period_in_days)
}
output "export_status" {
  value = aws_dynamodb_table_export.orders.export_status
}
output "export_item_count" {
  value = tostring(aws_dynamodb_table_export.orders.item_count)
}
output "export_manifest" {
  value = aws_dynamodb_table_export.orders.manifest_files_s3_key
}
