//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/e6qu/sockerless-cloud/sim/procimage"
)

// processRead is the agent API's ProcessRead, which this module, built on its
// own, cannot import.
type processRead struct {
	Process     string `json:"process"`
	PID         int    `json:"pid"`
	CommandLine string `json:"commandLine"`
	Image       string `json:"image"`
}

// serveProcessImage reads the mapping table or a core of a process in a
// member's tree. guestinit is the guest's platform helper: it runs as root in
// the guest's one pid namespace, so it may trace every workload process.
func serveProcessImage(group *members) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		var req processRead
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
			http.Error(rw, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Image != "maps" && req.Image != "core" {
			http.Error(rw, fmt.Sprintf("read %q of a process: only maps and core can be read", req.Image), http.StatusBadRequest)
			return
		}
		p, ok := group.process(req.Process)
		if !ok {
			http.Error(rw, fmt.Sprintf("no member %q", req.Process), http.StatusNotFound)
			return
		}
		image, err := readProcessImage(p.pid, req)
		switch {
		case errors.Is(err, errProcessGone), errors.Is(err, os.ErrNotExist):
			http.Error(rw, err.Error(), http.StatusGone)
			return
		case err != nil:
			http.Error(rw, err.Error(), http.StatusInternalServerError)
			return
		}
		rw.Header().Set("Content-Type", "application/octet-stream")
		_, _ = rw.Write(image)
	}
}

var errProcessGone = errors.New("the process is no longer running")

// readProcessImage reads the whole image before answering: an error after the
// first byte leaves a truncated core the caller cannot tell from a complete
// one.
func readProcessImage(root int, req processRead) ([]byte, error) {
	tree, err := readProcessTree("/proc", root)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errProcessGone, err)
	}
	listed := false
	for _, p := range tree {
		if p.PID == req.PID && p.CommandLine == req.CommandLine {
			listed = true
			break
		}
	}
	if !listed {
		return nil, fmt.Errorf("%w: process %d no longer runs %q", errProcessGone, req.PID, req.CommandLine)
	}
	if req.Image == "maps" {
		return os.ReadFile(fmt.Sprintf("/proc/%d/maps", req.PID))
	}
	var core bytes.Buffer
	if err := procimage.DumpProcess(&core, req.PID); err != nil {
		return nil, err
	}
	return core.Bytes(), nil
}
