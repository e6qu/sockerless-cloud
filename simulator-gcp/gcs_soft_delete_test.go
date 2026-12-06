package main

import (
	"fmt"
	"net/http"
	"testing"
	"time"
)

// A soft-deleted generation is listed and restorable until its hardDeleteTime,
// and Cloud Storage deletes it permanently then.
func TestGCSSoftDeletedGenerationIsHardDeletedAtItsHardDeleteTime(t *testing.T) {
	c := newGCSTestClient(t)
	c.createBucket("hard-delete", "")
	obj := c.upload("hard-delete", "ledger.txt", "contents")
	c.remove("hard-delete", "ledger.txt")
	generation := obj["generation"].(string)

	listing := c.objectJSON(http.MethodGet, "/storage/v1/b/hard-delete/o?softDeleted=true")
	items, _ := listing["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("soft-deleted listing = %v", items)
	}
	hardDeleteTime, err := time.Parse(gcsTimeLayout, items[0].(map[string]any)["hardDeleteTime"].(string))
	if err != nil {
		t.Fatal(err)
	}
	due, ok := gcsHardDeletes.Due(gcsSoftDeleteKey("hard-delete", "ledger.txt", generation))
	if !ok || !due.Equal(hardDeleteTime) {
		t.Fatalf("the hard delete is due %v (%v), the listing says %v", due, ok, hardDeleteTime)
	}

	gcsHardDeletes.Settle(hardDeleteTime.Add(-time.Millisecond))
	listing = c.objectJSON(http.MethodGet, "/storage/v1/b/hard-delete/o?softDeleted=true")
	if items, _ := listing["items"].([]any); len(items) != 1 {
		t.Fatalf("the generation went before its hardDeleteTime: %v", items)
	}

	gcsHardDeletes.Settle(hardDeleteTime)
	listing = c.objectJSON(http.MethodGet, "/storage/v1/b/hard-delete/o?softDeleted=true")
	if items, _ := listing["items"].([]any); len(items) != 0 {
		t.Fatalf("the generation outlived its hardDeleteTime: %v", items)
	}
	resp, out := c.do(http.MethodPost,
		fmt.Sprintf("/storage/v1/b/hard-delete/o/ledger.txt/restore?generation=%s", generation),
		map[string]string{"Content-Type": "application/json"}, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("restore of a hard-deleted generation answered %d %s", resp.StatusCode, out)
	}
}
