package main

import (
	"log"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
)

// gcsHardDeletes holds each soft-deleted generation's hardDeleteTime, when
// Cloud Storage deletes it permanently, listing and bytes alike.
var gcsHardDeletes *deadline.Queue

const gcsTimeLayout = "2006-01-02T15:04:05.000Z"

// startGCSHardDeletes runs once the payload store a hard delete releases into
// is open.
func startGCSHardDeletes(srv *sim.Server) {
	gcsHardDeletes = deadline.New(sim.MakeStore[deadline.Entry](srv.DB(), "gcs_hard_deletes"), gcsSettleHardDelete)
	err := sim.Migrate(srv.DB(), "gcs_soft_deleted_objects/deadlines", func() error {
		for _, row := range gcsSoftDeletedObjects.ListPrefix("") {
			if hard, err := time.Parse(gcsTimeLayout, row.Item.HardDeleteTime); err == nil {
				gcsHardDeletes.Schedule(row.ID, hard)
			}
		}
		return nil
	})
	if err != nil {
		log.Fatalf("cloud storage soft delete: %v", err)
	}
	gcsHardDeletes.Start()
}

func gcsSettleHardDelete(key string, due time.Time) {
	entry, ok := gcsSoftDeletedObjects.Get(key)
	if !ok {
		return
	}
	if hard, err := time.Parse(gcsTimeLayout, entry.HardDeleteTime); err != nil || !hard.Equal(due) {
		return
	}
	gcsSoftDeletedObjects.Delete(key)
	gcsReleaseBody(entry.Body)
	if _, live := gcsObjects.Get(entry.Object.Bucket + "/" + entry.Object.Name); !live {
		gcsDropObjectACL(entry.Object.Bucket, entry.Object.Name)
	}
}
