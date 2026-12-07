package main

import (
	"math"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/kvstore"
)

// Point-in-time recovery keeps every item change a table makes while it is
// enabled, for RecoveryPeriodInDays (1 to 35, ddb-pitr-how.md.gz). A table's
// state at a time in the window is its items now with every later change
// undone.

const (
	ddbPITRMaxRecoveryDays     = 35
	ddbPITRDeletedBackupSuffix = "$DeletedTableBackup"
)

var ddbPITRChanges *kvstore.ChangeLog[map[string]any]

func registerDynamoDBPITR(srv *sim.Server) {
	ddbPITRChanges = kvstore.NewChangeLog(sim.MakeStore[ddbStreamChange](srv.DB(), "ddb_pitr_changes"),
		ddbPITRMaxRecoveryDays*24*time.Hour)
}

func ddbPITREnabled(settings DDBTableSettings) bool { return settings.PITRStatus == "ENABLED" }

func ddbPITRRecoveryDays(settings DDBTableSettings) int {
	if settings.PITRRecoveryDays == 0 {
		return ddbPITRMaxRecoveryDays
	}
	return settings.PITRRecoveryDays
}

// ddbPITRWindow is the span a table can be restored or exported from, and
// drops the changes that fell out of it. The simulator's continuous backup
// lags no write, so the latest restorable time is now.
func ddbPITRWindow(t DDBTable, settings DDBTableSettings, now time.Time) (earliest, latest time.Time, ok bool) {
	if !ddbPITREnabled(settings) {
		return time.Time{}, time.Time{}, false
	}
	earliest = time.UnixMilli(settings.PITREnabledAt).UTC()
	if floor := now.Add(-time.Duration(ddbPITRRecoveryDays(settings)) * 24 * time.Hour); floor.After(earliest) {
		earliest = floor
	}
	ddbPITRChanges.Trim(t.TableId, earliest)
	return earliest, now, true
}

// ddbItemsAt is the table's items, by item key, as they stood at the instant
// at.
func ddbItemsAt(t DDBTable, at time.Time) map[string]map[string]any {
	items := ddbTableItemsSnapshot(t.TableName)
	changes := ddbPITRChanges.Read(t.TableId, 0, 0)
	for i := len(changes) - 1; i >= 0 && ddbChangeInstant(changes[i]).After(at); i-- {
		if previous := changes[i].Previous; previous != nil {
			items[changes[i].Key] = *previous
		} else {
			delete(items, changes[i].Key)
		}
	}
	return items
}

// ddbChangesBetween is each item's net change over [from, to): the image
// before its first change and after its last, which an incremental export
// writes. An item created and deleted inside the span changed nothing.
func ddbChangesBetween(t DDBTable, from, to time.Time) []ddbStreamChange {
	byKey := map[string]int{}
	var net []ddbStreamChange
	for _, c := range ddbPITRChanges.Read(t.TableId, 0, 0) {
		if at := ddbChangeInstant(c); at.Before(from) || !at.Before(to) {
			continue
		}
		i, seen := byKey[c.Key]
		if !seen {
			byKey[c.Key] = len(net)
			net = append(net, c)
			continue
		}
		net[i].Current = c.Current
		net[i].At = c.At
		net[i].Seq = c.Seq
	}
	out := net[:0]
	for _, c := range net {
		if c.Previous != nil || c.Current != nil {
			out = append(out, c)
		}
	}
	return out
}

// ddbPITRDescription is a table's PointInTimeRecoveryDescription.
func ddbPITRDescription(t DDBTable, settings DDBTableSettings, now time.Time) map[string]any {
	earliest, latest, ok := ddbPITRWindow(t, settings, now)
	if !ok {
		return map[string]any{"PointInTimeRecoveryStatus": "DISABLED"}
	}
	return map[string]any{
		"PointInTimeRecoveryStatus":  "ENABLED",
		"RecoveryPeriodInDays":       ddbPITRRecoveryDays(settings),
		"EarliestRestorableDateTime": ddbEpochSeconds(earliest),
		"LatestRestorableDateTime":   ddbEpochSeconds(latest),
	}
}

func ddbEpochSeconds(at time.Time) float64 { return float64(at.UnixMilli()) / 1000 }

// ddbChangeInstant is a change's time at the millisecond grain the wire's
// epoch seconds carry, so a change in the same millisecond as an export time
// falls at or before it, as the export time's own instant does.
func ddbChangeInstant(c ddbStreamChange) time.Time { return c.At.Truncate(time.Millisecond) }

// The wire's epoch seconds carry milliseconds a float cannot hold exactly,
// so round rather than truncate.
func ddbTimeOfEpochSeconds(seconds float64) time.Time {
	return time.UnixMilli(int64(math.Round(seconds * 1000))).UTC()
}

// ddbPITRSystemBackup keeps the snapshot DynamoDB takes when a table with
// point-in-time recovery enabled is deleted, named
// <table-name>$DeletedTableBackup.
func ddbPITRSystemBackup(t DDBTable) {
	items := ddbTableItemsSnapshot(t.TableName)
	size := int64(0)
	for _, it := range items {
		size += int64(ddbItemSizeBytes(it))
	}
	bk := DDBBackup{
		BackupArn:          ddbBackupArn(t.TableName, sim.NewUUID()),
		BackupName:         t.TableName + ddbPITRDeletedBackupSuffix,
		BackupStatus:       "AVAILABLE",
		BackupType:         "SYSTEM",
		BackupCreationTime: float64(time.Now().Unix()),
		BackupSizeBytes:    size,
		TableName:          t.TableName,
		TableId:            t.TableId,
		TableArn:           t.TableArn,
		TableCreationTime:  t.CreationDateTime,
		KeySchema:          t.KeySchema,
		AttributeDefs:      t.AttributeDefinitions,
		GSIs:               t.GlobalSecondaryIndexes,
		LSIs:               t.LocalSecondaryIndexes,
		BillingMode:        ddbBillingModeOf(t),
		Items:              items,
	}
	ddbBackups.Put(bk.BackupArn, bk)
}
