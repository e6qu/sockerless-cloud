package main

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
)

// A deleted EBS snapshot, EBS volume or EBS-backed AMI that a Recycle Bin
// retention rule matches waits in the bin until its exit time, keeping its
// data, and leaves it either restored or deleted for good
// (ebs-recycle-bin-concepts.md.gz). Deleting a resource no rule matches
// deletes it at once.

type EC2RecycledSnapshot struct {
	Snapshot  EC2Snapshot
	EnterTime time.Time
	ExitTime  time.Time
}

type EC2RecycledVolume struct {
	Volume    EC2Volume
	EnterTime time.Time
	ExitTime  time.Time
}

type EC2RecycledImage struct {
	Image     EC2Image
	EnterTime time.Time
	ExitTime  time.Time
}

var (
	ec2RecycledSnapshots sim.Store[EC2RecycledSnapshot]
	ec2RecycledVolumes   sim.Store[EC2RecycledVolume]
	ec2RecycledImages    sim.Store[EC2RecycledImage]
	// ec2RecycleBinExits holds each binned resource's exit time, keyed by its
	// ID, whose prefix names its kind.
	ec2RecycleBinExits *deadline.Queue
)

const ec2RecycleBinTimeLayout = "2006-01-02T15:04:05.000Z"

func registerEC2RecycleBin(r *AWSQueryRouter, srv *sim.Server) {
	ec2RecycledSnapshots = sim.MakeStore[EC2RecycledSnapshot](srv.DB(), "ec2_recycle_bin_snapshots")
	ec2RecycledVolumes = sim.MakeStore[EC2RecycledVolume](srv.DB(), "ec2_recycle_bin_volumes")
	ec2RecycledImages = sim.MakeStore[EC2RecycledImage](srv.DB(), "ec2_recycle_bin_images")
	ec2RecycleBinExits = deadline.New(sim.MakeStore[deadline.Entry](srv.DB(), "ec2_recycle_bin_exits"), ec2SettleRecycleBinExit)
	ec2RecycleBinExits.Start()

	r.Register("ListSnapshotsInRecycleBin", handleListSnapshotsInRecycleBin)
	r.Register("RestoreSnapshotFromRecycleBin", handleRestoreSnapshotFromRecycleBin)
	r.Register("ListVolumesInRecycleBin", handleListVolumesInRecycleBin)
	r.Register("RestoreVolumeFromRecycleBin", handleRestoreVolumeFromRecycleBin)
	r.Register("ListImagesInRecycleBin", handleListImagesInRecycleBin)
	r.Register("RestoreImageFromRecycleBin", handleRestoreImageFromRecycleBin)
}

// ec2SettleRecycleBinExit deletes for good a resource whose retention period
// ended while it was in the bin.
func ec2SettleRecycleBinExit(id string, _ time.Time) {
	switch {
	case strings.HasPrefix(id, "snap-"):
		if binned, ok := ec2RecycledSnapshots.Get(id); ok && ec2RecycledSnapshots.Delete(id) {
			ec2RemoveSnapshotData(binned.Snapshot)
		}
	case strings.HasPrefix(id, "vol-"):
		if binned, ok := ec2RecycledVolumes.Get(id); ok && ec2RecycledVolumes.Delete(id) {
			ec2RemoveVolumeData(binned.Volume.DockerVolumeName, binned.Volume.HostPath)
		}
	case strings.HasPrefix(id, "ami-"):
		if binned, ok := ec2RecycledImages.Get(id); ok && ec2RecycledImages.Delete(id) {
			ec2RemoveImageData(binned.Image)
		}
	}
}

func ec2RemoveSnapshotData(snap EC2Snapshot) {
	ec2RemoveVolumeData(snap.DockerVolumeName, snap.HostPath)
}

func ec2RemoveVolumeData(dockerVolume, hostPath string) {
	if dockerVolume != "" {
		ebsRemoveDockerVolume(dockerVolume)
		return
	}
	_ = os.RemoveAll(hostPath)
}

func ec2RemoveImageData(img EC2Image) {
	if img.ImageLocation == ec2CapturedImageReference(img.ImageId) {
		ec2RemoveCapturedImage(img.ImageLocation)
	}
}

// ec2RecycleBinWindow is the stay in the bin a retention rule of resourceType
// gives a resource with tags deleted now, and false when no rule retains it.
func ec2RecycleBinWindow(resourceType string, tags []EC2Tag) (time.Time, time.Time, bool) {
	retention, ok := rbinRetention(resourceType, tags)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	enter := time.Now().UTC().Truncate(time.Millisecond)
	return enter, enter.Add(retention), true
}

// ec2DiscardSnapshot sends a deleted snapshot to the bin, or deletes its data.
func ec2DiscardSnapshot(snap EC2Snapshot) {
	enter, exit, ok := ec2RecycleBinWindow("EBS_SNAPSHOT", snap.Tags)
	if !ok {
		ec2RemoveSnapshotData(snap)
		return
	}
	ec2RecycledSnapshots.Put(snap.SnapshotId, EC2RecycledSnapshot{Snapshot: snap, EnterTime: enter, ExitTime: exit})
	ec2RecycleBinExits.Schedule(snap.SnapshotId, exit)
}

// ec2DiscardVolume sends a deleted volume to the bin, or deletes its data.
func ec2DiscardVolume(vol EC2Volume) {
	enter, exit, ok := ec2RecycleBinWindow("EBS_VOLUME", vol.Tags)
	if !ok {
		ec2RemoveVolumeData(vol.DockerVolumeName, vol.HostPath)
		return
	}
	vol.Attachments = nil
	ec2RecycledVolumes.Put(vol.VolumeId, EC2RecycledVolume{Volume: vol, EnterTime: enter, ExitTime: exit})
	ec2RecycleBinExits.Schedule(vol.VolumeId, exit)
}

// ec2DiscardImage sends a deregistered EBS-backed AMI to the bin, or deletes
// it; Recycle Bin keeps no instance store-backed AMI.
func ec2DiscardImage(img EC2Image) {
	if img.RootDeviceType == "ebs" {
		if enter, exit, ok := ec2RecycleBinWindow("EC2_IMAGE", img.Tags); ok {
			ec2RecycledImages.Put(img.ImageId, EC2RecycledImage{Image: img, EnterTime: enter, ExitTime: exit})
			ec2RecycleBinExits.Schedule(img.ImageId, exit)
			return
		}
	}
	ec2RemoveImageData(img)
}

func ec2RecycleBinTime(t time.Time) string {
	return t.UTC().Format(ec2RecycleBinTimeLayout)
}

func ec2RecycleBinPageSize(w http.ResponseWriter, r *http.Request, min int) (int, bool) {
	raw := r.FormValue("MaxResults")
	if raw == "" {
		return 0, true
	}
	n := ec2AtoiOr(raw, -1)
	if n < min || n > 1000 {
		ec2ErrorXML(w, "InvalidParameterValue",
			fmt.Sprintf("Value (%s) for parameter maxResults is invalid. Expecting a value between %d and 1000.", raw, min),
			http.StatusBadRequest)
		return 0, false
	}
	return n, true
}

func handleListSnapshotsInRecycleBin(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "SnapshotId")
	size, ok := ec2RecycleBinPageSize(w, r, 5)
	if !ok {
		return
	}
	snaps := ec2RecycledSnapshots.Filter(func(s EC2RecycledSnapshot) bool {
		return len(ids) == 0 || ec2StrInValues(s.Snapshot.SnapshotId, ids)
	})
	page, next, ok := awsKeyPage(w, ec2BadToken, snaps, func(s EC2RecycledSnapshot) string { return s.Snapshot.SnapshotId }, r.FormValue("NextToken"), size, 0)
	if !ok {
		return
	}
	var b strings.Builder
	for _, binned := range page {
		snap := binned.Snapshot
		fmt.Fprintf(&b, `<item><snapshotId>%s</snapshotId><recycleBinEnterTime>%s</recycleBinEnterTime><recycleBinExitTime>%s</recycleBinExitTime><description>%s</description><volumeId>%s</volumeId></item>`,
			snap.SnapshotId, ec2RecycleBinTime(binned.EnterTime), ec2RecycleBinTime(binned.ExitTime), xmlEscape(snap.Description), snap.VolumeId)
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ListSnapshotsInRecycleBinResponse %s><requestId>%s</requestId><snapshotSet>%s</snapshotSet>%s</ListSnapshotsInRecycleBinResponse>`,
		ec2Xmlns(), sim.NewUUID(), b.String(), ec2NextTokenXML(next))
}

func handleListVolumesInRecycleBin(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "VolumeId")
	size, ok := ec2RecycleBinPageSize(w, r, 1)
	if !ok {
		return
	}
	vols := ec2RecycledVolumes.Filter(func(v EC2RecycledVolume) bool {
		return len(ids) == 0 || ec2StrInValues(v.Volume.VolumeId, ids)
	})
	page, next, ok := awsKeyPage(w, ec2BadToken, vols, func(v EC2RecycledVolume) string { return v.Volume.VolumeId }, r.FormValue("NextToken"), size, 0)
	if !ok {
		return
	}
	var b strings.Builder
	for _, binned := range page {
		vol := binned.Volume
		fmt.Fprintf(&b, `<item><volumeId>%s</volumeId><volumeType>%s</volumeType><state>%s</state><size>%d</size>`,
			vol.VolumeId, vol.VolumeType, vol.State, vol.Size)
		if vol.Iops > 0 {
			fmt.Fprintf(&b, `<iops>%d</iops>`, vol.Iops)
		}
		if vol.Throughput > 0 {
			fmt.Fprintf(&b, `<throughput>%d</throughput>`, vol.Throughput)
		}
		fmt.Fprintf(&b, `<availabilityZone>%s</availabilityZone>`, vol.AvailabilityZone)
		if vol.SnapshotId != "" {
			fmt.Fprintf(&b, `<snapshotId>%s</snapshotId>`, vol.SnapshotId)
		}
		fmt.Fprintf(&b, `<createTime>%s</createTime><recycleBinEnterTime>%s</recycleBinEnterTime><recycleBinExitTime>%s</recycleBinExitTime></item>`,
			vol.CreateTime, ec2RecycleBinTime(binned.EnterTime), ec2RecycleBinTime(binned.ExitTime))
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ListVolumesInRecycleBinResponse %s><requestId>%s</requestId><volumeSet>%s</volumeSet>%s</ListVolumesInRecycleBinResponse>`,
		ec2Xmlns(), sim.NewUUID(), b.String(), ec2NextTokenXML(next))
}

func handleListImagesInRecycleBin(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "ImageId")
	if len(ids) > 20 {
		ec2ErrorXML(w, "InvalidParameterValue", "You can specify up to 20 image IDs.", http.StatusBadRequest)
		return
	}
	size, ok := ec2RecycleBinPageSize(w, r, 1)
	if !ok {
		return
	}
	images := ec2RecycledImages.Filter(func(i EC2RecycledImage) bool {
		return len(ids) == 0 || ec2StrInValues(i.Image.ImageId, ids)
	})
	page, next, ok := awsKeyPage(w, ec2BadToken, images, func(i EC2RecycledImage) string { return i.Image.ImageId }, r.FormValue("NextToken"), size, 0)
	if !ok {
		return
	}
	var b strings.Builder
	for _, binned := range page {
		img := binned.Image
		fmt.Fprintf(&b, "<item><imageId>%s</imageId><name>%s</name>", img.ImageId, xmlEscape(img.Name))
		if img.Description != "" {
			fmt.Fprintf(&b, "<description>%s</description>", xmlEscape(img.Description))
		}
		fmt.Fprintf(&b, "<recycleBinEnterTime>%s</recycleBinEnterTime><recycleBinExitTime>%s</recycleBinExitTime></item>",
			ec2RecycleBinTime(binned.EnterTime), ec2RecycleBinTime(binned.ExitTime))
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<ListImagesInRecycleBinResponse %s><requestId>%s</requestId><imageSet>%s</imageSet>%s</ListImagesInRecycleBinResponse>`,
		ec2Xmlns(), sim.NewUUID(), b.String(), ec2NextTokenXML(next))
}

func handleRestoreSnapshotFromRecycleBin(w http.ResponseWriter, r *http.Request) {
	snapID := r.FormValue("SnapshotId")
	if snapID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter SnapshotId", http.StatusBadRequest)
		return
	}
	binned, ok := ec2RecycledSnapshots.Get(snapID)
	if !ok || !ec2RecycledSnapshots.Delete(snapID) {
		ec2ErrorXML(w, "InvalidSnapshot.NotFound", fmt.Sprintf("The snapshot %q does not exist", snapID), http.StatusBadRequest)
		return
	}
	ec2RecycleBinExits.Cancel(snapID)
	snap := binned.Snapshot
	ec2Snapshots.Put(snapID, snap)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<RestoreSnapshotFromRecycleBinResponse %s><requestId>%s</requestId><snapshotId>%s</snapshotId><description>%s</description><encrypted>%t</encrypted><ownerId>%s</ownerId><progress>%s</progress><startTime>%s</startTime><status>%s</status><volumeId>%s</volumeId><volumeSize>%d</volumeSize></RestoreSnapshotFromRecycleBinResponse>`,
		ec2Xmlns(), sim.NewUUID(), snap.SnapshotId, xmlEscape(snap.Description), snap.Encrypted,
		snap.OwnerId, snap.Progress, snap.StartTime, snap.State, snap.VolumeId, snap.VolumeSize)
}

func handleRestoreVolumeFromRecycleBin(w http.ResponseWriter, r *http.Request) {
	volID := r.FormValue("VolumeId")
	if volID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter VolumeId", http.StatusBadRequest)
		return
	}
	binned, ok := ec2RecycledVolumes.Get(volID)
	if !ok || !ec2RecycledVolumes.Delete(volID) {
		ec2ErrorXML(w, "InvalidVolume.NotFound", fmt.Sprintf("The volume %q does not exist", volID), http.StatusBadRequest)
		return
	}
	ec2RecycleBinExits.Cancel(volID)
	vol := binned.Volume
	vol.State = "available"
	ec2Volumes.Put(volID, vol)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<RestoreVolumeFromRecycleBinResponse %s><requestId>%s</requestId><return>true</return></RestoreVolumeFromRecycleBinResponse>`,
		ec2Xmlns(), sim.NewUUID())
}

// handleRestoreImageFromRecycleBin restores an AMI whose snapshot is out of the
// bin: ebs-recycle-bin-factors.md.gz has every associated snapshot restored
// and available first.
func handleRestoreImageFromRecycleBin(w http.ResponseWriter, r *http.Request) {
	imageID := r.FormValue("ImageId")
	if imageID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter ImageId", http.StatusBadRequest)
		return
	}
	binned, ok := ec2RecycledImages.Get(imageID)
	if !ok {
		ec2ErrorXML(w, "InvalidAMIID.NotFound", fmt.Sprintf("The image id %q does not exist", imageID), http.StatusBadRequest)
		return
	}
	img := binned.Image
	if img.SnapshotId != "" {
		if snap, live := ec2Snapshots.Get(img.SnapshotId); !live || snap.State != "completed" {
			ec2ErrorXML(w, "IncorrectState",
				fmt.Sprintf("The snapshot %s of image %s must be restored from the Recycle Bin and available before the image can be restored.", img.SnapshotId, imageID),
				http.StatusBadRequest)
			return
		}
	}
	if !ec2RecycledImages.Delete(imageID) {
		ec2ErrorXML(w, "InvalidAMIID.NotFound", fmt.Sprintf("The image id %q does not exist", imageID), http.StatusBadRequest)
		return
	}
	ec2RecycleBinExits.Cancel(imageID)
	ec2Images.Put(imageID, img)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<RestoreImageFromRecycleBinResponse %s><requestId>%s</requestId><return>true</return></RestoreImageFromRecycleBinResponse>`,
		ec2Xmlns(), sim.NewUUID())
}
