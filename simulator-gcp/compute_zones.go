package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sync"

	"github.com/e6qu/sockerless-cloud/sim"
)

//go:embed compute_zones_vendored.json
var computeZonesVendored []byte

// computeZoneCatalog is the regions and zones Compute Engine offers and the
// CPU platforms each zone carries, as the vendored regions and zones page
// lists them.
type computeZoneCatalog struct {
	zones        []string
	regions      []string
	byRegion     map[string][]string
	cpuPlatforms map[string][]string
}

var computeZones = sync.OnceValue(func() *computeZoneCatalog {
	var vendored []struct {
		Name         string   `json:"name"`
		CPUPlatforms []string `json:"cpuPlatforms"`
	}
	if err := json.Unmarshal(computeZonesVendored, &vendored); err != nil {
		panic(fmt.Sprintf("compute_zones_vendored.json: %v", err))
	}
	c := &computeZoneCatalog{byRegion: map[string][]string{}, cpuPlatforms: map[string][]string{}}
	for _, v := range vendored {
		z := v.Name
		c.zones = append(c.zones, z)
		c.cpuPlatforms[z] = v.CPUPlatforms
		region := regionFromZone(z)
		if _, ok := c.byRegion[region]; !ok {
			c.regions = append(c.regions, region)
		}
		c.byRegion[region] = append(c.byRegion[region], z)
	}
	slices.Sort(c.regions)
	return c
})

func computeZoneJSON(project, zone string) map[string]any {
	return map[string]any{
		"kind":                  "compute#zone",
		"id":                    computePublishedID("projects/" + project + "/zones/" + zone),
		"name":                  zone,
		"description":           zone,
		"status":                "UP",
		"selfLink":              computeSelfLink(fmt.Sprintf("projects/%s/zones/%s", project, zone)),
		"region":                computeSelfLink(fmt.Sprintf("projects/%s/regions/%s", project, regionFromZone(zone))),
		"availableCpuPlatforms": computeZones().cpuPlatforms[zone],
		"supportsPzs":           false,
	}
}

func computeRegionJSON(project, region string) map[string]any {
	zones := []string{}
	for _, z := range computeZones().byRegion[region] {
		zones = append(zones, computeSelfLink(fmt.Sprintf("projects/%s/zones/%s", project, z)))
	}
	return map[string]any{
		"kind":        "compute#region",
		"id":          computePublishedID("projects/" + project + "/regions/" + region),
		"name":        region,
		"description": region,
		"status":      "UP",
		"zones":       zones,
		"selfLink":    computeSelfLink(fmt.Sprintf("projects/%s/regions/%s", project, region)),
		"supportsPzs": false,
	}
}

// registerComputeZones serves zones and regions get and list from the one
// catalogue; gcloud probes a zone's existence before disk CRUD.
func registerComputeZones(srv *sim.Server) {
	srv.HandleFunc("GET /compute/v1/projects/{project}/zones/{zone}", func(w http.ResponseWriter, r *http.Request) {
		project, zone := sim.PathParam(r, "project"), sim.PathParam(r, "zone")
		if computeCatalogMissing(w, computeZones().zones, zone, fmt.Sprintf("projects/%s/zones/%s", project, zone)) {
			return
		}
		sim.WriteJSON(w, http.StatusOK, computeZoneJSON(project, zone))
	})
	srv.HandleFunc("GET /compute/v1/projects/{project}/zones", func(w http.ResponseWriter, r *http.Request) {
		project := sim.PathParam(r, "project")
		computeWriteCatalogList(w, r, "compute#zoneList", "projects/"+project+"/zones", computeZones().zones,
			func(zone string) map[string]any { return computeZoneJSON(project, zone) })
	})
	srv.HandleFunc("GET /compute/v1/projects/{project}/regions/{region}", func(w http.ResponseWriter, r *http.Request) {
		project, region := sim.PathParam(r, "project"), sim.PathParam(r, "region")
		if computeCatalogMissing(w, computeZones().regions, region, fmt.Sprintf("projects/%s/regions/%s", project, region)) {
			return
		}
		sim.WriteJSON(w, http.StatusOK, computeRegionJSON(project, region))
	})
	srv.HandleFunc("GET /compute/v1/projects/{project}/regions", func(w http.ResponseWriter, r *http.Request) {
		project := sim.PathParam(r, "project")
		computeWriteCatalogList(w, r, "compute#regionList", "projects/"+project+"/regions", computeZones().regions,
			func(region string) map[string]any { return computeRegionJSON(project, region) })
	})
}
