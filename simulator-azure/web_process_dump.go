package main

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim/placement"
)

// webGetProcessDump answers WebApps_GetProcessDump and its three siblings.
// The core carries no register set: reading one stops the process, and a
// dump of a running site must not.
func webGetProcessDump(w http.ResponseWriter, r *http.Request) {
	proc, instance, ok := webResolveProcess(w, r)
	if !ok {
		return
	}
	// Write nothing before the core is known to be producible: an error after
	// the first byte leaves a truncated core the caller cannot tell from a
	// complete one.
	core, err := instance.ReadProcess(r.Context(), proc, placement.ProcessCore)
	if !webProcessReadable(w, r, proc, err, webProcessDumpOperation(r), "a process dump is the memory image of the process, read from its own /proc/<pid>/mem") {
		return
	}
	if err != nil {
		AzureErrorf(w, "InternalServerError", http.StatusInternalServerError,
			"%s: read the process's memory image: %v", webProcessDumpOperation(r), err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition",
		fmt.Sprintf("attachment; filename=%q", fmt.Sprintf("dump-%d.core", proc.PID)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(core)
}

// webProcessReadable answers a read the placement backend refused: a process
// that exited since the listing is not found, and one the backend cannot
// reach is not served. It returns false once it has answered.
func webProcessReadable(w http.ResponseWriter, r *http.Request, proc placement.Process, err error, operation, what string) bool {
	switch {
	case errors.Is(err, placement.ErrProcessGone):
		webProcessNotFound(w, r, proc.PID)
		return false
	case errors.Is(err, placement.ErrProcessUnreadable):
		AzureErrorf(w, "NotImplemented", http.StatusNotImplemented,
			"%s is not implemented by the simulator: %s, and this host does not "+
				"share a kernel with the container engine, so the site's processes "+
				"are not in its /proc.", operation, what)
		return false
	}
	return true
}

func webProcessDumpOperation(r *http.Request) string {
	name := "WebApps_GetProcessDump"
	if webInstanceSegment(r) != "" {
		name = "WebApps_GetInstanceProcessDump"
	}
	if strings.Contains(r.URL.Path, "/slots/") {
		name += "Slot"
	}
	return name
}
