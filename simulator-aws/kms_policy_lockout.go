package main

import "net/http"

// kmsLockoutMessage is the refusal of a key policy that fails the policy
// lockout safety check.
const kmsLockoutMessage = "The new key policy will not allow you to update the key policy in the future."

// kmsPolicyLocksOutCaller runs the policy lockout safety check
// (kms-key-policy-default.md.gz): it reports whether policyJSON, as the key
// policy of keyArn, would leave the principal making r unable to call
// PutKeyPolicy on the key. A request no IAM identity signed has no principal
// to lock out.
func kmsPolicyLocksOutCaller(r *http.Request, keyArn, policyJSON string) bool {
	akid := iamAccessKeyIDFromRequest(r)
	caller, ok := iamCallerForAccessKey(akid)
	if !ok {
		return false
	}
	doc, err := parseIAMPolicy(policyJSON)
	if err != nil {
		return false
	}
	const action = "kms:PutKeyPolicy"
	docs := []iamPolicyDoc{doc}
	ctx := iamRequestConditionContext(r, akid, caller.Arn, caller.UserName, action)
	keyDecision, _, direct := iamEvalResourceDecision(docs, action, keyArn, caller.Arn, caller.EntityArn, ctx)
	switch {
	case keyDecision == "explicitDeny":
		return true
	case keyDecision == "allowed" && direct:
		return false
	case keyDecision != "allowed" && !iamResourcePolicyAdmitsAccount(docs, action, keyArn, caller.Arn, ctx):
		return true
	}
	identity, _ := iamEvalDecision(caller.Identity, action, keyArn, ctx)
	if identity == "explicitDeny" {
		return true
	}
	return keyDecision != "allowed" && identity != "allowed" && !caller.Unrestricted
}
