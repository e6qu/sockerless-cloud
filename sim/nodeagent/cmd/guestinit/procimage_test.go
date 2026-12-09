//go:build linux

package main

import (
	"bytes"
	"debug/elf"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// guestinit reads a process in the tree it was asked about, as the agent
// listed it: the mapping table, an ELF core of the process, and a refusal
// once the PID names another command line.
func TestProcessImageReadsAListedProcess(t *testing.T) {
	child := exec.Command("sleep", "300")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	pid := child.Process.Pid
	read := func(root int, req processRead) ([]byte, error) {
		if err := processListed(root, req); err != nil {
			return nil, err
		}
		var image bytes.Buffer
		err := writeProcessImage(&image, req)
		return image.Bytes(), err
	}

	maps, err := read(os.Getpid(), processRead{PID: pid, CommandLine: "sleep 300", Image: "maps"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(maps), "sleep") {
		t.Errorf("the mapping table names no sleep image:\n%s", maps)
	}

	core, err := read(os.Getpid(), processRead{PID: pid, CommandLine: "sleep 300", Image: "core"})
	if err != nil {
		t.Fatal(err)
	}
	file, err := elf.NewFile(bytes.NewReader(core))
	if err != nil {
		t.Fatalf("the core is not an ELF image: %v", err)
	}
	if file.Type != elf.ET_CORE {
		t.Errorf("type = %v, want ET_CORE", file.Type)
	}

	if _, err := read(os.Getpid(), processRead{PID: pid, CommandLine: "sleep 301", Image: "maps"}); !errors.Is(err, errProcessGone) {
		t.Errorf("a PID running another command line read as %v, want errProcessGone", err)
	}
	if _, err := read(pid, processRead{PID: os.Getpid(), CommandLine: "x", Image: "maps"}); !errors.Is(err, errProcessGone) {
		t.Errorf("a process outside the tree read as %v, want errProcessGone", err)
	}
}
