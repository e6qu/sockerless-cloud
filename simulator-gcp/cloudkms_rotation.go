package main

import (
	"log"
	"strconv"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// kmsRotations holds each ENCRYPT_DECRYPT key's nextRotationTime, when Cloud
// KMS creates a new version, makes it primary and advances nextRotationTime by
// rotationPeriod.
var kmsRotations *deadline.Queue

const (
	kmsMinRotationPeriod = 24 * time.Hour
	kmsMaxRotationPeriod = 876000 * time.Hour
)

func registerKMSRotations(srv *sim.Server) {
	kmsRotations = deadline.New(sim.MakeStore[deadline.Entry](srv.DB(), "kms_scheduled_rotations"), kmsSettleRotation)
	err := sim.Migrate(srv.DB(), "kms_crypto_keys/rotations", func() error {
		for _, k := range kmsCryptoKeys.List() {
			kmsScheduleRotation(k)
		}
		return nil
	})
	if err != nil {
		log.Fatalf("cloud kms: %v", err)
	}
	kmsRotations.Start()
}

// kmsCheckKeySchedule holds a key to the rules the CryptoKey schema states for
// its rotation fields and importOnly.
func kmsCheckKeySchedule(k kmsStoredCryptoKey) error {
	if k.RotationPeriod == "" && k.NextRotationTime == "" {
		return nil
	}
	if k.Purpose != kmsPurposeEncryptDecrypt {
		return status.Errorf(codes.InvalidArgument, "automatic rotation is only supported for keys with purpose %s; omit rotationPeriod and nextRotationTime", kmsPurposeEncryptDecrypt)
	}
	if k.ImportOnly {
		return status.Error(codes.InvalidArgument, "an import-only key must be rotated manually; omit rotationPeriod and nextRotationTime")
	}
	if k.NextRotationTime != "" {
		if _, err := time.Parse(time.RFC3339, k.NextRotationTime); err != nil {
			return status.Errorf(codes.InvalidArgument, "invalid nextRotationTime %q", k.NextRotationTime)
		}
	}
	if k.RotationPeriod == "" {
		return nil
	}
	period, err := time.ParseDuration(k.RotationPeriod)
	if err != nil {
		return status.Errorf(codes.InvalidArgument, "invalid rotationPeriod %q", k.RotationPeriod)
	}
	if period < kmsMinRotationPeriod || period > kmsMaxRotationPeriod {
		return status.Errorf(codes.InvalidArgument, "rotationPeriod %s must be at least 24 hours and at most 876,000 hours", k.RotationPeriod)
	}
	if k.NextRotationTime == "" {
		return status.Error(codes.InvalidArgument, "nextRotationTime must be set when rotationPeriod is set")
	}
	return nil
}

// kmsScheduleRotation arms k's next automatic rotation, or drops the one it
// had when it no longer has a nextRotationTime.
func kmsScheduleRotation(k kmsStoredCryptoKey) {
	at, err := time.Parse(time.RFC3339, k.NextRotationTime)
	if err != nil || k.Purpose != kmsPurposeEncryptDecrypt || k.ImportOnly {
		kmsRotations.Cancel(k.Name)
		return
	}
	kmsRotations.Schedule(k.Name, at)
}

// kmsReserveVersionID reserves the next version ID under the store write lock,
// so concurrent creates never collide.
func kmsReserveVersionID(keyName string) string {
	var assigned int
	kmsCryptoKeys.Update(keyName, func(k *kmsStoredCryptoKey) {
		if highest := kmsHighestVersionID(keyName); k.VersionSeq < highest {
			k.VersionSeq = highest
		}
		k.VersionSeq++
		assigned = k.VersionSeq
	})
	return strconv.Itoa(assigned)
}

func kmsSettleRotation(name string, due time.Time) {
	k, ok := kmsCryptoKeys.Get(name)
	if !ok {
		return
	}
	at, err := time.Parse(time.RFC3339, k.NextRotationTime)
	if err != nil || !at.Equal(due) {
		return
	}
	versionID, err := kmsCreateVersionForAlg(name, kmsReserveVersionID(name), k.ProtectionLevel, k.Algorithm)
	if err != nil {
		log.Printf("cloud kms: rotate %s: %v", name, err)
		return
	}
	var rotated kmsStoredCryptoKey
	kmsCryptoKeys.Update(name, func(k *kmsStoredCryptoKey) {
		k.PrimaryVersionID = versionID
		k.NextRotationTime = ""
		if period, err := time.ParseDuration(k.RotationPeriod); err == nil && k.RotationPeriod != "" {
			k.NextRotationTime = due.Add(period).UTC().Format(time.RFC3339Nano)
		}
		rotated = *k
	})
	kmsScheduleRotation(rotated)
}

// kmsCheckNewKey holds a key being created to its schedule's rules and to
// importOnly: an import-only key holds imported versions only, so Cloud KMS
// creates no initial version for it.
func kmsCheckNewKey(k kmsStoredCryptoKey, skipInitialVersionCreation bool) error {
	if k.ImportOnly && !skipInitialVersionCreation {
		return status.Error(codes.InvalidArgument, "an import-only key may contain imported versions only; set skipInitialVersionCreation")
	}
	return kmsCheckKeySchedule(k)
}

// kmsCheckGeneratedVersion refuses a version Cloud KMS would generate for an
// import-only key.
func kmsCheckGeneratedVersion(k kmsStoredCryptoKey) error {
	if k.ImportOnly {
		return status.Errorf(codes.FailedPrecondition, "CryptoKey %s is import-only: new versions must be imported", k.Name)
	}
	return nil
}

func kmsImmutableField(field string) error {
	return status.Errorf(codes.InvalidArgument, "field %s is immutable", field)
}
