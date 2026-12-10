package gcp_sdk_test

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	compute "google.golang.org/api/compute/v1"
)

// Each verb answers with an Operation, so every assertion reads the instance
// back.

// createVerbInstance waits for the boot: insert answers while the machine is
// still provisioning, and Compute Engine refuses several of these verbs on an
// instance that is not running yet.
func createVerbInstance(t *testing.T, svc *compute.Service, project, zone, name, cidr string) {
	t.Helper()
	ensureProject(t, project)
	subnet := createInstanceSubnetwork(t, svc, project, "us-central1", "verbs-net", cidr)
	op, err := svc.Instances.Insert(project, zone, &compute.Instance{
		Name:        name,
		MachineType: "zones/" + zone + "/machineTypes/e2-micro",
		Disks: []*compute.AttachedDisk{{
			Boot: true, AutoDelete: true, DeviceName: "boot",
			InitializeParams: &compute.AttachedDiskInitializeParams{
				SourceImage: "projects/debian-cloud/global/images/family/" + debianFamily(),
			},
		}},
		NetworkInterfaces: []*compute.NetworkInterface{{Name: "nic0", Subnetwork: subnet}},
	}).Do()
	require.NoError(t, err)
	done := awaitZoneOperation(t, svc, project, zone, op.Name)
	require.Nil(t, done.Error, "the insert operation failed: %+v", done.Error)
	t.Cleanup(func() {
		if op, err := svc.Instances.Delete(project, zone, name).Do(); err == nil {
			awaitZoneOperation(t, svc, project, zone, op.Name)
		}
	})
}

func TestCompute_InstanceSetVerbsAreRememberedByTheInstance(t *testing.T) {
	t.Parallel()
	svc := computeService(t)
	const project, zone, name = "verbs-project", "us-central1-a", "worker"
	createVerbInstance(t, svc, project, zone, name, "10.71.0.0/24")

	created, err := svc.Instances.Get(project, zone, name).Do()
	require.NoError(t, err)
	assert.Equal(t, "Intel Skylake", created.CpuPlatform, "an E2 instance with no minimum runs on its series' newest processor in the zone")

	_, err = svc.Instances.SetDeletionProtection(project, zone, name).DeletionProtection(true).Do()
	require.NoError(t, err)
	_, err = svc.Instances.SetMinCpuPlatform(project, zone, name,
		&compute.InstancesSetMinCpuPlatformRequest{MinCpuPlatform: "Intel Cascade Lake"}).Do()
	require.NoError(t, err)
	_, err = svc.Instances.SetScheduling(project, zone, name,
		&compute.Scheduling{OnHostMaintenance: "TERMINATE", AutomaticRestart: new(bool)}).Do()
	require.NoError(t, err)
	_, err = svc.Instances.SetServiceAccount(project, zone, name,
		&compute.InstancesSetServiceAccountRequest{
			Email:  "runner@example.iam.gserviceaccount.com",
			Scopes: []string{"https://www.googleapis.com/auth/cloud-platform"},
		}).Do()
	require.NoError(t, err)

	got, err := svc.Instances.Get(project, zone, name).Do()
	require.NoError(t, err)
	assert.True(t, got.DeletionProtection, "the instance remembers it is protected")
	assert.Equal(t, "Intel Cascade Lake", got.MinCpuPlatform)
	assert.Equal(t, "Intel Cascade Lake", got.CpuPlatform, "the instance runs on the minimum it names")
	require.NotNil(t, got.Scheduling)
	assert.Equal(t, "TERMINATE", got.Scheduling.OnHostMaintenance)
	require.Len(t, got.ServiceAccounts, 1)
	assert.Equal(t, "runner@example.iam.gserviceaccount.com", got.ServiceAccounts[0].Email)
}

func TestCompute_InstanceResourcePolicies(t *testing.T) {
	t.Parallel()
	svc := computeService(t)
	const project, zone, name = "verbs-policies", "us-central1-a", "scheduled"
	createVerbInstance(t, svc, project, zone, name, "10.72.0.0/24")

	const policy = "regions/us-central1/resourcePolicies/nightly"
	_, err := svc.Instances.AddResourcePolicies(project, zone, name,
		&compute.InstancesAddResourcePoliciesRequest{ResourcePolicies: []string{policy}}).Do()
	require.NoError(t, err)

	got, err := svc.Instances.Get(project, zone, name).Do()
	require.NoError(t, err)
	require.Len(t, got.ResourcePolicies, 1)

	// Attaching the same policy twice is refused rather than silently doubled.
	_, err = svc.Instances.AddResourcePolicies(project, zone, name,
		&compute.InstancesAddResourcePoliciesRequest{ResourcePolicies: []string{policy}}).Do()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already attached")

	_, err = svc.Instances.RemoveResourcePolicies(project, zone, name,
		&compute.InstancesRemoveResourcePoliciesRequest{ResourcePolicies: []string{policy}}).Do()
	require.NoError(t, err)
	got, err = svc.Instances.Get(project, zone, name).Do()
	require.NoError(t, err)
	assert.Empty(t, got.ResourcePolicies)

	// Detaching one that is not attached reports that.
	_, err = svc.Instances.RemoveResourcePolicies(project, zone, name,
		&compute.InstancesRemoveResourcePoliciesRequest{ResourcePolicies: []string{policy}}).Do()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is not attached")
}

func TestCompute_InstanceAccessConfigsAndInterfaces(t *testing.T) {
	t.Parallel()
	svc := computeService(t)
	const project, zone, name = "verbs-network", "us-central1-a", "fronted"
	createVerbInstance(t, svc, project, zone, name, "10.73.0.0/24")

	_, err := svc.Instances.AddAccessConfig(project, zone, name, "nic0",
		&compute.AccessConfig{Name: "external-nat", Type: "ONE_TO_ONE_NAT"}).Do()
	require.NoError(t, err)

	got, err := svc.Instances.Get(project, zone, name).Do()
	require.NoError(t, err)
	require.Len(t, got.NetworkInterfaces, 1)
	require.Len(t, got.NetworkInterfaces[0].AccessConfigs, 1)
	assert.Equal(t, "external-nat", got.NetworkInterfaces[0].AccessConfigs[0].Name)

	// A second interface is added and then removed.
	_, err = svc.Instances.AddNetworkInterface(project, zone, name,
		&compute.NetworkInterface{Name: "nic1", Network: "global/networks/default"}).Do()
	require.NoError(t, err)
	got, err = svc.Instances.Get(project, zone, name).Do()
	require.NoError(t, err)
	require.Len(t, got.NetworkInterfaces, 2)

	_, err = svc.Instances.DeleteNetworkInterface(project, zone, name, "nic1").Do()
	require.NoError(t, err)
	got, err = svc.Instances.Get(project, zone, name).Do()
	require.NoError(t, err)
	require.Len(t, got.NetworkInterfaces, 1)

	_, err = svc.Instances.DeleteAccessConfig(project, zone, name, "external-nat", "nic0").Do()
	require.NoError(t, err)
	got, err = svc.Instances.Get(project, zone, name).Do()
	require.NoError(t, err)
	assert.Empty(t, got.NetworkInterfaces[0].AccessConfigs)

	// An interface the instance does not have reports itself.
	_, err = svc.Instances.AddAccessConfig(project, zone, name, "nic9",
		&compute.AccessConfig{Name: "x"}).Do()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no network interface named nic9")
}

func TestCompute_InstanceSuspendAndResume(t *testing.T) {
	t.Parallel()
	svc := computeService(t)
	const project, zone, name = "verbs-suspend", "us-central1-a", "batch"
	createVerbInstance(t, svc, project, zone, name, "10.74.0.0/24")

	op, err := svc.Instances.Suspend(project, zone, name).Do()
	require.NoError(t, err)
	done := awaitZoneOperation(t, svc, project, zone, op.Name)
	require.Nil(t, done.Error, "the suspend operation failed: %+v", done.Error)
	got, err := svc.Instances.Get(project, zone, name).Do()
	require.NoError(t, err)
	assert.Equal(t, "SUSPENDED", got.Status)

	// Suspending a suspended machine has nothing to suspend.
	_, err = svc.Instances.Suspend(project, zone, name).Do()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "only a running instance can be suspended")

	op, err = svc.Instances.Resume(project, zone, name).Do()
	require.NoError(t, err)
	done = awaitZoneOperation(t, svc, project, zone, op.Name)
	require.Nil(t, done.Error, "the resume operation failed: %+v", done.Error)
	got, err = svc.Instances.Get(project, zone, name).Do()
	require.NoError(t, err)
	assert.Equal(t, "RUNNING", got.Status)
}

func TestCompute_InstanceDiskAutoDeleteAndShieldedConfig(t *testing.T) {
	t.Parallel()
	svc := computeService(t)
	const project, zone, name = "verbs-disk", "us-central1-a", "stateful"
	createVerbInstance(t, svc, project, zone, name, "10.75.0.0/24")

	_, err := svc.Instances.SetDiskAutoDelete(project, zone, name, false, "boot").Do()
	require.NoError(t, err)
	got, err := svc.Instances.Get(project, zone, name).Do()
	require.NoError(t, err)
	require.Len(t, got.Disks, 1)
	assert.False(t, got.Disks[0].AutoDelete, "the boot disk now survives the instance")

	// A device the instance does not have reports itself.
	_, err = svc.Instances.SetDiskAutoDelete(project, zone, name, true, "absent").Do()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no disk with device name absent")

	_, err = svc.Instances.UpdateShieldedInstanceConfig(project, zone, name,
		&compute.ShieldedInstanceConfig{EnableSecureBoot: true}).Do()
	require.NoError(t, err)
	got, err = svc.Instances.Get(project, zone, name).Do()
	require.NoError(t, err)
	require.NotNil(t, got.ShieldedInstanceConfig)
	assert.True(t, got.ShieldedInstanceConfig.EnableSecureBoot)
}

// The reads derived from state the project already holds.
func TestCompute_InstanceReferrersAndEffectiveFirewalls(t *testing.T) {
	t.Parallel()
	svc := computeService(t)
	const project, zone, name = "verbs-reads", "us-central1-a", "member"
	// A folder of its own keeps the hierarchical policy this test attaches out
	// of every other project's effective set.
	folder := createTestFolder(t, "verbs-reads-folder")
	createProjectUnder(t, project, folder)
	createVerbInstance(t, svc, project, zone, name, "10.76.0.0/24")

	referrers, err := svc.Instances.ListReferrers(project, zone, name).Do()
	require.NoError(t, err)
	assert.Empty(t, referrers.Items, "the instance belongs to no group yet")

	network := "projects/" + project + "/global/networks/verbs-net"
	// A VPC rule without targets reaches every instance on the network; one
	// naming a tag the instance lacks reaches none of them.
	for _, fw := range []*compute.Firewall{
		{Name: "reads-all", Network: network, SourceRanges: []string{"10.0.0.0/8"},
			Allowed: []*compute.FirewallAllowed{{IPProtocol: "tcp", Ports: []string{"22"}}}},
		{Name: "reads-tagged", Network: network, SourceRanges: []string{"10.0.0.0/8"}, TargetTags: []string{"web"},
			Allowed: []*compute.FirewallAllowed{{IPProtocol: "tcp", Ports: []string{"80"}}}},
	} {
		_, err := svc.Firewalls.Insert(project, fw).Do()
		require.NoError(t, err)
	}

	// A network firewall policy, a regional one and a hierarchical one, each
	// attached where it governs this network.
	_, err = svc.NetworkFirewallPolicies.Insert(project, &compute.FirewallPolicy{Name: "reads-global"}).Do()
	require.NoError(t, err)
	_, err = svc.NetworkFirewallPolicies.AddRule(project, "reads-global", &compute.FirewallPolicyRule{
		Priority: 100, Action: "allow", Direction: "INGRESS",
		Match: &compute.FirewallPolicyRuleMatcher{SrcIpRanges: []string{"10.0.0.0/8"}},
	}).Do()
	require.NoError(t, err)
	_, err = svc.NetworkFirewallPolicies.AddRule(project, "reads-global", &compute.FirewallPolicyRule{
		Priority: 200, Action: "deny", Direction: "INGRESS",
		Match:                 &compute.FirewallPolicyRuleMatcher{SrcIpRanges: []string{"0.0.0.0/0"}},
		TargetServiceAccounts: []string{"nobody@verbs-reads.iam.gserviceaccount.com"},
	}).Do()
	require.NoError(t, err)
	_, err = svc.NetworkFirewallPolicies.AddAssociation(project, "reads-global", &compute.FirewallPolicyAssociation{
		Name: "reads-global-net", AttachmentTarget: "https://www.googleapis.com/compute/v1/" + network,
	}).Do()
	require.NoError(t, err)

	_, err = svc.RegionNetworkFirewallPolicies.Insert(project, "us-central1", &compute.FirewallPolicy{Name: "reads-regional"}).Do()
	require.NoError(t, err)
	_, err = svc.RegionNetworkFirewallPolicies.AddRule(project, "us-central1", "reads-regional", &compute.FirewallPolicyRule{
		Priority: 300, Action: "allow", Direction: "EGRESS",
		Match: &compute.FirewallPolicyRuleMatcher{DestIpRanges: []string{"0.0.0.0/0"}},
	}).Do()
	require.NoError(t, err)
	_, err = svc.RegionNetworkFirewallPolicies.AddAssociation(project, "us-central1", "reads-regional", &compute.FirewallPolicyAssociation{
		Name: "reads-regional-net", AttachmentTarget: network,
	}).Do()
	require.NoError(t, err)

	inserted, err := svc.FirewallPolicies.Insert(&compute.FirewallPolicy{ShortName: "reads-hierarchy"}).
		ParentId(folder).Do()
	require.NoError(t, err)
	hierarchyID := strconv.FormatUint(inserted.TargetId, 10)
	_, err = svc.FirewallPolicies.AddRule(hierarchyID, &compute.FirewallPolicyRule{
		Priority: 10, Action: "goto_next", Direction: "INGRESS",
		Match: &compute.FirewallPolicyRuleMatcher{SrcIpRanges: []string{"192.168.0.0/16"}},
	}).Do()
	require.NoError(t, err)
	_, err = svc.FirewallPolicies.AddAssociation(hierarchyID, &compute.FirewallPolicyAssociation{
		Name: "reads-folder", AttachmentTarget: folder,
	}).Do()
	require.NoError(t, err)

	effective, err := svc.Instances.GetEffectiveFirewalls(project, zone, name, "nic0").Do()
	require.NoError(t, err)
	assert.Equal(t, []string{"reads-all"}, effectiveFirewallNames(effective.Firewalls),
		"the instance carries no web tag, so only the untargeted rule reaches it")
	require.Len(t, effective.FirewallPolicys, 3)
	hierarchy, global, regional := effective.FirewallPolicys[0], effective.FirewallPolicys[1], effective.FirewallPolicys[2]
	assert.Equal(t, "HIERARCHY", hierarchy.Type)
	assert.Equal(t, "reads-hierarchy", hierarchy.ShortName)
	require.Len(t, hierarchy.Rules, 1)
	assert.Equal(t, "goto_next", hierarchy.Rules[0].Action)
	assert.Equal(t, "NETWORK", global.Type)
	assert.Equal(t, "reads-global", global.Name)
	assert.Equal(t, int64(1000), global.Priority, "an association without a priority takes the default 1000")
	require.Len(t, global.Rules, 1, "the rule naming a service account the instance does not run as is left out")
	assert.Equal(t, int64(100), global.Rules[0].Priority)
	assert.Equal(t, "NETWORK_REGIONAL", regional.Type)
	assert.Equal(t, "reads-regional", regional.Name)
	require.Len(t, regional.Rules, 1)
	assert.Equal(t, "EGRESS", regional.Rules[0].Direction)

	_, err = svc.Instances.GetEffectiveFirewalls(project, zone, name, "nic7").Do()
	require.Error(t, err, "the instance has no such interface")

	// The network's own read reaches every rule on the network, and leaves the
	// regional policies to regionNetworkFirewallPolicies.getEffectiveFirewalls.
	onNetwork, err := svc.Networks.GetEffectiveFirewalls(project, "verbs-net").Do()
	require.NoError(t, err)
	assert.Equal(t, []string{"reads-all", "reads-tagged"}, effectiveFirewallNames(onNetwork.Firewalls))
	require.Len(t, onNetwork.FirewallPolicys, 2)
	assert.Equal(t, "HIERARCHY", onNetwork.FirewallPolicys[0].Type)
	assert.Equal(t, "NETWORK", onNetwork.FirewallPolicys[1].Type)
	assert.Len(t, onNetwork.FirewallPolicys[1].Rules, 2, "a network-wide read keeps the rules that target instances")

	inRegion, err := svc.RegionNetworkFirewallPolicies.GetEffectiveFirewalls(project, "us-central1", network).Do()
	require.NoError(t, err)
	require.Len(t, inRegion.FirewallPolicys, 3)
	assert.Equal(t, "NETWORK_REGIONAL", inRegion.FirewallPolicys[2].Type)
	elsewhere, err := svc.RegionNetworkFirewallPolicies.GetEffectiveFirewalls(project, "europe-west1", network).Do()
	require.NoError(t, err)
	assert.Len(t, elsewhere.FirewallPolicys, 2, "a regional policy governs its own region only")

	// Detaching the network policy takes it out of the effective set.
	_, err = svc.NetworkFirewallPolicies.RemoveAssociation(project, "reads-global").Name("reads-global-net").Do()
	require.NoError(t, err)
	detached, err := svc.Networks.GetEffectiveFirewalls(project, "verbs-net").Do()
	require.NoError(t, err)
	require.Len(t, detached.FirewallPolicys, 1)
	assert.Equal(t, "HIERARCHY", detached.FirewallPolicys[0].Type)
}

func effectiveFirewallNames(firewalls []*compute.Firewall) []string {
	names := []string{}
	for _, fw := range firewalls {
		names = append(names, fw.Name)
	}
	return names
}

// The four that can only be answered by inventing what the hardware or the
// guest would have said are declared gaps on the wire.
func TestCompute_InstanceHardwareReadsAreDeclaredGaps(t *testing.T) {
	t.Parallel()
	svc := computeService(t)
	const project, zone, name = "verbs-gaps", "us-central1-a", "opaque"
	createVerbInstance(t, svc, project, zone, name, "10.77.0.0/24")

	_, err := svc.Instances.GetScreenshot(project, zone, name).Do()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "501")

	_, err = svc.Instances.GetShieldedInstanceIdentity(project, zone, name).Do()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "501")

	err = svc.Instances.SendDiagnosticInterrupt(project, zone, name).Do()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "501")
}
