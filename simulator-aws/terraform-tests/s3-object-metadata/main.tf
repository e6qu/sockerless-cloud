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
    s3 = var.endpoint
  }
}

resource "aws_s3_bucket" "site" {
  bucket        = "tf-object-metadata"
  force_destroy = true
}

resource "aws_s3_object" "page" {
  bucket              = aws_s3_bucket.site.bucket
  key                 = "page.html"
  content             = "<p>page</p>"
  content_type        = "text/html"
  cache_control       = "max-age=300"
  content_disposition = "inline"
  content_language    = "en-GB"
  website_redirect    = "/moved.html"

  tags = {
    team = "web"
  }
}

# The default directives copy the system metadata and the source's tags,
# which the configuration declares so that the read-back matches; the website
# redirect location is set per object.
resource "aws_s3_object_copy" "copied" {
  bucket = aws_s3_bucket.site.bucket
  key    = "copied.html"
  source = "${aws_s3_bucket.site.bucket}/${aws_s3_object.page.key}"

  tags = {
    team = "web"
  }
}

resource "aws_s3_object_copy" "replaced" {
  bucket             = aws_s3_bucket.site.bucket
  key                = "replaced.html"
  source             = "${aws_s3_bucket.site.bucket}/${aws_s3_object.page.key}"
  metadata_directive = "REPLACE"
  content_type       = "text/plain"
  cache_control      = "no-cache"
  tagging_directive  = "REPLACE"

  tags = {
    stage = "copy"
  }
}

output "page_cache_control" {
  value = aws_s3_object.page.cache_control
}
output "page_website_redirect" {
  value = aws_s3_object.page.website_redirect
}
output "copied_cache_control" {
  value = aws_s3_object_copy.copied.cache_control
}
output "copied_content_language" {
  value = aws_s3_object_copy.copied.content_language
}
output "copied_website_redirect" {
  value = aws_s3_object_copy.copied.website_redirect
}
output "copied_tags" {
  value = jsonencode(aws_s3_object_copy.copied.tags_all)
}
output "replaced_cache_control" {
  value = aws_s3_object_copy.replaced.cache_control
}
output "replaced_tags" {
  value = jsonencode(aws_s3_object_copy.replaced.tags_all)
}
