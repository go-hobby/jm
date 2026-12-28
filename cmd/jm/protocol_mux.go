package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	mysqlfrontend "github.com/go-hobby/jm/internal/frontend/mysql"
	postgresfrontend "github.com/go-hobby/jm/internal/frontend/postgres"
)

const protocolProbeTimeout = 40 * time.Millisecond

type dispatchListener struct {
	addr   net.Addr
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newDispatchListener(addr net.Addr) *dispatchListener {
	return &dispatchListener{addr: addr, conns: make(chan net.Conn, 128), closed: make(chan struct{})}
}

func (l *dispatchListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *dispatchListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *dispatchListener) Addr() net.Addr { return l.addr }

func (l *dispatchListener) enqueue(conn net.Conn) bool {
	select {
	case l.conns <- conn:
		return true
	case <-l.closed:
		return false
	}
}

type prefixedConn struct {
	net.Conn
	reader io.Reader
}

func (c *prefixedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

// serveProxyProtocols multiplexes native PostgreSQL and MySQL clients on the
// configured 3307 listener. PostgreSQL clients speak first, while MySQL clients
// wait for the server greeting. A short probe distinguishes the two without
// requiring a second exposed port.
func serveProxyProtocols(
	ctx context.Context,
	listener net.Listener,
	mysqlFrontend mysqlfrontend.Frontend,
	postgresFrontend postgresfrontend.Frontend,
) error {
	mysqlListener := newDispatchListener(listener.Addr())
	postgresListener := newDispatchListener(listener.Addr())
	type result struct{ err error }
	results := make(chan result, 2)
	go func() { results <- result{err: mysqlFrontend.Serve(ctx, mysqlListener)} }()
	go func() { results <- result{err: postgresFrontend.Serve(ctx, postgresListener)} }()

	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	var serveErr error
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() == nil {
				serveErr = err
			}
			break
		}
		postgres, classified := classifyFrontendProtocol(conn)
		target := mysqlListener
		if postgres {
			target = postgresListener
		}
		if len(classified) != 0 {
			conn = &prefixedConn{Conn: conn, reader: io.MultiReader(bytes.NewReader(classified), conn)}
		}
		if !target.enqueue(conn) {
			_ = conn.Close()
		}
	}
	_ = mysqlListener.Close()
	_ = postgresListener.Close()
	first := <-results
	second := <-results
	if serveErr != nil {
		return serveErr
	}
	if first.err != nil && !errors.Is(first.err, net.ErrClosed) {
		return first.err
	}
	if second.err != nil && !errors.Is(second.err, net.ErrClosed) {
		return second.err
	}
	return nil
}

func classifyFrontendProtocol(conn net.Conn) (postgres bool, buffered []byte) {
	_ = conn.SetReadDeadline(time.Now().Add(protocolProbeTimeout))
	header := make([]byte, 8)
	n, err := io.ReadFull(conn, header)
	_ = conn.SetReadDeadline(time.Time{})
	if n == 0 {
		return false, nil
	}
	prefix := header[:n]
	if n == len(header) {
		length := binary.BigEndian.Uint32(header[0:4])
		code := binary.BigEndian.Uint32(header[4:8])
		if length >= 8 && length <= 1<<20 &&
			(code == 196608 || code == 80877103 || code == 80877102 || code == 80877104) {
			return true, append([]byte(nil), prefix...)
		}
	}
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		// A client that sent bytes cannot be a MySQL client, because MySQL
		// clients wait for the server greeting.
		return true, append([]byte(nil), prefix...)
	}
	return true, append([]byte(nil), prefix...)
}
