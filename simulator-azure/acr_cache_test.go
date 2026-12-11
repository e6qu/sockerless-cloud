package main

import (
	"testing"

	"github.com/e6qu/sockerless-cloud/sim"
)

// The rules are the documented examples in
// container-registry-artifact-cache-wildcards.md.gz.
func TestACRCacheRuleWildcards(t *testing.T) {
	acrCacheRules = sim.MakeStore[ACRCacheRule](nil, "acr_cache_rules")
	const registryID = "/subscriptions/s/resourceGroups/rg/providers/Microsoft.ContainerRegistry/registries/contoso"
	put := func(name, target, source string) {
		id := registryID + "/cacheRules/" + name
		acrCacheRules.Put(id, ACRCacheRule{ID: id, Name: name, Properties: ACRCacheRuleProperties{
			TargetRepository: target, SourceRepository: source,
		}})
	}
	put("dotnet", "library/dotnet/*", "mcr.microsoft.com/dotnet/*")
	put("python", "library/python/*", "docker.io/library/python/*")
	put("pinned", "library/dotnet/app1", "docker.io/library/dotnet")

	for repo, want := range map[string]string{
		"library/dotnet/app2": "mcr.microsoft.com/dotnet/app2",
		"library/python/app3": "docker.io/library/python/app3",
		"library/dotnet/app1": "docker.io/library/dotnet",
	} {
		got, ok := acrCacheRuleSource(registryID, repo)
		if !ok || got != want {
			t.Errorf("acrCacheRuleSource(%q) = %q, %v; want %q", repo, got, ok, want)
		}
	}
	if got, ok := acrCacheRuleSource(registryID, "library/dotnet"); ok {
		t.Errorf("a wildcard rule covers repositories under its prefix only, got %q", got)
	}

	// Two wildcard rules overlap "*" and "library/*", so any names either.
	for _, c := range []struct {
		target   string
		conflict string
	}{
		{"*", "any"},
		{"library/*", "any"},
		{"library/dotnet/sdk/*", "dotnet"},
		{"library/dotnet/app1", "pinned"},
		{"library/node/*", ""},
		{"library/python/app4", ""},
	} {
		got, ok := acrCacheRuleConflict(registryID, registryID+"/cacheRules/new", c.target)
		if c.conflict == "" {
			if ok {
				t.Errorf("target %q must not conflict, got %q", c.target, got)
			}
			continue
		}
		if !ok || (c.conflict != "any" && got != c.conflict) {
			t.Errorf("target %q: conflict %q, %v; want %q", c.target, got, ok, c.conflict)
		}
	}
	if _, ok := acrCacheRuleConflict(registryID, registryID+"/cacheRules/dotnet", "library/dotnet/*"); ok {
		t.Error("a rule does not conflict with itself on update")
	}
}
