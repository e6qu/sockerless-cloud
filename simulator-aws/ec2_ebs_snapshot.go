package main

import (
	"context"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
	"github.com/e6qu/sockerless-cloud/sim/sparse"
)

// Response element and list casing follows the Smithy model's ec2QueryName
// and xmlName traits exactly.

// Account- and Region-level. With no customer key, Amazon EC2 reports the
// AWS-managed alias/aws/ebs key; ResetEbsDefaultKmsKeyId reverts to it.
type ebsEncryptionState struct {
	EnabledByDefault     bool
	CustomerDefaultKeyID string
}

func awsManagedEBSKeyARN() string {
	return awsRegionalARN("kms", "key/aws/ebs")
}

func (s *ebsEncryptionState) defaultKeyID() string {
	if s.CustomerDefaultKeyID != "" {
		return s.CustomerDefaultKeyID
	}
	return awsManagedEBSKeyARN()
}

var ec2EBSEncryption sim.Store[ebsEncryptionState]

// enabling → optimizing → enabled, and disabling → disabled, as
// ebs-fsr-states lists them. Credits and CreditsAt hold the volume creation
// credit bucket as of its last change.
type fastSnapshotRestore struct {
	SnapshotID            string
	AvailabilityZone      string
	State                 string
	StateTransitionReason string
	OwnerID               string
	EnablingTime          time.Time
	OptimizingTime        time.Time
	EnabledTime           time.Time
	DisablingTime         time.Time
	DisabledTime          time.Time
	Credits               float64
	CreditsAt             time.Time
}

// For a temporarily restored archived snapshot, also the restore expiry.
// Keyed by snapshot id.
type snapshotTierState struct {
	StorageTier      string
	TieringStartTime time.Time
	RestoreStartTime time.Time
	RestoreExpiry    time.Time
}

// Account- and Region-level: block-all-sharing, block-new-sharing or
// unblocked.
var ec2SnapshotBPA sim.Store[string]

// autoEnableIO defaults to false on a fresh volume.
var (
	ec2FSR             sim.Store[fastSnapshotRestore]
	ec2SnapTier        sim.Store[snapshotTierState]
	ec2VolAutoEnableIO sim.Store[bool]
)

func registerEC2EBSSnapshot(r *AWSQueryRouter, srv *sim.Server) {
	ec2EBSEncryption = sim.MakeStore[ebsEncryptionState](srv.DB(), "ec2_ebs_encryption")
	ec2SnapshotBPA = sim.MakeStore[string](srv.DB(), "ec2_snapshot_block_public_access")
	ec2FSR = sim.MakeStore[fastSnapshotRestore](srv.DB(), "ec2_fast_snapshot_restores")
	ec2SnapTier = sim.MakeStore[snapshotTierState](srv.DB(), "ec2_snapshot_tiers")
	ec2VolAutoEnableIO = sim.MakeStore[bool](srv.DB(), "ec2_volume_auto_enable_io")

	r.Register("EnableEbsEncryptionByDefault", handleEnableEbsEncryptionByDefault)
	r.Register("DisableEbsEncryptionByDefault", handleDisableEbsEncryptionByDefault)
	r.Register("GetEbsEncryptionByDefault", handleGetEbsEncryptionByDefault)
	r.Register("ModifyEbsDefaultKmsKeyId", handleModifyEbsDefaultKmsKeyId)
	r.Register("GetEbsDefaultKmsKeyId", handleGetEbsDefaultKmsKeyId)
	r.Register("ResetEbsDefaultKmsKeyId", handleResetEbsDefaultKmsKeyId)

	r.Register("EnableFastSnapshotRestores", handleEnableFastSnapshotRestores)
	r.Register("DisableFastSnapshotRestores", handleDisableFastSnapshotRestores)
	r.Register("DescribeFastSnapshotRestores", handleDescribeFastSnapshotRestores)

	r.Register("ModifySnapshotTier", handleModifySnapshotTier)
	r.Register("RestoreSnapshotTier", handleRestoreSnapshotTier)

	r.Register("EnableSnapshotBlockPublicAccess", handleEnableSnapshotBlockPublicAccess)
	r.Register("DisableSnapshotBlockPublicAccess", handleDisableSnapshotBlockPublicAccess)
	r.Register("GetSnapshotBlockPublicAccessState", handleGetSnapshotBlockPublicAccessState)

	r.Register("DescribeVolumeAttribute", handleDescribeVolumeAttribute)
	r.Register("ModifyVolumeAttribute", handleModifyVolumeAttribute)
}

func handleEnableEbsEncryptionByDefault(w http.ResponseWriter, r *http.Request) {
	ec2EBSEncryption.Upsert("account", func(state *ebsEncryptionState) {
		state.EnabledByDefault = true
	})
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<EnableEbsEncryptionByDefaultResponse %s><requestId>%s</requestId><ebsEncryptionByDefault>%t</ebsEncryptionByDefault></EnableEbsEncryptionByDefaultResponse>`,
		ec2Xmlns(), sim.NewUUID(), true)
}

func handleDisableEbsEncryptionByDefault(w http.ResponseWriter, r *http.Request) {
	ec2EBSEncryption.Upsert("account", func(state *ebsEncryptionState) {
		state.EnabledByDefault = false
	})
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DisableEbsEncryptionByDefaultResponse %s><requestId>%s</requestId><ebsEncryptionByDefault>%t</ebsEncryptionByDefault></DisableEbsEncryptionByDefaultResponse>`,
		ec2Xmlns(), sim.NewUUID(), false)
}

func handleGetEbsEncryptionByDefault(w http.ResponseWriter, r *http.Request) {
	state, _ := ec2EBSEncryption.Get("account")
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetEbsEncryptionByDefaultResponse %s><requestId>%s</requestId><ebsEncryptionByDefault>%t</ebsEncryptionByDefault><sseType>sse-ebs</sseType></GetEbsEncryptionByDefaultResponse>`,
		ec2Xmlns(), sim.NewUUID(), state.EnabledByDefault)
}

func handleModifyEbsDefaultKmsKeyId(w http.ResponseWriter, r *http.Request) {
	keyID := r.FormValue("KmsKeyId")
	if keyID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter KmsKeyId", http.StatusBadRequest)
		return
	}
	ec2EBSEncryption.Upsert("account", func(state *ebsEncryptionState) {
		state.CustomerDefaultKeyID = keyID
	})
	state, _ := ec2EBSEncryption.Get("account")
	out := state.defaultKeyID()
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ModifyEbsDefaultKmsKeyIdResponse %s><requestId>%s</requestId><kmsKeyId>%s</kmsKeyId></ModifyEbsDefaultKmsKeyIdResponse>`,
		ec2Xmlns(), sim.NewUUID(), xmlEscape(out))
}

func handleGetEbsDefaultKmsKeyId(w http.ResponseWriter, r *http.Request) {
	state, _ := ec2EBSEncryption.Get("account")
	out := state.defaultKeyID()
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetEbsDefaultKmsKeyIdResponse %s><requestId>%s</requestId><kmsKeyId>%s</kmsKeyId></GetEbsDefaultKmsKeyIdResponse>`,
		ec2Xmlns(), sim.NewUUID(), xmlEscape(out))
}

func handleResetEbsDefaultKmsKeyId(w http.ResponseWriter, r *http.Request) {
	ec2EBSEncryption.Upsert("account", func(state *ebsEncryptionState) {
		state.CustomerDefaultKeyID = ""
	})
	state, _ := ec2EBSEncryption.Get("account")
	out := state.defaultKeyID()
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ResetEbsDefaultKmsKeyIdResponse %s><requestId>%s</requestId><kmsKeyId>%s</kmsKeyId></ResetEbsDefaultKmsKeyIdResponse>`,
		ec2Xmlns(), sim.NewUUID(), xmlEscape(out))
}

func fsrKey(snapID, az string) string { return snapID + "|" + az }

func handleEnableFastSnapshotRestores(w http.ResponseWriter, r *http.Request) {
	azs := ec2ParamList(r, "AvailabilityZone")
	snaps := ec2ParamList(r, "SourceSnapshotId")
	if len(azs) == 0 || len(snaps) == 0 {
		ec2ErrorXML(w, "MissingParameter", "AvailabilityZone and SourceSnapshotId are required", http.StatusBadRequest)
		return
	}
	type succ struct {
		snapID, az string
		f          *fastSnapshotRestore
	}
	type errItem struct {
		snapID, az, code, msg string
	}
	var successful []succ
	var unsuccessful []errItem
	now := ec2FSRNow().UTC()
	var started []fastSnapshotRestore
	for _, snapID := range snaps {
		snap, exists := ec2Snapshots.Get(snapID)
		for _, az := range azs {
			if !exists {
				unsuccessful = append(unsuccessful, errItem{snapID, az, "InvalidSnapshot.NotFound", "The snapshot does not exist."})
				continue
			}
			if snap.VolumeSize > ec2FSRMaxSnapshotGiB {
				unsuccessful = append(unsuccessful, errItem{snapID, az, "InvalidParameterValue", "Fast snapshot restore can be enabled on snapshots with a size of 16 TiB or less."})
				continue
			}
			if f, ok := ec2FSR.Get(fsrKey(snapID, az)); ok && f.State != "disabled" && f.State != "disabling" {
				successful = append(successful, succ{snapID, az, &f})
				continue
			}
			f := fastSnapshotRestore{
				SnapshotID:            snapID,
				AvailabilityZone:      az,
				State:                 "enabling",
				StateTransitionReason: "Client.UserInitiated",
				OwnerID:               awsAccountID(),
				EnablingTime:          now,
				CreditsAt:             now,
			}
			ec2FSR.Put(fsrKey(snapID, az), f)
			successful = append(successful, succ{snapID, az, &f})
			started = append(started, f)
		}
	}
	for _, f := range started {
		bg.Go(func() { ec2OptimizeFSR(f.SnapshotID, f.AvailabilityZone) })
	}
	w.Header().Set("Content-Type", "text/xml")
	var b strings.Builder
	fmt.Fprintf(&b, `<EnableFastSnapshotRestoresResponse %s><requestId>%s</requestId><successful>`, ec2Xmlns(), sim.NewUUID())
	for _, s := range successful {
		b.WriteString(fsrItemXML(*s.f))
	}
	b.WriteString(`</successful><unsuccessful>`)
	for _, e := range unsuccessful {
		fmt.Fprintf(&b, `<item><snapshotId>%s</snapshotId><fastSnapshotRestoreStateErrorSet><item><availabilityZone>%s</availabilityZone><error><code>%s</code><message>%s</message></error></item></fastSnapshotRestoreStateErrorSet></item>`,
			e.snapID, e.az, e.code, xmlEscape(e.msg))
	}
	b.WriteString(`</unsuccessful></EnableFastSnapshotRestoresResponse>`)
	_, _ = w.Write([]byte(b.String()))
}

func handleDisableFastSnapshotRestores(w http.ResponseWriter, r *http.Request) {
	azs := ec2ParamList(r, "AvailabilityZone")
	snaps := ec2ParamList(r, "SourceSnapshotId")
	if len(azs) == 0 || len(snaps) == 0 {
		ec2ErrorXML(w, "MissingParameter", "AvailabilityZone and SourceSnapshotId are required", http.StatusBadRequest)
		return
	}
	type errItem struct{ snapID, az, msg string }
	var successful []fastSnapshotRestore
	var unsuccessful []errItem
	now := ec2FSRNow().UTC()
	for _, snapID := range snaps {
		for _, az := range azs {
			key := fsrKey(snapID, az)
			f, ok := ec2FSR.Get(key)
			if !ok || f.State == "disabled" {
				unsuccessful = append(unsuccessful, errItem{snapID, az, "Fast snapshot restore is not enabled for the specified Availability Zone."})
				continue
			}
			f.State = "disabling"
			f.StateTransitionReason = "Client.UserInitiated"
			f.DisablingTime = now
			ec2FSR.Put(key, f)
			successful = append(successful, f)
			bg.Go(func() { ec2DisableFSR(snapID, az) })
		}
	}
	w.Header().Set("Content-Type", "text/xml")
	var b strings.Builder
	fmt.Fprintf(&b, `<DisableFastSnapshotRestoresResponse %s><requestId>%s</requestId><successful>`, ec2Xmlns(), sim.NewUUID())
	for _, s := range successful {
		b.WriteString(fsrItemXML(s))
	}
	b.WriteString(`</successful><unsuccessful>`)
	for _, e := range unsuccessful {
		fmt.Fprintf(&b, `<item><snapshotId>%s</snapshotId><fastSnapshotRestoreStateErrorSet><item><availabilityZone>%s</availabilityZone><error><code>InvalidParameterValue</code><message>%s</message></error></item></fastSnapshotRestoreStateErrorSet></item>`,
			e.snapID, e.az, xmlEscape(e.msg))
	}
	b.WriteString(`</unsuccessful></DisableFastSnapshotRestoresResponse>`)
	_, _ = w.Write([]byte(b.String()))
}

func handleDescribeFastSnapshotRestores(w http.ResponseWriter, r *http.Request) {
	filters := ec2Filters(r)
	var items []fastSnapshotRestore
	items = append(items, ec2FSR.List()...)
	var matched []fastSnapshotRestore
	for _, f := range items {
		if !fsrMatchesFilters(f, filters) {
			continue
		}
		matched = append(matched, f)
	}
	sort.Slice(matched, func(i, j int) bool {
		if matched[i].SnapshotID != matched[j].SnapshotID {
			return matched[i].SnapshotID < matched[j].SnapshotID
		}
		return matched[i].AvailabilityZone < matched[j].AvailabilityZone
	})
	w.Header().Set("Content-Type", "text/xml")
	var b strings.Builder
	fmt.Fprintf(&b, `<DescribeFastSnapshotRestoresResponse %s><requestId>%s</requestId><fastSnapshotRestoreSet>`, ec2Xmlns(), sim.NewUUID())
	for _, f := range matched {
		b.WriteString(fsrItemXML(f))
	}
	b.WriteString(`</fastSnapshotRestoreSet></DescribeFastSnapshotRestoresResponse>`)
	_, _ = w.Write([]byte(b.String()))
}

func fsrMatchesFilters(f fastSnapshotRestore, filters map[string][]string) bool {
	for name, vals := range filters {
		switch name {
		case "snapshot-id":
			if !ec2StrInValues(f.SnapshotID, vals) {
				return false
			}
		case "availability-zone":
			if !ec2StrInValues(f.AvailabilityZone, vals) {
				return false
			}
		case "state":
			if !ec2StrInValues(f.State, vals) {
				return false
			}
		case "owner-id":
			if !ec2StrInValues(f.OwnerID, vals) {
				return false
			}
		}
	}
	return true
}

func fsrTimeXML(tag string, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return fmt.Sprintf("<%s>%s</%s>", tag, t.Format(time.RFC3339), tag)
}

func fsrItemXML(f fastSnapshotRestore) string {
	var b strings.Builder
	b.WriteString("<item>")
	fmt.Fprintf(&b, "<snapshotId>%s</snapshotId>", f.SnapshotID)
	fmt.Fprintf(&b, "<availabilityZone>%s</availabilityZone>", f.AvailabilityZone)
	fmt.Fprintf(&b, "<state>%s</state>", f.State)
	fmt.Fprintf(&b, "<stateTransitionReason>%s</stateTransitionReason>", xmlEscape(f.StateTransitionReason))
	fmt.Fprintf(&b, "<ownerId>%s</ownerId>", f.OwnerID)
	b.WriteString(fsrTimeXML("enablingTime", f.EnablingTime))
	b.WriteString(fsrTimeXML("optimizingTime", f.OptimizingTime))
	b.WriteString(fsrTimeXML("enabledTime", f.EnabledTime))
	b.WriteString(fsrTimeXML("disablingTime", f.DisablingTime))
	b.WriteString(fsrTimeXML("disabledTime", f.DisabledTime))
	b.WriteString("</item>")
	return b.String()
}

func handleModifySnapshotTier(w http.ResponseWriter, r *http.Request) {
	snapID := r.FormValue("SnapshotId")
	if snapID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter SnapshotId", http.StatusBadRequest)
		return
	}
	if _, ok := ec2Snapshots.Get(snapID); !ok {
		ec2ErrorXML(w, "InvalidSnapshot.NotFound", fmt.Sprintf("The snapshot %q does not exist", snapID), http.StatusBadRequest)
		return
	}
	tier := r.FormValue("StorageTier")
	if tier != "archive" {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Value (%s) for parameter StorageTier is invalid. The only supported value is archive.", tier), http.StatusBadRequest)
		return
	}
	now := time.Now().UTC()
	ec2SnapTier.Put(snapID, snapshotTierState{StorageTier: "archive", TieringStartTime: now})
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ModifySnapshotTierResponse %s><requestId>%s</requestId><snapshotId>%s</snapshotId><tieringStartTime>%s</tieringStartTime></ModifySnapshotTierResponse>`,
		ec2Xmlns(), sim.NewUUID(), snapID, now.Format(time.RFC3339))
}

func handleRestoreSnapshotTier(w http.ResponseWriter, r *http.Request) {
	snapID := r.FormValue("SnapshotId")
	if snapID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter SnapshotId", http.StatusBadRequest)
		return
	}
	if _, ok := ec2Snapshots.Get(snapID); !ok {
		ec2ErrorXML(w, "InvalidSnapshot.NotFound", fmt.Sprintf("The snapshot %q does not exist", snapID), http.StatusBadRequest)
		return
	}
	permanent := ec2BoolStr(r.FormValue("PermanentRestore"))
	restoreDays := ec2AtoiOr(r.FormValue("TemporaryRestoreDays"), 0)
	if !permanent && restoreDays <= 0 {
		ec2ErrorXML(w, "InvalidParameterValue", "Either PermanentRestore or TemporaryRestoreDays must be specified.", http.StatusBadRequest)
		return
	}
	now := time.Now().UTC()
	st, _ := ec2SnapTier.Get(snapID)
	st.StorageTier = "standard"
	st.RestoreStartTime = now
	if permanent {
		st.RestoreExpiry = time.Time{}
	} else {
		st.RestoreExpiry = now.AddDate(0, 0, restoreDays)
	}
	ec2SnapTier.Put(snapID, st)
	w.Header().Set("Content-Type", "text/xml")
	var b strings.Builder
	fmt.Fprintf(&b, `<RestoreSnapshotTierResponse %s><requestId>%s</requestId><snapshotId>%s</snapshotId><restoreStartTime>%s</restoreStartTime>`,
		ec2Xmlns(), sim.NewUUID(), snapID, now.Format(time.RFC3339))
	if !permanent {
		fmt.Fprintf(&b, "<restoreDuration>%d</restoreDuration>", restoreDays)
	}
	fmt.Fprintf(&b, "<isPermanentRestore>%t</isPermanentRestore></RestoreSnapshotTierResponse>", permanent)
	_, _ = w.Write([]byte(b.String()))
}

func handleEnableSnapshotBlockPublicAccess(w http.ResponseWriter, r *http.Request) {
	state := r.FormValue("State")
	if state != "block-all-sharing" && state != "block-new-sharing" {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Value (%s) for parameter State is invalid. Valid values are block-all-sharing and block-new-sharing.", state), http.StatusBadRequest)
		return
	}
	ec2SnapshotBPA.Put("account", state)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<EnableSnapshotBlockPublicAccessResponse %s><requestId>%s</requestId><state>%s</state></EnableSnapshotBlockPublicAccessResponse>`,
		ec2Xmlns(), sim.NewUUID(), state)
}

func handleDisableSnapshotBlockPublicAccess(w http.ResponseWriter, r *http.Request) {
	ec2SnapshotBPA.Put("account", "unblocked")
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DisableSnapshotBlockPublicAccessResponse %s><requestId>%s</requestId><state>unblocked</state></DisableSnapshotBlockPublicAccessResponse>`,
		ec2Xmlns(), sim.NewUUID())
}

func handleGetSnapshotBlockPublicAccessState(w http.ResponseWriter, r *http.Request) {
	state, _ := ec2SnapshotBPA.Get("account")
	if state == "" {
		state = "unblocked"
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<GetSnapshotBlockPublicAccessStateResponse %s><requestId>%s</requestId><state>%s</state><managedBy>account</managedBy></GetSnapshotBlockPublicAccessStateResponse>`,
		ec2Xmlns(), sim.NewUUID(), state)
}

func handleDescribeVolumeAttribute(w http.ResponseWriter, r *http.Request) {
	volID := r.FormValue("VolumeId")
	attr := r.FormValue("Attribute")
	if volID == "" || attr == "" {
		ec2ErrorXML(w, "MissingParameter", "VolumeId and Attribute are required", http.StatusBadRequest)
		return
	}
	if _, ok := ec2Volumes.Get(volID); !ok {
		ec2ErrorXML(w, "InvalidVolume.NotFound", fmt.Sprintf("The volume %q does not exist", volID), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/xml")
	var b strings.Builder
	fmt.Fprintf(&b, `<DescribeVolumeAttributeResponse %s><requestId>%s</requestId><volumeId>%s</volumeId>`,
		ec2Xmlns(), sim.NewUUID(), volID)
	switch attr {
	case "autoEnableIO":
		val, _ := ec2VolAutoEnableIO.Get(volID)
		fmt.Fprintf(&b, "<autoEnableIO><value>%t</value></autoEnableIO>", val)
	case "productCodes":
		b.WriteString("<productCodes/>")
	default:
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Value (%s) for parameter Attribute is invalid.", attr), http.StatusBadRequest)
		return
	}
	b.WriteString("</DescribeVolumeAttributeResponse>")
	_, _ = w.Write([]byte(b.String()))
}

func handleModifyVolumeAttribute(w http.ResponseWriter, r *http.Request) {
	volID := r.FormValue("VolumeId")
	if volID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter VolumeId", http.StatusBadRequest)
		return
	}
	if _, ok := ec2Volumes.Get(volID); !ok {
		ec2ErrorXML(w, "InvalidVolume.NotFound", fmt.Sprintf("The volume %q does not exist", volID), http.StatusBadRequest)
		return
	}
	if v := r.FormValue("AutoEnableIO.Value"); v != "" {
		ec2VolAutoEnableIO.Put(volID, ec2BoolStr(v))
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ModifyVolumeAttributeResponse %s><requestId>%s</requestId><return>true</return></ModifyVolumeAttributeResponse>`,
		ec2Xmlns(), sim.NewUUID())
}

// A fast snapshot restore stages the snapshot's data in its Availability
// Zone while optimizing and is enabled once the copy is in place; volumes
// created there from the snapshot hydrate from that copy.
func ebsFSRHostDir(snapshotID, az string) string {
	return filepath.Join(ebsHostRoot(), "fast-snapshot-restores", snapshotID, az)
}

// The credit bucket fills at MIN(10, 1024 ÷ size GiB) credits an hour up to
// MAX(1, MIN(10, 1024 ÷ size GiB)), starting empty, as
// volume-creation-credits states.
func fsrCreditRate(sizeGiB int) (perHour, capacity float64) {
	if sizeGiB < 1 {
		sizeGiB = 1
	}
	perHour = math.Min(10, 1024/float64(sizeGiB))
	return perHour, math.Max(1, perHour)
}

// A unit test moves the clock the credit bucket fills by.
var ec2FSRNow = time.Now

const ec2FSRMaxSnapshotGiB = 16 * 1024

func (f *fastSnapshotRestore) credits(sizeGiB int, now time.Time) float64 {
	perHour, capacity := fsrCreditRate(sizeGiB)
	return math.Min(capacity, f.Credits+perHour*now.Sub(f.CreditsAt).Hours())
}

// Optimizes behind the request: stages the snapshot's data, then enables.
func ec2OptimizeFSR(snapshotID, az string) {
	key := fsrKey(snapshotID, az)
	ec2FSR.Update(key, func(f *fastSnapshotRestore) {
		if f.State == "enabling" {
			f.State = "optimizing"
			f.StateTransitionReason = "Client.UserInitiated - Lifecycle state transition"
			f.OptimizingTime = ec2FSRNow().UTC()
		}
	})
	err := ec2AwaitSnapshotCaptured(context.Background(), snapshotID)
	snap, ok := ec2Snapshots.Get(snapshotID)
	switch {
	case err != nil:
	case !ok:
		err = fmt.Errorf("the snapshot %s no longer exists", snapshotID)
	case snap.State != "completed":
		err = fmt.Errorf("the snapshot %s is %s", snapshotID, snap.State)
	case snap.HostPath != "":
		err = sparse.CopyTree(ebsFSRHostDir(snapshotID, az), snap.HostPath)
	}
	optimized := false
	ec2FSR.Update(key, func(f *fastSnapshotRestore) {
		if f.State != "optimizing" {
			return
		}
		optimized = err == nil
		if err != nil {
			f.State = "disabling"
			f.StateTransitionReason = "Server.InternalError - " + err.Error()
			f.DisablingTime = ec2FSRNow().UTC()
			return
		}
		f.State = "enabled"
		f.EnabledTime = ec2FSRNow().UTC()
	})
	if !optimized {
		ec2DisableFSR(snapshotID, az)
	}
}

// Removes the staged copy, then reports disabled.
func ec2DisableFSR(snapshotID, az string) {
	if err := os.RemoveAll(ebsFSRHostDir(snapshotID, az)); err != nil {
		log.Printf("Amazon EC2: remove fast snapshot restore of %s in %s: %v", snapshotID, az, err)
	}
	ec2FSR.Update(fsrKey(snapshotID, az), func(f *fastSnapshotRestore) {
		if f.State == "disabling" {
			f.State = "disabled"
			f.DisabledTime = ec2FSRNow().UTC()
		}
	})
}

// Takes one credit from an enabled fast snapshot restore and returns the
// staged copy a volume hydrates from.
func ec2TakeFSRCredit(snapshotID, az string, sizeGiB int) (string, bool) {
	taken := false
	ec2FSR.Update(fsrKey(snapshotID, az), func(f *fastSnapshotRestore) {
		if f.State != "enabled" {
			return
		}
		now := ec2FSRNow().UTC()
		credits := f.credits(sizeGiB, now)
		if credits < 1 {
			return
		}
		f.Credits, f.CreditsAt, taken = credits-1, now, true
	})
	return ebsFSRHostDir(snapshotID, az), taken
}
