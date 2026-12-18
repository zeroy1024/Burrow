// Package netstats reads passive socket latency and counts per-session bytes.
package netstats

import (
	"net"
	"sync/atomic"
)

// Meter counts only bytes accepted by the transport, including partial I/O.
type Meter struct {
	Received, Sent atomic.Uint64
	direct         *net.TCPConn
}

type meteredConn struct {
	net.Conn
	m *Meter
}

// Wrap runs below TLS. A gateway may itself return a TCP socket, whose
// kernel RTT measures only the first hop.
func Wrap(conn net.Conn, direct bool) (net.Conn, *Meter) {
	m := &Meter{}
	if direct {
		m.direct, _ = conn.(*net.TCPConn)
	}
	return &meteredConn{Conn: conn, m: m}, m
}

func (c *meteredConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.m.Received.Add(uint64(n))
	return n, err
}

func (c *meteredConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.m.Sent.Add(uint64(n))
	return n, err
}

func (m *Meter) Direct() bool { return m != nil && m.direct != nil }

func (m *Meter) LatencyMS() int {
	if m.Direct() {
		if elapsed, err := TCPRTT(m.direct); err == nil {
			return int(elapsed.Milliseconds())
		}
	}
	return -1
}
