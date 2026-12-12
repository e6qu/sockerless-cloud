package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/client"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
)

// CreateImage snapshots the instance's root volume, so the AMI records the
// backing snapshot and root device.
type EC2Image struct {
	ImageId            string
	Name               string
	Description        string
	State              string
	OwnerId            string
	Public             bool
	Architecture       string
	ImageType          string
	RootDeviceType     string
	RootDeviceName     string
	VirtualizationType string
	Hypervisor         string
	CreationDate       string
	SnapshotId         string
	VolumeSize         int
	SourceInstanceId   string
	SourceImageId      string
	BlockDeviceName    string
	Tags               []EC2Tag
	// ImageLocation is the OCI image the AMI boots from: the reference a
	// RegisterImage or ImportImage named, or CreateImage's capture.
	ImageLocation   string
	OwnerAlias      string
	PlatformDetails string
	UsageOperation  string
	BootMode        string
	EnaSupport      bool
	// ImdsSupport "v2.0" makes instances launched from the AMI require IMDSv2
	// unless the launch says otherwise.
	ImdsSupport string
	// TpmSupport "v2.0" gives instances launched from the AMI a NitroTPM.
	TpmSupport string
	// UefiData seeds the UEFI variable store of each instance the AMI launches.
	UefiData        string
	SriovNetSupport string
	KernelId        string
	RamdiskId       string
}

type EC2PlacementGroup struct {
	GroupName      string
	GroupId        string
	State          string
	Strategy       string
	PartitionCount int
	SpreadLevel    string
	Tags           []EC2Tag
}

// DhcpConfigurations keeps the request's key order.
type EC2DhcpConfig struct {
	Key    string
	Values []string
}

type EC2DhcpOptions struct {
	DhcpOptionsId      string
	OwnerId            string
	DhcpConfigurations []EC2DhcpConfig
	Tags               []EC2Tag
}

var (
	ec2Images          sim.Store[EC2Image]
	ec2PlacementGroups sim.Store[EC2PlacementGroup]
	ec2DhcpOptions     sim.Store[EC2DhcpOptions]
)

func registerEC2AmiPlacementDhcp(r *AWSQueryRouter, srv *sim.Server) {
	ec2Images = sim.MakeStore[EC2Image](srv.DB(), "ec2_images")
	ec2PlacementGroups = sim.MakeStore[EC2PlacementGroup](srv.DB(), "ec2_placement_groups")
	ec2DhcpOptions = sim.MakeStore[EC2DhcpOptions](srv.DB(), "ec2_dhcp_options")

	r.Register("CreateImage", handleCreateImage)
	r.Register("RegisterImage", handleRegisterImage)
	r.Register("DeregisterImage", handleDeregisterImage)
	r.Register("CopyImage", handleCopyImage)

	r.Register("CreatePlacementGroup", handleCreatePlacementGroup)
	r.Register("DescribePlacementGroups", handleDescribePlacementGroups)
	r.Register("DeletePlacementGroup", handleDeletePlacementGroup)

	r.Register("CreateDhcpOptions", handleCreateDhcpOptions)
	r.Register("DescribeDhcpOptions", handleDescribeDhcpOptions)
	r.Register("AssociateDhcpOptions", handleAssociateDhcpOptions)
	r.Register("DeleteDhcpOptions", handleDeleteDhcpOptions)
}

func handleCreateImage(w http.ResponseWriter, r *http.Request) {
	instanceID := r.FormValue("InstanceId")
	name := r.FormValue("Name")
	if instanceID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter InstanceId", http.StatusBadRequest)
		return
	}
	if name == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter Name", http.StatusBadRequest)
		return
	}
	inst, ok := ec2Instances.Get(instanceID)
	if !ok {
		ec2ErrorXML(w, "InvalidInstanceID.NotFound", fmt.Sprintf("The instance ID %q does not exist", instanceID), http.StatusBadRequest)
		return
	}
	if inst.State != "running" && inst.State != "stopped" {
		ec2ErrorXML(w, "IncorrectInstanceState", fmt.Sprintf("The instance '%s' is not in the 'running' or 'stopped' state.", instanceID), http.StatusBadRequest)
		return
	}
	arch := inst.Architecture
	if arch == "" {
		arch = "x86_64"
	}
	rootName := inst.RootDeviceName
	if rootName == "" {
		rootName = "/dev/sda1"
	}
	size := inst.RootVolumeSize
	if size == 0 {
		size = 8
	}
	img := EC2Image{
		ImageId:            ec2ID("ami"),
		Name:               name,
		Description:        r.FormValue("Description"),
		State:              "pending",
		OwnerId:            ec2Owner(),
		Public:             false,
		Architecture:       arch,
		ImageType:          "machine",
		RootDeviceType:     "ebs",
		RootDeviceName:     rootName,
		VirtualizationType: "hvm",
		Hypervisor:         "xen",
		CreationDate:       ec2NowRFC3339Milli(),
		SnapshotId:         ec2ID("snap"),
		VolumeSize:         size,
		SourceInstanceId:   instanceID,
		BlockDeviceName:    rootName,
		Tags:               parseTags(r),
		PlatformDetails:    "Linux/UNIX",
		UsageOperation:     "RunInstances",
		EnaSupport:         true,
		BootMode:           inst.BootMode,
		TpmSupport:         inst.TpmSupport,
		UefiData:           inst.UefiData,
	}
	if source, ok := ec2LookupImage(inst.ImageId); ok {
		img.SriovNetSupport = source.SriovNetSupport
	}
	ec2Images.Put(img.ImageId, img)
	// The capture is an EBS snapshot of the root volume: the image's block device
	// mapping names it, and DeleteSnapshot refuses it while an image maps it.
	now := time.Now().UTC()
	ec2Snapshots.Put(img.SnapshotId, EC2Snapshot{
		SnapshotId:    img.SnapshotId,
		VolumeId:      ec2InstanceRootVolumeID(inst),
		VolumeSize:    size,
		State:         "pending",
		StartTime:     now.Format(time.RFC3339),
		CompletionDue: now.Add(ec2SnapshotCaptureNotBefore).Format(time.RFC3339Nano),
		Progress:      "0%",
		Description:   fmt.Sprintf("Created by CreateImage(%s) for %s", instanceID, img.ImageId),
		OwnerId:       ec2Owner(),
	})
	// The image stays pending until the root disk capture completes.
	bg.Go(func() { ec2CaptureImage(img.ImageId, instanceID) })
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreateImageResponse %s><requestId>%s</requestId><imageId>%s</imageId></CreateImageResponse>`,
		ec2Xmlns(), sim.NewUUID(), img.ImageId)
}

// The engine keeps the capture until the AMI is deregistered.
func ec2CapturedImageReference(imageID string) string {
	return "sockerless-sim-aws-ami/" + imageID + ":latest"
}

func ec2RemoveCapturedImage(reference string) {
	cli := sim.DockerClient()
	if cli == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := cli.ImageRemove(ctx, reference, client.ImageRemoveOptions{}); err != nil {
		fmt.Fprintf(os.Stderr, "[sim-ec2] remove captured image %s: %v\n", reference, err)
	}
}

// Marks the AMI available, or failed with the cause.
func ec2CaptureImage(imageID, instanceID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	reference := ec2CapturedImageReference(imageID)
	err := ec2CommitWorkload(ctx, instanceID, reference)
	var snapshotID string
	ec2Images.Update(imageID, func(img *EC2Image) {
		snapshotID = img.SnapshotId
		if err != nil {
			img.State = "failed"
			img.Description = strings.TrimSpace(img.Description + " (" + err.Error() + ")")
			return
		}
		img.State = "available"
		img.ImageLocation = reference
	})
	ec2Snapshots.Update(snapshotID, func(snap *EC2Snapshot) {
		if err != nil {
			snap.State = "error"
			return
		}
		snap.State, snap.Progress = "completed", "100%"
	})
	ec2SnapshotCaptures.Announce(snapshotID)
}

// DeleteSnapshot asks which image still maps a snapshot.
var ec2ImagesBySnapshot sim.GenerationIndex[EC2Image]

func handleRegisterImage(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("Name")
	if name == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter Name", http.StatusBadRequest)
		return
	}
	arch := r.FormValue("Architecture")
	if arch == "" {
		arch = "x86_64"
	}
	rootName := r.FormValue("RootDeviceName")
	if rootName == "" {
		rootName = "/dev/sda1"
	}
	virtType := r.FormValue("VirtualizationType")
	if virtType == "" {
		virtType = "hvm"
	}
	// An instance-store-backed AMI's ImageLocation names an OCI image reference,
	// the root filesystem its instances boot from.
	snapID := r.FormValue("BlockDeviceMapping.1.Ebs.SnapshotId")
	rootType := "instance-store"
	size := 0
	if snapID != "" {
		if _, ok := ec2Snapshots.Get(snapID); !ok {
			ec2ErrorXML(w, "InvalidSnapshot.NotFound", fmt.Sprintf("The snapshot %q does not exist", snapID), http.StatusBadRequest)
			return
		}
		rootType = "ebs"
		size = ec2AtoiOr(r.FormValue("BlockDeviceMapping.1.Ebs.VolumeSize"), 8)
	}
	img := EC2Image{
		ImageId:            ec2ID("ami"),
		Name:               name,
		Description:        r.FormValue("Description"),
		State:              "available",
		OwnerId:            ec2Owner(),
		Public:             false,
		Architecture:       arch,
		ImageType:          "machine",
		RootDeviceType:     rootType,
		RootDeviceName:     rootName,
		VirtualizationType: virtType,
		Hypervisor:         "xen",
		CreationDate:       ec2NowRFC3339Milli(),
		SnapshotId:         snapID,
		VolumeSize:         size,
		BlockDeviceName:    rootName,
		Tags:               parseTags(r),
		ImageLocation:      r.FormValue("ImageLocation"),
		PlatformDetails:    "Linux/UNIX",
		UsageOperation:     "RunInstances",
		EnaSupport:         r.FormValue("EnaSupport") == "true",
		BootMode:           r.FormValue("BootMode"),
		ImdsSupport:        r.FormValue("ImdsSupport"),
		TpmSupport:         r.FormValue("TpmSupport"),
		UefiData:           r.FormValue("UefiData"),
		SriovNetSupport:    r.FormValue("SriovNetSupport"),
		KernelId:           r.FormValue("KernelId"),
		RamdiskId:          r.FormValue("RamdiskId"),
	}
	if img.ImdsSupport != "" && img.ImdsSupport != "v2.0" {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Value (%s) for parameter imdsSupport is invalid. Valid values: v2.0", img.ImdsSupport), http.StatusBadRequest)
		return
	}
	if img.TpmSupport != "" && img.TpmSupport != "v2.0" {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Value (%s) for parameter tpmSupport is invalid. Valid values: v2.0", img.TpmSupport), http.StatusBadRequest)
		return
	}
	if img.BootMode != "" && !ec2ValidBootMode(img.BootMode) {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Value (%s) for parameter bootMode is invalid. Valid values: legacy-bios, uefi, uefi-preferred", img.BootMode), http.StatusBadRequest)
		return
	}
	if img.SriovNetSupport != "" && img.SriovNetSupport != "simple" {
		ec2ErrorXML(w, "InvalidParameterValue", fmt.Sprintf("Value (%s) for parameter sriovNetSupport is invalid. Valid values: simple", img.SriovNetSupport), http.StatusBadRequest)
		return
	}
	if img.UefiData != "" {
		if len(img.UefiData) > 64000 {
			ec2ErrorXML(w, "InvalidParameterValue", "Value for parameter uefiData is longer than 64000 characters", http.StatusBadRequest)
			return
		}
		if _, err := base64.StdEncoding.DecodeString(img.UefiData); err != nil {
			ec2ErrorXML(w, "InvalidParameterValue", "Value for parameter uefiData is not valid base64", http.StatusBadRequest)
			return
		}
	}
	ec2Images.Put(img.ImageId, img)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<RegisterImageResponse %s><requestId>%s</requestId><imageId>%s</imageId></RegisterImageResponse>`,
		ec2Xmlns(), sim.NewUUID(), img.ImageId)
}

// CopyImage is the cross-Region AMI replication primitive.
func handleCopyImage(w http.ResponseWriter, r *http.Request) {
	srcID := r.FormValue("SourceImageId")
	name := r.FormValue("Name")
	if srcID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter SourceImageId", http.StatusBadRequest)
		return
	}
	if name == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter Name", http.StatusBadRequest)
		return
	}
	src, ok := ec2Images.Get(srcID)
	if !ok {
		ec2ErrorXML(w, "InvalidAMIID.NotFound", fmt.Sprintf("The image id %q does not exist", srcID), http.StatusBadRequest)
		return
	}
	img := src
	img.ImageId = ec2ID("ami")
	img.Name = name
	if d := r.FormValue("Description"); d != "" {
		img.Description = d
	}
	img.SourceImageId = srcID
	img.SourceInstanceId = ""
	img.CreationDate = ec2NowRFC3339Milli()
	if src.SnapshotId != "" {
		img.SnapshotId = ec2ID("snap")
	}
	img.Tags = parseTags(r)
	ec2Images.Put(img.ImageId, img)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CopyImageResponse %s><requestId>%s</requestId><imageId>%s</imageId></CopyImageResponse>`,
		ec2Xmlns(), sim.NewUUID(), img.ImageId)
}

func handleDeregisterImage(w http.ResponseWriter, r *http.Request) {
	imageID := r.FormValue("ImageId")
	if imageID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter ImageId", http.StatusBadRequest)
		return
	}
	img, ok := ec2Images.Get(imageID)
	if !ok {
		ec2ErrorXML(w, "InvalidAMIID.NotFound", fmt.Sprintf("The image id %q does not exist", imageID), http.StatusBadRequest)
		return
	}
	if ec2Images.Delete(imageID) {
		ec2DiscardImage(img)
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DeregisterImageResponse %s><requestId>%s</requestId><return>true</return></DeregisterImageResponse>`, ec2Xmlns(), sim.NewUUID())
}

func ec2StoredImageXML(img EC2Image) string {
	bdm := ""
	if img.SnapshotId != "" {
		bdm = fmt.Sprintf(`<blockDeviceMapping><item><deviceName>%s</deviceName><ebs><snapshotId>%s</snapshotId><volumeSize>%d</volumeSize><deleteOnTermination>true</deleteOnTermination><volumeType>gp3</volumeType></ebs></item></blockDeviceMapping>`,
			img.BlockDeviceName, img.SnapshotId, img.VolumeSize)
	}
	desc := ""
	if img.Description != "" {
		desc = fmt.Sprintf("<description>%s</description>", xmlEscape(img.Description))
	}
	srcInst := ""
	if img.SourceInstanceId != "" {
		srcInst = fmt.Sprintf("<sourceInstanceId>%s</sourceInstanceId>", img.SourceInstanceId)
	}
	srcImg := ""
	if img.SourceImageId != "" {
		srcImg = fmt.Sprintf("<sourceImageId>%s</sourceImageId>", img.SourceImageId)
	}
	location := img.ImageLocation
	if location == "" {
		location = img.OwnerId + "/" + img.Name
	}
	var extra strings.Builder
	if img.OwnerAlias != "" {
		fmt.Fprintf(&extra, "<imageOwnerAlias>%s</imageOwnerAlias>", xmlEscape(img.OwnerAlias))
	}
	if img.PlatformDetails != "" {
		fmt.Fprintf(&extra, "<platformDetails>%s</platformDetails>", xmlEscape(img.PlatformDetails))
	}
	if img.UsageOperation != "" {
		fmt.Fprintf(&extra, "<usageOperation>%s</usageOperation>", xmlEscape(img.UsageOperation))
	}
	if img.EnaSupport {
		extra.WriteString("<enaSupport>true</enaSupport>")
	}
	if img.SriovNetSupport != "" {
		fmt.Fprintf(&extra, "<sriovNetSupport>%s</sriovNetSupport>", xmlEscape(img.SriovNetSupport))
	}
	if img.KernelId != "" {
		fmt.Fprintf(&extra, "<kernelId>%s</kernelId>", xmlEscape(img.KernelId))
	}
	if img.RamdiskId != "" {
		fmt.Fprintf(&extra, "<ramdiskId>%s</ramdiskId>", xmlEscape(img.RamdiskId))
	}
	if img.BootMode != "" {
		fmt.Fprintf(&extra, "<bootMode>%s</bootMode>", xmlEscape(img.BootMode))
	}
	if img.TpmSupport != "" {
		fmt.Fprintf(&extra, "<tpmSupport>%s</tpmSupport>", xmlEscape(img.TpmSupport))
	}
	if img.ImdsSupport != "" {
		fmt.Fprintf(&extra, "<imdsSupport>%s</imdsSupport>", xmlEscape(img.ImdsSupport))
	}
	return fmt.Sprintf(`<item><imageId>%s</imageId><imageLocation>%s</imageLocation><imageState>%s</imageState><imageOwnerId>%s</imageOwnerId><isPublic>%t</isPublic><architecture>%s</architecture><imageType>%s</imageType><rootDeviceType>%s</rootDeviceType><rootDeviceName>%s</rootDeviceName>%s<virtualizationType>%s</virtualizationType><name>%s</name>%s<creationDate>%s</creationDate><hypervisor>%s</hypervisor>%s%s%s%s%s</item>`,
		img.ImageId, xmlEscape(location), img.State, img.OwnerId, img.Public,
		img.Architecture, img.ImageType, img.RootDeviceType, img.RootDeviceName, bdm,
		img.VirtualizationType, xmlEscape(img.Name), desc, img.CreationDate, img.Hypervisor,
		extra.String(), srcInst, srcImg, ec2ImageInstanceTypeSpecXML(img.ImageId), writeTagSetXML(img.Tags))
}

func ec2ImageMatchesFilters(img EC2Image, filters map[string][]string) bool {
	for name, vals := range filters {
		switch name {
		case "image-id":
			if !ec2StrInValues(img.ImageId, vals) {
				return false
			}
		case "name":
			if !slices.ContainsFunc(vals, func(v string) bool { return ec2FilterWildcard.Match(v, img.Name) }) {
				return false
			}
		case "description":
			if !slices.ContainsFunc(vals, func(v string) bool { return ec2FilterWildcard.Match(v, img.Description) }) {
				return false
			}
		case "is-public":
			if !ec2StrInValues(strconv.FormatBool(img.Public), vals) {
				return false
			}
		case "image-type":
			if !ec2StrInValues(img.ImageType, vals) {
				return false
			}
		case "hypervisor":
			if !ec2StrInValues(img.Hypervisor, vals) {
				return false
			}
		case "platform-details":
			if !ec2StrInValues(img.PlatformDetails, vals) {
				return false
			}
		case "state":
			if !ec2StrInValues(img.State, vals) {
				return false
			}
		case "architecture":
			if !ec2StrInValues(img.Architecture, vals) {
				return false
			}
		case "root-device-type":
			if !ec2StrInValues(img.RootDeviceType, vals) {
				return false
			}
		case "virtualization-type":
			if !ec2StrInValues(img.VirtualizationType, vals) {
				return false
			}
		case "owner-id":
			if !ec2StrInValues(img.OwnerId, vals) {
				return false
			}
		case "owner-alias":
			if !ec2StrInValues(img.OwnerAlias, vals) {
				return false
			}
		default:
			if handled, match := ec2TagFilterMatch(name, vals, img.Tags); handled && !match {
				return false
			}
		}
	}
	return true
}

func handleCreatePlacementGroup(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("GroupName")
	if name == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter GroupName", http.StatusBadRequest)
		return
	}
	if _, ok := ec2PlacementGroups.Get(name); ok {
		ec2ErrorXML(w, "InvalidPlacementGroup.Duplicate", fmt.Sprintf("The placement group %q already exists.", name), http.StatusBadRequest)
		return
	}
	strategy := r.FormValue("Strategy")
	if strategy == "" {
		strategy = "cluster"
	}
	pg := EC2PlacementGroup{
		GroupName:      name,
		GroupId:        ec2ID("pg"),
		State:          "available",
		Strategy:       strategy,
		PartitionCount: ec2AtoiOr(r.FormValue("PartitionCount"), 0),
		SpreadLevel:    r.FormValue("SpreadLevel"),
		Tags:           parseTags(r),
	}
	ec2PlacementGroups.Put(name, pg)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreatePlacementGroupResponse %s><requestId>%s</requestId><placementGroup>%s</placementGroup></CreatePlacementGroupResponse>`,
		ec2Xmlns(), sim.NewUUID(), ec2PlacementGroupFieldsXML(pg))
}

func ec2PlacementGroupFieldsXML(pg EC2PlacementGroup) string {
	partition := ""
	if pg.PartitionCount > 0 {
		partition = fmt.Sprintf("<partitionCount>%d</partitionCount>", pg.PartitionCount)
	}
	spread := ""
	if pg.SpreadLevel != "" {
		spread = fmt.Sprintf("<spreadLevel>%s</spreadLevel>", pg.SpreadLevel)
	}
	arn := awsARNOf("ec2", awsRegion(), pg.GroupId, fmt.Sprintf("placement-group/%s", pg.GroupName))
	return fmt.Sprintf("<groupName>%s</groupName><state>%s</state><strategy>%s</strategy>%s<groupId>%s</groupId><groupArn>%s</groupArn>%s%s",
		pg.GroupName, pg.State, pg.Strategy, partition, pg.GroupId, arn, spread, writeTagSetXML(pg.Tags))
}

func handleDescribePlacementGroups(w http.ResponseWriter, r *http.Request) {
	names := ec2ParamList(r, "GroupName")
	ids := ec2ParamList(r, "GroupId")
	filters := ec2Filters(r)
	var items strings.Builder
	for _, pg := range ec2PlacementGroups.List() {
		if len(names) > 0 && !ec2StrInValues(pg.GroupName, names) {
			continue
		}
		if len(ids) > 0 && !ec2StrInValues(pg.GroupId, ids) {
			continue
		}
		if !ec2PlacementGroupMatchesFilters(pg, filters) {
			continue
		}
		items.WriteString("<item>")
		items.WriteString(ec2PlacementGroupFieldsXML(pg))
		items.WriteString("</item>")
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DescribePlacementGroupsResponse %s><requestId>%s</requestId><placementGroupSet>%s</placementGroupSet></DescribePlacementGroupsResponse>`,
		ec2Xmlns(), sim.NewUUID(), items.String())
}

func ec2PlacementGroupMatchesFilters(pg EC2PlacementGroup, filters map[string][]string) bool {
	for name, vals := range filters {
		switch name {
		case "group-name":
			if !ec2StrInValues(pg.GroupName, vals) {
				return false
			}
		case "group-arn":
			arn := awsARNOf("ec2", awsRegion(), pg.GroupId, fmt.Sprintf("placement-group/%s", pg.GroupName))
			if !ec2StrInValues(arn, vals) {
				return false
			}
		case "state":
			if !ec2StrInValues(pg.State, vals) {
				return false
			}
		case "strategy":
			if !ec2StrInValues(pg.Strategy, vals) {
				return false
			}
		default:
			if handled, match := ec2TagFilterMatch(name, vals, pg.Tags); handled && !match {
				return false
			}
		}
	}
	return true
}

func handleDeletePlacementGroup(w http.ResponseWriter, r *http.Request) {
	name := r.FormValue("GroupName")
	if name == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter GroupName", http.StatusBadRequest)
		return
	}
	if _, ok := ec2PlacementGroups.Get(name); !ok {
		ec2ErrorXML(w, "InvalidPlacementGroup.Unknown", fmt.Sprintf("The placement group %q does not exist", name), http.StatusBadRequest)
		return
	}
	ec2PlacementGroups.Delete(name)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DeletePlacementGroupResponse %s><requestId>%s</requestId><return>true</return></DeletePlacementGroupResponse>`, ec2Xmlns(), sim.NewUUID())
}

func ec2ParseDhcpConfigurations(r *http.Request) []EC2DhcpConfig {
	var configs []EC2DhcpConfig
	for i := 1; ; i++ {
		key := r.FormValue(fmt.Sprintf("DhcpConfiguration.%d.Key", i))
		if key == "" {
			break
		}
		var vals []string
		for j := 1; ; j++ {
			v := r.FormValue(fmt.Sprintf("DhcpConfiguration.%d.Value.%d", i, j))
			if v == "" {
				break
			}
			vals = append(vals, v)
		}
		configs = append(configs, EC2DhcpConfig{Key: key, Values: vals})
	}
	return configs
}

func handleCreateDhcpOptions(w http.ResponseWriter, r *http.Request) {
	opts := EC2DhcpOptions{
		DhcpOptionsId:      ec2ID("dopt"),
		OwnerId:            ec2Owner(),
		DhcpConfigurations: ec2ParseDhcpConfigurations(r),
		Tags:               parseTags(r),
	}
	ec2DhcpOptions.Put(opts.DhcpOptionsId, opts)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreateDhcpOptionsResponse %s><requestId>%s</requestId><dhcpOptions>%s</dhcpOptions></CreateDhcpOptionsResponse>`,
		ec2Xmlns(), sim.NewUUID(), ec2DhcpOptionsFieldsXML(opts))
}

func ec2DhcpOptionsFieldsXML(opts EC2DhcpOptions) string {
	var cfg strings.Builder
	cfg.WriteString("<dhcpConfigurationSet>")
	for _, c := range opts.DhcpConfigurations {
		cfg.WriteString("<item><key>")
		cfg.WriteString(xmlEscape(c.Key))
		cfg.WriteString("</key><valueSet>")
		for _, v := range c.Values {
			cfg.WriteString("<item><value>")
			cfg.WriteString(xmlEscape(v))
			cfg.WriteString("</value></item>")
		}
		cfg.WriteString("</valueSet></item>")
	}
	cfg.WriteString("</dhcpConfigurationSet>")
	return fmt.Sprintf("<dhcpOptionsId>%s</dhcpOptionsId><ownerId>%s</ownerId>%s%s",
		opts.DhcpOptionsId, opts.OwnerId, cfg.String(), writeTagSetXML(opts.Tags))
}

func handleDescribeDhcpOptions(w http.ResponseWriter, r *http.Request) {
	ids := ec2ParamList(r, "DhcpOptionsId")
	filters := ec2Filters(r)
	results := make([]EC2DhcpOptions, 0)
	if len(ids) > 0 {
		for _, id := range ids {
			opts, ok := ec2DhcpOptions.Get(id)
			if !ok {
				ec2ErrorXML(w, "InvalidDhcpOptionID.NotFound", fmt.Sprintf("The DHCP options set %q does not exist", id), http.StatusBadRequest)
				return
			}
			results = append(results, opts)
		}
	} else {
		for _, opts := range ec2DhcpOptions.List() {
			if !ec2DhcpOptionsMatchesFilters(opts, filters) {
				continue
			}
			results = append(results, opts)
		}
	}
	nextToken := ""
	if len(ids) == 0 {
		paged, pageNext, pageOK := awsKeyPage(w, ec2BadToken, results, func(it EC2DhcpOptions) string { return it.DhcpOptionsId }, r.FormValue("NextToken"), ec2AtoiOr(r.FormValue("MaxResults"), 0), 0)
		if !pageOK {
			return
		}
		results, nextToken = paged, pageNext
	}
	var items strings.Builder
	for _, opts := range results {
		items.WriteString("<item>")
		items.WriteString(ec2DhcpOptionsFieldsXML(opts))
		items.WriteString("</item>")
	}
	nextTokenXML := ""
	if nextToken != "" {
		nextTokenXML = "<nextToken>" + nextToken + "</nextToken>"
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DescribeDhcpOptionsResponse %s><requestId>%s</requestId><dhcpOptionsSet>%s</dhcpOptionsSet>%s</DescribeDhcpOptionsResponse>`,
		ec2Xmlns(), sim.NewUUID(), items.String(), nextTokenXML)
}

func ec2DhcpOptionsMatchesFilters(opts EC2DhcpOptions, filters map[string][]string) bool {
	for name, vals := range filters {
		switch name {
		case "dhcp-options-id":
			if !ec2StrInValues(opts.DhcpOptionsId, vals) {
				return false
			}
		case "owner-id":
			if !ec2StrInValues(opts.OwnerId, vals) {
				return false
			}
		case "key":
			found := false
			for _, c := range opts.DhcpConfigurations {
				if ec2StrInValues(c.Key, vals) {
					found = true
				}
			}
			if !found {
				return false
			}
		case "value":
			found := false
			for _, c := range opts.DhcpConfigurations {
				for _, v := range c.Values {
					if ec2StrInValues(v, vals) {
						found = true
					}
				}
			}
			if !found {
				return false
			}
		default:
			if handled, match := ec2TagFilterMatch(name, vals, opts.Tags); handled && !match {
				return false
			}
		}
	}
	return true
}

func handleAssociateDhcpOptions(w http.ResponseWriter, r *http.Request) {
	optsID := r.FormValue("DhcpOptionsId")
	vpcID := r.FormValue("VpcId")
	if optsID == "" || vpcID == "" {
		ec2ErrorXML(w, "MissingParameter", "DhcpOptionsId and VpcId are required", http.StatusBadRequest)
		return
	}
	vpc, ok := ec2Vpcs.Get(vpcID)
	if !ok {
		ec2ErrorXML(w, "InvalidVpcID.NotFound", fmt.Sprintf("The vpc ID %q does not exist", vpcID), http.StatusBadRequest)
		return
	}
	// "default" reverts the VPC to the default options set.
	if optsID != "default" {
		if _, ok := ec2DhcpOptions.Get(optsID); !ok {
			ec2ErrorXML(w, "InvalidDhcpOptionID.NotFound", fmt.Sprintf("The DHCP options set %q does not exist", optsID), http.StatusBadRequest)
			return
		}
	}
	vpc.DhcpOptionsId = optsID
	ec2Vpcs.Put(vpcID, vpc)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<AssociateDhcpOptionsResponse %s><requestId>%s</requestId><return>true</return></AssociateDhcpOptionsResponse>`, ec2Xmlns(), sim.NewUUID())
}

func handleDeleteDhcpOptions(w http.ResponseWriter, r *http.Request) {
	optsID := r.FormValue("DhcpOptionsId")
	if optsID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter DhcpOptionsId", http.StatusBadRequest)
		return
	}
	if _, ok := ec2DhcpOptions.Get(optsID); !ok {
		ec2ErrorXML(w, "InvalidDhcpOptionID.NotFound", fmt.Sprintf("The DHCP options set %q does not exist", optsID), http.StatusBadRequest)
		return
	}
	// A set still associated with a VPC cannot be deleted.
	for _, vpc := range ec2Vpcs.List() {
		if vpc.DhcpOptionsId == optsID {
			ec2ErrorXML(w, "DependencyViolation", fmt.Sprintf("The dhcpOptions %q has dependencies and cannot be deleted.", optsID), http.StatusBadRequest)
			return
		}
	}
	ec2DhcpOptions.Delete(optsID)
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DeleteDhcpOptionsResponse %s><requestId>%s</requestId><return>true</return></DeleteDhcpOptionsResponse>`, ec2Xmlns(), sim.NewUUID())
}
