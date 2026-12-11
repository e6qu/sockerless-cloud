//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The kernel reports CPU times in USER_HZ, which is 100 on every
// architecture the guest kernel is built for.
const clockTicks = 100

const tickNanos = uint64(time.Second / clockTicks)

// procProcess and procThread are the agent API's Process and Thread, which
// this module, built on its own, cannot import.
type procProcess struct {
	PID         int           `json:"pid"`
	PPID        int           `json:"ppid"`
	User        string        `json:"user"`
	CommandLine string        `json:"commandLine"`
	RSSKiB      int64         `json:"rssKiB"`
	VSZKiB      int64         `json:"vszKiB"`
	CPUTime     time.Duration `json:"cpuTime"`
	Elapsed     time.Duration `json:"elapsed"`
	Threads     []procThread  `json:"threads"`

	// A tree's CPU time counts the children each of its processes reaped.
	userTicks   uint64
	systemTicks uint64
}

type procThread struct {
	TID      int           `json:"tid"`
	State    string        `json:"state"`
	CPUTime  time.Duration `json:"cpuTime"`
	Priority int           `json:"priority"`
	Elapsed  time.Duration `json:"elapsed"`
}

type procCPU struct {
	TotalNanos       uint64 `json:"totalNanos"`
	KernelNanos      uint64 `json:"kernelNanos"`
	UserNanos        uint64 `json:"userNanos"`
	SystemNanos      uint64 `json:"systemNanos"`
	OnlineCPUs       uint32 `json:"onlineCpus"`
	Periods          uint64 `json:"periods"`
	ThrottledPeriods uint64 `json:"throttledPeriods"`
	ThrottledNanos   uint64 `json:"throttledNanos"`
}

type procMemory struct {
	Usage    uint64 `json:"usage"`
	MaxUsage uint64 `json:"maxUsage"`
	Limit    uint64 `json:"limit"`
}

type procNetwork struct {
	RxBytes   uint64 `json:"rxBytes"`
	RxPackets uint64 `json:"rxPackets"`
	RxErrors  uint64 `json:"rxErrors"`
	RxDropped uint64 `json:"rxDropped"`
	TxBytes   uint64 `json:"txBytes"`
	TxPackets uint64 `json:"txPackets"`
	TxErrors  uint64 `json:"txErrors"`
	TxDropped uint64 `json:"txDropped"`
}

type procStats struct {
	Read     time.Time              `json:"read"`
	CPU      procCPU                `json:"cpu"`
	PreRead  time.Time              `json:"preRead"`
	PreCPU   procCPU                `json:"preCpu"`
	Memory   procMemory             `json:"memory"`
	Networks map[string]procNetwork `json:"networks"`
}

// statFields is a /proc stat line from its state on: the command name, in
// parentheses, may hold spaces and parentheses of its own.
func statFields(line []byte) (comm string, fields []string, err error) {
	open, end := bytes.IndexByte(line, '('), bytes.LastIndexByte(line, ')')
	if open < 0 || end < open {
		return "", nil, fmt.Errorf("malformed stat line %q", line)
	}
	fields = strings.Fields(string(line[end+1:]))
	// state(3) through rss(24), counted from 1 as proc(5) counts them.
	if len(fields) < 22 {
		return "", nil, fmt.Errorf("stat line has %d fields after its name", len(fields))
	}
	return string(line[open+1 : end]), fields, nil
}

// field returns stat field n as proc(5) numbers it.
func field(fields []string, n int) uint64 {
	v, _ := strconv.ParseUint(fields[n-3], 10, 64)
	return v
}

func signedField(fields []string, n int) int64 {
	v, _ := strconv.ParseInt(fields[n-3], 10, 64)
	return v
}

func uptime(procRoot string) (time.Duration, error) {
	data, err := os.ReadFile(filepath.Join(procRoot, "uptime"))
	if err != nil {
		return 0, err
	}
	first, _, _ := strings.Cut(string(data), " ")
	secs, err := strconv.ParseFloat(first, 64)
	if err != nil {
		return 0, fmt.Errorf("uptime %q: %w", data, err)
	}
	return time.Duration(secs * float64(time.Second)), nil
}

// readProcess reads one process. A process that ended while it was read
// reports os.ErrNotExist.
func readProcess(procRoot string, pid int, up time.Duration) (procProcess, error) {
	dir := filepath.Join(procRoot, strconv.Itoa(pid))
	stat, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return procProcess{}, err
	}
	comm, fields, err := statFields(stat)
	if err != nil {
		return procProcess{}, err
	}
	utime, stime := field(fields, 14), field(fields, 15)
	p := procProcess{
		PID:         pid,
		PPID:        int(field(fields, 4)),
		VSZKiB:      int64(field(fields, 23) / 1024),
		RSSKiB:      int64(field(fields, 24)) * int64(os.Getpagesize()) / 1024,
		CPUTime:     time.Duration((utime + stime) * tickNanos),
		Elapsed:     up - time.Duration(field(fields, 22)*tickNanos),
		userTicks:   utime + field(fields, 16),
		systemTicks: stime + field(fields, 17),
	}
	cmdline, err := os.ReadFile(filepath.Join(dir, "cmdline"))
	if err != nil {
		return procProcess{}, err
	}
	p.CommandLine = strings.TrimSpace(strings.ReplaceAll(string(cmdline), "\x00", " "))
	if p.CommandLine == "" {
		p.CommandLine = "[" + comm + "]"
	}
	if p.User, err = processUser(dir); err != nil {
		return procProcess{}, err
	}
	tasks, err := os.ReadDir(filepath.Join(dir, "task"))
	if err != nil {
		return procProcess{}, err
	}
	for _, task := range tasks {
		tid, err := strconv.Atoi(task.Name())
		if err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, "task", task.Name(), "stat"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return procProcess{}, err
		}
		_, tf, err := statFields(data)
		if err != nil {
			return procProcess{}, err
		}
		p.Threads = append(p.Threads, procThread{
			TID:      tid,
			State:    tf[0],
			CPUTime:  time.Duration((field(tf, 14) + field(tf, 15)) * tickNanos),
			Priority: int(signedField(tf, 18)),
			Elapsed:  up - time.Duration(field(tf, 22)*tickNanos),
		})
	}
	sort.Slice(p.Threads, func(i, j int) bool { return p.Threads[i].TID < p.Threads[j].TID })
	return p, nil
}

// processUser names the process's effective user from the passwd file of
// its own root, or prints the numeric ID where that names none, as ps does.
func processUser(dir string) (string, error) {
	status, err := os.ReadFile(filepath.Join(dir, "status"))
	if err != nil {
		return "", err
	}
	uid := ""
	for line := range strings.SplitSeq(string(status), "\n") {
		if rest, ok := strings.CutPrefix(line, "Uid:"); ok {
			if ids := strings.Fields(rest); len(ids) >= 2 {
				uid = ids[1]
			}
			break
		}
	}
	if uid == "" {
		return "", fmt.Errorf("%s/status names no user", dir)
	}
	passwd, err := os.Open(filepath.Join(dir, "root", "etc", "passwd"))
	if err != nil {
		return uid, nil
	}
	defer func() { _ = passwd.Close() }()
	scanner := bufio.NewScanner(passwd)
	for scanner.Scan() {
		parts := strings.Split(scanner.Text(), ":")
		if len(parts) >= 3 && parts[2] == uid {
			return parts[0], nil
		}
	}
	return uid, nil
}

// readProcessTree reads the process root and every descendant of it.
func readProcessTree(procRoot string, root int) ([]procProcess, error) {
	up, err := uptime(procRoot)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, err
	}
	byPID := map[int]procProcess{}
	children := map[int][]int{}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		p, err := readProcess(procRoot, pid, up)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
			continue
		}
		if err != nil {
			return nil, err
		}
		byPID[pid] = p
		children[p.PPID] = append(children[p.PPID], pid)
	}
	if _, ok := byPID[root]; !ok {
		return nil, fmt.Errorf("process %d has exited", root)
	}
	var tree []procProcess
	queue := []int{root}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		tree = append(tree, byPID[pid])
		queue = append(queue, children[pid]...)
	}
	sort.Slice(tree, func(i, j int) bool { return tree[i].PID < tree[j].PID })
	return tree, nil
}

// readCPU reads the tree's CPU time against the machine's: every CPU's time
// in every state, as /proc/stat's first line sums it.
func readCPU(procRoot string, tree []procProcess) (procCPU, error) {
	var cpu procCPU
	for _, p := range tree {
		cpu.UserNanos += p.userTicks * tickNanos
		cpu.KernelNanos += p.systemTicks * tickNanos
	}
	cpu.TotalNanos = cpu.UserNanos + cpu.KernelNanos
	data, err := os.ReadFile(filepath.Join(procRoot, "stat"))
	if err != nil {
		return cpu, err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		name, rest, _ := strings.Cut(line, " ")
		switch {
		case name == "cpu":
			for _, f := range strings.Fields(rest) {
				v, err := strconv.ParseUint(f, 10, 64)
				if err != nil {
					return cpu, fmt.Errorf("/proc/stat cpu line %q: %w", line, err)
				}
				cpu.SystemNanos += v * tickNanos
			}
		case strings.HasPrefix(name, "cpu"):
			cpu.OnlineCPUs++
		}
	}
	return cpu, nil
}

func memTotal(procRoot string) (uint64, error) {
	data, err := os.ReadFile(filepath.Join(procRoot, "meminfo"))
	if err != nil {
		return 0, err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if rest, ok := strings.CutPrefix(line, "MemTotal:"); ok {
			kib, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(rest), " kB"), 10, 64)
			if err != nil {
				return 0, fmt.Errorf("meminfo %q: %w", line, err)
			}
			return kib * 1024, nil
		}
	}
	return 0, errors.New("meminfo names no MemTotal")
}

// readNetworks reads every interface but the loopback from /proc/net/dev.
func readNetworks(procRoot string) (map[string]procNetwork, error) {
	data, err := os.ReadFile(filepath.Join(procRoot, "net", "dev"))
	if err != nil {
		return nil, err
	}
	out := map[string]procNetwork{}
	for line := range strings.SplitSeq(string(data), "\n") {
		name, rest, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if !ok || name == "lo" {
			continue
		}
		f := strings.Fields(rest)
		if len(f) < 16 {
			continue
		}
		n := make([]uint64, 16)
		for i := range n {
			if n[i], err = strconv.ParseUint(f[i], 10, 64); err != nil {
				return nil, fmt.Errorf("/proc/net/dev line %q: %w", line, err)
			}
		}
		out[name] = procNetwork{
			RxBytes: n[0], RxPackets: n[1], RxErrors: n[2], RxDropped: n[3],
			TxBytes: n[8], TxPackets: n[9], TxErrors: n[10], TxDropped: n[11],
		}
	}
	return out, nil
}

// readStats reads the tree's counters twice, window apart, so a rate is a
// delta over a known span as the engine's own statistics are. The guest runs
// under no CPU quota, so its throttling counters stay zero, and the kernel
// keeps no peak for a set of processes, so MaxUsage stays zero.
func readStats(ctx context.Context, procRoot string, root int, window time.Duration) (procStats, error) {
	sample := func() (time.Time, procCPU, []procProcess, error) {
		tree, err := readProcessTree(procRoot, root)
		if err != nil {
			return time.Time{}, procCPU{}, nil, err
		}
		cpu, err := readCPU(procRoot, tree)
		return time.Now().UTC(), cpu, tree, err
	}
	var stats procStats
	var err error
	if stats.PreRead, stats.PreCPU, _, err = sample(); err != nil {
		return stats, err
	}
	timer := time.NewTimer(window)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return stats, ctx.Err()
	case <-timer.C:
	}
	var tree []procProcess
	if stats.Read, stats.CPU, tree, err = sample(); err != nil {
		return stats, err
	}
	for _, p := range tree {
		stats.Memory.Usage += uint64(p.RSSKiB) * 1024
	}
	if stats.Memory.Limit, err = memTotal(procRoot); err != nil {
		return stats, err
	}
	stats.Networks, err = readNetworks(procRoot)
	return stats, err
}

// oomKills is how many processes the kernel's out-of-memory killer has
// ended since boot.
func oomKills(procRoot string) uint64 {
	data, err := os.ReadFile(filepath.Join(procRoot, "vmstat"))
	if err != nil {
		return 0
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if rest, ok := strings.CutPrefix(line, "oom_kill "); ok {
			n, _ := strconv.ParseUint(strings.TrimSpace(rest), 10, 64)
			return n
		}
	}
	return 0
}
