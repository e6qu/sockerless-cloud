package main

import (
	"fmt"
	"strconv"
	"strings"
)

// computeDiskType is a disk type Compute Engine offers, with the sizes the
// vendored Persistent Disk, Hyperdisk and Local SSD pages give it, in GiB.
// A zonal type has a zonal minimum, a regional one a regional minimum.
type computeDiskType struct {
	name, description string
	zonalMinGb        int64
	regionalMinGb     int64
	maxGb, defaultGb  int64
	// local is a Local SSD, which an instance gets only when it is created,
	// never through disks.insert.
	local bool
}

var computeDiskTypes = []computeDiskType{
	{name: "pd-balanced", description: "Balanced Persistent Disk", zonalMinGb: 10, regionalMinGb: 10, maxGb: 64 << 10, defaultGb: 100},
	{name: "pd-ssd", description: "Performance (SSD) Persistent Disk", zonalMinGb: 10, regionalMinGb: 10, maxGb: 64 << 10, defaultGb: 100},
	{name: "pd-standard", description: "Standard Persistent Disk", zonalMinGb: 10, regionalMinGb: 200, maxGb: 64 << 10, defaultGb: 500},
	{name: "pd-extreme", description: "Extreme Persistent Disk", zonalMinGb: 500, maxGb: 64 << 10, defaultGb: 1 << 10},
	{name: "hyperdisk-balanced", description: "Hyperdisk Balanced", zonalMinGb: 4, maxGb: 64 << 10, defaultGb: 100},
	{name: "hyperdisk-balanced-high-availability", description: "Hyperdisk Balanced High Availability", regionalMinGb: 4, maxGb: 64 << 10, defaultGb: 100},
	{name: "hyperdisk-extreme", description: "Hyperdisk Extreme", zonalMinGb: 64, maxGb: 64 << 10, defaultGb: 1 << 10},
	{name: "hyperdisk-throughput", description: "Hyperdisk Throughput", zonalMinGb: 2 << 10, maxGb: 32 << 10, defaultGb: 2 << 10},
	{name: "hyperdisk-ml", description: "Hyperdisk ML", zonalMinGb: 4, maxGb: 64 << 10, defaultGb: 100},
	{name: "local-ssd", description: "Local SSD", zonalMinGb: 375, maxGb: 375, defaultGb: 375, local: true},
}

// computeDiskTypeNames lists the types a zone (regional false) or a region
// (regional true) offers.
func computeDiskTypeNames(regional bool) []string {
	var names []string
	for _, t := range computeDiskTypes {
		if t.minGb(regional) > 0 {
			names = append(names, t.name)
		}
	}
	return names
}

func (t computeDiskType) minGb(regional bool) int64 {
	if regional {
		return t.regionalMinGb
	}
	return t.zonalMinGb
}

// computeLookupDiskType finds the type a disk's type reference names, in the
// zone or region it is created in.
func computeLookupDiskType(ref string, regional bool) (computeDiskType, bool) {
	name := ref[strings.LastIndex(ref, "/")+1:]
	for _, t := range computeDiskTypes {
		if t.name == name && t.minGb(regional) > 0 {
			return t, true
		}
	}
	return computeDiskType{}, false
}

// validDiskSize spells the type's size range as the API's DiskType does,
// "10GB-10TB" in its own example.
func (t computeDiskType) validDiskSize(regional bool) string {
	return computeDiskSizeText(t.minGb(regional)) + "-" + computeDiskSizeText(t.maxGb)
}

func computeDiskSizeText(gb int64) string {
	if gb >= 1<<10 && gb%(1<<10) == 0 {
		return strconv.FormatInt(gb>>10, 10) + "TB"
	}
	return strconv.FormatInt(gb, 10) + "GB"
}

// computeDiskTypeJSON renders a type as compute#diskType in a zone or region.
func computeDiskTypeJSON(project, scope, location string, t computeDiskType) map[string]any {
	path := fmt.Sprintf("projects/%s/%s/%s/diskTypes/%s", project, scope, location, t.name)
	out := map[string]any{
		"kind":              "compute#diskType",
		"id":                computePublishedID(path),
		"creationTimestamp": "1969-12-31T16:00:00.000-08:00",
		"name":              t.name,
		"description":       t.description,
		"selfLink":          computeSelfLink(path),
		"defaultDiskSizeGb": strconv.FormatInt(t.defaultGb, 10),
		"validDiskSize":     t.validDiskSize(scope == "regions"),
	}
	if scope == "regions" {
		out["region"] = computeSelfLink(fmt.Sprintf("projects/%s/regions/%s", project, location))
	} else {
		out["zone"] = computeSelfLink(fmt.Sprintf("projects/%s/zones/%s", project, location))
	}
	return out
}

// computeDiskSize is what a disk create asks of its type and size: the
// members it sends, the size of its image or snapshot, and the size a blank
// disk takes when it names none (0 for the type's default).
type computeDiskSize struct {
	typeRef              string
	sizeGb               gcpInt64
	sourceGb, blankGb    int64
	regional             bool
	typeField, sizeField string
}

// settle types and sizes the disk: sized as asked, as its source is or as a
// blank disk is, and within the type's range. It refuses a type the zone or
// region does not offer, and a Local SSD, which an instance gets only when it
// is created.
func (c computeDiskSize) settle() (computeDiskType, int64, error) {
	t, ok := computeLookupDiskType(c.typeRef, c.regional)
	if !ok {
		return t, 0, computeFieldRefusal{reason: "invalid", message: fmt.Sprintf(
			"Invalid value for field '%s': '%s'. The referenced diskType resource cannot be found.", c.typeField, c.typeRef)}
	}
	if t.local {
		return t, 0, computeFieldRefusal{reason: "invalid", message: fmt.Sprintf(
			"Invalid value for field '%s': '%s'. A Local SSD is added to an instance when the instance is created.", c.typeField, c.typeRef)}
	}
	size := t.defaultGb
	if c.blankGb > 0 {
		size = c.blankGb
	}
	if c.sourceGb > 0 {
		size = c.sourceGb
	}
	if c.sizeGb != "" {
		n, err := strconv.ParseInt(string(c.sizeGb), 10, 64)
		if err != nil {
			return t, 0, computeFieldRefusal{reason: "invalid", message: fmt.Sprintf(
				"Invalid value for field '%s': '%s'. Must be an integer.", c.sizeField, c.sizeGb)}
		}
		size = n
	}
	if size < c.sourceGb {
		return t, 0, computeFieldRefusal{reason: "invalid", message: fmt.Sprintf(
			"Invalid value for field '%s': '%d'. Must not be less than the size of the source, %d GB.", c.sizeField, size, c.sourceGb)}
	}
	if size < t.minGb(c.regional) || size > t.maxGb {
		return t, 0, computeFieldRefusal{reason: "invalid", message: fmt.Sprintf(
			"Invalid value for field '%s': '%d'. Disk type '%s' takes a size of %s.", c.sizeField, size, t.name, t.validDiskSize(c.regional))}
	}
	return t, size, nil
}

// computeDiskSourceGb is the size of the image or snapshot a disk is created
// from, or 0 for a blank disk.
func computeDiskSourceGb(project, sourceImage, sourceSnapshot string) int64 {
	var resource map[string]any
	switch {
	case sourceImage != "":
		resource, _ = gcpImageResourceFor(project, sourceImage)
	case sourceSnapshot != "" && gcpComputeSnapshots != nil:
		path := gcpComputeReferencePath(sourceSnapshot)
		if !strings.HasPrefix(path, "projects/") {
			path = fmt.Sprintf("projects/%s/global/snapshots/%s", project, path[strings.LastIndex(path, "/")+1:])
		}
		resource, _ = gcpComputeSnapshots.Get(path)
	}
	return int64(computeStoredInt(resource["diskSizeGb"]))
}

// computeDefaultDiskType is the type an instance's disk takes when it names
// none, by the instance's machine series as AttachedDiskInitializeParams
// documents it: Standard Persistent Disk for first- and second-generation
// series, Balanced Persistent Disk for C3, C3D and M3, and Hyperdisk
// Balanced for the rest.
func computeDefaultDiskType(machineType string) string {
	series, _, _ := strings.Cut(machineType[strings.LastIndex(machineType, "/")+1:], "-")
	switch series {
	case "c3", "c3d", "m3":
		return "pd-balanced"
	}
	if i := strings.IndexAny(series, "0123456789"); i >= 0 && series[i] <= '2' {
		return "pd-standard"
	}
	return "hyperdisk-balanced"
}

// computePrepareRegionDisk types and sizes a regional disk regionDisks.insert
// creates, as computeSizeDisk does a zonal one.
func computePrepareRegionDisk(project string, body map[string]any) error {
	regionURL, _ := body["region"].(string)
	region := regionURL[strings.LastIndex(regionURL, "/")+1:]
	typeRef, _ := body["type"].(string)
	typeRef = gcpCanonicalComputeRef(typeRef, project, "regions/"+region, "diskTypes", "pd-standard")
	var sizeGb gcpInt64
	switch v := body["sizeGb"].(type) {
	case string:
		sizeGb = gcpInt64(v)
	case float64:
		sizeGb = gcpInt64(strconv.FormatInt(int64(v), 10))
	}
	sourceImage, _ := body["sourceImage"].(string)
	sourceSnapshot, _ := body["sourceSnapshot"].(string)
	_, size, err := computeDiskSize{
		typeRef: typeRef, sizeGb: sizeGb, sourceGb: computeDiskSourceGb(project, sourceImage, sourceSnapshot), regional: true,
		typeField: "resource.type", sizeField: "resource.sizeGb",
	}.settle()
	if err != nil {
		return err
	}
	body["type"] = typeRef
	body["sizeGb"] = strconv.FormatInt(size, 10)
	return nil
}

// computeInstanceDiskSize is what an instance's disk at index i asks of its
// type and size through initializeParams: a type by the machine series when it
// names none, and 500 GB for a blank disk, as AttachedDiskInitializeParams
// documents.
func computeInstanceDiskSize(project, zone string, inst ComputeInstance, i int) computeDiskSize {
	params := inst.Disks[i].InitializeParams
	diskType, _ := params["diskType"].(string)
	var sizeGb gcpInt64
	switch v := params["diskSizeGb"].(type) {
	case string:
		sizeGb = gcpInt64(v)
	case float64:
		sizeGb = gcpInt64(strconv.FormatInt(int64(v), 10))
	}
	sourceImage, _ := params["sourceImage"].(string)
	sourceSnapshot, _ := params["sourceSnapshot"].(string)
	field := fmt.Sprintf("resource.disks[%d].initializeParams", i)
	return computeDiskSize{
		typeRef:  gcpCanonicalComputeRef(gcpComputeResourcePath(diskType), project, "zones/"+zone, "diskTypes", computeDefaultDiskType(inst.MachineType)),
		sizeGb:   sizeGb,
		sourceGb: computeDiskSourceGb(project, sourceImage, sourceSnapshot),
		blankGb:  500, typeField: field + ".diskType", sizeField: field + ".diskSizeGb",
	}
}

// computeRefuseInstanceDiskSizes refuses an insert whose initializeParams ask
// for a disk its type cannot hold.
func computeRefuseInstanceDiskSizes(project, zone string, inst ComputeInstance) error {
	for i, disk := range inst.Disks {
		if disk.InitializeParams == nil || disk.Type == "SCRATCH" {
			continue
		}
		if _, _, err := computeInstanceDiskSize(project, zone, inst, i).settle(); err != nil {
			return err
		}
	}
	return nil
}
