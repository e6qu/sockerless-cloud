package aws_cli_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// aws CLI 2.26.6 lacks copy-volumes, import-volume,
// restore-volume-from-recycle-bin, list-volumes-in-recycle-bin,
// create-delegate-mac-volume-ownership-task,
// create-mac-system-integrity-protection-modification-task,
// modify-public-ip-dns-name-options and
// create/update-interruptible-capacity-reservation-allocation; the SDK tests
// cover them.

func TestEC2CLI_VolumesSnapshots(t *testing.T) {
	t.Parallel()
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }

	vpc := q("ec2", "create-vpc", "--cidr-block", "10.220.0.0/16",
		"--query", "Vpc.VpcId", "--output", "text")
	subnet := q("ec2", "create-subnet", "--vpc-id", vpc, "--cidr-block", "10.220.1.0/24",
		"--query", "Subnet.SubnetId", "--output", "text")
	inst := q("ec2", "run-instances", "--image-id", ec2AmazonLinuxAMI(t), "--instance-type", "t3.micro",
		"--subnet-id", subnet, "--query", "Instances[0].InstanceId", "--output", "text")
	terminateCLIInstanceOnCleanup(t, inst)

	vol := q("ec2", "create-volume", "--availability-zone", "us-east-1a", "--size", "12",
		"--query", "VolumeId", "--output", "text")
	runCLI(t, awsCLI("ec2", "attach-volume", "--volume-id", vol, "--instance-id", inst, "--device", "/dev/sdf"))

	snaps := q("ec2", "create-snapshots", "--instance-specification", "InstanceId="+inst,
		"--description", "cli-set", "--query", "Snapshots[].VolumeId", "--output", "text")
	if !strings.Contains(snaps, vol) {
		t.Fatalf("create-snapshots set must include the data volume %q, got %q", vol, snaps)
	}

	status := q("ec2", "describe-volume-status", "--volume-ids", vol,
		"--query", "VolumeStatuses[0].VolumeStatus.Status", "--output", "text")
	if status != "ok" {
		t.Fatalf("describe-volume-status: got %q, want ok", status)
	}

	runCLI(t, awsCLI("ec2", "enable-volume-io", "--volume-id", vol))
}

func TestEC2CLI_RecycleBinTasks(t *testing.T) {
	t.Parallel()
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }

	if out := q("ec2", "list-snapshots-in-recycle-bin", "--query", "Snapshots", "--output", "json"); out != "[]" {
		t.Fatalf("list-snapshots-in-recycle-bin: got %q, want []", out)
	}
	if out := q("ec2", "describe-locked-snapshots", "--query", "Snapshots", "--output", "json"); out != "[]" {
		t.Fatalf("describe-locked-snapshots: got %q, want []", out)
	}

	vpc := q("ec2", "create-vpc", "--cidr-block", "10.221.0.0/16",
		"--query", "Vpc.VpcId", "--output", "text")
	subnet := q("ec2", "create-subnet", "--vpc-id", vpc, "--cidr-block", "10.221.1.0/24",
		"--query", "Subnet.SubnetId", "--output", "text")
	inst := q("ec2", "run-instances", "--image-id", ec2AmazonLinuxAMI(t), "--instance-type", "t3.micro",
		"--subnet-id", subnet, "--query", "Instances[0].InstanceId", "--output", "text")
	terminateCLIInstanceOnCleanup(t, inst)
	runCLI(t, awsCLI("ec2", "wait", "instance-running", "--instance-ids", inst))
	rootQuery := "Reservations[0].Instances[0].BlockDeviceMappings[0].Ebs.VolumeId"
	launchRoot := q("ec2", "describe-instances", "--instance-ids", inst, "--query", rootQuery, "--output", "text")

	ubuntu := ec2UbuntuAMI(t)
	task := q("ec2", "create-replace-root-volume-task", "--instance-id", inst, "--image-id", ubuntu,
		"--delete-replaced-root-volume", "--query", "ReplaceRootVolumeTask.ReplaceRootVolumeTaskId", "--output", "text")
	if task == "" {
		t.Fatal("create-replace-root-volume-task returned empty task id")
	}
	// The AWS CLI has no waiter for a root volume replacement task, so poll its state.
	for deadline := time.Now().Add(5 * time.Minute); ; time.Sleep(time.Second) {
		state := q("ec2", "describe-replace-root-volume-tasks", "--filters", "Name=instance-id,Values="+inst,
			"--query", "ReplaceRootVolumeTasks[0].TaskState", "--output", "text")
		if state == "succeeded" {
			break
		}
		if state == "failed" || state == "failed-detached" || time.Now().After(deadline) {
			t.Fatalf("root volume replacement task %s is %s", task, state)
		}
	}
	if got := q("ec2", "describe-instances", "--instance-ids", inst,
		"--query", "Reservations[0].Instances[0].[ImageId,State.Name]", "--output", "text"); got != ubuntu+"\trunning" {
		t.Fatalf("after the replacement the instance reports %q, want %q running", got, ubuntu)
	}
	if root := q("ec2", "describe-instances", "--instance-ids", inst, "--query", rootQuery, "--output", "text"); root == launchRoot {
		t.Fatalf("the root volume is still %s", launchRoot)
	}
	if left := q("ec2", "describe-volumes", "--filters", "Name=volume-id,Values="+launchRoot,
		"--query", "length(Volumes)", "--output", "text"); left != "0" {
		t.Fatalf("the replaced root volume %s was kept: %s", launchRoot, left)
	}
}

func TestEC2CLI_CoipDefaultVpc(t *testing.T) {
	t.Parallel()
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }

	pool := q("ec2", "create-coip-pool", "--local-gateway-route-table-id", "lgw-rtb-0123456789abcdef0",
		"--query", "CoipPool.PoolId", "--output", "text")
	if pool == "" {
		t.Fatal("create-coip-pool returned empty pool id")
	}
	cidr := q("ec2", "create-coip-cidr", "--cidr", "10.41.0.0/24", "--coip-pool-id", pool,
		"--query", "CoipCidr.Cidr", "--output", "text")
	if cidr != "10.41.0.0/24" {
		t.Fatalf("create-coip-cidr: got %q, want 10.41.0.0/24", cidr)
	}
	del := q("ec2", "delete-coip-cidr", "--cidr", "10.41.0.0/24", "--coip-pool-id", pool,
		"--query", "CoipCidr.Cidr", "--output", "text")
	if del != "10.41.0.0/24" {
		t.Fatalf("delete-coip-cidr: got %q, want 10.41.0.0/24", del)
	}

	// The account holds a default VPC and a default subnet per zone, so
	// create-default-vpc fails, as does a second default subnet in a zone.
	runCLIExpectError(t, awsCLI("ec2", "create-default-vpc"))
	out := runCLIExpectError(t, awsCLI("ec2", "create-default-subnet", "--availability-zone", "us-east-1c"))
	if !strings.Contains(out, "DefaultSubnetAlreadyExistsInAvailabilityZone") {
		t.Fatalf("create-default-subnet in a zone with a default subnet: got %q", out)
	}
	sn := q("ec2", "describe-subnets", "--filters", "Name=default-for-az,Values=true", "Name=availability-zone,Values=us-east-1c",
		"--query", "Subnets[].[CidrBlock,DefaultForAz]", "--output", "text")
	if sn != "172.31.32.0/20\tTrue" {
		t.Fatalf("the zone's default subnet: got %q, want the third /20 of the default VPC", sn)
	}
	out = runCLIExpectError(t, awsCLI("ec2", "create-default-subnet", "--availability-zone", "us-east-1c", "--availability-zone-id", "use1-az3"))
	if !strings.Contains(out, "InvalidParameterCombination") {
		t.Fatalf("create-default-subnet with both zone members: got %q", out)
	}
}

func TestEC2CLI_PrefixListsSecurityGroups(t *testing.T) {
	t.Parallel()
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }

	names := q("ec2", "describe-prefix-lists",
		"--query", "PrefixLists[].PrefixListName", "--output", "text")
	if !strings.Contains(names, "com.amazonaws.us-east-1.s3") {
		t.Fatalf("describe-prefix-lists must include the S3 gateway-endpoint list, got %q", names)
	}

	plID := q("ec2", "create-managed-prefix-list", "--prefix-list-name", "cli-test-pl",
		"--address-family", "IPv4", "--max-entries", "5",
		"--entries", "Cidr=10.60.0.0/24,Description=one",
		"--query", "PrefixList.PrefixListId", "--output", "text")
	if assoc := q("ec2", "get-managed-prefix-list-associations", "--prefix-list-id", plID,
		"--query", "PrefixListAssociations", "--output", "json"); assoc != "[]" {
		t.Fatalf("get-managed-prefix-list-associations: got %q, want []", assoc)
	}
	restored := q("ec2", "restore-managed-prefix-list-version", "--prefix-list-id", plID,
		"--current-version", "1", "--previous-version", "1",
		"--query", "PrefixList.PrefixListId", "--output", "text")
	if restored != plID {
		t.Fatalf("restore-managed-prefix-list-version: got %q, want %q", restored, plID)
	}

	vpc := q("ec2", "create-vpc", "--cidr-block", "10.222.0.0/16",
		"--query", "Vpc.VpcId", "--output", "text")
	sg := q("ec2", "create-security-group", "--group-name", "cli-sg-refs",
		"--description", "refs", "--vpc-id", vpc, "--query", "GroupId", "--output", "text")

	forVpc := q("ec2", "get-security-groups-for-vpc", "--vpc-id", vpc,
		"--query", "SecurityGroupForVpcs[].GroupId", "--output", "text")
	if !strings.Contains(forVpc, sg) {
		t.Fatalf("get-security-groups-for-vpc must list %q, got %q", sg, forVpc)
	}
	if refs := q("ec2", "describe-security-group-references", "--group-id", sg,
		"--query", "SecurityGroupReferenceSet", "--output", "json"); refs != "[]" {
		t.Fatalf("describe-security-group-references: got %q, want []", refs)
	}
	if stale := q("ec2", "describe-stale-security-groups", "--vpc-id", vpc,
		"--query", "StaleSecurityGroupSet", "--output", "json"); stale != "[]" {
		t.Fatalf("describe-stale-security-groups: got %q, want []", stale)
	}
}

func TestEC2CLI_LaunchTemplateDnsEni(t *testing.T) {
	t.Parallel()
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }

	vpc := q("ec2", "create-vpc", "--cidr-block", "10.223.0.0/16",
		"--query", "Vpc.VpcId", "--output", "text")
	subnet := q("ec2", "create-subnet", "--vpc-id", vpc, "--cidr-block", "10.223.1.0/24",
		"--query", "Subnet.SubnetId", "--output", "text")
	inst := q("ec2", "run-instances", "--image-id", ec2AmazonLinuxAMI(t), "--instance-type", "t3.small",
		"--subnet-id", subnet, "--query", "Instances[0].InstanceId", "--output", "text")
	terminateCLIInstanceOnCleanup(t, inst)

	img := q("ec2", "get-launch-template-data", "--instance-id", inst,
		"--query", "LaunchTemplateData.ImageId", "--output", "text")
	if img != ec2AmazonLinuxAMI(t) {
		t.Fatalf("get-launch-template-data: ImageId %q, want ami-12345678", img)
	}

	ltID := q("ec2", "create-launch-template", "--launch-template-name", "cli-lt-data",
		"--launch-template-data", "ImageId=ami-11111111",
		"--query", "LaunchTemplate.LaunchTemplateId", "--output", "text")
	runCLI(t, awsCLI("ec2", "create-launch-template-version", "--launch-template-id", ltID,
		"--launch-template-data", "ImageId=ami-22222222"))
	deleted := q("ec2", "delete-launch-template-versions", "--launch-template-id", ltID,
		"--versions", "2", "--query", "SuccessfullyDeletedLaunchTemplateVersions[0].VersionNumber", "--output", "text")
	if deleted != "2" {
		t.Fatalf("delete-launch-template-versions: deleted %q, want 2", deleted)
	}

	tenancy := q("ec2", "modify-vpc-tenancy", "--vpc-id", vpc, "--instance-tenancy", "default",
		"--query", "ReturnValue", "--output", "text")
	if tenancy != "True" {
		t.Fatalf("modify-vpc-tenancy: got %q, want True", tenancy)
	}
	runCLI(t, awsCLI("ec2", "modify-private-dns-name-options", "--instance-id", inst,
		"--enable-resource-name-dns-a-record"))
	runCLI(t, awsCLI("ec2", "send-diagnostic-interrupt", "--instance-id", inst))

	eni := q("ec2", "create-network-interface", "--subnet-id", subnet,
		"--query", "NetworkInterface.NetworkInterfaceId", "--output", "text")
	check := q("ec2", "describe-network-interface-attribute", "--network-interface-id", eni,
		"--attribute", "sourceDestCheck", "--query", "SourceDestCheck.Value", "--output", "text")
	if check != "True" {
		t.Fatalf("describe-network-interface-attribute sourceDestCheck: got %q, want True", check)
	}
	runCLI(t, awsCLI("ec2", "reset-network-interface-attribute", "--network-interface-id", eni,
		"--source-dest-check", "sourceDestCheck"))

	rt := q("ec2", "create-route-table", "--vpc-id", vpc, "--query", "RouteTable.RouteTableId", "--output", "text")
	assoc := q("ec2", "associate-route-table", "--route-table-id", rt, "--subnet-id", subnet,
		"--query", "AssociationId", "--output", "text")
	rt2 := q("ec2", "create-route-table", "--vpc-id", vpc, "--query", "RouteTable.RouteTableId", "--output", "text")
	newAssoc := q("ec2", "replace-route-table-association", "--association-id", assoc, "--route-table-id", rt2,
		"--query", "NewAssociationId", "--output", "text")
	if newAssoc == "" || newAssoc == assoc {
		t.Fatalf("replace-route-table-association must return a fresh id, got %q (old %q)", newAssoc, assoc)
	}

	ep := q("ec2", "create-vpc-endpoint", "--vpc-id", vpc, "--service-name", "com.amazonaws.us-east-1.s3",
		"--vpc-endpoint-type", "Gateway", "--query", "VpcEndpoint.VpcEndpointId", "--output", "text")
	mod := q("ec2", "modify-vpc-endpoint", "--vpc-endpoint-id", ep, "--add-route-table-ids", rt,
		"--query", "Return", "--output", "text")
	if mod != "True" {
		t.Fatalf("modify-vpc-endpoint: got %q, want True", mod)
	}
	if policy := q("ec2", "describe-vpc-endpoints", "--vpc-endpoint-ids", ep, "--query", "VpcEndpoints[0].PolicyDocument", "--output", "text"); policy != `{"Version":"2008-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"*","Resource":"*"}]}` {
		t.Fatalf("an endpoint created without a policy holds the default full-access policy, got %q", policy)
	}
	runCLI(t, awsCLI("ec2", "modify-vpc-endpoint", "--vpc-endpoint-id", ep, "--remove-route-table-ids", rt,
		"--policy-document", `{"Statement":[{"Effect":"Deny","Principal":"*","Action":"*","Resource":"*"}]}`))
	runCLI(t, awsCLI("ec2", "modify-vpc-endpoint", "--vpc-endpoint-id", ep, "--reset-policy"))
	if v := q("ec2", "describe-vpc-endpoints", "--vpc-endpoint-ids", ep,
		"--query", "[length(VpcEndpoints[0].RouteTableIds), contains(VpcEndpoints[0].PolicyDocument, '\"Effect\":\"Allow\"')]", "--output", "text"); v != "0\tTrue" {
		t.Fatalf("remove-route-table-ids and reset-policy: got %q, want no route table and the default policy", v)
	}

	defaultGroup := q("ec2", "describe-security-groups", "--filters", "Name=vpc-id,Values="+vpc, "Name=group-name,Values=default",
		"--query", "SecurityGroups[0].GroupId", "--output", "text")
	other := q("ec2", "create-security-group", "--group-name", "vpce-cli-group", "--description", "endpoint", "--vpc-id", vpc,
		"--query", "GroupId", "--output", "text")
	iface := q("ec2", "create-vpc-endpoint", "--vpc-id", vpc, "--service-name", "com.amazonaws.us-east-1.sqs",
		"--vpc-endpoint-type", "Interface", "--subnet-ids", subnet, "--query", "VpcEndpoint.VpcEndpointId", "--output", "text")
	groups := func() string {
		return q("ec2", "describe-vpc-endpoints", "--vpc-endpoint-ids", iface, "--query", "VpcEndpoints[0].Groups[].GroupId", "--output", "text")
	}
	if v := groups(); v != defaultGroup {
		t.Fatalf("an interface endpoint created without groups: got %q, want the VPC's default group %q", v, defaultGroup)
	}
	if policy := q("ec2", "describe-vpc-endpoints", "--vpc-endpoint-ids", iface, "--query", "VpcEndpoints[0].PolicyDocument", "--output", "text"); policy !=
		"{\n  \"Statement\": [\n    {\n      \"Action\": \"*\", \n      \"Effect\": \"Allow\", \n      \"Principal\": \"*\", \n      \"Resource\": \"*\"\n    }\n  ]\n}" {
		t.Fatalf("an interface endpoint created without a policy reads back the default policy's interface form, got %q", policy)
	}
	runCLI(t, awsCLI("ec2", "modify-vpc-endpoint", "--vpc-endpoint-id", iface,
		"--add-security-group-ids", other, "--remove-security-group-ids", defaultGroup))
	if v := groups(); v != other {
		t.Fatalf("modify-vpc-endpoint security groups: got %q, want %q", v, other)
	}
	ifaceENI := q("ec2", "describe-vpc-endpoints", "--vpc-endpoint-ids", iface, "--query", "VpcEndpoints[0].NetworkInterfaceIds[0]", "--output", "text")
	if v := q("ec2", "describe-network-interfaces", "--network-interface-ids", ifaceENI,
		"--query", "NetworkInterfaces[0].Groups[].GroupId", "--output", "text"); v != other {
		t.Fatalf("the endpoint's network interface groups: got %q, want %q", v, other)
	}
	runCLI(t, awsCLI("ec2", "delete-vpc-endpoints", "--vpc-endpoint-ids", iface, ep))
}

func TestEC2CLI_Ipv6Credit(t *testing.T) {
	t.Parallel()
	q := func(args ...string) string { return strings.TrimSpace(runCLI(t, awsCLI(args...))) }

	_, subnet, _ := cliDualStackSubnet(t, "10.224")
	eni := q("ec2", "create-network-interface", "--subnet-id", subnet,
		"--query", "NetworkInterface.NetworkInterfaceId", "--output", "text")

	var assigned []string
	require.NoError(t, json.Unmarshal([]byte(q("ec2", "assign-ipv6-addresses", "--network-interface-id", eni, "--ipv6-address-count", "2",
		"--query", "AssignedIpv6Addresses", "--output", "json")), &assigned))
	require.Len(t, assigned, 2)
	held := q("ec2", "describe-network-interfaces", "--network-interface-ids", eni,
		"--query", "NetworkInterfaces[0].Ipv6Addresses[].Ipv6Address", "--output", "text")
	for _, a := range assigned {
		require.Contains(t, held, a)
	}
	unassigned := q("ec2", "unassign-ipv6-addresses", "--network-interface-id", eni,
		"--ipv6-addresses", assigned[0], "--query", "UnassignedIpv6Addresses", "--output", "text")
	require.Equal(t, assigned[0], unassigned)
	runCLI(t, awsCLI("ec2", "unassign-private-ip-addresses", "--network-interface-id", eni,
		"--private-ip-addresses", "10.224.1.55"))

	if pools := q("ec2", "describe-ipv6-pools", "--pool-ids", "ipv6pool-ec2-0123456789abcdef0", "--query", "Ipv6Pools", "--output", "json"); pools != "[]" {
		t.Fatalf("describe-ipv6-pools: got %q, want []", pools)
	}
	if cidrs := q("ec2", "get-associated-ipv6-pool-cidrs", "--pool-id", "ipv6pool-ec2-0123456789abcdef0",
		"--query", "Ipv6CidrAssociations", "--output", "json"); cidrs != "[]" {
		t.Fatalf("get-associated-ipv6-pool-cidrs: got %q, want []", cidrs)
	}

	credit := q("ec2", "get-default-credit-specification", "--instance-family", "t3",
		"--query", "InstanceFamilyCreditSpecification.CpuCredits", "--output", "text")
	if credit != "unlimited" {
		t.Fatalf("get-default-credit-specification t3: got %q, want unlimited", credit)
	}
	mod := q("ec2", "modify-default-credit-specification", "--instance-family", "t3", "--cpu-credits", "standard",
		"--query", "InstanceFamilyCreditSpecification.CpuCredits", "--output", "text")
	if mod != "standard" {
		t.Fatalf("modify-default-credit-specification: got %q, want standard", mod)
	}
	az := q("ec2", "modify-availability-zone-group", "--group-name", "us-east-1-wl1-bos-wlz-1",
		"--opt-in-status", "opted-in", "--query", "Return", "--output", "text")
	if az != "True" {
		t.Fatalf("modify-availability-zone-group: got %q, want True", az)
	}

	if tasks := q("ec2", "describe-export-tasks", "--query", "ExportTasks", "--output", "json"); tasks != "[]" {
		t.Fatalf("describe-export-tasks: got %q, want []", tasks)
	}
	runCLI(t, awsCLI("ec2", "cancel-export-task", "--export-task-id", "export-i-0123456789abcdef0"))
	imp := q("ec2", "cancel-import-task", "--import-task-id", "import-ami-0123456789abcdef0",
		"--query", "ImportTaskId", "--output", "text")
	if imp != "import-ami-0123456789abcdef0" {
		t.Fatalf("cancel-import-task: got %q, want import-ami-0123456789abcdef0", imp)
	}
}
