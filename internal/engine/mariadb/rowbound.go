package mariadb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"syscall"

	"github.com/CelikBros/celikdbmanager/internal/engine"
)

// maxRow bounds what the driver takes from the server for one row, or for one
// answer to a command before its first row: 64 MiB. The library keeps no
// bound of its own when it reads (its MaxAllowedPacket bounds only what it
// sends) and joins the packets of a row of any size in memory; the third
// review's L2 had it hold a 400 MB value whole.
//
// The bound is kept below the library, on the bytes of the connection (which
// are encrypted when TLS protects it): a meter counts them from the last
// command sent, or from the last row the driver took, and the connection
// refuses to read past maxRow and maxRowSlack together. The slack covers the
// bytes of the next row that the library reads ahead with a row (at most its
// buffer, 256 KiB) and the cost of TLS (about 30 bytes in 16 KiB), so a row of
// 64 MiB always passes. When the bound trips, the library closes the
// connection; the error says the row was too large (errRowTooLarge), and the
// session's pool opens a new connection for the next piece of work. A console
// cannot go on: its connection, and any transaction on it, are gone.
//
// The rows the driver does not want (past a limit, or of a statement it ends
// early) are read and dropped one at a time by the driver itself (drain), so
// that the meter starts again at every row; the library's own way of dropping
// them would read them all under one count.
const (
	maxRow      = 64 << 20
	maxRowSlack = 1 << 20
)

var errRowTooLarge = &engine.Error{Code: engine.CodeConnectionLost, Position: -1, Message: fmt.Sprintf(
	"the server sent a row larger than %d MiB, the most this tool takes in one row; the connection was closed and cannot be used again, and what the statement did is not known",
	maxRow>>20)}

// meter counts the bytes read on one connection since the last reset.
type meter struct {
	read    atomic.Int64
	tripped atomic.Bool
}

// reset starts the count again: after a row was taken whole.
func (m *meter) reset() {
	if m != nil {
		m.read.Store(0)
	}
}

// over reports whether the meter refused to read further.
func (m *meter) over() bool { return m != nil && m.tripped.Load() }

var errMeter = errors.New("the bound of one row was reached")

// meteredConn is a connection to the server read under a meter.
type meteredConn struct {
	net.Conn
	m *meter
}

func (c *meteredConn) Read(p []byte) (int, error) {
	left := int64(maxRow+maxRowSlack) - c.m.read.Load()
	if left <= 0 {
		c.m.tripped.Store(true)
		return 0, errMeter
	}
	if int64(len(p)) > left {
		p = p[:left]
	}
	n, err := c.Conn.Read(p)
	c.m.read.Add(int64(n))
	return n, err
}

// Write sends a command: the answer is counted from here.
func (c *meteredConn) Write(p []byte) (int, error) {
	c.m.reset()
	return c.Conn.Write(p)
}

// SyscallConn hands the library the connection's descriptor, with which it
// checks a pooled connection before using it (CheckConnLiveness).
func (c *meteredConn) SyscallConn() (syscall.RawConn, error) {
	if sc, ok := c.Conn.(syscall.Conn); ok {
		return sc.SyscallConn()
	}
	return nil, errors.ErrUnsupported
}

// dialed carries, in the context of a request for a connection, the meter of
// a connection the library made for it.
type dialed struct{ m *meter }

type dialedKey struct{}

// dial makes a connection to the server under a meter of its own.
func dial(dialer *net.Dialer) func(ctx context.Context, network, address string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		nc, err := dialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		m := &meter{}
		if d, ok := ctx.Value(dialedKey{}).(*dialed); ok {
			d.m = m
		}
		return &meteredConn{Conn: nc, m: m}, nil
	}
}

// drain reads and drops the rows left in the current result, one at a time,
// starting the meter again at each.
func drain(rows *sql.Rows, m *meter) {
	for rows.Next() {
		m.reset()
	}
}
