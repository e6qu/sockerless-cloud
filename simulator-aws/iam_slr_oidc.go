package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// Unlike AWS, CreateServiceLinkedRole accepts any service principal, and a
// deletion task ends at once rather than passing through IN_PROGRESS.

type IAMServiceLinkedRole struct {
	RoleName                 string
	RoleId                   string
	Arn                      string
	Path                     string
	AssumeRolePolicyDocument string
	CreateDate               string
	ServicePrincipal         string
	Description              string
}

type IAMOIDCProvider struct {
	Arn            string
	URL            string
	ClientIDList   []string
	ThumbprintList []string
	CreateDate     string
	Tags           map[string]string
}

// IAMSLRDeletionTask is a DeleteServiceLinkedRole task: FAILED, with the
// linked service's usage of the role, when the service still uses it.
type IAMSLRDeletionTask struct {
	Status string
	Reason string
	Usage  []IAMRoleUsage
}

type IAMRoleUsage struct {
	Region    string
	Resources []string
}

var (
	iamSLRs          sim.Store[IAMServiceLinkedRole]
	iamOIDCProviders sim.Store[IAMOIDCProvider]
	iamSLRDeletions  sim.Store[IAMSLRDeletionTask]
)

// iamSLRUsage holds, per linked service, what still uses that service's role
// in an account; DeleteServiceLinkedRole fails while it reports any usage.
var iamSLRUsage = map[string]func(account string) (reason string, usage []IAMRoleUsage){}

func registerIAMSLRandOIDC(r *AWSQueryRouter, srv *sim.Server) {
	iamSLRs = sim.MakeStore[IAMServiceLinkedRole](srv.DB(), "iam_slrs")
	iamOIDCProviders = sim.MakeStore[IAMOIDCProvider](srv.DB(), "iam_oidc_providers")
	iamSLRDeletions = sim.MakeStore[IAMSLRDeletionTask](srv.DB(), "iam_service_linked_role_deletion_tasks")

	r.Register("CreateServiceLinkedRole", handleIAMCreateServiceLinkedRole)
	r.Register("DeleteServiceLinkedRole", handleIAMDeleteServiceLinkedRole)
	r.Register("GetServiceLinkedRoleDeletionStatus", handleIAMGetSLRDeletionStatus)
	r.Register("CreateOpenIDConnectProvider", handleIAMCreateOIDCProvider)
	r.Register("GetOpenIDConnectProvider", handleIAMGetOIDCProvider)
	r.Register("TagOpenIDConnectProvider", handleIAMTagOIDCProvider)
	r.Register("UntagOpenIDConnectProvider", handleIAMUntagOIDCProvider)
	r.Register("UpdateOpenIDConnectProviderThumbprint", handleIAMUpdateOIDCThumbprint)
	r.Register("AddClientIDToOpenIDConnectProvider", handleIAMAddOIDCClientID)
	r.Register("RemoveClientIDFromOpenIDConnectProvider", handleIAMRemoveOIDCClientID)
	r.Register("DeleteOpenIDConnectProvider", handleIAMDeleteOIDCProvider)
	r.Register("ListOpenIDConnectProviders", handleIAMListOIDCProviders)
}

func iamSLRName(servicePrincipal, customSuffix string) string {
	// AWSServiceRoleFor<Service>, with the suffix from a known-principal table
	// (cloudfront.amazonaws.com → CloudFrontLogger) and otherwise the principal's
	// leading label in PascalCase. AWS uses a service-specific suffix for every
	// service.
	known := map[string]string{
		"cloudfront.amazonaws.com":                  "CloudFrontLogger",
		"amplify.amazonaws.com":                     "Amplify",
		"elasticbeanstalk.amazonaws.com":            "ElasticBeanstalk",
		"ecs.amazonaws.com":                         "ECS",
		"eks.amazonaws.com":                         "EKS",
		"rds.amazonaws.com":                         "RDS",
		"replication.ecr.amazonaws.com":             "ECRReplication",
		"globalaccelerator.amazonaws.com":           "GlobalAccelerator",
		"appsync.amazonaws.com":                     "AppSync",
		"ssm.amazonaws.com":                         "AmazonSSM",
		"kinesisreplication.dynamodb.amazonaws.com": "DynamoDBKinesisDataStreamsReplication",
		"apigateway.amazonaws.com":                  "APIGateway",
	}
	suffix := known[servicePrincipal]
	if suffix == "" {
		// SplitN can yield an empty first element (".foo"); title-case rune-aware so a
		// multibyte first rune is not split.
		parts := strings.SplitN(servicePrincipal, ".", 2)
		if parts[0] != "" {
			rs := []rune(parts[0])
			suffix = strings.ToUpper(string(rs[0])) + string(rs[1:])
		}
	}
	name := "AWSServiceRoleFor" + suffix
	if customSuffix != "" {
		name += "_" + customSuffix
	}
	return name
}

// iamPutServiceLinkedRole records a service-linked role and the IAMRole shadow
// that GetRole reads, and returns it. A service that creates its own role on a
// caller's behalf — Application Auto Scaling does, when a register carries no
// RoleARN — goes through here, so the role it names is one this account's IAM
// actually holds rather than an ARN assembled for the response.
func iamPutServiceLinkedRole(acct string, name, servicePrincipal, description string) IAMServiceLinkedRole {
	role := IAMServiceLinkedRole{
		RoleName:                 name,
		RoleId:                   iamRandomID("AROA", 16),
		Arn:                      iamSLRARN(acct, name, servicePrincipal),
		Path:                     iamSLRPath(servicePrincipal),
		AssumeRolePolicyDocument: iamSLRAssumeDoc(servicePrincipal),
		CreateDate:               time.Now().UTC().Format(time.RFC3339),
		ServicePrincipal:         servicePrincipal,
		Description:              description,
	}
	iamSLRsIn(acct).Put(name, role)
	if policyARN, ok := iamServiceLinkedRolePolicies[servicePrincipal]; ok {
		arn := policyARN()
		iamAttachedPoliciesIn(acct).Put(name+"/"+arn, IAMAttachedPolicy{RoleName: name, PolicyArn: arn, PolicyName: arn[strings.LastIndex(arn, "/")+1:]})
	}
	// AWS exposes a service-linked role through GetRole too, so keep an IAMRole shadow in the role store.
	iamRolesIn(acct).Put(name, IAMRole{
		RoleName:                 role.RoleName,
		RoleId:                   role.RoleId,
		Arn:                      role.Arn,
		Path:                     role.Path,
		AssumeRolePolicyDocument: role.AssumeRolePolicyDocument,
		CreateDate:               role.CreateDate,
		Description:              role.Description,
	})
	return role
}

// iamEnsureServiceLinkedRole returns the ARN of the service-linked role for a
// principal, creating it if this account does not hold it yet — which is what
// the services that use one do on the caller's behalf.
func iamEnsureServiceLinkedRole(acct string, servicePrincipal, description string) string {
	name := iamSLRName(servicePrincipal, "")
	if existing, ok := iamSLRsIn(acct).Get(name); ok {
		return existing.Arn
	}
	return iamPutServiceLinkedRole(acct, name, servicePrincipal, description).Arn
}

func iamRandomID(prefix string, n int) string {
	buf := make([]byte, n/2)
	_, _ = rand.Read(buf)
	return prefix + strings.ToUpper(hex.EncodeToString(buf))
}

func iamSLRPath(servicePrincipal string) string {
	return "/aws-service-role/" + servicePrincipal + "/"
}

func iamSLRARN(acct string, name, servicePrincipal string) string {
	return awsARNOf("iam", "", acct, fmt.Sprintf("role%s%s", iamSLRPath(servicePrincipal), name))
}

func iamSLRAssumeDoc(servicePrincipal string) string {
	return `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"` + servicePrincipal + `"},"Action":"sts:AssumeRole"}]}`
}

func handleIAMCreateServiceLinkedRole(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	sp := r.FormValue("AWSServiceName")
	if sp == "" {
		iamErrorXML(w, "InvalidInput", "AWSServiceName is required", http.StatusBadRequest)
		return
	}
	customSuffix := r.FormValue("CustomSuffix")
	description := r.FormValue("Description")
	name := iamSLRName(sp, customSuffix)
	if _, exists := iamSLRsIn(acct).Get(name); exists {
		iamErrorXML(w, "InvalidInput", "Service role name "+name+" has been taken in this account, please try a different suffix.", http.StatusBadRequest)
		return
	}
	role := iamPutServiceLinkedRole(acct, name, sp, description)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreateServiceLinkedRoleResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <CreateServiceLinkedRoleResult>
    <Role>
      <Path>%s</Path>
      <RoleName>%s</RoleName>
      <RoleId>%s</RoleId>
      <Arn>%s</Arn>
      <CreateDate>%s</CreateDate>
      <AssumeRolePolicyDocument>%s</AssumeRolePolicyDocument>
      <Description>%s</Description>
    </Role>
  </CreateServiceLinkedRoleResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</CreateServiceLinkedRoleResponse>`,
		role.Path, role.RoleName, role.RoleId, role.Arn, role.CreateDate,
		iamEncodePolicyDocument(role.AssumeRolePolicyDocument), html.EscapeString(role.Description), sim.NewUUID())
}

func handleIAMDeleteServiceLinkedRole(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	name := r.FormValue("RoleName")
	role, ok := iamSLRsIn(acct).Get(name)
	if !ok {
		iamErrorXML(w, "NoSuchEntity", "Service-linked role "+name+" not found.", http.StatusNotFound)
		return
	}
	task := IAMSLRDeletionTask{Status: "SUCCEEDED"}
	if inUse := iamSLRUsage[role.ServicePrincipal]; inUse != nil {
		if reason, usage := inUse(acct); reason != "" {
			task = IAMSLRDeletionTask{Status: "FAILED", Reason: reason, Usage: usage}
		}
	}
	if task.Status == "SUCCEEDED" {
		iamSLRsIn(acct).Delete(name)
		iamRolesIn(acct).Delete(name) // remove the shadow record
		if policyARN, ok := iamServiceLinkedRolePolicies[role.ServicePrincipal]; ok {
			iamAttachedPoliciesIn(acct).Delete(name + "/" + policyARN())
		}
	}
	taskID := iamRandomID("task_", 16)
	iamSLRDeletions.Put(taskID, task)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DeleteServiceLinkedRoleResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <DeleteServiceLinkedRoleResult><DeletionTaskId>%s</DeletionTaskId></DeleteServiceLinkedRoleResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</DeleteServiceLinkedRoleResponse>`, taskID, sim.NewUUID())
}

func handleIAMGetSLRDeletionStatus(w http.ResponseWriter, r *http.Request) {
	taskID := r.FormValue("DeletionTaskId")
	task, ok := iamSLRDeletions.Get(taskID)
	if !ok {
		iamErrorXML(w, "NoSuchEntity", "Deletion task "+taskID+" was not found.", http.StatusNotFound)
		return
	}
	var reason strings.Builder
	if task.Status == "FAILED" {
		fmt.Fprintf(&reason, "<Reason><Reason>%s</Reason><RoleUsageList>", html.EscapeString(task.Reason))
		for _, usage := range task.Usage {
			fmt.Fprintf(&reason, "<member><Region>%s</Region><Resources>", html.EscapeString(usage.Region))
			for _, resource := range usage.Resources {
				fmt.Fprintf(&reason, "<member>%s</member>", html.EscapeString(resource))
			}
			reason.WriteString("</Resources></member>")
		}
		reason.WriteString("</RoleUsageList></Reason>")
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetServiceLinkedRoleDeletionStatusResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <GetServiceLinkedRoleDeletionStatusResult><Status>%s</Status>%s</GetServiceLinkedRoleDeletionStatusResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</GetServiceLinkedRoleDeletionStatusResponse>`, task.Status, reason.String(), sim.NewUUID())
}

func iamOIDCArn(acct string, providerURL string) string {
	// Real format: arn:aws:iam::<account>:oidc-provider/<url-without-scheme>
	u := strings.TrimPrefix(strings.TrimPrefix(providerURL, "https://"), "http://")
	return awsARNOf("iam", "", acct, fmt.Sprintf("oidc-provider/%s", u))
}

func iamReadList(r *http.Request, key string) []string {
	// AWS Query Protocol encodes lists as Key.member.1=foo&Key.member.2=bar.
	values := []string{}
	for i := 1; ; i++ {
		v := r.FormValue(fmt.Sprintf("%s.member.%d", key, i))
		if v == "" {
			break
		}
		values = append(values, v)
	}
	return values
}

func handleIAMCreateOIDCProvider(w http.ResponseWriter, r *http.Request) {
	acct := iamRequestAccount(r)
	providerURL := r.FormValue("Url")
	if providerURL == "" {
		iamErrorXML(w, "InvalidInput", "Url is required", http.StatusBadRequest)
		return
	}
	clientIDs := iamReadList(r, "ClientIDList")
	thumbprints := iamReadList(r, "ThumbprintList")
	if len(thumbprints) == 0 {
		iamErrorXML(w, "InvalidInput", "ThumbprintList is required", http.StatusBadRequest)
		return
	}
	arn := iamOIDCArn(acct, providerURL)
	if _, exists := iamOIDCProviders.Get(arn); exists {
		iamErrorXML(w, "EntityAlreadyExists", "Provider for "+providerURL+" already exists", http.StatusConflict)
		return
	}
	tags := map[string]string{}
	for i := 1; ; i++ {
		k := r.FormValue(fmt.Sprintf("Tags.member.%d.Key", i))
		if k == "" {
			break
		}
		tags[k] = r.FormValue(fmt.Sprintf("Tags.member.%d.Value", i))
	}
	provider := IAMOIDCProvider{
		Arn:            arn,
		URL:            providerURL,
		ClientIDList:   clientIDs,
		ThumbprintList: thumbprints,
		CreateDate:     time.Now().UTC().Format(time.RFC3339),
		Tags:           tags,
	}
	iamOIDCProviders.Put(arn, provider)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreateOpenIDConnectProviderResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <CreateOpenIDConnectProviderResult>
    <OpenIDConnectProviderArn>%s</OpenIDConnectProviderArn>
  </CreateOpenIDConnectProviderResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</CreateOpenIDConnectProviderResponse>`, arn, sim.NewUUID())
}

func iamOIDCMembers(values []string, elemName string) string {
	var b strings.Builder
	for _, v := range values {
		b.WriteString("<member>")
		b.WriteString(html.EscapeString(v))
		b.WriteString("</member>")
	}
	_ = elemName
	return b.String()
}

func handleIAMGetOIDCProvider(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("OpenIDConnectProviderArn")
	provider, ok := iamOIDCProviders.Get(arn)
	if !ok {
		iamErrorXML(w, "NoSuchEntity", "OpenID Connect provider not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetOpenIDConnectProviderResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <GetOpenIDConnectProviderResult>
    <Url>%s</Url>
    <CreateDate>%s</CreateDate>
    <ClientIDList>%s</ClientIDList>
    <ThumbprintList>%s</ThumbprintList>
    %s
  </GetOpenIDConnectProviderResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</GetOpenIDConnectProviderResponse>`,
		provider.URL, provider.CreateDate,
		iamOIDCMembers(provider.ClientIDList, "member"),
		iamOIDCMembers(provider.ThumbprintList, "member"),
		iamMapTagsXML(provider.Tags),
		sim.NewUUID())
}

// iamMapTagsXML renders a map-backed tag set (OIDC providers store tags as a
// map) in deterministic key order as the IAM <Tags> member list.
func iamMapTagsXML(tags map[string]string) string {
	if len(tags) == 0 {
		return "<Tags/>"
	}
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("<Tags>")
	for _, k := range keys {
		fmt.Fprintf(&b, "<member><Key>%s</Key><Value>%s</Value></member>", xmlEscape(k), xmlEscape(tags[k]))
	}
	b.WriteString("</Tags>")
	return b.String()
}

func handleIAMTagOIDCProvider(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("OpenIDConnectProviderArn")
	if !iamOIDCProviders.Update(arn, func(p *IAMOIDCProvider) {
		if p.Tags == nil {
			p.Tags = map[string]string{}
		}
		for i := 1; ; i++ {
			k := r.FormValue(fmt.Sprintf("Tags.member.%d.Key", i))
			if k == "" {
				break
			}
			p.Tags[k] = r.FormValue(fmt.Sprintf("Tags.member.%d.Value", i))
		}
	}) {
		iamErrorXML(w, "NoSuchEntity", "OpenID Connect provider not found", http.StatusNotFound)
		return
	}
	iamEmptyResultXML(w, "TagOpenIDConnectProvider")
}

func handleIAMUntagOIDCProvider(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("OpenIDConnectProviderArn")
	if !iamOIDCProviders.Update(arn, func(p *IAMOIDCProvider) {
		for i := 1; ; i++ {
			k := r.FormValue(fmt.Sprintf("TagKeys.member.%d", i))
			if k == "" {
				break
			}
			delete(p.Tags, k)
		}
	}) {
		iamErrorXML(w, "NoSuchEntity", "OpenID Connect provider not found", http.StatusNotFound)
		return
	}
	iamEmptyResultXML(w, "UntagOpenIDConnectProvider")
}

func handleIAMUpdateOIDCThumbprint(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("OpenIDConnectProviderArn")
	thumbprints := iamReadList(r, "ThumbprintList")
	if !iamOIDCProviders.Update(arn, func(p *IAMOIDCProvider) {
		p.ThumbprintList = thumbprints
	}) {
		iamErrorXML(w, "NoSuchEntity", "OpenID Connect provider not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<UpdateOpenIDConnectProviderThumbprintResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</UpdateOpenIDConnectProviderThumbprintResponse>`, sim.NewUUID())
}

func handleIAMAddOIDCClientID(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("OpenIDConnectProviderArn")
	clientID := r.FormValue("ClientID")
	if !iamOIDCProviders.Update(arn, func(p *IAMOIDCProvider) {
		for _, c := range p.ClientIDList {
			if c == clientID {
				return
			}
		}
		p.ClientIDList = append(p.ClientIDList, clientID)
	}) {
		iamErrorXML(w, "NoSuchEntity", "OpenID Connect provider not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<AddClientIDToOpenIDConnectProviderResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</AddClientIDToOpenIDConnectProviderResponse>`, sim.NewUUID())
}

func handleIAMRemoveOIDCClientID(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("OpenIDConnectProviderArn")
	clientID := r.FormValue("ClientID")
	if !iamOIDCProviders.Update(arn, func(p *IAMOIDCProvider) {
		out := p.ClientIDList[:0]
		for _, c := range p.ClientIDList {
			if c != clientID {
				out = append(out, c)
			}
		}
		p.ClientIDList = out
	}) {
		iamErrorXML(w, "NoSuchEntity", "OpenID Connect provider not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<RemoveClientIDFromOpenIDConnectProviderResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</RemoveClientIDFromOpenIDConnectProviderResponse>`, sim.NewUUID())
}

func handleIAMDeleteOIDCProvider(w http.ResponseWriter, r *http.Request) {
	arn := r.FormValue("OpenIDConnectProviderArn")
	if _, ok := iamOIDCProviders.Get(arn); !ok {
		iamErrorXML(w, "NoSuchEntity", "OpenID Connect provider not found", http.StatusNotFound)
		return
	}
	iamOIDCProviders.Delete(arn)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DeleteOpenIDConnectProviderResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</DeleteOpenIDConnectProviderResponse>`, sim.NewUUID())
}

func handleIAMListOIDCProviders(w http.ResponseWriter, r *http.Request) {
	var b strings.Builder
	acct := iamRequestAccount(r)
	for _, p := range iamOIDCProviders.List() {
		if iamArnAccount(p.Arn) != acct {
			continue
		}
		b.WriteString("<member><Arn>")
		b.WriteString(html.EscapeString(p.Arn))
		b.WriteString("</Arn></member>")
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ListOpenIDConnectProvidersResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/">
  <ListOpenIDConnectProvidersResult>
    <OpenIDConnectProviderList>%s</OpenIDConnectProviderList>
  </ListOpenIDConnectProvidersResult>
  <ResponseMetadata><RequestId>%s</RequestId></ResponseMetadata>
</ListOpenIDConnectProvidersResponse>`, b.String(), sim.NewUUID())
}
