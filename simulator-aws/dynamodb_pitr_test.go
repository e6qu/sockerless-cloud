package main

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/kvstore"
)

// An incremental export writes each item's net change over the period in the
// shapes of ddb-export-output.md.gz's incremental output table: an insert
// keys and the new image, an update both images, a delete the old image, and
// an item inserted and deleted inside the period nothing. A real period is at
// least 15 minutes long and ends in the past, which no client test can wait
// out, so the test lays the changes into the log directly.
func TestDDBIncrementalExportWritesEachItemsNetChange(t *testing.T) {
	ddbPITRChanges = kvstore.NewChangeLog(sim.MakeStore[ddbStreamChange](nil, "ddb_pitr_changes"), time.Hour)
	table := DDBTable{TableName: "inc", TableId: "inc-id", KeySchema: []DDBKeySchemaEntry{{AttributeName: "pk", KeyType: "HASH"}}}
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	image := func(pk, v string) *map[string]any {
		m := map[string]any{"pk": map[string]any{"S": pk}, "v": map[string]any{"S": v}}
		return &m
	}
	seq := uint64(0)
	change := func(minute int, key string, previous, current *map[string]any) {
		seq++
		ddbPITRChanges.Append(table.TableId, ddbStreamChange{Seq: seq, Key: key, At: from.Add(time.Duration(minute) * time.Minute), Previous: previous, Current: current})
	}
	change(-1, "early", nil, image("early", "x"))
	change(1, "inserted", nil, image("inserted", "1"))
	change(2, "updated", image("updated", "old"), image("updated", "mid"))
	change(3, "updated", image("updated", "mid"), image("updated", "new"))
	change(4, "deleted", image("deleted", "gone"), nil)
	change(5, "transient", nil, image("transient", "t"))
	change(6, "transient", image("transient", "t"), nil)
	change(20, "late", nil, image("late", "x"))

	render := func(view, format string) map[string]string {
		export := DDBExport{ExportFormat: format, IncrementalExportSpecification: &DDBIncrementalExportSpec{ExportViewType: view}}
		lines := map[string]string{}
		for _, c := range ddbChangesBetween(table, from, from.Add(15*time.Minute)) {
			line, err := ddbIncrementalLine(export, table, c)
			if err != nil {
				t.Fatal(err)
			}
			lines[c.Key] = string(line)
		}
		return lines
	}
	micros := func(minute int) string {
		return `{"N":"` + strconv.FormatInt(from.Add(time.Duration(minute)*time.Minute).UnixMicro(), 10) + `"}`
	}
	want := map[string]string{
		"inserted": `{"Metadata":{"WriteTimestampMicros":` + micros(1) + `},"Keys":{"pk":{"S":"inserted"}},"NewImage":{"pk":{"S":"inserted"},"v":{"S":"1"}}}`,
		"updated":  `{"Metadata":{"WriteTimestampMicros":` + micros(3) + `},"Keys":{"pk":{"S":"updated"}},"OldImage":{"pk":{"S":"updated"},"v":{"S":"old"}},"NewImage":{"pk":{"S":"updated"},"v":{"S":"new"}}}`,
		"deleted":  `{"Metadata":{"WriteTimestampMicros":` + micros(4) + `},"Keys":{"pk":{"S":"deleted"}},"OldImage":{"pk":{"S":"deleted"},"v":{"S":"gone"}}}`,
	}
	got := render("NEW_AND_OLD_IMAGES", "DYNAMODB_JSON")
	if len(got) != len(want) {
		t.Fatalf("exported %v, want the changes of %v", got, want)
	}
	for key, line := range want {
		if got[key] != line {
			t.Errorf("%s:\n got %s\nwant %s", key, got[key], line)
		}
	}
	newOnly := render("NEW_IMAGE", "DYNAMODB_JSON")
	if strings.Contains(newOnly["updated"], "OldImage") || strings.Contains(newOnly["deleted"], "OldImage") {
		t.Errorf("a NEW_IMAGE export carries an old image: %v", newOnly)
	}
	ion := render("NEW_AND_OLD_IMAGES", "ION")["updated"]
	wantIon := `$ion_1_0 {Record:{Keys:{pk:"updated"},Metadata:{WriteTimestampMicros:` + strconv.FormatInt(from.Add(3*time.Minute).UnixMicro(), 10) + `.},OldImage:{pk:"updated",v:"old"},NewImage:{pk:"updated",v:"new"}}}`
	if ion != wantIon {
		t.Errorf("Ion:\n got %s\nwant %s", ion, wantIon)
	}
}

// Reading a table back as of a time undoes every later change.
func TestDDBItemsAtUndoesLaterChanges(t *testing.T) {
	ddbPITRChanges = kvstore.NewChangeLog(sim.MakeStore[ddbStreamChange](nil, "ddb_pitr_changes"), time.Hour)
	ddbItems = sim.MakeStore[map[string]any](nil, "ddb_items")
	ddbItemNames = sim.MakeStore[string](nil, "ddb_item_names")
	table := DDBTable{TableName: "at", TableId: "at-id", KeySchema: []DDBKeySchemaEntry{{AttributeName: "pk", KeyType: "HASH"}}}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	item := func(pk, v string) map[string]any {
		return map[string]any{"pk": map[string]any{"S": pk}, "v": map[string]any{"S": v}}
	}
	for key, value := range map[string]map[string]any{"at/a": item("a", "2"), "at/b": item("b", "1")} {
		ddbItems.Put(key, value)
		ddbItemNames.Put(key, key)
	}
	old := item("a", "1")
	removed := item("c", "1")
	ddbPITRChanges.Append(table.TableId, ddbStreamChange{Seq: 1, Key: "at/a", At: at.Add(time.Millisecond), Previous: &old, Current: ptr(item("a", "2"))})
	ddbPITRChanges.Append(table.TableId, ddbStreamChange{Seq: 2, Key: "at/b", At: at.Add(2 * time.Millisecond), Current: ptr(item("b", "1"))})
	ddbPITRChanges.Append(table.TableId, ddbStreamChange{Seq: 3, Key: "at/c", At: at.Add(3 * time.Millisecond), Previous: &removed})

	got, _ := json.Marshal(ddbItemsAt(table, at))
	want := `{"at/a":{"pk":{"S":"a"},"v":{"S":"1"}},"at/c":{"pk":{"S":"c"},"v":{"S":"1"}}}`
	if string(got) != want {
		t.Fatalf("items at %s:\n got %s\nwant %s", at, got, want)
	}

	// An export time names a millisecond: a change inside it is part of the
	// table as it stood then.
	within := at.Add(3*time.Millisecond + 400*time.Microsecond)
	ddbPITRChanges.Append(table.TableId, ddbStreamChange{Seq: 4, Key: "at/d", At: within, Current: ptr(item("d", "1"))})
	ddbItems.Put("at/d", item("d", "1"))
	ddbItemNames.Put("at/d", "at/d")
	if _, ok := ddbItemsAt(table, at.Add(3*time.Millisecond))["at/d"]; !ok {
		t.Fatalf("a change %s into the export's millisecond was undone", within.Sub(at.Add(3*time.Millisecond)))
	}
}

func ptr[T any](v T) *T { return &v }
