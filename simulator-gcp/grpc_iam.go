package main

import (
	"context"

	iampb "cloud.google.com/go/iam/apiv1/iampb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// grpcResourceIAM serves a gRPC service's GetIamPolicy and SetIamPolicy over
// the resource policy store the REST doors share, for the resources exists
// admits, and answers TestIamPermissions from it.
type grpcResourceIAM struct {
	exists   func(resource string) bool
	notFound func(resource string) error
}

func (g grpcResourceIAM) get(req *iampb.GetIamPolicyRequest) (*iampb.Policy, error) {
	resource := req.GetResource()
	if !g.exists(resource) {
		return nil, g.notFound(resource)
	}
	gcpIAMPolicyWrites.Lock()
	defer gcpIAMPolicyWrites.Unlock()
	store := gcpResourceIAMStore()
	policy, ok := store.Get(resource)
	if !ok {
		// Persist the default so its etag stays stable: SetIamPolicy validates
		// against the etag a read returned.
		policy = IAMPolicy{Bindings: []IAMBinding{}, Etag: gcpPolicyETag(), Version: 1}
		store.Put(resource, policy)
	}
	return smPolicyToProto(policy), nil
}

func (g grpcResourceIAM) set(req *iampb.SetIamPolicyRequest) (*iampb.Policy, error) {
	resource := req.GetResource()
	if !g.exists(resource) {
		return nil, g.notFound(resource)
	}
	policy := req.GetPolicy()
	if policy == nil {
		return nil, status.Error(codes.InvalidArgument, "policy is required")
	}
	gcpIAMPolicyWrites.Lock()
	defer gcpIAMPolicyWrites.Unlock()
	store := gcpResourceIAMStore()
	current, present := store.Get(resource)
	if reqEtag := string(policy.GetEtag()); reqEtag != "" && (!present || reqEtag != current.Etag) {
		return nil, status.Error(codes.Aborted, "There were concurrent policy changes. Please retry the whole read-modify-write with exponential backoff.")
	}
	stored := IAMPolicy{Bindings: smIamBindingsFromProto(policy.GetBindings()), Etag: gcpPolicyETag(), Version: 1}
	if v := policy.GetVersion(); v != 0 {
		stored.Version = int(v)
	}
	store.Put(resource, stored)
	return smPolicyToProto(stored), nil
}

// test answers which of the permissions the caller holds on the resource.
func (g grpcResourceIAM) test(ctx context.Context, req *iampb.TestIamPermissionsRequest) *iampb.TestIamPermissionsResponse {
	resource := req.GetResource()
	policy, _ := gcpResourceIAMStore().Get(resource)
	return &iampb.TestIamPermissionsResponse{
		Permissions: gcpAnswerTestIamPermissionsForContext(ctx, resource, policy, req.GetPermissions(), gcpIAMResourceNamed(resource))}
}
