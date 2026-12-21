package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	mcpapp "github.com/zeroy1024/Burrow/core/app/mcp"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
)

type listenerTestBackend struct {
	mcpapp.Backend
	stops     int
	available func(context.Context) error
}

func (b *listenerTestBackend) Available(ctx context.Context) error {
	if b.available != nil {
		return b.available(ctx)
	}
	if ctx != nil {
		return ctx.Err()
	}
	return nil
}

func (b *listenerTestBackend) Quiesce(context.Context, string, bool) error {
	b.stops++
	return nil
}

func startReserved(t *testing.T, s *mcpapp.Service, cfg mcpapp.Config, listener net.Listener) {
	t.Helper()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Configure(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
}

func TestConfigureUnavailableAddressKeepsExistingListener(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	backend := &listenerTestBackend{}
	s, err := mcpapp.NewService(ctx, db, backend, "test", nil, NewServer)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	old := mcpapp.Config{Enabled: true, Host: "127.0.0.1", Port: listener.Addr().(*net.TCPAddr).Port, RetentionDays: 30}
	startReserved(t, s, old, listener)
	if err := s.Configure(ctx, old); err != nil {
		t.Fatal(err)
	}
	blocker, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { blocker.Close() })
	blocked := old
	blocked.Port = blocker.Addr().(*net.TCPAddr).Port
	if err := s.Configure(ctx, blocked); err == nil {
		t.Fatal("configured an occupied port")
	}
	current, running, _, _ := s.Status()
	if current != old || !running || backend.stops != 0 {
		t.Fatalf("existing service changed after failed edit: %v, running=%v, stopped=%d", current, running, backend.stops)
	}
	var raw []byte
	if found, err := db.ReadSetting(ctx, "mcp", &raw); err != nil || !found {
		t.Fatalf("read saved listener: found=%v, err=%v", found, err)
	}
	var saved mcpapp.Config
	if err := json.Unmarshal(raw, &saved); err != nil || saved != old {
		t.Fatalf("saved listener changed after failed edit: %v, err=%v", saved, err)
	}

	s.FailStorage(context.DeadlineExceeded)
	if err := s.Configure(ctx, old); err != nil {
		t.Fatalf("could not recover the faulted listener on its current address: %v", err)
	}
	if !s.Accepting() {
		t.Fatal("recovered listener is not accepting requests")
	}
}

func startTestHTTPService(t *testing.T, backend mcpapp.Backend) (*mcpapp.Service, *store.Store, string, string) {
	t.Helper()
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	s, err := mcpapp.NewService(ctx, db, backend, "test", nil, NewServer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	cfg := mcpapp.Config{Enabled: true, Host: "127.0.0.1", Port: port, RetentionDays: 30}
	startReserved(t, s, cfg, listener)
	_, secret, err := s.CreateKey(ctx, store.MCPKey{Name: "http-stop-test"})
	if err != nil {
		t.Fatal(err)
	}
	return s, db, listener.Addr().String(), secret
}

func TestStartReportsStorageFaultOnExistingListener(t *testing.T) {
	s, _, _, _ := startTestHTTPService(t, &listenerTestBackend{Backend: &testMCPBackend{}})
	s.FailStorage(errors.New("disk full"))
	if err := s.Start(t.Context()); err == nil || s.Accepting() {
		t.Fatalf("faulted listener reported ready: %v", err)
	}
}

func TestStopDrainsPreconnectedAndStalledHTTPClients(t *testing.T) {
	origGrace := mcpGracefulShutdownTimeout
	mcpGracefulShutdownTimeout = 50 * time.Millisecond
	t.Cleanup(func() { mcpGracefulShutdownTimeout = origGrace })

	backend := &listenerTestBackend{Backend: &testMCPBackend{}}
	s, db, addr, secret := startTestHTTPService(t, backend)

	// Hold one StateNew pre-connected socket (no headers sent).
	preConn, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial pre-connected socket: %v", err)
	}
	t.Cleanup(func() { _ = preConn.Close() })

	// Hold one active POST waiting for its body after 100 Continue.
	stalledConn, err := net.DialTimeout("tcp4", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial stalled request socket: %v", err)
	}
	t.Cleanup(func() { _ = stalledConn.Close() })
	_ = stalledConn.SetDeadline(time.Now().Add(5 * time.Second))
	req := fmt.Sprintf(
		"POST /mcp HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nAccept: application/json, text/event-stream\r\nContent-Type: application/json\r\nExpect: 100-continue\r\nContent-Length: 32\r\n\r\n",
		addr, secret,
	)
	if _, err := stalledConn.Write([]byte(req)); err != nil {
		t.Fatalf("write partial request: %v", err)
	}
	line, err := bufio.NewReader(stalledConn).ReadString('\n')
	if err != nil || !strings.Contains(line, "100 Continue") {
		t.Fatalf("expected 100 Continue, got %q (%v)", line, err)
	}

	stopCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := s.Stop(stopCtx); err != nil {
		t.Fatalf("Stop failed despite healthy outer context: %v", err)
	}
	if _, running, _, _ := s.Status(); running {
		t.Fatal("MCP service still reported running after Stop")
	}
	if conn, err := net.DialTimeout("tcp4", addr, 200*time.Millisecond); err == nil {
		_ = conn.Close()
		t.Fatal("MCP listener remained bound after Stop")
	}
	ops, _, err := db.MCPOperations(t.Context(), store.MCPOperationFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range ops {
		if op.Action == "mcp.invalid_request" {
			t.Fatalf("unexpected spurious invalid_request audit record on server shutdown: %+v", op)
		}
	}
}

func TestStopCancelsActiveRequestBaseContext(t *testing.T) {
	entered := make(chan struct{})
	ctxCanceled := make(chan error, 1)
	backend := &listenerTestBackend{
		Backend: &testMCPBackend{},
		available: func(ctx context.Context) error {
			select {
			case <-entered:
			default:
				close(entered)
			}
			<-ctx.Done()
			select {
			case ctxCanceled <- ctx.Err():
			default:
			}
			return ctx.Err()
		},
	}
	s, _, addr, secret := startTestHTTPService(t, backend)

	reqDone := make(chan struct{})
	go func() {
		defer close(reqDone)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(`{}`))
		if err != nil {
			return
		}
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
		if resp, err := client.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()

	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not reach Backend.Available")
	}

	start := time.Now()
	stopCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := s.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= mcpGracefulShutdownTimeout {
		t.Fatalf("Stop took %v, expected immediate cancellation via BaseContext (< %v)", elapsed, mcpGracefulShutdownTimeout)
	}
	select {
	case err := <-ctxCanceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("request context error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("request context was not canceled by Stop")
	}
	<-reqDone
}

func TestStopReturnsCallerDeadlineWhenInFlightRefusesToDrain(t *testing.T) {
	origGrace := mcpGracefulShutdownTimeout
	mcpGracefulShutdownTimeout = 30 * time.Millisecond
	t.Cleanup(func() { mcpGracefulShutdownTimeout = origGrace })

	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }

	backend := &listenerTestBackend{
		Backend: &testMCPBackend{},
		available: func(context.Context) error {
			select {
			case <-entered:
			default:
				close(entered)
			}
			<-release
			return nil
		},
	}
	s, _, addr, secret := startTestHTTPService(t, backend)
	t.Cleanup(unblock)

	reqDone := make(chan struct{})
	go func() {
		defer close(reqDone)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(`{}`))
		if err != nil {
			return
		}
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
		if resp, err := client.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()

	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not reach Backend.Available")
	}

	for attempt := 1; attempt <= 2; attempt++ {
		stopCtx, cancel := context.WithTimeout(t.Context(), 120*time.Millisecond)
		err := s.Stop(stopCtx)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Stop #%d with wedged handler = %v, want context.DeadlineExceeded", attempt, err)
		}
	}
	// Release the wedged handler before Cleanup closes the service.
	unblock()
	<-reqDone
	if err := s.Stop(t.Context()); err != nil {
		t.Fatalf("Stop after drain: %v", err)
	}
}

func TestConfigureStopBoundsInFlightWaitWithoutCallerDeadline(t *testing.T) {
	origGrace := mcpGracefulShutdownTimeout
	mcpGracefulShutdownTimeout = 30 * time.Millisecond
	t.Cleanup(func() { mcpGracefulShutdownTimeout = origGrace })

	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }

	backend := &listenerTestBackend{
		Backend: &testMCPBackend{},
		available: func(context.Context) error {
			select {
			case <-entered:
			default:
				close(entered)
			}
			<-release
			return nil
		},
	}
	s, _, addr, secret := startTestHTTPService(t, backend)
	t.Cleanup(unblock)

	reqDone := make(chan struct{})
	go func() {
		defer close(reqDone)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(`{}`))
		if err != nil {
			return
		}
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
		if resp, err := client.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()

	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not reach Backend.Available")
	}

	cfg, _, _, _ := s.Status()
	cfg.Enabled = false
	// Pass a context with NO deadline (matching UI's app.Context()) to prove
	// Configure/stop bounds in-flight drain instead of hanging forever.
	start := time.Now()
	err := s.Configure(context.Background(), cfg)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Configure with deadline-less ctx and wedged handler = %v, want context.DeadlineExceeded", err)
	}
	// Use the application’s production five-second drain budget.
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("Configure took %v, expected bounded drain timeout", elapsed)
	}
	unblock()
	<-reqDone
}

func TestStatelessInitializeDisablesListChangedAndListenReturnsImmediately(t *testing.T) {
	backend := &listenerTestBackend{Backend: &testMCPBackend{}}
	s, _, addr, secret := startTestHTTPService(t, backend)

	client := &http.Client{
		Timeout:   2 * time.Second,
		Transport: &http.Transport{DisableKeepAlives: true},
	}
	post := func(protocolVersion, method, body string) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/mcp", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if protocolVersion != "" {
			req.Header.Set("MCP-Protocol-Version", protocolVersion)
		}
		if method != "" {
			req.Header.Set("Mcp-Method", method)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("POST /mcp: %v", err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		return resp, data
	}

	checkNoListChanged := func(label string, resp *http.Response, data []byte) {
		t.Helper()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d, body = %s", label, resp.StatusCode, data)
		}
		var capResp struct {
			Result struct {
				Capabilities struct {
					Tools *struct {
						ListChanged bool `json:"listChanged"`
					} `json:"tools"`
				} `json:"capabilities"`
			} `json:"result"`
		}
		if err := json.Unmarshal(data, &capResp); err != nil {
			t.Fatalf("decode %s response %s: %v", label, data, err)
		}
		if capResp.Result.Capabilities.Tools == nil {
			t.Fatalf("%s response missing tools capability: %s", label, data)
		}
		if capResp.Result.Capabilities.Tools.ListChanged {
			t.Fatalf("%s must not advertise tools.listChanged=true: %s", label, data)
		}
	}

	initResp, initData := post("2025-03-26", "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`)
	checkNoListChanged("initialize", initResp, initData)

	const sep2575Meta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/clientInfo":{"name":"test","version":"1"}}`
	discoverResp, discoverData := post("2026-07-28", "server/discover", `{"jsonrpc":"2.0","id":2,"method":"server/discover","params":{`+sep2575Meta+`}}`)
	checkNoListChanged("server/discover", discoverResp, discoverData)

	listenResp, listenData := post("2026-07-28", "subscriptions/listen", `{"jsonrpc":"2.0","id":3,"method":"subscriptions/listen","params":{"notifications":{"toolsListChanged":true},`+sep2575Meta+`}}`)
	if listenResp.StatusCode != http.StatusOK {
		t.Fatalf("subscriptions/listen status = %d, body = %s", listenResp.StatusCode, listenData)
	}
	if err := s.Stop(t.Context()); err != nil {
		t.Fatalf("Stop after subscriptions/listen: %v", err)
	}
}
