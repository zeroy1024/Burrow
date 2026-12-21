package lion

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/zeroy1024/Burrow/core/domain/remote"
	"github.com/zeroy1024/Burrow/core/internal/infra/guacamole"
)

func tunnel(t *testing.T, ctx context.Context) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	server := make(chan *websocket.Conn, 1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"guacamole"}})
		if err != nil {
			return
		}
		server <- ws
	}))
	t.Cleanup(srv.Close)
	client, _, err := websocket.Dial(ctx, "wss"+strings.TrimPrefix(srv.URL, "https"), &websocket.DialOptions{HTTPClient: srv.Client(), Subprotocols: []string{"guacamole"}})
	if err != nil {
		t.Fatal(err)
	}
	peer := <-server
	t.Cleanup(func() { client.CloseNow(); peer.CloseNow() })
	return client, peer
}

func TestLionControlBeforeDataAndWhilePaused(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, ws := tunnel(t, ctx)
	p := remote.NewPolicy(nil)
	encode := guacamole.Encode
	write := func(text string) {
		t.Helper()
		if err := ws.Write(ctx, websocket.MessageText, []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	want := func(f ...string) {
		t.Helper()
		kind, b, err := ws.Read(ctx)
		if err != nil || kind != websocket.MessageText || string(b) != encode(f...) {
			t.Fatalf("received %q, expected %v, err=%v", b, f, err)
		}
	}
	welcome := encode("jms_event", "session", `{"id":"sid","protocol":"rdp","action_permission":{"enable_connect":true,"enable_copy":true,"enable_paste":true,"clipboard_policy":{"paste":{"enabled":true,"text_limit":2}}}}`)
	write(welcome[:8])
	write(welcome[8:] + encode("size", "0", "2", "2") + encode("sync", "1"))
	touched := 0
	c, err := Open(ctx, client, "rdp", p, func() { touched++ })
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if p.AllowsClipboard(true, "hi") {
		t.Fatal("clipboard enabled without local consent")
	}
	p.EnableClipboard(true)
	if !p.AllowsClipboard(true, "hi") || p.AllowsClipboard(true, "big") {
		t.Fatal("server clipboard limit ignored")
	}
	display := remote.NewDisplay(nil)
	exit := make(chan error, 1)
	go func() { exit <- c.Receive(ctx, display) }()
	want("sync", "1")
	if display.Size().X != 2 {
		t.Fatal("lost post-session data")
	}
	send := func(e remote.Input) {
		t.Helper()
		if err := c.Send(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	control := func(event, data string, n int) {
		t.Helper()
		id := strconv.Itoa(n)
		write(encode("jms_event", event, data) + encode("sync", id))
		want("sync", id)
	}
	send(remote.Input{Kind: remote.Key, Keysym: 'a', Down: true})
	want("key", "97", "1")
	if m := c.Meter(); m.LatencyMS() != -1 || m.Received.Load() == 0 || m.Sent.Load() == 0 {
		t.Fatal("invalid tunnel metrics")
	}
	send(remote.Input{Kind: remote.Clipboard, Text: "hi"})
	want("clipboard", "0", "text/plain")
	want("blob", "0", base64.StdEncoding.EncodeToString([]byte("hi")))
	want("end", "0")
	display.SetClipboard("old")
	control("session_pause", "{}", 2)
	if !p.State().Paused || display.Clipboard() != "" {
		t.Fatal("stale permission or clipboard")
	}
	send(remote.Input{Kind: remote.Pointer, X: 123, Y: 321})
	send(remote.Input{Kind: remote.Clipboard, Text: "hi"})
	control("perm_expired", "{}", 3)
	control("session_resume", "{}", 4)
	send(remote.Input{Kind: remote.Key, Keysym: 'b', Down: true})
	if touched != 2 || p.State().Active() {
		t.Fatal("input or activity while expired", touched)
	}
	control("perm_valid", "{}", 5)
	send(remote.Input{Kind: remote.Release})
	want("key", "97", "0")
	control("session", `{"id":"sid","protocol":"rdp","action_permission":{"enable_connect":true,"enable_paste":false}}`, 6)
	if p.AllowsClipboard(true, "hi") || p.AllowsClipboard(false, "hi") {
		t.Fatal("stale clipboard grant")
	}
	send(remote.Input{Kind: remote.Clipboard, Text: "hi"})
	send(remote.Input{Kind: remote.Resize, X: 800, Y: 600})
	want("size", "800", "600")
	write(encode("jms_event", "session_terminate", "{}"))
	select {
	case err := <-exit:
		if err == nil {
			t.Fatal("lost termination reason")
		}
	case <-ctx.Done():
		t.Fatal("stuck after termination")
	}
}

func TestRejectMissingOrDeniedSession(t *testing.T) {
	for _, packet := range []string{
		guacamole.Encode("size", "0", "100", "100"),
		guacamole.Encode("jms_event", "session", `{"id":"s","protocol":"ssh","action_permission":{}}`),
		guacamole.Encode("jms_event", "session", `{"id":"s","action_permission":{"enable_connect":false}}`),
		guacamole.Encode("jms_event", "session", "{}"),
		guacamole.Encode("error", "sensitive error details", "769"),
	} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		client, peer := tunnel(t, ctx)
		if err := peer.Write(ctx, websocket.MessageText, []byte(packet)); err != nil {
			t.Fatal(err)
		}
		c, err := Open(ctx, client, "rdp", remote.NewPolicy(nil), nil)
		cancel()
		if err == nil || c != nil || strings.Contains(err.Error(), "sensitive") {
			t.Fatal("invalid or unsafe session result", err)
		}
	}
}
