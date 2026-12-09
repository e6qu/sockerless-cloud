//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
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
		if err := processListed(p.pid, req); err != nil {
			http.Error(rw, err.Error(), http.StatusGone)
			return
		}
		out := &startedWriter{w: rw}
		err := writeProcessImage(out, req)
		switch {
		case err == nil:
		case out.started:
			// The status and part of the image went out: break the response so
			// the reader cannot take the truncated image for a whole one.
			log.Printf("guestinit: process image of %d: %v", req.PID, err)
			panic(http.ErrAbortHandler)
		case errors.Is(err, os.ErrNotExist):
			http.Error(rw, err.Error(), http.StatusGone)
		default:
			http.Error(rw, err.Error(), http.StatusInternalServerError)
		}
	}
}

// startedWriter answers an image's first bytes with its content type and
// records that it did.
type startedWriter struct {
	w       http.ResponseWriter
	started bool
}

func (s *startedWriter) Write(p []byte) (int, error) {
	if !s.started {
		s.started = true
		s.w.Header().Set("Content-Type", "application/octet-stream")
	}
	return s.w.Write(p)
}

var errProcessGone = errors.New("the process is no longer running")

// processListed reports errProcessGone unless the process still runs the
// command line the caller listed, in the member's tree.
func processListed(root int, req processRead) error {
	tree, err := readProcessTree("/proc", root)
	if err != nil {
		return fmt.Errorf("%w: %v", errProcessGone, err)
	}
	for _, p := range tree {
		if p.PID == req.PID && p.CommandLine == req.CommandLine {
			return nil
		}
	}
	return fmt.Errorf("%w: process %d no longer runs %q", errProcessGone, req.PID, req.CommandLine)
}

// writeProcessImage streams the image a page at a time: the guest's memory
// cannot hold a second copy of a large process.
func writeProcessImage(w io.Writer, req processRead) error {
	if req.Image == "maps" {
		maps, err := os.Open(fmt.Sprintf("/proc/%d/maps", req.PID))
		if err != nil {
			return err
		}
		defer maps.Close()
		_, err = io.Copy(w, maps)
		return err
	}
	return procimage.DumpProcess(w, req.PID)
}
