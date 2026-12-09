package main

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/placement"
)

// A container-image App Service site runs as a real workload, so the site
// instance is the running workload and its process list is the table its
// placement backend reads: the engine's `ps` projections of a container, or
// the guest kernel's accounts of a microVM's process tree. The
// WebSiteInstanceStatus `containers` member carries the backend's statistics.
// A stopped site has no instances and no processes, as on Azure. ProcessInfo
// members the backend does not report are omitted rather than invented.

// The second result is false when the site has no running workload.
func webSiteInstanceContainer(site Site) (placement.Handle, bool) {
	_, handle := azfInstanceFor(site.Name).running()
	if handle == nil {
		return nil, false
	}
	select {
	case <-handle.Exited():
		return nil, false
	default:
		return handle, true
	}
}

// webProcessTable is the running instance's process table, as its backend
// reads it.
func webProcessTable(ctx context.Context, instance placement.Handle) ([]placement.Process, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return instance.Processes(ctx)
}

func webInstanceStats(ctx context.Context, instance placement.Handle) (placement.Stats, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return instance.Stats(ctx)
}

// webTimeSpan spells a duration as .NET's TimeSpan does, `[d.]hh:mm:ss.fffffff`,
// the form ProcessInfo's times take.
func webTimeSpan(d time.Duration) string {
	ticks := d.Nanoseconds() / 100
	days := ticks / (864_000_000_000)
	ticks %= 864_000_000_000
	out := fmt.Sprintf("%02d:%02d:%02d.%07d", ticks/36_000_000_000, ticks/600_000_000%60, ticks/10_000_000%60, ticks%10_000_000)
	if days > 0 {
		out = fmt.Sprintf("%d.%s", days, out)
	}
	return out
}

func webProcessResourceID(base string, instanceID string, pid int) string {
	if instanceID != "" {
		return fmt.Sprintf("%s/instances/%s/processes/%d", base, instanceID, pid)
	}
	return fmt.Sprintf("%s/processes/%d", base, pid)
}

// webProcessDoc renders one ProcessInfo with only the members the engine's
// process table reports.
func webProcessDoc(base, instanceID string, proc placement.Process, procs []placement.Process, readAt time.Time) map[string]any {
	href := webProcessResourceID(base, instanceID, proc.PID)
	props := map[string]any{
		"identifier":   proc.PID,
		"href":         href,
		"command_line": proc.CommandLine,
		"user_name":    proc.User,
		"is_scm_site":  false,
		"is_webjob":    false,
		"time_stamp":   readAt.UTC().Format(time.RFC3339),
	}
	if name := webProcessFileName(proc.CommandLine); name != "" {
		props["file_name"] = name
	}
	if proc.PPID != 0 {
		props["parent"] = webProcessResourceID(base, instanceID, proc.PPID)
	}
	var children []string
	for _, other := range procs {
		if other.PPID == proc.PID && other.PID != proc.PID {
			children = append(children, webProcessResourceID(base, instanceID, other.PID))
		}
	}
	if children != nil {
		props["children"] = children
	}
	if len(proc.Threads) > 0 {
		props["thread_count"] = len(proc.Threads)
	}
	if proc.RSSKiB > 0 {
		props["working_set"] = proc.RSSKiB * 1024
	}
	if proc.VSZKiB > 0 {
		props["virtual_memory"] = proc.VSZKiB * 1024
	}
	props["total_cpu_time"] = webTimeSpan(proc.CPUTime)
	props["start_time"] = readAt.Add(-proc.Elapsed).UTC().Format(time.RFC3339)
	return map[string]any{
		"id":         href,
		"name":       strconv.Itoa(proc.PID),
		"type":       "Microsoft.Web/sites/processes",
		"properties": props,
	}
}

// webProcessFileName is the first token of the command line.
func webProcessFileName(commandLine string) string {
	fields := strings.Fields(commandLine)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func webThreadDoc(base, instanceID string, pid int, thread placement.Thread, readAt time.Time) map[string]any {
	processHref := webProcessResourceID(base, instanceID, pid)
	href := fmt.Sprintf("%s/threads/%d", processHref, thread.TID)
	props := map[string]any{
		"identifier":           thread.TID,
		"href":                 href,
		"process":              processHref,
		"state":                thread.State,
		"start_time":           readAt.Add(-thread.Elapsed).UTC().Format(time.RFC3339),
		"total_processor_time": webTimeSpan(thread.CPUTime),
	}
	if thread.Priority != 0 {
		props["current_priority"] = thread.Priority
	}
	return map[string]any{
		"id":         href,
		"name":       strconv.Itoa(thread.TID),
		"type":       "Microsoft.Web/sites/processes/threads",
		"properties": props,
	}
}

func webContainerInfoDoc(containerID string, stats placement.Stats) map[string]any {
	info := map[string]any{
		"id":               containerID,
		"name":             containerID,
		"currentTimeStamp": stats.Read.UTC().Format(time.RFC3339),
		"currentCpuStats":  webCPUStatsDoc(stats.CPU),
		"memoryStats": map[string]any{
			"usage":    stats.Memory.Usage,
			"maxUsage": stats.Memory.MaxUsage,
			"limit":    stats.Memory.Limit,
		},
	}
	if !stats.PreRead.IsZero() {
		info["previousTimeStamp"] = stats.PreRead.UTC().Format(time.RFC3339)
		info["previousCpuStats"] = webCPUStatsDoc(stats.PreCPU)
	}
	if eth0, ok := stats.Networks["eth0"]; ok {
		info["eth0"] = map[string]any{
			"rxBytes":   eth0.RxBytes,
			"rxPackets": eth0.RxPackets,
			"rxErrors":  eth0.RxErrors,
			"rxDropped": eth0.RxDropped,
			"txBytes":   eth0.TxBytes,
			"txPackets": eth0.TxPackets,
			"txErrors":  eth0.TxErrors,
			"txDropped": eth0.TxDropped,
		}
	}
	return info
}

func webCPUStatsDoc(cpu placement.CPUStats) map[string]any {
	usage := map[string]any{
		"totalUsage":      cpu.TotalNanos,
		"kernelModeUsage": cpu.KernelNanos,
		"userModeUsage":   cpu.UserNanos,
	}
	if len(cpu.PerCPUNanos) > 0 {
		usage["perCpuUsage"] = cpu.PerCPUNanos
	}
	return map[string]any{
		"cpuUsage":       usage,
		"systemCpuUsage": cpu.SystemNanos,
		"onlineCpuCount": cpu.OnlineCPUs,
		"throttlingData": map[string]any{
			"periods":          cpu.Periods,
			"throttledPeriods": cpu.ThrottledPeriods,
			"throttledTime":    cpu.ThrottledNanos,
		},
	}
}

// The URL members Azure fills with Kudu links (statusUrl, consoleUrl,
// detectorUrl, healthCheckUrl) are absent: the simulator serves no Kudu
// status, console or detector endpoint for them to name.
func webInstanceDoc(base, instanceID string, running bool, containers map[string]any) map[string]any {
	state := "STOPPED"
	if running {
		state = "READY"
	}
	props := map[string]any{"state": state}
	if containers != nil {
		props["containers"] = containers
	}
	return map[string]any{
		"id":         base + "/instances/" + instanceID,
		"name":       instanceID,
		"type":       "Microsoft.Web/sites/instances",
		"properties": props,
	}
}

// Answering an empty collection would claim the site has no processes when
// the truth is unknown.
func webEngineFailure(w http.ResponseWriter, err error) {
	AzureError(w, "InternalServerError",
		"Could not read the site instance from the container engine: "+err.Error(),
		http.StatusInternalServerError)
}

func registerWebProcesses(both func(string, string, http.HandlerFunc)) {
	both("GET", "/instances", func(w http.ResponseWriter, r *http.Request) {
		if webMissing(w, r) {
			return
		}
		site, _ := webResource(r)
		base := webResourceID(r)
		values := []map[string]any{}
		if instance, ok := webSiteInstanceContainer(site); ok {
			values = append(values, webInstanceDoc(base, instance.ID(), true, nil))
		}
		sim.WriteJSON(w, http.StatusOK, map[string]any{"value": values})
	})

	both("GET", "/instances/{instanceId}", func(w http.ResponseWriter, r *http.Request) {
		instance, ok := webRequireInstance(w, r)
		if !ok {
			return
		}
		containerID := instance.ID()
		stats, err := webInstanceStats(r.Context(), instance)
		if err != nil {
			webEngineFailure(w, err)
			return
		}
		sim.WriteJSON(w, http.StatusOK, webInstanceDoc(webResourceID(r), containerID, true,
			map[string]any{containerID: webContainerInfoDoc(containerID, stats)}))
	})

	both("GET", "/processes", webListProcesses)
	both("GET", "/instances/{instanceId}/processes", webListProcesses)

	both("GET", "/processes/{processId}", webGetProcess)
	both("GET", "/instances/{instanceId}/processes/{processId}", webGetProcess)

	both("GET", "/processes/{processId}/threads", webListProcessThreads)
	both("GET", "/instances/{instanceId}/processes/{processId}/threads", webListProcessThreads)

	both("DELETE", "/processes/{processId}", webDeleteProcess)
	both("DELETE", "/instances/{instanceId}/processes/{processId}", webDeleteProcess)

	both("GET", "/processes/{processId}/modules", webListProcessModules)
	both("GET", "/instances/{instanceId}/processes/{processId}/modules", webListProcessModules)
	both("GET", "/processes/{processId}/modules/{baseAddress}", webGetProcessModule)
	both("GET", "/instances/{instanceId}/processes/{processId}/modules/{baseAddress}", webGetProcessModule)
}

// webRequireInstance writes the ARM 404 when either the site or the instance
// the request addresses is not there.
func webRequireInstance(w http.ResponseWriter, r *http.Request) (placement.Handle, bool) {
	instance, running, ok := webResolveInstance(w, r)
	if !ok {
		return nil, false
	}
	if !running {
		webInstanceNotFound(w, r)
		return nil, false
	}
	return instance, true
}

// The second result is false when the site has no running container or the
// request names an instance that is not the running one; the third is false
// only when the site does not exist, and the ARM 404 is already written.
func webResolveInstance(w http.ResponseWriter, r *http.Request) (placement.Handle, bool, bool) {
	if webMissing(w, r) {
		return nil, false, false
	}
	site, _ := webResource(r)
	instance, running := webSiteInstanceContainer(site)
	if requested := sim.PathParam(r, "instanceId"); requested != "" && (!running || requested != instance.ID()) {
		return nil, false, true
	}
	return instance, running, true
}

func webInstanceNotFound(w http.ResponseWriter, r *http.Request) {
	AzureErrorf(w, "ResourceNotFound", http.StatusNotFound,
		"The Resource 'Microsoft.Web/sites/%s/instances/%s' was not found.",
		sim.PathParam(r, "siteName"), sim.PathParam(r, "instanceId"))
}

// A stopped site answers an empty process table, not an error.
func webSiteProcesses(w http.ResponseWriter, r *http.Request) (placement.Handle, []placement.Process, bool) {
	instance, running, ok := webResolveInstance(w, r)
	if !ok {
		return nil, nil, false
	}
	if !running {
		return nil, nil, true
	}
	procs, err := webProcessTable(r.Context(), instance)
	if err != nil {
		webEngineFailure(w, err)
		return nil, nil, false
	}
	return instance, procs, true
}

// webInstanceSegment is "" for the site-scoped spelling, so the resource IDs a
// response carries match the path the client called.
func webInstanceSegment(r *http.Request) string { return sim.PathParam(r, "instanceId") }

func webListProcesses(w http.ResponseWriter, r *http.Request) {
	instance, procs, ok := webSiteProcesses(w, r)
	if !ok {
		return
	}
	if instance == nil && webInstanceSegment(r) != "" {
		webInstanceNotFound(w, r)
		return
	}
	base := webResourceID(r)
	instanceID := webInstanceSegment(r)
	readAt := time.Now()
	values := make([]map[string]any, 0, len(procs))
	for _, proc := range procs {
		values = append(values, webProcessDoc(base, instanceID, proc, procs, readAt))
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"value": values})
}

func webGetProcess(w http.ResponseWriter, r *http.Request) {
	instance, procs, ok := webSiteProcesses(w, r)
	if !ok {
		return
	}
	if instance == nil && webInstanceSegment(r) != "" {
		webInstanceNotFound(w, r)
		return
	}
	pid, err := strconv.Atoi(sim.PathParam(r, "processId"))
	if err != nil {
		AzureError(w, "BadRequest", "The process identifier must be a number.", http.StatusBadRequest)
		return
	}
	for _, proc := range procs {
		if proc.PID != pid {
			continue
		}
		sim.WriteJSON(w, http.StatusOK,
			webProcessDoc(webResourceID(r), webInstanceSegment(r), proc, procs, time.Now()))
		return
	}
	webProcessNotFound(w, r, pid)
}

func webListProcessThreads(w http.ResponseWriter, r *http.Request) {
	instance, procs, ok := webSiteProcesses(w, r)
	if !ok {
		return
	}
	if instance == nil && webInstanceSegment(r) != "" {
		webInstanceNotFound(w, r)
		return
	}
	pid, err := strconv.Atoi(sim.PathParam(r, "processId"))
	if err != nil {
		AzureError(w, "BadRequest", "The process identifier must be a number.", http.StatusBadRequest)
		return
	}
	i := slices.IndexFunc(procs, func(p placement.Process) bool { return p.PID == pid })
	if i < 0 {
		webProcessNotFound(w, r, pid)
		return
	}
	base := webResourceID(r)
	instanceID := webInstanceSegment(r)
	readAt := time.Now()
	values := make([]map[string]any, 0, len(procs[i].Threads))
	for _, thread := range procs[i].Threads {
		values = append(values, webThreadDoc(base, instanceID, pid, thread, readAt))
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"value": values})
}

func webProcessNotFound(w http.ResponseWriter, r *http.Request, pid int) {
	AzureErrorf(w, "ResourceNotFound", http.StatusNotFound,
		"The Resource 'Microsoft.Web/sites/%s/processes/%d' was not found.",
		sim.PathParam(r, "siteName"), pid)
}

func webDeleteProcess(w http.ResponseWriter, r *http.Request) {
	instance, procs, ok := webSiteProcesses(w, r)
	if !ok {
		return
	}
	if instance == nil {
		webInstanceNotFound(w, r)
		return
	}
	pid, err := strconv.Atoi(sim.PathParam(r, "processId"))
	if err != nil {
		AzureError(w, "BadRequest", "The process identifier must be a number.", http.StatusBadRequest)
		return
	}
	found := false
	for _, proc := range procs {
		if proc.PID == pid {
			found = true
			break
		}
	}
	if !found {
		webProcessNotFound(w, r, pid)
		return
	}
	if err := webKillContainerProcess(instance, pid); err != nil {
		webEngineFailure(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// No backend kills a single process, so run kill in the workload, as an
// operator would.
func webKillContainerProcess(instance placement.Handle, pid int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := instance.Exec(ctx, []string{"kill", "-TERM", strconv.Itoa(pid)})
	return err
}

func webListProcessModules(w http.ResponseWriter, r *http.Request) {
	proc, instance, ok := webResolveProcess(w, r)
	if !ok {
		return
	}
	modules, readable, err := webProcessModules(r.Context(), instance.ID(), proc)
	if !readable {
		webProcessModulesUnreadable(w, "WebApps_ListProcessModules")
		return
	}
	if err != nil {
		AzureErrorf(w, "InternalServerError", http.StatusInternalServerError,
			"WebApps_ListProcessModules: read the process's mapping table: %v", err)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"value": webProcessModuleDocs(webResourceID(r), webInstanceSegment(r), proc, modules),
	})
}

func webGetProcessModule(w http.ResponseWriter, r *http.Request) {
	proc, instance, ok := webResolveProcess(w, r)
	if !ok {
		return
	}
	modules, readable, err := webProcessModules(r.Context(), instance.ID(), proc)
	if !readable {
		webProcessModulesUnreadable(w, "WebApps_GetProcessModule")
		return
	}
	if err != nil {
		AzureErrorf(w, "InternalServerError", http.StatusInternalServerError,
			"WebApps_GetProcessModule: read the process's mapping table: %v", err)
		return
	}
	wanted := sim.PathParam(r, "baseAddress")
	for _, entry := range webProcessModuleDocs(webResourceID(r), webInstanceSegment(r), proc, modules) {
		module, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		props, _ := module["properties"].(map[string]any)
		if props != nil && props["base_address"] == wanted {
			sim.WriteJSON(w, http.StatusOK, module)
			return
		}
	}
	AzureError(w, "NotFound",
		fmt.Sprintf("No module is mapped at %q in this process.", wanted), http.StatusNotFound)
}

func webResolveProcess(w http.ResponseWriter, r *http.Request) (placement.Process, placement.Handle, bool) {
	instance, procs, ok := webSiteProcesses(w, r)
	if !ok {
		return placement.Process{}, nil, false
	}
	if instance == nil {
		webInstanceNotFound(w, r)
		return placement.Process{}, nil, false
	}
	pid, err := strconv.Atoi(sim.PathParam(r, "processId"))
	if err != nil {
		AzureError(w, "BadRequest", "The process identifier must be a number.", http.StatusBadRequest)
		return placement.Process{}, nil, false
	}
	for _, proc := range procs {
		if proc.PID == pid {
			return proc, instance, true
		}
	}
	webProcessNotFound(w, r, pid)
	return placement.Process{}, nil, false
}

func webProcessModuleDocs(base, instanceID string, proc placement.Process, modules []webProcModule) []any {
	docs := make([]any, 0, len(modules))
	for _, module := range modules {
		address := webProcModuleAddress(module.BaseAddress)
		name := module.Path[strings.LastIndex(module.Path, "/")+1:]
		docs = append(docs, map[string]any{
			"id":   webProcessResourceID(base, instanceID, proc.PID) + "/modules/" + address,
			"name": name,
			"type": "Microsoft.Web/sites/processes/modules",
			"properties": map[string]any{
				"base_address":       address,
				"file_name":          name,
				"file_path":          module.Path,
				"href":               webProcessResourceID(base, instanceID, proc.PID) + "/modules/" + address,
				"module_memory_size": module.Size,
			},
		})
	}
	return docs
}

// The engine reports processes in its own host's PID namespace, so /proc holds
// them only where the simulator shares that kernel; an engine in a virtual
// machine, as on every macOS host, leaves no mapping table to read.
func webProcessModulesUnreadable(w http.ResponseWriter, operation string) {
	AzureErrorf(w, "NotImplemented", http.StatusNotImplemented,
		"%s is not implemented by the simulator: a process's loaded modules and "+
			"their base addresses are read from its own /proc/<pid>/maps, and this "+
			"host does not share a kernel with the container engine, so the site's "+
			"processes are not in its /proc.", operation)
}
