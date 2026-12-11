//go:build darwin || linux

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
)

// A fast snapshot restore stages the snapshot's data while optimizing, and
// its credit bucket starts empty, fills at MIN(10, 1024 ÷ size GiB) credits
// an hour and holds at most that many; each initialized volume takes a credit
// and hydrates from the staged copy.
func TestFastSnapshotRestoreCreditsInitializeVolumes(t *testing.T) {
	t.Setenv("SIM_EBS_DATA_DIR", t.TempDir())
	bg.Await()
	ec2Volumes = sim.MakeStore[EC2Volume](nil, "ec2_volumes")
	ec2Snapshots = sim.MakeStore[EC2Snapshot](nil, "ec2_snapshots")
	ec2FSR = sim.MakeStore[fastSnapshotRestore](nil, "ec2_fast_snapshot_restores")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	ec2FSRNow = func() time.Time { return now }
	t.Cleanup(func() { ec2FSRNow = time.Now })

	source := ebsSnapshotHostDirPath("snap-fsr")
	require.NoError(t, os.MkdirAll(source, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(source, "blob"), []byte("staged"), 0o644))
	ec2Snapshots.Put("snap-fsr", EC2Snapshot{SnapshotId: "snap-fsr", VolumeSize: 128, State: "completed", HostPath: source})

	call := func(h func(w http.ResponseWriter, r *http.Request), form url.Values) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h(rec, req)
		require.Equal(t, 200, rec.Code, rec.Body.String())
		return rec.Body.String()
	}
	restore := func() EC2Volume {
		t.Helper()
		body := call(handleCreateVolume, url.Values{"AvailabilityZone": {"us-east-1a"}, "SnapshotId": {"snap-fsr"}})
		id := body[strings.Index(body, "<volumeId>")+len("<volumeId>"):]
		id = id[:strings.Index(id, "</volumeId>")]
		require.NoError(t, ec2AwaitVolumeHydrated(context.Background(), id))
		vol, ok := ec2Volumes.Get(id)
		require.True(t, ok)
		return vol
	}

	call(handleEnableFastSnapshotRestores, url.Values{"SourceSnapshotId.1": {"snap-fsr"}, "AvailabilityZone.1": {"us-east-1a"}})
	bg.Await()
	f, ok := ec2FSR.Get(fsrKey("snap-fsr", "us-east-1a"))
	require.True(t, ok)
	require.Equal(t, "enabled", f.State)
	require.False(t, f.OptimizingTime.IsZero())
	staged, err := os.ReadFile(filepath.Join(ebsFSRHostDir("snap-fsr", "us-east-1a"), "blob"))
	require.NoError(t, err)
	require.Equal(t, "staged", string(staged))

	require.False(t, restore().FastRestored, "the bucket starts empty")

	// 128 GiB fills 8 credits an hour: one credit after 7.5 minutes.
	now = now.Add(8 * time.Minute)
	vol := restore()
	require.True(t, vol.FastRestored)
	data, err := os.ReadFile(filepath.Join(vol.HostPath, "blob"))
	require.NoError(t, err)
	require.Equal(t, "staged", string(data))
	require.False(t, restore().FastRestored, "the credit was spent")

	now = now.Add(2 * time.Hour)
	for i := range 8 {
		require.True(t, restore().FastRestored, "volume %d of a full bucket", i+1)
	}
	require.False(t, restore().FastRestored, "the bucket holds at most 8 credits")

	call(handleDisableFastSnapshotRestores, url.Values{"SourceSnapshotId.1": {"snap-fsr"}, "AvailabilityZone.1": {"us-east-1a"}})
	bg.Await()
	f, _ = ec2FSR.Get(fsrKey("snap-fsr", "us-east-1a"))
	require.Equal(t, "disabled", f.State)
	_, err = os.Stat(ebsFSRHostDir("snap-fsr", "us-east-1a"))
	require.True(t, os.IsNotExist(err), "disabling removes the staged copy")
	require.False(t, restore().FastRestored)
}
