package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// "When you use a pull through cache rule, Amazon ECR creates the repository
// the first time an image is pulled through it, and then pulls and caches the
// upstream image in that repository."
//
// The container engine pulls the upstream image, and its config and layers
// become the repository's blobs, so a pull through
// `docker-hub/library/alpine` serves Docker Hub's own `library/alpine`, and an
// upstream miss fails as a miss.

// "The supported scenarios are PULL_THROUGH_CACHE, REPLICATION, and
// CREATE_ON_PUSH".
const ecrTemplateAppliedForPullThroughCache = "PULL_THROUGH_CACHE"

// After the rule's ecrRepositoryPrefix comes the upstream's own name: a
// `docker-hub` rule maps `docker-hub/library/alpine` to Docker Hub's
// `library/alpine`. The longest matching prefix wins.
func ecrPullThroughCacheRuleFor(repo string) (ECRPullThroughCacheRule, string, bool) {
	var (
		match     ECRPullThroughCacheRule
		remainder string
		matched   bool
	)
	for _, rule := range ecrPullThroughCacheRules.List() {
		prefix := strings.Trim(rule.EcrRepositoryPrefix, "/")
		if prefix == "" || !strings.HasPrefix(repo, prefix+"/") {
			continue
		}
		if matched && len(prefix) <= len(strings.Trim(match.EcrRepositoryPrefix, "/")) {
			continue
		}
		match, remainder, matched = rule, strings.TrimPrefix(repo, prefix+"/"), true
	}
	if !matched || remainder == "" {
		return ECRPullThroughCacheRule{}, "", false
	}
	return match, remainder, true
}

func ecrUpstreamImageRef(rule ECRPullThroughCacheRule, remainder, reference string) string {
	return sim.OCIUpstreamReference(rule.UpstreamRegistryUrl, remainder, reference)
}

// Reports whether the cache was hydrated.
func ecrHydrateFromPullThroughCache(reg *sim.OCIRegistry, scope, repo, reference string) bool {
	rule, remainder, ok := ecrPullThroughCacheRuleFor(repo)
	if !ok {
		return false
	}
	if err := ecrCacheUpstreamImage(reg, scope, rule, repo, remainder, reference); err != nil {
		fmt.Fprintf(os.Stderr, "[sim-aws-ecr] pull through cache miss for %s:%s via %s: %v\n",
			repo, reference, rule.UpstreamRegistryUrl, err)
		return false
	}
	return true
}

func ecrCacheUpstreamImage(reg *sim.OCIRegistry, scope string, rule ECRPullThroughCacheRule, repo, remainder, reference string) error {
	_, err := reg.IngestEngineImage(context.Background(), scope, repo, reference, ecrUpstreamImageRef(rule, remainder, reference))
	return err
}

// A PULL_THROUGH_CACHE template governs the settings when one matches;
// otherwise CreateRepository's defaults apply.
func ecrCreateRepositoryForPullThroughCache(repo string) {
	if template, matched := ecrCreationTemplateFor(repo, ecrTemplateAppliedForPullThroughCache); matched {
		ecrCreateRepositoryFromTemplate(repo, template)
		return
	}
	ecrRepositories.Put(repo, ECRRepository{
		RepositoryArn:           ecrArn("repository", repo),
		RepositoryName:          repo,
		RepositoryUri:           ecrRegistryId() + ".dkr.ecr." + awsRegion() + ".amazonaws.com/" + repo,
		RegistryId:              ecrRegistryId(),
		CreatedAt:               time.Now().Unix(),
		ImageTagMutability:      "MUTABLE",
		EncryptionConfiguration: ECREncryptionConfiguration{EncryptionType: "AES256"},
	})
}
