package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
)

// A lifecycle management policy runs once a day. storage-blob-lifecycle-management-overview.md.gz
// gives a written policy up to 24 hours before its first run and processes
// objects "periodically" after that; the simulator takes both ends of that
// bound, one run 24 hours after each write and one a day after each run.
const storageLifecycleRunInterval = 24 * time.Hour

var (
	storageManagementPolicies sim.Store[storageARMChild]
	// storageLifecycleRuns holds each active policy's next run, keyed by the
	// policy's resource ID.
	storageLifecycleRuns *deadline.Queue
	// blobAccessTrackingSince holds, per account name, when access time
	// tracking was enabled: the time a daysAfterLastAccessTimeGreaterThan
	// condition reads for a blob with no LastAccessTime.
	blobAccessTrackingSince sim.Store[time.Time]
)

type storageLifecyclePolicy struct {
	Rules []storageLifecycleRule `json:"rules"`
}

type storageLifecycleRule struct {
	Name       string `json:"name"`
	Enabled    *bool  `json:"enabled,omitempty"`
	Type       string `json:"type"`
	Definition struct {
		Filters *struct {
			PrefixMatch    []string `json:"prefixMatch,omitempty"`
			BlobTypes      []string `json:"blobTypes"`
			BlobIndexMatch []struct {
				Name  string `json:"name"`
				Op    string `json:"op"`
				Value string `json:"value"`
			} `json:"blobIndexMatch,omitempty"`
		} `json:"filters,omitempty"`
		Actions struct {
			BaseBlob *storageLifecycleBaseBlob `json:"baseBlob,omitempty"`
			Snapshot *storageLifecycleActions  `json:"snapshot,omitempty"`
			Version  *storageLifecycleActions  `json:"version,omitempty"`
		} `json:"actions"`
	} `json:"definition"`
}

func (r storageLifecycleRule) enabled() bool { return r.Enabled == nil || *r.Enabled }

// storageLifecycleCondition is DateAfterModification and DateAfterCreation:
// each day count it names must be exceeded for its action to run.
type storageLifecycleCondition struct {
	DaysAfterModificationGreaterThan   *float64 `json:"daysAfterModificationGreaterThan,omitempty"`
	DaysAfterCreationGreaterThan       *float64 `json:"daysAfterCreationGreaterThan,omitempty"`
	DaysAfterLastAccessTimeGreaterThan *float64 `json:"daysAfterLastAccessTimeGreaterThan,omitempty"`
	DaysAfterLastTierChangeGreaterThan *float64 `json:"daysAfterLastTierChangeGreaterThan,omitempty"`
}

type storageLifecycleActions struct {
	TierToCool    *storageLifecycleCondition `json:"tierToCool,omitempty"`
	TierToArchive *storageLifecycleCondition `json:"tierToArchive,omitempty"`
	TierToCold    *storageLifecycleCondition `json:"tierToCold,omitempty"`
	TierToHot     *storageLifecycleCondition `json:"tierToHot,omitempty"`
	Delete        *storageLifecycleCondition `json:"delete,omitempty"`
}

type storageLifecycleBaseBlob struct {
	storageLifecycleActions
	EnableAutoTierToHotFromCool bool `json:"enableAutoTierToHotFromCool,omitempty"`
}

// storageLifecycleAction is one action a run can take, ranked by cost: when
// several actions of a blob's rules are due, lifecycle management applies the
// least expensive (storage-blob-lifecycle-management-policy-structure.md.gz).
type storageLifecycleAction int

const (
	storageLifecycleNone storageLifecycleAction = iota
	storageLifecycleDelete
	storageLifecycleArchive
	storageLifecycleCold
	storageLifecycleCool
	storageLifecycleHot
)

var storageLifecycleTiers = map[storageLifecycleAction]string{
	storageLifecycleArchive: "Archive",
	storageLifecycleCold:    "Cold",
	storageLifecycleCool:    "Cool",
	storageLifecycleHot:     "Hot",
}

func registerStorageLifecycle(srv *sim.Server, policies sim.Store[storageARMChild]) {
	storageManagementPolicies = policies
	blobAccessTrackingSince = sim.MakeStore[time.Time](srv.DB(), "blob_access_tracking_since")
	storageLifecycleRuns = deadline.New(sim.MakeStore[deadline.Entry](srv.DB(), "storage_lifecycle_runs"), storageLifecycleRun)
}

// startStorageLifecycle runs once the blob stores a run reads exist.
func startStorageLifecycle() {
	storageLifecycleRuns.Start()
}

// storageLifecyclePolicyOf decodes a stored policy's rules.
func storageLifecyclePolicyOf(props map[string]any) (storageLifecyclePolicy, error) {
	var policy storageLifecyclePolicy
	raw, err := json.Marshal(props["policy"])
	if err != nil {
		return policy, err
	}
	err = json.Unmarshal(raw, &policy)
	return policy, err
}

// storageLifecycleSchedule arms a written policy's first run, or stops a
// policy whose rules are all disabled, which the overview calls inactive.
func storageLifecycleSchedule(policyID string, policy storageLifecyclePolicy, written time.Time) {
	for _, rule := range policy.Rules {
		if rule.enabled() {
			storageLifecycleRuns.Schedule(policyID, written.Add(storageLifecycleRunInterval))
			return
		}
	}
	storageLifecycleRuns.Cancel(policyID)
}

// storageLifecycleRun runs one account's policy as of its due time and arms
// the next run.
func storageLifecycleRun(policyID string, at time.Time) {
	child, ok := storageManagementPolicies.Get(policyID)
	if !ok {
		return
	}
	policy, err := storageLifecyclePolicyOf(child.Properties)
	if err != nil {
		return
	}
	accountID := strings.TrimSuffix(policyID, "/managementPolicies/"+child.Name)
	acct, ok := azStorageAccounts.Get(accountID)
	if !ok {
		return
	}
	storageLifecycleApply(acct, policy, at)
	storageLifecycleSchedule(policyID, policy, at)
}

// storageLifecycleApply evaluates every enabled rule against every blob,
// previous version and snapshot of the account's live containers, and applies
// to each object the cheapest action due.
func storageLifecycleApply(acct StorageAccount, policy storageLifecyclePolicy, at time.Time) {
	for _, row := range blobContainersData.ListPrefix(blobContainerKey(acct.Name, "")) {
		c := row.Item
		if c.Deleted || c.Name == "$logs" || c.Name == "$web" {
			continue
		}
		byBlob := map[string][]BlobObject{}
		var names []string
		for _, b := range blobsInContainer(acct.Name, c.Name) {
			if b.Deleted {
				continue
			}
			if _, seen := byBlob[b.Name]; !seen {
				names = append(names, b.Name)
			}
			byBlob[b.Name] = append(byBlob[b.Name], b)
		}
		for _, name := range names {
			records := byBlob[name]
			// A run deletes previous versions and snapshots before it weighs the
			// current version, which it deletes only once none remains.
			var current *BlobObject
			remaining := 0
			for i := range records {
				b := records[i]
				if b.isCurrent() {
					current = &records[i]
					continue
				}
				if !storageLifecycleAct(acct, policy, b, at) {
					remaining++
				}
			}
			if current != nil {
				storageLifecycleActOnCurrent(acct, policy, *current, remaining, at)
			}
		}
	}
}

// storageLifecycleAct applies the cheapest due action to a previous version or
// snapshot, reporting whether it deleted the object.
func storageLifecycleAct(acct StorageAccount, policy storageLifecyclePolicy, b BlobObject, at time.Time) bool {
	action, _ := storageLifecycleDue(acct, policy, b, at)
	if action == storageLifecycleDelete {
		return storageLifecycleDeleteObject(b, at)
	}
	storageLifecycleTier(acct, b, action, false)
	return false
}

func storageLifecycleActOnCurrent(acct StorageAccount, policy storageLifecyclePolicy, b BlobObject, remaining int, at time.Time) {
	action, autoTier := storageLifecycleDue(acct, policy, b, at)
	if action == storageLifecycleDelete {
		if remaining == 0 {
			storageLifecycleDeleteObject(b, at)
		}
		return
	}
	storageLifecycleTier(acct, b, action, autoTier)
}

// storageLifecycleDue is the cheapest action the policy's enabled, matching
// rules have due for b, and whether the rule that chose a cool tier asks for
// enableAutoTierToHotFromCool.
func storageLifecycleDue(acct StorageAccount, policy storageLifecyclePolicy, b BlobObject, at time.Time) (storageLifecycleAction, bool) {
	best, autoTier := storageLifecycleNone, false
	consider := func(action storageLifecycleAction, cond *storageLifecycleCondition, auto bool) {
		if cond == nil || !storageLifecycleConditionMet(acct, b, *cond, at) {
			return
		}
		if best == storageLifecycleNone || action < best {
			best, autoTier = action, auto
		} else if action == best && auto {
			autoTier = true
		}
	}
	for _, rule := range policy.Rules {
		if !rule.enabled() || !storageLifecycleMatches(rule, b) {
			continue
		}
		actions := rule.Definition.Actions
		var set *storageLifecycleActions
		auto := false
		switch {
		case b.Snapshot != "":
			set = actions.Snapshot
		case b.PreviousVersion:
			set = actions.Version
		case actions.BaseBlob != nil:
			set = &actions.BaseBlob.storageLifecycleActions
			auto = actions.BaseBlob.EnableAutoTierToHotFromCool
		}
		if set == nil {
			continue
		}
		consider(storageLifecycleDelete, set.Delete, false)
		consider(storageLifecycleArchive, set.TierToArchive, false)
		consider(storageLifecycleCold, set.TierToCold, false)
		consider(storageLifecycleCool, set.TierToCool, auto)
		consider(storageLifecycleHot, set.TierToHot, false)
	}
	return best, autoTier && best == storageLifecycleCool
}

// storageLifecycleMatches applies a rule's filters, all of which must hold:
// the blob type, a prefix that starts with the container name, and blob index
// tag equalities.
func storageLifecycleMatches(rule storageLifecycleRule, b BlobObject) bool {
	filters := rule.Definition.Filters
	if filters == nil {
		return false
	}
	typed := false
	for _, t := range filters.BlobTypes {
		if strings.EqualFold(t, b.BlobType) && b.BlobType != "PageBlob" {
			typed = true
		}
	}
	if !typed {
		return false
	}
	if len(filters.PrefixMatch) > 0 {
		path := b.Container + "/" + b.Name
		prefixed := false
		for _, p := range filters.PrefixMatch {
			if strings.HasPrefix(path, p) {
				prefixed = true
			}
		}
		if !prefixed {
			return false
		}
	}
	for _, tag := range filters.BlobIndexMatch {
		if tag.Op != "==" || b.Tags[tag.Name] != tag.Value {
			return false
		}
	}
	return true
}

// storageLifecycleConditionMet checks each day count the condition names
// against the time it reads for b: a current version's last modification,
// creation or last access; a previous version's write; a snapshot's creation.
func storageLifecycleConditionMet(acct StorageAccount, b BlobObject, cond storageLifecycleCondition, at time.Time) bool {
	exceeds := func(since time.Time, days float64) bool {
		return !since.IsZero() && at.Sub(since) > time.Duration(days*float64(24*time.Hour))
	}
	created := storageLifecycleCreated(b)
	if d := cond.DaysAfterModificationGreaterThan; d != nil && (!b.isCurrent() || !exceeds(blobHTTPTime(b.LastModified), *d)) {
		return false
	}
	if d := cond.DaysAfterCreationGreaterThan; d != nil && !exceeds(created, *d) {
		return false
	}
	if d := cond.DaysAfterLastAccessTimeGreaterThan; d != nil {
		if !b.isCurrent() || b.BlobType != "BlockBlob" {
			return false
		}
		since := blobHTTPTime(b.LastAccessTime)
		if since.IsZero() {
			since, _ = blobAccessTrackingSince.Get(acct.Name)
		}
		if !exceeds(since, *d) {
			return false
		}
	}
	if d := cond.DaysAfterLastTierChangeGreaterThan; d != nil {
		changed := blobHTTPTime(b.AccessTierChangeTime)
		if changed.IsZero() {
			changed = created
		}
		if !exceeds(changed, *d) {
			return false
		}
	}
	return true
}

// storageLifecycleCreated is the creation time a rule reads: a snapshot's
// timestamp, a previous version's ID (the time it was written), and a current
// version's Creation-Time.
func storageLifecycleCreated(b BlobObject) time.Time {
	var stamp string
	switch {
	case b.Snapshot != "":
		stamp = b.Snapshot
	case b.PreviousVersion:
		stamp = b.VersionID
	default:
		return blobHTTPTime(b.CreationTime)
	}
	at, err := time.Parse(blobSnapshotLayout, stamp)
	if err != nil {
		return blobHTTPTime(b.LastModified)
	}
	return at
}

func blobHTTPTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	at, err := http.ParseTime(s)
	if err != nil {
		return time.Time{}
	}
	return at
}

// storageLifecycleDeleteObject deletes an object as Delete Blob would, unless
// an immutability protection or a lease keeps it.
func storageLifecycleDeleteObject(b BlobObject, at time.Time) bool {
	if blobWormForbids(b, blobWormDelete, at) || blobLeaseHeld(b.Lease, at) {
		return false
	}
	blobDiscardRecord(b)
	return true
}

// storageLifecycleTier moves a block blob to the action's tier. Lifecycle
// management tiers no append or page blob, nothing in a premium block blob
// account, and nothing to the archive tier in a zone-redundant account.
func storageLifecycleTier(acct StorageAccount, b BlobObject, action storageLifecycleAction, autoTier bool) {
	tier, ok := storageLifecycleTiers[action]
	if !ok || b.BlobType != "BlockBlob" || strings.EqualFold(acct.Kind, "BlockBlobStorage") {
		return
	}
	if action == storageLifecycleArchive && acct.Sku != nil && strings.Contains(acct.Sku.Name, "ZRS") {
		return
	}
	// A policy rehydrates nothing: an archived blob stays archived.
	if b.AccessTier == tier || b.AccessTier == "Archive" {
		return
	}
	blobObjects.Update(blobObjectKeyOf(b), func(cur *BlobObject) {
		cur.AccessTier = tier
		cur.AccessTierInferred = false
		cur.AccessTierChangeTime = blobNowHTTP()
		cur.AutoTierToHot = autoTier
	})
}

// blobAccessTracked reports whether the account's blob service tracks last
// access time.
func blobAccessTracked(account string) bool {
	if blobAccessTrackingSince == nil {
		return false
	}
	_, ok := blobAccessTrackingSince.Get(account)
	return ok
}

// blobSetAccessTracking records the account's lastAccessTimeTrackingPolicy
// and fills the members the blob resource provider declares read-only.
func blobSetAccessTracking(account string, props map[string]any) {
	policy, ok := props["lastAccessTimeTrackingPolicy"].(map[string]any)
	if !ok {
		return
	}
	enabled, _ := policy["enable"].(bool)
	if !enabled {
		blobAccessTrackingSince.Delete(account)
		return
	}
	policy["name"] = "AccessTimeTracking"
	policy["trackingGranularityInDays"] = 1
	policy["blobType"] = []any{"blockBlob"}
	if !blobAccessTracked(account) {
		blobAccessTrackingSince.Put(account, time.Now().UTC())
	}
}

// blobRecordRead is Get Blob's access to a current block blob: it sets
// LastAccessTime if the last recorded access is a day old, and moves a blob a
// lifecycle rule cooled with enableAutoTierToHotFromCool back to hot, at most
// once in 30 days.
func blobRecordRead(b BlobObject) {
	if !b.isCurrent() || b.BlobType != "BlockBlob" || !blobAccessTracked(b.Account) {
		return
	}
	now := time.Now().UTC()
	blobObjects.Update(blobObjectKeyOf(b), func(cur *BlobObject) {
		if last := blobHTTPTime(cur.LastAccessTime); last.IsZero() || now.Sub(last) >= 24*time.Hour {
			cur.LastAccessTime = now.Format(http.TimeFormat)
		}
		if cur.AccessTier != "Cool" || !cur.AutoTierToHot {
			return
		}
		if last := blobHTTPTime(cur.AutoTieredToHot); !last.IsZero() && now.Sub(last) < 30*24*time.Hour {
			return
		}
		cur.AccessTier = "Hot"
		cur.AccessTierChangeTime = now.Format(http.TimeFormat)
		cur.AutoTierToHot = false
		cur.AutoTieredToHot = cur.AccessTierChangeTime
	})
}

// handleStorageManagementPolicyPut stores an account's policy, which must
// decode as ManagementPolicySchema, and arms its first run.
func handleStorageManagementPolicyPut(w http.ResponseWriter, r *http.Request) {
	acctID, _, ok := requireStorageAccount(w, r)
	if !ok {
		return
	}
	props, err := readARMProperties(r)
	if err != nil {
		AzureError(w, "InvalidRequestContent", "Failed to parse request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	policy, err := storageLifecyclePolicyOf(props)
	if err != nil {
		AzureError(w, "InvalidRequestContent", "Failed to parse request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	written := time.Now().UTC()
	props["lastModifiedTime"] = written.Format(time.RFC3339)
	name := sim.PathParam(r, "managementPolicyName")
	id := armChildID(acctID, "managementPolicies", name)
	child := storageARMChild{ID: id, Name: name, Type: "Microsoft.Storage/storageAccounts/managementPolicies", Properties: props}
	storageManagementPolicies.Put(id, child)
	storageLifecycleSchedule(id, policy, written)
	sim.WriteJSON(w, http.StatusOK, child)
}

// handleStorageManagementPolicyDelete deletes an account's policy; no run is
// scheduled after it.
func handleStorageManagementPolicyDelete(w http.ResponseWriter, r *http.Request) {
	acctID, _, ok := requireStorageAccount(w, r)
	if !ok {
		return
	}
	id := armChildID(acctID, "managementPolicies", sim.PathParam(r, "managementPolicyName"))
	storageLifecycleRuns.Cancel(id)
	if storageManagementPolicies.Delete(id) {
		w.WriteHeader(http.StatusOK)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
