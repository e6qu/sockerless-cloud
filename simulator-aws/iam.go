package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/signals"
)

type IAMRole struct {
	RoleName                 string
	RoleId                   string
	Arn                      string
	Path                     string
	AssumeRolePolicyDocument string
	CreateDate               string
	MaxSessionDuration       int
	Description              string
	PermissionsBoundaryARN   string
	Tags                     []IAMTag
}

type IAMRolePolicy struct {
	RoleName       string
	PolicyName     string
	PolicyDocument string
}

type IAMAttachedPolicy struct {
	RoleName   string
	PolicyArn  string
	PolicyName string
}

type IAMPolicy struct {
	PolicyName       string   `json:"policyName"`
	PolicyId         string   `json:"policyId"`
	Arn              string   `json:"arn"`
	Path             string   `json:"path"`
	Description      string   `json:"description"`
	PolicyDocument   string   `json:"policyDocument"` // URL-decoded JSON
	DefaultVersionId string   `json:"defaultVersionId"`
	CreateDate       string   `json:"createDate"`
	Tags             []IAMTag `json:"tags,omitempty"`
}

// An instance profile holds at most one role.
type IAMInstanceProfile struct {
	InstanceProfileName string `json:"instanceProfileName"`
	InstanceProfileId   string `json:"instanceProfileId"`
	Arn                 string `json:"arn"`
	Path                string `json:"path"`
	CreateDate          string `json:"createDate"`
	RoleName            string `json:"roleName,omitempty"`
}

var (
	iamRoles            sim.Store[IAMRole]
	iamRolePolicies     sim.Store[IAMRolePolicy]
	iamAttachedPolicies sim.Store[IAMAttachedPolicy]
	iamPolicies         sim.Store[IAMPolicy]
	iamInstanceProfiles sim.Store[IAMInstanceProfile]
	// iamChanges announces every write to a role or a policy, any of which
	// can change what a role's session is allowed.
	iamChanges = signals.New[string]()
)

func registerIAM(r *AWSQueryRouter, srv *sim.Server) {
	iamOpenAccountStores(srv)
	registerIAMAccountProperties(r, srv)
	iamRoles = sim.Announcing(sim.MakeStore[IAMRole](srv.DB(), "iam_roles"), iamChanges)
	iamRolePolicies = sim.Announcing(sim.MakeStore[IAMRolePolicy](srv.DB(), "iam_role_policies"), iamChanges)
	iamAttachedPolicies = sim.Announcing(sim.MakeStore[IAMAttachedPolicy](srv.DB(), "iam_attached_policies"), iamChanges)
	iamPolicies = sim.Announcing(sim.MakeStore[IAMPolicy](srv.DB(), "iam_policies"), iamChanges)
	iamInstanceProfiles = sim.MakeStore[IAMInstanceProfile](srv.DB(), "iam_instance_profiles")

	r.Register("CreateRole", handleIAMCreateRole)
	r.Register("GetRole", handleIAMGetRole)
	r.Register("DeleteRole", handleIAMDeleteRole)
	r.Register("UpdateRole", handleIAMUpdateRole)
	r.Register("TagRole", handleIAMTagRole)
	r.Register("UntagRole", handleIAMUntagRole)
	r.Register("UpdateAssumeRolePolicy", handleIAMUpdateAssumeRolePolicy)
	r.Register("PutRolePolicy", handleIAMPutRolePolicy)
	r.Register("GetRolePolicy", handleIAMGetRolePolicy)
	r.Register("DeleteRolePolicy", handleIAMDeleteRolePolicy)
	r.Register("AttachRolePolicy", handleIAMAttachRolePolicy)
	r.Register("DetachRolePolicy", handleIAMDetachRolePolicy)
	r.Register("ListAttachedRolePolicies", handleIAMListAttachedRolePolicies)
	r.Register("ListRolePolicies", handleIAMListRolePolicies)
	r.Register("ListInstanceProfilesForRole", handleIAMListInstanceProfilesForRole)

	r.Register("CreatePolicy", handleIAMCreatePolicy)
	r.Register("GetPolicy", handleIAMGetPolicy)
	r.Register("DeletePolicy", handleIAMDeletePolicy)
	r.Register("ListPolicies", handleIAMListPolicies)
	r.Register("GetPolicyVersion", handleIAMGetPolicyVersion)

	r.Register("CreateInstanceProfile", handleIAMCreateInstanceProfile)
	r.Register("GetInstanceProfile", handleIAMGetInstanceProfile)
	r.Register("DeleteInstanceProfile", handleIAMDeleteInstanceProfile)
	r.Register("ListInstanceProfiles", handleIAMListInstanceProfiles)
	r.Register("AddRoleToInstanceProfile", handleIAMAddRoleToInstanceProfile)
	r.Register("RemoveRoleFromInstanceProfile", handleIAMRemoveRoleFromInstanceProfile)

	registerIAMPolicySimulation(r)
	registerIAMSLRandOIDC(r, srv)
	registerIAMLists(r)
	registerIAMUsers(r, srv)
	registerIAMGroups(r, srv)
	registerIAMRolesPolicies(r, srv)
	registerIAMUsersCreds(r, srv)
	registerIAMMFAKeys(r, srv)
	registerIAMProvidersCerts(r, srv)
	registerIAMAccountReports(r, srv)
}

// iamRoleFieldsXML emits the role fields without the <Role> wrapper, for list
// <member> elements where IAM's XML puts them directly under the member.
func iamRoleFieldsXML(role IAMRole) string {
	doc := iamEncodePolicyDocument(role.AssumeRolePolicyDocument)
	maxSession := iamRoleMaxSessionDuration(role)
	var extra string
	if role.Description != "" {
		extra += fmt.Sprintf("<Description>%s</Description>", xmlEscape(role.Description))
	}
	if role.PermissionsBoundaryARN != "" {
		extra += fmt.Sprintf("<PermissionsBoundary><PermissionsBoundaryType>PermissionsBoundaryPolicy</PermissionsBoundaryType><PermissionsBoundaryArn>%s</PermissionsBoundaryArn></PermissionsBoundary>",
			xmlEscape(role.PermissionsBoundaryARN))
	}
	return fmt.Sprintf(`<RoleName>%s</RoleName><RoleId>%s</RoleId><Arn>%s</Arn><Path>%s</Path><AssumeRolePolicyDocument>%s</AssumeRolePolicyDocument><CreateDate>%s</CreateDate><MaxSessionDuration>%d</MaxSessionDuration>%s%s`,
		role.RoleName, role.RoleId, role.Arn, role.Path, doc, role.CreateDate, maxSession, extra, iamTagsXML(role.Tags))
}

func iamRoleXML(role IAMRole) string {
	return "<Role>" + iamRoleFieldsXML(role) + "</Role>"
}

func handleIAMCreateRole(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	name := r.FormValue("RoleName")
	if _, ok := iamRolesIn(acct).Get(name); ok {
		iamErrorXML(w, "EntityAlreadyExists", fmt.Sprintf("Role with name %s already exists.", name), http.StatusConflict)
		return
	}
	path := r.FormValue("Path")
	if path == "" {
		path = "/"
	}
	assumeDoc := r.FormValue("AssumeRolePolicyDocument")
	if decoded, err := url.QueryUnescape(assumeDoc); err == nil {
		assumeDoc = decoded
	}
	if assumeDoc == "" {
		iamErrorXML(w, "ValidationError", "AssumeRolePolicyDocument is required", http.StatusBadRequest)
		return
	}
	if _, err := parseIAMPolicy(assumeDoc); err != nil {
		iamErrorXML(w, "MalformedPolicyDocument", "The trust policy could not be parsed: "+err.Error(), http.StatusBadRequest)
		return
	}
	maxSession, ok := iamRequestMaxSessionDuration(w, r, 0)
	if !ok {
		return
	}

	role := IAMRole{
		RoleName:                 name,
		RoleId:                   "AROA" + strings.ToUpper(sim.NewUUID()[:16]),
		Arn:                      fmt.Sprintf("arn:aws:iam::%s:role%s%s", acct, path, name),
		Path:                     path,
		AssumeRolePolicyDocument: assumeDoc,
		CreateDate:               time.Now().UTC().Format(time.RFC3339),
		MaxSessionDuration:       maxSession,
		Description:              r.FormValue("Description"),
		PermissionsBoundaryARN:   r.FormValue("PermissionsBoundary"),
		Tags:                     iamParseTags(r),
	}
	iamRolesIn(acct).Put(name, role)

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreateRoleResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <CreateRoleResult>%s</CreateRoleResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</CreateRoleResponse>`, iamRoleXML(role), sim.NewUUID())
}

// handleIAMUpdateRole updates Description and MaxSessionDuration; the
// assume-role policy goes through UpdateAssumeRolePolicy.
func handleIAMUpdateRole(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	name := r.FormValue("RoleName")
	maxSession, ok := iamRequestMaxSessionDuration(w, r, -1)
	if !ok {
		return
	}
	if !iamRolesIn(acct).Update(name, func(role *IAMRole) {
		if d := r.FormValue("Description"); d != "" {
			role.Description = d
		}
		if maxSession >= 0 {
			role.MaxSessionDuration = maxSession
		}
	}) {
		iamErrorXML(w, "NoSuchEntity", fmt.Sprintf("Role %s not found", name), http.StatusNotFound)
		return
	}
	iamEmptyResultXML(w, "UpdateRole")
}

// iamRequestMaxSessionDuration reads MaxSessionDuration within the range
// IAM's model declares, returning absent when the request omits it and writing
// a ValidationError when it is out of range.
func iamRequestMaxSessionDuration(w http.ResponseWriter, r *http.Request, absent int) (int, bool) {
	raw := r.FormValue("MaxSessionDuration")
	if raw == "" {
		return absent, true
	}
	seconds, err := strconv.Atoi(raw)
	switch {
	case err != nil:
		iamErrorXML(w, "ValidationError", fmt.Sprintf("1 validation error detected: Value '%s' at 'maxSessionDuration' failed to satisfy constraint: Member must be an integer", raw), http.StatusBadRequest)
	case seconds < 3600:
		iamErrorXML(w, "ValidationError", fmt.Sprintf("1 validation error detected: Value '%d' at 'maxSessionDuration' failed to satisfy constraint: Member must have value greater than or equal to 3600", seconds), http.StatusBadRequest)
	case seconds > 43200:
		iamErrorXML(w, "ValidationError", fmt.Sprintf("1 validation error detected: Value '%d' at 'maxSessionDuration' failed to satisfy constraint: Member must have value less than or equal to 43200", seconds), http.StatusBadRequest)
	default:
		return seconds, true
	}
	return 0, false
}

func handleIAMTagRole(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	name := r.FormValue("RoleName")
	newTags := iamParseTags(r)
	if !iamRolesIn(acct).Update(name, func(role *IAMRole) {
		role.Tags = iamMergeTags(role.Tags, newTags)
	}) {
		iamErrorXML(w, "NoSuchEntity", fmt.Sprintf("Role %s not found", name), http.StatusNotFound)
		return
	}
	iamEmptyResultXML(w, "TagRole")
}

func handleIAMUntagRole(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	name := r.FormValue("RoleName")
	remove := map[string]bool{}
	for i := 1; ; i++ {
		k := r.FormValue(fmt.Sprintf("TagKeys.member.%d", i))
		if k == "" {
			break
		}
		remove[k] = true
	}
	if !iamRolesIn(acct).Update(name, func(role *IAMRole) {
		kept := role.Tags[:0]
		for _, t := range role.Tags {
			if !remove[t.Key] {
				kept = append(kept, t)
			}
		}
		role.Tags = kept
	}) {
		iamErrorXML(w, "NoSuchEntity", fmt.Sprintf("Role %s not found", name), http.StatusNotFound)
		return
	}
	iamEmptyResultXML(w, "UntagRole")
}

// iamMergeTags applies TagRole's upsert: overwrite existing keys in place and append new ones.
func iamMergeTags(existing, incoming []IAMTag) []IAMTag {
	out := append([]IAMTag(nil), existing...)
	for _, nt := range incoming {
		found := false
		for i := range out {
			if out[i].Key == nt.Key {
				out[i].Value = nt.Value
				found = true
				break
			}
		}
		if !found {
			out = append(out, nt)
		}
	}
	return out
}

// Some deserializers (UpdateRole) require the empty <{op}Result/> node; the others skip it.
func iamEmptyResultXML(w http.ResponseWriter, op string) {
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<%sResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><%sResult/><ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata></%sResponse>`,
		op, op, sim.NewUUID(), op)
}

func iamErrorXML(w http.ResponseWriter, code string, message string, statusCode int) {
	awsWriteError(w, awsErrorEnvelope{Protocol: awsQuery, Namespace: "https://iam.amazonaws.com/doc/2010-05-08/"}, statusCode, code, message, "")
}

func handleIAMGetRole(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	name := r.FormValue("RoleName")
	role, ok := iamRolesIn(acct).Get(name)
	if !ok {
		iamErrorXML(w, "NoSuchEntity", fmt.Sprintf("The role with name %s cannot be found.", name), http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetRoleResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <GetRoleResult>%s</GetRoleResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</GetRoleResponse>`, iamRoleXML(role), sim.NewUUID())
}

func handleIAMDeleteRole(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	name := r.FormValue("RoleName")
	if _, ok := iamRolesIn(acct).Get(name); !ok {
		iamErrorXML(w, "NoSuchEntity", fmt.Sprintf("The role with name %s cannot be found.", name), http.StatusNotFound)
		return
	}
	// IAM refuses to delete a role that still has policies attached or belongs to an instance profile.
	for _, p := range iamRolePoliciesIn(acct).List() {
		if p.RoleName == name {
			iamErrorXML(w, "DeleteConflict", "Cannot delete entity, must delete policies first.", http.StatusConflict)
			return
		}
	}
	for _, ap := range iamAttachedPoliciesIn(acct).List() {
		if ap.RoleName == name {
			iamErrorXML(w, "DeleteConflict", "Cannot delete entity, must detach all policies first.", http.StatusConflict)
			return
		}
	}
	for _, ip := range iamInstanceProfilesIn(acct).List() {
		if ip.RoleName == name {
			iamErrorXML(w, "DeleteConflict", "Cannot delete entity, must remove roles from instance profile first.", http.StatusConflict)
			return
		}
	}
	iamRolesIn(acct).Delete(name)

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DeleteRoleResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</DeleteRoleResponse>`, sim.NewUUID())
}

func handleIAMUpdateAssumeRolePolicy(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	name := r.FormValue("RoleName")
	policyDoc := r.FormValue("PolicyDocument")
	if decoded, err := url.QueryUnescape(policyDoc); err == nil {
		policyDoc = decoded
	}
	if _, err := parseIAMPolicy(policyDoc); err != nil {
		iamErrorXML(w, "MalformedPolicyDocument", "The trust policy could not be parsed: "+err.Error(), http.StatusBadRequest)
		return
	}

	if ok := iamRolesIn(acct).Update(name, func(role *IAMRole) {
		role.AssumeRolePolicyDocument = policyDoc
	}); !ok {
		iamErrorXML(w, "NoSuchEntity", fmt.Sprintf("The role with name %s cannot be found.", name), http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<UpdateAssumeRolePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</UpdateAssumeRolePolicyResponse>`, sim.NewUUID())
}

func handleIAMPutRolePolicy(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	roleName := r.FormValue("RoleName")
	policyName := r.FormValue("PolicyName")
	policyDoc := r.FormValue("PolicyDocument")
	if decoded, err := url.QueryUnescape(policyDoc); err == nil {
		policyDoc = decoded
	}
	if _, err := parseIAMPolicy(policyDoc); err != nil {
		iamErrorXML(w, "MalformedPolicyDocument", "The policy document could not be parsed: "+err.Error(), http.StatusBadRequest)
		return
	}

	key := roleName + "/" + policyName
	iamRolePoliciesIn(acct).Put(key, IAMRolePolicy{
		RoleName:       roleName,
		PolicyName:     policyName,
		PolicyDocument: policyDoc,
	})

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<PutRolePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</PutRolePolicyResponse>`, sim.NewUUID())
}

func handleIAMGetRolePolicy(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	roleName := r.FormValue("RoleName")
	policyName := r.FormValue("PolicyName")
	key := roleName + "/" + policyName

	policy, ok := iamRolePoliciesIn(acct).Get(key)
	if !ok {
		iamErrorXML(w, "NoSuchEntity", fmt.Sprintf("The role policy with name %s cannot be found.", policyName), http.StatusNotFound)
		return
	}

	doc := iamEncodePolicyDocument(policy.PolicyDocument)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetRolePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <GetRolePolicyResult>
    <RoleName>%s</RoleName>
    <PolicyName>%s</PolicyName>
    <PolicyDocument>%s</PolicyDocument>
  </GetRolePolicyResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</GetRolePolicyResponse>`, roleName, policyName, doc, sim.NewUUID())
}

func handleIAMDeleteRolePolicy(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	roleName := r.FormValue("RoleName")
	policyName := r.FormValue("PolicyName")
	iamRolePoliciesIn(acct).Delete(roleName + "/" + policyName)

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DeleteRolePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</DeleteRolePolicyResponse>`, sim.NewUUID())
}

func handleIAMAttachRolePolicy(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	roleName := r.FormValue("RoleName")
	policyArn := r.FormValue("PolicyArn")
	policyName := policyArn
	if idx := strings.LastIndex(policyArn, "/"); idx >= 0 {
		policyName = policyArn[idx+1:]
	}

	key := roleName + "/" + policyArn
	iamAttachedPoliciesIn(acct).Put(key, IAMAttachedPolicy{
		RoleName:   roleName,
		PolicyArn:  policyArn,
		PolicyName: policyName,
	})

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<AttachRolePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</AttachRolePolicyResponse>`, sim.NewUUID())
}

func handleIAMDetachRolePolicy(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	roleName := r.FormValue("RoleName")
	policyArn := r.FormValue("PolicyArn")
	iamAttachedPoliciesIn(acct).Delete(roleName + "/" + policyArn)

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DetachRolePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</DetachRolePolicyResponse>`, sim.NewUUID())
}

func handleIAMListAttachedRolePolicies(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	roleName := r.FormValue("RoleName")
	policies := iamAttachedPoliciesIn(acct).Filter(func(p IAMAttachedPolicy) bool {
		return p.RoleName == roleName
	})

	page, next, pageOK := awsKeyPage(w, iamBadToken, policies, func(it IAMAttachedPolicy) string { return it.PolicyArn }, r.FormValue("Marker"), atoiDefault(r.FormValue("MaxItems"), 0), 0)
	if !pageOK {
		return
	}

	var members strings.Builder
	for _, p := range page {
		fmt.Fprintf(&members, "<member><PolicyName>%s</PolicyName><PolicyArn>%s</PolicyArn></member>", p.PolicyName, p.PolicyArn)
	}

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ListAttachedRolePoliciesResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ListAttachedRolePoliciesResult>
    <AttachedPolicies>%s</AttachedPolicies>
    <IsTruncated>%t</IsTruncated>%s
  </ListAttachedRolePoliciesResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</ListAttachedRolePoliciesResponse>`, members.String(), next != "", iamMarkerXML(next), sim.NewUUID())
}

func handleIAMListInstanceProfilesForRole(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	roleName := r.FormValue("RoleName")
	profiles := iamInstanceProfilesIn(acct).Filter(func(ip IAMInstanceProfile) bool {
		return ip.RoleName == roleName
	})
	page, next, pageOK := awsKeyPage(w, iamBadToken, profiles, func(it IAMInstanceProfile) string { return it.InstanceProfileName }, r.FormValue("Marker"), atoiDefault(r.FormValue("MaxItems"), 0), 0)
	if !pageOK {
		return
	}
	var members strings.Builder
	for _, ip := range page {
		fmt.Fprint(&members, "<member>", iamInstanceProfileXML(acct, ip), "</member>")
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ListInstanceProfilesForRoleResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ListInstanceProfilesForRoleResult>
    <InstanceProfiles>%s</InstanceProfiles>
    <IsTruncated>%t</IsTruncated>%s
  </ListInstanceProfilesForRoleResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</ListInstanceProfilesForRoleResponse>`, members.String(), next != "", iamMarkerXML(next), sim.NewUUID())
}

func handleIAMListRolePolicies(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	roleName := r.FormValue("RoleName")
	policies := iamRolePoliciesIn(acct).Filter(func(p IAMRolePolicy) bool {
		return p.RoleName == roleName
	})
	page, next, pageOK := awsKeyPage(w, iamBadToken, policies, func(it IAMRolePolicy) string { return it.PolicyName }, r.FormValue("Marker"), atoiDefault(r.FormValue("MaxItems"), 0), 0)
	if !pageOK {
		return
	}

	var members strings.Builder
	for _, p := range page {
		fmt.Fprintf(&members, "<member>%s</member>", p.PolicyName)
	}

	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ListRolePoliciesResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ListRolePoliciesResult>
    <PolicyNames>%s</PolicyNames>
    <IsTruncated>%t</IsTruncated>%s
  </ListRolePoliciesResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</ListRolePoliciesResponse>`, members.String(), next != "", iamMarkerXML(next), sim.NewUUID())
}

// iamAccountPolicies is the customer managed policies account holds.
func iamAccountPolicies(account string) []IAMPolicy {
	return iamPolicies.Filter(func(p IAMPolicy) bool { return iamArnAccount(p.Arn) == account })
}

func iamPolicyXML(p IAMPolicy) string {
	return fmt.Sprintf(`<PolicyName>%s</PolicyName><PolicyId>%s</PolicyId><Arn>%s</Arn><Path>%s</Path><DefaultVersionId>%s</DefaultVersionId><CreateDate>%s</CreateDate><AttachmentCount>0</AttachmentCount><PermissionsBoundaryUsageCount>0</PermissionsBoundaryUsageCount><IsAttachable>true</IsAttachable><Description>%s</Description>%s`,
		p.PolicyName, p.PolicyId, p.Arn, p.Path, p.DefaultVersionId, p.CreateDate, p.Description, iamTagsXML(p.Tags))
}

func iamInstanceProfileXML(acct string, ip IAMInstanceProfile) string {
	roleBlock := ""
	if ip.RoleName != "" {
		if role, ok := iamRolesIn(acct).Get(ip.RoleName); ok {
			// AWS XML: <Roles><member>{inner role fields, no <Role> wrapper}</member></Roles>
			roleBlock = "<Roles><member>" + iamRoleFieldsXML(role) + "</member></Roles>"
		}
	}
	if roleBlock == "" {
		roleBlock = "<Roles/>"
	}
	return fmt.Sprintf(`<InstanceProfileName>%s</InstanceProfileName><InstanceProfileId>%s</InstanceProfileId><Arn>%s</Arn><Path>%s</Path><CreateDate>%s</CreateDate>%s`,
		ip.InstanceProfileName, ip.InstanceProfileId, ip.Arn, ip.Path, ip.CreateDate, roleBlock)
}

func handleIAMCreatePolicy(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	name := r.FormValue("PolicyName")
	if name == "" {
		iamErrorXML(w, "ValidationError", "PolicyName is required", http.StatusBadRequest)
		return
	}
	path := r.FormValue("Path")
	if path == "" {
		path = "/"
	}
	doc := r.FormValue("PolicyDocument")
	if decoded, err := url.QueryUnescape(doc); err == nil {
		doc = decoded
	}
	if doc == "" {
		iamErrorXML(w, "ValidationError", "PolicyDocument is required", http.StatusBadRequest)
		return
	}
	if _, err := parseIAMPolicy(doc); err != nil {
		iamErrorXML(w, "MalformedPolicyDocument", "The policy document could not be parsed: "+err.Error(), http.StatusBadRequest)
		return
	}
	arn := fmt.Sprintf("arn:aws:iam::%s:policy%s%s", acct, path, name)
	if _, ok := iamPolicies.Get(arn); ok {
		iamErrorXML(w, "EntityAlreadyExists", fmt.Sprintf("A policy called %s already exists. Duplicate names are not allowed.", name), http.StatusConflict)
		return
	}
	policy := IAMPolicy{
		PolicyName:       name,
		PolicyId:         "ANPA" + strings.ToUpper(sim.NewUUID()[:16]),
		Arn:              arn,
		Path:             path,
		Description:      r.FormValue("Description"),
		PolicyDocument:   doc,
		DefaultVersionId: "v1",
		CreateDate:       time.Now().UTC().Format(time.RFC3339),
		Tags:             iamParseTags(r),
	}
	iamPolicies.Put(policy.Arn, policy)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreatePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <CreatePolicyResult><Policy>%s</Policy></CreatePolicyResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</CreatePolicyResponse>`, iamPolicyXML(policy), sim.NewUUID())
}

func handleIAMGetPolicy(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("PolicyArn")
	policy, ok := iamReadPolicy(arn)
	if !ok {
		iamErrorXML(w, "NoSuchEntity", fmt.Sprintf("Policy %s was not found.", arn), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <GetPolicyResult><Policy>%s</Policy></GetPolicyResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</GetPolicyResponse>`, iamPolicyXML(policy), sim.NewUUID())
}

func handleIAMDeletePolicy(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("PolicyArn")
	if !iamPolicies.Delete(arn) {
		iamErrorXML(w, "NoSuchEntity", fmt.Sprintf("Policy %s was not found.", arn), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DeletePolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</DeletePolicyResponse>`, sim.NewUUID())
}

func handleIAMListPolicies(w http.ResponseWriter, r *http.Request) {
	policies := iamAccountPolicies(iamRequestAccount(r))

	page, next, pageOK := awsKeyPage(w, iamBadToken, policies, func(it IAMPolicy) string { return it.Arn }, r.FormValue("Marker"), atoiDefault(r.FormValue("MaxItems"), 0), 0)
	if !pageOK {
		return
	}

	var members strings.Builder
	for _, p := range page {
		fmt.Fprint(&members, "<member>", iamPolicyXML(p), "</member>")
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ListPoliciesResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ListPoliciesResult><Policies>%s</Policies><IsTruncated>%t</IsTruncated>%s</ListPoliciesResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</ListPoliciesResponse>`, members.String(), next != "", iamMarkerXML(next), sim.NewUUID())
}

func handleIAMGetPolicyVersion(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("PolicyArn")
	versionID := r.FormValue("VersionId")
	policy, ok := iamReadPolicy(arn)
	if !ok {
		iamErrorXML(w, "NoSuchEntity", fmt.Sprintf("Policy %s was not found.", arn), http.StatusNotFound)
		return
	}
	if versionID == "" {
		versionID = policy.DefaultVersionId
	}
	if arn == iamECSVolumePolicyARN && versionID != policy.DefaultVersionId {
		iamErrorXML(w, "NoSuchEntity", fmt.Sprintf("Policy version %s was not found.", versionID), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetPolicyVersionResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <GetPolicyVersionResult><PolicyVersion><Document>%s</Document><VersionId>%s</VersionId><IsDefaultVersion>true</IsDefaultVersion><CreateDate>%s</CreateDate></PolicyVersion></GetPolicyVersionResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</GetPolicyVersionResponse>`, iamEncodePolicyDocument(policy.PolicyDocument), versionID, policy.CreateDate, sim.NewUUID())
}

func handleIAMCreateInstanceProfile(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	name := r.FormValue("InstanceProfileName")
	if name == "" {
		iamErrorXML(w, "ValidationError", "InstanceProfileName is required", http.StatusBadRequest)
		return
	}
	if _, ok := iamInstanceProfilesIn(acct).Get(name); ok {
		iamErrorXML(w, "EntityAlreadyExists", fmt.Sprintf("Instance Profile %s already exists.", name), http.StatusConflict)
		return
	}
	path := r.FormValue("Path")
	if path == "" {
		path = "/"
	}
	ip := IAMInstanceProfile{
		InstanceProfileName: name,
		InstanceProfileId:   "AIPA" + strings.ToUpper(sim.NewUUID()[:16]),
		Arn:                 fmt.Sprintf("arn:aws:iam::%s:instance-profile%s%s", acct, path, name),
		Path:                path,
		CreateDate:          time.Now().UTC().Format(time.RFC3339),
	}
	iamInstanceProfilesIn(acct).Put(name, ip)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreateInstanceProfileResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <CreateInstanceProfileResult><InstanceProfile>%s</InstanceProfile></CreateInstanceProfileResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</CreateInstanceProfileResponse>`, iamInstanceProfileXML(acct, ip), sim.NewUUID())
}

func handleIAMGetInstanceProfile(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	name := r.FormValue("InstanceProfileName")
	ip, ok := iamInstanceProfilesIn(acct).Get(name)
	if !ok {
		iamErrorXML(w, "NoSuchEntity", fmt.Sprintf("Instance Profile %s was not found.", name), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetInstanceProfileResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <GetInstanceProfileResult><InstanceProfile>%s</InstanceProfile></GetInstanceProfileResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</GetInstanceProfileResponse>`, iamInstanceProfileXML(acct, ip), sim.NewUUID())
}

func handleIAMDeleteInstanceProfile(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	name := r.FormValue("InstanceProfileName")
	ip, ok := iamInstanceProfilesIn(acct).Get(name)
	if !ok {
		iamErrorXML(w, "NoSuchEntity", fmt.Sprintf("Instance Profile %s was not found.", name), http.StatusNotFound)
		return
	}
	// IAM refuses to delete an instance profile that still holds a role.
	if ip.RoleName != "" {
		iamErrorXML(w, "DeleteConflict", "Cannot delete entity, must remove roles from instance profile first.", http.StatusConflict)
		return
	}
	iamInstanceProfilesIn(acct).Delete(name)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DeleteInstanceProfileResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</DeleteInstanceProfileResponse>`, sim.NewUUID())
}

func handleIAMListInstanceProfiles(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	profiles := iamInstanceProfilesIn(acct).List()

	page, next, pageOK := awsKeyPage(w, iamBadToken, profiles, func(it IAMInstanceProfile) string { return it.InstanceProfileName }, r.FormValue("Marker"), atoiDefault(r.FormValue("MaxItems"), 0), 0)
	if !pageOK {
		return
	}

	var members strings.Builder
	for _, ip := range page {
		fmt.Fprint(&members, "<member>", iamInstanceProfileXML(acct, ip), "</member>")
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ListInstanceProfilesResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ListInstanceProfilesResult><InstanceProfiles>%s</InstanceProfiles><IsTruncated>%t</IsTruncated>%s</ListInstanceProfilesResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</ListInstanceProfilesResponse>`, members.String(), next != "", iamMarkerXML(next), sim.NewUUID())
}

func handleIAMAddRoleToInstanceProfile(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	ipName := r.FormValue("InstanceProfileName")
	roleName := r.FormValue("RoleName")
	ip, ok := iamInstanceProfilesIn(acct).Get(ipName)
	if !ok {
		iamErrorXML(w, "NoSuchEntity", fmt.Sprintf("Instance Profile %s was not found.", ipName), http.StatusNotFound)
		return
	}
	if _, ok := iamRolesIn(acct).Get(roleName); !ok {
		iamErrorXML(w, "NoSuchEntity", fmt.Sprintf("Role %s was not found.", roleName), http.StatusNotFound)
		return
	}
	if ip.RoleName != "" && ip.RoleName != roleName {
		iamErrorXML(w, "LimitExceeded",
			fmt.Sprintf("Cannot exceed quota for InstanceSessionsPerInstanceProfile: 1. Instance profile %s already holds role %s.", ipName, ip.RoleName),
			http.StatusConflict)
		return
	}
	ip.RoleName = roleName
	iamInstanceProfilesIn(acct).Put(ipName, ip)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<AddRoleToInstanceProfileResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</AddRoleToInstanceProfileResponse>`, sim.NewUUID())
}

func handleIAMRemoveRoleFromInstanceProfile(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	ipName := r.FormValue("InstanceProfileName")
	ip, ok := iamInstanceProfilesIn(acct).Get(ipName)
	if !ok {
		iamErrorXML(w, "NoSuchEntity", fmt.Sprintf("Instance Profile %s was not found.", ipName), http.StatusNotFound)
		return
	}
	ip.RoleName = ""
	iamInstanceProfilesIn(acct).Put(ipName, ip)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<RemoveRoleFromInstanceProfileResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</RemoveRoleFromInstanceProfileResponse>`, sim.NewUUID())
}
