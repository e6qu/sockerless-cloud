//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
)

func sessionTable(t *testing.T) *exitTable {
	t.Helper()
	table := &exitTable{waiters: map[int]chan syscall.WaitStatus{}}
	children := make(chan os.Signal, 1)
	signal.Notify(children, syscall.SIGCHLD)
	t.Cleanup(func() { signal.Stop(children) })
	go table.reap(children)
	return table
}

// sessionOutput splits the frames a session wrote into its streams and exit
// code.
func sessionOutput(t *testing.T, frames []byte) (stdout, stderr string, code int) {
	t.Helper()
	r := bytes.NewReader(frames)
	for {
		kind, payload, err := readFrame(r)
		if err != nil {
			t.Fatalf("the session ended without an exit frame: %v (stdout %q)", err, stdout)
		}
		switch kind {
		case frameStdout:
			stdout += string(payload)
		case frameStderr:
			stderr += string(payload)
		case frameExit:
			return stdout, stderr, int(int32(binary.BigEndian.Uint32(payload)))
		}
	}
}

func TestSessionRunsACommandOnPipes(t *testing.T) {
	table := sessionTable(t)
	inR, inW := io.Pipe()
	go func() {
		_ = writeFrame(inW, frameStdin, []byte("from stdin"))
		_ = writeFrame(inW, frameStdinEnd, nil)
	}()
	var frames bytes.Buffer
	cmd := exec.Command("sh", "-c", "cat; echo to-stderr >&2; exit 3")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := runSession(table, cmd, sessionRequest{}, inR, &frameWriter{w: &frames}); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := sessionOutput(t, frames.Bytes())
	if stdout != "from stdin" || stderr != "to-stderr\n" || code != 3 {
		t.Fatalf("the session answered stdout %q, stderr %q, exit %d", stdout, stderr, code)
	}
}

func TestSessionRunsACommandOnATerminal(t *testing.T) {
	table := sessionTable(t)
	inR, inW := io.Pipe()
	go func() {
		_ = writeFrame(inW, frameResize, []byte{0, 40, 0, 120})
		_ = writeFrame(inW, frameStdin, []byte("typed\n"))
	}()
	var frames bytes.Buffer
	cmd := exec.Command("sh", "-c", "tty; read line; stty size; echo got:$line")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := runSession(table, cmd, sessionRequest{TTY: true, Rows: 30, Cols: 100}, inR, &frameWriter{w: &frames}); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := sessionOutput(t, frames.Bytes())
	if code != 0 || stderr != "" {
		t.Fatalf("the terminal session exited %d with stderr %q; stdout %q", code, stderr, stdout)
	}
	for _, want := range []string{"/dev/pts/", "40 120", "got:typed"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("the terminal session wrote %q, without %q", stdout, want)
		}
	}
}

// A peer that leaves hangs the terminal up, as closing a terminal does.
func TestSessionHangsUpTheTerminalOfAPeerThatLeft(t *testing.T) {
	table := sessionTable(t)
	inR, inW := io.Pipe()
	_ = inW.Close()
	var frames bytes.Buffer
	cmd := exec.Command("sh", "-c", "read line; echo read-returned")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := runSession(table, cmd, sessionRequest{TTY: true}, inR, &frameWriter{w: &frames}); err != nil {
		t.Fatal(err)
	}
	if _, _, code := sessionOutput(t, frames.Bytes()); code != 128+int(syscall.SIGHUP) {
		t.Fatalf("the command of a hung-up terminal exited %d, want %d", code, 128+int(syscall.SIGHUP))
	}
}
