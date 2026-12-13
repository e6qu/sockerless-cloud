package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
	"github.com/e6qu/sockerless-cloud/sim/signals"
	"github.com/e6qu/sockerless-cloud/sim/sparse"
)

func handleDescribeVolumes(w http.ResponseWriter, r *http.Request) {
	volumeIDs := ec2ParamList(r, "VolumeId")
	for _, id := range volumeIDs {
		if _, ok := ec2Volumes.Get(id); !ok {
			ec2ErrorXML(w, "InvalidVolume.NotFound", fmt.Sprintf("The volume %q does not exist", id), http.StatusBadRequest)
			return
		}
	}
	filters := ec2Filters(r)
	volumes := make([]EC2Volume, 0)
	for _, vol := range ec2Volumes.List() {
		if len(volumeIDs) > 0 && !ec2StrInValues(vol.VolumeId, volumeIDs) {
			continue
		}
		if !ec2VolumeMatchesFilters(vol, filters) {
			continue
		}
		volumes = append(volumes, vol)
	}
	// Paginate only the list form, not explicit VolumeIds; sort by id for a stable
	// cursor.
	nextToken := ""
	if len(volumeIDs) == 0 {
		paged, pageNext, pageOK := awsKeyPage(w, ec2BadToken, volumes, func(it EC2Volume) string { return it.VolumeId }, r.FormValue("NextToken"), ec2AtoiOr(r.FormValue("MaxResults"), 0), 0)
		if !pageOK {
			return
		}
		volumes, nextToken = paged, pageNext
	}
	var items strings.Builder
	for _, vol := range volumes {
		items.WriteString(ec2VolumeXML(vol))
	}
	nextTokenXML := ""
	if nextToken != "" {
		nextTokenXML = "<nextToken>" + nextToken + "</nextToken>"
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DescribeVolumesResponse %s>
  <requestId>%s</requestId>
  <volumeSet>%s</volumeSet>%s
</DescribeVolumesResponse>`, ec2Xmlns(), sim.NewUUID(), items.String(), nextTokenXML)
}

// Keep the data in the engine rather than on the simulator's filesystem, so
// sibling task containers reach it wherever the simulator runs.
func ebsECSDockerVolumeName(volumeID string) string {
	return "sockerless-ebs-" + volumeID
}

func ebsSnapshotDockerVolumeName(snapshotID string) string {
	return "sockerless-snap-" + snapshotID
}

// An already-removed volume is not an error.
func ebsRemoveDockerVolume(name string) {
	if name == "" {
		return
	}
	if sim.DockerClient() == nil {
		// SIM_RUNTIME=process backs the volume with a host path; there is no engine
		// volume.
		return
	}
	_ = sim.RemoveVolume(name)
}

// Docker creates the destination volume if missing.
func ebsCopyDockerVolumes(ctx context.Context, srcVolume, dstVolume string) error {
	handle, err := sim.StartContainerSyncContext(ctx, sim.ContainerConfig{
		Image:        "mirror.gcr.io/library/alpine:latest",
		Architecture: "linux/" + runtime.GOARCH,
		Command:      []string{"sh", "-c", "cp -a /src/. /dst/"},
		Binds: []string{
			srcVolume + ":/src:ro",
			dstVolume + ":/dst",
		},
		// No timeout: the copy takes as long as the data does. Amazon EBS has no such
		// deadline either; callers bound it through the lifecycle they own.
		Timeout: 0,
	}, discardLogSink{})
	if err != nil {
		return fmt.Errorf("start volume copy container: %w", err)
	}
	res := handle.Wait()
	if res.Error != nil {
		return fmt.Errorf("volume copy: %w", res.Error)
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("volume copy exited with code %d", res.ExitCode)
	}
	return nil
}

// SIM_EBS_DATA_DIR, else <SIM_DATA_DIR>/ebs so contents survive a restart,
// else a temporary directory.
func ebsHostRoot() string {
	return sim.ScopedDataDir("SIM_EBS_DATA_DIR", "ebs", "sockerless-sim-ebs")
}

func ebsVolumeHostDirPath(volumeID string) string {
	return filepath.Join(ebsHostRoot(), "volumes", volumeID)
}

func ebsSnapshotHostDirPath(snapshotID string) string {
	return filepath.Join(ebsHostRoot(), "snapshots", snapshotID)
}

func EBSVolumeHostDir(volumeID string) string {
	dir := ebsVolumeHostDirPath(volumeID)
	_ = os.MkdirAll(dir, 0o777)
	return dir
}

func ebsPrepareVolumeHostPath(vol *EC2Volume) error {
	if vol.HostPath == "" {
		vol.HostPath = ebsVolumeHostDirPath(vol.VolumeId)
	}
	return os.MkdirAll(vol.HostPath, 0o777)
}

func ec2VolumeXML(vol EC2Volume) string {
	fast := ""
	if vol.SnapshotId != "" {
		fast = fmt.Sprintf("<fastRestored>%t</fastRestored>", vol.FastRestored)
	}
	return "<item>" + ec2VolumeFieldsXML(vol) + fast + "</item>"
}

func ec2VolumeFieldsXML(vol EC2Volume) string {
	var attachments strings.Builder
	if len(vol.Attachments) == 0 {
		attachments.WriteString("<attachmentSet/>")
	} else {
		attachments.WriteString("<attachmentSet>")
		for _, att := range vol.Attachments {
			fmt.Fprintf(&attachments, `<item><volumeId>%s</volumeId><instanceId>%s</instanceId><device>%s</device><status>%s</status><attachTime>%s</attachTime><deleteOnTermination>%t</deleteOnTermination></item>`,
				att.VolumeId, att.InstanceId, att.Device, att.State, att.AttachTime, att.DeleteOnTermination)
		}
		attachments.WriteString("</attachmentSet>")
	}
	perf := ""
	if vol.Iops > 0 {
		perf += fmt.Sprintf("<iops>%d</iops>", vol.Iops)
	}
	if vol.Throughput > 0 {
		perf += fmt.Sprintf("<throughput>%d</throughput>", vol.Throughput)
	}
	if vol.KmsKeyId != "" {
		perf += fmt.Sprintf("<kmsKeyId>%s</kmsKeyId>", vol.KmsKeyId)
	}
	return fmt.Sprintf(`
    <volumeId>%s</volumeId>
    <size>%d</size>
    <snapshotId>%s</snapshotId>
    <availabilityZone>%s</availabilityZone>
    <status>%s</status>
    <createTime>%s</createTime>
    %s
    <volumeType>%s</volumeType>%s
    <encrypted>%t</encrypted>
    <multiAttachEnabled>%t</multiAttachEnabled>
    %s
  `, vol.VolumeId, vol.Size, vol.SnapshotId, vol.AvailabilityZone, vol.State, vol.CreateTime,
		attachments.String(), vol.VolumeType, perf, vol.Encrypted, vol.MultiAttachEnabled, writeTagSetXML(vol.Tags))
}

// gp3 defaults to 3000/125; gp2 derives IOPS from size; io1 and io2 use the
// requested IOPS; st1, sc1 and standard have neither.
func ec2ResolveVolumePerformance(volType string, size, reqIops, reqThroughput int) (iops, throughput int) {
	switch volType {
	case "gp3":
		iops = reqIops
		if iops == 0 {
			iops = 3000
		}
		throughput = reqThroughput
		if throughput == 0 {
			throughput = 125
		}
	case "gp2":
		iops = 3 * size
		if iops < 100 {
			iops = 100
		}
		if iops > 16000 {
			iops = 16000
		}
	case "io1", "io2":
		iops = reqIops
	}
	return iops, throughput
}

func ec2VolumeMatchesFilters(vol EC2Volume, filters map[string][]string) bool {
	for name, vals := range filters {
		switch name {
		case "volume-id":
			if !ec2StrInValues(vol.VolumeId, vals) {
				return false
			}
		case "volume-type":
			if !ec2StrInValues(vol.VolumeType, vals) {
				return false
			}
		case "status":
			if !ec2StrInValues(vol.State, vals) {
				return false
			}
		case "availability-zone":
			if !ec2StrInValues(vol.AvailabilityZone, vals) {
				return false
			}
		case "snapshot-id":
			if !ec2StrInValues(vol.SnapshotId, vals) {
				return false
			}
		case "encrypted":
			if (ec2StrInValues("true", vals)) != vol.Encrypted {
				return false
			}
		case "attachment.instance-id":
			if !ec2VolumeHasAttachment(vol, func(a EC2VolumeAttachment) bool { return ec2StrInValues(a.InstanceId, vals) }) {
				return false
			}
		default:
			if handled, match := ec2TagFilterMatch(name, vals, vol.Tags); handled && !match {
				return false
			}
		}
	}
	return true
}

func ec2VolumeHasAttachment(vol EC2Volume, pred func(EC2VolumeAttachment) bool) bool {
	for _, a := range vol.Attachments {
		if pred(a) {
			return true
		}
	}
	return false
}

func handleCreateVolume(w http.ResponseWriter, r *http.Request) {
	// AvailabilityZone is required; Amazon EC2 does not default it.
	az := r.FormValue("AvailabilityZone")
	if az == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter availability_zone", http.StatusBadRequest)
		return
	}
	size := 8
	if v := r.FormValue("Size"); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &size); err != nil || size < 1 {
			ec2ErrorXML(w, "InvalidParameterValue", "Size must be a positive integer", http.StatusBadRequest)
			return
		}
	}
	snapshotID := r.FormValue("SnapshotId")
	var snapshotHostPath string
	if snapshotID != "" {
		ec2SettleSnapshot(snapshotID)
		snap, ok := ec2Snapshots.Get(snapshotID)
		if !ok {
			ec2ErrorXML(w, "InvalidSnapshot.NotFound", fmt.Sprintf("The snapshot %q does not exist", snapshotID), http.StatusBadRequest)
			return
		}
		if snap.State != "completed" {
			ec2ErrorXML(w, "IncorrectState", fmt.Sprintf("The snapshot %q is not completed", snapshotID), http.StatusBadRequest)
			return
		}
		if size < snap.VolumeSize {
			size = snap.VolumeSize
		}
		snapshotHostPath = snap.HostPath
	}
	fastRestored := false
	if snapshotID != "" {
		if staged, ok := ec2TakeFSRCredit(snapshotID, az, size); ok {
			fastRestored = true
			if snapshotHostPath != "" {
				snapshotHostPath = staged
			}
		}
	}
	volType := r.FormValue("VolumeType")
	if volType == "" {
		volType = "gp3"
	}
	iops, throughput := ec2ResolveVolumePerformance(volType, size,
		ec2AtoiOr(r.FormValue("Iops"), 0), ec2AtoiOr(r.FormValue("Throughput"), 0))
	vol := EC2Volume{
		VolumeId:           ec2ID("vol"),
		Size:               size,
		SnapshotId:         snapshotID,
		AvailabilityZone:   az,
		State:              "available",
		CreateTime:         time.Now().UTC().Format(time.RFC3339),
		VolumeType:         volType,
		Iops:               iops,
		Throughput:         throughput,
		KmsKeyId:           r.FormValue("KmsKeyId"),
		Encrypted:          r.FormValue("Encrypted") == "true" || r.FormValue("KmsKeyId") != "",
		MultiAttachEnabled: r.FormValue("MultiAttachEnabled") == "true",
		FastRestored:       fastRestored,
		Tags:               parseTags(r),
	}
	if err := ebsPrepareVolumeHostPath(&vol); err != nil {
		ec2ErrorXML(w, "InternalError", fmt.Sprintf("could not create volume data path: %v", err), http.StatusInternalServerError)
		return
	}
	// A volume from a snapshot answers creating and hydrates behind the response,
	// becoming available once its data is in place.
	if snapshotHostPath != "" {
		vol.State = "creating"
	}
	ec2Volumes.Put(vol.VolumeId, vol)
	if snapshotHostPath != "" {
		ec2HydrateVolume(vol.VolumeId, vol.HostPath, snapshotHostPath)
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreateVolumeResponse %s><requestId>%s</requestId>%s</CreateVolumeResponse>`,
		ec2Xmlns(), sim.NewUUID(), ec2VolumeFieldsXML(vol))
}

// ec2VolumeHydrations announces a volume when its copy ends.
var (
	ec2VolumeHydrationsMu sync.Mutex
	ec2VolumeHydrating    = map[string]bool{}
	ec2VolumeHydrations   = signals.New[string]()
)

// A failed copy puts the volume in error.
func ec2HydrateVolume(volumeID, destination, source string) {
	ec2VolumeHydrationsMu.Lock()
	ec2VolumeHydrating[volumeID] = true
	ec2VolumeHydrationsMu.Unlock()
	finish := func() {
		ec2VolumeHydrationsMu.Lock()
		delete(ec2VolumeHydrating, volumeID)
		ec2VolumeHydrationsMu.Unlock()
		ec2VolumeHydrations.Announce(volumeID)
	}
	hydrate := func() {
		if err := sparse.CopyTree(destination, source); err != nil {
			log.Printf("Amazon EC2: restore snapshot data into %s: %v", volumeID, err)
			ec2Volumes.Update(volumeID, func(vol *EC2Volume) { vol.State = "error" })
			return
		}
		ec2Volumes.Update(volumeID, func(vol *EC2Volume) {
			if vol.State == "creating" {
				vol.State = "available"
			}
		})
	}
	run, ok := bg.Handoff(hydrate)
	if !ok {
		hydrate()
		finish()
		return
	}
	go func() {
		defer finish()
		run()
	}()
}

// Returns at once for a volume that is not hydrating.
func ec2AwaitVolumeHydrated(ctx context.Context, volumeID string) error {
	return ec2VolumeHydrations.Await(ctx, volumeID, func() bool {
		ec2VolumeHydrationsMu.Lock()
		defer ec2VolumeHydrationsMu.Unlock()
		return !ec2VolumeHydrating[volumeID]
	})
}

func handleAttachVolume(w http.ResponseWriter, r *http.Request) {
	volID := r.FormValue("VolumeId")
	instanceID := r.FormValue("InstanceId")
	device := r.FormValue("Device")
	if device == "" {
		device = "/dev/sdf"
	}
	vol, ok := ec2Volumes.Get(volID)
	if !ok {
		ec2ErrorXML(w, "InvalidVolume.NotFound", fmt.Sprintf("The volume %q does not exist", volID), http.StatusBadRequest)
		return
	}
	if _, ok := ec2Instances.Get(instanceID); !ok {
		ec2ErrorXML(w, "InvalidInstanceID.NotFound", fmt.Sprintf("The instance ID '%s' does not exist", instanceID), http.StatusBadRequest)
		return
	}
	if len(vol.Attachments) > 0 {
		ec2ErrorXML(w, "IncorrectState", "Volume is already attached", http.StatusBadRequest)
		return
	}
	att := EC2VolumeAttachment{
		VolumeId:   volID,
		InstanceId: instanceID,
		Device:     device,
		State:      "attached",
		AttachTime: time.Now().UTC().Format(time.RFC3339),
	}
	vol.State = "in-use"
	vol.Attachments = []EC2VolumeAttachment{att}
	ec2Volumes.Put(volID, vol)
	ec2AttachmentResponse(w, "AttachVolume", att)
}

func handleDetachVolume(w http.ResponseWriter, r *http.Request) {
	volID := r.FormValue("VolumeId")
	vol, ok := ec2Volumes.Get(volID)
	if !ok {
		ec2ErrorXML(w, "InvalidVolume.NotFound", fmt.Sprintf("The volume %q does not exist", volID), http.StatusBadRequest)
		return
	}
	if len(vol.Attachments) == 0 {
		ec2ErrorXML(w, "IncorrectState", "Volume is not attached", http.StatusBadRequest)
		return
	}
	att := vol.Attachments[0]
	att.State = "detached"
	vol.Attachments = nil
	vol.State = "available"
	ec2Volumes.Put(volID, vol)
	ec2AttachmentResponse(w, "DetachVolume", att)
}

func ec2AttachmentResponse(w http.ResponseWriter, action string, att EC2VolumeAttachment) {
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<%sResponse %s><requestId>%s</requestId><volumeId>%s</volumeId><instanceId>%s</instanceId><device>%s</device><status>%s</status><attachTime>%s</attachTime></%sResponse>`,
		action, ec2Xmlns(), sim.NewUUID(), att.VolumeId, att.InstanceId, att.Device, att.State, att.AttachTime, action)
}

func handleDeleteVolume(w http.ResponseWriter, r *http.Request) {
	volID := r.FormValue("VolumeId")
	vol, ok := ec2Volumes.Get(volID)
	if !ok {
		ec2ErrorXML(w, "InvalidVolume.NotFound", fmt.Sprintf("The volume %q does not exist", volID), http.StatusBadRequest)
		return
	}
	if len(vol.Attachments) > 0 {
		ec2ErrorXML(w, "VolumeInUse", "Volume is in-use", http.StatusBadRequest)
		return
	}
	if ec2Volumes.Delete(volID) {
		ec2DiscardVolume(vol)
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DeleteVolumeResponse %s><requestId>%s</requestId><return>true</return></DeleteVolumeResponse>`, ec2Xmlns(), sim.NewUUID())
}

func handleModifyVolume(w http.ResponseWriter, r *http.Request) {
	volID := r.FormValue("VolumeId")
	vol, ok := ec2Volumes.Get(volID)
	if !ok {
		ec2ErrorXML(w, "InvalidVolume.NotFound", fmt.Sprintf("The volume %q does not exist", volID), http.StatusBadRequest)
		return
	}
	mod := EC2VolumeModification{
		VolumeId:           volID,
		ModificationState:  "completed",
		OriginalSize:       vol.Size,
		OriginalVolumeType: vol.VolumeType,
		OriginalIops:       vol.Iops,
		OriginalThroughput: vol.Throughput,
		StartTime:          time.Now().UTC().Format(time.RFC3339),
		EndTime:            time.Now().UTC().Format(time.RFC3339),
	}
	if v := r.FormValue("Size"); v != "" {
		var size int
		if _, err := fmt.Sscanf(v, "%d", &size); err != nil || size < vol.Size {
			ec2ErrorXML(w, "InvalidParameterValue", "Size must be an integer greater than or equal to the current volume size", http.StatusBadRequest)
			return
		}
		vol.Size = size
	}
	if v := r.FormValue("VolumeType"); v != "" {
		vol.VolumeType = v
	}
	if v := r.FormValue("Iops"); v != "" {
		vol.Iops = ec2AtoiOr(v, vol.Iops)
	}
	if v := r.FormValue("Throughput"); v != "" {
		vol.Throughput = ec2AtoiOr(v, vol.Throughput)
	}
	// Re-resolve after a type or size change so gp2 IOPS and gp3 defaults stay
	// consistent.
	vol.Iops, vol.Throughput = ec2ResolveVolumePerformance(vol.VolumeType, vol.Size, vol.Iops, vol.Throughput)
	mod.TargetSize, mod.TargetVolumeType, mod.TargetIops, mod.TargetThroughput = vol.Size, vol.VolumeType, vol.Iops, vol.Throughput
	ec2VolumeMods.Put(volID, mod)
	ec2Volumes.Put(volID, vol)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ModifyVolumeResponse %s><requestId>%s</requestId><volumeModification>%s</volumeModification></ModifyVolumeResponse>`,
		ec2Xmlns(), sim.NewUUID(), ec2VolumeModFieldsXML(mod))
}

func ec2VolumeModFieldsXML(m EC2VolumeModification) string {
	return fmt.Sprintf(`<volumeId>%s</volumeId><modificationState>%s</modificationState>`+
		`<targetSize>%d</targetSize><targetVolumeType>%s</targetVolumeType><targetIops>%d</targetIops><targetThroughput>%d</targetThroughput>`+
		`<originalSize>%d</originalSize><originalVolumeType>%s</originalVolumeType><originalIops>%d</originalIops><originalThroughput>%d</originalThroughput>`+
		`<progress>100</progress><startTime>%s</startTime><endTime>%s</endTime>`,
		m.VolumeId, m.ModificationState,
		m.TargetSize, m.TargetVolumeType, m.TargetIops, m.TargetThroughput,
		m.OriginalSize, m.OriginalVolumeType, m.OriginalIops, m.OriginalThroughput,
		m.StartTime, m.EndTime)
}

// terraform-provider-aws polls this after ModifyVolume until the resize is
// completed.
func handleDescribeVolumesModifications(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "VolumeId")
	mods := make([]EC2VolumeModification, 0)
	for _, mod := range ec2VolumeMods.List() {
		if len(ids) > 0 && !ec2StrInValues(mod.VolumeId, ids) {
			continue
		}
		mods = append(mods, mod)
	}
	mods, nextToken, pageOK := awsKeyPage(w, ec2BadToken, mods, func(it EC2VolumeModification) string { return it.VolumeId }, r.FormValue("NextToken"), ec2AtoiOr(r.FormValue("MaxResults"), 0), 0)
	if !pageOK {
		return
	}

	var items strings.Builder
	items.WriteString("<volumeModificationSet>")
	for _, mod := range mods {
		items.WriteString("<item>")
		items.WriteString(ec2VolumeModFieldsXML(mod))
		items.WriteString("</item>")
	}
	items.WriteString("</volumeModificationSet>")
	nextTokenXML := ""
	if nextToken != "" {
		nextTokenXML = "<nextToken>" + nextToken + "</nextToken>"
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DescribeVolumesModificationsResponse %s><requestId>%s</requestId>%s%s</DescribeVolumesModificationsResponse>`,
		ec2Xmlns(), sim.NewUUID(), items.String(), nextTokenXML)
}
