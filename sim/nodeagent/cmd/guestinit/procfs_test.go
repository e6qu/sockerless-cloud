//go:build linux

package main

import (
	"os"
	"os/exec"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The reader reads this test's own tree from the host's /proc: a child it
// started appears under it with its command line, owner, memory and threads,
// and the counters name the machine's CPUs and memory.
func TestProcessTreeAndStatsReadTheKernelsAccounts(t *testing.T) {
	child := exec.Command("sleep", "300")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })

	tree, err := readProcessTree("/proc", os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(tree, func(p procProcess) bool { return p.PID == os.Getpid() }) {
		t.Fatalf("the tree %+v does not hold its root", tree)
	}
	i := slices.IndexFunc(tree, func(p procProcess) bool { return p.PID == child.Process.Pid })
	if i < 0 {
		t.Fatalf("the tree %+v does not hold the child %d", tree, child.Process.Pid)
	}
	sleeper := tree[i]
	if sleeper.PPID != os.Getpid() || sleeper.CommandLine != "sleep 300" {
		t.Errorf("child = %+v, want PPID %d running sleep 300", sleeper, os.Getpid())
	}
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if sleeper.User != me.Username {
		t.Errorf("child's user = %q, want %q", sleeper.User, me.Username)
	}
	if sleeper.RSSKiB <= 0 || sleeper.VSZKiB < sleeper.RSSKiB || sleeper.Elapsed < 0 {
		t.Errorf("child's memory and age = %+v", sleeper)
	}
	if len(sleeper.Threads) != 1 || sleeper.Threads[0].TID != child.Process.Pid || sleeper.Threads[0].State == "" {
		t.Errorf("child's threads = %+v, want one thread %d with its state", sleeper.Threads, child.Process.Pid)
	}

	stats, err := readStats(t.Context(), "/proc", os.Getpid(), 0)
	if err != nil {
		t.Fatal(err)
	}
	cpus := 0
	entries, _ := os.ReadDir("/sys/devices/system/cpu")
	for _, e := range entries {
		if _, err := strconv.Atoi(strings.TrimPrefix(e.Name(), "cpu")); err == nil && strings.HasPrefix(e.Name(), "cpu") {
			cpus++
		}
	}
	if stats.CPU.OnlineCPUs == 0 || int(stats.CPU.OnlineCPUs) > cpus {
		t.Errorf("online CPUs = %d, the machine has %d", stats.CPU.OnlineCPUs, cpus)
	}
	if stats.CPU.TotalNanos == 0 || stats.CPU.TotalNanos != stats.CPU.UserNanos+stats.CPU.KernelNanos ||
		stats.CPU.SystemNanos < stats.CPU.TotalNanos || stats.PreCPU.SystemNanos > stats.CPU.SystemNanos {
		t.Errorf("CPU = %+v after %+v", stats.CPU, stats.PreCPU)
	}
	if stats.Memory.Usage == 0 || stats.Memory.Limit < stats.Memory.Usage {
		t.Errorf("memory = %+v", stats.Memory)
	}
	if stats.Read.Before(stats.PreRead) {
		t.Errorf("read at %v before %v", stats.Read, stats.PreRead)
	}
}
