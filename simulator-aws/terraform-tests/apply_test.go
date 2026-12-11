package aws_tf_test

import (
	"bytes"
	"encoding/asn1"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/testutil/tfplugincache"
	"github.com/stretchr/testify/require"
)

// TestStackProductionShape applies the production-shape stack (CloudFront,
// ACM, AWS WAF, Route 53 ALIAS, Amplify, IAM service-linked roles and OIDC
// providers, and the runner foundation's Amazon S3, DynamoDB, AWS KMS, Secrets
// Manager and Systems Manager resources) in one apply, then asserts the
// cross-resource references converged.
//
// terraform-provider-aws's Create, Read and Delete sequences exercise these
// operations:
//   - DynamoDB: CreateTable, DescribeTable, DeleteTable,
//     DescribeContinuousBackups, UpdateContinuousBackups,
//     DescribeTimeToLive, UpdateTimeToLive,
//     ListTagsOfResource, TagResource, UntagResource (incl. GlobalSecondaryIndexes)
//   - ECS: CreateCluster, DescribeClusters, RegisterTaskDefinition,
//     PutClusterCapacityProviders, CreateService, DescribeServices,
//     UpdateService, DeleteService
//   - KMS: GetKeyPolicy, PutKeyPolicy, ListResourceTags, GetKeyRotationStatus,
//     EnableKeyRotation, TagResource, UntagResource
//   - Application Auto Scaling: RegisterScalableTarget, DescribeScalableTargets,
//     PutScalingPolicy, DescribeScalingPolicies, DeleteScalingPolicy,
//     DeregisterScalableTarget
//   - EventBridge Scheduler: CreateSchedule, GetSchedule, UpdateSchedule,
//     DeleteSchedule
//   - Kinesis Data Streams: RegisterStreamConsumer, DescribeStreamConsumer,
//     DeregisterStreamConsumer, ListTagsForResource
//   - Secrets Manager: GetResourcePolicy
//   - SSM: AddTagsToResource, RemoveTagsFromResource, ListTagsForResource
//   - CloudWatch Logs: CreateLogGroup, DescribeLogGroups,
//     PutRetentionPolicy, DeleteLogGroup
//   - EFS: CreateFileSystem, DescribeFileSystems, DeleteFileSystem,
//     CreateMountTarget, DescribeMountTargets,
//     DescribeMountTargetSecurityGroups, DeleteMountTarget,
//     CreateAccessPoint, DescribeAccessPoints, DeleteAccessPoint
//   - ELBv2: CreateLoadBalancer, DescribeLoadBalancers,
//     ModifyLoadBalancerAttributes, DescribeLoadBalancerAttributes,
//     DescribeCapacityReservation,
//     CreateTargetGroup, DescribeTargetGroups,
//     ModifyTargetGroupAttributes, DescribeTargetGroupAttributes,
//     CreateListener, DescribeListeners, DescribeListenerAttributes, DeleteListener,
//     DeleteTargetGroup, DeleteLoadBalancer, AddTags, DescribeTags
//   - EC2 NAT/EIP: AllocateAddress, DescribeAddresses,
//     DescribeAddressesAttribute, ReleaseAddress, CreateNatGateway,
//     DescribeNatGateways, DeleteNatGateway, CreateRouteTable,
//     CreateRoute, DescribeRouteTables
//   - EC2 EBS: CreateVolume, AttachVolume, DetachVolume,
//     DeleteVolume, CreateSnapshot, DescribeSnapshots, DeleteSnapshot
//   - Auto Scaling: CreateLaunchConfiguration,
//     DescribeLaunchConfigurations, DeleteLaunchConfiguration,
//     CreateAutoScalingGroup, DescribeAutoScalingGroups,
//     UpdateAutoScalingGroup, SetDesiredCapacity,
//     DescribeScalingActivities, CreateOrUpdateTags, DeleteTags,
//     DescribeTags, DeleteAutoScalingGroup
//   - CloudTrail: CreateTrail, DescribeTrails, GetTrail,
//     UpdateTrail, GetTrailStatus, StartLogging, StopLogging,
//     LookupEvents, DeleteTrail, AddTags, RemoveTags, ListTags,
//     PutEventSelectors, GetEventSelectors
//   - Amazon Data Firehose: CreateDeliveryStream, DescribeDeliveryStream,
//     ListTagsForDeliveryStream, TagDeliveryStream,
//     UntagDeliveryStream, DeleteDeliveryStream
//   - AWS Private Certificate Authority: CreateCertificateAuthority,
//     GetCertificateAuthorityCsr, DescribeCertificateAuthority,
//     IssueCertificate, GetCertificate,
//     ImportCertificateAuthorityCertificate,
//     GetCertificateAuthorityCertificate, ListTags,
//     TagCertificateAuthority, UntagCertificateAuthority,
//     UpdateCertificateAuthority, DeleteCertificateAuthority
//   - Budgets: CreateBudget, UpdateBudget, DescribeBudget,
//     DescribeBudgets, DeleteBudget, ListTagsForResource,
//     TagResource, UntagResource
//   - API Gateway: CreateRestApi, GetRestApi, DeleteRestApi,
//     CreateResource, GetResource, DeleteResource, PutMethod,
//     GetMethod, DeleteMethod, PutIntegration, GetIntegration,
//     DeleteIntegration, PutMethodResponse, GetMethodResponse,
//     DeleteMethodResponse, PutIntegrationResponse,
//     GetIntegrationResponse, DeleteIntegrationResponse,
//     CreateDeployment, GetDeployment, DeleteDeployment,
//     CreateStage, GetStage, DeleteStage
//   - API Gateway v2: CreateApi, GetApi, DeleteApi,
//     CreateIntegration, GetIntegration, DeleteIntegration,
//     CreateRoute, GetRoute, DeleteRoute, CreateDeployment,
//     GetDeployment, DeleteDeployment, CreateStage, GetStage,
//     DeleteStage
//   - Lambda: CreateFunction, GetFunction, DeleteFunction,
//     ListVersionsByFunction, ListTags, TagResource, UntagResource,
//     CreateAlias, GetAlias, DeleteAlias,
//     AddPermission, GetPolicy, RemovePermission,
//     CreateFunctionUrlConfig, GetFunctionUrlConfig, DeleteFunctionUrlConfig,
//     Invoke
//   - Cloud Map (servicediscovery): CreatePrivateDnsNamespace,
//     CreateHttpNamespace, GetNamespace, DeleteNamespace, GetOperation,
//     CreateService, GetService, DeleteService,
//     RegisterInstance, GetInstance, DeregisterInstance,
//     ListTagsForResource, TagResource, UntagResource
//
// The assertions:
//   - The AWS WAF associations' resource_arn values equal the CloudFront
//     distribution ARN and the Amplify app ARN.
//   - The Route 53 ALIAS target name equals the CloudFront distribution's
//     domain_name.
//   - The ACM certificate lives in us-east-1: CloudFront rejects viewer
//     certificates from any other Region.
//   - The Amplify app, service-linked role and OIDC provider ARNs reach state.
func TestStackProductionShape(t *testing.T) {
	init := terraformCmd("init")
	init.Stdout = nil
	init.Stderr = nil
	out, err := runTimed(t, "terraform init", init)
	require.NoError(t, err, "terraform init failed:\n%s", out)

	apply := terraformCmd("apply", "-auto-approve")
	out, err = runTimed(t, "terraform apply", apply)
	require.NoError(t, err, "terraform apply failed:\n%s", out)

	// A zero-diff plan after a restart proves the provider rediscovers the whole
	// stack through the cloud APIs alone.
	restartTerraformSimulator(t)
	plan := terraformCmd("plan", "-detailed-exitcode")
	out, err = runTimed(t, "terraform plan after simulator restart", plan)
	require.NoError(t, err, "terraform refresh after simulator restart was not a zero-diff plan:\n%s", out)

	outputs := readOutputs(t)

	cfARN := outputs.must(t, "cloudfront_arn")
	cfDomain := outputs.must(t, "cloudfront_domain_name")
	acmARN := outputs.must(t, "acm_certificate_arn")
	wafResource := outputs.must(t, "wafv2_assoc_resource_arn")
	r53Alias := outputs.must(t, "route53_alias_target_name")
	amplifyARN := outputs.must(t, "amplify_app_arn")
	amplifyWAFResource := outputs.must(t, "wafv2_amplify_assoc_resource_arn")
	slrARN := outputs.must(t, "iam_slr_arn")

	require.Equal(t, cfARN, wafResource,
		"WAFv2 association resource_arn must equal CloudFront distribution ARN")
	require.Equal(t, amplifyARN, amplifyWAFResource,
		"WAFv2 association resource_arn must equal Amplify app ARN")

	// Route 53 stores ALIAS target names with a trailing dot.
	require.Equal(t, cfDomain, strings.TrimSuffix(r53Alias, "."),
		"Route 53 ALIAS target name must equal CloudFront distribution domain_name")

	require.NotEmpty(t, outputs.must(t, "apigateway_rest_api_id"),
		"API Gateway REST API id must round-trip through Terraform state")
	require.Equal(t, "/tf", outputs.must(t, "apigateway_rest_resource_path"),
		"API Gateway REST resource path must use AWS's canonical path shape")
	require.Equal(t, "tf", outputs.must(t, "apigateway_rest_stage_name"),
		"API Gateway REST stage name must round-trip through provider refresh")
	require.NotEmpty(t, outputs.must(t, "apigatewayv2_api_id"),
		"API Gateway v2 API id must round-trip through Terraform state")
	require.Equal(t, "GET /tf", outputs.must(t, "apigatewayv2_route_key"),
		"API Gateway v2 route key must round-trip through provider refresh")
	require.Equal(t, "tf", outputs.must(t, "apigatewayv2_stage_name"),
		"API Gateway v2 stage name must round-trip through provider refresh")

	lambdaARN := outputs.must(t, "lambda_function_arn")
	require.True(t, strings.HasPrefix(lambdaARN, "arn:aws:lambda:us-east-1:"),
		"Lambda function ARN must include region/account prefix; got %s", lambdaARN)
	require.Equal(t, "1", outputs.must(t, "lambda_function_version"),
		"Lambda function publish=true must expose the first published version through provider refresh")
	require.Contains(t, outputs.must(t, "lambda_alias_arn"), ":function:tf-lambda-image:live",
		"Lambda alias ARN must point at the function alias")
	require.Contains(t, outputs.must(t, "lambda_function_url"), ".lambda-url.us-east-1.on.aws/",
		"Lambda function URL must use AWS's regional lambda-url host shape")
	require.Equal(t, "2880", outputs.must(t, "glue_job_timeout"),
		"a Glue 4.0 job without a timeout runs for at most 2,880 minutes")
	require.Equal(t, "ACTIVATED", outputs.must(t, "glue_conditional_trigger_state"),
		"an enabled CONDITIONAL trigger starts on creation")
	require.Equal(t, "CREATED", outputs.must(t, "glue_on_demand_trigger_state"),
		"an ON_DEMAND trigger stays CREATED")
	require.Equal(t, "ACTIVATED", outputs.must(t, "glue_scheduled_trigger_state"),
		"an enabled SCHEDULED trigger starts on creation")
	require.Equal(t, "1", outputs.must(t, "glue_workflow_max_concurrent_runs"),
		"a Glue workflow keeps its MaxConcurrentRuns")
	require.Equal(t, "ACTIVATED", outputs.must(t, "glue_workflow_then_state"),
		"an enabled CONDITIONAL trigger in a workflow starts on creation")
	require.Equal(t, "REGIONAL,ipv4", outputs.must(t, "apigw_regional_endpoint"),
		"a REST API keeps its endpoint type and defaults a public endpoint to IPv4")
	require.Equal(t, "image/png,1024,AUTHORIZER,true", outputs.must(t, "apigw_regional_settings"),
		"a REST API keeps its binary media types, compression size, API key source and execute-api switch")
	require.Equal(t, "/tf/{id},GetItem,validated,own-namespace,INTERNET,WHEN_NO_MATCH,29000", outputs.must(t, "apigw_item_method"),
		"a method keeps its operation name and validator, and its integration takes the documented defaults")
	require.Equal(t, "{id},nested,under-root", outputs.must(t, "apigw_openapi_widget"),
		"a REST API body builds its resource tree one path segment at a time")
	require.Equal(t, "application/json,GetWidget,mock,v1", outputs.must(t, "apigw_openapi_export"),
		"a stage exports the API its deployment froze, with its integrations")
	require.Equal(t, "1,tf-customer-key,valued", outputs.must(t, "apigw_customer_keys"),
		"GetApiKeys filters on the customer and answers values when asked")
	require.Equal(t, "3", outputs.must(t, "glue_event_trigger_batch_size"),
		"a Glue EVENT trigger keeps its EventBatchingCondition")
	require.Equal(t, "true", outputs.must(t, "glue_event_target_is_workflow"),
		"an EventBridge rule targets a Glue workflow by the workflow's ARN")
	require.JSONEq(t, `{"source":"terraform"}`, outputs.must(t, "lambda_invocation_result"),
		"Lambda Terraform invocation must round-trip through the Runtime API handler")
	require.Equal(t, "5", outputs.must(t, "lambda_reserved_concurrent_executions"),
		"reserved_concurrent_executions must read back through GetFunctionConcurrency")
	require.Equal(t, outputs.must(t, "eventbridge_queue_arn"), outputs.must(t, "lambda_event_invoke_config_destination"),
		"aws_lambda_function_event_invoke_config must read its Amazon SQS destination back through GetFunctionEventInvokeConfig")

	require.Equal(t, outputs.must(t, "codebuild_project_arn"), outputs.must(t, "eventbridge_codebuild_target_arn"),
		"aws_cloudwatch_event_target must read its AWS CodeBuild project target back through ListTargetsByRule")
	require.Contains(t, outputs.must(t, "eventbridge_codebuild_target_role_arn"), ":role/tf-eventbridge-codebuild-role",
		"aws_cloudwatch_event_target must read the role EventBridge starts the build as back through ListTargetsByRule")

	require.Contains(t, outputs.must(t, "codebuild_batch_service_role"), ":role/tf-codebuild-service-role",
		"the CodeBuild project's build_batch_config must round-trip through BatchGetProjects")
	require.Equal(t, "3", outputs.must(t, "codebuild_batch_maximum_builds_allowed"),
		"the CodeBuild project's batch restrictions must round-trip through BatchGetProjects")

	require.True(t, strings.HasPrefix(acmARN, "arn:aws:acm:us-east-1:"),
		"ACM certificate must live in us-east-1 for CloudFront use; got %s", acmARN)

	require.Contains(t, outputs.must(t, "kinesis_stream_consumer_arn"), ":stream/tf-kinesis-stream/consumer/tf-kinesis-consumer:",
		"the Amazon Kinesis Data Streams consumer ARN must name its stream and consumer")
	require.Equal(t, "ACTIVE", outputs.must(t, "kinesis_stream_consumer_status"),
		"aws_kinesis_stream_consumer waits through CREATING for an ACTIVE consumer")

	firehoseARN := outputs.must(t, "firehose_delivery_stream_arn")
	require.Contains(t, firehoseARN, ":firehose:us-east-1:",
		"Amazon Data Firehose ARN must include the regional service namespace; got %s", firehoseARN)

	privateCAARN := outputs.must(t, "acmpca_certificate_authority_arn")
	require.Contains(t, privateCAARN, ":acm-pca:us-east-1:",
		"AWS Private Certificate Authority ARN must include the regional service namespace; got %s", privateCAARN)
	require.Contains(t, outputs.must(t, "acmpca_certificate"), "BEGIN CERTIFICATE",
		"the provider's create → sign → import sequence must return the active AWS Private Certificate Authority certificate")

	require.True(t, strings.HasPrefix(amplifyARN, "arn:aws:amplify:"),
		"Amplify app ARN must have aws_amplify_app prefix; got %s", amplifyARN)

	elbv2LBArn := outputs.must(t, "elbv2_lb_arn")
	require.Contains(t, elbv2LBArn, ":loadbalancer/app/tf-alb/",
		"ELBv2 load balancer ARN must use the app load-balancer resource path; got %s", elbv2LBArn)

	elbv2LBDNS := outputs.must(t, "elbv2_lb_dns_name")
	require.Contains(t, elbv2LBDNS, ".us-east-1.elb.amazonaws.com",
		"ELBv2 load balancer DNS name must use the regional ELB suffix; got %s", elbv2LBDNS)
	require.Equal(t, outputs.must(t, "elbv2_lb_region_zone_id"), outputs.must(t, "elbv2_lb_zone_id"),
		"aws_lb zone_id must be the canonical hosted zone aws_lb_hosted_zone_id names for an Application Load Balancer in the Region")

	require.Equal(t, "45", outputs.must(t, "elbv2_lb_idle_timeout"),
		"aws_lb idle_timeout must round-trip idle_timeout.timeout_seconds through ModifyLoadBalancerAttributes and DescribeLoadBalancerAttributes")

	elbv2TGArn := outputs.must(t, "elbv2_target_group_arn")
	require.Contains(t, elbv2TGArn, ":targetgroup/tf-alb-tg/",
		"ELBv2 target group ARN must use the targetgroup resource path; got %s", elbv2TGArn)

	elbv2ListenerArn := outputs.must(t, "elbv2_listener_arn")
	require.Contains(t, elbv2ListenerArn, ":listener/app/tf-alb/",
		"ELBv2 listener ARN must use the listener/app resource path; got %s", elbv2ListenerArn)

	elbv2RuleArn := outputs.must(t, "elbv2_listener_rule_arn")
	require.Contains(t, elbv2RuleArn, ":listener-rule/app/tf-alb/",
		"ELBv2 listener-rule ARN must use the listener-rule/app resource path; got %s", elbv2RuleArn)

	require.Equal(t, "source_ip", outputs.must(t, "elbv2_nlb_target_group_stickiness_type"),
		"aws_lb_target_group must read back the source_ip stickiness a TCP target group takes")
	require.Equal(t, "source_ip_dest_ip_proto", outputs.must(t, "elbv2_gwlb_target_group_stickiness_type"),
		"aws_lb_target_group must read back a Gateway Load Balancer group's 3-tuple stickiness")
	require.Equal(t, "gateway_load_balancer_endpoint", outputs.must(t, "elbv2_gwlb_endpoint_interface_type"),
		"a Gateway Load Balancer endpoint's network interface is of that type")
	require.True(t, strings.HasPrefix(outputs.must(t, "elbv2_gwlb_endpoint_private_ip"), "10.251.11."),
		"a Gateway Load Balancer endpoint holds an address in its subnet; got %s", outputs.must(t, "elbv2_gwlb_endpoint_private_ip"))
	require.Equal(t, outputs.must(t, "elbv2_gwlb_endpoint_id"), outputs.must(t, "ec2_gwlb_route_endpoint"),
		"aws_route must read back the endpoint it routes through")
	require.Equal(t, outputs.must(t, "ec2_nlb_eip_allocation_id"), outputs.must(t, "elbv2_nlb_subnet_mapping_allocation_id"),
		"aws_lb subnet_mapping must read back the Elastic IP allocation CreateLoadBalancer was given, from the subnet's LoadBalancerAddresses")
	require.Equal(t, "172.31.32.0/20", outputs.must(t, "ec2_default_subnet_cidr"),
		"aws_default_subnet must adopt the zone's existing /20 default subnet through the default-for-az filter")
	require.Equal(t, "true", outputs.must(t, "ec2_default_subnet_existing"),
		"aws_default_subnet must find the default subnet the account is provisioned with rather than create one")
	require.Regexp(t, `/56$`, outputs.must(t, "ec2_vpc_ipv6_cidr"),
		"aws_vpc assign_generated_ipv6_cidr_block must read back the Amazon-provided /56 from DescribeVpcs")
	require.Regexp(t, `/64$`, outputs.must(t, "ec2_ipv6_subnet_cidr"),
		"aws_subnet ipv6_cidr_block must read back the /64 CreateSubnet took from the VPC's block")
	require.Regexp(t, `^acl-`, outputs.must(t, "ec2_vpc_default_network_acl_id"),
		"aws_vpc must read back the default network ACL every VPC comes with")
	require.NotEqual(t, outputs.must(t, "ec2_vpc_default_network_acl_id"), outputs.must(t, "ec2_custom_network_acl_id"))
	require.Regexp(t, `^aclassoc-`, outputs.must(t, "ec2_acl_association_id"),
		"aws_network_acl_association must replace the subnet's default association")

	natGatewayID := outputs.must(t, "ec2_nat_gateway_id")
	require.True(t, strings.HasPrefix(natGatewayID, "nat-"),
		"EC2 NAT gateway id must use nat-* shape; got %s", natGatewayID)

	natEIP := outputs.must(t, "ec2_nat_eip_public_ip")
	requireIPv4InCIDR(t, natEIP, "3.2.0.0/24",
		"EC2 NAT Elastic IP must come from the simulator's real AWS EC2 public IPv4 pool; got %s", natEIP)

	natRouteTableID := outputs.must(t, "ec2_nat_route_table_id")
	require.True(t, strings.HasPrefix(natRouteTableID, "rtb-"),
		"EC2 route table id must use rtb-* shape; got %s", natRouteTableID)

	ebsVolumeID := outputs.must(t, "ec2_ebs_volume_id")
	require.True(t, strings.HasPrefix(ebsVolumeID, "vol-"),
		"EBS volume id must use vol-* shape; got %s", ebsVolumeID)
	ebsSnapshotID := outputs.must(t, "ec2_ebs_snapshot_id")
	require.True(t, strings.HasPrefix(ebsSnapshotID, "snap-"),
		"EBS snapshot id must use snap-* shape; got %s", ebsSnapshotID)
	ebsRestoredVolumeID := outputs.must(t, "ec2_ebs_restored_volume_id")
	require.True(t, strings.HasPrefix(ebsRestoredVolumeID, "vol-"),
		"EBS restored volume id must use vol-* shape; got %s", ebsRestoredVolumeID)
	ebsSnapshotCopyID := outputs.must(t, "ec2_ebs_snapshot_copy_id")
	require.True(t, strings.HasPrefix(ebsSnapshotCopyID, "snap-"),
		"EBS snapshot copy id must use snap-* shape; got %s", ebsSnapshotCopyID)
	require.NotEqual(t, ebsSnapshotID, ebsSnapshotCopyID,
		"CopySnapshot must produce a new snapshot id distinct from the source")

	cwAlarmARN := outputs.must(t, "cloudwatch_alarm_arn")
	require.Contains(t, cwAlarmARN, ":alarm:tf-alarm",
		"CloudWatch metric alarm ARN must use the alarm resource path; got %s", cwAlarmARN)
	require.Equal(t, "2", outputs.must(t, "cloudwatch_alarm_p99_datapoints_to_alarm"),
		"aws_cloudwatch_metric_alarm datapoints_to_alarm must round-trip through DescribeAlarms")
	require.Contains(t, outputs.must(t, "cloudwatch_composite_alarm_arn"), ":alarm:tf-composite-alarm",
		"CloudWatch composite alarm ARN must use the alarm resource path")
	cwDashARN := outputs.must(t, "cloudwatch_dashboard_arn")
	require.Contains(t, cwDashARN, ":dashboard/tf-dash",
		"CloudWatch dashboard ARN must use the dashboard resource path; got %s", cwDashARN)

	require.Equal(t, "tf-monthly", outputs.must(t, "budgets_budget_name"),
		"aws_budgets_budget name must round-trip through the Budgets API")
	require.Equal(t, "100", outputs.must(t, "budgets_budget_limit_amount"),
		"aws_budgets_budget limit_amount must round-trip through the Budgets API")
	require.Equal(t, "terraform", outputs.must(t, "budgets_budget_tag_env"),
		"aws_budgets_budget tags must round-trip through TagResource + ListTagsForResource")

	require.Equal(t, "tf-asg", outputs.must(t, "autoscaling_group_name"),
		"Auto Scaling group name must round-trip through provider refresh")

	cmNamespaceARN := outputs.must(t, "service_discovery_namespace_arn")
	require.Contains(t, cmNamespaceARN, ":namespace/ns-",
		"Cloud Map namespace ARN must use the namespace resource path; got %s", cmNamespaceARN)
	require.Equal(t, "terraform", outputs.must(t, "service_discovery_namespace_tag_env"),
		"Cloud Map namespace tags must round-trip through TagResource + ListTagsForResource")
	cmServiceARN := outputs.must(t, "service_discovery_service_arn")
	require.Contains(t, cmServiceARN, ":service/srv-",
		"Cloud Map service ARN must use the service resource path; got %s", cmServiceARN)
	require.Equal(t, "web", outputs.must(t, "service_discovery_service_tag_tier"),
		"Cloud Map service tags must round-trip through TagResource + ListTagsForResource")
	require.Equal(t, "tf-instance", outputs.must(t, "service_discovery_instance_id"),
		"Cloud Map instance must round-trip through RegisterInstance + GetInstance")
	cmHTTPNamespaceARN := outputs.must(t, "service_discovery_http_namespace_arn")
	require.Contains(t, cmHTTPNamespaceARN, ":namespace/ns-",
		"Cloud Map HTTP namespace ARN must use the namespace resource path; got %s", cmHTTPNamespaceARN)
	require.Equal(t, "true", outputs.must(t, "service_discovery_http_service_custom_health_configured"),
		"Cloud Map HealthCheckCustomConfig must round-trip through CreateService + GetService")
	require.Equal(t, outputs.must(t, "service_discovery_namespace_id"),
		outputs.must(t, "service_discovery_namespace_lookup_id"),
		"the DNS-namespace data source must find the namespace through ListNamespaces (TYPE + NAME filters)")
	require.Equal(t, outputs.must(t, "service_discovery_http_namespace_id"),
		outputs.must(t, "service_discovery_http_namespace_lookup_id"),
		"the HTTP-namespace data source must find the namespace through ListNamespaces (HTTP_NAME filter)")
	require.Equal(t, outputs.must(t, "service_discovery_service_id"),
		outputs.must(t, "service_discovery_service_lookup_id"),
		"the service data source must find the service through ListServices (NAMESPACE_ID filter)")

	cloudTrailARN := outputs.must(t, "cloudtrail_arn")
	require.Contains(t, cloudTrailARN, ":trail/tf-trail",
		"CloudTrail ARN must use the trail resource path; got %s", cloudTrailARN)

	efsFSArn := outputs.must(t, "efs_file_system_arn")
	require.Contains(t, efsFSArn, ":file-system/fs-",
		"EFS file system ARN must use the file-system resource path; got %s", efsFSArn)

	require.Equal(t, outputs.must(t, "efs_default_key_arn"), outputs.must(t, "efs_file_system_kms_key_id"),
		"an encrypted file system without kms_key_id uses the AWS managed key aws/elasticfilesystem")

	efsMountTargetID := outputs.must(t, "efs_mount_target_id")
	require.True(t, strings.HasPrefix(efsMountTargetID, "fsmt-"),
		"EFS mount target id must use fsmt-* shape; got %s", efsMountTargetID)

	efsAPArn := outputs.must(t, "efs_access_point_arn")
	require.Contains(t, efsAPArn, ":access-point/fsap-",
		"EFS access point ARN must use the access-point resource path; got %s", efsAPArn)

	cwLogGroupARN := outputs.must(t, "cloudwatch_log_group_arn")
	require.Contains(t, cwLogGroupARN, ":log-group:/aws/sockerless/tf-log-group",
		"CloudWatch Logs log group ARN must include the log-group resource path; got %s", cwLogGroupARN)

	require.Contains(t, slrARN, "aws-service-role/cloudfront.amazonaws.com/",
		"CloudFront SLR ARN must include the cloudfront.amazonaws.com service path; got %s", slrARN)

	s3ARN := outputs.must(t, "s3_bucket_arn")
	require.True(t, strings.HasPrefix(s3ARN, "arn:aws:s3:::tf-test-runner-bucket"),
		"S3 bucket ARN must be the canonical arn:aws:s3:::<bucket> shape; got %s", s3ARN)
	require.Equal(t, "test", outputs.must(t, "s3_bucket_tags_env"),
		"aws_s3_bucket.tags must round-trip through bucket tagging")

	ddbARN := outputs.must(t, "dynamodb_table_arn")
	require.True(t, strings.HasPrefix(ddbARN, "arn:aws:dynamodb:us-east-1:"),
		"DynamoDB table ARN must include the dynamodb-region prefix; got %s", ddbARN)
	require.Contains(t, ddbARN, ":table/tf-test-table",
		"DynamoDB table ARN must end with :table/<name>; got %s", ddbARN)

	kmsKeyARN := outputs.must(t, "kms_key_arn")
	require.Equal(t, "ED25519_SHA_512,ED25519_PH_SHA_512", outputs.must(t, "kms_ed25519_signing_algorithms"))
	require.Contains(t, outputs.must(t, "kms_ed25519_public_key_pem"), "BEGIN PUBLIC KEY")
	require.Equal(t, "ML_DSA_SHAKE_256", outputs.must(t, "kms_mldsa_signing_algorithms"))
	require.Equal(t, "SM2PKE", outputs.must(t, "kms_sm2_encryption_algorithms"))
	secp256k1Block, _ := pem.Decode([]byte(outputs.must(t, "kms_secp256k1_public_key_pem")))
	require.NotNil(t, secp256k1Block, "public_key_pem must hold a PEM block")
	var secp256k1SPKI struct {
		Algorithm struct{ Algorithm, Curve asn1.ObjectIdentifier }
		PublicKey asn1.BitString
	}
	_, err = asn1.Unmarshal(secp256k1Block.Bytes, &secp256k1SPKI)
	require.NoError(t, err)
	require.True(t, secp256k1SPKI.Algorithm.Curve.Equal(asn1.ObjectIdentifier{1, 3, 132, 0, 10}),
		"an ECC_SECG_P256K1 key lies on secp256k1, got curve %v", secp256k1SPKI.Algorithm.Curve)
	require.Equal(t, "bound to its encryption context", outputs.must(t, "kms_bound_plaintext"),
		"aws_kms_secrets decrypts aws_kms_ciphertext under the same encryption context")
	require.True(t, strings.HasPrefix(kmsKeyARN, "arn:aws:kms:"),
		"KMS key ARN must include arn:aws:kms; got %s", kmsKeyARN)

	require.Equal(t, "true", outputs.must(t, "kms_key_rotation_enabled"),
		"enable_key_rotation must round-trip through EnableKeyRotation + GetKeyRotationStatus")

	require.Equal(t, "terraform", outputs.must(t, "kms_key_tag_env"),
		"KMS key tags must round-trip through TagResource + ListResourceTags (else the provider hangs)")

	require.NotEmpty(t, outputs.must(t, "kms_grant_id"),
		"aws_kms_grant must return a grant_id through CreateGrant + ListGrants read-back")

	require.Equal(t, "IMMUTABLE", outputs.must(t, "ecr_repository_tag_mutability"),
		"aws_ecr_repository image_tag_mutability must round-trip through DescribeRepositories")
	require.Contains(t, outputs.must(t, "ecr_repository_url"), ".dkr.ecr.us-east-1.amazonaws.com/tf-runner-repo",
		"aws_ecr_repository repository_url must use the canonical ECR registry host")

	require.Equal(t, "10.251.0.0/16", outputs.must(t, "data_vpc_cidr"),
		"data.aws_vpc by vpc-id filter must read the right VPC's CIDR")
	require.NotEmpty(t, outputs.must(t, "iam_nat_policy_arn"),
		"aws_iam_policy must apply (and destroy via ListPolicyVersions)")
	require.Contains(t, outputs.must(t, "log_group_kms_key_id"), "arn:aws:kms:",
		"aws_cloudwatch_log_group kms_key_id must round-trip through DescribeLogGroups")

	aasResourceID := outputs.must(t, "appautoscaling_target_resource_id")
	require.Contains(t, aasResourceID, "service/tf-test-cluster/",
		"Application Auto Scaling target resource_id must reference the ECS service")
	aasPolicyARN := outputs.must(t, "appautoscaling_policy_arn")
	require.Contains(t, aasPolicyARN, ":scalingPolicy:",
		"PutScalingPolicy must return a scalingPolicy ARN; got %s", aasPolicyARN)

	schedARN := outputs.must(t, "scheduler_schedule_arn")
	require.Contains(t, schedARN, ":schedule/default/tf-runner-schedule",
		"CreateSchedule must return a schedule ARN scoped to its group; got %s", schedARN)

	require.Equal(t, "tf-runner-svc", outputs.must(t, "ecs_service_name"),
		"aws_ecs_service must converge (ACTIVE, runningCount==desiredCount) via the ECS Service family")
	require.Equal(t, outputs.must(t, "service_discovery_service_arn"), outputs.must(t, "ecs_service_registry_arn"),
		"aws_ecs_service must persist its AWS Cloud Map service registry")
	require.Equal(t, "FARGATE,FARGATE_SPOT", outputs.must(t, "ecs_cluster_capacity_providers"),
		"PutClusterCapacityProviders must round-trip through DescribeClusters")
	require.Equal(t, "bridge", outputs.must(t, "ecs_task_definition_bridge_network_mode"),
		"RegisterTaskDefinition must round-trip a non-awsvpc networkMode through DescribeTaskDefinition")

	kmsAliasARN := outputs.must(t, "kms_alias_arn")
	require.Contains(t, kmsAliasARN, ":alias/tf-test-runner",
		"KMS alias ARN must include the alias path; got %s", kmsAliasARN)

	smARN := outputs.must(t, "secretsmanager_secret_arn")
	require.True(t, strings.HasPrefix(smARN, "arn:aws:secretsmanager:us-east-1:"),
		"Secrets Manager ARN must be us-east-1 + account; got %s", smARN)
	require.Contains(t, smARN, ":secret:tf-test-runner-secret-",
		"Secrets Manager ARN must include :secret:<name>-<6char-suffix>; got %s", smARN)
	require.Equal(t, "us-west-2", outputs.must(t, "secretsmanager_secret_replica_region"),
		"Secrets Manager must round-trip the provider-managed replica Region")
	require.Equal(t, outputs.must(t, "secretsmanager_v1_version_id"), outputs.must(t, "secretsmanager_current_version_id"),
		"a version staged AWSPENDING must leave AWSCURRENT on the first version")
	require.Equal(t, "tf-test-runner-secret-payload", outputs.must(t, "secretsmanager_current_secret_string"))
	require.Equal(t, []any{"AWSPENDING"}, outputs["secretsmanager_pending_version_stages"].Value,
		"PutSecretValue VersionStages must round-trip through GetSecretValue")

	ssmARN := outputs.must(t, "ssm_parameter_arn")
	require.Contains(t, ssmARN, ":parameter/tf-test/runner/config",
		"SSM Parameter ARN must include :parameter<leading-slash><name>; got %s", ssmARN)
	require.Equal(t, "tf-test-config-value", outputs.must(t, "ssm_parameter_selected_value"),
		"GetParameter must read the version a name:version selector names")
	require.Equal(t, "1", fmt.Sprint(outputs["ssm_parameter_selected_version"].Value))
	require.Equal(t, "alias/aws/ssm", outputs.must(t, "ssm_secure_parameter_key_id"),
		"a SecureString created without a key takes the default key, which DescribeParameters reports")
	require.Equal(t, "token the runner reads", outputs.must(t, "ssm_secure_parameter_description"))
	require.Equal(t, true, outputs["ssm_secure_parameter_read_sealed"].Value,
		"a SecureString read without decryption answers its ciphertext")
	require.Equal(t, true, outputs["ssm_secure_parameter_read_opened"].Value,
		"a SecureString read with decryption answers its plaintext")
	require.Equal(t, "Advanced", outputs.must(t, "ssm_advanced_parameter_tier"),
		"a value over 4 KB fits the advanced tier, which DescribeParameters reports")
	require.Equal(t, "6000", fmt.Sprint(outputs["ssm_advanced_parameter_length"].Value))

	// The provider reads each bucket subresource back after setting it; a
	// missing or misshapen subresource leaves its output empty or wrong.
	require.Equal(t, "Enabled", outputs.must(t, "s3_bucket_versioning_status"),
		"PutBucketVersioning Status must round-trip through GetBucketVersioning")
	require.Equal(t, "expire-30d", outputs.must(t, "s3_bucket_lifecycle_id"),
		"PutBucketLifecycleConfiguration rule id must round-trip")
	require.Equal(t, "https://app.example.com", outputs.must(t, "s3_bucket_cors_origin"),
		"PutBucketCors allowed_origins[0] must round-trip")
	require.Equal(t, "tf-test-runner-bucket", outputs.must(t, "s3_bucket_policy_bucket"),
		"PutBucketPolicy must round-trip through GetBucketPolicy")
	require.Equal(t, "AES256", outputs.must(t, "s3_bucket_sse_algorithm"),
		"PutBucketEncryption sse_algorithm must round-trip")
	require.Equal(t, "replicate-logs", outputs.must(t, "s3_bucket_replication_rule_id"),
		"PutBucketReplication rule id must round-trip")
	require.Equal(t, "logs/", outputs.must(t, "s3_bucket_logging_target_prefix"),
		"PutBucketLogging target_prefix must round-trip")
	require.Equal(t, "private", outputs.must(t, "s3_bucket_acl_value"),
		"PutBucketAcl acl must round-trip")
	require.Equal(t, "Requester", outputs.must(t, "s3_bucket_request_payment_payer"),
		"PutBucketRequestPayment payer must round-trip")
	require.Equal(t, "Enabled", outputs.must(t, "s3_bucket_accelerate_status"),
		"PutBucketAccelerateConfiguration status must round-trip")
	require.Equal(t, "index.html", outputs.must(t, "s3_bucket_website_index"),
		"PutBucketWebsite IndexDocument.Suffix must round-trip")
	require.Equal(t, "BucketOwnerEnforced", outputs.must(t, "s3_bucket_ownership"),
		"PutBucketOwnershipControls object_ownership must round-trip")
	require.Equal(t, "queue-created", outputs.must(t, "s3_bucket_notification_queue_id"),
		"PutBucketNotificationConfiguration queue id must round-trip")
	require.Equal(t, "GOVERNANCE", outputs.must(t, "s3_bucket_object_lock_mode"),
		"PutObjectLockConfiguration mode must round-trip")
	require.Equal(t, "archive-tier", outputs.must(t, "s3_bucket_intelligent_tiering_name"),
		"PutBucketIntelligentTieringConfiguration name must round-trip")
	require.Equal(t, "inventory-current", outputs.must(t, "s3_bucket_inventory_name"),
		"PutBucketInventoryConfiguration name must round-trip")
	require.Equal(t, "analytics-all", outputs.must(t, "s3_bucket_analytics_name"),
		"PutBucketAnalyticsConfiguration name must round-trip")
	require.Equal(t, "metrics-prefix", outputs.must(t, "s3_bucket_metric_name"),
		"PutBucketMetricsConfiguration name must round-trip")

	destroy := terraformCmd("destroy", "-auto-approve")
	out, err = runTimed(t, "terraform destroy", destroy)
	require.NoError(t, err, "terraform destroy failed:\n%s", out)
}

// runTimed runs a terraform command and kills its process group shortly
// before the test deadline. go test's hard timeout skips t.Cleanup, so without
// the watchdog the provider plugins terraform spawns would outlive the run and
// starve later ones.
func runTimed(t *testing.T, label string, cmd *exec.Cmd) ([]byte, error) {
	t.Helper()
	if len(cmd.Args) > 1 && cmd.Args[1] == "init" {
		unlock, err := tfplugincache.Lock()
		require.NoError(t, err)
		defer unlock()
	}
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf

	start := time.Now()
	require.NoError(t, cmd.Start(), "%s: failed to start", label)

	killGroup := func() {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	}
	t.Cleanup(killGroup)

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var watchdog <-chan time.Time
	if dl, ok := t.Deadline(); ok {
		if d := time.Until(dl) - 20*time.Second; d > 0 {
			timer := time.NewTimer(d)
			defer timer.Stop()
			watchdog = timer.C
		}
	}

	select {
	case err := <-done:
		t.Logf("%s duration=%s", label, time.Since(start).Round(time.Millisecond))
		return buf.Bytes(), err
	case <-watchdog:
		killGroup()
		<-done
		t.Logf("%s TIMED OUT after %s (process group killed to avoid orphans)",
			label, time.Since(start).Round(time.Millisecond))
		return buf.Bytes(), fmt.Errorf("%s timed out near the test deadline", label)
	}
}

func requireIPv4InCIDR(t *testing.T, value, cidr string, msgAndArgs ...any) {
	t.Helper()
	ip := net.ParseIP(value).To4()
	require.NotNil(t, ip, msgAndArgs...)
	_, block, err := net.ParseCIDR(cidr)
	require.NoError(t, err)
	require.True(t, block.Contains(ip), msgAndArgs...)
}

type tfOutputs map[string]struct {
	Sensitive bool        `json:"sensitive"`
	Type      interface{} `json:"type"`
	Value     interface{} `json:"value"`
}

func (o tfOutputs) must(t *testing.T, key string) string {
	t.Helper()
	v, ok := o[key]
	require.True(t, ok, "output %q missing from terraform state", key)
	s, ok := v.Value.(string)
	require.True(t, ok, "output %q is not a string (got %T)", key, v.Value)
	require.NotEmpty(t, s, "output %q is empty", key)
	return s
}

func readOutputs(t *testing.T) tfOutputs {
	t.Helper()
	out, err := terraformCmd("output", "-json").CombinedOutput()
	require.NoError(t, err, "terraform output failed:\n%s", out)
	var outputs tfOutputs
	require.NoError(t, json.Unmarshal(out, &outputs))
	return outputs
}
