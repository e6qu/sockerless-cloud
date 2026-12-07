package secretver

import (
	"slices"
	"testing"
	"time"
)

type record struct {
	ID      string
	Created time.Time
	Labels  []string
}

func (r *record) VersionID() string           { return r.ID }
func (r *record) VersionLabels() []string     { return r.Labels }
func (r *record) SetVersionLabels(l []string) { r.Labels = l }
func (r *record) VersionCreated() time.Time   { return r.Created }

func labelsOf(versions []record) map[string][]string {
	out := map[string][]string{}
	for _, v := range versions {
		out[v.ID] = v.Labels
	}
	return out
}

func TestAttachTakesTheLabelFromItsHolder(t *testing.T) {
	versions := []record{{ID: "a", Labels: []string{"CURRENT"}}, {ID: "b"}}
	if from := Attach(versions, "CURRENT", "b"); from != 0 {
		t.Fatalf("Attach returned %d, want the previous holder 0", from)
	}
	if got := labelsOf(versions); len(got["a"]) != 0 || !slices.Equal(got["b"], []string{"CURRENT"}) {
		t.Fatalf("labels after the move: %v", got)
	}
	if from := Attach(versions, "CURRENT", "b"); from != -1 {
		t.Fatalf("attaching a label its version holds moved it from %d", from)
	}
	if Holder(versions, "CURRENT") != 1 || Holder(versions, "PENDING") != -1 {
		t.Fatal("Holder does not find the label's version")
	}
	if !Detach(versions, "CURRENT", "b") || Detach(versions, "CURRENT", "b") || Detach(versions, "CURRENT", "missing") {
		t.Fatal("Detach reports a label its version did not hold")
	}
	if Find(versions, "b") != 1 || Find(versions, "c") != -1 {
		t.Fatal("Find does not find the version")
	}
}

func TestPruneDropsTheOldestUnlabeledVersions(t *testing.T) {
	now := time.Now()
	versions := []record{
		{ID: "old-labeled", Created: now.Add(-72 * time.Hour), Labels: []string{"PREVIOUS"}},
		{ID: "old", Created: now.Add(-48 * time.Hour)},
		{ID: "older", Created: now.Add(-60 * time.Hour)},
		{ID: "recent", Created: now.Add(-time.Hour)},
		{ID: "current", Created: now, Labels: []string{"CURRENT"}},
	}
	kept := Prune(versions, 2, 24*time.Hour, now)
	var ids []string
	for _, v := range kept {
		ids = append(ids, v.ID)
	}
	want := []string{"old-labeled", "recent", "current"}
	if !slices.Equal(ids, want) {
		t.Fatalf("kept %v, want %v: labeled and young versions stay past the limit", ids, want)
	}
	if got := Prune(kept, 5, 24*time.Hour, now); len(got) != 3 {
		t.Fatalf("a history within the limit lost versions: %d", len(got))
	}
}
