package main

import "testing"

func TestAWSPartitionOfResolvesAsTheSDKs(t *testing.T) {
	for region, want := range map[string]string{
		"us-east-1":       "aws",
		"eu-central-2":    "aws",
		"cn-north-1":      "aws-cn",
		"cn-northwest-1":  "aws-cn",
		"us-gov-west-1":   "aws-us-gov",
		"us-iso-east-1":   "aws-iso",
		"us-isob-east-1":  "aws-iso-b",
		"eu-isoe-west-1":  "aws-iso-e",
		"us-isof-south-1": "aws-iso-f",
		"eusc-de-east-1":  "aws-eusc",
		"aws-cn-global":   "aws-cn",
		// Regions the model does not list resolve through each partition's regionRegex.
		"ap-future-9": "aws",
		"cn-future-9": "aws-cn",
		// A name no partition matches falls back to aws, as the SDKs do.
		"mars-north-1": "aws",
	} {
		if got := awsPartitionOf(region); got != want {
			t.Errorf("awsPartitionOf(%q) = %q, want %q", region, got, want)
		}
	}
}

func TestAWSARNBuildersTakeThePartitionOfTheRegion(t *testing.T) {
	t.Setenv("SOCKERLESS_AWS_REGION", "cn-north-1")
	t.Setenv("SOCKERLESS_AWS_ACCOUNT_ID", "111122223333")
	for got, want := range map[string]string{
		awsRegionalARN("sqs", "queue-1"):                          "arn:aws-cn:sqs:cn-north-1:111122223333:queue-1",
		awsGlobalARN("iam", "role/r"):                             "arn:aws-cn:iam::111122223333:role/r",
		awsARNOf("s3", "", "", "bucket/key"):                      "arn:aws-cn:s3:::bucket/key",
		awsARNOf("s3", "us-west-2", "111122223333", "async/1"):    "arn:aws:s3:us-west-2:111122223333:async/1",
		awsARNOf("ec2", "us-gov-east-1", "111122223333", "vpc/x"): "arn:aws-us-gov:ec2:us-gov-east-1:111122223333:vpc/x",
	} {
		if got != want {
			t.Errorf("built %q, want %q", got, want)
		}
	}
}

func TestAWSARNReadersTakeThePartitionOfTheRegion(t *testing.T) {
	t.Setenv("SOCKERLESS_AWS_REGION", "cn-north-1")
	t.Setenv("SOCKERLESS_AWS_ACCOUNT_ID", "111122223333")
	if !awsIsARNOf("arn:aws-cn:sqs:cn-north-1:111122223333:q", "sqs") {
		t.Error("an Amazon SQS queue ARN of the configured partition is not an SQS ARN")
	}
	if awsIsARNOf("arn:aws:sqs:us-east-1:111122223333:q", "sqs") {
		t.Error("an ARN of another partition passes as one of the configured partition")
	}
	if bucket, ok := awsBareARNResource("arn:aws-cn:s3:::bucket/key", "s3"); !ok || bucket != "bucket/key" {
		t.Errorf("read %q, %v from an Amazon S3 object ARN", bucket, ok)
	}
	if _, ok := awsBareARNResource("arn:aws-cn:s3:cn-north-1:111122223333:accesspoint/a", "s3"); ok {
		t.Error("an access point ARN reads as a bucket ARN")
	}
	if integration, ok := sfnIntegration("arn:aws-cn:states:::lambda:invoke"); !ok || integration != "lambda:invoke" {
		t.Errorf("read %q, %v from a Step Functions service integration ARN", integration, ok)
	}
	if !iamIsRootArn(iamRootArn("111122223333")) || iamIsRootArn("arn:aws:iam::111122223333:root") {
		t.Error("iamIsRootArn does not follow the configured partition")
	}
	if name, ok := cwManagedDataIdentifierName("arn:aws-cn:dataprotection::aws:data-identifier/EmailAddress"); !ok || name != "EmailAddress" {
		t.Errorf("read %q, %v from a managed data identifier ARN", name, ok)
	}
	if got := privateCAEndEntityTemplate(); got != "arn:aws-cn:acm-pca:::template/EndEntityCertificate/V1" {
		t.Errorf("end-entity template ARN %q", got)
	}
}
