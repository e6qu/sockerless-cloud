package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
)

type EC2ReplaceRootVolumeTask struct {
	ReplaceRootVolumeTaskId  string
	InstanceId               string
	TaskState                string
	StartTime                string
	CompleteTime             string
	ImageId                  string
	SnapshotId               string
	VolumeId                 string
	DeleteReplacedRootVolume bool
	Tags                     []EC2Tag
}

// The launch's root volume takes the instance's ID suffix; a replacement
// names its own.
func ec2InstanceRootVolumeID(inst EC2Instance) string {
	if inst.RootVolumeId != "" {
		return inst.RootVolumeId
	}
	return "vol-" + strings.TrimPrefix(inst.InstanceId, "i-")
}

func ec2InstanceRootAttachment(inst EC2Instance) (volumeID, attachTime string, deleteOnTermination bool) {
	volumeID, attachTime, deleteOnTermination = ec2InstanceRootVolumeID(inst), inst.LaunchTime, true
	if vol, ok := ec2Volumes.Get(volumeID); ok {
		for _, att := range vol.Attachments {
			if att.InstanceId == inst.InstanceId {
				return volumeID, att.AttachTime, att.DeleteOnTermination
			}
		}
	}
	return volumeID, attachTime, deleteOnTermination
}

// The OCI image that holds the root filesystem a snapshot captured: only
// CreateImage captures one.
func ec2SnapshotRootImage(snapshotID string) (string, bool) {
	if snapshotID == "" {
		return "", false
	}
	for _, img := range ec2ImagesBySnapshot.LookupAll(ec2Images, snapshotID, func(img EC2Image) []string {
		return []string{img.SnapshotId}
	}) {
		if img.State == "available" && img.ImageLocation != "" {
			return img.ImageLocation, true
		}
	}
	return "", false
}

func handleCreateReplaceRootVolumeTask(w http.ResponseWriter, r *http.Request) {
	instID := r.FormValue("InstanceId")
	if instID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter InstanceId", http.StatusBadRequest)
		return
	}
	inst, ok := ec2Instances.Get(instID)
	if !ok {
		ec2ErrorXML(w, "InvalidInstanceID.NotFound", fmt.Sprintf("The instance ID '%s' does not exist", instID), http.StatusBadRequest)
		return
	}
	if inst.State != "running" {
		ec2ErrorXML(w, "IncorrectInstanceState", fmt.Sprintf("The instance '%s' is not in the 'running' state.", instID), http.StatusBadRequest)
		return
	}
	imageID, snapshotID, volumeID := r.FormValue("ImageId"), r.FormValue("SnapshotId"), r.FormValue("VolumeId")
	sources := 0
	for _, v := range []string{imageID, snapshotID, volumeID} {
		if v != "" {
			sources++
		}
	}
	if sources > 1 {
		ec2ErrorXML(w, "InvalidParameterCombination", "Specify at most one of ImageId, SnapshotId and VolumeId.", http.StatusBadRequest)
		return
	}
	if p := ec2ReplacementSourceProblem(inst, imageID, snapshotID, volumeID); p != nil {
		ec2ErrorXML(w, p.Code, p.Message, p.Status)
		return
	}
	task := EC2ReplaceRootVolumeTask{
		ReplaceRootVolumeTaskId:  ec2ID("replacevol"),
		InstanceId:               instID,
		TaskState:                "pending",
		StartTime:                time.Now().UTC().Format(time.RFC3339),
		ImageId:                  imageID,
		SnapshotId:               snapshotID,
		VolumeId:                 volumeID,
		DeleteReplacedRootVolume: ec2BoolStr(r.FormValue("DeleteReplacedRootVolume")),
		Tags:                     parseTags(r),
	}
	ec2ReplaceRootVolumeTasks.Put(task.ReplaceRootVolumeTaskId, task)
	bg.Go(func() { ec2ReplaceRootVolume(task.ReplaceRootVolumeTaskId) })
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreateReplaceRootVolumeTaskResponse %s><requestId>%s</requestId><replaceRootVolumeTask>%s</replaceRootVolumeTask></CreateReplaceRootVolumeTaskResponse>`,
		ec2Xmlns(), sim.NewUUID(), replaceRootVolumeTaskBodyXML(task))
}

func ec2ReplacementSourceProblem(inst EC2Instance, imageID, snapshotID, volumeID string) *awsCallError {
	bad := func(code, format string, args ...any) *awsCallError {
		return &awsCallError{Status: http.StatusBadRequest, Code: code, Message: fmt.Sprintf(format, args...)}
	}
	switch {
	case imageID != "":
		img, ok := ec2LookupImage(imageID)
		if !ok {
			return bad("InvalidAMIID.NotFound", "The image id '[%s]' does not exist", imageID)
		}
		current, _ := ec2LookupImage(inst.ImageId)
		if img.Architecture != inst.Architecture || img.VirtualizationType != current.VirtualizationType {
			return bad("InvalidParameterValue", "The image %s does not have the architecture and virtualization type of instance %s.", imageID, inst.InstanceId)
		}
	case snapshotID != "":
		snap, ok := ec2Snapshots.Get(snapshotID)
		if !ok {
			return bad("InvalidSnapshot.NotFound", "The snapshot '%s' does not exist.", snapshotID)
		}
		if !slices.Contains(append([]string{ec2InstanceRootVolumeID(inst)}, inst.ReplacedRootVolumeIds...), snap.VolumeId) {
			return bad("InvalidParameterValue", "The snapshot %s was not created from a root volume of instance %s.", snapshotID, inst.InstanceId)
		}
	case volumeID != "":
		vol, ok := ec2Volumes.Get(volumeID)
		if !ok {
			return bad("InvalidVolume.NotFound", "The volume '%s' does not exist.", volumeID)
		}
		if vol.AvailabilityZone != ec2InstanceAvailabilityZone(inst) {
			return bad("InvalidVolume.ZoneMismatch", "The volume '%s' is not in the same availability zone as instance '%s'", volumeID, inst.InstanceId)
		}
		if vol.State != "available" || len(vol.Attachments) > 0 {
			return bad("IncorrectState", "The volume '%s' is not 'available'.", volumeID)
		}
		if root, ok := ec2Volumes.Get(ec2InstanceRootVolumeID(inst)); ok && root.Encrypted && !vol.Encrypted {
			return bad("InvalidParameterValue", "The volume '%s' is not encrypted, and the root volume of instance '%s' is.", volumeID, inst.InstanceId)
		}
	}
	return nil
}

func ec2SetReplaceRootVolumeTaskState(taskID, state string) {
	ec2ReplaceRootVolumeTasks.Update(taskID, func(t *EC2ReplaceRootVolumeTask) {
		t.TaskState = state
		switch state {
		case "succeeded", "failed", "failed-detached":
			t.CompleteTime = time.Now().UTC().Format(time.RFC3339)
		}
	})
}

// The AMI the instance reports and the root filesystem its replacement
// boots: a snapshot or volume boots only the root filesystem a CreateImage
// capture holds.
func ec2ReplacementRoot(task EC2ReplaceRootVolumeTask, inst EC2Instance) (imageID, rootImage, snapshotID string, ok bool) {
	switch {
	case task.ImageId != "":
		img, found := ec2LookupImage(task.ImageId)
		if !found {
			return "", "", "", false
		}
		if _, err := ec2ImageRootFS(img); err != nil {
			return "", "", "", false
		}
		return task.ImageId, "", img.SnapshotId, true
	case task.SnapshotId != "":
		ref, found := ec2SnapshotRootImage(task.SnapshotId)
		return inst.ImageId, ref, task.SnapshotId, found
	case task.VolumeId != "":
		vol, found := ec2Volumes.Get(task.VolumeId)
		if !found {
			return "", "", "", false
		}
		ref, found := ec2SnapshotRootImage(vol.SnapshotId)
		return inst.ImageId, ref, vol.SnapshotId, found
	}
	current, _ := ec2Volumes.Get(ec2InstanceRootVolumeID(inst))
	return inst.ImageId, inst.RootImage, current.SnapshotId, true
}

// pending while the replacement's source resolves, in-progress while the
// instance reboots onto the new root volume. A source that holds no root
// filesystem fails the task, rebooting the instance on its original volume.
func ec2ReplaceRootVolume(taskID string) {
	ctx := context.Background()
	task, ok := ec2ReplaceRootVolumeTasks.Get(taskID)
	if !ok {
		return
	}
	instID := task.InstanceId
	inst := ec2InstanceRecord(instID)
	imageID, rootImage, snapshotID, ok := ec2ReplacementRoot(task, inst)
	if !ok || inst.State != "running" {
		ec2SetReplaceRootVolumeTaskState(taskID, "failing")
		if inst.State == "running" {
			if err := ec2RebootWorkload(ctx, instID); err != nil {
				fmt.Fprintf(os.Stderr, "[sim-ec2] replace root volume %s: reboot %s: %v\n", taskID, instID, err)
			}
		}
		ec2SetReplaceRootVolumeTaskState(taskID, "failed")
		return
	}
	ec2SetReplaceRootVolumeTaskState(taskID, "in-progress")
	oldVolumeID := ec2InstanceRootVolumeID(inst)
	oldVolume, _ := ec2Volumes.Get(oldVolumeID)
	oldDeleteOnTermination := true
	for _, att := range oldVolume.Attachments {
		if att.InstanceId == instID {
			oldDeleteOnTermination = att.DeleteOnTermination
		}
	}
	newVolumeID := task.VolumeId
	if newVolumeID == "" {
		newVolumeID = ec2ID("vol")
	}
	size := inst.RootVolumeSize
	if task.ImageId != "" {
		if img, found := ec2LookupImage(task.ImageId); found && img.VolumeSize > size {
			size = img.VolumeSize
		}
	}

	ec2DiscardWorkload(ctx, instID)
	ec2Instances.Update(instID, func(i *EC2Instance) {
		i.ImageId, i.RootImage, i.RootVolumeId = imageID, rootImage, newVolumeID
		if task.VolumeId == "" {
			i.RootVolumeSize = size
		}
	})
	if err := ec2BootReplacedRoot(ctx, instID); err != nil {
		fmt.Fprintf(os.Stderr, "[sim-ec2] replace root volume %s: boot %s: %v\n", taskID, instID, err)
		ec2Instances.Update(instID, func(i *EC2Instance) {
			i.ImageId, i.RootImage, i.RootVolumeId = inst.ImageId, inst.RootImage, oldVolumeID
			i.RootVolumeSize = inst.RootVolumeSize
		})
		ec2DetachRootVolume(oldVolumeID, instID, false)
		ec2SetReplaceRootVolumeTaskState(taskID, "failed-detached")
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	if task.VolumeId != "" {
		ec2Volumes.Update(newVolumeID, func(v *EC2Volume) {
			v.State = "in-use"
			v.Attachments = []EC2VolumeAttachment{{
				VolumeId: newVolumeID, InstanceId: instID, Device: inst.RootDeviceName,
				State: "attached", AttachTime: now,
			}}
		})
	} else {
		ec2Volumes.Put(newVolumeID, EC2Volume{
			VolumeId:         newVolumeID,
			Size:             size,
			SnapshotId:       snapshotID,
			AvailabilityZone: firstNonEmpty(oldVolume.AvailabilityZone, ec2InstanceAvailabilityZone(inst)),
			State:            "in-use",
			CreateTime:       now,
			VolumeType:       firstNonEmpty(oldVolume.VolumeType, inst.RootVolumeType),
			Iops:             oldVolume.Iops,
			Throughput:       oldVolume.Throughput,
			Encrypted:        oldVolume.Encrypted,
			KmsKeyId:         oldVolume.KmsKeyId,
			HostPath:         EBSVolumeHostDir(newVolumeID),
			Attachments: []EC2VolumeAttachment{{
				VolumeId: newVolumeID, InstanceId: instID, Device: inst.RootDeviceName,
				State: "attached", AttachTime: now, DeleteOnTermination: oldDeleteOnTermination,
			}},
		})
	}
	ec2Instances.Update(instID, func(i *EC2Instance) {
		i.ReplacedRootVolumeIds = append(i.ReplacedRootVolumeIds, oldVolumeID)
	})
	ec2DetachRootVolume(oldVolumeID, instID, task.DeleteReplacedRootVolume)
	ec2SetReplaceRootVolumeTaskState(taskID, "succeeded")
}

// Boots the instance's new root disk unless a stop or termination came in
// meanwhile.
func ec2BootReplacedRoot(ctx context.Context, instID string) error {
	inst := ec2InstanceRecord(instID)
	if inst.State != "running" {
		return fmt.Errorf("the instance is %s", inst.State)
	}
	workload, err := ec2InstanceWorkload(ctx, inst)
	if err != nil {
		return err
	}
	machines, err := ec2MachineManager()
	if err != nil {
		return err
	}
	return machines.Boot(ctx, instID, workload)
}

func ec2DetachRootVolume(volumeID, instID string, remove bool) {
	var detached EC2Volume
	found := false
	ec2Volumes.Update(volumeID, func(v *EC2Volume) {
		v.Attachments = slices.DeleteFunc(v.Attachments, func(att EC2VolumeAttachment) bool { return att.InstanceId == instID })
		if len(v.Attachments) == 0 {
			v.State = "available"
		}
		detached, found = *v, true
	})
	if found && remove && ec2Volumes.Delete(volumeID) {
		ec2DiscardVolume(detached)
	}
}

func replaceRootVolumeTaskBodyXML(t EC2ReplaceRootVolumeTask) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<replaceRootVolumeTaskId>%s</replaceRootVolumeTaskId><instanceId>%s</instanceId><taskState>%s</taskState><startTime>%s</startTime>`,
		t.ReplaceRootVolumeTaskId, t.InstanceId, t.TaskState, t.StartTime)
	if t.CompleteTime != "" {
		fmt.Fprintf(&b, `<completeTime>%s</completeTime>`, t.CompleteTime)
	}
	if t.ImageId != "" {
		fmt.Fprintf(&b, `<imageId>%s</imageId>`, t.ImageId)
	}
	if t.SnapshotId != "" {
		fmt.Fprintf(&b, `<snapshotId>%s</snapshotId>`, t.SnapshotId)
	}
	fmt.Fprintf(&b, `<deleteReplacedRootVolume>%t</deleteReplacedRootVolume>`, t.DeleteReplacedRootVolume)
	b.WriteString(writeTagSetXML(t.Tags))
	return b.String()
}

func handleDescribeReplaceRootVolumeTasks(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "ReplaceRootVolumeTaskId")
	instanceIDs := ec2Filters(r)["instance-id"]
	var tasks []EC2ReplaceRootVolumeTask
	for _, t := range ec2ReplaceRootVolumeTasks.List() {
		if len(ids) > 0 && !ec2StrInValues(t.ReplaceRootVolumeTaskId, ids) {
			continue
		}
		if len(instanceIDs) > 0 && !ec2StrInValues(t.InstanceId, instanceIDs) {
			continue
		}
		tasks = append(tasks, t)
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ReplaceRootVolumeTaskId < tasks[j].ReplaceRootVolumeTaskId })
	w.Header().Set("Content-Type", "text/xml")
	var b strings.Builder
	fmt.Fprintf(&b, `<DescribeReplaceRootVolumeTasksResponse %s><requestId>%s</requestId><replaceRootVolumeTaskSet>`, ec2Xmlns(), sim.NewUUID())
	for _, t := range tasks {
		b.WriteString("<item>" + replaceRootVolumeTaskBodyXML(t) + "</item>")
	}
	b.WriteString(`</replaceRootVolumeTaskSet></DescribeReplaceRootVolumeTasksResponse>`)
	_, _ = w.Write([]byte(b.String()))
}
