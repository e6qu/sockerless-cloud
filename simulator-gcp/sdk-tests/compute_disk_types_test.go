package gcp_sdk_test

import (
	"net/http"
	"path"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/compute/v1"
)

// The disk type catalogues publish each type's default and valid size as the
// Persistent Disk, Hyperdisk and Local SSD pages give them, and disks.insert
// sizes and refuses disks by them.
func TestCompute_DiskTypesCarryTheirSizes(t *testing.T) {
	t.Parallel()
	svc := computeService(t)
	const zone, region = "us-central1-a", "us-central1"

	zonal, err := svc.DiskTypes.List(harnessProject, zone).Context(ctx).Do()
	require.NoError(t, err)
	byName := map[string]*compute.DiskType{}
	for _, dt := range zonal.Items {
		byName[dt.Name] = dt
	}
	for name, want := range map[string][2]any{
		"pd-standard":          {int64(500), "10GB-64TB"},
		"pd-balanced":          {int64(100), "10GB-64TB"},
		"pd-ssd":               {int64(100), "10GB-64TB"},
		"pd-extreme":           {int64(1024), "500GB-64TB"},
		"hyperdisk-balanced":   {int64(100), "4GB-64TB"},
		"hyperdisk-extreme":    {int64(1024), "64GB-64TB"},
		"hyperdisk-throughput": {int64(2048), "2TB-32TB"},
		"hyperdisk-ml":         {int64(100), "4GB-64TB"},
		"local-ssd":            {int64(375), "375GB-375GB"},
	} {
		dt, ok := byName[name]
		if assert.True(t, ok, "zone %s offers %s", zone, name) {
			assert.Equal(t, want[0], dt.DefaultDiskSizeGb, name)
			assert.Equal(t, want[1], dt.ValidDiskSize, name)
			assert.Equal(t, zone, path.Base(dt.Zone), name)
		}
	}
	assert.NotContains(t, byName, "hyperdisk-balanced-high-availability", "a zone offers no regional-only type")

	regional, err := svc.RegionDiskTypes.Get(harnessProject, region, "pd-standard").Context(ctx).Do()
	require.NoError(t, err)
	assert.Equal(t, "200GB-64TB", regional.ValidDiskSize, "a regional Standard Persistent Disk starts at 200 GiB")
	assert.Equal(t, region, path.Base(regional.Region))
	_, err = svc.RegionDiskTypes.Get(harnessProject, region, "pd-extreme").Context(ctx).Do()
	requireGoogleAPICode(t, err, http.StatusNotFound)

	aggregated, err := svc.DiskTypes.AggregatedList(harnessProject).Context(ctx).Do()
	require.NoError(t, err)
	assert.Contains(t, aggregated.Items, "zones/"+zone)
	assert.Contains(t, aggregated.Items, "regions/"+region)

	diskType := func(name string) string { return "zones/" + zone + "/diskTypes/" + name }
	_, err = svc.Disks.Insert(harnessProject, zone, &compute.Disk{Name: "dtype-extreme", Type: diskType("pd-extreme")}).Context(ctx).Do()
	require.NoError(t, err)
	got, err := svc.Disks.Get(harnessProject, zone, "dtype-extreme").Context(ctx).Do()
	require.NoError(t, err)
	assert.Equal(t, int64(1024), got.SizeGb, "a disk that names no size takes its type's default")

	for _, refused := range []*compute.Disk{
		{Name: "dtype-small-extreme", Type: diskType("pd-extreme"), SizeGb: 100},
		{Name: "dtype-large-throughput", Type: diskType("hyperdisk-throughput"), SizeGb: 40 << 10},
		{Name: "dtype-local", Type: diskType("local-ssd")},
		{Name: "dtype-unknown", Type: diskType("pd-unknown")},
	} {
		_, err := svc.Disks.Insert(harnessProject, zone, refused).Context(ctx).Do()
		requireGoogleAPICode(t, err, http.StatusBadRequest)
		_, err = svc.Disks.Get(harnessProject, zone, refused.Name).Context(ctx).Do()
		requireGoogleAPICode(t, err, http.StatusNotFound)
	}

	_, err = svc.RegionDisks.Insert(harnessProject, region, &compute.Disk{
		Name: "dtype-regional-standard", SizeGb: 100, Type: "regions/" + region + "/diskTypes/pd-standard",
	}).Context(ctx).Do()
	requireGoogleAPICode(t, err, http.StatusBadRequest)
	_, err = svc.RegionDisks.Insert(harnessProject, region, &compute.Disk{
		Name: "dtype-regional-ha", Type: "regions/" + region + "/diskTypes/hyperdisk-balanced-high-availability",
	}).Context(ctx).Do()
	require.NoError(t, err)
	ha, err := svc.RegionDisks.Get(harnessProject, region, "dtype-regional-ha").Context(ctx).Do()
	require.NoError(t, err)
	assert.Equal(t, int64(100), ha.SizeGb)
}

// Each zone reports the processors the regions and zones page lists for it.
func TestCompute_ZonesReportTheirOwnCPUPlatforms(t *testing.T) {
	t.Parallel()
	svc := computeService(t)

	central, err := svc.Zones.Get(harnessProject, "us-central1-a").Context(ctx).Do()
	require.NoError(t, err)
	assert.Contains(t, central.AvailableCpuPlatforms, "Intel Ivy Bridge")
	assert.Contains(t, central.AvailableCpuPlatforms, "AMD Genoa")
	assert.Contains(t, central.AvailableCpuPlatforms, "Ampere Altra")

	santiago, err := svc.Zones.Get(harnessProject, "southamerica-west1-c").Context(ctx).Do()
	require.NoError(t, err)
	assert.Contains(t, santiago.AvailableCpuPlatforms, "AMD Milan")
	assert.NotContains(t, santiago.AvailableCpuPlatforms, "Ampere Altra", "Santiago carries no Ampere processor")
	assert.NotEqual(t, central.AvailableCpuPlatforms, santiago.AvailableCpuPlatforms)
}

// A zone offers a machine type only where it carries a processor the type's
// series runs on.
func TestCompute_ZonesOfferTheMachineTypesTheirProcessorsRun(t *testing.T) {
	t.Parallel()
	svc := computeService(t)

	const seoulA = "asia-southeast3-a"
	list, err := svc.MachineTypes.List(harnessProject, seoulA).Context(ctx).Do()
	require.NoError(t, err)
	names := map[string]bool{}
	for _, mt := range list.Items {
		names[mt.Name] = true
	}
	assert.True(t, names["e2-standard-2"], "the zone carries AMD Milan, an E2 processor")
	assert.True(t, names["n2-standard-2"], "the zone carries Intel Ice Lake, an N2 processor")
	assert.False(t, names["n1-standard-1"], "the zone carries none of N1's Intel processors")
	assert.False(t, names["f1-micro"], "f1-micro is an N1 machine type")
	assert.False(t, names["c2-standard-4"], "the zone carries no Intel Cascade Lake for C2")
	_, err = svc.MachineTypes.Get(harnessProject, seoulA, "n1-standard-1").Context(ctx).Do()
	requireGoogleAPICode(t, err, http.StatusNotFound)

	_, err = svc.MachineTypes.Get(harnessProject, "southamerica-west1-c", "t2a-standard-1").Context(ctx).Do()
	requireGoogleAPICode(t, err, http.StatusNotFound)
	arm, err := svc.MachineTypes.Get(harnessProject, "us-central1-a", "t2a-standard-1").Context(ctx).Do()
	require.NoError(t, err)
	assert.Equal(t, "ARM64", arm.Architecture)

	agg, err := svc.MachineTypes.AggregatedList(harnessProject).Context(ctx).Do()
	require.NoError(t, err)
	for _, mt := range agg.Items["zones/"+seoulA].MachineTypes {
		assert.NotEqual(t, "n1-standard-1", mt.Name, "the aggregated list holds the zone's own machine types")
	}
}
