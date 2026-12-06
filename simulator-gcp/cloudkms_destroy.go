package main

import (
	"log"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
)

// kmsDestructions holds each DESTROY_SCHEDULED version's destroyTime, when
// Cloud KMS destroys its key material and the version becomes DESTROYED.
var kmsDestructions *deadline.Queue

func registerKMSDestructions(srv *sim.Server) {
	kmsDestructions = deadline.New(sim.MakeStore[deadline.Entry](srv.DB(), "kms_scheduled_destructions"), kmsSettleDestruction)
	err := sim.Migrate(srv.DB(), "kms_crypto_key_versions/destructions", func() error {
		for _, row := range kmsCryptoKeyVersions.ListPrefix("") {
			if row.Item.State != "DESTROY_SCHEDULED" {
				continue
			}
			if at, err := time.Parse(time.RFC3339Nano, row.Item.DestroyTime); err == nil {
				kmsDestructions.Schedule(row.ID, at)
			}
		}
		return nil
	})
	if err != nil {
		log.Fatalf("cloud kms: %v", err)
	}
	kmsDestructions.Start()
}

// kmsScheduleDestroy moves v to DESTROY_SCHEDULED, due its CryptoKey's
// destroyScheduledDuration from now.
func kmsScheduleDestroy(v *kmsCryptoKeyVersion, keyName string) {
	due := time.Now().UTC().Add(kmsDestroyDelayFor(keyName))
	v.State = "DESTROY_SCHEDULED"
	v.DestroyTime = due.Format(time.RFC3339Nano)
	kmsCryptoKeyVersions.Put(v.Name, *v)
	kmsDestructions.Schedule(v.Name, due)
}

// kmsRestoreScheduled returns a DESTROY_SCHEDULED version to DISABLED.
func kmsRestoreScheduled(v *kmsCryptoKeyVersion) {
	v.State = "DISABLED"
	v.DestroyTime = ""
	kmsCryptoKeyVersions.Put(v.Name, *v)
	kmsDestructions.Cancel(v.Name)
}

func kmsSettleDestruction(name string, due time.Time) {
	v, ok := kmsCryptoKeyVersions.Get(name)
	if !ok || v.State != "DESTROY_SCHEDULED" {
		return
	}
	if at, err := time.Parse(time.RFC3339Nano, v.DestroyTime); err != nil || !at.Equal(due) {
		return
	}
	v.State = "DESTROYED"
	v.DestroyEventTime = v.DestroyTime
	kmsCryptoKeyVersions.Put(name, v)
	kmsKeyMaterial.Delete(name)
}
