# Sim surface — aws-iam

Surface registered in `simulator-aws/iam.go` (and related files grouped under this table). Rows below are the ops the sim currently registers — extracted by `scripts/seed-surface-tables.sh` from `mux.HandleFunc(...)` calls. ✗ rows for ops not handled by the sim are added when a community-filed issue or audit surfaces them.

The extractor reads the route out of a single string literal, so a registration that composes its path from a variable (`"GET "+prefix+"/…"`) produces no row here. Absence from this table is therefore not evidence that an op is unserved — check the source before concluding a gap. The status marker comes from `scripts/classify-sim-handlers.go`, which reads what the handler behind each route actually does.

## Status legend

- ✓ — implemented: the handler reads or writes simulator state, so the operation remembers what it did. It does not follow that the answer is built from what it read: a handler that looks its parent up and then answers a fixed body reaches state and is marked ✓
- ○ — answers without reaching state. Correct for a published catalog or a computed echo, and the shape a stub has too — read the handler before trusting it
- ? — the handler is not declared in this package, so the generator cannot say
- ✗ — missing (paired with an open BUG or issue; never silent)
- 501 — NotImplemented on the wire (a declared gap)
- n/a — no meaningful client/provider surface for this op

## Implemented ops (extracted from HandleFunc registrations)

| Op (verb + path) | sim handler | sdk-test | tf-test | paged-shape verified | notes |
|---|---|---|---|---|---|
| `Action DeletePolicy` | ✓ `simulator-aws/iam.go:100::handleIAMDeletePolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListPolicies` | ✓ `simulator-aws/iam.go:101::handleIAMListPolicies` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetPolicyVersion` | ✓ `simulator-aws/iam.go:102::handleIAMGetPolicyVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action CreateInstanceProfile` | ✓ `simulator-aws/iam.go:104::handleIAMCreateInstanceProfile` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetInstanceProfile` | ✓ `simulator-aws/iam.go:105::handleIAMGetInstanceProfile` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteInstanceProfile` | ✓ `simulator-aws/iam.go:106::handleIAMDeleteInstanceProfile` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListInstanceProfiles` | ✓ `simulator-aws/iam.go:107::handleIAMListInstanceProfiles` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AddRoleToInstanceProfile` | ✓ `simulator-aws/iam.go:108::handleIAMAddRoleToInstanceProfile` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action RemoveRoleFromInstanceProfile` | ✓ `simulator-aws/iam.go:109::handleIAMRemoveRoleFromInstanceProfile` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action CreateRole` | ✓ `simulator-aws/iam.go:82::handleIAMCreateRole` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetRole` | ✓ `simulator-aws/iam.go:83::handleIAMGetRole` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteRole` | ✓ `simulator-aws/iam.go:84::handleIAMDeleteRole` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UpdateRole` | ✓ `simulator-aws/iam.go:85::handleIAMUpdateRole` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action TagRole` | ✓ `simulator-aws/iam.go:86::handleIAMTagRole` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UntagRole` | ✓ `simulator-aws/iam.go:87::handleIAMUntagRole` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UpdateAssumeRolePolicy` | ✓ `simulator-aws/iam.go:88::handleIAMUpdateAssumeRolePolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action PutRolePolicy` | ✓ `simulator-aws/iam.go:89::handleIAMPutRolePolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetRolePolicy` | ✓ `simulator-aws/iam.go:90::handleIAMGetRolePolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteRolePolicy` | ✓ `simulator-aws/iam.go:91::handleIAMDeleteRolePolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AttachRolePolicy` | ✓ `simulator-aws/iam.go:92::handleIAMAttachRolePolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DetachRolePolicy` | ✓ `simulator-aws/iam.go:93::handleIAMDetachRolePolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListAttachedRolePolicies` | ✓ `simulator-aws/iam.go:94::handleIAMListAttachedRolePolicies` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListRolePolicies` | ✓ `simulator-aws/iam.go:95::handleIAMListRolePolicies` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListInstanceProfilesForRole` | ✓ `simulator-aws/iam.go:96::handleIAMListInstanceProfilesForRole` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action CreatePolicy` | ✓ `simulator-aws/iam.go:98::handleIAMCreatePolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetPolicy` | ✓ `simulator-aws/iam.go:99::handleIAMGetPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetAccountProperties` | ✓ `simulator-aws/iam_account_properties.go:28::handleIAMGetAccountProperties` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action PutAccountProperties` | ✓ `simulator-aws/iam_account_properties.go:29::handleIAMPutAccountProperties` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetRoleTemplateVersion` | ○ `simulator-aws/iam_account_properties.go:30::handleIAMGetRoleTemplateVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AcquireRole` | ○ `simulator-aws/iam_account_properties.go:31::handleIAMAcquireRole` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetAccountSummary` | ✓ `simulator-aws/iam_account_reports.go:67::handleIAMGetAccountSummary` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetAccountAuthorizationDetails` | ✓ `simulator-aws/iam_account_reports.go:68::handleIAMGetAccountAuthorizationDetails` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GenerateCredentialReport` | ✓ `simulator-aws/iam_account_reports.go:69::handleIAMGenerateCredentialReport` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetCredentialReport` | ✓ `simulator-aws/iam_account_reports.go:70::handleIAMGetCredentialReport` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GenerateServiceLastAccessedDetails` | ✓ `simulator-aws/iam_account_reports.go:71::handleIAMGenerateServiceLastAccessed` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetServiceLastAccessedDetails` | ✓ `simulator-aws/iam_account_reports.go:72::handleIAMGetServiceLastAccessed` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetServiceLastAccessedDetailsWithEntities` | ✓ `simulator-aws/iam_account_reports.go:73::handleIAMGetServiceLastAccessedWithEntities` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GenerateOrganizationsAccessReport` | ✓ `simulator-aws/iam_account_reports.go:74::handleIAMGenerateOrganizationsAccessReport` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetOrganizationsAccessReport` | ✓ `simulator-aws/iam_account_reports.go:75::handleIAMGetOrganizationsAccessReport` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action EnableOrganizationsRootCredentialsManagement` | ✓ `simulator-aws/iam_account_reports.go:76::handleIAMEnableOrgRootCredentials` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DisableOrganizationsRootCredentialsManagement` | ✓ `simulator-aws/iam_account_reports.go:77::handleIAMDisableOrgRootCredentials` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action EnableOrganizationsRootSessions` | ✓ `simulator-aws/iam_account_reports.go:78::handleIAMEnableOrgRootSessions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DisableOrganizationsRootSessions` | ✓ `simulator-aws/iam_account_reports.go:79::handleIAMDisableOrgRootSessions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListOrganizationsFeatures` | ✓ `simulator-aws/iam_account_reports.go:80::handleIAMListOrganizationsFeatures` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action CreateDelegationRequest` | ✓ `simulator-aws/iam_account_reports.go:81::handleIAMCreateDelegationRequest` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetDelegationRequest` | ✓ `simulator-aws/iam_account_reports.go:82::handleIAMGetDelegationRequest` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListDelegationRequests` | ✓ `simulator-aws/iam_account_reports.go:83::handleIAMListDelegationRequests` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AcceptDelegationRequest` | ✓ `simulator-aws/iam_account_reports.go:84::handleIAMAcceptDelegationRequest` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action RejectDelegationRequest` | ✓ `simulator-aws/iam_account_reports.go:85::handleIAMRejectDelegationRequest` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AssociateDelegationRequest` | ✓ `simulator-aws/iam_account_reports.go:86::handleIAMAssociateDelegationRequest` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UpdateDelegationRequest` | ✓ `simulator-aws/iam_account_reports.go:87::handleIAMUpdateDelegationRequest` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action SendDelegationToken` | ✓ `simulator-aws/iam_account_reports.go:88::handleIAMSendDelegationToken` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action EnableOutboundWebIdentityFederation` | ✓ `simulator-aws/iam_account_reports.go:89::handleIAMEnableOutboundWebIdentityFederation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DisableOutboundWebIdentityFederation` | ✓ `simulator-aws/iam_account_reports.go:90::handleIAMDisableOutboundWebIdentityFederation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetOutboundWebIdentityFederationInfo` | ✓ `simulator-aws/iam_account_reports.go:91::handleIAMGetOutboundWebIdentityFederationInfo` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action SetSecurityTokenServicePreferences` | ✓ `simulator-aws/iam_account_reports.go:92::handleIAMSetSecurityTokenServicePreferences` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetHumanReadableSummary` | ✓ `simulator-aws/iam_account_reports.go:93::handleIAMGetHumanReadableSummary` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action PutUserPermissionsBoundary` | ✓ `simulator-aws/iam_groups.go:60::handleIAMPutUserBoundary` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteUserPermissionsBoundary` | ✓ `simulator-aws/iam_groups.go:61::handleIAMDeleteUserBoundary` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action CreateGroup` | ✓ `simulator-aws/iam_groups.go:63::handleIAMCreateGroup` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetGroup` | ✓ `simulator-aws/iam_groups.go:64::handleIAMGetGroup` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteGroup` | ✓ `simulator-aws/iam_groups.go:65::handleIAMDeleteGroup` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListGroups` | ✓ `simulator-aws/iam_groups.go:66::handleIAMListGroups` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AddUserToGroup` | ✓ `simulator-aws/iam_groups.go:67::handleIAMAddUserToGroup` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action RemoveUserFromGroup` | ✓ `simulator-aws/iam_groups.go:68::handleIAMRemoveUserFromGroup` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListGroupsForUser` | ✓ `simulator-aws/iam_groups.go:69::handleIAMListGroupsForUser` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action PutGroupPolicy` | ✓ `simulator-aws/iam_groups.go:70::handleIAMPutGroupPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetGroupPolicy` | ✓ `simulator-aws/iam_groups.go:71::handleIAMGetGroupPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteGroupPolicy` | ✓ `simulator-aws/iam_groups.go:72::handleIAMDeleteGroupPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListGroupPolicies` | ✓ `simulator-aws/iam_groups.go:73::handleIAMListGroupPolicies` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AttachGroupPolicy` | ✓ `simulator-aws/iam_groups.go:74::handleIAMAttachGroupPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DetachGroupPolicy` | ✓ `simulator-aws/iam_groups.go:75::handleIAMDetachGroupPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListAttachedGroupPolicies` | ✓ `simulator-aws/iam_groups.go:76::handleIAMListAttachedGroupPolicies` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListUsers` | ✓ `simulator-aws/iam_groups.go:77::handleIAMListUsers` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListPolicyVersions` | ✓ `simulator-aws/iam_lists.go:21::handleIAMListPolicyVersions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListRoles` | ✓ `simulator-aws/iam_lists.go:22::handleIAMListRoles` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListRoleTags` | ✓ `simulator-aws/iam_lists.go:23::handleIAMListRoleTags` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListPolicyTags` | ✓ `simulator-aws/iam_lists.go:24::handleIAMListPolicyTags` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action CreateVirtualMFADevice` | ✓ `simulator-aws/iam_mfa_keys.go:248::handleIAMCreateVirtualMFADevice` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action EnableMFADevice` | ✓ `simulator-aws/iam_mfa_keys.go:249::handleIAMEnableMFADevice` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeactivateMFADevice` | ✓ `simulator-aws/iam_mfa_keys.go:250::handleIAMDeactivateMFADevice` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ResyncMFADevice` | ✓ `simulator-aws/iam_mfa_keys.go:251::handleIAMResyncMFADevice` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteVirtualMFADevice` | ✓ `simulator-aws/iam_mfa_keys.go:252::handleIAMDeleteVirtualMFADevice` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetMFADevice` | ✓ `simulator-aws/iam_mfa_keys.go:253::handleIAMGetMFADevice` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListMFADevices` | ✓ `simulator-aws/iam_mfa_keys.go:254::handleIAMListMFADevices` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListVirtualMFADevices` | ✓ `simulator-aws/iam_mfa_keys.go:255::handleIAMListVirtualMFADevices` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListMFADeviceTags` | ✓ `simulator-aws/iam_mfa_keys.go:256::handleIAMListMFADeviceTags` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action TagMFADevice` | ✓ `simulator-aws/iam_mfa_keys.go:257::handleIAMTagMFADevice` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UntagMFADevice` | ✓ `simulator-aws/iam_mfa_keys.go:258::handleIAMUntagMFADevice` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UploadSSHPublicKey` | ✓ `simulator-aws/iam_mfa_keys.go:260::handleIAMUploadSSHPublicKey` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetSSHPublicKey` | ✓ `simulator-aws/iam_mfa_keys.go:261::handleIAMGetSSHPublicKey` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListSSHPublicKeys` | ✓ `simulator-aws/iam_mfa_keys.go:262::handleIAMListSSHPublicKeys` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UpdateSSHPublicKey` | ✓ `simulator-aws/iam_mfa_keys.go:263::handleIAMUpdateSSHPublicKey` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteSSHPublicKey` | ✓ `simulator-aws/iam_mfa_keys.go:264::handleIAMDeleteSSHPublicKey` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UploadSigningCertificate` | ✓ `simulator-aws/iam_mfa_keys.go:266::handleIAMUploadSigningCertificate` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListSigningCertificates` | ✓ `simulator-aws/iam_mfa_keys.go:267::handleIAMListSigningCertificates` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UpdateSigningCertificate` | ✓ `simulator-aws/iam_mfa_keys.go:268::handleIAMUpdateSigningCertificate` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteSigningCertificate` | ✓ `simulator-aws/iam_mfa_keys.go:269::handleIAMDeleteSigningCertificate` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action CreateServiceSpecificCredential` | ✓ `simulator-aws/iam_mfa_keys.go:271::handleIAMCreateServiceSpecificCredential` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListServiceSpecificCredentials` | ✓ `simulator-aws/iam_mfa_keys.go:272::handleIAMListServiceSpecificCredentials` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UpdateServiceSpecificCredential` | ✓ `simulator-aws/iam_mfa_keys.go:273::handleIAMUpdateServiceSpecificCredential` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ResetServiceSpecificCredential` | ✓ `simulator-aws/iam_mfa_keys.go:274::handleIAMResetServiceSpecificCredential` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteServiceSpecificCredential` | ✓ `simulator-aws/iam_mfa_keys.go:275::handleIAMDeleteServiceSpecificCredential` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action SimulateCustomPolicy` | ○ `simulator-aws/iam_policy_sim.go:762::handleIAMSimulateCustomPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action SimulatePrincipalPolicy` | ✓ `simulator-aws/iam_policy_sim.go:763::handleIAMSimulatePrincipalPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action CreateSAMLProvider` | ✓ `simulator-aws/iam_providers_certs.go:50::handleIAMCreateSAMLProvider` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetSAMLProvider` | ✓ `simulator-aws/iam_providers_certs.go:51::handleIAMGetSAMLProvider` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UpdateSAMLProvider` | ✓ `simulator-aws/iam_providers_certs.go:52::handleIAMUpdateSAMLProvider` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteSAMLProvider` | ✓ `simulator-aws/iam_providers_certs.go:53::handleIAMDeleteSAMLProvider` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListSAMLProviders` | ✓ `simulator-aws/iam_providers_certs.go:54::handleIAMListSAMLProviders` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListSAMLProviderTags` | ✓ `simulator-aws/iam_providers_certs.go:55::handleIAMListSAMLProviderTags` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action TagSAMLProvider` | ✓ `simulator-aws/iam_providers_certs.go:56::handleIAMTagSAMLProvider` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UntagSAMLProvider` | ✓ `simulator-aws/iam_providers_certs.go:57::handleIAMUntagSAMLProvider` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListOpenIDConnectProviderTags` | ✓ `simulator-aws/iam_providers_certs.go:58::handleIAMListOIDCProviderTags` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UploadServerCertificate` | ✓ `simulator-aws/iam_providers_certs.go:59::handleIAMUploadServerCertificate` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetServerCertificate` | ✓ `simulator-aws/iam_providers_certs.go:60::handleIAMGetServerCertificate` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UpdateServerCertificate` | ✓ `simulator-aws/iam_providers_certs.go:61::handleIAMUpdateServerCertificate` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteServerCertificate` | ✓ `simulator-aws/iam_providers_certs.go:62::handleIAMDeleteServerCertificate` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListServerCertificates` | ✓ `simulator-aws/iam_providers_certs.go:63::handleIAMListServerCertificates` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListServerCertificateTags` | ✓ `simulator-aws/iam_providers_certs.go:64::handleIAMListServerCertificateTags` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action TagServerCertificate` | ✓ `simulator-aws/iam_providers_certs.go:65::handleIAMTagServerCertificate` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UntagServerCertificate` | ✓ `simulator-aws/iam_providers_certs.go:66::handleIAMUntagServerCertificate` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action CreateAccountAlias` | ✓ `simulator-aws/iam_providers_certs.go:67::handleIAMCreateAccountAlias` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteAccountAlias` | ✓ `simulator-aws/iam_providers_certs.go:68::handleIAMDeleteAccountAlias` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListAccountAliases` | ✓ `simulator-aws/iam_providers_certs.go:69::handleIAMListAccountAliases` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action PutRolePermissionsBoundary` | ✓ `simulator-aws/iam_roles_policies.go:41::handleIAMPutRolePermissionsBoundary` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteRolePermissionsBoundary` | ✓ `simulator-aws/iam_roles_policies.go:42::handleIAMDeleteRolePermissionsBoundary` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UpdateRoleDescription` | ✓ `simulator-aws/iam_roles_policies.go:43::handleIAMUpdateRoleDescription` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action TagInstanceProfile` | ✓ `simulator-aws/iam_roles_policies.go:44::handleIAMTagInstanceProfile` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UntagInstanceProfile` | ✓ `simulator-aws/iam_roles_policies.go:45::handleIAMUntagInstanceProfile` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListInstanceProfileTags` | ✓ `simulator-aws/iam_roles_policies.go:46::handleIAMListInstanceProfileTags` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action CreatePolicyVersion` | ✓ `simulator-aws/iam_roles_policies.go:51::handleIAMCreatePolicyVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeletePolicyVersion` | ✓ `simulator-aws/iam_roles_policies.go:52::handleIAMDeletePolicyVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action SetDefaultPolicyVersion` | ✓ `simulator-aws/iam_roles_policies.go:53::handleIAMSetDefaultPolicyVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListEntitiesForPolicy` | ✓ `simulator-aws/iam_roles_policies.go:54::handleIAMListEntitiesForPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListPoliciesGrantingServiceAccess` | ✓ `simulator-aws/iam_roles_policies.go:55::handleIAMListPoliciesGrantingServiceAccess` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action TagPolicy` | ✓ `simulator-aws/iam_roles_policies.go:56::handleIAMTagPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UntagPolicy` | ✓ `simulator-aws/iam_roles_policies.go:57::handleIAMUntagPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetContextKeysForCustomPolicy` | ○ `simulator-aws/iam_roles_policies.go:58::handleIAMGetContextKeysForCustomPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetContextKeysForPrincipalPolicy` | ✓ `simulator-aws/iam_roles_policies.go:59::handleIAMGetContextKeysForPrincipalPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action CreateServiceLinkedRole` | ✓ `simulator-aws/iam_slr_oidc.go:67::handleIAMCreateServiceLinkedRole` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteServiceLinkedRole` | ✓ `simulator-aws/iam_slr_oidc.go:68::handleIAMDeleteServiceLinkedRole` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetServiceLinkedRoleDeletionStatus` | ✓ `simulator-aws/iam_slr_oidc.go:69::handleIAMGetSLRDeletionStatus` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action CreateOpenIDConnectProvider` | ✓ `simulator-aws/iam_slr_oidc.go:70::handleIAMCreateOIDCProvider` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetOpenIDConnectProvider` | ✓ `simulator-aws/iam_slr_oidc.go:71::handleIAMGetOIDCProvider` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action TagOpenIDConnectProvider` | ✓ `simulator-aws/iam_slr_oidc.go:72::handleIAMTagOIDCProvider` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UntagOpenIDConnectProvider` | ✓ `simulator-aws/iam_slr_oidc.go:73::handleIAMUntagOIDCProvider` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UpdateOpenIDConnectProviderThumbprint` | ✓ `simulator-aws/iam_slr_oidc.go:74::handleIAMUpdateOIDCThumbprint` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AddClientIDToOpenIDConnectProvider` | ✓ `simulator-aws/iam_slr_oidc.go:75::handleIAMAddOIDCClientID` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action RemoveClientIDFromOpenIDConnectProvider` | ✓ `simulator-aws/iam_slr_oidc.go:76::handleIAMRemoveOIDCClientID` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteOpenIDConnectProvider` | ✓ `simulator-aws/iam_slr_oidc.go:77::handleIAMDeleteOIDCProvider` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListOpenIDConnectProviders` | ✓ `simulator-aws/iam_slr_oidc.go:78::handleIAMListOIDCProviders` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action CreateUser` | ✓ `simulator-aws/iam_users.go:72::handleIAMCreateUser` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetUser` | ✓ `simulator-aws/iam_users.go:73::handleIAMGetUser` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteUser` | ✓ `simulator-aws/iam_users.go:74::handleIAMDeleteUser` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action CreateAccessKey` | ✓ `simulator-aws/iam_users.go:75::handleIAMCreateAccessKey` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteAccessKey` | ✓ `simulator-aws/iam_users.go:76::handleIAMDeleteAccessKey` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListAccessKeys` | ✓ `simulator-aws/iam_users.go:77::handleIAMListAccessKeys` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action PutUserPolicy` | ✓ `simulator-aws/iam_users.go:78::handleIAMPutUserPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetUserPolicy` | ✓ `simulator-aws/iam_users.go:79::handleIAMGetUserPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteUserPolicy` | ✓ `simulator-aws/iam_users.go:80::handleIAMDeleteUserPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListUserPolicies` | ✓ `simulator-aws/iam_users.go:81::handleIAMListUserPolicies` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AttachUserPolicy` | ✓ `simulator-aws/iam_users.go:82::handleIAMAttachUserPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DetachUserPolicy` | ✓ `simulator-aws/iam_users.go:83::handleIAMDetachUserPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListAttachedUserPolicies` | ✓ `simulator-aws/iam_users.go:84::handleIAMListAttachedUserPolicies` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UpdateUser` | ✓ `simulator-aws/iam_users_creds.go:47::handleIAMUpdateUser` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UpdateGroup` | ✓ `simulator-aws/iam_users_creds.go:48::handleIAMUpdateGroup` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action CreateLoginProfile` | ✓ `simulator-aws/iam_users_creds.go:49::handleIAMCreateLoginProfile` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetLoginProfile` | ✓ `simulator-aws/iam_users_creds.go:50::handleIAMGetLoginProfile` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UpdateLoginProfile` | ✓ `simulator-aws/iam_users_creds.go:51::handleIAMUpdateLoginProfile` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteLoginProfile` | ✓ `simulator-aws/iam_users_creds.go:52::handleIAMDeleteLoginProfile` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ChangePassword` | ✓ `simulator-aws/iam_users_creds.go:53::handleIAMChangePassword` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UpdateAccessKey` | ✓ `simulator-aws/iam_users_creds.go:54::handleIAMUpdateAccessKey` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetAccessKeyLastUsed` | ✓ `simulator-aws/iam_users_creds.go:55::handleIAMGetAccessKeyLastUsed` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action TagUser` | ✓ `simulator-aws/iam_users_creds.go:56::handleIAMTagUser` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UntagUser` | ✓ `simulator-aws/iam_users_creds.go:57::handleIAMUntagUser` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action ListUserTags` | ✓ `simulator-aws/iam_users_creds.go:58::handleIAMListUserTags` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action GetAccountPasswordPolicy` | ✓ `simulator-aws/iam_users_creds.go:59::handleIAMGetAccountPasswordPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action UpdateAccountPasswordPolicy` | ✓ `simulator-aws/iam_users_creds.go:60::handleIAMUpdateAccountPasswordPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action DeleteAccountPasswordPolicy` | ✓ `simulator-aws/iam_users_creds.go:61::handleIAMDeleteAccountPasswordPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |

## Coverage status

- Row-level SDK/Terraform cells summarize the maintained coverage matrix in `specs/SIM_TEST_COVERAGE_MATRIX.md`; detailed client files and client-family `n/a` decisions live there.
- Missing public-cloud operations that are not registered by the simulator still require a concrete BUG and a row here when discovered by a community issue or periodic audit.

<!-- HAND-WRITTEN BEGIN -->
<!-- HAND-WRITTEN END -->
