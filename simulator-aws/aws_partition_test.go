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
