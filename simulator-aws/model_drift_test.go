package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"go/parser"
	"go/printer"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// Every operation in every vendored model is implemented, or its absence is
// declared here with the reason. The service-conformance floors count operations
// served, so a re-vendored model's new operations would sit silently
// unimplemented; this fails as soon as a vendored model declares an operation
// whose name appears nowhere in the handwritten source. Scan names rather than
// registration idioms, since the simulators register five ways: the scan cannot
// prove an operation works, but it cannot miss one that does not exist.

// modelScopedDriftExemptions exempts an operation for one model only, keyed
// "<model file>:<operation>", for names another service legitimately implements
// (AWS Glue serves its own CreateSession). Scoped entries skip the staleness
// sweep; an entry citing "BUGS.md <id>" waits on that open row, which
// TestScopedDriftExemptionsCiteOpenBugs holds.
var modelScopedDriftExemptions = map[string]string{
	// The AWS X-Ray slice serves sampling rules, groups, tags and traces; the
	// service graph, insights, sampling targets, encryption, resource policies,
	// indexing rules, trace retrieval and the segment destination are unserved.
	"xray.smithy.json.gz:CancelTraceRetrieval":           "BUGS.md 4193",
	"xray.smithy.json.gz:GetEncryptionConfig":            "BUGS.md 4193",
	"xray.smithy.json.gz:GetIndexingRules":               "BUGS.md 4193",
	"xray.smithy.json.gz:GetInsight":                     "BUGS.md 4193",
	"xray.smithy.json.gz:GetInsightEvents":               "BUGS.md 4193",
	"xray.smithy.json.gz:GetInsightImpactGraph":          "BUGS.md 4193",
	"xray.smithy.json.gz:GetInsightSummaries":            "BUGS.md 4193",
	"xray.smithy.json.gz:GetRetrievedTracesGraph":        "BUGS.md 4193",
	"xray.smithy.json.gz:GetSamplingStatisticSummaries":  "BUGS.md 4193",
	"xray.smithy.json.gz:GetSamplingTargets":             "BUGS.md 4193",
	"xray.smithy.json.gz:GetServiceGraph":                "BUGS.md 4193",
	"xray.smithy.json.gz:GetTimeSeriesServiceStatistics": "BUGS.md 4193",
	"xray.smithy.json.gz:GetTraceGraph":                  "BUGS.md 4193",
	"xray.smithy.json.gz:GetTraceSegmentDestination":     "BUGS.md 4193",
	"xray.smithy.json.gz:ListResourcePolicies":           "BUGS.md 4193",
	"xray.smithy.json.gz:ListRetrievedTraces":            "BUGS.md 4193",
	"xray.smithy.json.gz:PutEncryptionConfig":            "BUGS.md 4193",
	"xray.smithy.json.gz:PutTelemetryRecords":            "BUGS.md 4193",
	"xray.smithy.json.gz:StartTraceRetrieval":            "BUGS.md 4193",
	"xray.smithy.json.gz:UpdateIndexingRule":             "BUGS.md 4193",
	"xray.smithy.json.gz:UpdateTraceSegmentDestination":  "BUGS.md 4193",
	// The AWS AppConfig slice serves no experiments.
	"appconfig.smithy.json.gz:CreateExperimentDefinition": "BUGS.md 4154",
	"appconfig.smithy.json.gz:DeleteExperimentDefinition": "BUGS.md 4154",
	"appconfig.smithy.json.gz:GetExperimentDefinition":    "BUGS.md 4154",
	"appconfig.smithy.json.gz:GetExperimentRun":           "BUGS.md 4154",
	"appconfig.smithy.json.gz:ListExperimentDefinitions":  "BUGS.md 4154",
	"appconfig.smithy.json.gz:ListExperimentRunEvents":    "BUGS.md 4154",
	"appconfig.smithy.json.gz:ListExperimentRuns":         "BUGS.md 4154",
	"appconfig.smithy.json.gz:StartExperimentRun":         "BUGS.md 4154",
	"appconfig.smithy.json.gz:StopExperimentRun":          "BUGS.md 4154",
	"appconfig.smithy.json.gz:UpdateExperimentDefinition": "BUGS.md 4154",
	"appconfig.smithy.json.gz:UpdateExperimentRun":        "BUGS.md 4154",

	"glue.smithy.json.gz:CreateDataQualityEvaluationConfig": "BUGS.md 3996",
	"glue.smithy.json.gz:DeleteDataQualityEvaluationConfig": "BUGS.md 3996",
	"glue.smithy.json.gz:GetDataQualityEvaluationConfig":    "BUGS.md 3996",
	"glue.smithy.json.gz:ListDataQualityEvaluationConfigs":  "BUGS.md 3996",
	"glue.smithy.json.gz:UpdateDataQualityEvaluationConfig": "BUGS.md 3996",
	"glue.smithy.json.gz:GetJobUpgradeAnalysis":             "BUGS.md 3996",
	"glue.smithy.json.gz:StartJobUpgradeAnalysis":           "BUGS.md 3996",
	"glue.smithy.json.gz:StopJobUpgradeAnalysis":            "BUGS.md 3996",

	// The Amazon Cognito user pools slice serves pools, app clients, prefix
	// domains, users and API sign-in; the rest of the service is unserved.
	"cognito-identity-provider.smithy.json.gz:AddCustomAttributes":                  "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AddUserPoolClientSecret":              "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminAddUserToGroup":                  "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminConfirmSignUp":                   "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminDeleteSoftwareToken":             "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminDeleteUserAttributes":            "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminDisableProviderForUser":          "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminForgetDevice":                    "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminGetDevice":                       "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminGetUserAuthFactors":              "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminLinkProviderForUser":             "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminListDevices":                     "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminListGroupsForUser":               "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminListUserAuthEvents":              "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminRemoveUserFromGroup":             "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminResetUserPassword":               "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminSetUserMFAPreference":            "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminSetUserSettings":                 "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminUpdateAuthEventFeedback":         "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminUpdateDeviceStatus":              "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminUpdateUserAttributes":            "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminUserGlobalSignOut":               "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AssociateSoftwareToken":               "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:CompleteWebAuthnRegistration":         "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ConfirmDevice":                        "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ConfirmForgotPassword":                "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ConfirmSignUp":                        "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:CreateIdentityProvider":               "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:CreateManagedLoginBranding":           "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:CreateResourceServer":                 "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:CreateTerms":                          "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:CreateUserImportJob":                  "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:CreateUserPoolReplica":                "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DeleteIdentityProvider":               "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DeleteManagedLoginBranding":           "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DeleteResourceServer":                 "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DeleteTerms":                          "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DeleteUserAttributes":                 "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DeleteUserPoolClientSecret":           "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DeleteUserPoolReplica":                "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DeleteWebAuthnCredential":             "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DescribeIdentityProvider":             "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DescribeManagedLoginBranding":         "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DescribeManagedLoginBrandingByClient": "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DescribeResourceServer":               "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DescribeRiskConfiguration":            "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DescribeTerms":                        "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DescribeTermsByClient":                "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DescribeUserImportJob":                "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ForgetDevice":                         "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ForgotPassword":                       "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:GetCSVHeader":                         "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:GetClientToken":                       "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:GetDevice":                            "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:GetIdentityProviderByIdentifier":      "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:GetLogDeliveryConfiguration":          "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:GetProvisionedLimit":                  "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:GetSigningCertificate":                "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:GetTokensFromRefreshToken":            "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:GetUICustomization":                   "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:GetUserAttributeVerificationCode":     "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:GetUserAuthFactors":                   "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:GlobalSignOut":                        "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ListDevices":                          "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ListIdentityProviders":                "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ListResourceServers":                  "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ListTerms":                            "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ListUserImportJobs":                   "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ListUserPoolClientSecrets":            "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ListUserPoolReplicas":                 "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ListUsersInGroup":                     "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ListWebAuthnCredentials":              "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ResendConfirmationCode":               "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:RevokeToken":                          "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:SetLogDeliveryConfiguration":          "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:SetRiskConfiguration":                 "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:SetUICustomization":                   "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:SetUserMFAPreference":                 "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:SetUserSettings":                      "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:SignUp":                               "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:StartUserImportJob":                   "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:StartWebAuthnRegistration":            "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:StopUserImportJob":                    "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:UpdateAuthEventFeedback":              "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:UpdateDeviceStatus":                   "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:UpdateIdentityProvider":               "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:UpdateManagedLoginBranding":           "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:UpdateProvisionedLimit":               "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:UpdateResourceServer":                 "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:UpdateTerms":                          "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:UpdateUserAttributes":                 "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:UpdateUserPoolDomain":                 "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:UpdateUserPoolReplica":                "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:VerifySoftwareToken":                  "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:VerifyUserAttribute":                  "BUGS.md 3889",
	// Amazon EC2 published transit gateway attachment NAT on 2026-10-22, and
	// the aws-sdk-go-v2 release that carries it is still in its adoption
	// quarantine, so no SDK test can drive an implementation yet.
	"ec2.smithy.json.gz:GetTransitGatewayAttachmentNatConfiguration":    "BUGS.md 3574",
	"ec2.smithy.json.gz:ModifyTransitGatewayAttachmentNatConfiguration": "BUGS.md 3574",
	// Amazon EC2 image findings need Amazon Inspector's AMI scans, and Amazon
	// ECR replication backfill needs replication that copies images.
	"ec2.smithy.json.gz:GetImageFindings":                   "BUGS.md 3794",
	"ecr.smithy.json.gz:DescribeReplicationBackfillResults": "BUGS.md 3794",
	"ecr.smithy.json.gz:ListReplicationBackfills":           "BUGS.md 3794",
	"ecr.smithy.json.gz:StartReplicationBackfill":           "BUGS.md 3794",
	"ecr.smithy.json.gz:StopReplicationBackfill":            "BUGS.md 3794",
	// Amazon EC2 published Capacity Manager supportability scores on
	// 2026-10-28, and the SDK release that carries them is in its quarantine.

	// The Amazon EC2 operations the re-vendored model added.
	"ec2.smithy.json.gz:AcceptTransitGatewaySseConnectAttachment":                "BUGS.md 4166",
	"ec2.smithy.json.gz:AssociateKmsKeyId":                                       "BUGS.md 4166",
	"ec2.smithy.json.gz:AssociateNetworkingFlexCostAllocationPolicy":             "BUGS.md 4166",
	"ec2.smithy.json.gz:CreateMetricCategory":                                    "BUGS.md 4166",
	"ec2.smithy.json.gz:CreateNetworkingFlexCostAllocationPolicy":                "BUGS.md 4166",
	"ec2.smithy.json.gz:CreateSecondaryNetworkAcl":                               "BUGS.md 4166",
	"ec2.smithy.json.gz:CreateSecondaryNetworkAclAssociation":                    "BUGS.md 4166",
	"ec2.smithy.json.gz:CreateSecondaryNetworkAclEntries":                        "BUGS.md 4166",
	"ec2.smithy.json.gz:CreateTransitGatewayNetworkFunctionAttachment":           "BUGS.md 4166",
	"ec2.smithy.json.gz:CreateVirtualEdgeNetworkGateway":                         "BUGS.md 4166",
	"ec2.smithy.json.gz:CreateVirtualEdgeNetworkGatewayAllowedAdvertisement":     "BUGS.md 4166",
	"ec2.smithy.json.gz:CreateVirtualEdgeNetworkGatewayRouteTable":               "BUGS.md 4166",
	"ec2.smithy.json.gz:CreateVirtualEdgeNetworkGatewayRouteTableAssociation":    "BUGS.md 4166",
	"ec2.smithy.json.gz:CreateVirtualEdgeNetworkGatewayRoutes":                   "BUGS.md 4166",
	"ec2.smithy.json.gz:CreateVirtualEdgeNetworkRouteServerPeer":                 "BUGS.md 4166",
	"ec2.smithy.json.gz:DeleteMetricCategory":                                    "BUGS.md 4166",
	"ec2.smithy.json.gz:DeleteNetworkingFlexCostAllocationPolicies":              "BUGS.md 4166",
	"ec2.smithy.json.gz:DeleteSecondaryNetworkAcl":                               "BUGS.md 4166",
	"ec2.smithy.json.gz:DeleteSecondaryNetworkAclAssociation":                    "BUGS.md 4166",
	"ec2.smithy.json.gz:DeleteSecondaryNetworkAclEntries":                        "BUGS.md 4166",
	"ec2.smithy.json.gz:DeleteTransitGatewayNetworkFunctionAttachment":           "BUGS.md 4166",
	"ec2.smithy.json.gz:DeleteVirtualEdgeNetworkGateway":                         "BUGS.md 4166",
	"ec2.smithy.json.gz:DeleteVirtualEdgeNetworkGatewayAllowedAdvertisement":     "BUGS.md 4166",
	"ec2.smithy.json.gz:DeleteVirtualEdgeNetworkGatewayRouteTable":               "BUGS.md 4166",
	"ec2.smithy.json.gz:DeleteVirtualEdgeNetworkGatewayRouteTableAssociation":    "BUGS.md 4166",
	"ec2.smithy.json.gz:DeleteVirtualEdgeNetworkGatewayRoutes":                   "BUGS.md 4166",
	"ec2.smithy.json.gz:DeleteVirtualEdgeNetworkRouteServerPeer":                 "BUGS.md 4166",
	"ec2.smithy.json.gz:DescribeMetricCategories":                                "BUGS.md 4166",
	"ec2.smithy.json.gz:DescribeNetworkingFlexCostAllocationPolicies":            "BUGS.md 4166",
	"ec2.smithy.json.gz:DescribeNetworkingFlexCostAllocationPolicyAssociations":  "BUGS.md 4166",
	"ec2.smithy.json.gz:DescribeSecondaryNetworkAclAssociations":                 "BUGS.md 4166",
	"ec2.smithy.json.gz:DescribeSecondaryNetworkAclEntries":                      "BUGS.md 4166",
	"ec2.smithy.json.gz:DescribeSecondaryNetworkAcls":                            "BUGS.md 4166",
	"ec2.smithy.json.gz:DescribeTransitGatewayNetworkFunctionAttachments":        "BUGS.md 4166",
	"ec2.smithy.json.gz:DescribeVirtualEdgeNetworkGatewayAllowedAdvertisements":  "BUGS.md 4166",
	"ec2.smithy.json.gz:DescribeVirtualEdgeNetworkGatewayRouteTableAssociations": "BUGS.md 4166",
	"ec2.smithy.json.gz:DescribeVirtualEdgeNetworkGatewayRouteTableFib":          "BUGS.md 4166",
	"ec2.smithy.json.gz:DescribeVirtualEdgeNetworkGatewayRouteTableRib":          "BUGS.md 4166",
	"ec2.smithy.json.gz:DescribeVirtualEdgeNetworkGatewayRouteTables":            "BUGS.md 4166",
	"ec2.smithy.json.gz:DescribeVirtualEdgeNetworkGatewayRoutes":                 "BUGS.md 4166",
	"ec2.smithy.json.gz:DescribeVirtualEdgeNetworkGateways":                      "BUGS.md 4166",
	"ec2.smithy.json.gz:DescribeVirtualEdgeNetworkRouteServerPeers":              "BUGS.md 4166",
	"ec2.smithy.json.gz:DisableAwsOrganizationsFeature":                          "BUGS.md 4166",
	"ec2.smithy.json.gz:DisableAwsOrganizationsManagement":                       "BUGS.md 4166",
	"ec2.smithy.json.gz:DisassociateKmsKeyId":                                    "BUGS.md 4166",
	"ec2.smithy.json.gz:DisassociateNetworkingFlexCostAllocationPolicy":          "BUGS.md 4166",
	"ec2.smithy.json.gz:EnableAwsOrganizationsFeature":                           "BUGS.md 4166",
	"ec2.smithy.json.gz:EnableAwsOrganizationsManagement":                        "BUGS.md 4166",
	"ec2.smithy.json.gz:FailoverVolumes":                                         "BUGS.md 4166",
	"ec2.smithy.json.gz:GetAwsOrganizationsFeatureState":                         "BUGS.md 4166",
	"ec2.smithy.json.gz:GetNetworkingFlexCostAllocationPolicyVersions":           "BUGS.md 4166",
	"ec2.smithy.json.gz:ModifyMetricCategory":                                    "BUGS.md 4166",
	"ec2.smithy.json.gz:ModifyNetworkingFlexCostAllocationPolicy":                "BUGS.md 4166",
	"ec2.smithy.json.gz:ModifySecurityGroupAttribute":                            "BUGS.md 4166",
	"ec2.smithy.json.gz:ModifyTransitGatewayNetworkFunctionAttachment":           "BUGS.md 4166",
	"ec2.smithy.json.gz:ModifyTransitGatewayPeeringAttachment":                   "BUGS.md 4166",
	"ec2.smithy.json.gz:RejectTransitGatewaySseConnectAttachment":                "BUGS.md 4166",
	"ec2.smithy.json.gz:ResetSecurityGroupAttribute":                             "BUGS.md 4166",

	// IAM workload identity, organization-level resources and OpenID Connect provider updates.
	"iam.smithy.json.gz:CreateWorkloadIdentityProvider":                  "BUGS.md 4167",
	"iam.smithy.json.gz:CreateWorkloadIdentityProviderOutboundSigner":    "BUGS.md 4167",
	"iam.smithy.json.gz:CreateWorkloadIdentityTemplate":                  "BUGS.md 4167",
	"iam.smithy.json.gz:DeleteWorkloadIdentityProvider":                  "BUGS.md 4167",
	"iam.smithy.json.gz:DeleteWorkloadIdentityProviderOutboundSigner":    "BUGS.md 4167",
	"iam.smithy.json.gz:DeleteWorkloadIdentityProviderResourcePolicy":    "BUGS.md 4167",
	"iam.smithy.json.gz:DeleteWorkloadIdentityTemplate":                  "BUGS.md 4167",
	"iam.smithy.json.gz:DeleteWorkloadIdentityTemplateAttestationPolicy": "BUGS.md 4167",
	"iam.smithy.json.gz:DisableOrganizationLevelResources":               "BUGS.md 4167",
	"iam.smithy.json.gz:DisableWorkloadIdentityProviderOutboundSigner":   "BUGS.md 4167",
	"iam.smithy.json.gz:EnableOrganizationLevelResources":                "BUGS.md 4167",
	"iam.smithy.json.gz:EnableWorkloadIdentityProviderOutboundSigner":    "BUGS.md 4167",
	"iam.smithy.json.gz:GetWorkloadIdentityProvider":                     "BUGS.md 4167",
	"iam.smithy.json.gz:GetWorkloadIdentityProviderDeletionStatus":       "BUGS.md 4167",
	"iam.smithy.json.gz:GetWorkloadIdentityProviderResourcePolicy":       "BUGS.md 4167",
	"iam.smithy.json.gz:GetWorkloadIdentityTemplate":                     "BUGS.md 4167",
	"iam.smithy.json.gz:GetWorkloadIdentityTemplateAttestationPolicy":    "BUGS.md 4167",
	"iam.smithy.json.gz:ListWorkloadIdentityProviderOutboundSigners":     "BUGS.md 4167",
	"iam.smithy.json.gz:ListWorkloadIdentityProviderTags":                "BUGS.md 4167",
	"iam.smithy.json.gz:ListWorkloadIdentityProviders":                   "BUGS.md 4167",
	"iam.smithy.json.gz:ListWorkloadIdentityTemplateTags":                "BUGS.md 4167",
	"iam.smithy.json.gz:ListWorkloadIdentityTemplates":                   "BUGS.md 4167",
	"iam.smithy.json.gz:PutWorkloadIdentityProviderResourcePolicy":       "BUGS.md 4167",
	"iam.smithy.json.gz:PutWorkloadIdentityTemplateAttestationPolicy":    "BUGS.md 4167",
	"iam.smithy.json.gz:TagWorkloadIdentityProvider":                     "BUGS.md 4167",
	"iam.smithy.json.gz:TagWorkloadIdentityTemplate":                     "BUGS.md 4167",
	"iam.smithy.json.gz:UntagWorkloadIdentityProvider":                   "BUGS.md 4167",
	"iam.smithy.json.gz:UntagWorkloadIdentityTemplate":                   "BUGS.md 4167",
	"iam.smithy.json.gz:UpdateOpenIDConnectProvider":                     "BUGS.md 4167",
	"iam.smithy.json.gz:UpdateWorkloadIdentityProviderOutboundSigner":    "BUGS.md 4167",

	// AWS STS workload identity.
	"sts.smithy.json.gz:GetScopedCredentials":         "BUGS.md 4167",
	"sts.smithy.json.gz:GetTrustBundles":              "BUGS.md 4167",
	"sts.smithy.json.gz:IssueWorkloadIdentityContext": "BUGS.md 4167",

	// Amazon RDS DB cluster groups, data groups, branches and integration resync.
	"rds.smithy.json.gz:AddDBClusterToDBClusterGroup":                 "BUGS.md 4168",
	"rds.smithy.json.gz:CreateDBClusterGroup":                         "BUGS.md 4168",
	"rds.smithy.json.gz:CreateDBClusterGroupSnapshot":                 "BUGS.md 4168",
	"rds.smithy.json.gz:CreateDataGroup":                              "BUGS.md 4168",
	"rds.smithy.json.gz:DeleteDBClusterGroup":                         "BUGS.md 4168",
	"rds.smithy.json.gz:DeleteDBClusterGroupAutomatedBackup":          "BUGS.md 4168",
	"rds.smithy.json.gz:DeleteDBClusterGroupSnapshot":                 "BUGS.md 4168",
	"rds.smithy.json.gz:DeleteDataGroup":                              "BUGS.md 4168",
	"rds.smithy.json.gz:DescribeBranches":                             "BUGS.md 4168",
	"rds.smithy.json.gz:DescribeDBClusterGroupAutomatedBackupMembers": "BUGS.md 4168",
	"rds.smithy.json.gz:DescribeDBClusterGroupAutomatedBackups":       "BUGS.md 4168",
	"rds.smithy.json.gz:DescribeDBClusterGroupSnapshots":              "BUGS.md 4168",
	"rds.smithy.json.gz:DescribeDBClusterGroups":                      "BUGS.md 4168",
	"rds.smithy.json.gz:DescribeDBClusterSnapshotDataGroups":          "BUGS.md 4168",
	"rds.smithy.json.gz:DescribeDataGroupRestoreWindows":              "BUGS.md 4168",
	"rds.smithy.json.gz:DescribeDataGroups":                           "BUGS.md 4168",
	"rds.smithy.json.gz:ModifyDBClusterGroup":                         "BUGS.md 4168",
	"rds.smithy.json.gz:ModifyDataGroup":                              "BUGS.md 4168",
	"rds.smithy.json.gz:MoveDataGroup":                                "BUGS.md 4168",
	"rds.smithy.json.gz:RemoveDBClusterFromDBClusterGroup":            "BUGS.md 4168",
	"rds.smithy.json.gz:RestoreDBClusterGroupFromSnapshot":            "BUGS.md 4168",
	"rds.smithy.json.gz:RestoreDBClusterGroupToPointInTime":           "BUGS.md 4168",
	"rds.smithy.json.gz:ResyncIntegration":                            "BUGS.md 4168",

	// Amazon Cognito user sessions, point-in-time recovery, client metadata document policies and derived tokens.
	"cognito-identity-provider.smithy.json.gz:AdminListUserSessions":                 "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:AdminRevokeUserSession":                "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:CancelPointInTimeRecovery":             "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:CreateCIMDPolicy":                      "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DeleteCIMDPolicy":                      "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DescribeCIMDPolicy":                    "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:DescribePointInTimeRecovery":           "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:GetDerivedToken":                       "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:GetUserPoolClientSessionConfiguration": "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:GetUserPoolSessionConfiguration":       "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:InitiatePointInTimeRecovery":           "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ListCIMDPolicies":                      "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ListClientMetadataURLs":                "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ListPointInTimeRecoveries":             "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:ListUserSessions":                      "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:RevokeUserSession":                     "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:SetUserPoolClientSessionConfiguration": "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:SetUserPoolSessionConfiguration":       "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:StartPointInTimeRecovery":              "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:UpdateCIMDPolicy":                      "BUGS.md 3889",
	"cognito-identity-provider.smithy.json.gz:UpdateClientMetadataURLState":          "BUGS.md 3889",

	// AWS Certificate Manager member certificates and certificate inventory.
	"acm.smithy.json.gz:DeleteMemberCertificate":           "BUGS.md 4169",
	"acm.smithy.json.gz:DeleteMemberCertificateAuthority":  "BUGS.md 4169",
	"acm.smithy.json.gz:GetInventoryInsights":              "BUGS.md 4169",
	"acm.smithy.json.gz:ListInventoryFindings":             "BUGS.md 4169",
	"acm.smithy.json.gz:ListInventoryRelatedResources":     "BUGS.md 4169",
	"acm.smithy.json.gz:ListInventoryUsages":               "BUGS.md 4169",
	"acm.smithy.json.gz:RenewMemberCertificate":            "BUGS.md 4169",
	"acm.smithy.json.gz:RestoreMemberCertificateAuthority": "BUGS.md 4169",
	"acm.smithy.json.gz:RevokeMemberCertificate":           "BUGS.md 4169",
	"acm.smithy.json.gz:RevokeMemberIssuedCertificate":     "BUGS.md 4169",
	"acm.smithy.json.gz:SearchInventory":                   "BUGS.md 4169",
	"acm.smithy.json.gz:UpdateMemberCertificateAuthority":  "BUGS.md 4169",
	"acm.smithy.json.gz:UpdateMemberCertificateOptions":    "BUGS.md 4169",

	// AWS Private CA replicas and associations.
	"acm-pca.smithy.json.gz:BatchCreateCertificateAuthorityReplica": "BUGS.md 4169",
	"acm-pca.smithy.json.gz:CreateCertificateAuthorityAssociation":  "BUGS.md 4169",
	"acm-pca.smithy.json.gz:CreateCertificateAuthorityReplica":      "BUGS.md 4169",
	"acm-pca.smithy.json.gz:DeleteCertificateAuthorityAssociation":  "BUGS.md 4169",
	"acm-pca.smithy.json.gz:ListCertificateAuthorityAssociations":   "BUGS.md 4169",
	"acm-pca.smithy.json.gz:ListCertificateAuthorityReplicas":       "BUGS.md 4169",

	// AWS Lambda durable executions and layers as resources.
	"lambda.smithy.json.gz:CancelDurableExecutionJob":       "BUGS.md 4170",
	"lambda.smithy.json.gz:CreateLayer":                     "BUGS.md 4170",
	"lambda.smithy.json.gz:DeleteDurableExecution":          "BUGS.md 4170",
	"lambda.smithy.json.gz:DeleteLayer":                     "BUGS.md 4170",
	"lambda.smithy.json.gz:GetDurableExecutionJob":          "BUGS.md 4170",
	"lambda.smithy.json.gz:GetLayer":                        "BUGS.md 4170",
	"lambda.smithy.json.gz:ListDurableExecutionJobs":        "BUGS.md 4170",
	"lambda.smithy.json.gz:PauseDurableExecution":           "BUGS.md 4170",
	"lambda.smithy.json.gz:ResumeDurableExecution":          "BUGS.md 4170",
	"lambda.smithy.json.gz:StopDurableExecutionsByFunction": "BUGS.md 4170",
	"lambda.smithy.json.gz:UpdateLayer":                     "BUGS.md 4170",

	// Amazon Kinesis Data Streams queues.
	"kinesis.smithy.json.gz:AcknowledgeDeadLetterQueueRecords":      "BUGS.md 4171",
	"kinesis.smithy.json.gz:AcknowledgeQueueRecords":                "BUGS.md 4171",
	"kinesis.smithy.json.gz:DescribeQueue":                          "BUGS.md 4171",
	"kinesis.smithy.json.gz:ReceiveDeadLetterQueueRecords":          "BUGS.md 4171",
	"kinesis.smithy.json.gz:ReceiveQueueRecords":                    "BUGS.md 4171",
	"kinesis.smithy.json.gz:RestoreDeadLetterQueueRecords":          "BUGS.md 4171",
	"kinesis.smithy.json.gz:UpdateDeadLetterQueueRecordsVisibility": "BUGS.md 4171",
	"kinesis.smithy.json.gz:UpdateQueue":                            "BUGS.md 4171",
	"kinesis.smithy.json.gz:UpdateQueueRecordsVisibility":           "BUGS.md 4171",

	// Amazon Route 53 health check sources, record set protections, change batches and hosted zone tiers.
	"route-53.smithy.json.gz:CreateHealthCheckSource":            "BUGS.md 4172",
	"route-53.smithy.json.gz:CreateResourceRecordSetProtections": "BUGS.md 4172",
	"route-53.smithy.json.gz:DeleteHealthCheckSource":            "BUGS.md 4172",
	"route-53.smithy.json.gz:DeleteResourceRecordSetProtections": "BUGS.md 4172",
	"route-53.smithy.json.gz:GetHealthCheckSource":               "BUGS.md 4172",
	"route-53.smithy.json.gz:GetHostedZoneChangeBatch":           "BUGS.md 4172",
	"route-53.smithy.json.gz:ListHealthCheckSources":             "BUGS.md 4172",
	"route-53.smithy.json.gz:ListHealthChecksBySource":           "BUGS.md 4172",
	"route-53.smithy.json.gz:ListHostedZoneChangeBatches":        "BUGS.md 4172",
	"route-53.smithy.json.gz:ListResourceRecordSetChanges":       "BUGS.md 4172",
	"route-53.smithy.json.gz:ListResourceRecordSetProtections":   "BUGS.md 4172",
	"route-53.smithy.json.gz:UpdateHostedZoneTier":               "BUGS.md 4172",

	// AWS Glue catalog discovery, lineage and system tables.
	"glue.smithy.json.gz:GetCatalogDiscovery": "BUGS.md 3996",
	"glue.smithy.json.gz:GetLineageNode":      "BUGS.md 3996",
	"glue.smithy.json.gz:GetSystemTable":      "BUGS.md 3996",
	"glue.smithy.json.gz:PostLineageEvent":    "BUGS.md 3996",
	"glue.smithy.json.gz:PutCatalogDiscovery": "BUGS.md 3996",
	"glue.smithy.json.gz:UpdateSystemTable":   "BUGS.md 3996",

	// AWS WAF events.
	"wafv2.smithy.json.gz:GetEvent":           "BUGS.md 4173",
	"wafv2.smithy.json.gz:GetEventActor":      "BUGS.md 4173",
	"wafv2.smithy.json.gz:ListEventActors":    "BUGS.md 4173",
	"wafv2.smithy.json.gz:ListEvents":         "BUGS.md 4173",
	"wafv2.smithy.json.gz:ListEventsByWebACL": "BUGS.md 4173",

	// Amazon DynamoDB bulk operations.
	"dynamodb.smithy.json.gz:CancelBulkOperation":   "BUGS.md 4174",
	"dynamodb.smithy.json.gz:DescribeBulkOperation": "BUGS.md 4174",
	"dynamodb.smithy.json.gz:ListBulkOperations":    "BUGS.md 4174",
	"dynamodb.smithy.json.gz:StartBulkPutItems":     "BUGS.md 4174",

	// AWS Secrets Manager cross-account replicas and resource policy listing.
	"secrets-manager.smithy.json.gz:AssociateCrossAccountReplica":    "BUGS.md 4175",
	"secrets-manager.smithy.json.gz:DisassociateCrossAccountReplica": "BUGS.md 4175",
	"secrets-manager.smithy.json.gz:ListResourcePolicies":            "BUGS.md 4175",

	// Amazon S3 bucket default storage class and part reads.
	"s3.smithy.json.gz:GetBucketDefaultStorageClass": "BUGS.md 4176",
	"s3.smithy.json.gz:GetPart":                      "BUGS.md 4176",
	"s3.smithy.json.gz:PutBucketDefaultStorageClass": "BUGS.md 4176",

	// AWS Budgets spend, Systems Manager default host management and Amazon EFS mount sessions.
	"budgets.smithy.json.gz:DescribeBudgetSpend":                      "BUGS.md 4177",
	"budgets.smithy.json.gz:DescribeBudgetSpendForPrincipal":          "BUGS.md 4177",
	"ssm.smithy.json.gz:DeregisterDefaultHostManagementConfiguration": "BUGS.md 4177",
	"ssm.smithy.json.gz:RegisterDefaultHostManagementConfiguration":   "BUGS.md 4177",
	"efs.smithy.json.gz:CreateMountSession":                           "BUGS.md 4177",
}

var modelDriftExemptions = map[string]string{
	// S3 routes bucket subresources by query parameter, so these operation
	// names never appear as strings; each is served by the subresource table
	// in s3_bucket_subresources.go. The names are listed rather than the
	// files skipped, so a *new* S3 operation still trips the gate.
	"DeleteBucketAnalyticsConfiguration":          "s3 ?analytics subresource",
	"PutBucketEncryption":                         "s3 ?encryption subresource",
	"PutBucketNotificationConfiguration":          "s3 ?notification subresource",
	"DeleteBucketCors":                            "s3 ?cors subresource",
	"DeleteBucketEncryption":                      "s3 ?encryption subresource",
	"DeleteBucketIntelligentTieringConfiguration": "s3 ?intelligent-tiering subresource",
	"DeleteBucketLifecycle":                       "s3 ?lifecycle subresource",
	"DeleteBucketMetricsConfiguration":            "s3 ?metrics subresource",
	"DeleteBucketOwnershipControls":               "s3 ?ownershipControls subresource",
	"DeleteBucketReplication":                     "s3 ?replication subresource",
	"DeleteBucketTagging":                         "s3 ?tagging subresource",
	"DeleteBucketWebsite":                         "s3 ?website subresource",
	"DeletePublicAccessBlock":                     "s3 ?publicAccessBlock subresource",
	"GetBucketAccelerateConfiguration":            "s3 ?accelerate subresource",
	"GetBucketCors":                               "s3 ?cors subresource",
	"GetBucketEncryption":                         "s3 ?encryption subresource",
	"GetBucketLifecycleConfiguration":             "s3 ?lifecycle subresource",
	"GetBucketLogging":                            "s3 ?logging subresource",
	"GetBucketNotificationConfiguration":          "s3 ?notification subresource",
	"GetBucketOwnershipControls":                  "s3 ?ownershipControls subresource",
	"GetBucketReplication":                        "s3 ?replication subresource",
	"GetBucketRequestPayment":                     "s3 ?requestPayment subresource",
	"GetBucketTagging":                            "s3 ?tagging subresource",
	"GetBucketVersioning":                         "s3 ?versioning subresource",
	"GetBucketWebsite":                            "s3 ?website subresource",
	"GetPublicAccessBlock":                        "s3 ?publicAccessBlock subresource",
	"PutBucketAccelerateConfiguration":            "s3 ?accelerate subresource",
	"PutBucketAnalyticsConfiguration":             "s3 ?analytics subresource",
	"PutBucketCors":                               "s3 ?cors subresource",
	"PutBucketIntelligentTieringConfiguration":    "s3 ?intelligent-tiering subresource",
	"PutBucketLifecycleConfiguration":             "s3 ?lifecycle subresource",
	"PutBucketLogging":                            "s3 ?logging subresource",
	"PutBucketMetricsConfiguration":               "s3 ?metrics subresource",
	"PutBucketOwnershipControls":                  "s3 ?ownershipControls subresource",
	"PutBucketReplication":                        "s3 ?replication subresource",
	"PutBucketRequestPayment":                     "s3 ?requestPayment subresource",
	"PutBucketTagging":                            "s3 ?tagging subresource",
	"PutBucketVersioning":                         "s3 ?versioning subresource",
	"PutBucketWebsite":                            "s3 ?website subresource",
	"PutPublicAccessBlock":                        "s3 ?publicAccessBlock subresource",
}

func TestVendoredModelOperationsAreImplementedOrExempt(t *testing.T) {
	source := readAllHandwrittenSource(t)
	models, err := filepath.Glob(filepath.Join("..", "specs", "cloud-api", "aws", "*.smithy.json.gz"))
	if err != nil || len(models) == 0 {
		t.Fatalf("no vendored models found: %v", err)
	}
	var missing []string
	for _, path := range models {
		for _, operation := range modelOperations(t, path) {
			if sourceNamesOperation(source, operation) {
				continue
			}
			if _, exempt := modelDriftExemptions[operation]; exempt {
				continue
			}
			if _, exempt := modelScopedDriftExemptions[filepath.Base(path)+":"+operation]; exempt {
				continue
			}
			missing = append(missing,
				filepath.Base(path)+": "+operation)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("%d model operation(s) appear nowhere in the handwritten source — "+
			"a model was re-vendored with operations the simulator does not implement. "+
			"Implement them, or exempt each with its reason:\n  %s",
			len(missing), strings.Join(missing, "\n  "))
	}

	// The exemption list may only shrink truthfully: an entry whose operation
	// has since been implemented is stale and hides nothing.
	for operation := range modelDriftExemptions {
		if sourceNamesOperation(source, operation) {
			t.Errorf("exemption for %q is stale: the operation now appears in the source; remove the entry",
				operation)
		}
	}
}

// sourceNamesOperation reports whether the source names an operation. A bare
// substring search counts a longer name that merely contains a shorter one —
// DeleteBucketLifecycleConfiguration would mark DeleteBucketLifecycle as
// implemented — and would silently stop covering the shorter operation, so the
// name has to end where the operation's name ends. It may be preceded by
// anything, because handlers are conventionally named for the operation with a
// prefix (handleS3ListJobs serves ListJobs).
func sourceNamesOperation(source, operation string) bool {
	for i := 0; ; {
		j := strings.Index(source[i:], operation)
		if j < 0 {
			return false
		}
		end := i + j + len(operation)
		if !isGoIdentifierRune(source, end) {
			return true
		}
		i = i + j + 1
	}
}

// isGoIdentifierRune reports whether the byte at an index continues an
// identifier, treating an index outside the source as a boundary.
func isGoIdentifierRune(source string, index int) bool {
	if index < 0 || index >= len(source) {
		return false
	}
	c := source[index]
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// readAllHandwrittenSource returns the handwritten source with comments
// stripped, so an operation mentioned in prose does not count as implemented.
func readAllHandwrittenSource(t *testing.T) string {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var source strings.Builder
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") ||
			strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, "_gen.go") {
			continue
		}
		// Parsing without parser.ParseComments drops every comment from the
		// syntax tree, so the re-printed file carries code only.
		parsed, parseErr := parser.ParseFile(fset, name, nil, 0)
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		var stripped bytes.Buffer
		if printErr := printer.Fprint(&stripped, fset, parsed); printErr != nil {
			t.Fatal(printErr)
		}
		source.Write(stripped.Bytes())
		source.WriteByte('\n')
	}
	return source.String()
}

func modelOperations(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	var model struct {
		Shapes map[string]struct {
			Type string `json:"type"`
		} `json:"shapes"`
	}
	if err := json.Unmarshal(raw, &model); err != nil {
		t.Fatal(err)
	}
	var operations []string
	for shapeID, shape := range model.Shapes {
		if shape.Type != "operation" {
			continue
		}
		operations = append(operations, shapeID[strings.LastIndex(shapeID, "#")+1:])
	}
	sort.Strings(operations)
	return operations
}

// TestS3SubresourceExemptionsAreRouted holds each S3 exemption to its reason: the
// bucket-subresource table must route the named subresource with the verb the
// operation needs, so a deleted table entry cannot leave its operations exempted
// and unserved.
func TestS3SubresourceExemptionsAreRouted(t *testing.T) {
	for operation, reason := range modelDriftExemptions {
		sub, ok := strings.CutPrefix(reason, "s3 ?")
		if !ok {
			t.Errorf("%s: exemption reason %q is not an S3 subresource claim; this test only "+
				"knows how to verify those, so either state the subresource or verify the new class",
				operation, reason)
			continue
		}
		sub, ok = strings.CutSuffix(sub, " subresource")
		if !ok {
			t.Errorf("%s: exemption reason %q does not end in \" subresource\"", operation, reason)
			continue
		}
		spec, routed := bucketSubresourceHandlers[sub]
		if !routed {
			t.Errorf("%s: exempted as the %q subresource, but the bucket-subresource table does "+
				"not route %q — the operation is unserved, not routed by query parameter",
				operation, sub, sub)
			continue
		}
		switch {
		case strings.HasPrefix(operation, "Put") && spec.putStatus == 0:
			t.Errorf("%s: the %q subresource has no PUT shape, so the exemption's claim that this "+
				"operation is routed there is false", operation, sub)
		case strings.HasPrefix(operation, "Delete") && !spec.hasDelete:
			t.Errorf("%s: the %q subresource does not accept DELETE, so the exemption's claim that "+
				"this operation is routed there is false", operation, sub)
		}
	}
}

// TestScopedDriftExemptionsCiteOpenBugs holds each scoped exemption that cites
// a bug to that bug: the row must still be open in BUGS.md, and the operation
// must still be unserved. Closing the bug without implementing the operation,
// or implementing it without dropping the exemption, fails here.
func TestScopedDriftExemptionsCiteOpenBugs(t *testing.T) {
	bugs, err := os.ReadFile(filepath.Join("..", "BUGS.md"))
	if err != nil {
		t.Fatal(err)
	}
	source := readAllHandwrittenSource(t)
	for key, reason := range modelScopedDriftExemptions {
		id, ok := strings.CutPrefix(reason, "BUGS.md ")
		if !ok {
			continue
		}
		if !strings.Contains(string(bugs), "\n| "+id+" |") {
			t.Errorf("%s: exemption cites BUGS.md %s, which is not an open row", key, id)
		}
		operation := key[strings.LastIndex(key, ":")+1:]
		if sourceNamesOperation(source, operation) {
			t.Errorf("exemption for %q is stale: the operation now appears in the source; remove the entry", key)
		}
	}
}
