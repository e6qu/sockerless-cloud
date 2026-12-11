//go:build linux

package main

import (
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A member's program resolves on PATH inside the member's own root, where the
// kernel will find it once the process has entered that root, never on the
// guest's.
func TestLookPathResolvesInsideTheRoot(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"bin", "usr/local/bin"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "usr/local/bin/serve"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin/notes"), []byte("text"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := "/usr/local/bin:/bin"
	if got, err := lookPath("serve", path, root); err != nil || got != "/usr/local/bin/serve" {
		t.Fatalf("lookPath(serve) = %q, %v", got, err)
	}
	if got, err := lookPath("/usr/local/bin/serve", path, root); err != nil || got != "/usr/local/bin/serve" {
		t.Fatalf("lookPath(absolute) = %q, %v", got, err)
	}
	if _, err := lookPath("notes", path, root); err == nil {
		t.Fatal("a file without the execute bit resolved")
	}
	if _, err := lookPath("sh", path, root); err == nil {
		t.Fatal("the guest's own /bin/sh resolved inside a root that has none")
	}
	// Alpine's nc is /usr/bin/nc -> /bin/busybox: an absolute link that
	// resolves inside the root, never against the guest's own filesystem.
	if err := os.WriteFile(filepath.Join(root, "bin/busybox"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/bin/busybox", filepath.Join(root, "usr/local/bin/nc")); err != nil {
		t.Fatal(err)
	}
	if got, err := lookPath("nc", path, root); err != nil || got != "/usr/local/bin/nc" {
		t.Fatalf("lookPath(nc) = %q, %v", got, err)
	}
	if err := os.Symlink("/bin/absent", filepath.Join(root, "bin/dangling")); err != nil {
		t.Fatal(err)
	}
	if _, err := lookPath("dangling", path, root); err == nil {
		t.Fatal("a link to nothing resolved")
	}
	if err := os.Symlink("../local/bin/nc", filepath.Join(root, "bin/relnc")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "usr/bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../local/bin/nc", filepath.Join(root, "usr/bin/relnc")); err != nil {
		t.Fatal(err)
	}
	if got, err := lookPath("/usr/bin/relnc", path, root); err != nil || got != "/usr/bin/relnc" {
		t.Fatalf("lookPath(relative link) = %q, %v", got, err)
	}
}

func TestUeventNamesTheDevice(t *testing.T) {
	message := []byte("change@/devices/virtio-mmio-cmdline/virtio-mmio.1/virtio1/block/vdb\x00ACTION=change\x00DEVNAME=vdb\x00SUBSYSTEM=block\x00")
	if !ueventNames(message, "vdb") {
		t.Fatal("the event names vdb")
	}
	if ueventNames(message, "vdc") {
		t.Fatal("the event does not name vdc")
	}
}

// A process's exit ends its tree: a child it left behind holding its output
// would otherwise keep the process from being reported as exited.
func TestProcessExitEndsTheChildrenItLeftBehind(t *testing.T) {
	children := make(chan os.Signal, 1)
	signal.Notify(children, syscall.SIGCHLD)
	defer signal.Stop(children)
	go exits.reap(children)
	p := newProcess("", "", processSpec{Command: []string{"sh", "-c", "sleep 60 & echo started; exit 3"}}, newLogBook())
	if err := p.start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the process is not reported as exited while its orphan holds its output")
	}
	if p.result.code != 3 {
		t.Fatalf("exit code %d, want 3", p.result.code)
	}
}

// A stop delivers SIGTERM only to a process that catches it, as the kernel
// does for a namespace's PID 1: a trap exits on it, and a process with none
// runs until the SIGKILL the grace ends in.
func TestStopSignalsAsANamespaceInit(t *testing.T) {
	children := make(chan os.Signal, 1)
	signal.Notify(children, syscall.SIGCHLD)
	defer signal.Stop(children)
	go exits.reap(children)
	stopped := func(script string) exitResult {
		logs := newLogBook()
		_, lines, stopFollowing := logs.follow()
		defer stopFollowing()
		p := newProcess("", "", processSpec{Command: []string{"sh", "-c", script}, StopGrace: 500 * time.Millisecond}, logs)
		if err := p.start(); err != nil {
			t.Fatal(err)
		}
		// The trap is installed before the shell reports ready.
		for ready := false; !ready; {
			select {
			case line := <-lines:
				ready = line.Text == "ready"
			case <-time.After(10 * time.Second):
				t.Fatalf("%q never reported ready", script)
			}
		}
		p.stop()
		return p.wait()
	}
	if got := stopped(`trap 'exit 143' TERM; echo ready; while :; do sleep 0.1; done`); got.code != 143 {
		t.Fatalf("a process that traps SIGTERM exited %d, want 143", got.code)
	}
	if got := stopped(`echo ready; exec sleep 60`); got.code != 137 {
		t.Fatalf("a process with no SIGTERM handler exited %d, want 137 from the SIGKILL", got.code)
	}
}

// A kill sends SIGKILL at once: a process that would exit cleanly on SIGTERM
// ends with 137, long before its grace has passed.
func TestKillEndsTheProcessWithoutItsGrace(t *testing.T) {
	children := make(chan os.Signal, 1)
	signal.Notify(children, syscall.SIGCHLD)
	defer signal.Stop(children)
	go exits.reap(children)
	logs := newLogBook()
	_, lines, stopFollowing := logs.follow()
	defer stopFollowing()
	p := newProcess("", "", processSpec{Command: []string{"sh", "-c", `trap 'exit 143' TERM; echo ready; while :; do sleep 0.1; done`}, StopGrace: time.Hour}, logs)
	if err := p.start(); err != nil {
		t.Fatal(err)
	}
	for ready := false; !ready; {
		select {
		case line := <-lines:
			ready = line.Text == "ready"
		case <-time.After(10 * time.Second):
			t.Fatal("the process never reported ready")
		}
	}
	p.kill()
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the process outlived its kill")
	}
	if got := p.wait(); got.code != 137 {
		t.Fatalf("a killed process exited %d, want 137 from the SIGKILL", got.code)
	}
}
