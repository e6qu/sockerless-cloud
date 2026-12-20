package main

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// The WebSocket protocol, RFC 6455, as a server speaks it: the opening
// handshake, the client's masked frames, the server's unmasked ones and the
// closing handshake. API Gateway's own limits sit on top: a frame carries at
// most 32 KB and a message at most 128 KB.

const (
	wsOpContinuation = 0x0
	wsOpText         = 0x1
	wsOpBinary       = 0x2
	wsOpClose        = 0x8
	wsOpPing         = 0x9
	wsOpPong         = 0xA
)

const (
	wsCloseNormal          = 1000
	wsCloseGoingAway       = 1001
	wsCloseProtocolError   = 1002
	wsCloseUnsupportedData = 1003
	wsCloseNoStatus        = 1005
	wsCloseAbnormal        = 1006
	wsCloseInvalidPayload  = 1007
	wsCloseTooBig          = 1009
	wsCloseInternalError   = 1011
)

// wsCloseAwait is how long a server-initiated closing handshake waits for the
// client's close frame before it drops the TCP connection.
const wsCloseAwait = 5 * time.Second

// wsGUID is the key RFC 6455 section 1.3 appends to Sec-WebSocket-Key.
const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// wsIsUpgrade reports an opening handshake RFC 6455 section 4.2.1 accepts.
func wsIsUpgrade(r *http.Request) bool {
	if r.Method != http.MethodGet || !wsHeaderHasToken(r.Header, "Upgrade", "websocket") || !wsHeaderHasToken(r.Header, "Connection", "upgrade") {
		return false
	}
	if r.Header.Get("Sec-WebSocket-Version") != "13" {
		return false
	}
	key, err := base64.StdEncoding.DecodeString(r.Header.Get("Sec-WebSocket-Key"))
	return err == nil && len(key) == 16
}

func wsHeaderHasToken(h http.Header, name, token string) bool {
	for _, v := range h.Values(name) {
		for _, t := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(t), token) {
				return true
			}
		}
	}
	return false
}

func wsAcceptKey(key string) string {
	sum := sha1.Sum([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

type wsConn struct {
	conn net.Conn
	br   *bufio.Reader
	wmu  sync.Mutex
	// closeSent marks a close frame already written; nothing follows it.
	closeSent bool
}

// wsAccept completes the opening handshake with the extra response headers
// the $connect integration set, and takes over the connection.
func wsAccept(w http.ResponseWriter, r *http.Request, extra http.Header) (*wsConn, error) {
	conn, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n")
	fmt.Fprintf(&b, "Sec-WebSocket-Accept: %s\r\n", wsAcceptKey(r.Header.Get("Sec-WebSocket-Key")))
	for name, values := range extra {
		for _, v := range values {
			fmt.Fprintf(&b, "%s: %s\r\n", name, v)
		}
	}
	b.WriteString("\r\n")
	if _, err := conn.Write([]byte(b.String())); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return &wsConn{conn: conn, br: rw.Reader}, nil
}

type wsFrame struct {
	fin     bool
	op      byte
	payload []byte
}

// wsCloseError ends a connection with a close code.
type wsCloseError struct {
	code   int
	reason string
}

func (e *wsCloseError) Error() string { return fmt.Sprintf("websocket close %d: %s", e.code, e.reason) }

// readFrame reads one client frame. A frame longer than maxPayload is
// refused before its payload is read.
func (c *wsConn) readFrame(maxPayload int) (wsFrame, error) {
	var head [2]byte
	if _, err := io.ReadFull(c.br, head[:]); err != nil {
		return wsFrame{}, err
	}
	f := wsFrame{fin: head[0]&0x80 != 0, op: head[0] & 0x0F}
	if head[0]&0x70 != 0 {
		return wsFrame{}, &wsCloseError{code: wsCloseProtocolError, reason: "reserved bits set"}
	}
	if head[1]&0x80 == 0 {
		return wsFrame{}, &wsCloseError{code: wsCloseProtocolError, reason: "client frame not masked"}
	}
	length := uint64(head[1] & 0x7F)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return wsFrame{}, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return wsFrame{}, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	control := f.op&0x8 != 0
	if control && (length > 125 || !f.fin) {
		return wsFrame{}, &wsCloseError{code: wsCloseProtocolError, reason: "invalid control frame"}
	}
	var mask [4]byte
	if _, err := io.ReadFull(c.br, mask[:]); err != nil {
		return wsFrame{}, err
	}
	if length > uint64(maxPayload) {
		// Read past the payload so the closing handshake finds the next frame.
		if _, err := io.CopyN(io.Discard, c.br, int64(min(length, 1<<62))); err != nil {
			return wsFrame{}, err
		}
		return wsFrame{}, &wsCloseError{code: wsCloseTooBig, reason: "Frame too big"}
	}
	f.payload = make([]byte, length)
	if _, err := io.ReadFull(c.br, f.payload); err != nil {
		return wsFrame{}, err
	}
	for i := range f.payload {
		f.payload[i] ^= mask[i%4]
	}
	return f, nil
}

func (c *wsConn) writeFrame(op byte, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.closeSent {
		return net.ErrClosed
	}
	if op == wsOpClose {
		c.closeSent = true
	}
	head := []byte{0x80 | op}
	switch n := len(payload); {
	case n < 126:
		head = append(head, byte(n))
	case n <= 0xFFFF:
		head = append(head, 126, byte(n>>8), byte(n))
	default:
		head = append(head, 127)
		head = binary.BigEndian.AppendUint64(head, uint64(n))
	}
	_, err := c.conn.Write(append(head, payload...))
	return err
}

func (c *wsConn) writeText(payload []byte) error { return c.writeFrame(wsOpText, payload) }

// writeClose sends a close frame; code wsCloseNoStatus sends one without a
// status, as RFC 6455 section 7.4.1 reserves 1005 for that.
func (c *wsConn) writeClose(code int, reason string) error {
	var payload []byte
	if code != wsCloseNoStatus && code != wsCloseAbnormal {
		payload = binary.BigEndian.AppendUint16(nil, uint16(code))
		payload = append(payload, reason...)
	}
	return c.writeFrame(wsOpClose, payload)
}

// wsMessageReader reassembles a client's fragmented messages and answers its
// control frames.
type wsMessageReader struct {
	c          *wsConn
	maxFrame   int
	maxMessage int
	// activity is told of every frame the client sends, pings included.
	activity func()
}

// wsClientClose is the close frame the client sent.
type wsClientClose struct {
	code   int
	reason string
}

func (e *wsClientClose) Error() string { return fmt.Sprintf("client closed with %d", e.code) }

// next returns the client's next text message. It returns *wsClientClose
// when the client closes, *wsCloseError when the server must close, and
// any other error when the connection broke.
func (m wsMessageReader) next() ([]byte, error) {
	var message []byte
	started := false
	for {
		f, err := m.c.readFrame(m.maxFrame)
		if err != nil {
			return nil, err
		}
		if m.activity != nil {
			m.activity()
		}
		switch f.op {
		case wsOpPing:
			if err := m.c.writeFrame(wsOpPong, f.payload); err != nil {
				return nil, err
			}
			continue
		case wsOpPong:
			continue
		case wsOpClose:
			closing := &wsClientClose{code: wsCloseNoStatus}
			if len(f.payload) >= 2 {
				closing.code = int(binary.BigEndian.Uint16(f.payload))
				closing.reason = string(f.payload[2:])
			}
			return nil, closing
		case wsOpBinary:
			return nil, &wsCloseError{code: wsCloseUnsupportedData, reason: "Binary frames are not supported"}
		case wsOpText:
			if started {
				return nil, &wsCloseError{code: wsCloseProtocolError, reason: "text frame inside a fragmented message"}
			}
			started = true
		case wsOpContinuation:
			if !started {
				return nil, &wsCloseError{code: wsCloseProtocolError, reason: "continuation frame without a message"}
			}
		default:
			return nil, &wsCloseError{code: wsCloseProtocolError, reason: "unknown opcode"}
		}
		message = append(message, f.payload...)
		if len(message) > m.maxMessage {
			return nil, &wsCloseError{code: wsCloseTooBig, reason: "Message too big"}
		}
		if f.fin {
			if !utf8.Valid(message) {
				return nil, &wsCloseError{code: wsCloseInvalidPayload, reason: "invalid UTF-8"}
			}
			return message, nil
		}
	}
}

// awaitClose finishes a closing handshake the server began from the reading
// goroutine: it reads until the client's close frame, the end of the stream
// or wsCloseAwait.
func (c *wsConn) awaitClose() {
	_ = c.conn.SetReadDeadline(time.Now().Add(wsCloseAwait))
	for {
		f, err := c.readFrame(1 << 20)
		if err != nil || f.op == wsOpClose {
			return
		}
	}
}
