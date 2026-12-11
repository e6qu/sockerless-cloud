package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
	"github.com/stretchr/testify/require"
)

func resetRecycleBinStores(t *testing.T) {
	t.Helper()
	bg.Await()
	rbinRules = sim.MakeStore[RbinRule](nil, "rbin_rules")
	rbinUnlocks = deadline.New(sim.MakeStore[deadline.Entry](nil, "rbin_rule_unlocks"), rbinSettleUnlock)
	ec2RecycledSnapshots = sim.MakeStore[EC2RecycledSnapshot](nil, "ec2_recycle_bin_snapshots")
	ec2RecycledVolumes = sim.MakeStore[EC2RecycledVolume](nil, "ec2_recycle_bin_volumes")
	ec2RecycledImages = sim.MakeStore[EC2RecycledImage](nil, "ec2_recycle_bin_images")
	ec2RecycleBinExits = deadline.New(sim.MakeStore[deadline.Entry](nil, "ec2_recycle_bin_exits"), ec2SettleRecycleBinExit)
}

func callRbinHandler(t *testing.T, handler http.HandlerFunc, id, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.SetPathValue("Identifier", id)
	rec := httptest.NewRecorder()
	handler(rec, req)
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	return rec.Code, out
}

// UnlockRule keeps a rule pending_unlock, and so unchangeable, until its unlock
// delay ends; then the rule is unlocked and can be deleted.
func TestRecycleBinRuleUnlocksWhenItsUnlockDelayEnds(t *testing.T) {
	resetRecycleBinStores(t)
	code, rule := callRbinHandler(t, handleRbinCreateRule, "", `{"ResourceType":"EBS_SNAPSHOT",
		"RetentionPeriod":{"RetentionPeriodValue":7,"RetentionPeriodUnit":"DAYS"},
		"LockConfiguration":{"UnlockDelay":{"UnlockDelayValue":7,"UnlockDelayUnit":"DAYS"}}}`)
	require.Equal(t, http.StatusCreated, code, rule)
	id := rule["Identifier"].(string)

	requested := time.Now()
	code, rule = callRbinHandler(t, handleRbinUnlockRule, id, `{}`)
	require.Equal(t, http.StatusOK, code, rule)
	require.Equal(t, "pending_unlock", rule["LockState"])
	stored, _ := rbinRules.Get(id)
	require.WithinDuration(t, requested.AddDate(0, 0, 7), stored.LockEndTime, 2*time.Second)

	rbinUnlocks.Settle(stored.LockEndTime.Add(-time.Second))
	code, _ = callRbinHandler(t, handleRbinDeleteRule, id, ``)
	require.Equal(t, http.StatusConflict, code, "a rule in its unlock delay refuses deletion")

	rbinUnlocks.Settle(stored.LockEndTime)
	stored, _ = rbinRules.Get(id)
	require.Equal(t, "unlocked", stored.LockState)
	require.True(t, stored.LockEndTime.IsZero())
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/", nil)
	req.SetPathValue("Identifier", id)
	handleRbinDeleteRule(rec, req)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
}

// A deleted snapshot stays in the bin, its data on disk, for the longest
// matching rule's retention period, and is then deleted for good.
func TestRecycleBinDeletesASnapshotWhenItsRetentionEnds(t *testing.T) {
	resetRecycleBinStores(t)
	for _, days := range []int{1, 3} {
		code, out := callRbinHandler(t, handleRbinCreateRule, "", `{"ResourceType":"EBS_SNAPSHOT",
			"RetentionPeriod":{"RetentionPeriodValue":`+strconv.Itoa(days)+`,"RetentionPeriodUnit":"DAYS"},
			"ResourceTags":[{"ResourceTagKey":"purpose","ResourceTagValue":"production"}]}`)
		require.Equal(t, http.StatusCreated, code, out)
	}
	data := filepath.Join(t.TempDir(), "snap-0123456789abcdef0")
	require.NoError(t, os.WriteFile(data, []byte("blocks"), 0o600))

	deleted := time.Now()
	ec2DiscardSnapshot(EC2Snapshot{SnapshotId: "snap-0123456789abcdef0", HostPath: data,
		Tags: []EC2Tag{{Key: "purpose", Value: "production"}}})
	binned, ok := ec2RecycledSnapshots.Get("snap-0123456789abcdef0")
	require.True(t, ok)
	require.WithinDuration(t, deleted.AddDate(0, 0, 3), binned.ExitTime, 2*time.Second, "the longest matching retention period applies")

	ec2RecycleBinExits.Settle(binned.ExitTime.Add(-time.Second))
	_, ok = ec2RecycledSnapshots.Get("snap-0123456789abcdef0")
	require.True(t, ok)
	require.FileExists(t, data)

	ec2RecycleBinExits.Settle(binned.ExitTime)
	_, ok = ec2RecycledSnapshots.Get("snap-0123456789abcdef0")
	require.False(t, ok)
	require.NoFileExists(t, data)

	untagged := filepath.Join(t.TempDir(), "snap-0fedcba9876543210")
	require.NoError(t, os.WriteFile(untagged, []byte("blocks"), 0o600))
	ec2DiscardSnapshot(EC2Snapshot{SnapshotId: "snap-0fedcba9876543210", HostPath: untagged})
	_, ok = ec2RecycledSnapshots.Get("snap-0fedcba9876543210")
	require.False(t, ok, "no rule retains a snapshot without the rule's tag")
	require.NoFileExists(t, untagged)
}
