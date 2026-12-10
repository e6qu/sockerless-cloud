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

variable "warm_up_minutes" {
  type = number
}

variable "math_timezone" {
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
  skip_requesting_account_id  = true

  endpoints {
    cloudwatch = var.endpoint
  }
}

resource "aws_cloudwatch_metric_alarm" "settings" {
  alarm_name                            = "tf-alarm-settings"
  namespace                             = "Custom/SettingsTerraform"
  metric_name                           = "Latency"
  comparison_operator                   = "GreaterThanThreshold"
  evaluation_periods                    = 1
  period                                = 3600
  threshold                             = 100
  extended_statistic                    = "p99"
  evaluate_low_sample_count_percentiles = "ignore"

  evaluation_window {
    wall_clock_window {
      timezone = "America/New_York"
    }
  }

  warm_up_configuration {
    warm_up_period_duration_in_minutes              = var.warm_up_minutes
    only_start_evaluating_after_warm_up_period_ends = true
  }
}

resource "aws_cloudwatch_metric_alarm" "sliding" {
  alarm_name          = "tf-alarm-sliding-sum"
  namespace           = "Custom/SlidingWindowTerraform"
  metric_name         = "Bursts"
  comparison_operator = "GreaterThanThreshold"
  evaluation_periods  = 1
  period              = 300
  threshold           = 15
  statistic           = "Sum"
}

resource "aws_cloudwatch_metric_alarm" "math_wall_clock" {
  alarm_name          = "tf-alarm-math-wall-clock"
  comparison_operator = "GreaterThanThreshold"
  evaluation_periods  = 1
  threshold           = 1
  treat_missing_data  = "notBreaching"

  metric_query {
    id = "m1"
    metric {
      namespace   = "Custom/MathWallClockTerraform"
      metric_name = "Load"
      period      = 3600
      stat        = "Minimum"
    }
  }

  metric_query {
    id          = "e1"
    expression  = "m1 * 1"
    return_data = true
  }

  evaluation_window {
    wall_clock_window {
      timezone = var.math_timezone
    }
  }
}

resource "aws_cloudwatch_metric_alarm" "refused" {
  count               = var.with_refused ? 1 : 0
  alarm_name          = "tf-alarm-settings-refused"
  namespace           = "Custom/SettingsTerraform"
  metric_name         = "Latency"
  comparison_operator = "GreaterThanThreshold"
  evaluation_periods  = 1
  period              = 120
  threshold           = 100
  statistic           = "Maximum"

  evaluation_window {
    wall_clock_window {
      timezone = "UTC"
    }
  }
}

output "low_sample" {
  value = aws_cloudwatch_metric_alarm.settings.evaluate_low_sample_count_percentiles
}

output "timezone" {
  value = aws_cloudwatch_metric_alarm.settings.evaluation_window[0].wall_clock_window[0].timezone
}

output "warm_up_minutes" {
  value = aws_cloudwatch_metric_alarm.settings.warm_up_configuration[0].warm_up_period_duration_in_minutes
}
