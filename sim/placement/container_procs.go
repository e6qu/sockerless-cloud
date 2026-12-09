package placement

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/sidecar"
)

// ReadProcess reads the process where the simulator shares the engine's
// kernel: the engine's table reports host PIDs, the host's /proc confirms one
// still runs the command line listed, its NSpid line names it inside the
// container, and the sidecar reads it from there. The simulator's own host
// cannot read another identity's /proc, and a core needs permission to trace.
func (c containerHandle) ReadProcess(ctx context.Context, proc Process, image ProcessImage) ([]byte, error) {
	if image != ProcessMappings && image != ProcessCore {
		return nil, fmt.Errorf("read %q of a process: only maps and core can be read", image)
	}
	if !hostProcessRuns(proc) {
		return nil, fmt.Errorf("%w: the host's /proc holds no process %d running %q", ErrProcessUnreadable, proc.PID, proc.CommandLine)
	}
	pid, err := sidecar.NamespacePID(proc.PID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrProcessUnreadable, err)
	}
	return sidecar.ReadProcess(ctx, c.ContainerID, pid, string(image))
}

// hostProcessRuns compares the command line the kernel records with the one
// the engine reported, so a reused PID, or one naming an unrelated process on
// a host that is not the engine's, never reads another process.
func hostProcessRuns(proc Process) bool {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", proc.PID))
	if err != nil {
		return false
	}
	kernel := strings.Join(strings.FieldsFunc(string(raw), func(r rune) bool { return r == 0 }), " ")
	return strings.TrimSpace(kernel) == strings.TrimSpace(proc.CommandLine)
}

// Processes merges three of the engine's `ps` projections of the container:
// the default one, whose trailing command column keeps the command line's
// spaces, an all-numeric one with the memory and timing columns, and the
// thread rows.
func (c containerHandle) Processes(ctx context.Context) ([]Process, error) {
	titles, rows, err := containerTop(ctx, c.ContainerID)
	if err != nil {
		return nil, err
	}
	byPID := map[int]*Process{}
	for _, row := range rows {
		pid := int(topInt(titles, row, "PID"))
		if pid == 0 {
			continue
		}
		byPID[pid] = &Process{
			PID:         pid,
			PPID:        int(topInt(titles, row, "PPID")),
			User:        topColumn(titles, row, "UID", "USER"),
			CommandLine: topColumn(titles, row, "CMD", "COMMAND"),
		}
	}
	titles, rows, err = containerTop(ctx, c.ContainerID, "-eo", "pid,rss,vsz,etimes,time,user")
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		proc, ok := byPID[int(topInt(titles, row, "PID"))]
		if !ok {
			continue
		}
		proc.RSSKiB = topInt(titles, row, "RSS")
		proc.VSZKiB = topInt(titles, row, "VSZ")
		proc.Elapsed = time.Duration(topInt(titles, row, "ELAPSED")) * time.Second
		if proc.CPUTime, err = psTime(topColumn(titles, row, "TIME")); err != nil {
			return nil, err
		}
		if proc.User == "" {
			proc.User = topColumn(titles, row, "USER", "UID")
		}
	}
	titles, rows, err = containerTop(ctx, c.ContainerID, "-eLo", "pid,tid,stat,time,pri,etimes")
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		proc, ok := byPID[int(topInt(titles, row, "PID"))]
		tid := int(topInt(titles, row, "TID", "LWP", "SPID"))
		if !ok || tid == 0 {
			continue
		}
		cpu, err := psTime(topColumn(titles, row, "TIME"))
		if err != nil {
			return nil, err
		}
		proc.Threads = append(proc.Threads, Thread{
			TID:      tid,
			State:    topColumn(titles, row, "STAT", "S"),
			CPUTime:  cpu,
			Priority: int(topInt(titles, row, "PRI")),
			Elapsed:  time.Duration(topInt(titles, row, "ELAPSED")) * time.Second,
		})
	}
	out := make([]Process, 0, len(byPID))
	for _, proc := range byPID {
		sort.Slice(proc.Threads, func(i, j int) bool { return proc.Threads[i].TID < proc.Threads[j].TID })
		out = append(out, *proc)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PID < out[j].PID })
	return out, nil
}

func containerTop(ctx context.Context, containerID string, args ...string) ([]string, [][]string, error) {
	cli := sim.DockerClient()
	if err := sim.RequireContainerRuntime("reading a container's processes"); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := cli.ContainerTop(ctx, containerID, client.ContainerTopOptions{Arguments: args})
	if err != nil {
		return nil, nil, fmt.Errorf("read the processes of container %s: %w", containerID, err)
	}
	return res.Titles, res.Processes, nil
}

// Engines spell the same column differently (`UID` and `USER`, `CMD` and
// `COMMAND`), so a caller names every spelling it accepts.
func topColumn(titles, row []string, names ...string) string {
	for _, name := range names {
		for i, title := range titles {
			if strings.EqualFold(title, name) && i < len(row) {
				return strings.TrimSpace(row[i])
			}
		}
	}
	return ""
}

func topInt(titles, row []string, names ...string) int64 {
	v, _ := strconv.ParseInt(topColumn(titles, row, names...), 10, 64)
	return v
}

// psTime reads ps's TIME column, `[DD-]HH:MM:SS`.
func psTime(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	var days int64
	if d, rest, ok := strings.Cut(s, "-"); ok {
		v, err := strconv.ParseInt(d, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("ps time %q: %w", s, err)
		}
		days, s = v, rest
	}
	var total int64
	for part := range strings.SplitSeq(s, ":") {
		v, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("ps time %q: %w", s, err)
		}
		total = total*60 + v
	}
	return time.Duration(days*86400+total) * time.Second, nil
}

func (c containerHandle) Stats(ctx context.Context) (Stats, error) {
	cli := sim.DockerClient()
	if err := sim.RequireContainerRuntime("reading a container's statistics"); err != nil {
		return Stats{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := cli.ContainerStats(ctx, c.ContainerID, client.ContainerStatsOptions{IncludePreviousSample: true})
	if err != nil {
		return Stats{}, fmt.Errorf("read the statistics of container %s: %w", c.ContainerID, err)
	}
	defer func() { _ = res.Body.Close() }()
	var engine container.StatsResponse
	if err := json.NewDecoder(res.Body).Decode(&engine); err != nil {
		return Stats{}, fmt.Errorf("read the statistics of container %s: %w", c.ContainerID, err)
	}
	stats := Stats{
		Read:    engine.Read,
		CPU:     engineCPU(engine.CPUStats),
		PreRead: engine.PreRead,
		PreCPU:  engineCPU(engine.PreCPUStats),
		Memory: MemoryStats{
			Usage:    engine.MemoryStats.Usage,
			MaxUsage: engine.MemoryStats.MaxUsage,
			Limit:    engine.MemoryStats.Limit,
		},
		Networks: map[string]NetworkStats{},
	}
	for name, n := range engine.Networks {
		stats.Networks[name] = NetworkStats{
			RxBytes: n.RxBytes, RxPackets: n.RxPackets, RxErrors: n.RxErrors, RxDropped: n.RxDropped,
			TxBytes: n.TxBytes, TxPackets: n.TxPackets, TxErrors: n.TxErrors, TxDropped: n.TxDropped,
		}
	}
	return stats, nil
}

func engineCPU(cpu container.CPUStats) CPUStats {
	return CPUStats{
		TotalNanos:       cpu.CPUUsage.TotalUsage,
		KernelNanos:      cpu.CPUUsage.UsageInKernelmode,
		UserNanos:        cpu.CPUUsage.UsageInUsermode,
		PerCPUNanos:      cpu.CPUUsage.PercpuUsage,
		SystemNanos:      cpu.SystemUsage,
		OnlineCPUs:       cpu.OnlineCPUs,
		Periods:          cpu.ThrottlingData.Periods,
		ThrottledPeriods: cpu.ThrottlingData.ThrottledPeriods,
		ThrottledNanos:   cpu.ThrottlingData.ThrottledTime,
	}
}
