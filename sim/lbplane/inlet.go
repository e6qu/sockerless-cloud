package lbplane

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
)

// inlet is a listener that accepts, beside what its socket accepts, the
// connections an in-process caller dials with DialFrom: a caller that stands
// at an address the simulator cannot bind, as an AWS VPC link's network
// interface does, reaches the listener as a client at that address.
type inlet struct {
	net.Listener
	accepted chan acceptResult
	injected chan net.Conn
	closed   chan struct{}
	once     sync.Once
}

type acceptResult struct {
	conn net.Conn
	err  error
}

func newInlet(ln net.Listener) *inlet {
	l := &inlet{
		Listener: ln,
		accepted: make(chan acceptResult),
		injected: make(chan net.Conn),
		closed:   make(chan struct{}),
	}
	go l.pump()
	return l
}

func (l *inlet) pump() {
	for {
		conn, err := l.Listener.Accept()
		select {
		case l.accepted <- acceptResult{conn, err}:
		case <-l.closed:
			if conn != nil {
				_ = conn.Close()
			}
			return
		}
		if errors.Is(err, net.ErrClosed) {
			return
		}
	}
}

func (l *inlet) Accept() (net.Conn, error) {
	select {
	case r := <-l.accepted:
		return r.conn, r.err
	case conn := <-l.injected:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *inlet) Close() error {
	l.once.Do(func() { close(l.closed) })
	return l.Listener.Close()
}

// dialFrom hands the listener a connection from client and returns the
// caller's end once the listener has accepted it.
func (l *inlet) dialFrom(ctx context.Context, client netip.AddrPort) (net.Conn, error) {
	server, caller := net.Pipe()
	conn := &declaredConn{Conn: server, local: l.Addr(), remote: net.TCPAddrFromAddrPort(client)}
	select {
	case l.injected <- conn:
		return caller, nil
	case <-l.closed:
	case <-ctx.Done():
	}
	_ = server.Close()
	_ = caller.Close()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, net.ErrClosed
}

// declaredConn reports the addresses an in-process caller declared for its
// connection, where a pipe has none.
type declaredConn struct {
	net.Conn
	local, remote net.Addr
}

func (c *declaredConn) LocalAddr() net.Addr  { return c.local }
func (c *declaredConn) RemoteAddr() net.Addr { return c.remote }
