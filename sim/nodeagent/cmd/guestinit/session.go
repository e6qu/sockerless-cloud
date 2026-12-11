package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// sessionRequest and the frame kinds mirror sim/nodeagent's session wire
// contract.
type sessionRequest struct {
	Command []string `json:"command"`
	Process string   `json:"process"`
	TTY     bool     `json:"tty"`
	Rows    uint16   `json:"rows"`
	Cols    uint16   `json:"cols"`
}

const (
	frameStdin byte = iota
	frameStdinEnd
	frameResize
	frameStdout
	frameStderr
	frameExit
)

const maxFrame = 1 << 20

func writeFrame(w io.Writer, kind byte, payload []byte) error {
	frame := make([]byte, 5, 5+len(payload))
	frame[0] = kind
	binary.BigEndian.PutUint32(frame[1:], uint32(len(payload)))
	_, err := w.Write(append(frame, payload...))
	return err
}

func readFrame(r io.Reader) (byte, []byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(header[1:])
	if n > maxFrame {
		return 0, nil, fmt.Errorf("session frame of %d bytes", n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, err
	}
	return header[0], payload, nil
}

// serveSession switches the agent's connection to the session protocol and
// runs the command the request names on it.
func serveSession(group *members) http.HandlerFunc {
	return func(rw http.ResponseWriter, r *http.Request) {
		var req sessionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Command) == 0 {
			http.Error(rw, "a command is required", http.StatusBadRequest)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		p, ok := group.process(req.Process)
		if !ok {
			http.Error(rw, fmt.Sprintf("no member %q", req.Process), http.StatusNotFound)
			return
		}
		env := environ(p.spec.Env, p.spec.User, p.root)
		if req.TTY && !hasVar(env, "TERM") {
			env = append(env, "TERM=xterm")
		}
		cmd, cmdErr := p.command(req.Command, nil, env)
		conn, buffered, err := http.NewResponseController(rw).Hijack()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Time{})
		if _, err := fmt.Fprintf(buffered, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: %s\r\n\r\n", r.Header.Get("Upgrade")); err != nil {
			return
		}
		if err := buffered.Flush(); err != nil {
			return
		}
		out := &frameWriter{w: conn}
		if cmdErr != nil {
			_ = out.write(frameStderr, []byte(cmdErr.Error()+"\n"))
			_ = out.exit(126)
			return
		}
		_ = runSession(exits, cmd, req, buffered.Reader, out)
	}
}

func hasVar(env []string, name string) bool {
	for _, kv := range env {
		if strings.HasPrefix(kv, name+"=") {
			return true
		}
	}
	return false
}

type frameWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (f *frameWriter) write(kind byte, payload []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return writeFrame(f.w, kind, payload)
}

func (f *frameWriter) exit(code int) error {
	return f.write(frameExit, binary.BigEndian.AppendUint32(nil, uint32(int32(code))))
}

// streamTo copies what r yields into frames of kind until r ends.
func (f *frameWriter) streamTo(kind byte, r io.Reader) {
	buf := make([]byte, 32<<10)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			if f.write(kind, buf[:n]) != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// runSession runs cmd on a terminal or on pipes, feeds it the stdin frames
// in carries, and writes its output and then its exit to out. A peer that
// goes away before the command ends closes the command's input: a terminal's
// master, whose close hangs the terminal up, or the pipe.
func runSession(table *exitTable, cmd *exec.Cmd, req sessionRequest, in io.Reader, out *frameWriter) error {
	var (
		stdin   io.WriteCloser
		resize  func(rows, cols uint16)
		hangUp  func()
		outputs sync.WaitGroup
		closers []io.Closer
	)
	if req.TTY {
		master, slave, err := openPTY()
		if err != nil {
			_ = out.write(frameStderr, []byte(err.Error()+"\n"))
			return out.exit(126)
		}
		defer func() { _ = master.Close() }()
		setWindow(master, req.Rows, req.Cols)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
		attr := cmd.SysProcAttr
		attr.Setpgid, attr.Setsid, attr.Setctty, attr.Ctty = false, true, true, 0
		stdin = master
		resize = func(rows, cols uint16) { setWindow(master, rows, cols) }
		hangUp = func() { _ = master.Close() }
		closers = append(closers, slave)
		outputs.Go(func() { out.streamTo(frameStdout, master) })
	} else {
		w, err := cmd.StdinPipe()
		if err != nil {
			return err
		}
		stdoutPipe, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		stderrPipe, err := cmd.StderrPipe()
		if err != nil {
			return err
		}
		stdin = w
		resize = func(uint16, uint16) {}
		hangUp = func() { _ = w.Close() }
		outputs.Go(func() { out.streamTo(frameStdout, stdoutPipe) })
		outputs.Go(func() { out.streamTo(frameStderr, stderrPipe) })
	}
	pid, err := table.start(cmd)
	for _, c := range closers {
		_ = c.Close()
	}
	if err != nil {
		_ = stdin.Close()
		outputs.Wait()
		_ = out.write(frameStderr, []byte(err.Error()+"\n"))
		return out.exit(126)
	}
	exited := make(chan struct{})
	go func() {
		stdinOpen := true
		for {
			kind, payload, err := readFrame(in)
			if err != nil {
				select {
				case <-exited:
				default:
					hangUp()
				}
				return
			}
			switch kind {
			case frameStdin:
				if stdinOpen {
					_, _ = stdin.Write(payload)
				}
			case frameStdinEnd:
				if stdinOpen && !req.TTY {
					_ = stdin.Close()
				}
				stdinOpen = false
			case frameResize:
				if len(payload) == 4 {
					resize(binary.BigEndian.Uint16(payload), binary.BigEndian.Uint16(payload[2:]))
				}
			}
		}
	}()
	status := table.wait(pid)
	close(exited)
	killGroup(pid)
	outputs.Wait()
	_ = cmd.Process.Release()
	return out.exit(exitCode(status))
}

// openPTY opens a pseudo-terminal pair through the kernel's multiplexer.
func openPTY() (*os.File, *os.File, error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open a terminal: %w", err)
	}
	var n int
	err = control(master, func(fd int) error {
		if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
			return fmt.Errorf("unlock the terminal: %w", err)
		}
		var err error
		n, err = unix.IoctlGetInt(fd, unix.TIOCGPTN)
		return err
	})
	if err != nil {
		_ = master.Close()
		return nil, nil, err
	}
	slave, err := os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR|syscall.O_NOCTTY|syscall.O_CLOEXEC, 0)
	if err != nil {
		_ = master.Close()
		return nil, nil, fmt.Errorf("open the terminal's peer: %w", err)
	}
	return master, slave, nil
}

func setWindow(master *os.File, rows, cols uint16) {
	if rows == 0 || cols == 0 {
		return
	}
	_ = control(master, func(fd int) error {
		return unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Row: rows, Col: cols})
	})
}

// control runs f on f's descriptor without taking it out of the runtime's
// poller, as File.Fd would, so a Close still interrupts a blocked Read.
func control(file *os.File, f func(fd int) error) error {
	raw, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var ferr error
	if err := raw.Control(func(fd uintptr) { ferr = f(int(fd)) }); err != nil {
		return err
	}
	return ferr
}
