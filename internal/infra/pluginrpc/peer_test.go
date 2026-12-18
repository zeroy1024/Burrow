package pluginrpc

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/sdk/contract"
)

// This is a real child process. It has no access to live profiles or Vault.
func TestWorkerProcess(t *testing.T) {
	if os.Getenv("BURROW_RPC_TEST_HELPER") != "yes" {
		return
	}
	Serve(plugin.Tailscale, func(ctx context.Context, p *Peer, r Request, c net.Conn) (any, error) {
		switch r.Method {
		case "ping":
			return "pong", nil
		case "callback":
			var result string
			err := p.Call(ctx, "store", []byte("state"), &result)
			return result, err
		case "blocked":
			<-ctx.Done()
			_ = p.Call(p.Context(), "canceled", nil, nil)
			return nil, ctx.Err()
		case "crash":
			os.Exit(17)
		case "echo":
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
			return nil, nil
		case "relay":
			var address string
			if err := r.Decode(&address); err != nil {
				return nil, err
			}
			dst, err := new(net.Dialer).DialContext(ctx, "tcp", address)
			if err != nil {
				return nil, err
			}
			go Relay(p.Context(), c, dst)
			return nil, nil
		}
		return nil, errors.New("private detail must not cross the pipe")
	}, nil)
	os.Exit(0)
}
func testProcess(tb testing.TB, ctx context.Context, h Handler, id string) (*Process, error) {
	tb.Helper()
	bin, err := os.Executable()
	if err != nil {
		tb.Fatal(err)
	}
	cmd := exec.Command(bin, "-test.run=^TestWorkerProcess$")
	cmd.Env = append(os.Environ(), "BURROW_RPC_TEST_HELPER=yes")
	p, err := start(ctx, cmd, id, h)
	if p != nil {
		tb.Cleanup(p.Stop)
	}
	return p, err
}

func TestProcessRoundTrip(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	notified := make(chan struct{}, 1)
	p, err := testProcess(t, ctx, func(ctx context.Context, p *Peer, r Request, c net.Conn) (any, error) {
		switch r.Method {
		case "canceled":
			notified <- struct{}{}
			return nil, nil
		case "store":
			var b []byte
			if r.Decode(&b) == nil && string(b) == "state" {
				return "saved", nil
			}
		}
		return nil, plugin.ErrProtocol
	}, plugin.Tailscale)
	if err != nil {
		t.Fatal(err)
	}
	var result string
	if err = p.Call(ctx, "callback", nil, &result); err != nil || result != "saved" {
		t.Fatal(result, err)
	}
	if err = p.Call(ctx, "bad", nil, nil); !errcode.IsCode(err, "pluginOperationFailed") {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	if err = p.Call(short, "blocked", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	select {
	case <-notified:
	case <-ctx.Done():
		t.Fatal("cancel not forwarded")
	}
	conn, err := p.Open(ctx, "echo", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	b := bytes.Repeat([]byte("test"), 4096)
	if err = conn.SetDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err = conn.Write(b); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(b))
	if _, err = io.ReadFull(conn, got); err != nil || !bytes.Equal(got, b) {
		t.Fatal("data", err)
	}
	if err = p.Call(ctx, "crash", nil, nil); !errors.Is(err, plugin.ErrStopped) {
		t.Fatal(err)
	}
	select {
	case <-p.Exited():
	case <-ctx.Done():
		t.Fatal("unreaped worker")
	}
	if _, err = conn.Read(got); err == nil {
		t.Fatal("connection survived crash")
	}
}
func TestRejectWrongWorker(t *testing.T) {
	if _, err := testProcess(t, t.Context(), nil, plugin.EasyTier); !errors.Is(err, plugin.ErrProtocol) {
		t.Fatal(err)
	}
}
func TestFrameLimit(t *testing.T) {
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], maxMessage+1)
	p := New(bytes.NewReader(header[:]), io.Discard, nil)
	select {
	case <-p.Done():
	case <-time.After(time.Second):
		t.Fatal("oversized frame not rejected")
	}
}

// Compare identical loopback connections, adding only the plugin boundary.
func BenchmarkRelay(b *testing.B) {
	p, err := testProcess(b, b.Context(), nil, plugin.Tailscale)
	if err != nil {
		b.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}
	defer l.Close()
	for _, name := range []string{"direct", "worker"} {
		b.Run(name, func(b *testing.B) {
			var conn net.Conn
			if name == "worker" {
				conn, err = p.Open(b.Context(), "relay", l.Addr().String(), nil)
			} else {
				conn, err = net.Dial("tcp", l.Addr().String())
			}
			if err != nil {
				b.Fatal(err)
			}
			defer conn.Close()
			server, err := l.Accept()
			if err != nil {
				b.Fatal(err)
			}
			defer server.Close()
			go func() { _, _ = io.Copy(server, server) }()
			for _, size := range []int{64, 1 << 20} {
				label := "echo"
				if size > 64 {
					label = "bulk"
				}
				b.Run(label, func(b *testing.B) {
					data := make([]byte, size)
					buf := make([]byte, size)
					latencies := make([]time.Duration, b.N)
					b.SetBytes(int64(size) * 2)
					b.ResetTimer()
					for i := range b.N {
						start := time.Now()
						if size > 64 {
							go func() { _, _ = conn.Write(data) }()
						} else if _, err := conn.Write(data); err != nil {
							b.Fatal(err)
						}
						if _, err := io.ReadFull(conn, buf); err != nil {
							b.Fatal(err)
						}
						latencies[i] = time.Since(start)
					}
					b.StopTimer()
					slices.Sort(latencies)
					b.ReportMetric(float64(latencies[len(latencies)*95/100].Nanoseconds())/1000, "us-p95")
				})
			}
		})
	}
}

// A failed nonce exchange must release the caller even if the other
// endpoint never completes its control request.
func TestOpenRejectsWrongStreamKeyWithoutReply(t *testing.T) {
	host, worker := net.Pipe()
	defer host.Close()
	defer worker.Close()
	p := New(host, host, nil)
	defer p.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := p.Open(ctx, "test.open", nil, nil)
		done <- err
	}()
	var req Request
	if err := readPacket(worker, &req); err != nil || req.Stream == nil {
		t.Fatal("no stream offer", err)
	}
	req.Stream.Key[0] ^= 1
	c, err := attach(ctx, *req.Stream)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = <-done; !errors.Is(err, plugin.ErrProtocol) {
		t.Fatal("authentication failure did not abort the pending operation", err)
	}
}

func TestRestrictedPeerRejectsReverseStreamBeforeAttach(t *testing.T) {
	for _, policy := range []transportPolicy{{restricted: true}, {manifest: &plugin.Manifest{Release: plugin.Release{ID: plugin.WireGuard}}}, {manifest: &plugin.Manifest{Release: plugin.Release{ID: plugin.JumpServer}}}} {
		checkReverseStream(t, policy)
	}
}
func checkReverseStream(t *testing.T, policy transportPolicy) {
	listener, cleanup, err := listenLocal()
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	accepted := make(chan bool, 1)
	go func() {
		c, err := listener.Accept()
		if err == nil {
			c.Close()
		}
		accepted <- err == nil
	}()
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	peer := newPeer(left, left, nil, policy)
	defer peer.Close()
	if err = writePacket(right, Request{ID: 1, Method: "host.app.info", Stream: &offer{Address: listener.Addr().String()}}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case <-peer.Done():
	case <-time.After(time.Second):
		t.Fatal("restricted peer remained open")
	}
	listener.Close()
	if <-accepted {
		t.Fatal("host attached an unsolicited data stream")
	}
}

func TestSignedProviderNegotiation(t *testing.T) {
	for _, id := range plugin.IDs() {
		t.Run(id, func(t *testing.T) {
			manifest := contract.OfficialManifest(id, "1.0.0")
			peer := &Process{}
			if !peer.matchesSDK(nil) || peer.matchesSDK(&manifest) {
				t.Fatal("legacy handshake matched an SDK package")
			}
			descriptor := contract.OfficialProvider(id)
			peer.provider = &descriptor
			if peer.matchesSDK(nil) || !peer.matchesSDK(&manifest) {
				t.Fatal("SDK handshake not bound to manifest")
			}
			descriptor.API++
			if peer.matchesSDK(&manifest) {
				t.Fatal("accepted mismatched provider API")
			}
		})
	}
}

func TestOfficialGuardRejectsUnrelatedCallbacks(t *testing.T) {
	var calls int
	audit := map[string]bool{}
	h := Guard(plugin.JumpServer, func(context.Context, *Peer, Request, net.Conn) (any, error) { calls++; return nil, nil }, func(key string, ok bool) { audit[key] = ok })
	for _, method := range []string{"jumpserver.password", "identity.save", "rdp.reset", "host.storage.get"} {
		if _, err := h(t.Context(), nil, Request{Method: method}, nil); !errors.Is(err, plugin.ErrProtocol) {
			t.Fatal(method, err)
		}
	}
	if calls != 0 || len(audit) != 4 {
		t.Fatal(calls, audit)
	}
	if _, err := h(t.Context(), nil, Request{Method: "site.prompt"}, nil); err != nil || !audit["challenge"] || calls != 1 {
		t.Fatal(err, audit)
	}
}
