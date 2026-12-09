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

variable "delete_behavior" {
  type = string
}

variable "with_refused" {
  type    = bool
  default = false
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true

  endpoints {
    glue = var.endpoint
    iam  = var.endpoint
    s3   = var.endpoint
    sts  = var.endpoint
  }
}

resource "aws_s3_bucket" "data" {
  bucket = "tf-glue-crawler-data"
}

resource "aws_s3_object" "events" {
  bucket  = aws_s3_bucket.data.id
  key     = "events/day=01/part-0.json"
  content = "{\"id\":1,\"kind\":\"click\"}\n{\"id\":2,\"kind\":\"view\"}\n"
}

resource "aws_iam_role" "crawler" {
  name = "tf-glue-crawler"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "glue.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_iam_role_policy" "crawler" {
  name = "crawl"
  role = aws_iam_role.crawler.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["s3:GetObject", "s3:ListBucket", "glue:*", "logs:CreateLogGroup", "logs:CreateLogStream", "logs:PutLogEvents"]
      Resource = "*"
    }]
  })
}

resource "aws_glue_catalog_database" "crawled" {
  name = "tf_glue_crawled"
}

resource "aws_glue_crawler" "events" {
  name          = "tf-glue-crawler"
  role          = aws_iam_role.crawler.arn
  database_name = aws_glue_catalog_database.crawled.name
  table_prefix  = "tf_"

  s3_target {
    path        = "s3://${aws_s3_bucket.data.id}/events/"
    exclusions  = ["**.tmp"]
    sample_size = 10
  }

  schema_change_policy {
    update_behavior = "UPDATE_IN_DATABASE"
    delete_behavior = var.delete_behavior
  }

  recrawl_policy {
    recrawl_behavior = "CRAWL_EVERYTHING"
  }

  lineage_configuration {
    crawler_lineage_settings = "ENABLE"
  }

  configuration = jsonencode({
    Version = 1.0
    Grouping = {
      TableGroupingPolicy     = "CombineCompatibleSchemas"
      TableLevelConfiguration = 2
    }
    CrawlerOutput = {
      Tables = { AddOrUpdateBehavior = "MergeNewColumns", TableThreshold = 10 }
    }
  })

  depends_on = [aws_iam_role_policy.crawler, aws_s3_object.events]
}

resource "aws_glue_crawler" "refused" {
  count         = var.with_refused ? 1 : 0
  name          = "tf-glue-crawler-refused"
  role          = aws_iam_role.crawler.arn
  database_name = aws_glue_catalog_database.crawled.name

  s3_target {
    path = "s3://${aws_s3_bucket.data.id}/events/"
  }

  recrawl_policy {
    recrawl_behavior = "CRAWL_NEW_FOLDERS_ONLY"
  }
}

output "crawler_arn" {
  value = aws_glue_crawler.events.arn
}

output "delete_behavior" {
  value = aws_glue_crawler.events.schema_change_policy[0].delete_behavior
}

output "lineage" {
  value = aws_glue_crawler.events.lineage_configuration[0].crawler_lineage_settings
}

output "sample_size" {
  value = aws_glue_crawler.events.s3_target[0].sample_size
}
