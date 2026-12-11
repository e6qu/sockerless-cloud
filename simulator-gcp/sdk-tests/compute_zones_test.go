package gcp_sdk_test

import (
	"net/http"
	"path"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/googleapi"
)

func TestCompute_ZonesAndRegionsComeFromOneCatalogue(t *testing.T) {
	t.Parallel()
	svc := computeService(t)

	zone, err := svc.Zones.Get(harnessProject, "us-central1-f").Context(ctx).Do()
	require.NoError(t, err)
	assert.Equal(t, "us-central1", path.Base(zone.Region))
	assert.Equal(t, "UP", zone.Status)

	region, err := svc.Regions.Get(harnessProject, "us-central1").Context(ctx).Do()
	require.NoError(t, err)
	var regionZones []string
	for _, z := range region.Zones {
		regionZones = append(regionZones, path.Base(z))
	}
	assert.ElementsMatch(t, []string{"us-central1-a", "us-central1-b", "us-central1-c", "us-central1-f"}, regionZones)

	for _, missing := range []func() error{
		func() error { _, err := svc.Zones.Get(harnessProject, "us-east1-a").Context(ctx).Do(); return err },
		func() error { _, err := svc.Regions.Get(harnessProject, "us-centrall1").Context(ctx).Do(); return err },
	} {
		var apiErr *googleapi.Error
		require.ErrorAs(t, missing(), &apiErr)
		assert.Equal(t, http.StatusNotFound, apiErr.Code)
	}

	zones, err := svc.Zones.List(harnessProject).Context(ctx).Do()
	require.NoError(t, err)
	listed := map[string]bool{}
	for _, z := range zones.Items {
		listed[z.Name] = true
		assert.Contains(t, path.Base(z.Region), "-", "a zone names its region")
	}
	regions, err := svc.Regions.List(harnessProject).Context(ctx).Do()
	require.NoError(t, err)
	inRegions := 0
	for _, r := range regions.Items {
		for _, z := range r.Zones {
			assert.True(t, listed[path.Base(z)], "region %s names zone %s the zones list lacks", r.Name, path.Base(z))
			inRegions++
		}
	}
	assert.Equal(t, len(zones.Items), inRegions, "every zone belongs to exactly one listed region")

	types, err := svc.MachineTypes.AggregatedList(harnessProject).Context(ctx).Do()
	require.NoError(t, err)
	for scope := range types.Items {
		assert.True(t, listed[path.Base(scope)], "aggregated machine types name zone %s the zones list lacks", scope)
	}
}
