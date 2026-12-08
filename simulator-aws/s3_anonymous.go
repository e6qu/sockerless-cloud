package main

import (
	"context"
	"encoding/xml"
	"html"
	"maps"
	"net/http"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
)

// Amazon S3 serves a request that carries no signature as the anonymous
// principal, and grants that principal only what a bucket grants everyone: a
// bucket policy statement whose principal is "*", or an ACL grant to the
// AllUsers group. S3 Block Public Access withdraws either grant, and Object
// Ownership's BucketOwnerEnforced setting disables ACLs.

const (
	s3AllUsersGroup           = "http://acs.amazonaws.com/groups/global/AllUsers"
	s3AuthenticatedUsersGroup = "http://acs.amazonaws.com/groups/global/AuthenticatedUsers"
	s3LogDeliveryGroup        = "http://acs.amazonaws.com/groups/s3/LogDelivery"
)

// s3AnonymousAccountOperations act on the caller's account, which an anonymous
// caller has none of, so no bucket can grant them.
var s3AnonymousAccountOperations = map[string]bool{
	"ListBuckets":          true,
	"CreateBucket":         true,
	"ListDirectoryBuckets": true,
}

// s3RefuseAnonymous answers AccessDenied for an anonymous request no bucket
// grant covers, and reports whether it did. A refused entry of a DeleteObjects
// request is carried to the handler, which reports it among the errors.
func s3RefuseAnonymous(w http.ResponseWriter, r *http.Request, op string, targets []iamAuthorizationTarget) (*http.Request, bool) {
	if s3AnonymousAccountOperations[op] {
		s3WriteAnonymousDeny(w, r)
		return r, true
	}
	var refused []s3ObjectIdentifier
	for _, target := range targets {
		if s3AnonymousAllowed(r, target) {
			continue
		}
		if target.entry != nil {
			refused = append(refused, *target.entry)
			continue
		}
		s3WriteAnonymousDeny(w, r)
		return r, true
	}
	if len(refused) > 0 {
		r = r.WithContext(context.WithValue(r.Context(), s3RefusedEntriesKey{}, refused))
	}
	return r, false
}

func s3WriteAnonymousDeny(w http.ResponseWriter, r *http.Request) {
	S3ErrorXML(w, "AccessDenied", "Access Denied",
		strings.TrimPrefix(r.URL.Path, "/"), sim.RequestID(r.Context()), http.StatusForbidden)
}

// s3AnonymousAllowed reports whether the bucket a target names grants the
// anonymous principal its action. A bucket that does not exist grants
// nothing and refuses nothing: S3 answers NoSuchBucket.
func s3AnonymousAllowed(r *http.Request, target iamAuthorizationTarget) bool {
	path, general := strings.CutPrefix(target.resource, "arn:aws:s3:::")
	if !general {
		return false
	}
	bucket, key, _ := strings.Cut(path, "/")
	if _, ok := s3Buckets_.Get(bucket); !ok {
		return true
	}
	block := s3BucketPublicAccessBlockOf(bucket)
	ctx := iamRequestConditionContext(r, "", "", "", target.action)
	for name, values := range target.context {
		ctx[name] = values
	}
	switch decision, _ := iamEvalDecisionForPrincipal(iamResourcePolicyDocsForARN(s3BucketARN(bucket)), target.action, target.resource, "anonymous", ctx); decision {
	case "explicitDeny":
		return false
	case "allowed":
		// RestrictPublicBuckets holds back only a public policy
		// (s3-access-control-block-public-access).
		policy, _, _, _ := getStoredBucketSubresource(bucket, "policy")
		if !block.RestrictPublicBuckets || !s3PolicyIsPublic(string(policy)) {
			return true
		}
	}
	if s3BucketOwnerEnforced(bucket) {
		return false
	}
	permission, onObject := s3ACLPermissionFor(target.action)
	if permission == "" {
		return false
	}
	var acl []byte
	if onObject {
		object, ok := s3Objects.Get(s3ObjectKey(bucket, key))
		if !ok {
			return false
		}
		acl = object.ACL
	} else {
		acl, _, _, _ = getStoredBucketSubresource(bucket, "acl")
	}
	if !block.IgnorePublicAcls && s3ACLGrants(acl, s3AllUsersGroup, permission) {
		return true
	}
	user, ok := s3ServiceCanonicalUser(r)
	return ok && s3ACLGrantsCanonicalUser(acl, user, permission)
}

// s3ServiceCanonicalUser is the canonical user an AWS service calling as its
// own principal acts as on a bucket that grants it access through an ACL.
func s3ServiceCanonicalUser(r *http.Request) (string, bool) {
	src := iamDeliverySource(r)
	if src == nil || !sim.InProcess(r) {
		return "", false
	}
	if src.Service == ecSnapshotService().Service {
		return ecS3CanonicalUser, true
	}
	return "", false
}

// s3ACLPermissionFor is the ACL permission that grants an action, and whether
// the object's ACL holds it rather than the bucket's, as the Amazon S3 User
// Guide maps ACL permissions to policy actions.
func s3ACLPermissionFor(action string) (string, bool) {
	switch strings.TrimPrefix(action, "s3:") {
	case "ListBucket", "ListBucketVersions", "ListBucketMultipartUploads":
		return "READ", false
	case "PutObject", "DeleteObject", "DeleteObjectVersion":
		return "WRITE", false
	case "GetBucketAcl":
		return "READ_ACP", false
	case "PutBucketAcl":
		return "WRITE_ACP", false
	case "GetObject", "GetObjectVersion", "GetObjectTorrent":
		return "READ", true
	case "GetObjectAcl", "GetObjectVersionAcl":
		return "READ_ACP", true
	case "PutObjectAcl", "PutObjectVersionAcl":
		return "WRITE_ACP", true
	}
	return "", false
}

type s3AccessControlPolicy struct {
	Grants []struct {
		Grantee struct {
			URI          string `xml:"URI"`
			ID           string `xml:"ID"`
			EmailAddress string `xml:"EmailAddress"`
		} `xml:"Grantee"`
		Permission string `xml:"Permission"`
	} `xml:"AccessControlList>Grant"`
}

// s3SameACLGrants reports whether two access control policies grant the same
// permissions to the same grantees, an object without a policy granting its
// owner FULL_CONTROL.
func s3SameACLGrants(a, b []byte) bool {
	grants := func(acl []byte) map[string]bool {
		set := map[string]bool{}
		if len(acl) == 0 {
			set["\x00"+awsAccountID()+"\x00\x00FULL_CONTROL"] = true
			return set
		}
		var policy s3AccessControlPolicy
		if xml.Unmarshal(acl, &policy) != nil {
			set[string(acl)] = true
			return set
		}
		for _, grant := range policy.Grants {
			set[grant.Grantee.URI+"\x00"+grant.Grantee.ID+"\x00"+grant.Grantee.EmailAddress+"\x00"+grant.Permission] = true
		}
		return set
	}
	return maps.Equal(grants(a), grants(b))
}

// s3ACLGrants reports whether an AccessControlPolicy grants a group a
// permission, directly or through FULL_CONTROL.
func s3ACLGrants(acl []byte, group, permission string) bool {
	if len(acl) == 0 {
		return false
	}
	var policy s3AccessControlPolicy
	if xml.Unmarshal(acl, &policy) != nil {
		return false
	}
	for _, grant := range policy.Grants {
		if grant.Grantee.URI == group && (grant.Permission == permission || grant.Permission == "FULL_CONTROL") {
			return true
		}
	}
	return false
}

// s3ACLGrantsCanonicalUser reports whether an AccessControlPolicy grants a
// canonical user a permission, directly or through FULL_CONTROL.
func s3ACLGrantsCanonicalUser(acl []byte, id, permission string) bool {
	if len(acl) == 0 {
		return false
	}
	var policy s3AccessControlPolicy
	if xml.Unmarshal(acl, &policy) != nil {
		return false
	}
	for _, grant := range policy.Grants {
		if grant.Grantee.ID == id && (grant.Permission == permission || grant.Permission == "FULL_CONTROL") {
			return true
		}
	}
	return false
}

func s3BucketPublicAccessBlockOf(bucket string) s3PublicAccessBlock {
	var block s3PublicAccessBlock
	if body, _, _, ok := getStoredBucketSubresource(bucket, "publicAccessBlock"); ok {
		_ = xml.Unmarshal(body, &block)
	}
	return block.mostRestrictive(s3AccountPublicAccessBlockOf(awsAccountID()))
}

func s3BucketOwnerEnforced(bucket string) bool {
	body, _, _, ok := getStoredBucketSubresource(bucket, "ownershipControls")
	return ok && s3OwnershipControlsEnforce(body)
}

// s3OwnershipControlsEnforce reports whether an OwnershipControls document
// sets Bucket owner enforced.
func s3OwnershipControlsEnforce(body []byte) bool {
	var controls struct {
		Rules []struct {
			ObjectOwnership string `xml:"ObjectOwnership"`
		} `xml:"Rule"`
	}
	if xml.Unmarshal(body, &controls) != nil {
		return false
	}
	for _, rule := range controls.Rules {
		if rule.ObjectOwnership == "BucketOwnerEnforced" {
			return true
		}
	}
	return false
}

// s3RequestACL is the AccessControlPolicy a PutBucketAcl or PutObjectAcl
// request sets: its body, or the policy its x-amz-acl canned ACL stands for.
// It answers InvalidArgument for a canned ACL S3 does not define.
func s3RequestACL(w http.ResponseWriter, r *http.Request, body []byte) ([]byte, bool) {
	canned := r.Header.Get("x-amz-acl")
	grants := s3HeaderGrants(r)
	if len(body) > 0 {
		return body, true
	}
	if len(grants) > 0 {
		if canned != "" {
			S3ErrorXML(w, "InvalidRequest", "", strings.TrimPrefix(r.URL.Path, "/"), sim.RequestID(r.Context()), http.StatusBadRequest)
			return nil, false
		}
		return s3GrantsPolicy(grants), true
	}
	if canned == "" {
		return body, true
	}
	policy, ok := s3CannedACLPolicy(canned)
	if !ok {
		S3ErrorXML(w, "InvalidArgument", "", strings.TrimPrefix(r.URL.Path, "/"), sim.RequestID(r.Context()), http.StatusBadRequest)
	}
	return policy, ok
}

// s3HeaderGrant is one grantee an x-amz-grant-* header names: kind is the
// header value's key (id, uri or emailAddress).
type s3HeaderGrant struct{ kind, value, permission string }

// The headers PutBucketAcl and PutObjectAcl take to grant each permission
// explicitly.
var s3GrantHeaders = []struct{ header, permission string }{
	{"x-amz-grant-full-control", "FULL_CONTROL"},
	{"x-amz-grant-read", "READ"},
	{"x-amz-grant-read-acp", "READ_ACP"},
	{"x-amz-grant-write", "WRITE"},
	{"x-amz-grant-write-acp", "WRITE_ACP"},
}

// s3HeaderGrants reads every grantee the x-amz-grant-* headers name, as
// comma-separated key="value" pairs.
func s3HeaderGrants(r *http.Request) []s3HeaderGrant {
	var grants []s3HeaderGrant
	for _, h := range s3GrantHeaders {
		for _, value := range r.Header.Values(h.header) {
			for _, item := range strings.Split(value, ",") {
				kind, grantee, ok := strings.Cut(strings.TrimSpace(item), "=")
				if !ok {
					continue
				}
				grants = append(grants, s3HeaderGrant{kind: strings.TrimSpace(kind), value: strings.Trim(strings.TrimSpace(grantee), `"`), permission: h.permission})
			}
		}
	}
	return grants
}

// s3GrantsPolicy is the AccessControlPolicy explicit grants set: the owner
// and the grantees the headers name, and nothing else.
func s3GrantsPolicy(grants []s3HeaderGrant) []byte {
	owner := awsAccountID()
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><AccessControlPolicy xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Owner><ID>` + owner + `</ID><DisplayName>simulator</DisplayName></Owner><AccessControlList>`)
	for _, g := range grants {
		var grantee string
		switch g.kind {
		case "id":
			grantee = `xsi:type="CanonicalUser"><ID>` + html.EscapeString(g.value) + `</ID>`
		case "uri":
			grantee = `xsi:type="Group"><URI>` + html.EscapeString(g.value) + `</URI>`
		case "emailAddress":
			grantee = `xsi:type="AmazonCustomerByEmail"><EmailAddress>` + html.EscapeString(g.value) + `</EmailAddress>`
		default:
			continue
		}
		b.WriteString(`<Grant><Grantee xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" ` + grantee + `</Grantee><Permission>` + g.permission + `</Permission></Grant>`)
	}
	b.WriteString(`</AccessControlList></AccessControlPolicy>`)
	return []byte(b.String())
}

// s3CannedACLPolicy is the AccessControlPolicy a canned ACL stands for, as
// the Amazon S3 User Guide's canned ACL table grants it; ok is false for a
// name S3 does not define.
func s3CannedACLPolicy(canned string) (policy []byte, ok bool) {
	type grant struct{ group, permission string }
	var grants []grant
	switch canned {
	case "private", "bucket-owner-read", "bucket-owner-full-control", "aws-exec-read":
	case "public-read":
		grants = []grant{{s3AllUsersGroup, "READ"}}
	case "public-read-write":
		grants = []grant{{s3AllUsersGroup, "READ"}, {s3AllUsersGroup, "WRITE"}}
	case "authenticated-read":
		grants = []grant{{s3AuthenticatedUsersGroup, "READ"}}
	case "log-delivery-write":
		grants = []grant{{s3LogDeliveryGroup, "WRITE"}, {s3LogDeliveryGroup, "READ_ACP"}}
	default:
		return nil, false
	}
	owner := awsAccountID()
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><AccessControlPolicy xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Owner><ID>` + owner + `</ID><DisplayName>simulator</DisplayName></Owner><AccessControlList>`)
	b.WriteString(`<Grant><Grantee xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="CanonicalUser"><ID>` + owner + `</ID><DisplayName>simulator</DisplayName></Grantee><Permission>FULL_CONTROL</Permission></Grant>`)
	for _, g := range grants {
		b.WriteString(`<Grant><Grantee xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="Group"><URI>` + g.group + `</URI></Grantee><Permission>` + g.permission + `</Permission></Grant>`)
	}
	b.WriteString(`</AccessControlList></AccessControlPolicy>`)
	return []byte(b.String()), true
}
