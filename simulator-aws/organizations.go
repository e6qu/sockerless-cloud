package main

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
)

// The organization id is stable per process (SOCKERLESS_AWS_ORG_ID overrides
// it), and the simulator's account is the management account. Materialize a
// default organization with a Root and the management account at startup, so
// aws:PrincipalOrgID resolves for the principals of its accounts.

func awsOrgID() string {
	if id := os.Getenv("SOCKERLESS_AWS_ORG_ID"); id != "" {
		return id
	}
	// The model's OrganizationId pattern requires at least ten characters after
	// "o-", and the id appears in every Organizations ARN.
	return "o-sim0000000"
}

func awsOrgArn() string {
	return awsGlobalARN("organizations", "organization/"+awsOrgID())
}

// The AWS managed FullAWSAccess SCP exists in every organization, attached to the root by default.
const orgFullAWSAccessPolicyID = "p-FullAWSAccess"

// One organization per simulator process.
type OrgOrganization struct {
	Id                 string `json:"Id"`
	Arn                string `json:"Arn"`
	FeatureSet         string `json:"FeatureSet"`
	MasterAccountId    string `json:"MasterAccountId"`
	MasterAccountArn   string `json:"MasterAccountArn"`
	MasterAccountEmail string `json:"MasterAccountEmail"`
}

type OrgAccount struct {
	Id              string `json:"Id"`
	Arn             string `json:"Arn"`
	Email           string `json:"Email"`
	Name            string `json:"Name"`
	Status          string `json:"Status"`
	JoinedMethod    string `json:"JoinedMethod"`
	JoinedTimestamp int64  `json:"JoinedTimestamp"`
	ParentId        string `json:"-"`
	// CloseRequestedTimestamp is when CloseAccount asked for the closure a
	// PENDING_CLOSURE account is going through.
	CloseRequestedTimestamp int64 `json:"CloseRequestedTimestamp,omitempty"`
}

type OrgRoot struct {
	Id   string `json:"Id"`
	Arn  string `json:"Arn"`
	Name string `json:"Name"`
	// EnabledPolicyTypes are the policy types other than service control
	// policies the root enables.
	EnabledPolicyTypes []string `json:"EnabledPolicyTypes"`
	// ServiceControlPoliciesDisabled is set once DisablePolicyType disables
	// service control policies, which the organization's root enables from
	// the start.
	ServiceControlPoliciesDisabled bool `json:",omitempty"`
	// AvailablePolicyTypes are the policy types other than service control
	// policies the organization has enabled. DisablePolicyType disables a
	// type in the root only: in an organization with all features it still
	// appears enabled for the organization.
	AvailablePolicyTypes []string `json:",omitempty"`
}

type OrgOU struct {
	Id       string `json:"Id"`
	Arn      string `json:"Arn"`
	Name     string `json:"Name"`
	ParentId string `json:"ParentId"`
}

type OrgPolicy struct {
	Id          string `json:"Id"`
	Arn         string `json:"Arn"`
	Name        string `json:"Name"`
	Description string `json:"Description"`
	Type        string `json:"Type"`
	AwsManaged  bool   `json:"AwsManaged"`
	Content     string `json:"Content"`
}

type OrgCreateAccountStatus struct {
	Id                 string `json:"Id"`
	AccountName        string `json:"AccountName"`
	State              string `json:"State"`
	RequestedTimestamp int64  `json:"RequestedTimestamp"`
	CompletedTimestamp int64  `json:"CompletedTimestamp"`
	AccountId          string `json:"AccountId"`
}

type OrgDelegatedAdmin struct {
	AccountId             string `json:"AccountId"`
	ServicePrincipal      string `json:"ServicePrincipal"`
	DelegationEnabledDate int64  `json:"DelegationEnabledDate"`
}

type OrgServiceAccess struct {
	ServicePrincipal string `json:"ServicePrincipal"`
	DateEnabled      int64  `json:"DateEnabled"`
}

type OrgPolicyAttachment struct {
	PolicyId string `json:"PolicyId"`
	TargetId string `json:"TargetId"`
}

type OrgResourcePolicy struct {
	Id      string `json:"Id"`
	Arn     string `json:"Arn"`
	Content string `json:"Content"`
}

type OrgTags struct {
	ResourceId string            `json:"ResourceId"`
	Tags       map[string]string `json:"Tags"`
}

var (
	orgOrg      sim.Store[OrgOrganization]
	orgAccounts sim.Store[OrgAccount]
	// orgStandaloneAccounts are the accounts that left the organization. AWS
	// keeps each running as a standalone account, so the simulator keeps
	// hosting its identities.
	orgStandaloneAccounts sim.Store[OrgAccount]
	orgRoots              sim.Store[OrgRoot]
	orgOUs                sim.Store[OrgOU]
	orgPolicies           sim.Store[OrgPolicy]
	orgPolicyAttachments  sim.Store[OrgPolicyAttachment]
	orgHandshakes         sim.Store[OrgHandshake]
	orgCreateStatuses     sim.Store[OrgCreateAccountStatus]
	orgDelegatedAdmins    sim.Store[OrgDelegatedAdmin]
	orgServiceAccess      sim.Store[OrgServiceAccess]
	orgResourcePolicies   sim.Store[OrgResourcePolicy]
	orgTags               sim.Store[OrgTags]
)

const orgSingletonKey = "default"

func registerOrganizations(r *AWSRouter, srv *sim.Server) {
	orgOrg = sim.MakeStore[OrgOrganization](srv.DB(), "org_organization")
	orgAccounts = sim.MakeStore[OrgAccount](srv.DB(), "org_accounts")
	orgStandaloneAccounts = sim.MakeStore[OrgAccount](srv.DB(), "org_standalone_accounts")
	orgRoots = sim.MakeStore[OrgRoot](srv.DB(), "org_roots")
	orgOUs = sim.MakeStore[OrgOU](srv.DB(), "org_ous")
	orgPolicies = sim.MakeStore[OrgPolicy](srv.DB(), "org_policies")
	orgPolicyAttachments = sim.MakeStore[OrgPolicyAttachment](srv.DB(), "org_policy_attachments")
	orgHandshakes = sim.MakeStore[OrgHandshake](srv.DB(), "org_handshakes")
	orgCreateStatuses = sim.MakeStore[OrgCreateAccountStatus](srv.DB(), "org_create_statuses")
	orgDelegatedAdmins = sim.MakeStore[OrgDelegatedAdmin](srv.DB(), "org_delegated_admins")
	orgServiceAccess = sim.MakeStore[OrgServiceAccess](srv.DB(), "org_service_access")
	orgResourcePolicies = sim.MakeStore[OrgResourcePolicy](srv.DB(), "org_resource_policies")
	orgTags = sim.MakeStore[OrgTags](srv.DB(), "org_tags")
	iamSLRUsage["organizations.amazonaws.com"] = orgServiceLinkedRoleUsage

	orgEnsureDefault()
	orgAttachFullAWSAccessToUncovered()
	for _, a := range orgAccounts.List() {
		if a.Status == "PENDING_CLOSURE" {
			id := a.Id
			bg.Go(func() { orgCompleteClosure(id) })
		}
	}

	r.Register("AWSOrganizationsV20161128.CreateOrganization", handleOrgCreateOrganization)
	r.Register("AWSOrganizationsV20161128.DeleteOrganization", handleOrgDeleteOrganization)
	r.Register("AWSOrganizationsV20161128.DescribeOrganization", handleOrgDescribeOrganization)
	r.Register("AWSOrganizationsV20161128.EnableAllFeatures", handleOrgEnableAllFeatures)

	r.Register("AWSOrganizationsV20161128.CreateAccount", handleOrgCreateAccount)
	r.Register("AWSOrganizationsV20161128.DescribeAccount", handleOrgDescribeAccount)
	r.Register("AWSOrganizationsV20161128.DescribeCreateAccountStatus", handleOrgDescribeCreateAccountStatus)
	r.Register("AWSOrganizationsV20161128.ListCreateAccountStatus", handleOrgListCreateAccountStatus)
	r.Register("AWSOrganizationsV20161128.ListAccounts", handleOrgListAccounts)
	r.Register("AWSOrganizationsV20161128.ListAccountsForParent", handleOrgListAccountsForParent)
	r.Register("AWSOrganizationsV20161128.MoveAccount", handleOrgMoveAccount)
	r.Register("AWSOrganizationsV20161128.RemoveAccountFromOrganization", handleOrgRemoveAccountFromOrganization)
	r.Register("AWSOrganizationsV20161128.CloseAccount", handleOrgCloseAccount)

	r.Register("AWSOrganizationsV20161128.CreateOrganizationalUnit", handleOrgCreateOU)
	r.Register("AWSOrganizationsV20161128.DeleteOrganizationalUnit", handleOrgDeleteOU)
	r.Register("AWSOrganizationsV20161128.DescribeOrganizationalUnit", handleOrgDescribeOU)
	r.Register("AWSOrganizationsV20161128.UpdateOrganizationalUnit", handleOrgUpdateOU)
	r.Register("AWSOrganizationsV20161128.ListOrganizationalUnitsForParent", handleOrgListOUsForParent)

	r.Register("AWSOrganizationsV20161128.ListRoots", handleOrgListRoots)
	r.Register("AWSOrganizationsV20161128.ListChildren", handleOrgListChildren)
	r.Register("AWSOrganizationsV20161128.ListParents", handleOrgListParents)

	r.Register("AWSOrganizationsV20161128.CreatePolicy", handleOrgCreatePolicy)
	r.Register("AWSOrganizationsV20161128.DeletePolicy", handleOrgDeletePolicy)
	r.Register("AWSOrganizationsV20161128.DescribePolicy", handleOrgDescribePolicy)
	r.Register("AWSOrganizationsV20161128.UpdatePolicy", handleOrgUpdatePolicy)
	r.Register("AWSOrganizationsV20161128.AttachPolicy", handleOrgAttachPolicy)
	r.Register("AWSOrganizationsV20161128.DetachPolicy", handleOrgDetachPolicy)
	r.Register("AWSOrganizationsV20161128.ListPolicies", handleOrgListPolicies)
	r.Register("AWSOrganizationsV20161128.ListPoliciesForTarget", handleOrgListPoliciesForTarget)
	r.Register("AWSOrganizationsV20161128.ListTargetsForPolicy", handleOrgListTargetsForPolicy)
	r.Register("AWSOrganizationsV20161128.EnablePolicyType", handleOrgEnablePolicyType)
	r.Register("AWSOrganizationsV20161128.DisablePolicyType", handleOrgDisablePolicyType)
	r.Register("AWSOrganizationsV20161128.DescribeEffectivePolicy", handleOrgDescribeEffectivePolicy)

	r.Register("AWSOrganizationsV20161128.InviteAccountToOrganization", handleOrgInviteAccount)
	r.Register("AWSOrganizationsV20161128.AcceptHandshake", handleOrgAcceptHandshake)
	r.Register("AWSOrganizationsV20161128.DeclineHandshake", handleOrgDeclineHandshake)
	r.Register("AWSOrganizationsV20161128.CancelHandshake", handleOrgCancelHandshake)
	r.Register("AWSOrganizationsV20161128.DescribeHandshake", handleOrgDescribeHandshake)
	r.Register("AWSOrganizationsV20161128.ListHandshakesForAccount", handleOrgListHandshakesForAccount)
	r.Register("AWSOrganizationsV20161128.ListHandshakesForOrganization", handleOrgListHandshakesForOrganization)

	r.Register("AWSOrganizationsV20161128.RegisterDelegatedAdministrator", handleOrgRegisterDelegatedAdmin)
	r.Register("AWSOrganizationsV20161128.DeregisterDelegatedAdministrator", handleOrgDeregisterDelegatedAdmin)
	r.Register("AWSOrganizationsV20161128.ListDelegatedAdministrators", handleOrgListDelegatedAdmins)
	r.Register("AWSOrganizationsV20161128.ListDelegatedServicesForAccount", handleOrgListDelegatedServices)
	r.Register("AWSOrganizationsV20161128.EnableAWSServiceAccess", handleOrgEnableServiceAccess)
	r.Register("AWSOrganizationsV20161128.DisableAWSServiceAccess", handleOrgDisableServiceAccess)
	r.Register("AWSOrganizationsV20161128.ListAWSServiceAccessForOrganization", handleOrgListServiceAccess)

	r.Register("AWSOrganizationsV20161128.PutResourcePolicy", handleOrgPutResourcePolicy)
	r.Register("AWSOrganizationsV20161128.DeleteResourcePolicy", handleOrgDeleteResourcePolicy)
	r.Register("AWSOrganizationsV20161128.DescribeResourcePolicy", handleOrgDescribeResourcePolicy)

	r.Register("AWSOrganizationsV20161128.TagResource", handleOrgTagResource)
	r.Register("AWSOrganizationsV20161128.UntagResource", handleOrgUntagResource)
	r.Register("AWSOrganizationsV20161128.ListTagsForResource", handleOrgListTagsForResource)
}

func orgRootID() string { return "r-sim0" }
func orgEpoch() int64   { return time.Now().Unix() }
func orgAccountArn(id string) string {
	return awsGlobalARN("organizations", "account/"+awsOrgID()+"/"+id)
}
func orgOUArn(id string) string {
	return awsGlobalARN("organizations", "ou/"+awsOrgID()+"/"+id)
}
func orgRootArn(id string) string {
	return awsGlobalARN("organizations", "root/"+awsOrgID()+"/"+id)
}

// orgPolicyArn builds a policy's ARN. The model's PolicyArn pattern is an
// alternation of two shapes, and which one applies is whether AWS manages the
// policy: a customer policy is scoped to the account and the organization,
// while an AWS-managed policy belongs to no organization and carries the
// literal "aws" where an account would be. Only the AWS-managed arm admits an
// uppercase letter in the identifier, which is what "p-FullAWSAccess" needs.
func orgPolicyArn(id, typ string, awsManaged bool) string {
	if awsManaged {
		return awsARNOf("organizations", "", "aws", "policy/"+orgPolicyTypeSlug(typ)+"/"+id)
	}
	return awsGlobalARN("organizations", "policy/"+awsOrgID()+"/"+orgPolicyTypeSlug(typ)+"/"+id)
}
func orgPolicyTypeSlug(typ string) string {
	return strings.ToLower(typ)
}

// orgHandshakeArn builds a handshake's ARN. The segment before the identifier
// names what the handshake is for, which the model spells as a variable
// ([a-z_]{1,32}) and never as a constant: an invitation and an
// enable-all-features handshake are the same resource type reached by
// different actions, and the ARN is where they differ. An action longer than
// the model's 32 characters, ADD_ORGANIZATIONS_SERVICE_LINKED_ROLE, keeps its
// first 32.
func orgHandshakeArn(id, action string) string {
	segment := strings.ToLower(action)
	if len(segment) > 32 {
		segment = segment[:32]
	}
	return awsGlobalARN("organizations", "handshake/"+awsOrgID()+"/"+segment+"/"+id)
}
func orgResourcePolicyArn(id string) string {
	return awsGlobalARN("organizations", "resourcepolicy/"+awsOrgID()+"/"+id)
}

func orgRandHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func orgNewAccountID() string {
	digits := make([]byte, 0, 12)
	b := make([]byte, 1)
	for len(digits) < 12 {
		_, _ = rand.Read(b)
		// Reject 250–255 so each digit is uniform; never lead with zero.
		if b[0] >= 250 || (len(digits) == 0 && b[0]%10 == 0) {
			continue
		}
		digits = append(digits, '0'+b[0]%10)
	}
	return string(digits)
}

func orgParentTypeFor(id string) string {
	if strings.HasPrefix(id, "r-") {
		return "ROOT"
	}
	return "ORGANIZATIONAL_UNIT"
}

// orgEnsureDefault materializes the default organization, its root, the
// AWS-managed FullAWSAccess SCP attached to the root, and the management
// account if none yet exists.
func orgEnsureDefault() {
	if _, ok := orgOrg.Get(orgSingletonKey); ok {
		return
	}
	acct := awsAccountID()
	orgOrg.Put(orgSingletonKey, OrgOrganization{
		Id:                 awsOrgID(),
		Arn:                awsOrgArn(),
		FeatureSet:         "ALL",
		MasterAccountId:    acct,
		MasterAccountArn:   orgAccountArn(acct),
		MasterAccountEmail: "management@sim.invalid",
	})
	orgRoots.Put(orgRootID(), OrgRoot{
		Id:                 orgRootID(),
		Arn:                orgRootArn(orgRootID()),
		Name:               "Root",
		EnabledPolicyTypes: nil,
	})
	orgAccounts.Put(acct, OrgAccount{
		Id:              acct,
		Arn:             orgAccountArn(acct),
		Email:           "management@sim.invalid",
		Name:            "Management",
		Status:          "ACTIVE",
		JoinedMethod:    "INVITED",
		JoinedTimestamp: 0,
		ParentId:        orgRootID(),
	})
	orgPolicies.Put(orgFullAWSAccessPolicyID, OrgPolicy{
		Id:          orgFullAWSAccessPolicyID,
		Arn:         orgPolicyArn(orgFullAWSAccessPolicyID, "SERVICE_CONTROL_POLICY", true),
		Name:        "FullAWSAccess",
		Description: "Allows access to every operation",
		Type:        "SERVICE_CONTROL_POLICY",
		AwsManaged:  true,
		Content:     `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"*","Resource":"*"}]}`,
	})
	orgAttachFullAWSAccess(orgRootID())
	orgAttachFullAWSAccess(acct)
	// cloudtrail-organization-trail-prepare: Organizations creates the
	// management account's AWSServiceRoleForOrganizations with the
	// organization.
	orgEnsureServiceLinkedRole(acct)
}

// orgPolicyContentValid reports whether content is a document of the policy
// type: a service or resource control policy is an IAM policy document.
func orgPolicyContentValid(policyType, content string) bool {
	switch policyType {
	case orgSCPType, "RESOURCE_CONTROL_POLICY":
		_, err := parseIAMPolicy(content)
		return err == nil
	}
	return true
}

func orgOrgToMap(o OrgOrganization) map[string]any {
	return map[string]any{
		"Id":                   o.Id,
		"Arn":                  o.Arn,
		"FeatureSet":           o.FeatureSet,
		"MasterAccountId":      o.MasterAccountId,
		"MasterAccountArn":     o.MasterAccountArn,
		"MasterAccountEmail":   o.MasterAccountEmail,
		"AvailablePolicyTypes": orgAvailablePolicyTypes(o),
	}
}

// orgAvailablePolicyTypes is the organization's AvailablePolicyTypes, which
// DisablePolicyType leaves enabled when the organization has all features.
func orgAvailablePolicyTypes(o OrgOrganization) []map[string]any {
	root, _ := orgRoots.Get(orgRootID())
	if o.FeatureSet != "ALL" {
		return orgPolicyTypeSummaries(root)
	}
	available := []map[string]any{{"Type": orgSCPType, "Status": "ENABLED"}}
	for _, t := range root.AvailablePolicyTypes {
		available = append(available, map[string]any{"Type": t, "Status": "ENABLED"})
	}
	return available
}

func orgAccountToMap(a OrgAccount) map[string]any {
	return map[string]any{
		"Id":              a.Id,
		"Arn":             a.Arn,
		"Email":           a.Email,
		"Name":            a.Name,
		"Status":          a.Status,
		"JoinedMethod":    a.JoinedMethod,
		"JoinedTimestamp": a.JoinedTimestamp,
		"State":           a.Status,
	}
}

func orgRootToMap(r OrgRoot) map[string]any {
	return map[string]any{
		"Id":          r.Id,
		"Arn":         r.Arn,
		"Name":        r.Name,
		"PolicyTypes": orgPolicyTypeSummaries(r),
	}
}

func orgPolicyTypeSummaries(r OrgRoot) []map[string]any {
	policyTypes := []map[string]any{}
	if !r.ServiceControlPoliciesDisabled {
		policyTypes = append(policyTypes, map[string]any{"Type": orgSCPType, "Status": "ENABLED"})
	}
	for _, t := range r.EnabledPolicyTypes {
		policyTypes = append(policyTypes, map[string]any{"Type": t, "Status": "ENABLED"})
	}
	return policyTypes
}

func orgOUToMap(o OrgOU) map[string]any {
	return map[string]any{
		"Id":   o.Id,
		"Arn":  o.Arn,
		"Name": o.Name,
	}
}

func orgPolicySummaryMap(p OrgPolicy) map[string]any {
	return map[string]any{
		"Id":          p.Id,
		"Arn":         p.Arn,
		"Name":        p.Name,
		"Description": p.Description,
		"Type":        p.Type,
		"AwsManaged":  p.AwsManaged,
	}
}

func orgPolicyToMap(p OrgPolicy) map[string]any {
	return map[string]any{
		"PolicySummary": orgPolicySummaryMap(p),
		"Content":       p.Content,
	}
}

func orgCreateStatusToMap(s OrgCreateAccountStatus) map[string]any {
	m := map[string]any{
		"Id":                 s.Id,
		"AccountName":        s.AccountName,
		"State":              s.State,
		"RequestedTimestamp": s.RequestedTimestamp,
	}
	if s.CompletedTimestamp != 0 {
		m["CompletedTimestamp"] = s.CompletedTimestamp
	}
	if s.AccountId != "" {
		m["AccountId"] = s.AccountId
	}
	return m
}

// orgRequireOrg writes AWSOrganizationsNotInUseException when no organization
// exists, which happens only after DeleteOrganization.
func orgRequireOrg(w http.ResponseWriter) (OrgOrganization, bool) {
	o, ok := orgOrg.Get(orgSingletonKey)
	if !ok {
		AWSError(w, "AWSOrganizationsNotInUseException", "Your account is not a member of an organization.", http.StatusBadRequest)
		return OrgOrganization{}, false
	}
	return o, true
}

func handleOrgCreateOrganization(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FeatureSet string `json:"FeatureSet"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "The request body is not valid JSON.", http.StatusBadRequest)
		return
	}
	if _, ok := orgOrg.Get(orgSingletonKey); ok {
		// AWS raises this when the account already runs an organization.
		AWSError(w, "AlreadyInOrganizationException", "The provided account is already a member of an organization.", http.StatusBadRequest)
		return
	}
	feature := req.FeatureSet
	switch feature {
	case "":
		feature = "ALL"
	case "ALL", "CONSOLIDATED_BILLING":
	default:
		writeOrgInvalidInput(w, "INVALID_ENUM", "You specified an invalid value.")
		return
	}
	orgEnsureDefault()
	o, _ := orgOrg.Get(orgSingletonKey)
	o.FeatureSet = feature
	orgOrg.Put(orgSingletonKey, o)
	// The User Guide: SCPs aren't available with consolidated billing alone.
	if root, ok := orgRoots.Get(orgRootID()); ok && feature != "ALL" {
		orgDisableSCPs(&root)
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"Organization": orgOrgToMap(o)})
}

func handleOrgDeleteOrganization(w http.ResponseWriter, _ *http.Request) {
	o, ok := orgRequireOrg(w)
	if !ok {
		return
	}
	if len(orgAccounts.Filter(func(a OrgAccount) bool { return a.Id != o.MasterAccountId })) > 0 {
		AWSError(w, "OrganizationNotEmptyException", "The organization isn't empty. To delete an organization, you must first remove all accounts except the management account.", http.StatusBadRequest)
		return
	}
	orgOrg.Delete(orgSingletonKey)
	iamClearOrgFeatures()
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleOrgDescribeOrganization(w http.ResponseWriter, _ *http.Request) {
	o, ok := orgRequireOrg(w)
	if !ok {
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"Organization": orgOrgToMap(o)})
}

func handleOrgCreateAccount(w http.ResponseWriter, r *http.Request) {
	status, ok := orgCreateMemberAccount(w, r)
	if !ok {
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"CreateAccountStatus": orgCreateStatusToMap(status)})
}

// orgCreateMemberAccount creates the member account a CreateAccount or
// CreateGovCloudAccount request names, with FullAWSAccess attached and its
// access role in place, and records the request SUCCEEDED.
func orgCreateMemberAccount(w http.ResponseWriter, r *http.Request) (OrgCreateAccountStatus, bool) {
	if _, ok := orgRequireOrg(w); !ok {
		return OrgCreateAccountStatus{}, false
	}
	var req struct {
		Email       string `json:"Email"`
		AccountName string `json:"AccountName"`
		RoleName    string `json:"RoleName"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return OrgCreateAccountStatus{}, false
	}
	if req.AccountName == "" || req.Email == "" {
		AWSError(w, "InvalidInputException", "AccountName and Email are required", http.StatusBadRequest)
		return OrgCreateAccountStatus{}, false
	}
	if req.RoleName == "" {
		req.RoleName = orgAccountAccessRoleName
	}
	if !orgRoleNamePattern.MatchString(req.RoleName) || len(req.RoleName) > 64 {
		AWSErrorf(w, "InvalidInputException", http.StatusBadRequest,
			"1 validation error detected: Value '%s' at 'roleName' failed to satisfy constraint: Member must satisfy regular expression pattern: [\\w+=,.@-]{1,64}", req.RoleName)
		return OrgCreateAccountStatus{}, false
	}
	now := orgEpoch()
	acctID := orgNewAccountID()
	// The account is created and the request settles SUCCEEDED at once; AWS provisions asynchronously.
	orgAccounts.Put(acctID, OrgAccount{
		Id:              acctID,
		Arn:             orgAccountArn(acctID),
		Email:           req.Email,
		Name:            req.AccountName,
		Status:          "ACTIVE",
		JoinedMethod:    "CREATED",
		JoinedTimestamp: now,
		ParentId:        orgRootID(),
	})
	orgAttachFullAWSAccess(acctID)
	orgCreateAccountAccessRole(acctID, req.RoleName)
	orgEnsureServiceLinkedRole(acctID)
	status := OrgCreateAccountStatus{
		Id:                 "car-" + orgRandHex(16),
		AccountName:        req.AccountName,
		State:              "SUCCEEDED",
		RequestedTimestamp: now,
		CompletedTimestamp: now,
		AccountId:          acctID,
	}
	orgCreateStatuses.Put(status.Id, status)
	sqApplyTemplate(acctID)
	at := orgServiceEventTime(time.Unix(now, 0))
	cloudTrailRecordServiceEvent("organizations.amazonaws.com", "CreateAccountResult", map[string]any{
		"createAccountStatus": map[string]any{
			"id": status.Id, "state": status.State, "accountName": "****", "accountId": acctID,
			"requestedTimestamp": at, "completedTimestamp": at,
		},
	})
	return status, true
}

func handleOrgDescribeAccount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountId string `json:"AccountId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	a, ok := orgAccounts.Get(req.AccountId)
	if !ok {
		AWSError(w, "AccountNotFoundException", "You specified an account that doesn't exist.", http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"Account": orgAccountToMap(a)})
}

func handleOrgDescribeCreateAccountStatus(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CreateAccountRequestId string `json:"CreateAccountRequestId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	s, ok := orgCreateStatuses.Get(req.CreateAccountRequestId)
	if !ok {
		AWSError(w, "CreateAccountStatusNotFoundException", "We can't find a create account request with the specified id.", http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"CreateAccountStatus": orgCreateStatusToMap(s)})
}

func handleOrgListCreateAccountStatus(w http.ResponseWriter, r *http.Request) {
	var req struct {
		orgPage
		States []string `json:"States"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	out := []map[string]any{}
	for _, s := range orgCreateStatuses.List() {
		if len(req.States) == 0 || slices.Contains(req.States, s.State) {
			out = append(out, orgCreateStatusToMap(s))
		}
	}
	orgWriteList(w, req.orgPage, "CreateAccountStatuses", "Id", out, nil)
}

func handleOrgListAccounts(w http.ResponseWriter, r *http.Request) {
	if _, ok := orgRequireOrg(w); !ok {
		return
	}
	var page orgPage
	if err := sim.ReadJSON(r, &page); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	out := []map[string]any{}
	for _, a := range orgAccounts.List() {
		out = append(out, orgAccountToMap(a))
	}
	orgWriteList(w, page, "Accounts", "Id", out, nil)
}

func handleOrgListAccountsForParent(w http.ResponseWriter, r *http.Request) {
	parentID, page, ok := orgReadParentID(w, r)
	if !ok {
		return
	}
	out := []map[string]any{}
	for _, child := range orgAccounts.Filter(func(it OrgAccount) bool { return it.ParentId == parentID }) {
		out = append(out, orgAccountToMap(child))
	}
	orgWriteList(w, page, "Accounts", "Id", out, nil)
}

func handleOrgMoveAccount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountId           string `json:"AccountId"`
		SourceParentId      string `json:"SourceParentId"`
		DestinationParentId string `json:"DestinationParentId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	a, ok := orgAccounts.Get(req.AccountId)
	if !ok {
		AWSError(w, "AccountNotFoundException", "You specified an account that doesn't exist.", http.StatusBadRequest)
		return
	}
	if !orgParentExists(req.DestinationParentId) {
		AWSError(w, "DestinationParentNotFoundException", "We can't find the destination container (a root or OU) with the specified parent ID.", http.StatusBadRequest)
		return
	}
	if a.ParentId != req.SourceParentId {
		AWSError(w, "SourceParentNotFoundException", "We can't find a source root or OU with the specified parent ID.", http.StatusBadRequest)
		return
	}
	a.ParentId = req.DestinationParentId
	orgAccounts.Put(a.Id, a)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleOrgRemoveAccountFromOrganization(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountId string `json:"AccountId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.AccountId == awsAccountID() {
		AWSError(w, "MasterCannotLeaveOrganizationException", "You can't remove the management account from the organization.", http.StatusBadRequest)
		return
	}
	a, ok := orgAccounts.Get(req.AccountId)
	if !ok {
		AWSError(w, "AccountNotFoundException", "You specified an account that doesn't exist.", http.StatusBadRequest)
		return
	}
	if !orgDepartAccount(w, a) {
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

// orgDepartAccount takes a member account out of the organization, which
// leaves it running as a standalone account: its identities and resources
// stay, while the organization's policies no longer govern it. A delegated
// administrator must first be deregistered.
func orgDepartAccount(w http.ResponseWriter, a OrgAccount) bool {
	if orgDelegatedAdministratorAccount(a.Id) {
		writeOrgConstraintViolation(w, "CANNOT_REMOVE_DELEGATED_ADMINISTRATOR_FROM_ORG",
			"You attempted to remove an account that is registered as a delegated administrator for a service integrated with your organization. To complete this operation, you must first deregister this account as a delegated administrator.")
		return false
	}
	orgDetachAll(a.Id)
	orgTags.Delete(a.Id)
	a.ParentId = ""
	orgStandaloneAccounts.Put(a.Id, a)
	orgAccounts.Delete(a.Id)
	return true
}

// writeOrgConstraintViolation answers ConstraintViolationException with the
// Reason member the model declares.
func writeOrgConstraintViolation(w http.ResponseWriter, reason, message string) {
	awsWriteJSONErrorBody(w, awsJSON11, http.StatusBadRequest, "ConstraintViolationException", map[string]string{
		"__type":  "ConstraintViolationException",
		"Message": message,
		"Reason":  reason,
	})
}

func writeOrgInvalidInput(w http.ResponseWriter, reason, message string) {
	awsWriteJSONErrorBody(w, awsJSON11, http.StatusBadRequest, "InvalidInputException", map[string]string{
		"__type":  "InvalidInputException",
		"Message": message,
		"Reason":  reason,
	})
}

// orgPage holds the paging members of the Organizations List requests;
// ListTagsForResource takes no MaxResults.
type orgPage struct {
	MaxResults *int   `json:"MaxResults"`
	NextToken  string `json:"NextToken"`
}

// orgMaxResults is the model's upper bound on MaxResults.
const orgMaxResults = 20

// orgWriteList answers the page of items the request asks for under member,
// ordered and keyed by each item's key field, with a NextToken while more
// remain. A request without MaxResults reads every item.
func orgWriteList(w http.ResponseWriter, page orgPage, member, key string, items []map[string]any, extra map[string]any) {
	size := 0
	if page.MaxResults != nil {
		size = *page.MaxResults
		switch {
		case size < 1:
			writeOrgInvalidInput(w, "MIN_VALUE_EXCEEDED", "You provided a numeric parameter that has a smaller value than allowed.")
			return
		case size > orgMaxResults:
			writeOrgInvalidInput(w, "MAX_VALUE_EXCEEDED", "You provided a numeric parameter that has a larger value than allowed.")
			return
		}
	}
	got, next, ok := awsKeyPage(w, writeOrgBadToken, items, awsFieldKey(key), page.NextToken, size, 0)
	if !ok {
		return
	}
	out := map[string]any{member: got}
	for k, v := range extra {
		out[k] = v
	}
	if next != "" {
		out["NextToken"] = next
	}
	sim.WriteJSON(w, http.StatusOK, out)
}

func writeOrgBadToken(w http.ResponseWriter, _ string) {
	writeOrgInvalidInput(w, "INVALID_NEXT_TOKEN", "Get the value for the NextToken parameter from the response to a previous call of the operation.")
}

func handleOrgCloseAccount(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountId string `json:"AccountId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	a, ok := orgAccounts.Get(req.AccountId)
	if !ok {
		AWSError(w, "AccountNotFoundException", "You specified an account that doesn't exist.", http.StatusBadRequest)
		return
	}
	if req.AccountId == awsAccountID() {
		writeOrgConstraintViolation(w, "CANNOT_CLOSE_MANAGEMENT_ACCOUNT", "You can't close the management account.")
		return
	}
	if a.Status != "ACTIVE" {
		AWSError(w, "AccountAlreadyClosedException", "You attempted to close an account that is already closed.", http.StatusBadRequest)
		return
	}
	a.Status = "PENDING_CLOSURE"
	a.CloseRequestedTimestamp = time.Now().Unix()
	orgAccounts.Put(a.Id, a)
	bg.Go(func() { orgCompleteClosure(a.Id) })
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

// orgCompleteClosure ends a closure CloseAccount started in the background:
// the account moves from PENDING_CLOSURE to SUSPENDED and Organizations
// publishes CloseAccountResult (organizations-cloudtrail.md.gz).
func orgCompleteClosure(id string) {
	var requested int64
	closed := false
	orgAccounts.Update(id, func(a *OrgAccount) {
		if a.Status == "PENDING_CLOSURE" {
			a.Status = "SUSPENDED"
			requested = a.CloseRequestedTimestamp
			a.CloseRequestedTimestamp = 0
			closed = true
		}
	})
	if !closed {
		return
	}
	cloudTrailRecordServiceEvent("organizations.amazonaws.com", "CloseAccountResult", map[string]any{
		"closeAccountStatus": map[string]any{
			"accountId":          id,
			"state":              "SUCCEEDED",
			"requestedTimestamp": orgServiceEventTime(time.Unix(requested, 0)),
			"completedTimestamp": orgServiceEventTime(time.Now()),
		},
	})
}

// orgServiceEventTime formats a time as Organizations' service events carry
// it: "Mar 18, 2022 6:16:58 PM".
func orgServiceEventTime(t time.Time) string {
	return t.UTC().Format("Jan 2, 2006 3:04:05 PM")
}

func orgParentExists(id string) bool {
	if id == orgRootID() {
		return true
	}
	if _, ok := orgRoots.Get(id); ok {
		return true
	}
	_, ok := orgOUs.Get(id)
	return ok
}

func handleOrgCreateOU(w http.ResponseWriter, r *http.Request) {
	if _, ok := orgRequireOrg(w); !ok {
		return
	}
	var req struct {
		ParentId string `json:"ParentId"`
		Name     string `json:"Name"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Name == "" || req.ParentId == "" {
		AWSError(w, "InvalidInputException", "Name and ParentId are required", http.StatusBadRequest)
		return
	}
	if !orgParentExists(req.ParentId) {
		AWSError(w, "ParentNotFoundException", "We can't find a root or OU with the ParentId that you specified.", http.StatusBadRequest)
		return
	}
	ou := OrgOU{
		Id:       "ou-" + strings.TrimPrefix(orgRootID(), "r-") + "-" + orgRandHex(4),
		Name:     req.Name,
		ParentId: req.ParentId,
	}
	ou.Arn = orgOUArn(ou.Id)
	orgOUs.Put(ou.Id, ou)
	orgAttachFullAWSAccess(ou.Id)
	sim.WriteJSON(w, http.StatusOK, map[string]any{"OrganizationalUnit": orgOUToMap(ou)})
}

func handleOrgDeleteOU(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OrganizationalUnitId string `json:"OrganizationalUnitId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if _, ok := orgOUs.Get(req.OrganizationalUnitId); !ok {
		AWSError(w, "OrganizationalUnitNotFoundException", "We can't find an OU with the OrganizationalUnitId that you specified.", http.StatusBadRequest)
		return
	}
	// AWS refuses to delete an OU that is not empty.
	if orgOUHasChildren(req.OrganizationalUnitId) {
		AWSError(w, "OrganizationalUnitNotEmptyException", "The specified OU is not empty.", http.StatusBadRequest)
		return
	}
	orgOUs.Delete(req.OrganizationalUnitId)
	orgDetachAll(req.OrganizationalUnitId)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func orgOUHasChildren(id string) bool {
	for _, a := range orgAccounts.List() {
		if a.ParentId == id {
			return true
		}
	}
	for _, o := range orgOUs.List() {
		if o.ParentId == id {
			return true
		}
	}
	return false
}

func handleOrgDescribeOU(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OrganizationalUnitId string `json:"OrganizationalUnitId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	ou, ok := orgOUs.Get(req.OrganizationalUnitId)
	if !ok {
		AWSError(w, "OrganizationalUnitNotFoundException", "We can't find an OU with the OrganizationalUnitId that you specified.", http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"OrganizationalUnit": orgOUToMap(ou)})
}

func handleOrgUpdateOU(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OrganizationalUnitId string `json:"OrganizationalUnitId"`
		Name                 string `json:"Name"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	orgRename(w, orgOUs, req.OrganizationalUnitId, req.Name, "OrganizationalUnitNotFoundException",
		"We can't find an OU with the OrganizationalUnitId that you specified.", func(ou *OrgOU) *string { return &ou.Name }, "OrganizationalUnit", orgOUToMap)
}

// orgRename renames the resource id names when the request gives a name, and answers it under field.
func orgRename[T any](w http.ResponseWriter, store sim.Store[T], id, name, missingCode, missingMsg string, nameOf func(*T) *string, field string, toMap func(T) map[string]any) {
	it, ok := store.Get(id)
	if !ok {
		AWSError(w, missingCode, missingMsg, http.StatusBadRequest)
		return
	}
	if name != "" {
		*nameOf(&it) = name
	}
	store.Put(id, it)
	sim.WriteJSON(w, http.StatusOK, map[string]any{field: toMap(it)})
}

func handleOrgListOUsForParent(w http.ResponseWriter, r *http.Request) {
	parentID, page, ok := orgReadParentID(w, r)
	if !ok {
		return
	}
	out := []map[string]any{}
	for _, child := range orgOUs.Filter(func(it OrgOU) bool { return it.ParentId == parentID }) {
		out = append(out, orgOUToMap(child))
	}
	orgWriteList(w, page, "OrganizationalUnits", "Id", out, nil)
}

func handleOrgListRoots(w http.ResponseWriter, r *http.Request) {
	if _, ok := orgRequireOrg(w); !ok {
		return
	}
	var page orgPage
	if err := sim.ReadJSON(r, &page); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	out := []map[string]any{}
	for _, root := range orgRoots.List() {
		out = append(out, orgRootToMap(root))
	}
	orgWriteList(w, page, "Roots", "Id", out, nil)
}

func handleOrgListChildren(w http.ResponseWriter, r *http.Request) {
	var req struct {
		orgPage
		ParentId  string `json:"ParentId"`
		ChildType string `json:"ChildType"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.ParentId == "" || req.ChildType == "" {
		AWSError(w, "InvalidInputException", "ParentId and ChildType are required", http.StatusBadRequest)
		return
	}
	out := []map[string]any{}
	switch req.ChildType {
	case "ACCOUNT":
		for _, a := range orgAccounts.Filter(func(a OrgAccount) bool { return a.ParentId == req.ParentId }) {
			out = append(out, map[string]any{"Id": a.Id, "Type": "ACCOUNT"})
		}
	case "ORGANIZATIONAL_UNIT":
		for _, o := range orgOUs.Filter(func(o OrgOU) bool { return o.ParentId == req.ParentId }) {
			out = append(out, map[string]any{"Id": o.Id, "Type": "ORGANIZATIONAL_UNIT"})
		}
	default:
		AWSError(w, "InvalidInputException", "ChildType must be ACCOUNT or ORGANIZATIONAL_UNIT", http.StatusBadRequest)
		return
	}
	orgWriteList(w, req.orgPage, "Children", "Id", out, nil)
}

func handleOrgListParents(w http.ResponseWriter, r *http.Request) {
	var req struct {
		orgPage
		ChildId string `json:"ChildId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	var parentID string
	if a, ok := orgAccounts.Get(req.ChildId); ok {
		parentID = a.ParentId
	} else if o, ok := orgOUs.Get(req.ChildId); ok {
		parentID = o.ParentId
	} else {
		AWSError(w, "ChildNotFoundException", "We can't find an organizational unit (OU) or account with the ChildId that you specified.", http.StatusBadRequest)
		return
	}
	out := []map[string]any{
		{"Id": parentID, "Type": orgParentTypeFor(parentID)},
	}
	orgWriteList(w, req.orgPage, "Parents", "Id", out, nil)
}

func handleOrgCreatePolicy(w http.ResponseWriter, r *http.Request) {
	if _, ok := orgRequireOrg(w); !ok {
		return
	}
	var req struct {
		Content     string `json:"Content"`
		Description string `json:"Description"`
		Name        string `json:"Name"`
		Type        string `json:"Type"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Name == "" || req.Type == "" || req.Content == "" {
		AWSError(w, "InvalidInputException", "Name, Type and Content are required", http.StatusBadRequest)
		return
	}
	if !orgPolicyContentValid(req.Type, req.Content) {
		AWSError(w, "MalformedPolicyDocumentException", "The provided policy document doesn't meet the requirements of the specified policy type.", http.StatusBadRequest)
		return
	}
	p := OrgPolicy{
		Id:          "p-" + orgRandHex(8),
		Name:        req.Name,
		Description: req.Description,
		Type:        req.Type,
		AwsManaged:  false,
		Content:     req.Content,
	}
	p.Arn = orgPolicyArn(p.Id, p.Type, p.AwsManaged)
	orgPolicies.Put(p.Id, p)
	sim.WriteJSON(w, http.StatusOK, map[string]any{"Policy": orgPolicyToMap(p)})
}

func handleOrgDeletePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PolicyId string `json:"PolicyId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	p, ok := orgPolicies.Get(req.PolicyId)
	if !ok {
		AWSError(w, "PolicyNotFoundException", "We can't find a policy with the PolicyId that you specified.", http.StatusBadRequest)
		return
	}
	if p.AwsManaged {
		AWSError(w, "ConstraintViolationException", "You can't delete an AWS managed policy.", http.StatusBadRequest)
		return
	}
	if orgPolicyHasTargets(req.PolicyId) {
		AWSError(w, "PolicyInUseException", "The policy is attached to one or more entities. Detach it first.", http.StatusBadRequest)
		return
	}
	orgPolicies.Delete(req.PolicyId)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func orgPolicyHasTargets(policyID string) bool {
	for _, at := range orgPolicyAttachments.List() {
		if at.PolicyId == policyID {
			return true
		}
	}
	return false
}

func handleOrgDescribePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PolicyId string `json:"PolicyId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	p, ok := orgPolicies.Get(req.PolicyId)
	if !ok {
		AWSError(w, "PolicyNotFoundException", "We can't find a policy with the PolicyId that you specified.", http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"Policy": orgPolicyToMap(p)})
}

func handleOrgUpdatePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PolicyId    string  `json:"PolicyId"`
		Name        *string `json:"Name"`
		Description *string `json:"Description"`
		Content     *string `json:"Content"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	p, ok := orgPolicies.Get(req.PolicyId)
	if !ok {
		AWSError(w, "PolicyNotFoundException", "We can't find a policy with the PolicyId that you specified.", http.StatusBadRequest)
		return
	}
	if req.Name != nil {
		p.Name = *req.Name
	}
	if req.Description != nil {
		p.Description = *req.Description
	}
	if req.Content != nil {
		if !orgPolicyContentValid(p.Type, *req.Content) {
			AWSError(w, "MalformedPolicyDocumentException", "The provided policy document doesn't meet the requirements of the specified policy type.", http.StatusBadRequest)
			return
		}
		p.Content = *req.Content
	}
	orgPolicies.Put(p.Id, p)
	sim.WriteJSON(w, http.StatusOK, map[string]any{"Policy": orgPolicyToMap(p)})
}

func orgAttachmentKey(policyID, targetID string) string { return policyID + "|" + targetID }

// orgPolicyTypeEnabled reports whether a policy of this type may govern a
// target: service control policies are enabled until DisablePolicyType
// disables them, and every other type has to be enabled with
// EnablePolicyType first.
func orgPolicyTypeEnabled(policyType string) bool {
	if policyType == "" {
		return true
	}
	if policyType == orgSCPType {
		return orgSCPEnabled()
	}
	for _, root := range orgRoots.List() {
		for _, enabled := range root.EnabledPolicyTypes {
			if enabled == policyType {
				return true
			}
		}
	}
	return false
}

func handleOrgAttachPolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PolicyId string `json:"PolicyId"`
		TargetId string `json:"TargetId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if _, ok := orgPolicies.Get(req.PolicyId); !ok {
		AWSError(w, "PolicyNotFoundException", "We can't find a policy with the PolicyId that you specified.", http.StatusBadRequest)
		return
	}
	if !orgTargetExists(req.TargetId) {
		AWSError(w, "TargetNotFoundException", "We can't find a root, OU, or account with the TargetId that you specified.", http.StatusBadRequest)
		return
	}
	// A policy governs a target only if its type is enabled in the root, so refuse
	// attaching one of a type no one enabled: stored, DescribeEffectivePolicy would
	// resolve it. Service control policies are enabled in every root.
	policy, _ := orgPolicies.Get(req.PolicyId)
	if !orgPolicyTypeEnabled(policy.Type) {
		AWSError(w, "PolicyTypeNotEnabledException", "The specified policy type isn't currently enabled in this root.", http.StatusBadRequest)
		return
	}
	key := orgAttachmentKey(req.PolicyId, req.TargetId)
	if _, ok := orgPolicyAttachments.Get(key); ok {
		AWSError(w, "DuplicatePolicyAttachmentException", "The selected policy is already attached to the specified target.", http.StatusBadRequest)
		return
	}
	orgPolicyAttachments.Put(key, OrgPolicyAttachment{PolicyId: req.PolicyId, TargetId: req.TargetId})
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func orgTargetExists(id string) bool {
	if orgParentExists(id) {
		return true
	}
	_, ok := orgAccounts.Get(id)
	return ok
}

func handleOrgDetachPolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PolicyId string `json:"PolicyId"`
		TargetId string `json:"TargetId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	key := orgAttachmentKey(req.PolicyId, req.TargetId)
	if _, ok := orgPolicyAttachments.Get(key); !ok {
		AWSError(w, "PolicyNotAttachedException", "The policy isn't attached to the specified target.", http.StatusBadRequest)
		return
	}
	if orgDetachLeavesNoSCP(req.PolicyId, req.TargetId) {
		AWSError(w, "ConstraintViolationException", "You attempted to detach a policy from an entity that would cause the entity to have fewer than the minimum number of policies of a certain type required.", http.StatusBadRequest)
		return
	}
	orgPolicyAttachments.Delete(key)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleOrgListPolicies(w http.ResponseWriter, r *http.Request) {
	if _, ok := orgRequireOrg(w); !ok {
		return
	}
	var req struct {
		orgPage
		Filter string `json:"Filter"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Filter == "" {
		AWSError(w, "InvalidInputException", "Filter is required", http.StatusBadRequest)
		return
	}
	out := []map[string]any{}
	for _, p := range orgPolicies.Filter(func(p OrgPolicy) bool { return p.Type == req.Filter }) {
		out = append(out, orgPolicySummaryMap(p))
	}
	orgWriteList(w, req.orgPage, "Policies", "Id", out, nil)
}

func handleOrgListPoliciesForTarget(w http.ResponseWriter, r *http.Request) {
	var req struct {
		orgPage
		TargetId string `json:"TargetId"`
		Filter   string `json:"Filter"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.TargetId == "" || req.Filter == "" {
		AWSError(w, "InvalidInputException", "TargetId and Filter are required", http.StatusBadRequest)
		return
	}
	if !orgTargetExists(req.TargetId) {
		AWSError(w, "TargetNotFoundException", "We can't find a root, OU, or account with the TargetId that you specified.", http.StatusBadRequest)
		return
	}
	out := []map[string]any{}
	for _, at := range orgPolicyAttachments.List() {
		if at.TargetId != req.TargetId {
			continue
		}
		p, ok := orgPolicies.Get(at.PolicyId)
		if !ok || p.Type != req.Filter {
			continue
		}
		out = append(out, orgPolicySummaryMap(p))
	}
	orgWriteList(w, req.orgPage, "Policies", "Id", out, nil)
}

func handleOrgListTargetsForPolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		orgPage
		PolicyId string `json:"PolicyId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if _, ok := orgPolicies.Get(req.PolicyId); !ok {
		AWSError(w, "PolicyNotFoundException", "We can't find a policy with the PolicyId that you specified.", http.StatusBadRequest)
		return
	}
	out := []map[string]any{}
	for _, at := range orgPolicyAttachments.List() {
		if at.PolicyId == req.PolicyId {
			out = append(out, orgPolicyTargetSummary(at.TargetId))
		}
	}
	orgWriteList(w, req.orgPage, "Targets", "TargetId", out, nil)
}

func orgPolicyTargetSummary(targetID string) map[string]any {
	var name, arn, typ string
	switch {
	case targetID == orgRootID():
		if r, ok := orgRoots.Get(targetID); ok {
			name, arn, typ = r.Name, r.Arn, "ROOT"
		}
	case strings.HasPrefix(targetID, "r-"):
		if r, ok := orgRoots.Get(targetID); ok {
			name, arn, typ = r.Name, r.Arn, "ROOT"
		}
	case strings.HasPrefix(targetID, "ou-"):
		if o, ok := orgOUs.Get(targetID); ok {
			name, arn, typ = o.Name, o.Arn, "ORGANIZATIONAL_UNIT"
		}
	default:
		if a, ok := orgAccounts.Get(targetID); ok {
			name, arn, typ = a.Name, a.Arn, "ACCOUNT"
		}
	}
	return map[string]any{
		"TargetId": targetID,
		"Arn":      arn,
		"Name":     name,
		"Type":     typ,
	}
}

func handleOrgEnablePolicyType(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RootId     string `json:"RootId"`
		PolicyType string `json:"PolicyType"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	root, ok := orgRoots.Get(req.RootId)
	if !ok {
		AWSError(w, "RootNotFoundException", "We can't find a root with the RootId that you specified.", http.StatusBadRequest)
		return
	}
	if o, ok := orgOrg.Get(orgSingletonKey); ok && o.FeatureSet != "ALL" {
		AWSError(w, "PolicyTypeNotAvailableForOrganizationException",
			"You can't use the specified policy type with the feature set currently enabled for this organization.", http.StatusConflict)
		return
	}
	if req.PolicyType == orgSCPType {
		if !root.ServiceControlPoliciesDisabled {
			AWSError(w, "PolicyTypeAlreadyEnabledException", "The specified policy type is already enabled.", http.StatusBadRequest)
			return
		}
		orgEnableSCPs(&root)
		sim.WriteJSON(w, http.StatusOK, map[string]any{"Root": orgRootToMap(root)})
		return
	}
	for _, t := range root.EnabledPolicyTypes {
		if t == req.PolicyType {
			AWSError(w, "PolicyTypeAlreadyEnabledException", "The specified policy type is already enabled.", http.StatusBadRequest)
			return
		}
	}
	root.EnabledPolicyTypes = append(root.EnabledPolicyTypes, req.PolicyType)
	if !slices.Contains(root.AvailablePolicyTypes, req.PolicyType) {
		root.AvailablePolicyTypes = append(root.AvailablePolicyTypes, req.PolicyType)
	}
	orgRoots.Put(root.Id, root)
	sim.WriteJSON(w, http.StatusOK, map[string]any{"Root": orgRootToMap(root)})
}

func handleOrgDisablePolicyType(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RootId     string `json:"RootId"`
		PolicyType string `json:"PolicyType"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	root, ok := orgRoots.Get(req.RootId)
	if !ok {
		AWSError(w, "RootNotFoundException", "We can't find a root with the RootId that you specified.", http.StatusBadRequest)
		return
	}
	if req.PolicyType == orgSCPType {
		if root.ServiceControlPoliciesDisabled {
			AWSError(w, "PolicyTypeNotEnabledException", "The specified policy type isn't currently enabled in this root.", http.StatusBadRequest)
			return
		}
		orgDisableSCPs(&root)
		sim.WriteJSON(w, http.StatusOK, map[string]any{"Root": orgRootToMap(root)})
		return
	}
	found := false
	kept := root.EnabledPolicyTypes[:0:0]
	for _, t := range root.EnabledPolicyTypes {
		if t == req.PolicyType {
			found = true
			continue
		}
		kept = append(kept, t)
	}
	if !found {
		AWSError(w, "PolicyTypeNotEnabledException", "The specified policy type isn't currently enabled in this root.", http.StatusBadRequest)
		return
	}
	root.EnabledPolicyTypes = kept
	orgRoots.Put(root.Id, root)
	sim.WriteJSON(w, http.StatusOK, map[string]any{"Root": orgRootToMap(root)})
}

func handleOrgDescribeEffectivePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PolicyType string `json:"PolicyType"`
		TargetId   string `json:"TargetId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.PolicyType == "" {
		AWSError(w, "InvalidInputException", "PolicyType is required", http.StatusBadRequest)
		return
	}
	if !orgEffectivePolicyTypes[req.PolicyType] {
		// EffectivePolicyType is a narrower set than PolicyType. A service
		// control policy has no effective form — it is evaluated as an
		// intersection along the path at authorization time rather than merged
		// into one document — so asking for one is a validation failure, not an
		// empty answer.
		AWSErrorf(w, "InvalidInputException", http.StatusBadRequest,
			"1 validation error detected: Value '%s' at 'policyType' failed to satisfy constraint: Member must satisfy enum value set: [%s]",
			req.PolicyType, strings.Join(orgEffectivePolicyTypeNames, ", "))
		return
	}
	targetID := req.TargetId
	if targetID == "" {
		targetID = awsAccountID()
	}
	if !orgTargetExists(targetID) {
		AWSError(w, "TargetNotFoundException", "We can't find a root, OU, or account with the TargetId that you specified.", http.StatusBadRequest)
		return
	}
	// The effective policy is the one this type resolves to for the target:
	// the nearest attachment walking from the target up to the root. A target
	// with no attachment of the type anywhere on its path has no effective
	// policy at all, which is its own error below.
	content := orgEffectivePolicyContent(targetID, req.PolicyType)
	if content == "" {
		AWSError(w, "EffectivePolicyNotFoundException", "If you ran this action on the management account, this policy type is not enabled. If you ran the action on a member account, the account doesn't have an effective policy of this type.", http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"EffectivePolicy": map[string]any{
			"PolicyContent":        content,
			"LastUpdatedTimestamp": orgEpoch(),
			"TargetId":             targetID,
			"PolicyType":           req.PolicyType,
		},
	})
}

// orgEffectivePolicyTypeNames is the EffectivePolicyType enum — the policy
// types that resolve to a single effective document for a target. It is
// deliberately smaller than the PolicyType enum, which also carries
// SERVICE_CONTROL_POLICY and RESOURCE_CONTROL_POLICY.
var orgEffectivePolicyTypeNames = []string{
	"TAG_POLICY",
	"BACKUP_POLICY",
	"AISERVICES_OPT_OUT_POLICY",
	"CHATBOT_POLICY",
	"DECLARATIVE_POLICY_EC2",
	"SECURITYHUB_POLICY",
	"INSPECTOR_POLICY",
	"UPGRADE_ROLLOUT_POLICY",
	"BEDROCK_POLICY",
	"S3_POLICY",
	"NETWORK_SECURITY_DIRECTOR_POLICY",
}

var orgEffectivePolicyTypes = func() map[string]bool {
	set := make(map[string]bool, len(orgEffectivePolicyTypeNames))
	for _, name := range orgEffectivePolicyTypeNames {
		set[name] = true
	}
	return set
}()

func orgEffectivePolicyContent(targetID, policyType string) string {
	for _, id := range orgPathToRoot(targetID) {
		for _, at := range orgPolicyAttachments.List() {
			if at.TargetId != id {
				continue
			}
			p, ok := orgPolicies.Get(at.PolicyId)
			if ok && p.Type == policyType {
				return p.Content
			}
		}
	}
	return ""
}

func orgPathToRoot(targetID string) []string {
	path := []string{targetID}
	cur := targetID
	for i := 0; i < 64; i++ {
		var parent string
		if a, ok := orgAccounts.Get(cur); ok {
			parent = a.ParentId
		} else if o, ok := orgOUs.Get(cur); ok {
			parent = o.ParentId
		} else {
			break
		}
		if parent == "" {
			break
		}
		path = append(path, parent)
		cur = parent
		if strings.HasPrefix(parent, "r-") {
			break
		}
	}
	return path
}

func orgDelegatedAdminKey(accountID, sp string) string { return accountID + "|" + sp }

func handleOrgRegisterDelegatedAdmin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountId        string `json:"AccountId"`
		ServicePrincipal string `json:"ServicePrincipal"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.AccountId == "" || req.ServicePrincipal == "" {
		AWSError(w, "InvalidInputException", "AccountId and ServicePrincipal are required", http.StatusBadRequest)
		return
	}
	if _, ok := orgAccounts.Get(req.AccountId); !ok {
		AWSError(w, "AccountNotFoundException", "You specified an account that doesn't exist.", http.StatusBadRequest)
		return
	}
	key := orgDelegatedAdminKey(req.AccountId, req.ServicePrincipal)
	if _, ok := orgDelegatedAdmins.Get(key); ok {
		AWSError(w, "AccountAlreadyRegisteredException", "The specified account is already a delegated administrator for this AWS service.", http.StatusBadRequest)
		return
	}
	orgDelegatedAdmins.Put(key, OrgDelegatedAdmin{
		AccountId:             req.AccountId,
		ServicePrincipal:      req.ServicePrincipal,
		DelegationEnabledDate: orgEpoch(),
	})
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleOrgDeregisterDelegatedAdmin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AccountId        string `json:"AccountId"`
		ServicePrincipal string `json:"ServicePrincipal"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	key := orgDelegatedAdminKey(req.AccountId, req.ServicePrincipal)
	if _, ok := orgDelegatedAdmins.Get(key); !ok {
		AWSError(w, "AccountNotRegisteredException", "The specified account is not a delegated administrator for this AWS service.", http.StatusBadRequest)
		return
	}
	orgDelegatedAdmins.Delete(key)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleOrgListDelegatedAdmins(w http.ResponseWriter, r *http.Request) {
	var req struct {
		orgPage
		ServicePrincipal string `json:"ServicePrincipal"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "The request body is not valid JSON.", http.StatusBadRequest)
		return
	}
	seen := map[string]bool{}
	out := []map[string]any{}
	admins := orgDelegatedAdmins.List()
	sort.Slice(admins, func(i, j int) bool { return admins[i].AccountId < admins[j].AccountId })
	for _, da := range admins {
		if req.ServicePrincipal != "" && da.ServicePrincipal != req.ServicePrincipal {
			continue
		}
		if seen[da.AccountId] {
			continue
		}
		seen[da.AccountId] = true
		acct, ok := orgAccounts.Get(da.AccountId)
		if !ok {
			continue
		}
		out = append(out, map[string]any{
			"Id":                    acct.Id,
			"Arn":                   acct.Arn,
			"Email":                 acct.Email,
			"Name":                  acct.Name,
			"Status":                acct.Status,
			"JoinedMethod":          acct.JoinedMethod,
			"JoinedTimestamp":       acct.JoinedTimestamp,
			"DelegationEnabledDate": da.DelegationEnabledDate,
		})
	}
	orgWriteList(w, req.orgPage, "DelegatedAdministrators", "Id", out, nil)
}

func handleOrgListDelegatedServices(w http.ResponseWriter, r *http.Request) {
	var req struct {
		orgPage
		AccountId string `json:"AccountId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if _, ok := orgAccounts.Get(req.AccountId); !ok {
		AWSError(w, "AccountNotFoundException", "You specified an account that doesn't exist.", http.StatusBadRequest)
		return
	}
	out := []map[string]any{}
	for _, da := range orgDelegatedAdmins.Filter(func(da OrgDelegatedAdmin) bool { return da.AccountId == req.AccountId }) {
		out = append(out, map[string]any{
			"ServicePrincipal":      da.ServicePrincipal,
			"DelegationEnabledDate": da.DelegationEnabledDate,
		})
	}
	orgWriteList(w, req.orgPage, "DelegatedServices", "ServicePrincipal", out, nil)
}

func handleOrgEnableServiceAccess(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ServicePrincipal string `json:"ServicePrincipal"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.ServicePrincipal == "" {
		AWSError(w, "InvalidInputException", "ServicePrincipal is required", http.StatusBadRequest)
		return
	}
	if _, ok := orgServiceAccess.Get(req.ServicePrincipal); !ok {
		orgServiceAccess.Put(req.ServicePrincipal, OrgServiceAccess{
			ServicePrincipal: req.ServicePrincipal,
			DateEnabled:      orgEpoch(),
		})
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleOrgDisableServiceAccess(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ServicePrincipal string `json:"ServicePrincipal"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	orgServiceAccess.Delete(req.ServicePrincipal)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleOrgListServiceAccess(w http.ResponseWriter, r *http.Request) {
	if _, ok := orgRequireOrg(w); !ok {
		return
	}
	var page orgPage
	if err := sim.ReadJSON(r, &page); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	out := []map[string]any{}
	for _, sp := range orgServiceAccess.List() {
		out = append(out, map[string]any{
			"ServicePrincipal": sp.ServicePrincipal,
			"DateEnabled":      sp.DateEnabled,
		})
	}
	orgWriteList(w, page, "EnabledServicePrincipals", "ServicePrincipal", out, nil)
}

func handleOrgPutResourcePolicy(w http.ResponseWriter, r *http.Request) {
	if _, ok := orgRequireOrg(w); !ok {
		return
	}
	var req struct {
		Content string `json:"Content"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.Content == "" {
		AWSError(w, "InvalidInputException", "Content is required", http.StatusBadRequest)
		return
	}
	doc, err := parseIAMPolicy(req.Content)
	if err != nil || orgDelegationPolicyNegates(doc) {
		AWSError(w, "InvalidInputException", "The provided policy document doesn't meet the requirements of the specified policy type.", http.StatusBadRequest)
		return
	}
	rp, ok := orgResourcePolicies.Get(orgSingletonKey)
	if !ok {
		rp = OrgResourcePolicy{Id: "rp-" + orgRandHex(8)}
		rp.Arn = orgResourcePolicyArn(rp.Id)
	}
	rp.Content = req.Content
	orgResourcePolicies.Put(orgSingletonKey, rp)
	iamPutResourcePolicy(rp.Arn, req.Content)
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"ResourcePolicy": map[string]any{
			"ResourcePolicySummary": map[string]any{"Id": rp.Id, "Arn": rp.Arn},
			"Content":               rp.Content,
		},
	})
}

// AWS Organizations refuses NotAction and NotResource in a delegation policy
// from June 30, 2026, as organizations-delegation-policy.md states.
func orgDelegationPolicyNegates(doc iamPolicyDoc) bool {
	for _, stmt := range doc.Statement {
		if len(stmt.NotAction) > 0 || len(stmt.NotResource) > 0 {
			return true
		}
	}
	return false
}

func handleOrgDeleteResourcePolicy(w http.ResponseWriter, _ *http.Request) {
	if _, ok := orgRequireOrg(w); !ok {
		return
	}
	rp, ok := orgResourcePolicies.Get(orgSingletonKey)
	if !ok {
		AWSError(w, "ResourcePolicyNotFoundException", "We can't find a resource policy request with the parameter that you specified.", http.StatusBadRequest)
		return
	}
	iamDeleteResourcePolicy(rp.Arn)
	orgResourcePolicies.Delete(orgSingletonKey)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleOrgDescribeResourcePolicy(w http.ResponseWriter, _ *http.Request) {
	if _, ok := orgRequireOrg(w); !ok {
		return
	}
	rp, ok := orgResourcePolicies.Get(orgSingletonKey)
	if !ok {
		AWSError(w, "ResourcePolicyNotFoundException", "We can't find a resource policy request with the parameter that you specified.", http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"ResourcePolicy": map[string]any{
			"ResourcePolicySummary": map[string]any{"Id": rp.Id, "Arn": rp.Arn},
			"Content":               rp.Content,
		},
	})
}

func handleOrgTagResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceId string `json:"ResourceId"`
		Tags       []struct {
			Key   string `json:"Key"`
			Value string `json:"Value"`
		} `json:"Tags"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.ResourceId == "" {
		AWSError(w, "InvalidInputException", "ResourceId is required", http.StatusBadRequest)
		return
	}
	t, ok := orgTags.Get(req.ResourceId)
	if !ok {
		t = OrgTags{ResourceId: req.ResourceId, Tags: map[string]string{}}
	}
	if t.Tags == nil {
		t.Tags = map[string]string{}
	}
	for _, tag := range req.Tags {
		t.Tags[tag.Key] = tag.Value
	}
	orgTags.Put(req.ResourceId, t)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleOrgUntagResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceId string   `json:"ResourceId"`
		TagKeys    []string `json:"TagKeys"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if t, ok := orgTags.Get(req.ResourceId); ok {
		for _, k := range req.TagKeys {
			delete(t.Tags, k)
		}
		orgTags.Put(req.ResourceId, t)
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleOrgListTagsForResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceId string `json:"ResourceId"`
		NextToken  string `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return
	}
	out := []map[string]any{}
	if t, ok := orgTags.Get(req.ResourceId); ok {
		for k, v := range t.Tags {
			out = append(out, map[string]any{"Key": k, "Value": v})
		}
	}
	orgWriteList(w, orgPage{NextToken: req.NextToken}, "Tags", "Key", out, nil)
}

func orgReadParentID(w http.ResponseWriter, r *http.Request) (string, orgPage, bool) {
	var req struct {
		orgPage
		ParentId string `json:"ParentId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "Invalid request body", http.StatusBadRequest)
		return "", orgPage{}, false
	}
	if req.ParentId == "" {
		AWSError(w, "InvalidInputException", "ParentId is required", http.StatusBadRequest)
		return "", orgPage{}, false
	}
	return req.ParentId, req.orgPage, true
}
