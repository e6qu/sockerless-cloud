terraform {
  backend "local" {}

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
  skip_metadata_api_check     = true
  skip_requesting_account_id  = true


  endpoints {
    ec2              = var.endpoint
    ecs              = var.endpoint
    sts              = var.endpoint
    ecr              = var.endpoint
    apigateway       = var.endpoint
    apigatewayv2     = var.endpoint
    servicediscovery = var.endpoint
    cloudfront       = var.endpoint
    acm              = var.endpoint
    acmpca           = var.endpoint
    route53          = var.endpoint
    wafv2            = var.endpoint
    amplify          = var.endpoint
    iam              = var.endpoint
    s3               = var.endpoint
    dynamodb         = var.endpoint
    efs              = var.endpoint
    events           = var.endpoint
    firehose         = var.endpoint
    kinesis          = var.endpoint
    kms              = var.endpoint
    lambda           = var.endpoint
    cloudwatchlogs   = var.endpoint
    cloudwatch       = var.endpoint
    elbv2            = var.endpoint
    autoscaling      = var.endpoint
    cloudtrail       = var.endpoint
    secretsmanager   = var.endpoint
    sqs              = var.endpoint
    ssm              = var.endpoint
    sfn              = var.endpoint
    codebuild        = var.endpoint
    glue             = var.endpoint
    batch            = var.endpoint
    appautoscaling   = var.endpoint
    scheduler        = var.endpoint
    budgets          = var.endpoint
    organizations    = var.endpoint
  }
}

data "aws_organizations_organization" "current" {}

resource "aws_kinesis_stream" "tf_stream" {
  name             = "tf-kinesis-stream"
  shard_count      = 1
  retention_period = 24

  stream_mode_details {
    stream_mode = "PROVISIONED"
  }

  tags = {
    env = "terraform"
  }
}

resource "aws_kinesis_stream_consumer" "tf_consumer" {
  name       = "tf-kinesis-consumer"
  stream_arn = aws_kinesis_stream.tf_stream.arn

  tags = {
    env = "terraform"
  }
}

data "aws_caller_identity" "current" {}

resource "aws_vpc" "tf_ec2_vpc" {
  cidr_block                       = "10.251.0.0/16"
  assign_generated_ipv6_cidr_block = true
}

# A dual stack subnet takes a /64 of the VPC's Amazon-provided IPv6 block.
resource "aws_subnet" "tf_ipv6_subnet" {
  vpc_id            = aws_vpc.tf_ec2_vpc.id
  cidr_block        = "10.251.3.0/24"
  ipv6_cidr_block   = cidrsubnet(aws_vpc.tf_ec2_vpc.ipv6_cidr_block, 8, 1)
  availability_zone = "us-east-1c"
}

# The association moves the subnet off the VPC's default network ACL; destroy
# moves it back.
resource "aws_network_acl" "tf_ec2_acl" {
  vpc_id = aws_vpc.tf_ec2_vpc.id
}

resource "aws_network_acl_association" "tf_ec2_acl" {
  network_acl_id = aws_network_acl.tf_ec2_acl.id
  subnet_id      = aws_subnet.tf_ipv6_subnet.id
}

# The provider adopts the default VPC and a default subnet through
# DescribeVpcs is-default and DescribeSubnets default-for-az rather than
# creating them.
resource "aws_default_vpc" "tf_default" {}

resource "aws_default_subnet" "tf_default_c" {
  availability_zone = "us-east-1c"
}

resource "aws_vpc_encryption_control" "tf_ec2_vpc" {
  vpc_id = aws_vpc.tf_ec2_vpc.id
  mode   = "monitor"

  tags = {
    env = "terraform"
  }
}

# The fck-nat lookup: the vpc-id filter, with the CIDR read from
# cidr_block_associations.
data "aws_vpc" "by_filter" {
  filter {
    name   = "vpc-id"
    values = [aws_vpc.tf_ec2_vpc.id]
  }
}

resource "aws_subnet" "tf_ec2_subnet" {
  vpc_id            = aws_vpc.tf_ec2_vpc.id
  cidr_block        = "10.251.1.0/24"
  availability_zone = "us-east-1a"
}

resource "aws_subnet" "tf_elbv2_subnet" {
  vpc_id            = aws_vpc.tf_ec2_vpc.id
  cidr_block        = "10.251.2.0/24"
  availability_zone = "us-east-1b"
}

resource "aws_security_group" "tf_ec2_sg" {
  name        = "tf-ec2-sg"
  description = "terraform ec2 instance coverage"
  vpc_id      = aws_vpc.tf_ec2_vpc.id
}

resource "aws_efs_file_system" "tf_efs" {
  creation_token   = "tf-efs-file-system"
  performance_mode = "generalPurpose"
  throughput_mode  = "bursting"
  encrypted        = true
}

data "aws_kms_alias" "tf_efs_default_key" {
  name       = "alias/aws/elasticfilesystem"
  depends_on = [aws_efs_file_system.tf_efs]
}

resource "aws_efs_mount_target" "tf_efs_mount" {
  file_system_id  = aws_efs_file_system.tf_efs.id
  subnet_id       = aws_subnet.tf_ec2_subnet.id
  security_groups = [aws_security_group.tf_ec2_sg.id]
}

resource "aws_efs_access_point" "tf_efs_ap" {
  file_system_id = aws_efs_file_system.tf_efs.id

  posix_user {
    uid = 1000
    gid = 1000
  }

  root_directory {
    path = "/terraform"
    creation_info {
      owner_uid   = 1000
      owner_gid   = 1000
      permissions = "755"
    }
  }
}

resource "aws_eip" "tf_nat_eip" {
  domain = "vpc"
}

resource "aws_nat_gateway" "tf_nat" {
  allocation_id = aws_eip.tf_nat_eip.id
  subnet_id     = aws_subnet.tf_ec2_subnet.id
}

resource "aws_route_table" "tf_nat_rt" {
  vpc_id = aws_vpc.tf_ec2_vpc.id

  route {
    cidr_block     = "0.0.0.0/0"
    nat_gateway_id = aws_nat_gateway.tf_nat.id
  }
}

resource "aws_lb" "tf_alb" {
  name               = "tf-alb"
  load_balancer_type = "application"
  internal           = false
  security_groups    = [aws_security_group.tf_ec2_sg.id]
  subnets            = [aws_subnet.tf_ec2_subnet.id, aws_subnet.tf_elbv2_subnet.id]
  idle_timeout       = 45

  tags = {
    env = "terraform"
  }
}

resource "aws_lb_target_group" "tf_alb_tg" {
  name        = "tf-alb-tg"
  port        = 80
  protocol    = "HTTP"
  vpc_id      = aws_vpc.tf_ec2_vpc.id
  target_type = "ip"

  health_check {
    path                = "/healthz"
    protocol            = "HTTP"
    interval            = 10
    timeout             = 5
    healthy_threshold   = 3
    unhealthy_threshold = 2
  }

  tags = {
    env = "terraform"
  }
}

resource "aws_lb_listener" "tf_alb_listener" {
  load_balancer_arn = aws_lb.tf_alb.arn
  port              = 80
  protocol          = "HTTP"

  default_action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.tf_alb_tg.arn
  }
}

# Host-header routing, the IAP-proxy ALB shape.
resource "aws_lb_listener_rule" "tf_alb_rule" {
  listener_arn = aws_lb_listener.tf_alb_listener.arn
  priority     = 100

  action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.tf_alb_tg.arn
  }

  condition {
    host_header {
      values = ["app.example.com"]
    }
  }
}

data "aws_ami" "al2023" {
  most_recent = true
  owners      = ["amazon"]

  filter {
    name   = "name"
    values = ["al2023-ami-2023.*-kernel-6.1-x86_64"]
  }
}

resource "aws_instance" "tf_vm" {
  ami           = data.aws_ami.al2023.id
  instance_type = "t3.micro"
  subnet_id     = aws_subnet.tf_ec2_subnet.id
  vpc_security_group_ids = [
    aws_security_group.tf_ec2_sg.id,
  ]

  tags = {
    Name = "tf-ec2-instance"
  }
}

resource "aws_ebs_volume" "tf_ebs" {
  availability_zone = "us-east-1a"
  size              = 1
  type              = "gp3"

  tags = {
    env = "terraform"
  }
}

resource "aws_volume_attachment" "tf_ebs_attachment" {
  device_name = "/dev/sdf"
  volume_id   = aws_ebs_volume.tf_ebs.id
  instance_id = aws_instance.tf_vm.id
}

resource "aws_ebs_snapshot" "tf_ebs_snapshot" {
  volume_id   = aws_ebs_volume.tf_ebs.id
  description = "terraform ebs snapshot coverage"

  tags = {
    env = "terraform"
  }

  depends_on = [aws_volume_attachment.tf_ebs_attachment]
}

resource "aws_cloudwatch_metric_alarm" "tf_alarm" {
  alarm_name          = "tf-alarm"
  alarm_description   = "terraform metric alarm coverage"
  comparison_operator = "GreaterThanThreshold"
  evaluation_periods  = 1
  metric_name         = "Errors"
  namespace           = "Custom/TF"
  period              = 60
  statistic           = "Sum"
  threshold           = 0
  treat_missing_data  = "notBreaching"

  tags = {
    env = "terraform"
  }
}

resource "aws_cloudwatch_composite_alarm" "tf_composite_alarm" {
  alarm_name        = "tf-composite-alarm"
  alarm_description = "terraform composite alarm coverage"
  alarm_rule        = "ALARM(${aws_cloudwatch_metric_alarm.tf_alarm.alarm_name}) AND NOT ALARM(\"${aws_cloudwatch_metric_alarm.tf_alarm_p99.alarm_name}\")"
}

resource "aws_cloudwatch_metric_alarm" "tf_alarm_p99" {
  alarm_name          = "tf-alarm-p99"
  alarm_description   = "terraform percentile alarm coverage"
  comparison_operator = "GreaterThanThreshold"
  evaluation_periods  = 3
  datapoints_to_alarm = 2
  metric_name         = "Latency"
  namespace           = "Custom/TF"
  period              = 300
  extended_statistic  = "p99"
  threshold           = 120000
  treat_missing_data  = "notBreaching"
}

resource "aws_cloudwatch_dashboard" "tf_dashboard" {
  dashboard_name = "tf-dash"
  dashboard_body = jsonencode({
    widgets = [{ type = "text", x = 0, y = 0, width = 6, height = 2, properties = { markdown = "hello" } }]
  })
}

resource "aws_ebs_snapshot_copy" "tf_ebs_snapshot_copy" {
  source_snapshot_id = aws_ebs_snapshot.tf_ebs_snapshot.id
  source_region      = "us-east-1"
  description        = "terraform ebs snapshot copy coverage"

  tags = {
    env = "terraform"
  }
}

resource "aws_ebs_volume" "tf_ebs_restored" {
  availability_zone = "us-east-1a"
  snapshot_id       = aws_ebs_snapshot.tf_ebs_snapshot.id
  type              = "gp3"

  tags = {
    env = "terraform"
  }
}

resource "aws_launch_configuration" "tf_asg_lc" {
  name_prefix   = "tf-asg-lc-"
  image_id      = data.aws_ami.al2023.id
  instance_type = "t3.micro"

  lifecycle {
    create_before_destroy = true
  }
}

resource "aws_autoscaling_group" "tf_asg" {
  name                 = "tf-asg"
  launch_configuration = aws_launch_configuration.tf_asg_lc.name
  min_size             = 1
  max_size             = 2
  desired_capacity     = 1
  vpc_zone_identifier  = [aws_subnet.tf_ec2_subnet.id]

  # A second plan reads the policy back through DescribeAutoScalingGroups.
  instance_maintenance_policy {
    min_healthy_percentage = 90
    max_healthy_percentage = 120
  }

  tag {
    key                 = "env"
    value               = "terraform"
    propagate_at_launch = true
  }

  # A second plan reads PropagateAtLaunch back through DescribeAutoScalingGroups.
  tag {
    key                 = "team"
    value               = "group-only"
    propagate_at_launch = false
  }
}

resource "aws_ecs_cluster" "main" {
  name = "tf-test-cluster"

  # Read back through DescribeClusters --include SETTINGS CONFIGURATIONS.
  setting {
    name  = "containerInsights"
    value = "enabled"
  }

  configuration {
    execute_command_configuration {
      kms_key_id = aws_kms_key.tf_kms.arn
      logging    = "DEFAULT"
    }
  }
}

resource "aws_ecs_cluster_capacity_providers" "main" {
  cluster_name       = aws_ecs_cluster.main.name
  capacity_providers = ["FARGATE", "FARGATE_SPOT"]

  default_capacity_provider_strategy {
    capacity_provider = "FARGATE"
    weight            = 1
    base              = 1
  }
}

# The provider waits for the service to reach ACTIVE with runningCount equal
# to desiredCount.
resource "aws_ecs_task_definition" "tf_runner" {
  family                   = "tf-runner"
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = "256"
  memory                   = "512"

  container_definitions = jsonencode([{
    name        = "app"
    stopTimeout = 2
    image       = "sockerless-container-command:aws-terraform"
    command     = ["hold"]
    essential   = true
  }])
}

# Bridge network mode shares the container instance's networking; it is
# EC2-only, since Fargate requires awsvpc.
resource "aws_ecs_task_definition" "tf_runner_bridge" {
  family       = "tf-runner-bridge"
  network_mode = "bridge"

  container_definitions = jsonencode([{
    name        = "app"
    stopTimeout = 2
    image       = "mirror.gcr.io/library/alpine:latest"
    essential   = true
  }])
}

resource "aws_ecs_service" "tf_runner" {
  name            = "tf-runner-svc"
  cluster         = aws_ecs_cluster.main.id
  task_definition = aws_ecs_task_definition.tf_runner.arn
  desired_count   = 1
  launch_type     = "FARGATE"

  network_configuration {
    subnets         = [aws_subnet.tf_ec2_subnet.id]
    security_groups = [aws_security_group.tf_ec2_sg.id]
  }

  service_registries {
    registry_arn = aws_service_discovery_service.tf_svc.arn
  }

  deployment_circuit_breaker {
    enable   = true
    rollback = true
  }

  alarms {
    alarm_names = [aws_cloudwatch_metric_alarm.tf_alarm.alarm_name]
    enable      = true
    rollback    = true
  }
}

resource "aws_appautoscaling_target" "ecs" {
  service_namespace  = "ecs"
  resource_id        = "service/${aws_ecs_cluster.main.name}/tf-runner-svc"
  scalable_dimension = "ecs:service:DesiredCount"
  min_capacity       = 1
  max_capacity       = 4
}

resource "aws_appautoscaling_policy" "ecs_cpu" {
  name               = "tf-runner-cpu-tt"
  policy_type        = "TargetTrackingScaling"
  service_namespace  = aws_appautoscaling_target.ecs.service_namespace
  resource_id        = aws_appautoscaling_target.ecs.resource_id
  scalable_dimension = aws_appautoscaling_target.ecs.scalable_dimension

  target_tracking_scaling_policy_configuration {
    target_value = 60
    predefined_metric_specification {
      predefined_metric_type = "ECSServiceAverageCPUUtilization"
    }
  }
}

resource "aws_ecr_pull_through_cache_rule" "docker_hub" {
  ecr_repository_prefix = "tf-docker-hub"
  upstream_registry_url = "registry-1.docker.io"
}

# The provider reads image_tag_mutability, image_scanning_configuration and
# encryption_configuration back on refresh.
resource "aws_ecr_repository" "tf_repo" {
  name                 = "tf-runner-repo"
  image_tag_mutability = "IMMUTABLE"

  image_scanning_configuration {
    scan_on_push = true
  }
}

# The simulator creates the namespace's Docker network only when an Amazon
# ECS task registration needs private DNS.
resource "aws_service_discovery_private_dns_namespace" "tf_svc_net" {
  name        = "tf-svc-net.local"
  vpc         = "vpc-sim"
  description = "terraform private namespace"

  tags = {
    env     = "terraform"
    purpose = "service-discovery"
  }
}

resource "aws_service_discovery_service" "tf_svc" {
  name = "tf-svc"

  dns_config {
    namespace_id   = aws_service_discovery_private_dns_namespace.tf_svc_net.id
    routing_policy = "MULTIVALUE"

    dns_records {
      ttl  = 10
      type = "A"
    }
  }

  tags = {
    tier = "web"
  }
}

resource "aws_service_discovery_instance" "tf_svc_instance" {
  instance_id = "tf-instance"
  service_id  = aws_service_discovery_service.tf_svc.id

  attributes = {
    AWS_INSTANCE_IPV4 = "10.20.30.40"
  }
}

# An HTTP namespace resolves through DiscoverInstances rather than DNS; its
# service's health is caller-reported.
resource "aws_service_discovery_http_namespace" "tf_http_ns" {
  name        = "tf-http-ns"
  description = "terraform http namespace"

  tags = {
    env = "terraform"
  }
}

resource "aws_service_discovery_service" "tf_http_svc" {
  name         = "tf-http-svc"
  namespace_id = aws_service_discovery_http_namespace.tf_http_ns.id

  # AWS Cloud Map deprecated this member but always returns the fixed value 1.
  health_check_custom_config {
    failure_threshold = 1
  }
}

# The Cloud Map data sources look up through ListNamespaces filtered by TYPE
# and NAME or HTTP_NAME, and ListServices filtered by NAMESPACE_ID.
data "aws_service_discovery_dns_namespace" "tf_svc_net_lookup" {
  name = aws_service_discovery_private_dns_namespace.tf_svc_net.name
  type = "DNS_PRIVATE"
}

data "aws_service_discovery_http_namespace" "tf_http_ns_lookup" {
  name = aws_service_discovery_http_namespace.tf_http_ns.name
}

data "aws_service_discovery_service" "tf_svc_lookup" {
  name         = aws_service_discovery_service.tf_svc.name
  namespace_id = aws_service_discovery_private_dns_namespace.tf_svc_net.id
}

resource "aws_cloudfront_origin_access_control" "tf_oac" {
  name                              = "tf-oac"
  description                       = "tf-test"
  origin_access_control_origin_type = "s3"
  signing_behavior                  = "always"
  signing_protocol                  = "sigv4"
}

resource "aws_cloudfront_cache_policy" "tf_cp" {
  name        = "tf-cache-policy"
  comment     = "tf-test cache policy"
  default_ttl = 86400
  max_ttl     = 31536000
  min_ttl     = 1

  parameters_in_cache_key_and_forwarded_to_origin {
    enable_accept_encoding_gzip   = true
    enable_accept_encoding_brotli = true

    headers_config {
      header_behavior = "none"
    }
    cookies_config {
      cookie_behavior = "none"
    }
    query_strings_config {
      query_string_behavior = "none"
    }
  }
}

resource "aws_cloudfront_origin_request_policy" "tf_orp" {
  name    = "tf-origin-request-policy"
  comment = "tf-test origin request policy"

  headers_config {
    header_behavior = "none"
  }
  cookies_config {
    cookie_behavior = "none"
  }
  query_strings_config {
    query_string_behavior = "none"
  }
}

resource "aws_iam_service_linked_role" "tf_slr_cloudfront" {
  aws_service_name = "cloudfront.amazonaws.com"
  custom_suffix    = "tftest"
  description      = "tf-test CloudFront SLR"
}

resource "aws_iam_openid_connect_provider" "tf_oidc" {
  url             = "https://oidc.eks.us-east-1.amazonaws.com/id/TFTESTOIDC"
  client_id_list  = ["sts.amazonaws.com"]
  thumbprint_list = ["9e99a48a9960b14926bb7f3b02e22da2b0ab7280"]
}

resource "aws_amplify_app" "tf_amplify" {
  name        = "tf-amplify"
  description = "tf-test Amplify app"
  platform    = "WEB"

  environment_variables = {
    ENV = "test"
  }

  enable_branch_auto_build = true
  enable_basic_auth        = false
}

resource "aws_amplify_branch" "tf_amplify_main" {
  app_id      = aws_amplify_app.tf_amplify.id
  branch_name = "main"
  framework   = "Next.js - SSR"
  stage       = "PRODUCTION"
}

resource "aws_amplify_webhook" "tf_amplify_hook" {
  app_id      = aws_amplify_app.tf_amplify.id
  branch_name = aws_amplify_branch.tf_amplify_main.branch_name
  description = "tf-test webhook"
}

resource "aws_amplify_backend_environment" "tf_amplify_be" {
  app_id           = aws_amplify_app.tf_amplify.id
  environment_name = "staging"
  stack_name       = "amplify-staging-stack"
}

# The domain association stays PENDING_VERIFICATION until its
# certificate-verification CNAME exists in a Route 53 zone covering the
# domain. The configuration creates the association without waiting, since the
# record comes from its exported certificate_verification_dns_record.
resource "aws_route53_zone" "tf_amplify_zone" {
  name = "tf-amplify.example.com"
}

resource "aws_amplify_domain_association" "tf_amplify_domain" {
  app_id                = aws_amplify_app.tf_amplify.id
  domain_name           = "tf-amplify.example.com"
  wait_for_verification = false

  sub_domain {
    branch_name = aws_amplify_branch.tf_amplify_main.branch_name
    prefix      = "www"
  }

  sub_domain {
    branch_name = aws_amplify_branch.tf_amplify_main.branch_name
    prefix      = ""
  }
}

resource "aws_route53_record" "tf_amplify_cert_verification" {
  zone_id = aws_route53_zone.tf_amplify_zone.zone_id
  name    = split(" ", aws_amplify_domain_association.tf_amplify_domain.certificate_verification_dns_record)[0]
  type    = split(" ", aws_amplify_domain_association.tf_amplify_domain.certificate_verification_dns_record)[1]
  ttl     = 300
  records = [split(" ", aws_amplify_domain_association.tf_amplify_domain.certificate_verification_dns_record)[2]]
}

resource "aws_wafv2_ip_set" "tf_ipset" {
  name               = "tf-ipset"
  description        = "tf-test IP allowlist"
  scope              = "CLOUDFRONT"
  ip_address_version = "IPV4"
  addresses          = ["203.0.113.0/24", "198.51.100.10/32"]
}

resource "aws_wafv2_web_acl" "tf_acl" {
  name        = "tf-acl"
  description = "tf-test WebACL"
  scope       = "CLOUDFRONT"

  default_action {
    allow {}
  }

  visibility_config {
    cloudwatch_metrics_enabled = true
    metric_name                = "tf-acl-metric"
    sampled_requests_enabled   = true
  }

  rule {
    name     = "block-ipset"
    priority = 1

    action {
      block {}
    }

    statement {
      ip_set_reference_statement {
        arn = aws_wafv2_ip_set.tf_ipset.arn
      }
    }

    visibility_config {
      cloudwatch_metrics_enabled = true
      metric_name                = "tf-acl-block"
      sampled_requests_enabled   = true
    }
  }
}

resource "aws_wafv2_web_acl_association" "tf_assoc" {
  resource_arn = aws_cloudfront_distribution.tf_dist.arn
  web_acl_arn  = aws_wafv2_web_acl.tf_acl.arn
}

resource "aws_wafv2_web_acl_association" "tf_amplify_assoc" {
  resource_arn = aws_amplify_app.tf_amplify.arn
  web_acl_arn  = aws_wafv2_web_acl.tf_acl.arn
}

resource "aws_sqs_queue" "tf_eventbridge_queue" {
  name = "tf-eventbridge-queue"
}

resource "aws_cloudwatch_event_bus" "tf_eventbridge_bus" {
  name = "tf-eventbridge-bus"

  tags = {
    env = "test"
  }
}

resource "aws_cloudwatch_event_permission" "tf_eventbridge_permission" {
  principal      = "123456789012"
  statement_id   = "tf-eventbridge-permission"
  action         = "events:PutEvents"
  event_bus_name = aws_cloudwatch_event_bus.tf_eventbridge_bus.name
}

resource "aws_cloudwatch_event_archive" "tf_eventbridge_archive" {
  name             = "tf-eventbridge-archive"
  event_source_arn = aws_cloudwatch_event_bus.tf_eventbridge_bus.arn
  description      = "tf-test EventBridge archive"
  event_pattern    = jsonencode({ source = ["sockerless.terraform.archive"] })
  retention_days   = 1
}

resource "aws_cloudwatch_event_rule" "tf_eventbridge_rule" {
  name          = "tf-eventbridge-rule"
  description   = "tf-test EventBridge rule"
  event_pattern = jsonencode({ source = ["sockerless.terraform"] })

  tags = {
    env = "test"
  }
}

resource "aws_cloudwatch_event_target" "tf_eventbridge_target" {
  rule      = aws_cloudwatch_event_rule.tf_eventbridge_rule.name
  target_id = "tf-eventbridge-queue"
  arn       = aws_sqs_queue.tf_eventbridge_queue.arn
}

resource "aws_cloudwatch_log_group" "tf_log_group" {
  name              = "/aws/sockerless/tf-log-group"
  retention_in_days = 7
  kms_key_id        = aws_kms_key.tf_kms.arn
}

# Its destroy calls ListPolicyVersions.
resource "aws_iam_policy" "tf_nat_policy" {
  name = "tf-nat-policy"
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["ec2:AssignPrivateIpAddresses", "ec2:DescribeNetworkInterfaces"]
      Resource = "*"
    }]
  })
  tags = {
    module = "fck-nat"
  }
}

resource "aws_api_gateway_rest_api" "tf_rest_api" {
  name        = "tf-rest-api"
  description = "terraform API Gateway REST API coverage"
}

resource "aws_api_gateway_rest_api" "tf_rest_api_regional" {
  name                         = "tf-rest-api-regional"
  binary_media_types           = ["image/png"]
  minimum_compression_size     = "1024"
  api_key_source               = "AUTHORIZER"
  disable_execute_api_endpoint = true

  endpoint_configuration {
    types = ["REGIONAL"]
  }
}

resource "aws_api_gateway_rest_api" "tf_rest_api_openapi" {
  name = "tf-rest-api-openapi"
  body = jsonencode({
    openapi = "3.0.1"
    info    = { title = "tf-rest-api-openapi", version = "1" }
    paths = {
      "/widgets/{id}" = {
        get = {
          operationId = "GetWidget"
          parameters  = [{ name = "id", in = "path", required = true, schema = { type = "string" } }]
          responses   = { "200" = { description = "ok" } }
          "x-amazon-apigateway-integration" = {
            type             = "mock"
            requestTemplates = { "application/json" = "{\"statusCode\":200}" }
            responses        = { default = { statusCode = "200" } }
          }
        }
      }
    }
  })
}

data "aws_api_gateway_resource" "tf_openapi_widgets" {
  rest_api_id = aws_api_gateway_rest_api.tf_rest_api_openapi.id
  path        = "/widgets"
}

data "aws_api_gateway_resource" "tf_openapi_widget" {
  rest_api_id = aws_api_gateway_rest_api.tf_rest_api_openapi.id
  path        = "/widgets/{id}"
}

resource "aws_api_gateway_deployment" "tf_openapi_deployment" {
  rest_api_id = aws_api_gateway_rest_api.tf_rest_api_openapi.id
  triggers    = { body = sha1(aws_api_gateway_rest_api.tf_rest_api_openapi.body) }
}

resource "aws_api_gateway_stage" "tf_openapi_stage" {
  rest_api_id   = aws_api_gateway_rest_api.tf_rest_api_openapi.id
  deployment_id = aws_api_gateway_deployment.tf_openapi_deployment.id
  stage_name    = "v1"
}

data "aws_api_gateway_export" "tf_openapi_export" {
  rest_api_id = aws_api_gateway_rest_api.tf_rest_api_openapi.id
  stage_name  = aws_api_gateway_stage.tf_openapi_stage.stage_name
  export_type = "oas30"
  accepts     = "application/json"
  parameters  = { extensions = "integrations" }
}

resource "aws_api_gateway_api_key" "tf_customer_key" {
  name        = "tf-customer-key"
  customer_id = "tf-customer"
}

data "aws_api_gateway_api_keys" "tf_customer_keys" {
  customer_id    = aws_api_gateway_api_key.tf_customer_key.customer_id
  include_values = true
}

resource "aws_api_gateway_resource" "tf_rest_resource" {
  rest_api_id = aws_api_gateway_rest_api.tf_rest_api.id
  parent_id   = aws_api_gateway_rest_api.tf_rest_api.root_resource_id
  path_part   = "tf"
}

resource "aws_api_gateway_method" "tf_rest_method" {
  rest_api_id   = aws_api_gateway_rest_api.tf_rest_api.id
  resource_id   = aws_api_gateway_resource.tf_rest_resource.id
  http_method   = "GET"
  authorization = "NONE"
}

resource "aws_api_gateway_integration" "tf_rest_integration" {
  rest_api_id          = aws_api_gateway_rest_api.tf_rest_api.id
  resource_id          = aws_api_gateway_resource.tf_rest_resource.id
  http_method          = aws_api_gateway_method.tf_rest_method.http_method
  type                 = "MOCK"
  passthrough_behavior = "WHEN_NO_MATCH"

  request_templates = {
    "application/json" = "{\"statusCode\":200}"
  }
}

resource "aws_api_gateway_method_response" "tf_rest_method_response" {
  rest_api_id = aws_api_gateway_rest_api.tf_rest_api.id
  resource_id = aws_api_gateway_resource.tf_rest_resource.id
  http_method = aws_api_gateway_method.tf_rest_method.http_method
  status_code = "200"

  response_models = {
    "application/json" = "Empty"
  }
}

resource "aws_api_gateway_integration_response" "tf_rest_integration_response" {
  rest_api_id = aws_api_gateway_rest_api.tf_rest_api.id
  resource_id = aws_api_gateway_resource.tf_rest_resource.id
  http_method = aws_api_gateway_method.tf_rest_method.http_method
  status_code = aws_api_gateway_method_response.tf_rest_method_response.status_code

  response_templates = {
    "application/json" = "{\"ok\":true}"
  }
}

resource "aws_api_gateway_request_validator" "tf_rest_validator" {
  rest_api_id                 = aws_api_gateway_rest_api.tf_rest_api.id
  name                        = "tf-params"
  validate_request_parameters = true
}

resource "aws_api_gateway_resource" "tf_rest_item" {
  rest_api_id = aws_api_gateway_rest_api.tf_rest_api.id
  parent_id   = aws_api_gateway_resource.tf_rest_resource.id
  path_part   = "{id}"
}

resource "aws_api_gateway_method" "tf_rest_item_get" {
  rest_api_id          = aws_api_gateway_rest_api.tf_rest_api.id
  resource_id          = aws_api_gateway_resource.tf_rest_item.id
  http_method          = "GET"
  authorization        = "NONE"
  operation_name       = "GetItem"
  request_validator_id = aws_api_gateway_request_validator.tf_rest_validator.id

  request_parameters = {
    "method.request.path.id" = true
  }
}

resource "aws_api_gateway_integration" "tf_rest_item_get" {
  rest_api_id             = aws_api_gateway_rest_api.tf_rest_api.id
  resource_id             = aws_api_gateway_resource.tf_rest_item.id
  http_method             = aws_api_gateway_method.tf_rest_item_get.http_method
  type                    = "HTTP"
  integration_http_method = "GET"
  uri                     = "https://items.example.com/{id}"
  cache_key_parameters    = ["method.request.path.id"]

  request_parameters = {
    "integration.request.path.id" = "method.request.path.id"
  }
}

resource "aws_api_gateway_deployment" "tf_rest_deployment" {
  rest_api_id = aws_api_gateway_rest_api.tf_rest_api.id
  description = "terraform API Gateway REST deployment"

  depends_on = [
    aws_api_gateway_integration.tf_rest_integration,
    aws_api_gateway_integration_response.tf_rest_integration_response,
    aws_api_gateway_integration.tf_rest_item_get,
  ]
}

resource "aws_api_gateway_stage" "tf_rest_stage" {
  rest_api_id   = aws_api_gateway_rest_api.tf_rest_api.id
  deployment_id = aws_api_gateway_deployment.tf_rest_deployment.id
  stage_name    = "tf"
}

resource "aws_apigatewayv2_api" "tf_http_api" {
  name          = "tf-http-api"
  protocol_type = "HTTP"
}

resource "aws_apigatewayv2_integration" "tf_http_integration" {
  api_id                 = aws_apigatewayv2_api.tf_http_api.id
  integration_type       = "HTTP_PROXY"
  integration_uri        = "https://example.com"
  integration_method     = "GET"
  payload_format_version = "1.0"
}

resource "aws_apigatewayv2_route" "tf_http_route" {
  api_id    = aws_apigatewayv2_api.tf_http_api.id
  route_key = "GET /tf"
  target    = "integrations/${aws_apigatewayv2_integration.tf_http_integration.id}"
}

resource "aws_apigatewayv2_deployment" "tf_http_deployment" {
  api_id      = aws_apigatewayv2_api.tf_http_api.id
  description = "terraform API Gateway v2 deployment"

  depends_on = [aws_apigatewayv2_route.tf_http_route]
}

resource "aws_apigatewayv2_stage" "tf_http_stage" {
  api_id        = aws_apigatewayv2_api.tf_http_api.id
  name          = "tf"
  deployment_id = aws_apigatewayv2_deployment.tf_http_deployment.id
  auto_deploy   = false

  tags = {
    consumer = "terraform"
  }
}

resource "aws_iam_role" "tf_lambda_role" {
  name = "tf-lambda-execution-role"

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "lambda.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_lambda_function" "tf_lambda" {
  function_name                  = "tf-lambda-image"
  role                           = aws_iam_role.tf_lambda_role.arn
  package_type                   = "Image"
  image_uri                      = "123456789012.dkr.ecr.us-east-1.amazonaws.com/sockerless-lambda-runtime-handler:aws-terraform"
  architectures                  = [var.lambda_architecture]
  memory_size                    = 128
  timeout                        = 3
  publish                        = true
  reserved_concurrent_executions = 5

  vpc_config {
    subnet_ids         = [aws_subnet.tf_ec2_subnet.id]
    security_group_ids = [aws_security_group.tf_ec2_sg.id]
  }

  tags = {
    env = "terraform"
  }
}

resource "aws_lambda_alias" "tf_lambda_live" {
  name             = "live"
  function_name    = aws_lambda_function.tf_lambda.function_name
  function_version = aws_lambda_function.tf_lambda.version
}

resource "aws_lambda_permission" "tf_lambda_events" {
  statement_id  = "AllowEventBridgeInvoke"
  action        = "lambda:InvokeFunction"
  function_name = aws_lambda_function.tf_lambda.function_name
  principal     = "events.amazonaws.com"
  source_arn    = aws_cloudwatch_event_rule.tf_eventbridge_rule.arn
}

resource "aws_lambda_function_url" "tf_lambda_url" {
  function_name      = aws_lambda_function.tf_lambda.function_name
  authorization_type = "NONE"
}

# A NONE function URL admits whoever the function's resource-based policy
# allows lambda:InvokeFunctionUrl under that auth type.
resource "aws_lambda_permission" "tf_lambda_url_public" {
  statement_id           = "AllowPublicFunctionUrl"
  action                 = "lambda:InvokeFunctionUrl"
  function_name          = aws_lambda_function.tf_lambda.function_name
  principal              = "*"
  function_url_auth_type = "NONE"
}

# AWS Lambda sends an asynchronous invocation's record to its destination as
# the execution role.
resource "aws_iam_role_policy" "tf_lambda_destination_policy" {
  name = "tf-lambda-destination"
  role = aws_iam_role.tf_lambda_role.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["sqs:SendMessage"]
      Resource = aws_sqs_queue.tf_eventbridge_queue.arn
    }]
  })
}

resource "aws_lambda_function_event_invoke_config" "tf_lambda_destinations" {
  function_name          = aws_lambda_function.tf_lambda.function_name
  maximum_retry_attempts = 0

  destination_config {
    on_success {
      destination = aws_sqs_queue.tf_eventbridge_queue.arn
    }
  }

  depends_on = [aws_iam_role_policy.tf_lambda_destination_policy]
}

output "lambda_event_invoke_config_destination" {
  value = aws_lambda_function_event_invoke_config.tf_lambda_destinations.destination_config[0].on_success[0].destination
}

output "eventbridge_queue_arn" {
  value = aws_sqs_queue.tf_eventbridge_queue.arn
}

resource "aws_scheduler_schedule" "tf_schedule" {
  name       = "tf-runner-schedule"
  group_name = "default"

  flexible_time_window {
    mode = "OFF"
  }

  schedule_expression = "rate(1 hour)"

  target {
    arn      = aws_lambda_function.tf_lambda.arn
    role_arn = aws_iam_role.tf_scheduler_role.arn
  }
}

resource "aws_iam_role" "tf_scheduler_role" {
  name = "tf-scheduler"

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "scheduler.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

data "aws_lambda_invocation" "tf_lambda_echo" {
  function_name = aws_lambda_function.tf_lambda.function_name

  input = jsonencode({
    source = "terraform"
  })
}

resource "aws_route53_zone" "tf_zone" {
  name    = "tf-route53.local"
  comment = "tf-test zone"
  tags = {
    Environment = "terraform"
  }
}

resource "aws_route53_record" "tf_a" {
  zone_id = aws_route53_zone.tf_zone.zone_id
  name    = "api.tf-route53.local"
  type    = "A"
  ttl     = 300
  records = ["203.0.113.42"]
}

resource "aws_route53_record" "tf_alias" {
  zone_id = aws_route53_zone.tf_zone.zone_id
  name    = "cdn.tf-route53.local"
  type    = "A"

  alias {
    name                   = aws_cloudfront_distribution.tf_dist.domain_name
    zone_id                = aws_cloudfront_distribution.tf_dist.hosted_zone_id
    evaluate_target_health = false
  }
}

resource "aws_acm_certificate" "tf_cert" {
  domain_name               = "tf-cert.example.com"
  subject_alternative_names = ["www.tf-cert.example.com"]
  validation_method         = "DNS"

  lifecycle {
    create_before_destroy = true
  }
}

resource "aws_cloudfront_function" "tf_fn" {
  name    = "tf-fn"
  runtime = "cloudfront-js-2.0"
  comment = "tf-test function"
  publish = true
  code    = <<-EOF
    function handler(event) {
      return event.request;
    }
  EOF
}

resource "aws_cloudfront_public_key" "tf_pk" {
  name        = "tf-pk"
  comment     = "tf-test public key"
  encoded_key = <<-EOF
    -----BEGIN PUBLIC KEY-----
    dGVzdC1rZXktYnl0ZXMtZm9yLXNpbXVsYXRvcg==
    -----END PUBLIC KEY-----
  EOF
}

resource "aws_cloudfront_key_group" "tf_kg" {
  name    = "tf-kg"
  comment = "tf-test key group"
  items   = [aws_cloudfront_public_key.tf_pk.id]
}

resource "aws_cloudfront_response_headers_policy" "tf_rhp" {
  name    = "tf-response-headers-policy"
  comment = "tf-test response headers policy"

  security_headers_config {
    content_type_options {
      override = true
    }
    frame_options {
      override     = true
      frame_option = "DENY"
    }
  }
}

resource "aws_cloudfront_distribution" "tf_dist" {
  enabled         = false # CloudFront deletes only a disabled distribution.
  is_ipv6_enabled = true
  comment         = "tf-test cloudfront"
  price_class     = "PriceClass_100"

  origin {
    domain_name              = "tf-origin.example.com"
    origin_id                = "tf-origin"
    origin_access_control_id = aws_cloudfront_origin_access_control.tf_oac.id

    custom_origin_config {
      http_port                = 80
      https_port               = 443
      origin_protocol_policy   = "https-only"
      origin_ssl_protocols     = ["TLSv1.2"]
      origin_read_timeout      = 30
      origin_keepalive_timeout = 5
    }
  }

  default_cache_behavior {
    target_origin_id       = "tf-origin"
    viewer_protocol_policy = "redirect-to-https"
    allowed_methods        = ["GET", "HEAD"]
    cached_methods         = ["GET", "HEAD"]

    forwarded_values {
      query_string = false
      cookies {
        forward = "none"
      }
    }

    min_ttl     = 0
    default_ttl = 0
    max_ttl     = 0
  }

  restrictions {
    geo_restriction {
      restriction_type = "none"
    }
  }

  viewer_certificate {
    cloudfront_default_certificate = true
  }
}

resource "aws_s3_bucket" "tf_bucket" {
  bucket        = "tf-test-runner-bucket"
  force_destroy = true

  tags = {
    env = "test"
  }
}

# Amazon Data Firehose assumes this role to write delivered records to S3.
resource "aws_iam_role" "tf_firehose_role" {
  name = "tf-firehose-delivery-role"

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect = "Allow"
      Principal = {
        Service = "firehose.amazonaws.com"
      }
      Action = "sts:AssumeRole"
    }]
  })
}

resource "aws_iam_role_policy" "tf_firehose_policy" {
  name = "tf-firehose-s3-delivery"
  role = aws_iam_role.tf_firehose_role.name

  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect = "Allow"
      Action = [
        "s3:GetBucketLocation",
        "s3:ListBucket",
        "s3:PutObject",
      ]
      Resource = [
        aws_s3_bucket.tf_bucket.arn,
        "${aws_s3_bucket.tf_bucket.arn}/*",
      ]
    }]
  })
}

resource "aws_kinesis_firehose_delivery_stream" "tf_firehose" {
  name        = "tf-firehose-stream"
  destination = "extended_s3"
  depends_on  = [aws_iam_role_policy.tf_firehose_policy]

  extended_s3_configuration {
    role_arn           = aws_iam_role.tf_firehose_role.arn
    bucket_arn         = aws_s3_bucket.tf_bucket.arn
    prefix             = "firehose/"
    buffering_interval = 0
    buffering_size     = 1
    compression_format = "UNCOMPRESSED"
  }

  tags = {
    env = "terraform"
  }
}

# A root CA activates through create, CSR, issue and import, each a separate
# resource.
resource "aws_acmpca_certificate_authority" "tf_root_ca" {
  type                            = "ROOT"
  permanent_deletion_time_in_days = 7

  certificate_authority_configuration {
    key_algorithm     = "RSA_2048"
    signing_algorithm = "SHA256WITHRSA"

    subject {
      common_name  = "Terraform Root CA"
      organization = "Sockerless"
    }
  }

  tags = {
    env = "terraform"
  }
}

resource "aws_acmpca_certificate" "tf_root_ca" {
  certificate_authority_arn   = aws_acmpca_certificate_authority.tf_root_ca.arn
  certificate_signing_request = aws_acmpca_certificate_authority.tf_root_ca.certificate_signing_request
  signing_algorithm           = "SHA256WITHRSA"
  template_arn                = "arn:aws:acm-pca:::template/RootCACertificate/V1"

  validity {
    type  = "YEARS"
    value = 10
  }
}

resource "aws_acmpca_certificate_authority_certificate" "tf_root_ca" {
  certificate_authority_arn = aws_acmpca_certificate_authority.tf_root_ca.arn
  certificate               = aws_acmpca_certificate.tf_root_ca.certificate
  certificate_chain         = aws_acmpca_certificate.tf_root_ca.certificate_chain
}

resource "aws_cloudtrail" "tf_trail" {
  depends_on                    = [aws_s3_bucket_policy.tf_bucket_policy]
  name                          = "tf-trail"
  s3_bucket_name                = aws_s3_bucket.tf_bucket.id
  s3_key_prefix                 = "trail-logs"
  enable_logging                = false
  include_global_service_events = false

  tags = {
    env = "terraform"
  }
}

resource "aws_s3_bucket" "tf_bucket_replication_dest" {
  bucket        = "tf-test-replication-dest"
  force_destroy = true
}

resource "aws_s3_bucket" "tf_bucket_acl_target" {
  bucket        = "tf-test-acl-bucket"
  force_destroy = true
}

resource "aws_s3_bucket" "tf_bucket_object_lock" {
  bucket              = "tf-test-object-lock-bucket"
  force_destroy       = true
  object_lock_enabled = true
}

# Each bucket subresource is a distinct `PUT /{bucket}?<subresource>`, which
# the provider reads back with the matching GET.

resource "aws_s3_bucket_versioning" "tf_bucket_versioning" {
  bucket = aws_s3_bucket.tf_bucket.id
  versioning_configuration {
    status = "Enabled"
  }
}

resource "aws_s3_bucket_lifecycle_configuration" "tf_bucket_lifecycle" {
  bucket = aws_s3_bucket.tf_bucket.id
  rule {
    id     = "expire-30d"
    status = "Enabled"
    filter {
      prefix = ""
    }
    expiration {
      days = 30
    }
  }
}

resource "aws_s3_bucket_cors_configuration" "tf_bucket_cors" {
  bucket = aws_s3_bucket.tf_bucket.id
  cors_rule {
    allowed_methods = ["GET", "PUT"]
    allowed_origins = ["https://app.example.com"]
    allowed_headers = ["*"]
    max_age_seconds = 3000
  }
}

resource "aws_s3_bucket_server_side_encryption_configuration" "tf_bucket_sse" {
  bucket = aws_s3_bucket.tf_bucket.id
  rule {
    apply_server_side_encryption_by_default {
      sse_algorithm = "AES256"
    }
  }
}

resource "aws_s3_bucket_website_configuration" "tf_bucket_website" {
  bucket = aws_s3_bucket.tf_bucket.id
  index_document {
    suffix = "index.html"
  }
}

# The bucket also receives tf-trail's log files, so it carries the two
# statements cloudtrail-s3-bucket-policy gives a trail's bucket.
resource "aws_s3_bucket_policy" "tf_bucket_policy" {
  bucket = aws_s3_bucket.tf_bucket.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [
      {
        Effect    = "Allow"
        Principal = { AWS = "arn:aws:iam::${data.aws_caller_identity.current.account_id}:root" }
        Action    = "s3:GetObject"
        Resource  = "${aws_s3_bucket.tf_bucket.arn}/*"
      },
      {
        Sid       = "AWSCloudTrailAclCheck20150319"
        Effect    = "Allow"
        Principal = { Service = "cloudtrail.amazonaws.com" }
        Action    = "s3:GetBucketAcl"
        Resource  = aws_s3_bucket.tf_bucket.arn
        Condition = {
          StringEquals = { "aws:SourceArn" = "arn:aws:cloudtrail:us-east-1:${data.aws_caller_identity.current.account_id}:trail/tf-trail" }
        }
      },
      {
        Sid       = "AWSCloudTrailWrite20150319"
        Effect    = "Allow"
        Principal = { Service = "cloudtrail.amazonaws.com" }
        Action    = "s3:PutObject"
        Resource  = "${aws_s3_bucket.tf_bucket.arn}/trail-logs/AWSLogs/${data.aws_caller_identity.current.account_id}/*"
        Condition = {
          StringEquals = {
            "s3:x-amz-acl"  = "bucket-owner-full-control"
            "aws:SourceArn" = "arn:aws:cloudtrail:us-east-1:${data.aws_caller_identity.current.account_id}:trail/tf-trail"
          }
        }
      },
    ]
  })
}

resource "aws_s3_bucket_replication_configuration" "tf_bucket_replication" {
  depends_on = [aws_s3_bucket_versioning.tf_bucket_versioning]
  bucket     = aws_s3_bucket.tf_bucket.id
  role       = "arn:aws:iam::000000000001:role/s3-replication"

  rule {
    id       = "replicate-logs"
    priority = 1
    status   = "Enabled"
    filter {
      prefix = "logs/"
    }
    delete_marker_replication {
      status = "Disabled"
    }
    destination {
      bucket = aws_s3_bucket.tf_bucket_replication_dest.arn
    }
  }
}

resource "aws_s3_bucket_logging" "tf_bucket_logging" {
  bucket        = aws_s3_bucket.tf_bucket.id
  target_bucket = aws_s3_bucket.tf_bucket.id
  target_prefix = "logs/"
}

resource "aws_s3_bucket_ownership_controls" "tf_bucket_acl_ownership" {
  bucket = aws_s3_bucket.tf_bucket_acl_target.id
  rule {
    object_ownership = "ObjectWriter"
  }
}

resource "aws_s3_bucket_acl" "tf_bucket_acl" {
  depends_on = [aws_s3_bucket_ownership_controls.tf_bucket_acl_ownership]
  bucket     = aws_s3_bucket.tf_bucket_acl_target.id
  acl        = "private"
}

resource "aws_s3_bucket_request_payment_configuration" "tf_bucket_request_payment" {
  bucket = aws_s3_bucket.tf_bucket.id
  payer  = "Requester"
}

resource "aws_s3_bucket_accelerate_configuration" "tf_bucket_accelerate" {
  bucket = aws_s3_bucket.tf_bucket.id
  status = "Enabled"
}

resource "aws_s3_bucket_public_access_block" "tf_bucket_pab" {
  bucket                  = aws_s3_bucket.tf_bucket.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}

resource "aws_s3_bucket_ownership_controls" "tf_bucket_ownership" {
  bucket = aws_s3_bucket.tf_bucket.id
  rule {
    object_ownership = "BucketOwnerEnforced"
  }
}

resource "aws_sqs_queue_policy" "tf_eventbridge_queue_s3" {
  queue_url = aws_sqs_queue.tf_eventbridge_queue.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "s3.amazonaws.com" }
      Action    = "sqs:SendMessage"
      Resource  = aws_sqs_queue.tf_eventbridge_queue.arn
      Condition = { ArnLike = { "aws:SourceArn" = aws_s3_bucket.tf_bucket.arn } }
    }]
  })
}

resource "aws_s3_bucket_notification" "tf_bucket_notification" {
  bucket     = aws_s3_bucket.tf_bucket.id
  depends_on = [aws_sqs_queue_policy.tf_eventbridge_queue_s3]
  queue {
    id        = "queue-created"
    queue_arn = aws_sqs_queue.tf_eventbridge_queue.arn
    events    = ["s3:ObjectCreated:Put"]
  }
}

resource "aws_s3_bucket_object_lock_configuration" "tf_bucket_object_lock" {
  bucket              = aws_s3_bucket.tf_bucket_object_lock.id
  object_lock_enabled = "Enabled"
  rule {
    default_retention {
      mode = "GOVERNANCE"
      days = 1
    }
  }
}

resource "aws_s3_bucket_intelligent_tiering_configuration" "tf_bucket_intelligent_tiering" {
  bucket = aws_s3_bucket.tf_bucket.id
  name   = "archive-tier"
  status = "Enabled"
  tiering {
    access_tier = "ARCHIVE_ACCESS"
    days        = 90
  }
}

resource "aws_s3_bucket_inventory" "tf_bucket_inventory" {
  bucket                   = aws_s3_bucket.tf_bucket.id
  name                     = "inventory-current"
  included_object_versions = "Current"
  destination {
    bucket {
      bucket_arn = aws_s3_bucket.tf_bucket.arn
      format     = "CSV"
    }
  }
  schedule {
    frequency = "Daily"
  }
}

resource "aws_s3_bucket_analytics_configuration" "tf_bucket_analytics" {
  bucket = aws_s3_bucket.tf_bucket.id
  name   = "analytics-all"
  storage_class_analysis {
    data_export {
      output_schema_version = "V_1"
      destination {
        s3_bucket_destination {
          bucket_arn = aws_s3_bucket.tf_bucket.arn
          format     = "CSV"
        }
      }
    }
  }
}

resource "aws_s3_bucket_metric" "tf_bucket_metric" {
  bucket = aws_s3_bucket.tf_bucket.id
  name   = "metrics-prefix"
  filter {
    prefix = "logs/"
  }
}

resource "aws_dynamodb_table" "tf_table" {
  name         = "tf-test-table"
  hash_key     = "LockID"
  billing_mode = "PAY_PER_REQUEST"

  attribute {
    name = "LockID"
    type = "S"
  }
  attribute {
    name = "GSI1PK"
    type = "S"
  }

  # The provider waits for the GSI's IndexStatus to reach ACTIVE.
  global_secondary_index {
    name = "GSI1"
    key_schema {
      attribute_name = "GSI1PK"
      key_type       = "HASH"
    }
    projection_type = "ALL"
  }

  # These settings go through their own DynamoDB APIs and provider waiters.
  ttl {
    attribute_name = "ExpiresAt"
    enabled        = true
  }

  point_in_time_recovery {
    enabled = true
  }

  tags = {
    env        = "terraform"
    managed-by = "sockerless"
  }
}

resource "aws_kms_key" "tf_kms" {
  description             = "tf-test runner KMS key"
  deletion_window_in_days = 7
  enable_key_rotation     = true
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Sid      = "EnableIamUserPermissions"
      Effect   = "Allow"
      Action   = "kms:*"
      Resource = "*"
      Principal = {
        AWS = "arn:aws:iam::123456789012:root"
      }
    }]
  })

  # The provider polls ListResourceTags until the tags appear.
  tags = {
    env        = "terraform"
    managed-by = "sockerless"
  }
}

resource "aws_kms_key" "tf_kms_ed25519" {
  description              = "tf-test Ed25519 signing key"
  deletion_window_in_days  = 7
  customer_master_key_spec = "ECC_NIST_EDWARDS25519"
  key_usage                = "SIGN_VERIFY"
}

data "aws_kms_public_key" "tf_kms_ed25519" {
  key_id = aws_kms_key.tf_kms_ed25519.key_id
}

resource "aws_kms_key" "tf_kms_mldsa" {
  description              = "tf-test ML-DSA signing key"
  deletion_window_in_days  = 7
  customer_master_key_spec = "ML_DSA_65"
  key_usage                = "SIGN_VERIFY"
}

data "aws_kms_public_key" "tf_kms_mldsa" {
  key_id = aws_kms_key.tf_kms_mldsa.key_id
}

resource "aws_kms_key" "tf_kms_sm2" {
  description              = "tf-test SM2 encryption key"
  deletion_window_in_days  = 7
  customer_master_key_spec = "SM2"
  key_usage                = "ENCRYPT_DECRYPT"
}

data "aws_kms_public_key" "tf_kms_sm2" {
  key_id = aws_kms_key.tf_kms_sm2.key_id
}

resource "aws_kms_key" "tf_kms_secp256k1" {
  description              = "tf-test secp256k1 signing key"
  deletion_window_in_days  = 7
  customer_master_key_spec = "ECC_SECG_P256K1"
  key_usage                = "SIGN_VERIFY"
}

data "aws_kms_public_key" "tf_kms_secp256k1" {
  key_id = aws_kms_key.tf_kms_secp256k1.key_id
}

resource "aws_kms_ciphertext" "tf_kms_bound" {
  key_id    = aws_kms_key.tf_kms.key_id
  plaintext = "bound to its encryption context"
  context = {
    purpose = "terraform"
  }
}

data "aws_kms_secrets" "tf_kms_bound" {
  secret {
    name    = "bound"
    payload = aws_kms_ciphertext.tf_kms_bound.ciphertext_blob
    context = {
      purpose = "terraform"
    }
  }
}

resource "aws_kms_alias" "tf_kms_alias" {
  name          = "alias/tf-test-runner"
  target_key_id = aws_kms_key.tf_kms.key_id
}

resource "aws_kms_grant" "tf_kms_grant" {
  name              = "tf-runner-grant"
  key_id            = aws_kms_key.tf_kms.key_id
  grantee_principal = "arn:aws:iam::000000000000:role/tf-kms-grantee"
  operations        = ["Decrypt", "GenerateDataKey"]
}

resource "aws_secretsmanager_secret" "tf_secret" {
  name                    = "tf-test-runner-secret"
  recovery_window_in_days = 0

  replica {
    region = "us-west-2"
  }
}

resource "aws_secretsmanager_secret_version" "tf_secret_v1" {
  secret_id     = aws_secretsmanager_secret.tf_secret.id
  secret_string = "tf-test-runner-secret-payload"
}

# A version staged AWSPENDING, as a rotation stages it, leaves AWSCURRENT on
# the first version.
resource "aws_secretsmanager_secret_version" "tf_secret_pending" {
  secret_id      = aws_secretsmanager_secret.tf_secret.id
  secret_string  = "tf-test-runner-secret-pending"
  version_stages = ["AWSPENDING"]

  depends_on = [aws_secretsmanager_secret_version.tf_secret_v1]
}

data "aws_secretsmanager_secret_version" "tf_secret_current" {
  secret_id = aws_secretsmanager_secret.tf_secret.id

  depends_on = [aws_secretsmanager_secret_version.tf_secret_pending]
}

resource "aws_ssm_parameter" "tf_param" {
  name  = "/tf-test/runner/config"
  type  = "String"
  value = "tf-test-config-value"
}

resource "aws_ssm_parameter" "tf_secure_param" {
  name        = "/tf-test/runner/token"
  type        = "SecureString"
  value       = "tf-test-token-value"
  description = "token the runner reads"
}

resource "aws_ssm_parameter" "tf_advanced_param" {
  name           = "/tf-test/runner/bundle"
  type           = "String"
  tier           = "Advanced"
  insecure_value = join("", [for i in range(1000) : "bundle"])
}

data "aws_ssm_parameter" "tf_secure_sealed" {
  name            = aws_ssm_parameter.tf_secure_param.name
  with_decryption = false
}

data "aws_ssm_parameter" "tf_secure_opened" {
  name = aws_ssm_parameter.tf_secure_param.name
}

data "aws_ssm_parameter" "tf_param_v1" {
  name = "${aws_ssm_parameter.tf_param.name}:${aws_ssm_parameter.tf_param.version}"
}

output "cloudfront_arn" {
  value = aws_cloudfront_distribution.tf_dist.arn
}
output "cloudfront_domain_name" {
  value = aws_cloudfront_distribution.tf_dist.domain_name
}
output "cloudfront_hosted_zone_id" {
  value = aws_cloudfront_distribution.tf_dist.hosted_zone_id
}
output "acm_certificate_arn" {
  value = aws_acm_certificate.tf_cert.arn
}
output "wafv2_assoc_resource_arn" {
  value = aws_wafv2_web_acl_association.tf_assoc.resource_arn
}
output "wafv2_amplify_assoc_resource_arn" {
  value = aws_wafv2_web_acl_association.tf_amplify_assoc.resource_arn
}
output "wafv2_assoc_webacl_arn" {
  value = aws_wafv2_web_acl_association.tf_assoc.web_acl_arn
}
output "route53_alias_target_name" {
  value = aws_route53_record.tf_alias.alias[0].name
}
output "route53_alias_target_zone_id" {
  value = aws_route53_record.tf_alias.alias[0].zone_id
}
output "apigateway_rest_api_id" {
  value = aws_api_gateway_rest_api.tf_rest_api.id
}
output "apigateway_rest_resource_path" {
  value = aws_api_gateway_resource.tf_rest_resource.path
}
output "apigateway_rest_stage_name" {
  value = aws_api_gateway_stage.tf_rest_stage.stage_name
}
output "apigatewayv2_api_id" {
  value = aws_apigatewayv2_api.tf_http_api.id
}
output "apigatewayv2_route_key" {
  value = aws_apigatewayv2_route.tf_http_route.route_key
}
output "apigatewayv2_stage_name" {
  value = aws_apigatewayv2_stage.tf_http_stage.name
}
output "appautoscaling_target_resource_id" {
  value = aws_appautoscaling_target.ecs.resource_id
}
output "appautoscaling_policy_arn" {
  value = aws_appautoscaling_policy.ecs_cpu.arn
}
output "scheduler_schedule_arn" {
  value = aws_scheduler_schedule.tf_schedule.arn
}
output "ecs_service_name" {
  value = aws_ecs_service.tf_runner.name
}

output "ecs_service_registry_arn" {
  value = one(aws_ecs_service.tf_runner.service_registries).registry_arn
}
output "ecs_cluster_capacity_providers" {
  value = join(",", sort(aws_ecs_cluster_capacity_providers.main.capacity_providers))
}
output "ecs_task_definition_bridge_network_mode" {
  value = aws_ecs_task_definition.tf_runner_bridge.network_mode
}
output "lambda_function_arn" {
  value = aws_lambda_function.tf_lambda.arn
}
output "lambda_function_version" {
  value = aws_lambda_function.tf_lambda.version
}
output "lambda_alias_arn" {
  value = aws_lambda_alias.tf_lambda_live.arn
}
output "lambda_function_url" {
  value = aws_lambda_function_url.tf_lambda_url.function_url
}
output "lambda_invocation_result" {
  value = data.aws_lambda_invocation.tf_lambda_echo.result
}
output "lambda_reserved_concurrent_executions" {
  value = tostring(aws_lambda_function.tf_lambda.reserved_concurrent_executions)
}
output "amplify_app_arn" {
  value = aws_amplify_app.tf_amplify.arn
}
output "elbv2_lb_arn" {
  value = aws_lb.tf_alb.arn
}
data "aws_lb_hosted_zone_id" "tf_alb" {}

output "elbv2_lb_zone_id" {
  value = aws_lb.tf_alb.zone_id
}

output "elbv2_lb_region_zone_id" {
  value = data.aws_lb_hosted_zone_id.tf_alb.id
}

output "elbv2_lb_dns_name" {
  value = aws_lb.tf_alb.dns_name
}
output "elbv2_lb_idle_timeout" {
  value = tostring(aws_lb.tf_alb.idle_timeout)
}
output "elbv2_target_group_arn" {
  value = aws_lb_target_group.tf_alb_tg.arn
}
output "elbv2_listener_arn" {
  value = aws_lb_listener.tf_alb_listener.arn
}
output "elbv2_listener_rule_arn" {
  value = aws_lb_listener_rule.tf_alb_rule.arn
}
output "kms_grant_id" {
  value = aws_kms_grant.tf_kms_grant.grant_id
}
output "ecr_repository_url" {
  value = aws_ecr_repository.tf_repo.repository_url
}
output "ecr_repository_tag_mutability" {
  value = aws_ecr_repository.tf_repo.image_tag_mutability
}
output "data_vpc_cidr" {
  value = data.aws_vpc.by_filter.cidr_block
}
output "data_vpc_id" {
  value = data.aws_vpc.by_filter.id
}
output "iam_nat_policy_arn" {
  value = aws_iam_policy.tf_nat_policy.arn
}
output "log_group_kms_key_id" {
  value = aws_cloudwatch_log_group.tf_log_group.kms_key_id
}
output "ec2_nat_gateway_id" {
  value = aws_nat_gateway.tf_nat.id
}
output "ec2_nat_eip_public_ip" {
  value = aws_eip.tf_nat_eip.public_ip
}
output "ec2_nat_route_table_id" {
  value = aws_route_table.tf_nat_rt.id
}
output "ec2_ebs_volume_id" {
  value = aws_ebs_volume.tf_ebs.id
}
output "ec2_ebs_snapshot_id" {
  value = aws_ebs_snapshot.tf_ebs_snapshot.id
}
output "ec2_ebs_snapshot_copy_id" {
  value = aws_ebs_snapshot_copy.tf_ebs_snapshot_copy.id
}
output "cloudwatch_dashboard_arn" {
  value = aws_cloudwatch_dashboard.tf_dashboard.dashboard_arn
}
output "cloudwatch_alarm_arn" {
  value = aws_cloudwatch_metric_alarm.tf_alarm.arn
}
output "cloudwatch_alarm_p99_datapoints_to_alarm" {
  value = tostring(aws_cloudwatch_metric_alarm.tf_alarm_p99.datapoints_to_alarm)
}
output "cloudwatch_composite_alarm_arn" {
  value = aws_cloudwatch_composite_alarm.tf_composite_alarm.arn
}
output "ec2_ebs_restored_volume_id" {
  value = aws_ebs_volume.tf_ebs_restored.id
}
output "autoscaling_group_name" {
  value = aws_autoscaling_group.tf_asg.name
}
output "cloudtrail_arn" {
  value = aws_cloudtrail.tf_trail.arn
}
output "kinesis_stream_consumer_arn" {
  value = aws_kinesis_stream_consumer.tf_consumer.arn
}
# The provider waits for the consumer to leave CREATING.
data "aws_kinesis_stream_consumer" "tf_consumer" {
  arn        = aws_kinesis_stream_consumer.tf_consumer.arn
  stream_arn = aws_kinesis_stream.tf_stream.arn
}
output "kinesis_stream_consumer_status" {
  value = data.aws_kinesis_stream_consumer.tf_consumer.status
}
output "firehose_delivery_stream_arn" {
  value = aws_kinesis_firehose_delivery_stream.tf_firehose.arn
}
output "acmpca_certificate_authority_arn" {
  value = aws_acmpca_certificate_authority.tf_root_ca.arn
}
output "acmpca_certificate" {
  value     = aws_acmpca_certificate_authority_certificate.tf_root_ca.certificate
  sensitive = true
}
output "efs_file_system_arn" {
  value = aws_efs_file_system.tf_efs.arn
}

output "efs_file_system_kms_key_id" {
  value = aws_efs_file_system.tf_efs.kms_key_id
}

output "efs_default_key_arn" {
  value = data.aws_kms_alias.tf_efs_default_key.target_key_arn
}
output "efs_mount_target_id" {
  value = aws_efs_mount_target.tf_efs_mount.id
}
output "efs_access_point_arn" {
  value = aws_efs_access_point.tf_efs_ap.arn
}
output "cloudwatch_log_group_arn" {
  value = aws_cloudwatch_log_group.tf_log_group.arn
}
output "iam_slr_arn" {
  value = aws_iam_service_linked_role.tf_slr_cloudfront.arn
}
output "s3_bucket_arn" {
  value = aws_s3_bucket.tf_bucket.arn
}
output "s3_bucket_tags_env" {
  value = aws_s3_bucket.tf_bucket.tags["env"]
}
output "dynamodb_table_arn" {
  value = aws_dynamodb_table.tf_table.arn
}
output "kms_key_arn" {
  value = aws_kms_key.tf_kms.arn
}
output "kms_key_rotation_enabled" {
  # outputs.must reads strings.
  value = tostring(aws_kms_key.tf_kms.enable_key_rotation)
}
output "kms_ed25519_signing_algorithms" {
  value = join(",", data.aws_kms_public_key.tf_kms_ed25519.signing_algorithms)
}
output "kms_ed25519_public_key_pem" {
  value = data.aws_kms_public_key.tf_kms_ed25519.public_key_pem
}
output "kms_mldsa_signing_algorithms" {
  value = join(",", data.aws_kms_public_key.tf_kms_mldsa.signing_algorithms)
}
output "kms_sm2_encryption_algorithms" {
  value = join(",", data.aws_kms_public_key.tf_kms_sm2.encryption_algorithms)
}
output "kms_secp256k1_public_key_pem" {
  value = data.aws_kms_public_key.tf_kms_secp256k1.public_key_pem
}
output "kms_bound_plaintext" {
  value     = data.aws_kms_secrets.tf_kms_bound.plaintext["bound"]
  sensitive = true
}
output "kms_key_tag_env" {
  value = aws_kms_key.tf_kms.tags["env"]
}
output "kms_alias_arn" {
  value = aws_kms_alias.tf_kms_alias.arn
}
output "secretsmanager_secret_arn" {
  value = aws_secretsmanager_secret.tf_secret.arn
}

output "secretsmanager_secret_replica_region" {
  value = one(aws_secretsmanager_secret.tf_secret.replica[*].region)
}
output "secretsmanager_current_version_id" {
  value = data.aws_secretsmanager_secret_version.tf_secret_current.version_id
}
output "secretsmanager_current_secret_string" {
  value     = data.aws_secretsmanager_secret_version.tf_secret_current.secret_string
  sensitive = true
}
output "secretsmanager_v1_version_id" {
  value = aws_secretsmanager_secret_version.tf_secret_v1.version_id
}
output "secretsmanager_pending_version_stages" {
  value = aws_secretsmanager_secret_version.tf_secret_pending.version_stages
}
output "ssm_parameter_arn" {
  value = aws_ssm_parameter.tf_param.arn
}
output "ssm_parameter_selected_value" {
  value = data.aws_ssm_parameter.tf_param_v1.insecure_value
}
output "ssm_secure_parameter_key_id" {
  value = aws_ssm_parameter.tf_secure_param.key_id
}
output "ssm_secure_parameter_description" {
  value = aws_ssm_parameter.tf_secure_param.description
}
output "ssm_secure_parameter_read_sealed" {
  value = nonsensitive(data.aws_ssm_parameter.tf_secure_sealed.value != "tf-test-token-value")
}
output "ssm_secure_parameter_read_opened" {
  value = nonsensitive(data.aws_ssm_parameter.tf_secure_opened.value == "tf-test-token-value")
}
output "ssm_advanced_parameter_tier" {
  value = aws_ssm_parameter.tf_advanced_param.tier
}
output "ssm_advanced_parameter_length" {
  value = length(aws_ssm_parameter.tf_advanced_param.insecure_value)
}
output "ssm_parameter_selected_version" {
  value = data.aws_ssm_parameter.tf_param_v1.version
}
output "s3_bucket_versioning_status" {
  value = aws_s3_bucket_versioning.tf_bucket_versioning.versioning_configuration[0].status
}
output "s3_bucket_lifecycle_id" {
  value = aws_s3_bucket_lifecycle_configuration.tf_bucket_lifecycle.rule[0].id
}
output "s3_bucket_cors_origin" {
  value = one([for rule in aws_s3_bucket_cors_configuration.tf_bucket_cors.cors_rule : tolist(rule.allowed_origins)[0]])
}
output "s3_bucket_policy_bucket" {
  value = aws_s3_bucket_policy.tf_bucket_policy.bucket
}
output "s3_bucket_sse_algorithm" {
  value = one([for rule in aws_s3_bucket_server_side_encryption_configuration.tf_bucket_sse.rule : rule.apply_server_side_encryption_by_default[0].sse_algorithm])
}
output "s3_bucket_replication_rule_id" {
  value = aws_s3_bucket_replication_configuration.tf_bucket_replication.rule[0].id
}
output "s3_bucket_logging_target_prefix" {
  value = aws_s3_bucket_logging.tf_bucket_logging.target_prefix
}
output "s3_bucket_acl_value" {
  value = aws_s3_bucket_acl.tf_bucket_acl.acl
}
output "s3_bucket_request_payment_payer" {
  value = aws_s3_bucket_request_payment_configuration.tf_bucket_request_payment.payer
}
output "s3_bucket_accelerate_status" {
  value = aws_s3_bucket_accelerate_configuration.tf_bucket_accelerate.status
}
output "s3_bucket_website_index" {
  value = aws_s3_bucket_website_configuration.tf_bucket_website.index_document[0].suffix
}
output "s3_bucket_pab_block_public_acls" {
  value = aws_s3_bucket_public_access_block.tf_bucket_pab.block_public_acls
}
output "s3_bucket_ownership" {
  value = aws_s3_bucket_ownership_controls.tf_bucket_ownership.rule[0].object_ownership
}
output "s3_bucket_notification_queue_id" {
  value = aws_s3_bucket_notification.tf_bucket_notification.queue[0].id
}
output "s3_bucket_object_lock_mode" {
  value = aws_s3_bucket_object_lock_configuration.tf_bucket_object_lock.rule[0].default_retention[0].mode
}
output "s3_bucket_intelligent_tiering_name" {
  value = aws_s3_bucket_intelligent_tiering_configuration.tf_bucket_intelligent_tiering.name
}
output "s3_bucket_inventory_name" {
  value = aws_s3_bucket_inventory.tf_bucket_inventory.name
}
output "s3_bucket_analytics_name" {
  value = aws_s3_bucket_analytics_configuration.tf_bucket_analytics.name
}
output "s3_bucket_metric_name" {
  value = aws_s3_bucket_metric.tf_bucket_metric.name
}

resource "aws_iam_role" "tf_sfn_role" {
  name = "tf-sfn-role"

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "states.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_sfn_state_machine" "tf_sfn_sm" {
  name     = "tf-sfn-state-machine"
  role_arn = aws_iam_role.tf_sfn_role.arn
  publish  = true

  definition = jsonencode({
    Comment = "Terraform test"
    StartAt = "Pass"
    States = {
      Pass = {
        Type = "Pass"
        End  = true
      }
    }
  })

  tags = {
    env = "terraform"
  }
}

resource "aws_sfn_alias" "tf_sfn_alias" {
  name        = "PROD"
  description = "Terraform-managed AWS Step Functions alias"

  routing_configuration {
    state_machine_version_arn = aws_sfn_state_machine.tf_sfn_sm.state_machine_version_arn
    weight                    = 100
  }
}

output "sfn_state_machine_arn" {
  value = aws_sfn_state_machine.tf_sfn_sm.arn
}

output "sfn_alias_arn" {
  value = aws_sfn_alias.tf_sfn_alias.arn
}

resource "aws_iam_role" "tf_cb_role" {
  name = "tf-codebuild-service-role"

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "codebuild.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_codebuild_project" "tf_cb_project" {
  name         = "tf-codebuild-project"
  service_role = aws_iam_role.tf_cb_role.arn

  source {
    type      = "NO_SOURCE"
    buildspec = "version: 0.2\nphases:\n  build:\n    commands:\n      - echo done\n"
  }

  artifacts {
    type = "NO_ARTIFACTS"
  }

  environment {
    type         = "LINUX_CONTAINER"
    image        = "aws/codebuild/standard:7.0"
    compute_type = "BUILD_GENERAL1_SMALL"
  }

  build_batch_config {
    service_role    = aws_iam_role.tf_cb_role.arn
    timeout_in_mins = 120

    restrictions {
      maximum_builds_allowed = 3
      compute_types_allowed  = ["BUILD_GENERAL1_SMALL"]
    }
  }

  tags = {
    env = "terraform"
  }
}

output "codebuild_project_arn" {
  value = aws_codebuild_project.tf_cb_project.arn
}
output "codebuild_batch_service_role" {
  value = aws_codebuild_project.tf_cb_project.build_batch_config[0].service_role
}
output "codebuild_batch_maximum_builds_allowed" {
  value = tostring(aws_codebuild_project.tf_cb_project.build_batch_config[0].restrictions[0].maximum_builds_allowed)
}

# Amazon EventBridge starts a build of a CodeBuild project target as the
# target's role.
resource "aws_iam_role" "tf_eventbridge_codebuild_role" {
  name = "tf-eventbridge-codebuild-role"

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "events.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_iam_role_policy" "tf_eventbridge_codebuild_policy" {
  name = "tf-eventbridge-codebuild"
  role = aws_iam_role.tf_eventbridge_codebuild_role.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["codebuild:StartBuild"]
      Resource = aws_codebuild_project.tf_cb_project.arn
    }]
  })
}

resource "aws_cloudwatch_event_target" "tf_eventbridge_codebuild_target" {
  rule      = aws_cloudwatch_event_rule.tf_eventbridge_rule.name
  target_id = "tf-eventbridge-codebuild"
  arn       = aws_codebuild_project.tf_cb_project.arn
  role_arn  = aws_iam_role.tf_eventbridge_codebuild_role.arn
}

output "eventbridge_codebuild_target_arn" {
  value = aws_cloudwatch_event_target.tf_eventbridge_codebuild_target.arn
}

output "eventbridge_codebuild_target_role_arn" {
  value = aws_cloudwatch_event_target.tf_eventbridge_codebuild_target.role_arn
}

resource "aws_glue_catalog_database" "tf_glue_db" {
  name       = "tf-glue-database"
  catalog_id = data.aws_caller_identity.current.account_id
  tags = {
    owner = "terraform"
  }
}

resource "aws_glue_catalog_table" "tf_glue_table" {
  name          = "tf-glue-table"
  catalog_id    = data.aws_caller_identity.current.account_id
  database_name = aws_glue_catalog_database.tf_glue_db.name

  storage_descriptor {
    location      = "s3://tf-bucket/prefix/"
    input_format  = "org.apache.hadoop.mapred.TextInputFormat"
    output_format = "org.apache.hadoop.hive.ql.io.HiveIgnoreKeyTextOutputFormat"
  }
}

resource "aws_iam_role" "tf_glue_role" {
  name = "tf-glue-job-role"

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "glue.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_glue_job" "tf_glue_job" {
  name     = "tf-glue-job"
  role_arn = aws_iam_role.tf_glue_role.arn

  command {
    script_location = "s3://tf-bucket/script.py"
  }

  glue_version      = "4.0"
  worker_type       = "G.1X"
  number_of_workers = 2

  tags = {
    env = "terraform"
  }
}

output "glue_database_id" {
  value = aws_glue_catalog_database.tf_glue_db.id
}

output "glue_job_name" {
  value = aws_glue_job.tf_glue_job.name
}

resource "aws_glue_trigger" "tf_glue_conditional" {
  name = "tf-glue-conditional"
  type = "CONDITIONAL"

  predicate {
    conditions {
      job_name = aws_glue_job.tf_glue_job.name
      state    = "SUCCEEDED"
    }
  }

  actions {
    job_name = aws_glue_job.tf_glue_job.name
    timeout  = 30
  }
}

resource "aws_glue_trigger" "tf_glue_on_demand" {
  name    = "tf-glue-on-demand"
  type    = "ON_DEMAND"
  enabled = false

  actions {
    job_name = aws_glue_job.tf_glue_job.name
  }
}

resource "aws_glue_trigger" "tf_glue_scheduled" {
  name     = "tf-glue-scheduled"
  type     = "SCHEDULED"
  schedule = "cron(15 12 * * ? *)"

  actions {
    job_name = aws_glue_job.tf_glue_job.name
  }
}

resource "aws_glue_workflow" "tf_glue_workflow" {
  name                = "tf-glue-workflow"
  max_concurrent_runs = 1

  default_run_properties = {
    env = "terraform"
  }
}

resource "aws_glue_trigger" "tf_glue_workflow_start" {
  name          = "tf-glue-workflow-start"
  workflow_name = aws_glue_workflow.tf_glue_workflow.name
  type          = "ON_DEMAND"
  enabled       = false

  actions {
    job_name = aws_glue_job.tf_glue_job.name
  }
}

resource "aws_glue_trigger" "tf_glue_workflow_then" {
  name          = "tf-glue-workflow-then"
  workflow_name = aws_glue_workflow.tf_glue_workflow.name
  type          = "CONDITIONAL"

  predicate {
    conditions {
      job_name = aws_glue_job.tf_glue_job.name
      state    = "SUCCEEDED"
    }
  }

  actions {
    job_name = aws_glue_job.tf_glue_job.name
  }
}

resource "aws_glue_workflow" "tf_glue_event_workflow" {
  name = "tf-glue-event-workflow"
}

resource "aws_glue_trigger" "tf_glue_event_start" {
  name          = "tf-glue-event-start"
  workflow_name = aws_glue_workflow.tf_glue_event_workflow.name
  type          = "EVENT"

  event_batching_condition {
    batch_size   = 3
    batch_window = 300
  }

  actions {
    job_name = aws_glue_job.tf_glue_job.name
  }
}

resource "aws_cloudwatch_event_rule" "tf_glue_event_rule" {
  name          = "tf-glue-event-rule"
  event_pattern = jsonencode({ source = ["tf.glue.event"] })
}

resource "aws_iam_role" "tf_glue_event_role" {
  name = "tf-glue-event-role"

  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "events.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_iam_role_policy" "tf_glue_event_policy" {
  name = "tf-glue-event"
  role = aws_iam_role.tf_glue_event_role.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["glue:notifyEvent"]
      Resource = aws_glue_workflow.tf_glue_event_workflow.arn
    }]
  })
}

resource "aws_cloudwatch_event_target" "tf_glue_event_target" {
  rule      = aws_cloudwatch_event_rule.tf_glue_event_rule.name
  target_id = "tf-glue-event-workflow"
  arn       = aws_glue_workflow.tf_glue_event_workflow.arn
  role_arn  = aws_iam_role.tf_glue_event_role.arn
}

output "glue_event_trigger_batch_size" {
  value = tostring(aws_glue_trigger.tf_glue_event_start.event_batching_condition[0].batch_size)
}

output "glue_event_target_is_workflow" {
  value = tostring(aws_cloudwatch_event_target.tf_glue_event_target.arn == aws_glue_workflow.tf_glue_event_workflow.arn && endswith(aws_glue_workflow.tf_glue_event_workflow.arn, ":workflow/tf-glue-event-workflow"))
}

output "glue_workflow_max_concurrent_runs" {
  value = tostring(aws_glue_workflow.tf_glue_workflow.max_concurrent_runs)
}

output "glue_workflow_then_state" {
  value = aws_glue_trigger.tf_glue_workflow_then.state
}

output "glue_scheduled_trigger_state" {
  value = aws_glue_trigger.tf_glue_scheduled.state
}

output "glue_job_timeout" {
  value = tostring(aws_glue_job.tf_glue_job.timeout)
}

output "glue_conditional_trigger_state" {
  value = aws_glue_trigger.tf_glue_conditional.state
}

output "glue_on_demand_trigger_state" {
  value = aws_glue_trigger.tf_glue_on_demand.state
}

resource "aws_batch_compute_environment" "tf_batch_ce" {
  name  = "tf-batch-compute-env"
  type  = "UNMANAGED"
  state = "ENABLED"

  tags = {
    env = "terraform"
  }
}

resource "aws_batch_job_queue" "tf_batch_jq" {
  name     = "tf-batch-job-queue"
  state    = "ENABLED"
  priority = 10

  compute_environment_order {
    order               = 1
    compute_environment = aws_batch_compute_environment.tf_batch_ce.arn
  }

  tags = {
    env = "terraform"
  }
}

resource "aws_batch_job_definition" "tf_batch_jd" {
  name = "tf-batch-job-definition"
  type = "container"

  container_properties = jsonencode({
    image  = "mirror.gcr.io/library/alpine:3"
    vcpus  = 1
    memory = 512
  })

  tags = {
    env = "terraform"
  }
}

output "batch_compute_env_arn" {
  value = aws_batch_compute_environment.tf_batch_ce.arn
}

output "batch_job_queue_arn" {
  value = aws_batch_job_queue.tf_batch_jq.arn
}

output "batch_job_definition_arn" {
  value = aws_batch_job_definition.tf_batch_jd.arn
}

resource "aws_budgets_budget" "tf_monthly" {
  account_id   = "123456789012"
  name         = "tf-monthly"
  budget_type  = "COST"
  limit_amount = "100"
  limit_unit   = "USD"
  time_unit    = "MONTHLY"

  cost_types {
    include_credit             = false
    include_discount           = false
    include_other_subscription = false
    include_recurring          = false
    include_refund             = false
    include_subscription       = true
    include_support            = false
    include_tax                = false
    include_upfront            = false
    use_amortized              = false
    use_blended                = false
  }

  notification {
    comparison_operator        = "GREATER_THAN"
    threshold                  = 80
    threshold_type             = "PERCENTAGE"
    notification_type          = "ACTUAL"
    subscriber_email_addresses = ["alerts@example.com"]
  }

  tags = {
    env = "terraform"
  }
}

output "budgets_budget_name" {
  value = aws_budgets_budget.tf_monthly.name
}

output "budgets_budget_limit_amount" {
  value = aws_budgets_budget.tf_monthly.limit_amount
}

output "budgets_budget_tag_env" {
  value = aws_budgets_budget.tf_monthly.tags["env"]
}

output "organizations_id" {
  value = data.aws_organizations_organization.current.id
}

output "service_discovery_namespace_arn" {
  value = aws_service_discovery_private_dns_namespace.tf_svc_net.arn
}

output "service_discovery_namespace_tag_env" {
  value = aws_service_discovery_private_dns_namespace.tf_svc_net.tags["env"]
}

output "service_discovery_service_arn" {
  value = aws_service_discovery_service.tf_svc.arn
}

output "service_discovery_service_tag_tier" {
  value = aws_service_discovery_service.tf_svc.tags["tier"]
}

output "service_discovery_instance_id" {
  value = aws_service_discovery_instance.tf_svc_instance.instance_id
}

output "service_discovery_http_namespace_arn" {
  value = aws_service_discovery_http_namespace.tf_http_ns.arn
}

output "service_discovery_http_service_custom_health_configured" {
  value = tostring(length(aws_service_discovery_service.tf_http_svc.health_check_custom_config) == 1)
}

output "service_discovery_namespace_lookup_id" {
  value = data.aws_service_discovery_dns_namespace.tf_svc_net_lookup.id
}

output "service_discovery_http_namespace_lookup_id" {
  value = data.aws_service_discovery_http_namespace.tf_http_ns_lookup.id
}

output "service_discovery_service_lookup_id" {
  value = data.aws_service_discovery_service.tf_svc_lookup.id
}

output "service_discovery_namespace_id" {
  value = aws_service_discovery_private_dns_namespace.tf_svc_net.id
}

output "service_discovery_http_namespace_id" {
  value = aws_service_discovery_http_namespace.tf_http_ns.id
}

output "service_discovery_service_id" {
  value = aws_service_discovery_service.tf_svc.id
}

# An Elastic IP address per subnet, which the provider writes as
# subnet_mapping and reads back from LoadBalancerAddresses.
resource "aws_eip" "tf_nlb_eip" {
  domain = "vpc"
}

resource "aws_lb" "tf_nlb" {
  name               = "tf-nlb"
  load_balancer_type = "network"

  subnet_mapping {
    subnet_id     = aws_subnet.tf_elbv2_subnet.id
    allocation_id = aws_eip.tf_nlb_eip.id
  }
}

# A Network Load Balancer target group keeps a client address on one target.
resource "aws_lb_target_group" "tf_nlb_tg" {
  name        = "tf-nlb-tg"
  port        = 80
  protocol    = "TCP"
  vpc_id      = aws_vpc.tf_ec2_vpc.id
  target_type = "ip"

  stickiness {
    enabled = true
    type    = "source_ip"
  }
}

output "elbv2_nlb_target_group_stickiness_type" {
  value = one(aws_lb_target_group.tf_nlb_tg.stickiness).type
}

# A Gateway Load Balancer fronts its appliances through an endpoint service;
# an endpoint in another subnet holds an address of its own, and a route
# table takes the endpoint as the next hop for an application subnet.
resource "aws_subnet" "tf_gwlb_subnet" {
  vpc_id            = aws_vpc.tf_ec2_vpc.id
  cidr_block        = "10.251.10.0/24"
  availability_zone = "us-east-1a"
}

resource "aws_subnet" "tf_gwlbe_subnet" {
  vpc_id            = aws_vpc.tf_ec2_vpc.id
  cidr_block        = "10.251.11.0/24"
  availability_zone = "us-east-1a"
}

resource "aws_lb" "tf_gwlb" {
  name               = "tf-gwlb"
  load_balancer_type = "gateway"
  subnets            = [aws_subnet.tf_gwlb_subnet.id]
}

resource "aws_lb_target_group" "tf_gwlb_tg" {
  name     = "tf-gwlb-tg"
  port     = 6081
  protocol = "GENEVE"
  vpc_id   = aws_vpc.tf_ec2_vpc.id

  health_check {
    port     = 80
    protocol = "TCP"
  }

  stickiness {
    enabled = true
    type    = "source_ip_dest_ip_proto"
  }
}

resource "aws_lb_listener" "tf_gwlb" {
  load_balancer_arn = aws_lb.tf_gwlb.arn

  default_action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.tf_gwlb_tg.arn
  }
}

resource "aws_vpc_endpoint_service" "tf_gwlb" {
  acceptance_required        = false
  gateway_load_balancer_arns = [aws_lb.tf_gwlb.arn]
}

resource "aws_vpc_endpoint" "tf_gwlbe" {
  service_name      = aws_vpc_endpoint_service.tf_gwlb.service_name
  subnet_ids        = [aws_subnet.tf_gwlbe_subnet.id]
  vpc_endpoint_type = "GatewayLoadBalancer"
  vpc_id            = aws_vpc.tf_ec2_vpc.id
}

resource "aws_route_table" "tf_gwlb_applications" {
  vpc_id = aws_vpc.tf_ec2_vpc.id
}

resource "aws_route" "tf_gwlb_applications_default" {
  route_table_id         = aws_route_table.tf_gwlb_applications.id
  destination_cidr_block = "0.0.0.0/0"
  vpc_endpoint_id        = aws_vpc_endpoint.tf_gwlbe.id
}

data "aws_network_interface" "tf_gwlbe" {
  id = one(aws_vpc_endpoint.tf_gwlbe.network_interface_ids)
}

output "elbv2_gwlb_endpoint_interface_type" {
  value = data.aws_network_interface.tf_gwlbe.interface_type
}

output "elbv2_gwlb_endpoint_private_ip" {
  value = data.aws_network_interface.tf_gwlbe.private_ip
}

output "elbv2_gwlb_target_group_stickiness_type" {
  value = one(aws_lb_target_group.tf_gwlb_tg.stickiness).type
}

output "ec2_gwlb_route_endpoint" {
  value = aws_route.tf_gwlb_applications_default.vpc_endpoint_id
}

output "elbv2_gwlb_endpoint_id" {
  value = aws_vpc_endpoint.tf_gwlbe.id
}

output "ec2_nlb_eip_allocation_id" {
  value = aws_eip.tf_nlb_eip.id
}

output "elbv2_nlb_subnet_mapping_allocation_id" {
  value = one(aws_lb.tf_nlb.subnet_mapping).allocation_id
}

output "ec2_vpc_ipv6_cidr" {
  value = aws_vpc.tf_ec2_vpc.ipv6_cidr_block
}

output "ec2_vpc_default_network_acl_id" {
  value = aws_vpc.tf_ec2_vpc.default_network_acl_id
}

output "ec2_custom_network_acl_id" {
  value = aws_network_acl_association.tf_ec2_acl.network_acl_id
}

output "ec2_acl_association_id" {
  value = aws_network_acl_association.tf_ec2_acl.id
}

output "ec2_ipv6_subnet_cidr" {
  value = aws_subnet.tf_ipv6_subnet.ipv6_cidr_block
}

output "ec2_default_subnet_cidr" {
  value = aws_default_subnet.tf_default_c.cidr_block
}

output "ec2_default_subnet_existing" {
  value = tostring(aws_default_subnet.tf_default_c.existing_default_subnet)
}

output "apigw_regional_endpoint" {
  value = join(",", concat(aws_api_gateway_rest_api.tf_rest_api_regional.endpoint_configuration[0].types, [aws_api_gateway_rest_api.tf_rest_api_regional.endpoint_configuration[0].ip_address_type]))
}

output "apigw_regional_settings" {
  value = join(",", concat(aws_api_gateway_rest_api.tf_rest_api_regional.binary_media_types, [
    aws_api_gateway_rest_api.tf_rest_api_regional.minimum_compression_size,
    aws_api_gateway_rest_api.tf_rest_api_regional.api_key_source,
    tostring(aws_api_gateway_rest_api.tf_rest_api_regional.disable_execute_api_endpoint),
  ]))
}

output "apigw_item_method" {
  value = join(",", [
    aws_api_gateway_resource.tf_rest_item.path,
    aws_api_gateway_method.tf_rest_item_get.operation_name,
    aws_api_gateway_method.tf_rest_item_get.request_validator_id == aws_api_gateway_request_validator.tf_rest_validator.id ? "validated" : "unvalidated",
    aws_api_gateway_integration.tf_rest_item_get.cache_namespace == aws_api_gateway_resource.tf_rest_item.id ? "own-namespace" : aws_api_gateway_integration.tf_rest_item_get.cache_namespace,
    aws_api_gateway_integration.tf_rest_item_get.connection_type,
    aws_api_gateway_integration.tf_rest_item_get.passthrough_behavior,
    tostring(aws_api_gateway_integration.tf_rest_item_get.timeout_milliseconds),
  ])
}

output "apigw_customer_keys" {
  value = join(",", [
    length(data.aws_api_gateway_api_keys.tf_customer_keys.items),
    data.aws_api_gateway_api_keys.tf_customer_keys.items[0].name,
    data.aws_api_gateway_api_keys.tf_customer_keys.items[0].value == aws_api_gateway_api_key.tf_customer_key.value ? "valued" : "hidden",
  ])
  sensitive = true
}

output "apigw_openapi_export" {
  value = join(",", [
    data.aws_api_gateway_export.tf_openapi_export.content_type,
    jsondecode(data.aws_api_gateway_export.tf_openapi_export.body).paths["/widgets/{id}"].get.operationId,
    jsondecode(data.aws_api_gateway_export.tf_openapi_export.body).paths["/widgets/{id}"].get["x-amazon-apigateway-integration"].type,
    jsondecode(data.aws_api_gateway_export.tf_openapi_export.body).servers[0].variables.basePath.default,
  ])
}

output "apigw_openapi_widget" {
  value = join(",", [
    data.aws_api_gateway_resource.tf_openapi_widget.path_part,
    data.aws_api_gateway_resource.tf_openapi_widget.parent_id == data.aws_api_gateway_resource.tf_openapi_widgets.id ? "nested" : "flat",
    data.aws_api_gateway_resource.tf_openapi_widgets.parent_id == aws_api_gateway_rest_api.tf_rest_api_openapi.root_resource_id ? "under-root" : "elsewhere",
  ])
}
