package main

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
)

// A new general purpose bucket starts with Object Ownership set to Bucket
// owner enforced, which disables ACLs, and with every S3 Block Public Access
// setting on (CreateBucket in the Smithy model, s3-about-object-ownership,
// s3-access-control-block-public-access). CreateBucket's
// x-amz-object-ownership header picks another Object Ownership setting.

const s3DefaultObjectOwnership = "BucketOwnerEnforced"

// s3ApplyNewBucketDefaults stores the Object Ownership and Block Public Access
// settings a bucket CreateBucket just made starts with.
func s3ApplyNewBucketDefaults(bucket, ownership string) {
	s3PutBucketConfig(bucket, "ownershipControls",
		[]byte(`<OwnershipControls xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Rule><ObjectOwnership>`+ownership+`</ObjectOwnership></Rule></OwnershipControls>`))
	s3PutBucketConfig(bucket, "publicAccessBlock",
		[]byte(`<PublicAccessBlockConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`+
			`<BlockPublicAcls>true</BlockPublicAcls><IgnorePublicAcls>true</IgnorePublicAcls>`+
			`<BlockPublicPolicy>true</BlockPublicPolicy><RestrictPublicBuckets>true</RestrictPublicBuckets>`+
			`</PublicAccessBlockConfiguration>`))
}

// s3OwnerOnlyACL reports whether an access control policy grants nothing but
// the bucket owner's full control: the bucket-owner-full-control canned ACL
// or one of its equivalent forms, the only ACL a bucket whose ACLs Bucket
// owner enforced disabled accepts, and the one its ACL reads show
// (s3-about-object-ownership, s3-object-ownership-error-responses).
func s3OwnerOnlyACL(acl []byte) bool {
	return s3SameACLGrants(acl, nil)
}

// s3ACLIsPublic reports whether an access control policy grants anything to
// the AllUsers or AuthenticatedUsers group, which is what makes an ACL public
// (s3-access-control-block-public-access).
func s3ACLIsPublic(acl []byte) bool {
	for _, group := range []string{s3AllUsersGroup, s3AuthenticatedUsersGroup} {
		for _, permission := range []string{"READ", "WRITE", "READ_ACP", "WRITE_ACP"} {
			if s3ACLGrants(acl, group, permission) {
				return true
			}
		}
	}
	return false
}

// s3ACLWriteRefused answers the refusal of a request that sets acl on bucket
// or on an object in it, and reports whether it did: with ACLs disabled, any
// ACL but the bucket owner's full control fails with
// AccessControlListNotSupported, and BlockPublicAcls fails a public one.
func s3ACLWriteRefused(w http.ResponseWriter, r *http.Request, bucket string, acl []byte) bool {
	resource := strings.TrimPrefix(r.URL.Path, "/")
	if s3BucketOwnerEnforced(bucket) && !s3OwnerOnlyACL(acl) {
		S3ErrorXML(w, "AccessControlListNotSupported", "The bucket does not allow ACLs",
			resource, sim.RequestID(r.Context()), http.StatusBadRequest)
		return true
	}
	if s3BucketPublicAccessBlockOf(bucket).BlockPublicAcls && s3ACLIsPublic(acl) {
		S3ErrorXML(w, "AccessDenied", "Access Denied", resource, sim.RequestID(r.Context()), http.StatusForbidden)
		return true
	}
	return false
}

// s3InvalidBucketACLWithOwnership answers a CreateBucket or
// PutBucketOwnershipControls that would set Bucket owner enforced over a
// bucket ACL granting anyone but the owner (s3-object-ownership-error-responses).
func s3InvalidBucketACLWithOwnership(w http.ResponseWriter, r *http.Request, bucket string) {
	S3ErrorXML(w, "InvalidBucketAclWithObjectOwnership", "Bucket cannot have ACLs set with ObjectOwnership's BucketOwnerEnforced setting",
		bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
}

// s3WriteRequestACL is the ACL an object write's x-amz-acl or x-amz-grant-*
// headers set, nil when they set none, after the bucket's Object Ownership
// and Block Public Access settings allowed it.
func s3WriteRequestACL(w http.ResponseWriter, r *http.Request, bucket string) ([]byte, bool) {
	if r.Header.Get("x-amz-acl") == "" && len(s3HeaderGrants(r)) == 0 {
		return nil, true
	}
	acl, ok := s3RequestACL(w, r, nil)
	if !ok || s3ACLWriteRefused(w, r, bucket, acl) {
		return nil, false
	}
	return acl, true
}

// s3PublicPolicyKeys are the condition keys that, set to fixed values, keep a
// statement granting to everyone from being public
// (s3-access-control-block-public-access, "The meaning of public").
var s3PublicPolicyKeys = map[string]bool{
	"aws:principalorgid":        true,
	"aws:principalarn":          true,
	"aws:principalaccount":      true,
	"aws:sourceip":              true,
	"aws:sourcearn":             true,
	"aws:sourcevpc":             true,
	"aws:sourcevpce":            true,
	"aws:sourceowner":           true,
	"aws:sourceaccount":         true,
	"aws:userid":                true,
	"s3:dataaccesspointarn":     true,
	"s3:dataaccesspointaccount": true,
}

// s3PolicyIsPublic reports whether a bucket or access point policy is public:
// S3 assumes it is, and calls it non-public only when every statement that
// allows names fixed principals, or confines a statement that allows
// everyone to fixed values of one of s3PublicPolicyKeys.
func s3PolicyIsPublic(policy string) bool {
	return s3PolicyIsPublicAt(policy, false)
}

// s3AccessPointPolicyIsPublic applies the access point rules: one with a VPC
// network origin is never public
// (s3-access-control-block-public-access, "Access points").
func s3AccessPointPolicyIsPublic(ap S3AccessPoint) bool {
	return ap.VPCID == "" && s3PolicyIsPublicAt(ap.Policy, true)
}

// s3AccessPointBlock is the Block Public Access configuration a request
// through an access point meets: the most restrictive of the access point's,
// its bucket's when the same account owns both, and its account's.
func s3AccessPointBlock(ap S3AccessPoint) s3PublicAccessBlock {
	block := ap.publicAccessBlock().mostRestrictive(s3AccountPublicAccessBlockOf(ap.AccountID))
	if ap.BucketAcctID == "" || ap.BucketAcctID == ap.AccountID {
		block = block.mostRestrictive(s3BucketPublicAccessBlockOf(ap.Bucket))
	}
	return block
}

func (ap S3AccessPoint) publicAccessBlock() s3PublicAccessBlock {
	if ap.PublicAccessBlock == nil {
		return s3PublicAccessBlock{true, true, true, true}
	}
	return *ap.PublicAccessBlock
}

// s3PolicyIsPublicAt evaluates a bucket policy or, with accessPoint, an access
// point policy, where a wildcard s3:DataAccessPointArn no longer keeps a
// statement non-public.
func s3PolicyIsPublicAt(policy string, accessPoint bool) bool {
	if policy == "" {
		return false
	}
	var doc struct {
		Statement json.RawMessage `json:"Statement"`
	}
	if json.Unmarshal([]byte(policy), &doc) != nil {
		return false
	}
	var statements []map[string]json.RawMessage
	if json.Unmarshal(doc.Statement, &statements) != nil {
		var one map[string]json.RawMessage
		if json.Unmarshal(doc.Statement, &one) != nil {
			return false
		}
		statements = []map[string]json.RawMessage{one}
	}
	for _, statement := range statements {
		var effect string
		_ = json.Unmarshal(statement["Effect"], &effect)
		if effect != "Allow" {
			continue
		}
		if _, ok := statement["NotPrincipal"]; ok || s3PrincipalIsPublic(statement["Principal"]) {
			if !s3ConditionFixesAccess(statement["Condition"], accessPoint) {
				return true
			}
		}
	}
	return false
}

// s3PrincipalIsPublic reports whether a statement's Principal reaches
// everyone: "*", or an AWS principal that is "*" or carries a wildcard.
func s3PrincipalIsPublic(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var everyone string
	if json.Unmarshal(raw, &everyone) == nil {
		return everyone == "*"
	}
	var principals map[string]json.RawMessage
	if json.Unmarshal(raw, &principals) != nil {
		return true
	}
	for kind, value := range principals {
		for _, name := range s3StringOrList(value) {
			if !s3FixedPolicyValue(name) || (kind == "AWS" && name == "*") {
				return true
			}
		}
	}
	return false
}

// s3ConditionFixesAccess reports whether a Condition block confines a
// statement to fixed values of a key that makes it non-public, through an
// operator that matches the key rather than its absence or its negation.
func s3ConditionFixesAccess(raw json.RawMessage, accessPoint bool) bool {
	var condition map[string]map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &condition) != nil {
		return false
	}
	for operator, keys := range condition {
		bare := operator
		if _, after, found := strings.Cut(operator, ":"); found {
			bare = after
		}
		bare = strings.TrimSuffix(bare, "IfExists")
		if strings.Contains(bare, "Not") || bare == "Null" {
			continue
		}
		for key, value := range keys {
			name := strings.ToLower(key)
			if !s3PublicPolicyKeys[name] {
				continue
			}
			values := s3StringOrList(value)
			if len(values) > 0 && s3FixedConditionValues(name, values, accessPoint) {
				return true
			}
		}
	}
	return false
}

func s3FixedConditionValues(key string, values []string, accessPoint bool) bool {
	for _, value := range values {
		switch key {
		case "aws:sourceip":
			prefix, err := netip.ParsePrefix(value)
			if err != nil {
				addr, addrErr := netip.ParseAddr(value)
				if addrErr != nil {
					return false
				}
				prefix = netip.PrefixFrom(addr, addr.BitLen())
			}
			if prefix.Addr().Is4() && prefix.Bits() < 8 || prefix.Addr().Is6() && prefix.Bits() < 32 {
				return false
			}
		case "s3:dataaccesspointarn":
			if accessPoint && !s3FixedPolicyValue(value) {
				return false
			}
			// In a bucket policy an access point name may be a wildcard while
			// the account is fixed.
			parts := strings.SplitN(value, ":", 6)
			if len(parts) != 6 || !s3FixedPolicyValue(strings.Join(parts[:5], ":")) {
				return false
			}
		default:
			if !s3FixedPolicyValue(value) {
				return false
			}
		}
	}
	return true
}

// s3FixedPolicyValue reports whether a policy value names one thing: no
// wildcard and no policy variable.
func s3FixedPolicyValue(value string) bool {
	return !strings.ContainsAny(value, "*?") && !strings.Contains(value, "${")
}

func s3StringOrList(raw json.RawMessage) []string {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return []string{one}
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		return many
	}
	return nil
}
