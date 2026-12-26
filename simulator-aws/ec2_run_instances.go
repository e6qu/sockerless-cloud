package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
	"github.com/e6qu/sockerless-cloud/sim/idem"
)

// ok is false when the request supplies no LaunchTemplate.
func runInstancesLaunchTemplate(r *http.Request) (id, name, version string, data EC2LaunchTemplateData, ok bool, problem *awsCallError) {
	reqId := r.FormValue("LaunchTemplate.LaunchTemplateId")
	reqName := r.FormValue("LaunchTemplate.LaunchTemplateName")
	if reqId == "" && reqName == "" {
		return "", "", "", EC2LaunchTemplateData{}, false, nil
	}
	lt, verNum, problem := ec2ResolveLaunchTemplate(reqId, reqName, r.FormValue("LaunchTemplate.Version"))
	if problem != nil {
		return "", "", "", EC2LaunchTemplateData{}, false, problem
	}
	for _, v := range lt.Versions {
		if v.VersionNumber == verNum {
			data = v.Data
			break
		}
	}
	// DescribeInstances echoes the numeric version; the provider diff-suppresses
	// its $Latest / $Default config against it.
	return lt.LaunchTemplateId, lt.LaunchTemplateName, fmt.Sprintf("%d", verNum), data, true, nil
}

// ec2ResolveLaunchTemplate finds a launch template by ID or name and the
// version number a version selector ("", $Default, $Latest or a number) names.
func ec2ResolveLaunchTemplate(id, name, version string) (EC2LaunchTemplate, int64, *awsCallError) {
	lt, found := lookupLaunchTemplate(id, name)
	if !found {
		if id != "" {
			return lt, 0, &awsCallError{Status: http.StatusBadRequest, Code: "InvalidLaunchTemplateId.NotFound", Message: fmt.Sprintf("Launch template %s does not exist.", id)}
		}
		return lt, 0, &awsCallError{Status: http.StatusBadRequest, Code: "InvalidLaunchTemplateName.NotFoundException", Message: "The specified launch template name does not exist."}
	}
	switch version {
	case "", "$Default":
		return lt, lt.DefaultVersionNumber, nil
	case "$Latest":
		return lt, lt.LatestVersionNumber, nil
	}
	n, err := strconv.ParseInt(version, 10, 64)
	if err != nil || !ltHasVersion(lt, n) {
		return lt, 0, &awsCallError{Status: http.StatusBadRequest, Code: "InvalidLaunchTemplateId.VersionNotFound", Message: fmt.Sprintf("Launch template version %s does not exist.", version)}
	}
	return lt, n, nil
}

func runInstancesSecurityGroups(r *http.Request) []string {
	var groups []string
	for i := 1; ; i++ {
		v := r.FormValue(fmt.Sprintf("SecurityGroupId.%d", i))
		if v == "" {
			break
		}
		groups = append(groups, v)
	}
	for i := 1; ; i++ {
		v := r.FormValue(fmt.Sprintf("NetworkInterface.1.SecurityGroupId.%d", i))
		if v == "" {
			break
		}
		groups = append(groups, v)
	}
	return groups
}

// Amazon EC2 documents that launch template data applies to the instance.
func ec2FormOrLT(r *http.Request, key, ltVal string) string {
	if v := r.FormValue(key); v != "" {
		return v
	}
	return ltVal
}

func ec2BoolStr(s string) bool { return s == "true" || s == "1" }

func ec2AtoiOr(s string, def int) int {
	if s == "" {
		return def
	}
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil {
		return def
	}
	return n
}

// Match the BlockDeviceMapping by the simulator's root device name, else take
// the sole mapping, else the launch template's. Zero or "" means the AWS
// default, resolved in ec2CreateInstance.
func runInstancesRootBlockDevice(r *http.Request, lt EC2LaunchTemplateData) (int, string) {
	isRoot := func(dn string) bool {
		return dn == "/dev/sda1" || dn == "/dev/xvda" || dn == "/dev/xvda1"
	}
	var reqDev []struct{ dn, size, vtype string }
	for i := 1; ; i++ {
		dn := r.FormValue(fmt.Sprintf("BlockDeviceMapping.%d.DeviceName", i))
		if dn == "" {
			break
		}
		reqDev = append(reqDev, struct{ dn, size, vtype string }{
			dn,
			r.FormValue(fmt.Sprintf("BlockDeviceMapping.%d.Ebs.VolumeSize", i)),
			r.FormValue(fmt.Sprintf("BlockDeviceMapping.%d.Ebs.VolumeType", i)),
		})
	}
	for _, d := range reqDev {
		if isRoot(d.dn) || len(reqDev) == 1 {
			return ec2AtoiOr(d.size, 0), d.vtype
		}
	}
	for _, b := range lt.BlockDeviceMappings {
		if b.Ebs != nil && (isRoot(b.DeviceName) || len(lt.BlockDeviceMappings) == 1) {
			return ec2AtoiOr(b.Ebs.VolumeSize, 0), b.Ebs.VolumeType
		}
	}
	return 0, ""
}

// An On-Demand instance carries neither.
func ec2InstanceLifecycleXML(inst EC2Instance) string {
	if inst.InstanceLifecycle == "" {
		return ""
	}
	return "\n    <instanceLifecycle>" + inst.InstanceLifecycle + "</instanceLifecycle><spotInstanceRequestId>" + inst.SpotInstanceRequestId + "</spotInstanceRequestId>"
}

// errEC2Answered marks a launch that wrote its own refusal.
var errEC2Answered = errors.New("answered")

// The SDK fills ClientToken (Smithy idempotencyToken trait) and re-sends it on
// every retry: a retry with the same parameters replays the original
// reservation, and one with other parameters is refused
// (ec2-api-idempotency.md.gz).
func handleRunInstances(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		ec2ErrorXML(w, "InvalidParameterValue", err.Error(), http.StatusBadRequest)
		return
	}
	params := maps.Clone(r.Form)
	delete(params, "ClientToken")
	tok, replayed, err := ec2RunIdempotency.Do(ec2RunInstancesIdempotencyScope(r), r.FormValue("ClientToken"), params,
		func() (EC2RunInstancesToken, error) {
			if tok, ok := runInstances(w, r); ok {
				return tok, nil
			}
			return EC2RunInstancesToken{}, errEC2Answered
		})
	switch {
	case errors.Is(err, idem.ErrMismatch):
		ec2ErrorXML(w, "IdempotentParameterMismatch", "The client token was already used with different parameters.", http.StatusBadRequest)
	case err != nil:
	case replayed:
		writeRunInstancesReplay(w, tok)
	default:
		writeRunInstancesResponse(w, tok.ReservationId, tok.LaunchInstances)
	}
}

// ec2RunInstancesIdempotencyScope is the Availability Zone a request names,
// directly or through its subnet, where RunInstances is idempotent per zone,
// and the Region otherwise.
func ec2RunInstancesIdempotencyScope(r *http.Request) string {
	if zone := r.FormValue("Placement.AvailabilityZone"); zone != "" {
		return zone
	}
	subnetID := cmp.Or(r.FormValue("SubnetId"), r.FormValue("NetworkInterface.1.SubnetId"))
	if subnetID == "" {
		return awsRegion()
	}
	if subnet, ok := ec2Subnets.Get(subnetID); ok {
		return subnet.AvailabilityZone
	}
	return subnetID
}

func runInstances(w http.ResponseWriter, r *http.Request) (EC2RunInstancesToken, bool) {
	minCount, maxCount, ok := runInstancesCounts(w, r)
	if !ok {
		return EC2RunInstancesToken{}, false
	}
	// The launch template supplies image and type unless the request overrides
	// them, and DescribeInstances echoes it.
	ltID, _, ltVersion, ltData, hasLT, ltProblem := runInstancesLaunchTemplate(r)
	if ltProblem != nil {
		ec2ErrorXML(w, ltProblem.Code, ltProblem.Message, ltProblem.Status)
		return EC2RunInstancesToken{}, false
	}
	imageID := r.FormValue("ImageId")
	if imageID == "" {
		imageID = ltData.ImageId
	}
	if imageID == "" {
		ec2ErrorXML(w, "MissingParameter", "The request must contain the parameter ImageId", http.StatusBadRequest)
		return EC2RunInstancesToken{}, false
	}
	image, ok := ec2LookupImage(imageID)
	if !ok {
		ec2ErrorXML(w, "InvalidAMIID.NotFound", fmt.Sprintf("The image id '[%s]' does not exist", imageID), http.StatusBadRequest)
		return EC2RunInstancesToken{}, false
	}
	if _, err := ec2ImageRootFS(image); errors.Is(err, errEC2ImageNotBootable) {
		ec2ErrorXML(w, "InvalidAMIID.Unavailable", fmt.Sprintf("The image id '[%s]' is not available", imageID), http.StatusBadRequest)
		return EC2RunInstancesToken{}, false
	}
	instanceType := r.FormValue("InstanceType")
	if instanceType == "" {
		instanceType = ltData.InstanceType
	}
	if instanceType == "" {
		instanceType = "t3.micro"
	}
	if facts, ok := ec2LookupInstanceType(instanceType); ok && !slices.Contains(facts.Architectures, image.Architecture) {
		ec2ErrorXML(w, "InvalidParameterValue",
			fmt.Sprintf("The architecture '%s' of the specified instance type does not match the architecture '%s' of the specified AMI. Specify an instance type and an AMI that have matching architectures, and try again. You can use 'describe-instance-types' or 'describe-images' to discover the architecture of the instance type or AMI.", facts.Architectures[0], image.Architecture),
			http.StatusBadRequest)
		return EC2RunInstancesToken{}, false
	}
	// The AMI's instance type specification decides whether this type may launch
	// it.
	if !ec2ImageAllowsInstanceType(imageID, instanceType) {
		ec2ErrorXML(w, "InvalidParameterCombination",
			fmt.Sprintf("The instance type %q is not supported by the image %q", instanceType, imageID),
			http.StatusBadRequest)
		return EC2RunInstancesToken{}, false
	}
	if _, _, err := ec2InstanceBoot(image, instanceType); err != nil {
		ec2ErrorXML(w, "UnsupportedOperation", err.Error(), http.StatusBadRequest)
		return EC2RunInstancesToken{}, false
	}
	subnetID := r.FormValue("SubnetId")
	if subnetID == "" {
		subnetID = r.FormValue("NetworkInterface.1.SubnetId")
	}
	if subnetID == "" {
		// Without a subnet, launch into the default VPC.
		subnetID = defaultVPCSubnetID()
	}
	subnet, ok := ec2Subnets.Get(subnetID)
	if !ok {
		ec2ErrorXML(w, "InvalidSubnetID.NotFound", fmt.Sprintf("The subnet ID '%s' does not exist", subnetID), http.StatusBadRequest)
		return EC2RunInstancesToken{}, false
	}
	// ec2LaunchInstance places the workload.
	placement := EC2Placement{
		Tenancy:         r.FormValue("Placement.Tenancy"),
		HostId:          r.FormValue("Placement.HostId"),
		Affinity:        r.FormValue("Placement.Affinity"),
		GroupName:       r.FormValue("Placement.GroupName"),
		GroupId:         r.FormValue("Placement.GroupId"),
		PartitionNumber: ec2AtoiOr(r.FormValue("Placement.PartitionNumber"), 0),
	}
	if lt := ltData.Placement; lt != nil {
		if placement.Tenancy == "" {
			placement.Tenancy = lt.Tenancy
		}
		if placement.GroupName == "" {
			placement.GroupName = lt.GroupName
		}
	}
	var host EC2Host
	if placement.HostId != "" {
		var found bool
		if host, found = ec2Hosts.Get(placement.HostId); !found {
			ec2ErrorXML(w, "InvalidHostID.NotFound", fmt.Sprintf("The host ID %q does not exist", placement.HostId), http.StatusBadRequest)
			return EC2RunInstancesToken{}, false
		}
		if placement.Tenancy == "" {
			placement.Tenancy = "host"
		}
		// Hold the lock across the capacity check and the placements so concurrent
		// launches cannot share the last slot.
		ec2HostPlacementMu.Lock()
		defer ec2HostPlacementMu.Unlock()
	}
	reservationID := ec2ID("r")
	sgIDs := runInstancesSecurityGroups(r)
	if len(sgIDs) == 0 {
		sgIDs = ec2DefaultSecurityGroupIDs(subnet.VpcId)
	}
	launchTime := time.Now().UTC().Format(time.RFC3339)
	tags := parseTags(r)

	// Request value, else launch template value, else the documented default.
	// aws_instance reads these back; dropping them forces drift every plan.
	shutdownBehavior := ec2FormOrLT(r, "InstanceInitiatedShutdownBehavior", ltData.InstanceInitiatedShutdownBehavior)
	if shutdownBehavior == "" {
		shutdownBehavior = "stop"
	}
	if !ec2ValidShutdownBehavior(w, shutdownBehavior) {
		return EC2RunInstancesToken{}, false
	}
	var ltMetaTokens, ltMetaEndpoint, ltMetaHop, ltMetaTags, ltMetaIpv6 string
	if m := ltData.MetadataOptions; m != nil {
		ltMetaTokens, ltMetaEndpoint, ltMetaHop, ltMetaTags, ltMetaIpv6 = m.HttpTokens, m.HttpEndpoint, m.HttpPutResponseHopLimit, m.InstanceMetadataTags, m.HttpProtocolIpv6
	}
	// Each option takes the launch's value, then the account's default, then
	// (tokens and hop limit only) the AMI's, then EC2's.
	account := ec2AccountSettings()
	amiV2 := false
	if img, ok := ec2LookupImage(imageID); ok && img.ImdsSupport == "v2.0" {
		amiV2 = true
	}
	firstSet := func(values ...string) string {
		for _, v := range values {
			if v != "" {
				return v
			}
		}
		return ""
	}
	amiTokens, amiHop := "", ""
	if amiV2 {
		amiTokens, amiHop = "required", "2"
	}
	accountHop := ""
	if account.MetadataHopLimit > 0 {
		accountHop = strconv.Itoa(account.MetadataHopLimit)
	}
	metaTokens := firstSet(ec2FormOrLT(r, "MetadataOptions.HttpTokens", ltMetaTokens), account.MetadataHttpTokens, amiTokens, "optional")
	if account.MetadataTokensEnforced == "enabled" && metaTokens != "required" {
		ec2ErrorXML(w, "UnsupportedOperation", "You can't launch instances with IMDSv1 because httpTokensEnforced is enabled for this account. Either launch the instance with httpTokens=required or contact your account owner to disable httpTokensEnforced using the ModifyInstanceMetadataDefaults API or the account settings in the EC2 console.", http.StatusBadRequest)
		return EC2RunInstancesToken{}, false
	}
	metaEndpoint := firstSet(ec2FormOrLT(r, "MetadataOptions.HttpEndpoint", ltMetaEndpoint), account.MetadataHttpEndpoint, "enabled")
	metaTags := firstSet(ec2FormOrLT(r, "MetadataOptions.InstanceMetadataTags", ltMetaTags), account.MetadataInstanceTags, "disabled")
	metaHop := firstSet(ec2FormOrLT(r, "MetadataOptions.HttpPutResponseHopLimit", ltMetaHop), accountHop, amiHop, "1")
	rootSize, rootType := runInstancesRootBlockDevice(r, ltData)
	base := EC2InstanceCreateSpec{
		Context:                  r.Context(),
		ReservationId:            reservationID,
		ImageId:                  imageID,
		InstanceType:             instanceType,
		Subnet:                   subnet,
		SubnetId:                 subnetID,
		SecurityGroupIds:         sgIDs,
		Tags:                     tags,
		LaunchTime:               launchTime,
		State:                    "pending",
		KeyName:                  ec2FormOrLT(r, "KeyName", ltData.KeyName),
		IamInstanceProfileArn:    ec2FormOrLT(r, "IamInstanceProfile.Arn", ltData.IamInstanceProfileArn),
		IamInstanceProfileName:   ec2FormOrLT(r, "IamInstanceProfile.Name", ltData.IamInstanceProfileName),
		EbsOptimized:             ec2BoolStr(ec2FormOrLT(r, "EbsOptimized", ltData.EbsOptimized)),
		Monitoring:               ec2BoolStr(ec2FormOrLT(r, "Monitoring.Enabled", ltData.MonitoringEnabled)),
		UserData:                 ec2FormOrLT(r, "UserData", ltData.UserData),
		DisableApiTermination:    ec2BoolStr(ec2FormOrLT(r, "DisableApiTermination", ltData.DisableApiTermination)),
		ShutdownBehavior:         shutdownBehavior,
		SourceDestCheck:          true, // The AWS default; ModifyInstanceAttribute can disable it.
		CpuCoreCount:             ec2AtoiOr(r.FormValue("CpuOptions.CoreCount"), 0),
		CpuThreadsPerCore:        ec2AtoiOr(r.FormValue("CpuOptions.ThreadsPerCore"), 0),
		RootVolumeSize:           rootSize,
		RootVolumeType:           rootType,
		MetadataHttpTokens:       metaTokens,
		MetadataHttpEndpoint:     metaEndpoint,
		MetadataHopLimit:         ec2AtoiOr(metaHop, 1),
		MetadataInstanceTags:     metaTags,
		MetadataHttpProtocolIpv6: ec2FormOrLT(r, "MetadataOptions.HttpProtocolIpv6", ltMetaIpv6),
		Placement:                placement,
	}

	var spotOptions *EC2LTInstanceMarketOptions
	if ec2FormOrLT(r, "InstanceMarketOptions.MarketType", ec2LTMarketType(ltData)) == "spot" {
		spotOptions = &EC2LTInstanceMarketOptions{MarketType: "spot"}
		if lt := ltData.InstanceMarketOptions; lt != nil {
			*spotOptions = *lt
		}
		spotOptions.MaxPrice = ec2FormOrLT(r, "InstanceMarketOptions.SpotOptions.MaxPrice", spotOptions.MaxPrice)
		spotOptions.SpotInstanceType = ec2FormOrLT(r, "InstanceMarketOptions.SpotOptions.SpotInstanceType", spotOptions.SpotInstanceType)
		spotOptions.InstanceInterruptionBehavior = ec2FormOrLT(r, "InstanceMarketOptions.SpotOptions.InstanceInterruptionBehavior", spotOptions.InstanceInterruptionBehavior)
	}

	targeting := ec2CapacityTargetingFrom(r)
	if p := ec2CapacityTargetingProblem(targeting); p != nil {
		ec2ErrorXML(w, p.code, p.message, http.StatusBadRequest)
		return EC2RunInstancesToken{}, false
	}
	var instances []EC2Instance
	for i := 0; i < maxCount; i++ {
		if placement.HostId != "" {
			if refusal := ec2HostRefusal(host, instanceType); refusal != "" {
				if i < minCount {
					ec2ErrorXML(w, "InsufficientHostCapacity", refusal, http.StatusBadRequest)
					return EC2RunInstancesToken{}, false
				}
				break
			}
		}
		ec2HostCapacityMu.Lock()
		if !ec2HostHoldsInstanceType(instanceType, "") {
			ec2HostCapacityMu.Unlock()
			if i < minCount {
				ec2ErrorXML(w, "InsufficientInstanceCapacity", ec2InsufficientCapacity, http.StatusInternalServerError)
				return EC2RunInstancesToken{}, false
			}
			break
		}
		privateIP := ""
		if i == 0 {
			privateIP = r.FormValue("PrivateIpAddress")
			if privateIP == "" {
				privateIP = r.FormValue("NetworkInterface.1.PrivateIpAddress")
			}
		}
		if privateIP == "" {
			ip, err := AllocateSubnetIP(subnetID)
			if err != nil {
				ec2HostCapacityMu.Unlock()
				if i < minCount {
					ec2ErrorXML(w, "InsufficientFreeAddressesInSubnet", err.Error(), http.StatusBadRequest)
					return EC2RunInstancesToken{}, false
				}
				break
			}
			privateIP = ip
		}
		ipv6, ipv6Prefixes, code, err := ec2IPv6Request(r, ec2RunInstancesIPv6Keys(r, i == 0), subnet)
		if err != nil {
			ec2HostCapacityMu.Unlock()
			if i < minCount {
				ec2ErrorXML(w, code, err.Error(), http.StatusBadRequest)
				return EC2RunInstancesToken{}, false
			}
			break
		}
		spec := base
		spec.PrivateIP = privateIP
		spec.Ipv6Addresses, spec.Ipv6Prefixes = ipv6, ipv6Prefixes
		spec.PrimaryIpv6 = r.FormValue("EnablePrimaryIpv6") == "true" || r.FormValue("NetworkInterface.1.PrimaryIpv6") == "true"
		spec.AmiLaunchIndex = i
		ec2CapacityMu.Lock()
		crID, capProblem := ec2ClaimCapacity(targeting, instanceType, subnet.AvailabilityZone, placement.Tenancy)
		if capProblem != nil {
			ec2CapacityMu.Unlock()
			ec2HostCapacityMu.Unlock()
			if i < minCount {
				ec2ErrorXML(w, capProblem.code, capProblem.message, http.StatusBadRequest)
				return EC2RunInstancesToken{}, false
			}
			break
		}
		inst, err := ec2CreateInstance(spec)
		if err == nil {
			inst.CapacityReservationId = crID
			inst.CapacityReservationPreference = targeting.Preference
			inst.CapacityReservationTargetId = targeting.TargetId
			inst.CapacityReservationTargetGroup = targeting.TargetGroup
			ec2Instances.Put(inst.InstanceId, inst)
		}
		ec2CapacityMu.Unlock()
		ec2HostCapacityMu.Unlock()
		if err != nil {
			if i < minCount {
				ec2ErrorXML(w, "InsufficientFreeAddressesInSubnet", fmt.Sprintf("failed to attach real EC2 network interface: %v", err), http.StatusServiceUnavailable)
				return EC2RunInstancesToken{}, false
			}
			break
		}
		if spotOptions != nil {
			inst = ec2FulfilSpotLaunch(inst, *spotOptions, tags)
		}
		if hasLT {
			// DescribeInstances has no LaunchTemplate field; AWS records provenance as
			// system tags, which the provider flattens into aws_instance.launch_template.
			inst.Tags = append(inst.Tags,
				EC2Tag{Key: "aws:ec2launchtemplate:id", Value: ltID},
				EC2Tag{Key: "aws:ec2launchtemplate:version", Value: ltVersion})
			ec2Instances.Put(inst.InstanceId, inst)
		}
		instances = append(instances, inst)
		instanceID := inst.InstanceId
		bg.Go(func() {
			if _, err := ec2LaunchInstance(instanceID, nil); err != nil {
				fmt.Fprintf(os.Stderr, "failed to boot real EC2 instance %s: %v\n", instanceID, err)
			}
		})
	}

	return EC2RunInstancesToken{ReservationId: reservationID, LaunchInstances: instances}, true
}

func writeRunInstancesResponse(w http.ResponseWriter, reservationID string, instances []EC2Instance) {
	var instanceItems strings.Builder
	for _, inst := range instances {
		instanceItems.WriteString(ec2InstanceXML(inst))
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<RunInstancesResponse %s>
  <requestId>%s</requestId>
  <reservationId>%s</reservationId>
  <ownerId>%s</ownerId>
  <groupSet/>
  <instancesSet>%s</instancesSet>
</RunInstancesResponse>`, ec2Xmlns(), sim.NewUUID(), reservationID, ec2Owner(), instanceItems.String())
}

// Replays the original reservation for an idempotent retry.
func writeRunInstancesReplay(w http.ResponseWriter, tok EC2RunInstancesToken) {
	// Replay the original response, instances still "pending": re-reading live
	// state would race the asynchronous pending → running transition.
	writeRunInstancesResponse(w, tok.ReservationId, tok.LaunchInstances)
}

func runInstancesCounts(w http.ResponseWriter, r *http.Request) (int, int, bool) {
	minCount, maxCount := 1, 1
	if v := r.FormValue("MinCount"); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &minCount); err != nil || minCount < 1 {
			ec2ErrorXML(w, "InvalidParameterValue", "MinCount must be greater than 0", http.StatusBadRequest)
			return 0, 0, false
		}
	}
	if v := r.FormValue("MaxCount"); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &maxCount); err != nil || maxCount < 1 {
			ec2ErrorXML(w, "InvalidParameterValue", "MaxCount must be greater than 0", http.StatusBadRequest)
			return 0, 0, false
		}
	}
	if minCount > maxCount {
		ec2ErrorXML(w, "InvalidParameterCombination", "MinCount cannot be greater than MaxCount", http.StatusBadRequest)
		return 0, 0, false
	}
	return minCount, maxCount, true
}

type EC2InstanceCreateSpec struct {
	Context       context.Context
	ReservationId string
	// The instance's position among those its request launched.
	AmiLaunchIndex         int
	ImageId                string
	InstanceType           string
	Subnet                 EC2Subnet
	SubnetId               string
	PrivateIP              string
	SecurityGroupIds       []string
	Tags                   []EC2Tag
	LaunchTime             string
	KeyName                string
	State                  string
	IamInstanceProfileArn  string
	IamInstanceProfileName string
	EbsOptimized           bool
	Monitoring             bool
	UserData               string
	DisableApiTermination  bool
	SourceDestCheck        bool
	CpuCoreCount           int
	CpuThreadsPerCore      int
	RootVolumeSize         int
	RootVolumeType         string
	// InstanceInitiatedShutdownBehavior: "stop" or "terminate".
	ShutdownBehavior         string
	MetadataHttpTokens       string
	MetadataHttpEndpoint     string
	MetadataHopLimit         int
	MetadataInstanceTags     string
	MetadataHttpProtocolIpv6 string
	Placement                EC2Placement
	Ipv6Addresses            []string
	Ipv6Prefixes             []string
	PrimaryIpv6              bool
}

func ec2CreateInstance(spec EC2InstanceCreateSpec) (EC2Instance, error) {
	if spec.State == "" {
		spec.State = "pending"
	}
	if spec.Context == nil {
		spec.Context = context.Background()
	}
	image, ok := ec2LookupImage(spec.ImageId)
	if !ok {
		return EC2Instance{}, fmt.Errorf("InvalidAMIID.NotFound: The image id '[%s]' does not exist", spec.ImageId)
	}
	bootMode, nitroTPM, err := ec2InstanceBoot(image, spec.InstanceType)
	if err != nil {
		return EC2Instance{}, fmt.Errorf("UnsupportedOperation: %w", err)
	}
	instanceID := ec2ID("i")
	eniID := ec2ID("eni")
	rootDevice := "/dev/sda1"
	rootVolSize := spec.RootVolumeSize
	if rootVolSize == 0 {
		rootVolSize = 8
	}
	rootVolType := spec.RootVolumeType
	if rootVolType == "" {
		rootVolType = "gp3"
	}
	inst := EC2Instance{
		InstanceId:               instanceID,
		ReservationId:            spec.ReservationId,
		AmiLaunchIndex:           spec.AmiLaunchIndex,
		ImageId:                  spec.ImageId,
		InstanceType:             spec.InstanceType,
		SubnetId:                 spec.SubnetId,
		VpcId:                    spec.Subnet.VpcId,
		State:                    spec.State,
		PrivateIpAddress:         spec.PrivateIP,
		SecurityGroupIds:         spec.SecurityGroupIds,
		Tags:                     spec.Tags,
		LaunchTime:               spec.LaunchTime,
		KeyName:                  spec.KeyName,
		Architecture:             ec2ImageArchitecture(spec.ImageId),
		RootDeviceName:           rootDevice,
		NetworkInterfaceId:       eniID,
		IamInstanceProfileArn:    spec.IamInstanceProfileArn,
		IamInstanceProfileName:   spec.IamInstanceProfileName,
		EbsOptimized:             spec.EbsOptimized,
		Monitoring:               spec.Monitoring,
		UserData:                 spec.UserData,
		DisableApiTermination:    spec.DisableApiTermination,
		ShutdownBehavior:         spec.ShutdownBehavior,
		SourceDestCheck:          spec.SourceDestCheck,
		CpuCoreCount:             spec.CpuCoreCount,
		CpuThreadsPerCore:        spec.CpuThreadsPerCore,
		RootVolumeSize:           rootVolSize,
		RootVolumeType:           rootVolType,
		MetadataHttpTokens:       spec.MetadataHttpTokens,
		MetadataHttpEndpoint:     spec.MetadataHttpEndpoint,
		MetadataHopLimit:         spec.MetadataHopLimit,
		MetadataInstanceTags:     spec.MetadataInstanceTags,
		MetadataHttpProtocolIpv6: spec.MetadataHttpProtocolIpv6,
		Placement:                spec.Placement,
		BootMode:                 image.BootMode,
		CurrentInstanceBootMode:  bootMode,
	}
	if bootMode == ec2BootModeUEFI {
		inst.UefiData = image.UefiData
		if inst.UefiData == "" {
			inst.UefiData = ec2EmptyUEFIVariableStore()
		}
	}
	if nitroTPM {
		inst.TpmSupport = "v2.0"
		if err := ec2CreateEndorsementKeys(instanceID); err != nil {
			return EC2Instance{}, err
		}
	}
	inst.RootVolumeId = "vol-" + strings.TrimPrefix(instanceID, "i-")
	ec2Instances.Put(instanceID, inst)
	ec2NetworkInterfaces.Put(eniID, EC2NetworkInterface{
		NetworkInterfaceId:  eniID,
		SubnetId:            spec.SubnetId,
		VpcId:               spec.Subnet.VpcId,
		PrivateIpAddress:    spec.PrivateIP,
		Ipv6Addresses:       spec.Ipv6Addresses,
		Ipv6Prefixes:        spec.Ipv6Prefixes,
		PrimaryIpv6:         spec.PrimaryIpv6 && len(spec.Ipv6Addresses) > 0,
		Status:              "in-use",
		AttachmentId:        "eni-attach-" + eniID,
		InstanceId:          instanceID,
		DeviceIndex:         0,
		DeleteOnTermination: true,
		SecurityGroupIds:    spec.SecurityGroupIds,
		Tags:                spec.Tags,
		OwnerId:             ec2Owner(),
	})
	rootVolumeID := inst.RootVolumeId
	rootVolume := EC2Volume{
		VolumeId:         rootVolumeID,
		Size:             rootVolSize,
		SnapshotId:       "snap-" + strings.TrimPrefix(spec.ImageId, "ami-"),
		AvailabilityZone: spec.Subnet.AvailabilityZone,
		State:            "in-use",
		CreateTime:       spec.LaunchTime,
		VolumeType:       rootVolType,
		Tags:             spec.Tags,
		Attachments: []EC2VolumeAttachment{{
			VolumeId:            rootVolumeID,
			InstanceId:          instanceID,
			Device:              rootDevice,
			State:               "attached",
			AttachTime:          spec.LaunchTime,
			DeleteOnTermination: true,
		}},
	}
	rootVolume.HostPath = EBSVolumeHostDir(rootVolumeID)
	ec2Volumes.Put(rootVolumeID, rootVolume)
	return inst, nil
}

// A request that describes its primary interface in NetworkInterface.1 names
// that interface's IPv6 addresses there, and one that does not names them in
// RunInstances' own parameters.
func ec2RunInstancesIPv6Keys(r *http.Request, first bool) ec2IPv6Keys {
	if r.FormValue("NetworkInterface.1.DeviceIndex") != "" || r.FormValue("NetworkInterface.1.SubnetId") != "" {
		return ec2IPv6Keys{prefix: "NetworkInterface.1.", addressList: "Ipv6Addresses", named: first}
	}
	return ec2IPv6Keys{addressList: "Ipv6Address", named: first}
}
