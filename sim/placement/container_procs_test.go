package placement

import (
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// The container backend reads a running workload's process tree and counters
// from the engine: the shell and the child it started, each with its owner,
// memory and threads, and two CPU readings over the engine's window.
func TestContainerBackendReadsProcessesAndStats(t *testing.T) {
	sim.InitDocker("aws", true, t.TempDir())
	platform := "linux/" + runtime.GOARCH
	if err := sim.PullImage(t.Context(), testImage, platform); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	var once sync.Once
	sink := sim.FuncSink(func(line sim.LogLine) {
		if strings.TrimSpace(line.Text) == "started" {
			once.Do(func() { close(started) })
		}
	})
	handle, err := ContainerBackend{}.Place(t.Context(), Workload{
		Image:        testImage,
		Architecture: platform,
		Command:      []string{"sh", "-c", "sleep 300 & echo started; wait"},
		Name:         "sockerless-sim-placement-procs-" + time.Now().Format("150405.000000"),
		Timeout:      5 * time.Minute,
	}, sink)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(handle.Cancel)
	select {
	case <-started:
	case <-handle.Exited():
		t.Fatalf("the workload exited: %+v", handle.Wait())
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}

	procs, err := handle.Processes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	shell := slices.IndexFunc(procs, func(p Process) bool { return strings.HasPrefix(p.CommandLine, "sh -c") })
	sleeper := slices.IndexFunc(procs, func(p Process) bool { return p.CommandLine == "sleep 300" })
	if shell < 0 || sleeper < 0 {
		t.Fatalf("processes = %+v, want the shell and its sleep", procs)
	}
	if procs[sleeper].PPID != procs[shell].PID {
		t.Errorf("sleep's parent = %d, want the shell %d", procs[sleeper].PPID, procs[shell].PID)
	}
	for _, p := range []Process{procs[shell], procs[sleeper]} {
		if p.User == "" || p.RSSKiB <= 0 || p.VSZKiB < p.RSSKiB || len(p.Threads) != 1 || p.Threads[0].TID != p.PID {
			t.Errorf("process = %+v", p)
		}
	}

	stats, err := handle.Stats(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if stats.Memory.Usage == 0 || stats.Memory.Limit < stats.Memory.Usage {
		t.Errorf("memory = %+v", stats.Memory)
	}
	if !stats.Read.After(stats.PreRead) || stats.CPU.SystemNanos <= stats.PreCPU.SystemNanos || stats.CPU.OnlineCPUs == 0 {
		t.Errorf("CPU readings = %+v at %v after %+v at %v", stats.CPU, stats.Read, stats.PreCPU, stats.PreRead)
	}
	if _, ok := stats.Networks["eth0"]; !ok {
		t.Errorf("networks = %+v, want eth0", stats.Networks)
	}
}

func TestPSTimeReadsDaysHoursMinutesSeconds(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"00:00:07":    7 * time.Second,
		"01:02:03":    time.Hour + 2*time.Minute + 3*time.Second,
		"2-00:00:01":  48*time.Hour + time.Second,
		"":            0,
		"10-10:10:10": 250*time.Hour + 10*time.Minute + 10*time.Second,
	} {
		got, err := psTime(in)
		if err != nil || got != want {
			t.Errorf("psTime(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
}
