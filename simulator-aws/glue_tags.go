package main

import (
	"maps"
	"net/http"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
)

// glueTagged reads and writes the tags of the resource an ARN names.
type glueTagged struct {
	get func() (map[string]string, bool)
	put func(map[string]string)
}

func glueTagsOf[T any](store sim.Store[T], key string, tags func(*T) *map[string]string) glueTagged {
	return glueTagged{
		get: func() (map[string]string, bool) {
			v, ok := store.Get(key)
			if !ok {
				return nil, false
			}
			return *tags(&v), true
		},
		put: func(m map[string]string) {
			if v, ok := store.Get(key); ok {
				*tags(&v) = m
				store.Put(key, v)
			}
		},
	}
}

// glueTaggedResource resolves a resource ARN to the resource whose tags
// TagResource, UntagResource and GetTags act on, by the resource types of
// AWS Glue's ARN formats.
func glueTaggedResource(arn string) (glueTagged, bool) {
	resType, name := glueResourceFromARN(arn)
	switch resType {
	case "database":
		return glueTagsOf(glueDatabases, name, func(v *GlueDatabase) *map[string]string { return &v.Tags }), true
	case "job":
		return glueTagsOf(glueJobs, name, func(v *GlueJob) *map[string]string { return &v.Tags }), true
	case "crawler":
		return glueTagsOf(glueCrawlers, name, func(v *GlueCrawler) *map[string]string { return &v.Tags }), true
	case "trigger":
		return glueTagsOf(glueTriggers, name, func(v *GlueTrigger) *map[string]string { return &v.Tags }), true
	case "workflow":
		return glueTagsOf(glueWorkflows, name, func(v *GlueWorkflow) *map[string]string { return &v.Tags }), true
	case "registry":
		return glueTagsOf(glueRegistries, name, func(v *GlueRegistry) *map[string]string { return &v.Tags }), true
	case "schema":
		registry, schema, ok := strings.Cut(name, "/")
		if !ok {
			return glueTagged{}, false
		}
		return glueTagsOf(glueSchemas, glueSchemaKey(registry, schema), func(v *GlueSchema) *map[string]string { return &v.Tags }), true
	case "mlTransform":
		return glueTagsOf(glueMLTransforms, name, func(v *GlueMLTransform) *map[string]string { return &v.Tags }), true
	case "dataQualityRuleset":
		return glueTagsOf(glueDQRulesets, name, func(v *GlueDataQualityRuleset) *map[string]string { return &v.Tags }), true
	case "session":
		return glueTagsOf(glueSessions, name, func(v *GlueSession) *map[string]string { return &v.Tags }), true
	case "devEndpoint":
		return glueTagsOf(glueDevEndpoints, name, func(v *GlueDevEndpoint) *map[string]string { return &v.Tags }), true
	case "blueprint":
		return glueTagsOf(glueBlueprints, name, func(v *GlueBlueprint) *map[string]string { return &v.Tags }), true
	case "customEntityType":
		return glueTagsOf(glueCustomEntityTypes, name, func(v *GlueCustomEntityType) *map[string]string { return &v.Tags }), true
	case "usageProfile":
		return glueTagsOf(glueUsageProfiles, name, func(v *GlueUsageProfile) *map[string]string { return &v.Tags }), true
	}
	return glueTagged{}, false
}

// glueTagsAt answers the tags of the resource arn names, or writes
// EntityNotFoundException.
func glueTagsAt(w http.ResponseWriter, arn string) (glueTagged, map[string]string, bool) {
	resource, ok := glueTaggedResource(arn)
	if !ok {
		glueWriteError(w, "EntityNotFoundException", "Resource not found: "+arn)
		return glueTagged{}, nil, false
	}
	tags, ok := resource.get()
	if !ok {
		glueWriteError(w, "EntityNotFoundException", "Resource not found: "+arn)
		return glueTagged{}, nil, false
	}
	return resource, maps.Clone(tags), true
}

func handleGlueTagResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceArn string            `json:"ResourceArn"`
		TagsToAdd   map[string]string `json:"TagsToAdd"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	resource, tags, ok := glueTagsAt(w, req.ResourceArn)
	if !ok {
		return
	}
	if tags == nil {
		tags = make(map[string]string, len(req.TagsToAdd))
	}
	maps.Copy(tags, req.TagsToAdd)
	resource.put(tags)
	glueWriteJSON(w, http.StatusOK, map[string]any{})
}

func handleGlueUntagResource(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceArn  string   `json:"ResourceArn"`
		TagsToRemove []string `json:"TagsToRemove"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}

	glueMu.Lock()
	defer glueMu.Unlock()

	resource, tags, ok := glueTagsAt(w, req.ResourceArn)
	if !ok {
		return
	}
	for _, k := range req.TagsToRemove {
		delete(tags, k)
	}
	resource.put(tags)
	glueWriteJSON(w, http.StatusOK, map[string]any{})
}

func handleGlueGetTags(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ResourceArn string `json:"ResourceArn"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		glueWriteError(w, "InvalidInputException", "invalid JSON")
		return
	}
	_, tags, ok := glueTagsAt(w, req.ResourceArn)
	if !ok {
		return
	}
	if tags == nil {
		tags = map[string]string{}
	}
	glueWriteJSON(w, http.StatusOK, map[string]any{"Tags": tags})
}
