// Package secretver keeps the versions of a secret or parameter and the labels
// that point at them: AWS Secrets Manager's staging labels, AWS Systems
// Manager parameter labels, Secret Manager's version aliases. A label names one
// version at a time, so attaching it to one version takes it from whichever
// version held it, and a version that no label names is the one a retention
// limit removes first.
//
// The functions work on a cloud's own version records, which keep their wire
// and persisted shape; a record takes part by implementing Version on its
// pointer.
package secretver

import (
	"slices"
	"time"
)

// Version is a version record's view of itself.
type Version interface {
	VersionID() string
	VersionLabels() []string
	SetVersionLabels([]string)
	VersionCreated() time.Time
}

// Find returns the index of the version with the given ID, or -1.
func Find[V any, P interface {
	*V
	Version
}](versions []V, id string) int {
	return slices.IndexFunc(versions, func(v V) bool { return P(&v).VersionID() == id })
}

// Holder returns the index of the version label names, or -1.
func Holder[V any, P interface {
	*V
	Version
}](versions []V, label string) int {
	return slices.IndexFunc(versions, func(v V) bool { return slices.Contains(P(&v).VersionLabels(), label) })
}

// Attach names version id with label, taking label from the version that held
// it, and returns that version's index, or -1 when no other version held it.
func Attach[V any, P interface {
	*V
	Version
}](versions []V, label, id string) int {
	from := -1
	for i := range versions {
		p := P(&versions[i])
		held := slices.Contains(p.VersionLabels(), label)
		switch {
		case p.VersionID() == id && !held:
			p.SetVersionLabels(append(slices.Clone(p.VersionLabels()), label))
		case p.VersionID() != id && held:
			p.SetVersionLabels(slices.DeleteFunc(slices.Clone(p.VersionLabels()), func(l string) bool { return l == label }))
			from = i
		}
	}
	return from
}

// Detach takes label from version id and reports whether that version held it.
func Detach[V any, P interface {
	*V
	Version
}](versions []V, label, id string) bool {
	i := Find[V, P](versions, id)
	if i < 0 {
		return false
	}
	p := P(&versions[i])
	if !slices.Contains(p.VersionLabels(), label) {
		return false
	}
	p.SetVersionLabels(slices.DeleteFunc(slices.Clone(p.VersionLabels()), func(l string) bool { return l == label }))
	return true
}

// Prune removes versions no label names, oldest first, while more than keep
// versions remain, sparing any created less than minAge before now.
func Prune[V any, P interface {
	*V
	Version
}](versions []V, keep int, minAge time.Duration, now time.Time) []V {
	excess := len(versions) - keep
	if excess <= 0 {
		return versions
	}
	order := make([]int, len(versions))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return P(&versions[a]).VersionCreated().Compare(P(&versions[b]).VersionCreated())
	})
	drop := make(map[int]bool, excess)
	for _, i := range order {
		if len(drop) == excess {
			break
		}
		p := P(&versions[i])
		if len(p.VersionLabels()) == 0 && now.Sub(p.VersionCreated()) >= minAge {
			drop[i] = true
		}
	}
	kept := versions[:0:0]
	for i, v := range versions {
		if !drop[i] {
			kept = append(kept, v)
		}
	}
	return kept
}
