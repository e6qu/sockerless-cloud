//go:build ignore

// gen-aws-ec2-platform compiles simulator-aws/ec2_platform_vendored.json, the
// facts about Amazon EC2 instance families that decide an instance's boot mode
// and whether it carries a NitroTPM: the virtualized and bare metal families
// the vendored ec2-nitro-instances page lists as built on the Nitro System,
// the families the ec2-launch-instance-boot-mode page excludes from UEFI, and
// the families the ec2-nitrotpm-prerequisites page lists for NitroTPM.
//
// Run from the repository root: go run scripts/gen-aws-ec2-platform.go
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
	nitroPage = "specs/cloud-api/aws/ec2-nitro-instances.md.gz"
	uefiPage  = "specs/cloud-api/aws/ec2-launch-instance-boot-mode.md.gz"
	tpmPage   = "specs/cloud-api/aws/ec2-nitrotpm-prerequisites.md.gz"
	out       = "simulator-aws/ec2_platform_vendored.json"
)

var (
	categoryRow = regexp.MustCompile(`(?m)^\+ \*\*[A-Za-z ]+\*\*: (.+)$`)
	uefiExcept  = regexp.MustCompile(`support both UEFI and Legacy BIOS, except the following: ([^.]+)\.`)
)

type platform struct {
	Sources               []string `json:"sources"`
	NitroVirtualized      []string `json:"nitroVirtualized"`
	NitroBareMetal        []string `json:"nitroBareMetal"`
	UEFIExcluded          []string `json:"uefiExcluded"`
	UEFIExcludesBareMetal bool     `json:"uefiExcludesBareMetal"`
	NitroTPM              []string `json:"nitroTPM"`
}

func main() {
	nitro := read(nitroPage)
	virt, metal, ok := strings.Cut(section(nitro, "## Virtualized instances"), "## Bare metal instances")
	if !ok {
		fail("%s: no bare metal section after the virtualized one", nitroPage)
	}
	p := platform{
		Sources:          []string{nitroPage, uefiPage, tpmPage},
		NitroVirtualized: families(virt, `\|`),
		NitroBareMetal:   families(metal, `\|`),
		NitroTPM:         families(section(read(tpmPage), "## Instance types"), ","),
	}
	m := uefiExcept.FindStringSubmatch(read(uefiPage))
	if m == nil {
		fail("%s: no UEFI exception list", uefiPage)
	}
	for _, name := range strings.Split(m[1], ",") {
		name = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(name), "and "))
		if name == "bare metal instances" {
			p.UEFIExcludesBareMetal = true
			continue
		}
		p.UEFIExcluded = append(p.UEFIExcluded, strings.ToLower(name))
	}
	for name, list := range map[string][]string{"virtualized": p.NitroVirtualized, "bare metal": p.NitroBareMetal, "NitroTPM": p.NitroTPM, "UEFI exclusion": p.UEFIExcluded} {
		if len(list) == 0 {
			fail("no %s families parsed", name)
		}
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		fail("%v", err)
	}
	if err := os.WriteFile(out, append(data, '\n'), 0o644); err != nil {
		fail("%v", err)
	}
	fmt.Printf("%d virtualized, %d bare metal, %d NitroTPM families, %d UEFI exclusions -> %s\n",
		len(p.NitroVirtualized), len(p.NitroBareMetal), len(p.NitroTPM), len(p.UEFIExcluded), out)
}

// section returns the page from the heading to the next heading of the same
// level that follows another section, or to the end.
func section(page, heading string) string {
	_, rest, ok := strings.Cut(page, heading)
	if !ok {
		fail("no %q heading", heading)
	}
	if strings.HasPrefix(heading, "## ") {
		if i := strings.Index(rest, "\n## Considerations"); i >= 0 {
			rest = rest[:i]
		}
		if i := strings.Index(rest, "\n## Nitro instance requirements"); i >= 0 {
			rest = rest[:i]
		}
	}
	return rest
}

// families reads every "+ **Category**: A | B" row, lower-cases each family
// and keeps one copy of each.
func families(text, sep string) []string {
	var out []string
	for _, row := range categoryRow.FindAllStringSubmatch(text, -1) {
		for _, name := range regexp.MustCompile(sep).Split(row[1], -1) {
			name = strings.ToLower(strings.TrimSpace(strings.Trim(strings.TrimSpace(name), `\`)))
			if name != "" && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
	}
	slices.Sort(out)
	return out
}

func read(path string) string {
	f, err := os.Open(path)
	if err != nil {
		fail("%v", err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		fail("%s: %v", path, err)
	}
	data, err := io.ReadAll(gz)
	if err != nil {
		fail("%s: %v", path, err)
	}
	return string(data)
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "gen-aws-ec2-platform: "+format+"\n", args...)
	os.Exit(1)
}
