package netstats

import (
	"io"
	"net"
	"testing"
)

type partialConn struct{ net.Conn }

func (partialConn) Read(b []byte) (int, error)  { return copy(b, "abc"), io.EOF }
func (partialConn) Write(b []byte) (int, error) { return len(b) - 1, io.ErrShortWrite }

func TestPartialTraffic(t *testing.T) {
	c, m := Wrap(partialConn{}, true)
	if n, err := c.Read(make([]byte, 12)); n != 3 || err != io.EOF {
		t.Fatal(n, err)
	}
	if n, err := c.Write([]byte("12345")); n != 4 || err != io.ErrShortWrite {
		t.Fatal(n, err)
	}
	if m.Received.Load() != 3 || m.Sent.Load() != 4 || m.LatencyMS() != -1 {
		t.Fatal("wrong counters or unsupported RTT")
	}
}

func TestGatewayNotTarget(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	_, gateway := Wrap(conn, false)
	_, direct := Wrap(conn, true)
	if gateway.Direct() || gateway.LatencyMS() != -1 || !direct.Direct() {
		t.Fatal("gateway socket leaked as target")
	}
	if RTT, err := TCPRTT(conn.(*net.TCPConn)); err == nil && (RTT < 0 || direct.LatencyMS() < 0) {
		t.Fatal("direct RTT missing")
	}
}
