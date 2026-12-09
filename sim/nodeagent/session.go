package nodeagent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
)

// Session is an interactive command running in a guest.
type Session struct {
	conn io.ReadWriteCloser
	r    *bufio.Reader
	wmu  sync.Mutex
}

// Session starts an interactive command in guest id, in the root of the
// process req names.
func (c *Client) Session(ctx context.Context, id string, req SessionRequest) (*Session, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/v1/guests/"+id+"/session", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.token)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Connection", "Upgrade")
	httpReq.Header.Set("Upgrade", SessionProtocol)
	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("node agent session: %w", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		defer func() { _ = resp.Body.Close() }()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var fault struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &fault) != nil || fault.Error == "" {
			fault.Error = string(bytes.TrimSpace(data))
		}
		if resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("node agent session: %w: %s", ErrNotFound, fault.Error)
		}
		return nil, fmt.Errorf("node agent session: HTTP %d: %s", resp.StatusCode, fault.Error)
	}
	conn, ok := resp.Body.(io.ReadWriteCloser)
	if !ok {
		_ = resp.Body.Close()
		return nil, errors.New("node agent session: the upgraded body is not writable")
	}
	return &Session{conn: conn, r: bufio.NewReader(conn)}, nil
}

func (s *Session) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := s.send(FrameStdin, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// CloseStdin ends the command's standard input.
func (s *Session) CloseStdin() error { return s.send(FrameStdinEnd, nil) }

// Resize changes the window of a terminal session.
func (s *Session) Resize(rows, cols uint16) error {
	payload := binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(nil, rows), cols)
	return s.send(FrameResize, payload)
}

// Stream copies the command's output until it ends and returns its exit
// code; a terminal session writes all of it to stdout.
func (s *Session) Stream(stdout, stderr io.Writer) (int, error) {
	for {
		kind, payload, err := ReadFrame(s.r)
		if err != nil {
			return 0, fmt.Errorf("session ended before the command's exit: %w", err)
		}
		switch kind {
		case FrameStdout:
			if _, err := stdout.Write(payload); err != nil {
				return 0, err
			}
		case FrameStderr:
			if _, err := stderr.Write(payload); err != nil {
				return 0, err
			}
		case FrameExit:
			if len(payload) != 4 {
				return 0, fmt.Errorf("session exit frame of %d bytes", len(payload))
			}
			return int(int32(binary.BigEndian.Uint32(payload))), nil
		}
	}
}

// Close ends the session; the guest kills a command still running.
func (s *Session) Close() error { return s.conn.Close() }

func (s *Session) send(kind byte, payload []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return WriteFrame(s.conn, kind, payload)
}

// WriteFrame writes one session frame.
func WriteFrame(w io.Writer, kind byte, payload []byte) error {
	frame := make([]byte, 5, 5+len(payload))
	frame[0] = kind
	binary.BigEndian.PutUint32(frame[1:], uint32(len(payload)))
	_, err := w.Write(append(frame, payload...))
	return err
}

// maxFrame bounds a frame's payload, so a corrupt length cannot make the
// reader allocate without limit.
const maxFrame = 1 << 20

// ReadFrame reads one session frame.
func ReadFrame(r io.Reader) (byte, []byte, error) {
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
