//go:build ignore

// gen-gcp-compute-zones compiles simulator-gcp/compute_zones_vendored.json,
// the zones Compute Engine offers, from the "Available regions and zones"
// table of the vendored compute-regions-zones page.
//
// Run from the repository root: go run scripts/gen-gcp-compute-zones.go
package main

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
)

const (
	page = "specs/cloud-api/gcp/compute-regions-zones.md.gz"
	out  = "simulator-gcp/compute_zones_vendored.json"
)

var zoneCell = regexp.MustCompile(`(?m)^<td><code translate="no" dir="ltr">([a-z]+-[a-z]+[0-9]+-[a-z0-9]+)</code></td>$`)

func main() {
	f, err := os.Open(page)
	check(err)
	defer f.Close()
	zr, err := gzip.NewReader(f)
	check(err)
	raw, err := io.ReadAll(zr)
	check(err)
	var zones []string
	for _, m := range zoneCell.FindAllStringSubmatch(string(raw), -1) {
		zones = append(zones, m[1])
	}
	slices.Sort(zones)
	zones = slices.Compact(zones)
	if len(zones) == 0 {
		check(fmt.Errorf("%s: no zones in the regions and zones table", page))
	}
	data, err := json.MarshalIndent(zones, "", "  ")
	check(err)
	check(os.WriteFile(out, append(data, '\n'), 0o644))
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
