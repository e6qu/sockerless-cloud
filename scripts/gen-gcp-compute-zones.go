//go:build ignore

// gen-gcp-compute-zones compiles simulator-gcp/compute_zones_vendored.json,
// the zones Compute Engine offers and the CPU platforms each one carries,
// from the "Available regions and zones" table of the vendored
// compute-regions-zones page. It spells each platform as the vendored
// specify-min-cpu-platform page's syntax table does, the way the zones API
// reports availableCpuPlatforms.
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
	"strings"
)

const (
	zonesPage     = "specs/cloud-api/gcp/compute-regions-zones.md.gz"
	platformsPage = "specs/cloud-api/gcp/compute-specify-min-cpu-platform.md.gz"
	out           = "simulator-gcp/compute_zones_vendored.json"
)

var (
	zoneCell     = regexp.MustCompile(`(?m)^<td><code translate="no" dir="ltr">([a-z]+-[a-z]+[0-9]+-[a-z0-9]+)</code></td>$`)
	processorRow = regexp.MustCompile(`(?m)^<li>([A-Za-z ]+): ([^<]+)</li>$`)
	syntaxRow    = regexp.MustCompile("(?m)^\\| [^|]+\\| `([A-Za-z ]+)` +\\|$")
)

type zone struct {
	Name         string   `json:"name"`
	CPUPlatforms []string `json:"cpuPlatforms"`
}

func main() {
	syntaxes := map[string]bool{}
	for _, m := range syntaxRow.FindAllStringSubmatch(read(platformsPage), -1) {
		syntaxes[m[1]] = true
	}
	if len(syntaxes) == 0 {
		check(fmt.Errorf("%s: no platform syntax table", platformsPage))
	}

	page := read(zonesPage)
	cells := zoneCell.FindAllStringSubmatchIndex(page, -1)
	byName := map[string]zone{}
	for i, c := range cells {
		end := len(page)
		if i+1 < len(cells) {
			end = cells[i+1][0]
		}
		row := page[c[1]:end]
		if j := strings.Index(row, "</tr>"); j >= 0 {
			row = row[:j]
		}
		z := zone{Name: page[c[2]:c[3]]}
		for _, p := range processorRow.FindAllStringSubmatch(row, -1) {
			for _, model := range strings.Split(p[2], ",") {
				z.CPUPlatforms = append(z.CPUPlatforms, platformSyntax(syntaxes, p[1], strings.TrimSpace(model)))
			}
		}
		if len(z.CPUPlatforms) == 0 {
			check(fmt.Errorf("%s: zone %s lists no processors", zonesPage, z.Name))
		}
		byName[z.Name] = z
	}
	if len(byName) == 0 {
		check(fmt.Errorf("%s: no zones in the regions and zones table", zonesPage))
	}
	zones := make([]zone, 0, len(byName))
	for _, z := range byName {
		zones = append(zones, z)
	}
	slices.SortFunc(zones, func(a, b zone) int { return strings.Compare(a.Name, b.Name) })
	data, err := json.MarshalIndent(zones, "", "  ")
	check(err)
	check(os.WriteFile(out, append(data, '\n'), 0o644))
}

// platformSyntax names a processor the zones table lists as "<vendor>:
// <model>" ("AMD EPYC: Milan", "Ampere: Altra Arm") by the syntax whose
// vendor word leads the cell's vendor and whose model the cell's model starts
// with ("AMD Milan", "Ampere Altra").
func platformSyntax(syntaxes map[string]bool, vendor, model string) string {
	word := strings.Fields(vendor)[0]
	var best string
	for s := range syntaxes {
		v, m, ok := strings.Cut(s, " ")
		if !ok || v != word || !strings.HasPrefix(model, m) {
			continue
		}
		if len(s) > len(best) {
			best = s
		}
	}
	if best == "" {
		check(fmt.Errorf("%s: no syntax in %s for processor %q", zonesPage, platformsPage, vendor+": "+model))
	}
	return best
}

func read(path string) string {
	f, err := os.Open(path)
	check(err)
	defer f.Close()
	zr, err := gzip.NewReader(f)
	check(err)
	raw, err := io.ReadAll(zr)
	check(err)
	return string(raw)
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
