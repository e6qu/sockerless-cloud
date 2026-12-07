package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// AWS Systems Manager Patch Manager patch groups and patch reads, OpsMetadata
// and resource policies, over awsJson1.1 with epoch-second timestamps.
// Patch Manager fills patch states and patch-group state from the scans the SSM
// Agent on a managed node reports. The simulator's managed nodes run no patch
// scan, so these reads return the real shapes with no rows and zero counts.

// SSMPatchGroupRegistration ties a patch group to a baseline. Systems Manager
// keys a registration on (patch group, operating system), so a group registers
// with at most one baseline per operating system.
type SSMPatchGroupRegistration struct {
	PatchGroup      string `json:"PatchGroup"`
	OperatingSystem string `json:"OperatingSystem"`
	BaselineId      string `json:"BaselineId"`
}

// SSMOpsMetadata is an Application Manager OpsMetadata object: a blob of
// key/value metadata tied to a resource ID, addressed by an ARN.
type SSMOpsMetadata struct {
	ResourceId       string            `json:"ResourceId"`
	OpsMetadataArn   string            `json:"OpsMetadataArn"`
	Metadata         map[string]string `json:"Metadata"`
	CreationDate     float64           `json:"CreationDate"`
	LastModifiedDate float64           `json:"LastModifiedDate"`
	LastModifiedUser string            `json:"LastModifiedUser"`
}

// SSMResourcePolicy is a policy document attached to a Systems Manager resource
// ARN such as an OpsItemGroup, versioned by a PolicyId and PolicyHash pair for
// optimistic concurrency.
type SSMResourcePolicy struct {
	ResourceArn string `json:"ResourceArn"`
	PolicyId    string `json:"PolicyId"`
	PolicyHash  string `json:"PolicyHash"`
	Policy      string `json:"Policy"`
}

var (
	ssmPatchGroups sim.Store[SSMPatchGroupRegistration]
	ssmOpsMetadata sim.Store[SSMOpsMetadata]
	ssmResPolicies sim.Store[SSMResourcePolicy]
)

func ssmPatchGroupKey(os, group string) string { return os + "/" + group }

func registerSSMPatchOps(r *AWSRouter, srv *sim.Server) {
	ssmPatchGroups = sim.MakeStore[SSMPatchGroupRegistration](srv.DB(), "ssm_patch_groups")
	ssmOpsMetadata = sim.MakeStore[SSMOpsMetadata](srv.DB(), "ssm_ops_metadata")
	ssmResPolicies = sim.MakeStore[SSMResourcePolicy](srv.DB(), "ssm_resource_policies")

	for target, h := range map[string]http.HandlerFunc{
		"AmazonSSM.RegisterPatchBaselineForPatchGroup":       handleSSMRegisterPatchBaselineForPatchGroup,
		"AmazonSSM.DeregisterPatchBaselineForPatchGroup":     handleSSMDeregisterPatchBaselineForPatchGroup,
		"AmazonSSM.GetPatchBaselineForPatchGroup":            handleSSMGetPatchBaselineForPatchGroup,
		"AmazonSSM.DescribePatchGroups":                      handleSSMDescribePatchGroups,
		"AmazonSSM.DescribePatchGroupState":                  handleSSMDescribePatchGroupState,
		"AmazonSSM.DescribeAvailablePatches":                 handleSSMDescribeAvailablePatches,
		"AmazonSSM.DescribeEffectivePatchesForPatchBaseline": handleSSMDescribeEffectivePatchesForPatchBaseline,
		"AmazonSSM.DescribeInstancePatches":                  handleSSMDescribeInstancePatches,
		"AmazonSSM.DescribeInstancePatchStates":              handleSSMDescribeInstancePatchStates,
		"AmazonSSM.DescribeInstancePatchStatesForPatchGroup": handleSSMDescribeInstancePatchStatesForPatchGroup,
		"AmazonSSM.DescribePatchProperties":                  handleSSMDescribePatchProperties,
		"AmazonSSM.GetDeployablePatchSnapshotForInstance":    handleSSMGetDeployablePatchSnapshotForInstance,
		"AmazonSSM.CreateOpsMetadata":                        handleSSMCreateOpsMetadata,
		"AmazonSSM.GetOpsMetadata":                           handleSSMGetOpsMetadata,
		"AmazonSSM.UpdateOpsMetadata":                        handleSSMUpdateOpsMetadata,
		"AmazonSSM.DeleteOpsMetadata":                        handleSSMDeleteOpsMetadata,
		"AmazonSSM.ListOpsMetadata":                          handleSSMListOpsMetadata,
		"AmazonSSM.GetOpsSummary":                            handleSSMGetOpsSummary,
		"AmazonSSM.PutResourcePolicy":                        handleSSMPutResourcePolicy,
		"AmazonSSM.GetResourcePolicies":                      handleSSMGetResourcePolicies,
		"AmazonSSM.DeleteResourcePolicy":                     handleSSMDeleteResourcePolicy,
	} {
		r.Register(target, h)
	}
}

func handleSSMRegisterPatchBaselineForPatchGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BaselineId string `json:"BaselineId"`
		PatchGroup string `json:"PatchGroup"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.BaselineId == "" || req.PatchGroup == "" {
		AWSError(w, "ValidationException", "BaselineId and PatchGroup are required", http.StatusBadRequest)
		return
	}
	bl, ok := ssmPatchBaselines.Get(req.BaselineId)
	if !ok {
		AWSErrorf(w, "DoesNotExistException", http.StatusBadRequest,
			"Patch baseline %s doesn't exist.", req.BaselineId)
		return
	}
	key := ssmPatchGroupKey(bl.OperatingSystem, req.PatchGroup)
	if existing, ok := ssmPatchGroups.Get(key); ok && existing.BaselineId != req.BaselineId {
		AWSErrorf(w, "AlreadyExistsException", http.StatusBadRequest,
			"Patch group %s is already registered with patch baseline %s for operating system %s.",
			req.PatchGroup, existing.BaselineId, bl.OperatingSystem)
		return
	}
	ssmPatchGroups.Put(key, SSMPatchGroupRegistration{
		PatchGroup:      req.PatchGroup,
		OperatingSystem: bl.OperatingSystem,
		BaselineId:      req.BaselineId,
	})
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"BaselineId": req.BaselineId,
		"PatchGroup": req.PatchGroup,
	})
}

func handleSSMDeregisterPatchBaselineForPatchGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BaselineId string `json:"BaselineId"`
		PatchGroup string `json:"PatchGroup"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.BaselineId == "" || req.PatchGroup == "" {
		AWSError(w, "ValidationException", "BaselineId and PatchGroup are required", http.StatusBadRequest)
		return
	}
	// A group registers once per operating system, so remove every registration of it to this baseline.
	for _, reg := range ssmPatchGroups.List() {
		if reg.PatchGroup == req.PatchGroup && reg.BaselineId == req.BaselineId {
			ssmPatchGroups.Delete(ssmPatchGroupKey(reg.OperatingSystem, reg.PatchGroup))
		}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"BaselineId": req.BaselineId,
		"PatchGroup": req.PatchGroup,
	})
}

func handleSSMGetPatchBaselineForPatchGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PatchGroup      string `json:"PatchGroup"`
		OperatingSystem string `json:"OperatingSystem"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.PatchGroup == "" {
		AWSError(w, "ValidationException", "PatchGroup is required", http.StatusBadRequest)
		return
	}
	os := req.OperatingSystem
	if os == "" {
		os = "WINDOWS"
	}
	reg, ok := ssmPatchGroups.Get(ssmPatchGroupKey(os, req.PatchGroup))
	if !ok {
		AWSErrorf(w, "DoesNotExistException", http.StatusBadRequest,
			"No patch baseline is registered for patch group %s and operating system %s.", req.PatchGroup, os)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"BaselineId":      reg.BaselineId,
		"PatchGroup":      reg.PatchGroup,
		"OperatingSystem": reg.OperatingSystem,
	})
}

func handleSSMDescribePatchGroups(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MaxResults int    `json:"MaxResults"`
		NextToken  string `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	all := ssmPatchGroups.List()
	if all == nil {
		all = []SSMPatchGroupRegistration{}
	}
	page, next, pageOK := awsKeyPage(w, ssmBadToken, all, func(it SSMPatchGroupRegistration) string { return ssmPatchGroupKey(it.OperatingSystem, it.PatchGroup) }, req.NextToken, req.MaxResults, 50)
	if !pageOK {
		return
	}
	mappings := make([]map[string]any, 0, len(page))
	for _, reg := range page {
		entry := map[string]any{"PatchGroup": reg.PatchGroup}
		if bl, ok := ssmPatchBaselines.Get(reg.BaselineId); ok {
			def, _ := ssmDefaultBaselines.Get(bl.OperatingSystem)
			id := map[string]any{
				"BaselineId":      bl.BaselineId,
				"BaselineName":    bl.Name,
				"OperatingSystem": bl.OperatingSystem,
				"DefaultBaseline": def.BaselineId == bl.BaselineId,
			}
			if bl.Description != "" {
				id["BaselineDescription"] = bl.Description
			}
			entry["BaselineIdentity"] = id
		}
		mappings = append(mappings, entry)
	}
	resp := map[string]any{"Mappings": mappings}
	if next != "" {
		resp["NextToken"] = next
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

func handleSSMDescribePatchGroupState(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PatchGroup string `json:"PatchGroup"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.PatchGroup == "" {
		AWSError(w, "ValidationException", "PatchGroup is required", http.StatusBadRequest)
		return
	}
	// No managed node reports patch scans, so every count is zero.
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"Instances":                          0,
		"InstancesWithInstalledPatches":      0,
		"InstancesWithInstalledOtherPatches": 0,
		"InstancesWithMissingPatches":        0,
		"InstancesWithFailedPatches":         0,
		"InstancesWithNotApplicablePatches":  0,
	})
}

func handleSSMDescribeAvailablePatches(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MaxResults int    `json:"MaxResults"`
		NextToken  string `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	// Patch Manager lists vendor-published patches from the operating systems' patch
	// repositories; the simulator mirrors none, so the list is empty.
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"Patches": []map[string]any{},
	})
}

func handleSSMDescribeEffectivePatchesForPatchBaseline(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BaselineId string `json:"BaselineId"`
		MaxResults int    `json:"MaxResults"`
		NextToken  string `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.BaselineId == "" {
		AWSError(w, "ValidationException", "BaselineId is required", http.StatusBadRequest)
		return
	}
	if _, ok := ssmPatchBaselines.Get(req.BaselineId); !ok {
		AWSErrorf(w, "DoesNotExistException", http.StatusBadRequest,
			"Patch baseline %s doesn't exist.", req.BaselineId)
		return
	}
	// Patch Manager evaluates the baseline's approval rules against the vendor patch
	// catalog; with no catalog, the effective set is empty.
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"EffectivePatches": []map[string]any{},
	})
}

func handleSSMDescribeInstancePatches(w http.ResponseWriter, r *http.Request) {
	var req struct {
		InstanceId string `json:"InstanceId"`
		MaxResults int    `json:"MaxResults"`
		NextToken  string `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.InstanceId == "" {
		AWSError(w, "ValidationException", "InstanceId is required", http.StatusBadRequest)
		return
	}
	// No managed node reports patch scans, so a node has no patches.
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"Patches": []map[string]any{},
	})
}

func handleSSMDescribeInstancePatchStates(w http.ResponseWriter, r *http.Request) {
	var req struct {
		InstanceIds []string `json:"InstanceIds"`
		MaxResults  int      `json:"MaxResults"`
		NextToken   string   `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if len(req.InstanceIds) == 0 {
		AWSError(w, "ValidationException", "InstanceIds is required", http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"InstancePatchStates": []map[string]any{},
	})
}

func handleSSMDescribeInstancePatchStatesForPatchGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PatchGroup string `json:"PatchGroup"`
		MaxResults int    `json:"MaxResults"`
		NextToken  string `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.PatchGroup == "" {
		AWSError(w, "ValidationException", "PatchGroup is required", http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"InstancePatchStates": []map[string]any{},
	})
}

// ssmPatchPropertyValues maps an OperatingSystem to the values of each
// PatchProperty. Systems Manager returns the distinct values across the vendor
// patch catalog; the simulator carries AWS's published value sets.
var ssmPatchPropertyValues = map[string]map[string][]string{
	"WINDOWS": {
		"PRODUCT":        {"Windows10", "WindowsServer2016", "WindowsServer2019", "WindowsServer2022"},
		"PRODUCT_FAMILY": {"Windows"},
		"CLASSIFICATION": {"CriticalUpdates", "SecurityUpdates", "Updates", "DefinitionUpdates", "ServicePacks"},
		"MSRC_SEVERITY":  {"Critical", "Important", "Moderate", "Low"},
		"PRIORITY":       {},
		"SEVERITY":       {},
	},
	"AMAZON_LINUX_2": {
		"PRODUCT":        {"AmazonLinux2"},
		"PRODUCT_FAMILY": {"AmazonLinux2"},
		"CLASSIFICATION": {"Security", "Bugfix", "Enhancement", "Recommended", "Newpackage"},
		"SEVERITY":       {"Critical", "Important", "Medium", "Low"},
		"PRIORITY":       {},
		"MSRC_SEVERITY":  {},
	},
	"UBUNTU": {
		"PRODUCT":        {"Ubuntu20.04", "Ubuntu22.04"},
		"PRODUCT_FAMILY": {"Ubuntu"},
		"PRIORITY":       {"Required", "Important", "Standard", "Optional", "Extra"},
		"CLASSIFICATION": {},
		"SEVERITY":       {},
		"MSRC_SEVERITY":  {},
	},
}

func handleSSMDescribePatchProperties(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OperatingSystem string `json:"OperatingSystem"`
		Property        string `json:"Property"`
		PatchSet        string `json:"PatchSet"`
		MaxResults      int    `json:"MaxResults"`
		NextToken       string `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.OperatingSystem == "" || req.Property == "" {
		AWSError(w, "ValidationException", "OperatingSystem and Property are required", http.StatusBadRequest)
		return
	}
	var values []string
	if byProp, ok := ssmPatchPropertyValues[req.OperatingSystem]; ok {
		values = byProp[req.Property]
	}
	props := make([]map[string]string, 0, len(values))
	for _, v := range values {
		// A PatchPropertyEntry is a single-key map from the property name to its value.
		props = append(props, map[string]string{req.Property: v})
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"Properties": props,
	})
}

func handleSSMGetDeployablePatchSnapshotForInstance(w http.ResponseWriter, r *http.Request) {
	var req struct {
		InstanceId string `json:"InstanceId"`
		SnapshotId string `json:"SnapshotId"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.InstanceId == "" || req.SnapshotId == "" {
		AWSError(w, "ValidationException", "InstanceId and SnapshotId are required", http.StatusBadRequest)
		return
	}
	// AWS-RunPatchBaseline downloads the baseline manifest from a presigned Amazon S3
	// URL. The simulator returns an unsigned URL derived from the snapshot ID, with no
	// object behind it.
	url := "https://patch-baseline-snapshot-" + awsRegion() + ".s3." + awsRegion() +
		".amazonaws.com/" + req.SnapshotId
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"InstanceId":          req.InstanceId,
		"SnapshotId":          req.SnapshotId,
		"SnapshotDownloadUrl": url,
	})
}

func ssmOpsMetadataArn(resourceID string) string {
	// An OpsMetadata ARN is arn:aws:ssm:<region>:<account>:opsmetadata/<resource-path>,
	// with the path of the Application Manager resource the ID names. The simulator
	// substitutes a hash of the resource ID for that path.
	h := sha256.Sum256([]byte(resourceID))
	return "arn:aws:ssm:" + awsRegion() + ":" + awsAccountID() +
		":opsmetadata/aws/ssm/" + hex.EncodeToString(h[:8]) + "/opsmetadata"
}

func handleSSMCreateOpsMetadata(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceId string                            `json:"ResourceId"`
		Metadata   map[string]struct{ Value string } `json:"Metadata"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.ResourceId == "" {
		AWSError(w, "ValidationException", "ResourceId is required", http.StatusBadRequest)
		return
	}
	arn := ssmOpsMetadataArn(req.ResourceId)
	if _, ok := ssmOpsMetadata.Get(arn); ok {
		AWSErrorf(w, "OpsMetadataAlreadyExistsException", http.StatusBadRequest,
			"An OpsMetadata object already exists for the resource ID %s.", req.ResourceId)
		return
	}
	md := map[string]string{}
	for k, v := range req.Metadata {
		md[k] = v.Value
	}
	now := float64(time.Now().Unix())
	ssmOpsMetadata.Put(arn, SSMOpsMetadata{
		ResourceId:       req.ResourceId,
		OpsMetadataArn:   arn,
		Metadata:         md,
		CreationDate:     now,
		LastModifiedDate: now,
		LastModifiedUser: "arn:aws:iam::" + awsAccountID() + ":root",
	})
	sim.WriteJSON(w, http.StatusOK, map[string]any{"OpsMetadataArn": arn})
}

func ssmMetadataMapWire(md map[string]string) map[string]any {
	out := make(map[string]any, len(md))
	for k, v := range md {
		out[k] = map[string]any{"Value": v}
	}
	return out
}

func handleSSMGetOpsMetadata(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OpsMetadataArn string `json:"OpsMetadataArn"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	md, ok := ssmOpsMetadata.Get(req.OpsMetadataArn)
	if !ok {
		AWSErrorf(w, "OpsMetadataNotFoundException", http.StatusBadRequest,
			"The OpsMetadata object %s doesn't exist.", req.OpsMetadataArn)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"ResourceId": md.ResourceId,
		"Metadata":   ssmMetadataMapWire(md.Metadata),
	})
}

func handleSSMUpdateOpsMetadata(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OpsMetadataArn   string                            `json:"OpsMetadataArn"`
		MetadataToUpdate map[string]struct{ Value string } `json:"MetadataToUpdate"`
		KeysToDelete     []string                          `json:"KeysToDelete"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	md, ok := ssmOpsMetadata.Get(req.OpsMetadataArn)
	if !ok {
		AWSErrorf(w, "OpsMetadataNotFoundException", http.StatusBadRequest,
			"The OpsMetadata object %s doesn't exist.", req.OpsMetadataArn)
		return
	}
	if md.Metadata == nil {
		md.Metadata = map[string]string{}
	}
	for k, v := range req.MetadataToUpdate {
		md.Metadata[k] = v.Value
	}
	for _, k := range req.KeysToDelete {
		delete(md.Metadata, k)
	}
	md.LastModifiedDate = float64(time.Now().Unix())
	ssmOpsMetadata.Put(req.OpsMetadataArn, md)
	sim.WriteJSON(w, http.StatusOK, map[string]any{"OpsMetadataArn": req.OpsMetadataArn})
}

func handleSSMDeleteOpsMetadata(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OpsMetadataArn string `json:"OpsMetadataArn"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if _, ok := ssmOpsMetadata.Get(req.OpsMetadataArn); !ok {
		AWSErrorf(w, "OpsMetadataNotFoundException", http.StatusBadRequest,
			"The OpsMetadata object %s doesn't exist.", req.OpsMetadataArn)
		return
	}
	ssmOpsMetadata.Delete(req.OpsMetadataArn)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}

func handleSSMListOpsMetadata(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MaxResults int    `json:"MaxResults"`
		NextToken  string `json:"NextToken"`
		Filters    []struct {
			Key    string   `json:"Key"`
			Values []string `json:"Values"`
		} `json:"Filters"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	all := ssmOpsMetadata.Filter(func(m SSMOpsMetadata) bool {
		for _, f := range req.Filters {
			// ResourceId is the only documented filter key.
			if f.Key != "resourceId" && f.Key != "ResourceId" {
				continue
			}
			matched := false
			for _, v := range f.Values {
				if m.ResourceId == v {
					matched = true
					break
				}
			}
			if !matched {
				return false
			}
		}
		return true
	})
	page, next, pageOK := awsKeyPage(w, ssmBadToken, all, func(it SSMOpsMetadata) string { return it.OpsMetadataArn }, req.NextToken, req.MaxResults, 50)
	if !pageOK {
		return
	}
	out := make([]map[string]any, 0, len(page))
	for _, m := range page {
		out = append(out, map[string]any{
			"ResourceId":       m.ResourceId,
			"OpsMetadataArn":   m.OpsMetadataArn,
			"LastModifiedDate": m.LastModifiedDate,
			"LastModifiedUser": m.LastModifiedUser,
			"CreationDate":     m.CreationDate,
		})
	}
	resp := map[string]any{"OpsMetadataList": out}
	if next != "" {
		resp["NextToken"] = next
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

// handleSSMGetOpsSummary aggregates OpsData. The simulator ingests no OpsData, so
// it returns an empty entity list.
func handleSSMGetOpsSummary(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SyncName string `json:"SyncName"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"Entities": []map[string]any{},
	})
}

func ssmPolicyHash(policy string) string {
	h := sha256.Sum256([]byte(policy))
	return hex.EncodeToString(h[:])
}

func handleSSMPutResourcePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceArn string `json:"ResourceArn"`
		Policy      string `json:"Policy"`
		PolicyId    string `json:"PolicyId"`
		PolicyHash  string `json:"PolicyHash"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.ResourceArn == "" || req.Policy == "" {
		AWSError(w, "ResourcePolicyInvalidParameterException", "ResourceArn and Policy are required", http.StatusBadRequest)
		return
	}
	existing, exists := ssmResPolicies.Get(req.ResourceArn)
	if exists {
		// An update must carry the current PolicyId and PolicyHash.
		if req.PolicyId == "" || req.PolicyHash == "" {
			AWSError(w, "ResourcePolicyConflictException",
				"PolicyId and PolicyHash are required to update an existing policy.", http.StatusBadRequest)
			return
		}
		if req.PolicyId != existing.PolicyId || req.PolicyHash != existing.PolicyHash {
			AWSError(w, "ResourcePolicyConflictException",
				"The PolicyHash provided doesn't match the current policy version.", http.StatusBadRequest)
			return
		}
	}
	id := req.PolicyId
	if id == "" {
		id = newSSMPolicyID()
	}
	hash := ssmPolicyHash(req.Policy)
	ssmResPolicies.Put(req.ResourceArn, SSMResourcePolicy{
		ResourceArn: req.ResourceArn,
		PolicyId:    id,
		PolicyHash:  hash,
		Policy:      req.Policy,
	})
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"PolicyId":   id,
		"PolicyHash": hash,
	})
}

func newSSMPolicyID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func handleSSMGetResourcePolicies(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceArn string `json:"ResourceArn"`
		MaxResults  int    `json:"MaxResults"`
		NextToken   string `json:"NextToken"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.ResourceArn == "" {
		AWSError(w, "ResourcePolicyInvalidParameterException", "ResourceArn is required", http.StatusBadRequest)
		return
	}
	var policies []map[string]any
	if p, ok := ssmResPolicies.Get(req.ResourceArn); ok {
		policies = append(policies, map[string]any{
			"PolicyId":   p.PolicyId,
			"PolicyHash": p.PolicyHash,
			"Policy":     p.Policy,
		})
	}
	if policies == nil {
		policies = []map[string]any{}
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"Policies": policies,
	})
}

func handleSSMDeleteResourcePolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceArn string `json:"ResourceArn"`
		PolicyId    string `json:"PolicyId"`
		PolicyHash  string `json:"PolicyHash"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "ValidationException", "Invalid request body", http.StatusBadRequest)
		return
	}
	existing, ok := ssmResPolicies.Get(req.ResourceArn)
	if !ok {
		AWSErrorf(w, "ResourcePolicyNotFoundException", http.StatusBadRequest,
			"No resource policy is attached to %s.", req.ResourceArn)
		return
	}
	if req.PolicyId != existing.PolicyId || req.PolicyHash != existing.PolicyHash {
		AWSError(w, "ResourcePolicyConflictException",
			"The PolicyId or PolicyHash provided doesn't match the current policy version.", http.StatusBadRequest)
		return
	}
	ssmResPolicies.Delete(req.ResourceArn)
	sim.WriteJSON(w, http.StatusOK, map[string]any{})
}
