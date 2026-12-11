package main

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
)

// ec2TagTargets resolves each ID to the store that holds it, refusing the
// request at the first ID no store holds.
func ec2TagTargets(w http.ResponseWriter, ids []string) ([]ec2TagStore, bool) {
	targets := make([]ec2TagStore, 0, len(ids))
	for _, id := range ids {
		store, ok := ec2TagStoreFor(id)
		if !ok {
			ec2ErrorXML(w, "InvalidID", fmt.Sprintf("The ID '%s' is not valid", id), http.StatusBadRequest)
			return nil, false
		}
		targets = append(targets, store)
	}
	return targets, true
}

func ec2TagStoreFor(id string) (ec2TagStore, bool) {
	for _, store := range ec2TagStores {
		if _, ok := store.get(id); ok {
			return store, true
		}
	}
	return ec2TagStore{}, false
}

const ec2MaxTagsPerResource = 50

func handleCreateTags(w http.ResponseWriter, r *http.Request) {
	resources := ec2ParamList(r, "ResourceId")
	tags := parseIndexedTags(r, "Tag")
	targets, ok := ec2TagTargets(w, resources)
	if !ok {
		return
	}
	for i, id := range resources {
		current, _ := targets[i].get(id)
		if len(awsMergeTags(current, tags)) > ec2MaxTagsPerResource {
			ec2ErrorXML(w, "TagLimitExceeded", fmt.Sprintf("The maximum number of tags (%d) for resource %s has been exceeded.", ec2MaxTagsPerResource, id), http.StatusBadRequest)
			return
		}
	}
	for i, id := range resources {
		targets[i].retag(id, func(current []EC2Tag) []EC2Tag { return awsMergeTags(current, tags) })
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<CreateTagsResponse %s><requestId>%s</requestId><return>true</return></CreateTagsResponse>`, ec2Xmlns(), sim.NewUUID())
}

// ec2TagDeletion is one Tag.N of a DeleteTags request; a nil value matches
// the key whatever its value.
type ec2TagDeletion struct {
	key   string
	value *string
}

func handleDeleteTags(w http.ResponseWriter, r *http.Request) {
	resources := ec2ParamList(r, "ResourceId")
	var deletions []ec2TagDeletion
	for i := 1; ; i++ {
		key := r.FormValue(fmt.Sprintf("Tag.%d.Key", i))
		if key == "" {
			break
		}
		deletion := ec2TagDeletion{key: key}
		if values, sent := r.Form[fmt.Sprintf("Tag.%d.Value", i)]; sent {
			deletion.value = &values[0]
		}
		deletions = append(deletions, deletion)
	}
	deleted := func(tag EC2Tag) bool {
		if deletions == nil {
			return !strings.HasPrefix(tag.Key, "aws:")
		}
		for _, d := range deletions {
			if d.key == tag.Key && (d.value == nil || *d.value == tag.Value) {
				return true
			}
		}
		return false
	}
	targets, ok := ec2TagTargets(w, resources)
	if !ok {
		return
	}
	for i, id := range resources {
		targets[i].retag(id, func(current []EC2Tag) []EC2Tag {
			kept := make([]EC2Tag, 0, len(current))
			for _, tag := range current {
				if !deleted(tag) {
					kept = append(kept, tag)
				}
			}
			return kept
		})
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DeleteTagsResponse %s><requestId>%s</requestId><return>true</return></DeleteTagsResponse>`, ec2Xmlns(), sim.NewUUID())
}

func handleDescribeTags(w http.ResponseWriter, r *http.Request) {
	type tagEntry struct {
		resourceID   string
		resourceType string
		key          string
		value        string
	}
	filters := ec2Filters(r)
	matches := func(entry tagEntry) bool {
		for name, values := range filters {
			matched := false
			for _, value := range values {
				switch {
				case name == "resource-id" && entry.resourceID == value:
					matched = true
				case name == "resource-type" && entry.resourceType == value:
					matched = true
				case name == "key" && entry.key == value:
					matched = true
				case name == "value" && entry.value == value:
					matched = true
				case strings.HasPrefix(name, "tag:") && strings.TrimPrefix(name, "tag:") == entry.key && entry.value == value:
					matched = true
				}
			}
			if !matched {
				return false
			}
		}
		return true
	}
	entries := make([]tagEntry, 0)
	add := func(entry tagEntry) {
		if matches(entry) {
			entries = append(entries, entry)
		}
	}
	if ids, filtered := filters["resource-id"]; filtered {
		for _, id := range ids {
			if store, ok := ec2TagStoreFor(id); ok {
				tags, _ := store.get(id)
				for _, tag := range tags {
					add(tagEntry{resourceID: id, resourceType: store.resourceType, key: tag.Key, value: tag.Value})
				}
			}
		}
	} else {
		for _, store := range ec2TagStores {
			store.each(func(id string, tags []EC2Tag) {
				for _, tag := range tags {
					add(tagEntry{resourceID: id, resourceType: store.resourceType, key: tag.Key, value: tag.Value})
				}
			})
		}
	}
	// Stable order keeps the cursor consistent.
	entries, nextToken, pageOK := awsKeyPage(w, ec2BadToken, entries, func(it tagEntry) string { return it.resourceID + "\x00" + it.key }, r.FormValue("NextToken"), ec2AtoiOr(r.FormValue("MaxResults"), 0), 0)
	if !pageOK {
		return
	}

	var items strings.Builder
	for _, entry := range entries {
		fmt.Fprintf(&items, `<item><resourceId>%s</resourceId><resourceType>%s</resourceType><key>%s</key><value>%s</value></item>`,
			entry.resourceID, entry.resourceType, entry.key, entry.value)
	}
	nextTokenXML := ""
	if nextToken != "" {
		nextTokenXML = "<nextToken>" + nextToken + "</nextToken>"
	}
	w.Header().Set("Content-Type", "text/xml")
	fmt.Fprintf(w, `<DescribeTagsResponse %s>
  <requestId>%s</requestId>
  <tagSet>%s</tagSet>%s
</DescribeTagsResponse>`, ec2Xmlns(), sim.NewUUID(), items.String(), nextTokenXML)
}

func parseIndexedTags(r *http.Request, prefix string) []EC2Tag {
	var tags []EC2Tag
	for i := 1; ; i++ {
		key := r.FormValue(fmt.Sprintf("%s.%d.Key", prefix, i))
		if key == "" {
			break
		}
		tags = append(tags, EC2Tag{Key: key, Value: r.FormValue(fmt.Sprintf("%s.%d.Value", prefix, i))})
	}
	return tags
}
