package main

import _ "embed"

func iamECSVolumePolicyARN() string {
	return awsARNOf("iam", "", "aws", "policy/service-role/AmazonECSInfrastructureRolePolicyForVolumes")
}

func iamAPIGatewayServiceRolePolicyARN() string {
	return awsARNOf("iam", "", "aws", "policy/aws-service-role/APIGatewayServiceRolePolicy")
}

// AWS IAM GetPolicyVersion v5. The public policy reference documents the
// version and its permissions for the ECS infrastructure role.
// https://docs.aws.amazon.com/aws-managed-policy/latest/reference/AmazonECSInfrastructureRolePolicyForVolumes.html
//
//go:embed iam_ecs_volume_policy.json
var iamECSVolumePolicyDocument string

// Version v9, as the AWS Managed Policy Reference publishes it
// (apigateway-service-role-policy.md.gz).
//
//go:embed iam_apigateway_service_role_policy.json
var iamAPIGatewayServiceRolePolicyDocument string

// iamAWSManagedPolicy is an AWS-managed policy the simulator holds. Callers
// cannot change one, so it stays out of the store that operations on
// customer-managed policies modify.
func iamAWSManagedPolicy(arn string) (IAMPolicy, bool) {
	switch arn {
	case iamECSVolumePolicyARN():
		return IAMPolicy{
			PolicyName:       "AmazonECSInfrastructureRolePolicyForVolumes",
			PolicyId:         "ANPAZKAPJZG4JRAUMLGMS",
			Arn:              arn,
			Path:             "/service-role/",
			Description:      "Provides access to other AWS service resources required to manage volumes associated with ECS workloads on your behalf.",
			PolicyDocument:   iamECSVolumePolicyDocument,
			DefaultVersionId: "v5",
			CreateDate:       "2024-01-10T22:56:41Z",
		}, true
	case iamAPIGatewayServiceRolePolicyARN():
		return IAMPolicy{
			PolicyName:       "APIGatewayServiceRolePolicy",
			Arn:              arn,
			Path:             "/aws-service-role/",
			Description:      "Allows API Gateway to manage associated AWS Resources on behalf of the customer.",
			PolicyDocument:   iamAPIGatewayServiceRolePolicyDocument,
			DefaultVersionId: "v9",
			CreateDate:       "2017-10-20T17:23:00Z",
		}, true
	}
	return IAMPolicy{}, false
}

// iamServiceLinkedRolePolicies are the AWS-managed policies attached to a
// service's service-linked role.
var iamServiceLinkedRolePolicies = map[string]func() string{
	"apigateway.amazonaws.com": iamAPIGatewayServiceRolePolicyARN,
}

func iamReadPolicy(arn string) (IAMPolicy, bool) {
	if policy, ok := iamAWSManagedPolicy(arn); ok {
		return policy, true
	}
	return iamPolicies.Get(arn)
}
