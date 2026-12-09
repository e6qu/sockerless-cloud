package main

import _ "embed"

func iamECSVolumePolicyARN() string {
	return awsARNOf("iam", "", "aws", "policy/service-role/AmazonECSInfrastructureRolePolicyForVolumes")
}

// AWS IAM GetPolicyVersion v5. The public policy reference documents the
// version and its permissions for the ECS infrastructure role.
// https://docs.aws.amazon.com/aws-managed-policy/latest/reference/AmazonECSInfrastructureRolePolicyForVolumes.html
//
//go:embed iam_ecs_volume_policy.json
var iamECSVolumePolicyDocument string

// AWS-managed policy documents are immutable to callers. Keep them out of
// the store used by operations that modify customer-managed policies.
func iamReadPolicy(arn string) (IAMPolicy, bool) {
	if arn == iamECSVolumePolicyARN() {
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
	}
	return iamPolicies.Get(arn)
}
