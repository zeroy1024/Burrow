package koko

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
)

func frame(kind byte, body []byte) []byte {
	return append(binary.BigEndian.AppendUint32([]byte{1, kind}, uint32(len(body))), body...)
}

func TestStream(t *testing.T) {
	for _, tc := range []string{"roundtrip", "wrongID", "canceled", "badRequestID"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			sockets := make(chan *websocket.Conn, 1)
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{Protocol}})
				if err != nil {
					t.Error(err)
					return
				}
				sockets <- c
			}))
			defer srv.Close()
			wire, _, err := websocket.Dial(ctx, strings.Replace(srv.URL, "https", "wss", 1), &websocket.DialOptions{HTTPClient: srv.Client(), Subprotocols: []string{Protocol}})
			if err != nil {
				t.Fatal(err)
			}
			peer := <-sockets
			defer peer.CloseNow()
			send := func(kind byte, body []byte) {
				t.Helper()
				if err := peer.Write(ctx, websocket.MessageBinary, frame(kind, body)); err != nil {
					t.Fatal(err)
				}
			}
			read := func(want byte) []byte {
				t.Helper()
				typ, b, err := peer.Read(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if typ != websocket.MessageBinary || len(b) < 6 || b[0] != 1 || b[1] != want || int(binary.BigEndian.Uint32(b[2:])) != len(b)-6 {
					t.Fatalf("bad client frame %x", b)
				}
				return b[6:]
			}
			changes := make(chan struct{}, 16)
			var s *Stream
			ready := make(chan error, 1)
			go func() { var e error; s, e = Open(ctx, wire, 80, 24, func() { changes <- struct{}{} }); ready <- e }()
			send(3, []byte(`{"command":"CONNECT","params":{"data":"{}"}}`))
			var req struct{ RequestID string }
			if json.Unmarshal(read(6), &req) != nil || req.RequestID == "" {
				t.Fatal("bad primary request")
			}
			if tc == "badRequestID" {
				req.RequestID = "other"
			}
			send(3, []byte(`{"command":"created","terminalId":42,"requestId":"`+req.RequestID+`"}`))
			err = <-ready
			if tc == "badRequestID" {
				if err == nil {
					t.Fatal("accepted foreign terminal")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			<-changes
			if tc == "wrongID" {
				send(2, []byte{0, 0, 0, 41, '!'})
				if err := s.Wait(); err != errFrame {
					t.Fatalf("foreign output: %v", err)
				}
				return
			}
			if tc == "canceled" {
				send(2, []byte{0, 0, 0, 42, '!'})
				cancel()
				select {
				case <-s.done:
				case <-time.After(time.Second):
					t.Fatal("blocked on unread output")
				}
				return
			}
			send(3, []byte(`{"command":"TERMINAL_SESSION_PAUSE","terminalId":42}`))
			select {
			case <-changes:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if _, err = s.Write([]byte("suppressed")); err != nil {
				t.Fatal(err)
			}
			send(3, []byte(`{"command":"PING"}`))
			var pong control
			if json.Unmarshal(read(3), &pong) != nil || pong.Command != "PONG" {
				t.Fatal("missing pong")
			}
			send(3, []byte(`{"command":"TERMINAL_SESSION_RESUME","terminalId":42}`))
			select {
			case <-changes:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if _, err = s.Write([]byte("abc")); err != nil {
				t.Fatal(err)
			}
			if b := read(1); len(b) != 7 || binary.BigEndian.Uint32(b) != 42 || string(b[4:]) != "abc" {
				t.Fatalf("input %x", b)
			}
			if err = s.Resize(100, 32); err != nil {
				t.Fatal(err)
			}
			var resize control
			if json.Unmarshal(read(3), &resize) != nil || resize.ID != 42 || resize.Command != "TERMINAL_RESIZE" || resize.Params.Data != `{"cols":100,"rows":32}` {
				t.Fatal("invalid resize")
			}
			send(2, []byte{0, 0, 0, 42, 'a', 'b'})
			send(7, []byte(`{"terminalId":42}`))
			data, err := io.ReadAll(s)
			if err != nil || string(data) != "ab" || s.Wait() != nil {
				t.Fatal(string(data), err)
			}
		})
	}
}

func FuzzEnvelope(f *testing.F) {
	f.Add([]byte{1, 2, 0, 0, 0, 4, 0, 0, 0, 7})
	f.Add([]byte{1})
	f.Fuzz(func(t *testing.T, b []byte) {
		kind, p, err := parseEnvelope(b)
		if err == nil && (kind != b[1] || len(p)+6 != len(b) || len(p) > maxPayload) {
			t.Fatal("inconsistent frame")
		}
	})
}

func TestTerminalPermissionsAndSessionMetadata(t *testing.T) {
	s := &Stream{id: 11, policy: remote.NewPolicy(nil)}
	control := func(name, data string) {
		t.Helper()
		msg := control{Command: name, ID: 11}
		msg.Params.Data = data
		if err := s.control(t.Context(), msg); err != nil {
			t.Fatal(err)
		}
	}
	control("CONNECT", `{"permission":{"actions":["connect","copy","paste"]},"clipboard_policy":{"copy":{"text_limit":2},"paste":{"enabled":false}}}`)
	if s.policy.AllowsClipboard(false, "go") {
		t.Fatal("clipboard must start off")
	}
	s.policy.EnableClipboard(true)
	before := s.policy.State()
	control("TERMINAL_SESSION", `{"id":"session"}`)
	if s.policy.State() != before || !s.policy.AllowsClipboard(false, "go") || s.policy.AllowsClipboard(false, "gox") || s.policy.AllowsClipboard(true, "go") {
		t.Fatal("bad clipboard permissions")
	}
	control("TERMINAL_SESSION", `{"permission":{"actions":["connect","paste"]}}`)
	if s.policy.AllowsClipboard(false, "go") || s.policy.AllowsClipboard(true, "go") {
		t.Fatal("lost denial")
	}
	control("TERMINAL_SESSION", `{"clipboard_policy":{"paste":{"enabled":true,"perm_allowed":true}}}`)
	if s.policy.AllowsClipboard(false, "go") || !s.policy.AllowsClipboard(true, "go") {
		t.Fatal("lost grant update")
	}
}
