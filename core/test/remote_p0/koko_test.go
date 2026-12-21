//go:build remote_p0

package remotep0

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/zeroy1024/Burrow/core/internal/infra/koko"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Only connects to an ephemeral loopback TLS server. Always join both peers.
type peer func(context.Context, *websocket.Conn) error

func exchange(t *testing.T, path, protocol string, server, client peer) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	mux := http.NewServeMux()
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{protocol}})
		if err == nil {
			c.SetReadLimit(1 << 20)
			err = server(ctx, c)
			c.CloseNow()
		}
		done <- err
	})
	site := httptest.NewTLSServer(mux)
	defer site.Close()
	c, _, err := websocket.Dial(ctx, "wss"+site.URL[len("https"):]+path, &websocket.DialOptions{HTTPClient: site.Client(), Subprotocols: []string{protocol}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if c.Subprotocol() != protocol {
		t.Fatal("no protocol agreement")
	}
	c.SetReadLimit(1 << 20)
	err = client(ctx, c)
	c.CloseNow()
	if err != nil {
		t.Error("client:", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Error("peer:", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

// Luna 26afc7c, ui/koko/composables/terminal/envelope.ts
func envelope(kind byte, payload []byte) []byte {
	b := binary.BigEndian.AppendUint32([]byte{1, kind}, uint32(len(payload)))
	return append(b, payload...)
}

func payload(b []byte, kind byte) ([]byte, error) {
	if len(b) < 6 || b[0] != 1 || b[1] != kind || len(b) > 6+10<<20 || binary.BigEndian.Uint32(b[2:]) != uint32(len(b)-6) {
		return nil, errors.New("invalid Koko envelope")
	}
	return b[6:], nil
}

func output(b []byte, id uint32) ([]byte, error) {
	p, err := payload(b, 2)
	if err != nil || len(p) < 4 || id == 0 || binary.BigEndian.Uint32(p) != id {
		return nil, errors.New("unexpected terminal output")
	}
	return p[4:], nil
}

func kokoPeer(ctx context.Context, c *websocket.Conn) error {
	if err := c.Write(ctx, websocket.MessageBinary, envelope(3, []byte(`{"command":"CONNECT","params":{"type":"CONNECT","data":"{}"}}`))); err != nil {
		return err
	}
	typ, b, err := c.Read(ctx)
	if err != nil {
		return err
	}
	p, err := payload(b, 6)
	var create struct {
		RequestID string
		Params    struct {
			Type       string
			Cols, Rows int
		}
	}
	if err != nil || typ != websocket.MessageBinary || json.Unmarshal(p, &create) != nil || create.RequestID == "" || create.Params.Type != "primary" || create.Params.Cols != 80 || create.Params.Rows != 24 {
		return errors.New("missing primary terminal request")
	}
	if err = c.Write(ctx, websocket.MessageBinary, envelope(3, []byte(fmt.Sprintf(`{"command":"created","terminalId":7,"requestId":%q}`, create.RequestID)))); err != nil {
		return err
	}
	typ, b, err = c.Read(ctx)
	if err != nil {
		return err
	}
	if typ != websocket.MessageBinary || !bytes.Equal(b, []byte{1, 1, 0, 0, 0, 5, 0, 0, 0, 7, 'x'}) {
		return fmt.Errorf("wrong key frame %x", b)
	}
	return c.Write(ctx, websocket.MessageBinary, []byte{1, 2, 0, 0, 0, 7, 0, 0, 0, 7, 0xe4, 0xb8, 0xad})
}

func kokoClient(ctx context.Context, c *websocket.Conn) error {
	stream, err := koko.Open(ctx, c, 80, 24, nil)
	if err != nil {
		return err
	}
	defer stream.Close()
	if _, err = stream.Write([]byte("x")); err != nil {
		return err
	}
	var buf [3]byte
	if _, err = io.ReadFull(stream, buf[:]); err != nil {
		return err
	}
	if string(buf[:]) != "中" {
		return errors.New("invalid terminal bytes")
	}
	return nil
}

func TestKoko(t *testing.T) {
	exchange(t, "/koko/ws/terminal/", "JMS-KOKO", kokoPeer, kokoClient)
}
func TestRejectKokoFrames(t *testing.T) {
	for _, bad := range [][]byte{{1}, {1, 2, 0, 0, 0, 5, 0, 0, 0, 7}, envelope(2, []byte{0, 0, 0, 8}), envelope(3, []byte{0, 0, 0, 7})} {
		if _, err := output(bad, 7); err == nil {
			t.Fatalf("accepted %x", bad)
		}
	}
}
