package main

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// Immutable storage follows storage-blob-immutable-overview.md.gz,
// storage-blob-immutable-container-level.md.gz and
// storage-blob-immutable-version-level.md.gz. A container-level WORM policy
// protects every blob of its container for the policy's interval since the
// blob's creation; a container that supports version-level immutability
// instead stamps each version it creates with the container's default policy,
// and each version keeps its own policy and legal hold from then on.

// azImmutabilityPolicies holds each container's `immutabilityPolicies/default`
// resource, keyed by the container's resource ID plus that suffix.
var azImmutabilityPolicies sim.Store[storageARMChild]

// ImmutableStorageWithVersioning is the container property ARM reports for
// version-level immutability support.
type ImmutableStorageWithVersioning struct {
	Enabled        bool   `json:"enabled"`
	TimeStamp      string `json:"timeStamp,omitempty"`
	MigrationState string `json:"migrationState,omitempty"`
}

const blobImmutableMessage = "This operation is not permitted as the blob is immutable due to a policy."

// blobWormOp is the class of write an immutability policy judges: the
// scenario tables of the container-level and version-level pages prohibit
// each class under different conditions.
type blobWormOp int

const (
	// Put Blob, Put Block List or Copy Blob onto a blob that exists.
	blobWormOverwrite blobWormOp = iota
	// Set Blob Metadata and Put Page.
	blobWormContent
	// Set Blob Properties, Snapshot Blob, Set Blob Expiry and Seal.
	blobWormProperties
	// Append Block.
	blobWormAppend
	// Delete Blob.
	blobWormDelete
)

func containerImmutabilityPolicyID(containerID string) string {
	return containerID + "/immutabilityPolicies/default"
}

// ImmutableStorageAccount is an account's version-level immutability support,
// which only its creation sets, and the default policy its containers inherit.
type ImmutableStorageAccount struct {
	Enabled            bool                                 `json:"enabled"`
	ImmutabilityPolicy *AccountImmutabilityPolicyProperties `json:"immutabilityPolicy,omitempty"`
}

type AccountImmutabilityPolicyProperties struct {
	ImmutabilityPeriodSinceCreationInDays armFlexInt `json:"immutabilityPeriodSinceCreationInDays,omitempty"`
	State                                 string     `json:"state,omitempty"`
	AllowProtectedAppendWrites            *bool      `json:"allowProtectedAppendWrites,omitempty"`
}

func storageAccountVersionLevelWorm(acct StorageAccount) bool {
	vlw := acct.Properties.ImmutableStorageWithVersioning
	return vlw != nil && vlw.Enabled
}

// storageAccountEnableVersionLevelWorm turns blob versioning on for an
// account created with version-level immutability: the
// ImmutableStorageAccount definition says enabling the feature auto-enables
// Blob Versioning.
func storageAccountEnableVersionLevelWorm(acct StorageAccount) {
	if !storageAccountVersionLevelWorm(acct) || blobARMServiceProps == nil {
		return
	}
	props, _ := blobARMServiceProps.Get(acct.ID)
	if props == nil {
		props = map[string]any{}
	}
	props["isVersioningEnabled"] = true
	blobARMServiceProps.Put(acct.ID, props)
}

// storageAccountKeepsVersionLevelWorm is the account's immutability after an
// update: support stays as the account's creation set it, since the swagger
// makes the property settable only then, and the default policy follows the
// update.
func storageAccountKeepsVersionLevelWorm(stored, requested *ImmutableStorageAccount) *ImmutableStorageAccount {
	if stored == nil || !stored.Enabled {
		return stored
	}
	kept := *stored
	if requested != nil && requested.ImmutabilityPolicy != nil {
		kept.ImmutabilityPolicy = requested.ImmutabilityPolicy
	}
	return &kept
}

// blobContainerARM is the resource-provider record of a data-plane container.
func blobContainerARM(account, container string) (BlobContainer, bool) {
	acct, ok := azureStorageAccountByName(account)
	if !ok || azBlobContainers == nil {
		return BlobContainer{}, false
	}
	return azBlobContainers.Get(armChildID(acct.ID, "blobServices", "default", "containers", container))
}

// blobContainerVersionLevelSupport is the immutableStorageWithVersioning a
// container created in account starts with: every container of an account
// with version-level immutability supports it.
func blobContainerVersionLevelSupport(account string) *ImmutableStorageWithVersioning {
	acct, ok := azureStorageAccountByName(account)
	if !ok || !storageAccountVersionLevelWorm(acct) {
		return nil
	}
	return &ImmutableStorageWithVersioning{Enabled: true, TimeStamp: time.Now().UTC().Format(time.RFC3339)}
}

// blobContainerWorm is what a container's immutability settings impose.
type blobContainerWorm struct {
	versionLevel bool
	legalHold    bool
	hasPolicy    bool
	// accountDefault marks days, locked and appendWrites as the account's
	// default policy, which a container without its own passes on.
	accountDefault bool
	days           int
	locked         bool
	appendWrites   bool
}

func blobContainerWormOf(account, container string) blobContainerWorm {
	c, ok := blobContainerARM(account, container)
	if !ok {
		return blobContainerWorm{}
	}
	worm := blobContainerWorm{
		versionLevel: c.Properties.ImmutableStorageWithVersioning != nil && c.Properties.ImmutableStorageWithVersioning.Enabled,
		legalHold:    c.Properties.HasLegalHold,
	}
	if azImmutabilityPolicies == nil {
		return blobAccountDefaultWorm(account, worm)
	}
	policy, ok := azImmutabilityPolicies.Get(containerImmutabilityPolicyID(c.ID))
	if !ok {
		return blobAccountDefaultWorm(account, worm)
	}
	worm.hasPolicy = true
	worm.days = armIntProperty(policy.Properties["immutabilityPeriodSinceCreationInDays"])
	worm.locked = strings.EqualFold(fmt.Sprint(policy.Properties["state"]), "Locked")
	worm.appendWrites = policy.Properties["allowProtectedAppendWrites"] == true ||
		policy.Properties["allowProtectedAppendWritesAll"] == true
	return worm
}

// blobAccountDefaultWorm adds to worm the default policy of an account with
// version-level immutability, unless that policy is Disabled.
func blobAccountDefaultWorm(account string, worm blobContainerWorm) blobContainerWorm {
	acct, ok := azureStorageAccountByName(account)
	if !ok || !storageAccountVersionLevelWorm(acct) {
		return worm
	}
	worm.versionLevel = true
	policy := acct.Properties.ImmutableStorageWithVersioning.ImmutabilityPolicy
	if policy == nil || policy.ImmutabilityPeriodSinceCreationInDays <= 0 || strings.EqualFold(policy.State, "Disabled") {
		return worm
	}
	worm.accountDefault = true
	worm.days = int(policy.ImmutabilityPeriodSinceCreationInDays)
	worm.locked = strings.EqualFold(policy.State, "Locked")
	worm.appendWrites = policy.AllowProtectedAppendWrites != nil && *policy.AllowProtectedAppendWrites
	return worm
}

// armFlexInt is an integer Azure Resource Manager accepts as a number or a
// quoted string; the Azure CLI quotes numHoursToExpiration and
// immutabilityPeriodSinceCreationInDays.
type armFlexInt int

func (f *armFlexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return err
	}
	*f = armFlexInt(n)
	return nil
}

func armIntProperty(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int32:
		return int(n)
	case string:
		i, _ := strconv.Atoi(n)
		return i
	}
	return 0
}

// blobRetentionUntil is when a blob's protection under a container-level
// policy of days ends: the interval runs from the blob's creation, and from
// an append blob's last modification.
func blobRetentionUntil(b BlobObject, days int) time.Time {
	since := b.CreationTime
	if b.BlobType == "AppendBlob" {
		since = b.LastModified
	}
	at, err := http.ParseTime(since)
	if err != nil {
		at = time.Now()
	}
	return at.AddDate(0, 0, days)
}

// blobWormRefuses reports whether the immutability protections on b forbid
// op, and writes the refusal when they do.
func blobWormRefuses(w http.ResponseWriter, b BlobObject, op blobWormOp) bool {
	if !blobWormForbids(b, op, time.Now()) {
		return false
	}
	writeStorageError(w, "BlobImmutableDueToPolicy", blobImmutableMessage, http.StatusConflict)
	return true
}

func blobWormForbids(b BlobObject, op blobWormOp, now time.Time) bool {
	worm := blobContainerWormOf(b.Account, b.Container)
	hold := b.LegalHold || worm.legalHold
	var until time.Time
	policy := false
	if b.ImmutabilityPolicyExpiry != "" {
		if at, err := http.ParseTime(b.ImmutabilityPolicyExpiry); err == nil {
			until, policy = at, true
		}
	}
	containerProtects := !worm.versionLevel && (worm.hasPolicy || worm.legalHold)
	if !worm.versionLevel && worm.hasPolicy {
		if at := blobRetentionUntil(b, worm.days); !policy || at.After(until) {
			until = at
		}
		policy = true
	}
	active := policy && now.Before(until)
	switch op {
	case blobWormOverwrite:
		if blobVersioningEnabled(b.Account) && !containerProtects {
			return false
		}
		return hold || policy
	case blobWormContent:
		return hold || policy
	case blobWormProperties:
		if !containerProtects {
			return false
		}
		return hold || policy
	case blobWormAppend:
		if hold {
			return true
		}
		return policy && !worm.appendWrites
	case blobWormDelete:
		return hold || active
	}
	return false
}

// blobRequestedImmutability reads the immutability policy and legal hold a
// Put Blob, Put Block List or Copy Blob request sets on the version it
// creates.
type blobRequestedImmutability struct {
	until     string
	mode      string
	legalHold bool
}

func readBlobRequestedImmutability(w http.ResponseWriter, r *http.Request) (blobRequestedImmutability, bool) {
	var req blobRequestedImmutability
	if raw := r.Header.Get("x-ms-immutability-policy-until-date"); raw != "" {
		until, err := http.ParseTime(raw)
		if err != nil || !until.After(time.Now()) {
			writeStorageError(w, "InvalidHeaderValue",
				"The value for one of the HTTP headers is not in the correct format: x-ms-immutability-policy-until-date.",
				http.StatusBadRequest)
			return req, false
		}
		req.until = until.UTC().Format(http.TimeFormat)
		req.mode = "Unlocked"
		if raw := r.Header.Get("x-ms-immutability-policy-mode"); raw != "" {
			mode, ok := blobImmutabilityModeOf(raw)
			if !ok {
				writeStorageError(w, "InvalidHeaderValue",
					"The value for one of the HTTP headers is not in the correct format: x-ms-immutability-policy-mode.",
					http.StatusBadRequest)
				return req, false
			}
			req.mode = mode
		}
	}
	if raw := r.Header.Get("x-ms-legal-hold"); raw != "" {
		hold, err := strconv.ParseBool(raw)
		if err != nil {
			writeStorageError(w, "InvalidHeaderValue",
				"The value for one of the HTTP headers is not in the correct format: x-ms-legal-hold.",
				http.StatusBadRequest)
			return req, false
		}
		req.legalHold = hold
	}
	return req, true
}

// blobImmutabilityModeOf spells a requested mode as the BlobImmutabilityPolicyMode
// enum does: Unlocked or Locked.
func blobImmutabilityModeOf(raw string) (string, bool) {
	switch {
	case strings.EqualFold(raw, "Unlocked"):
		return "Unlocked", true
	case strings.EqualFold(raw, "Locked"):
		return "Locked", true
	}
	return "", false
}

// stampNewVersion gives the version a write creates its immutability: the
// policy and legal hold the request names, else the default policy of a
// container that supports version-level immutability, else its account's,
// else none. The version it replaced keeps its own.
func (req blobRequestedImmutability) stampNewVersion(b *BlobObject) {
	b.ImmutabilityPolicyExpiry, b.ImmutabilityPolicyMode, b.LegalHold = "", "", req.legalHold
	if req.until != "" {
		b.ImmutabilityPolicyExpiry, b.ImmutabilityPolicyMode = req.until, req.mode
		return
	}
	worm := blobContainerWormOf(b.Account, b.Container)
	if !worm.versionLevel || !worm.hasPolicy && !worm.accountDefault {
		return
	}
	b.ImmutabilityPolicyExpiry = time.Now().UTC().AddDate(0, 0, worm.days).Format(http.TimeFormat)
	b.ImmutabilityPolicyMode = "Unlocked"
	if worm.locked {
		b.ImmutabilityPolicyMode = "Locked"
	}
}
