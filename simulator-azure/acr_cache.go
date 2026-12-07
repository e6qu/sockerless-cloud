package main

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
)

// acrHydrateFromCacheRule caches an upstream image on a manifest miss in a
// repository a cache rule targets: the registry fetches it from the rule's
// source repository and serves it, as artifact cache does.
func acrHydrateFromCacheRule(reg *sim.OCIRegistry, scope, repo, reference string) bool {
	source, ok := acrCacheRuleSource(scope, repo)
	if !ok {
		return false
	}
	host, path, ok := strings.Cut(source, "/")
	if !ok {
		return false
	}
	upstream := sim.OCIUpstreamReference(host, path, reference)
	if _, err := reg.IngestEngineImage(context.Background(), scope, repo, reference, upstream); err != nil {
		fmt.Fprintf(os.Stderr, "[sim-azure-acr] cache rule miss for %s:%s from %s: %v\n", repo, reference, upstream, err)
		return false
	}
	return true
}

// acrCacheRuleSource maps a repository of the registry onto the upstream
// repository a cache rule names for it. A rule's target ending in `*` covers
// every repository under its prefix, and the source's `*` takes the rest of
// the path. A static rule may overlap a wildcard rule and names the more
// specific mapping, so it wins (container-registry-artifact-cache-wildcards).
func acrCacheRuleSource(registryID, repo string) (string, bool) {
	var wildcardSource string
	var wildcardMatched bool
	for _, row := range acrCacheRules.ListPrefix(registryID + "/cacheRules/") {
		target, source := row.Item.Properties.TargetRepository, row.Item.Properties.SourceRepository
		if prefix, wildcard := strings.CutSuffix(target, "*"); wildcard {
			if rest, under := strings.CutPrefix(repo, prefix); under && rest != "" {
				wildcardSource, wildcardMatched = strings.TrimSuffix(source, "*")+rest, true
			}
			continue
		}
		if repo == target {
			return source, true
		}
	}
	return wildcardSource, wildcardMatched
}

// acrCacheRuleConflict names the rule of the registry a new target overlaps:
// two wildcard rules overlap when one target's path includes the other's,
// and two static rules when their targets are the same path. A static rule
// may overlap a wildcard one.
func acrCacheRuleConflict(registryID, ruleID, target string) (string, bool) {
	prefix, wildcard := strings.CutSuffix(target, "*")
	for _, row := range acrCacheRules.ListPrefix(registryID + "/cacheRules/") {
		if strings.EqualFold(row.Item.ID, ruleID) {
			continue
		}
		other, otherWildcard := strings.CutSuffix(row.Item.Properties.TargetRepository, "*")
		switch {
		case wildcard && otherWildcard:
			if strings.HasPrefix(prefix, other) || strings.HasPrefix(other, prefix) {
				return row.Item.Name, true
			}
		case !wildcard && !otherWildcard:
			if target == other {
				return row.Item.Name, true
			}
		}
	}
	return "", false
}

// acrMaxCacheRules is the most cache rules a registry holds
// (container-registry-artifact-cache-overview).
const acrMaxCacheRules = 1000

// acrCacheUpstreamHosts and acrCacheUpstreamDomains are the registries the
// overview's upstream support table names: a source repository starts with
// one of the hosts, or with a host under one of the domains (a registry's own
// azurecr.io name, a Google Artifact Registry location's pkg.dev host).
var (
	acrCacheUpstreamHosts = []string{
		"docker.io", "dhi.io", "mcr.microsoft.com", "public.ecr.aws", "ghcr.io", "quay.io",
		"registry.k8s.io", "gcr.io", "nvcr.io", "registry.redhat.io", "registry.access.redhat.com",
	}
	acrCacheUpstreamDomains = []string{".azurecr.io", ".pkg.dev"}
)

func acrCacheUpstreamSupported(source string) bool {
	host, _, ok := strings.Cut(strings.ToLower(source), "/")
	if !ok {
		return false
	}
	return slices.Contains(acrCacheUpstreamHosts, host) ||
		slices.ContainsFunc(acrCacheUpstreamDomains, func(domain string) bool { return strings.HasSuffix(host, domain) })
}

// acrCacheRuleRefusal names why the registry refuses a cache rule the
// overview's rules forbid, or "": a new rule beyond the registry's 1,000, a
// new static rule whose target repository the registry already holds, or a
// source outside the upstream support table.
func acrCacheRuleRefusal(reg *sim.OCIRegistry, registryID, ruleID string, properties ACRCacheRuleProperties) string {
	if !acrCacheUpstreamSupported(properties.SourceRepository) {
		return fmt.Sprintf("The source repository '%s' is not in an upstream registry artifact cache supports.",
			properties.SourceRepository)
	}
	if _, exists := acrCacheRules.Get(ruleID); exists {
		return ""
	}
	if len(acrCacheRules.ListPrefix(registryID+"/cacheRules/")) >= acrMaxCacheRules {
		return fmt.Sprintf("The registry already holds the maximum of %d cache rules.", acrMaxCacheRules)
	}
	if !strings.HasSuffix(properties.TargetRepository, "*") &&
		slices.Contains(acrRepositoriesOf(reg, registryID), properties.TargetRepository) {
		return fmt.Sprintf("The target repository '%s' already exists in the registry.", properties.TargetRepository)
	}
	return ""
}
