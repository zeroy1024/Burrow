//go:build desktopintegration

package lion

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/zeroy1024/Burrow/core/domain/remote"
	"github.com/zeroy1024/Burrow/core/internal/infra/guacamole"
	"github.com/zeroy1024/Burrow/core/testkit/desktop"
)

// Only the relay below is a stand-in for Koko. Display traffic, key handling
// and pointer input are exercised through Apache guacd and real X servers.
func guacdHandshake(t *testing.T, ctx context.Context, addr, proto, password string) net.Conn {
	t.Helper()
	conn, err := new(net.Dialer).DialContext(ctx, "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	send := func(f ...string) {
		if _, err := io.WriteString(conn, guacamole.Encode(f...)); err != nil {
			t.Fatal(err)
		}
	}
	read := func(want string) []string {
		var d guacamole.Decoder
		var data [1]byte
		var fields []string
		for fields == nil {
			if _, err := io.ReadFull(conn, data[:]); err != nil {
				t.Fatal(want, err)
			}
			if err := d.Feed(data[:], func(f []string) error { fields = f; return nil }); err != nil {
				t.Fatal(err)
			}
		}
		if fields[0] != want {
			t.Fatalf("guacd: expected %s, received %q", want, fields[0])
		}
		return fields[1:]
	}
	send("select", proto)
	args := read("args")
	send("size", "1024", "768", "96")
	send("audio")
	send("video")
	send("image", "image/png", "image/jpeg")
	send("timezone", "UTC")
	send("name", "Burrow test")
	settings := map[string]string{"hostname": "127.0.0.1", "password": password, "port": "5900"}
	if proto == "rdp" {
		settings["port"], settings["username"] = "3389", "desktop"
		// Only for the ephemeral xrdp peer sharing this exact namespace.
		settings["security"], settings["ignore-cert"] = "tls", "true"
		settings["resize-method"] = "display-update"
		settings["color-depth"] = "32"
		settings["force-lossless"] = "true"
		settings["disable-gfx"] = "true"
	}
	connect := []string{"connect"}
	for _, key := range args {
		if strings.HasPrefix(key, "VERSION_") {
			connect = append(connect, key)
		} else {
			connect = append(connect, settings[key])
		}
	}
	send(connect...)
	read("ready")
	conn.SetDeadline(time.Time{})
	return conn
}

func TestGuacdProxy(t *testing.T) {
	for _, proto := range []string{"vnc", "rdp"} {
		t.Run(proto, func(t *testing.T) {
			backend, display := "tiger", "DISPLAY=:1"
			if proto == "rdp" {
				backend, display = "xrdp", "DISPLAY=:10"
			}
			fixture, addr := desktop.Proxy(t, backend)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			upstream := guacdHandshake(t, ctx, addr, proto, fixture.Password)
			var opMu sync.Mutex
			var last string
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"guacamole"}})
				if err != nil {
					return
				}
				defer ws.CloseNow()
				defer upstream.Close()
				welcome := guacamole.Encode("jms_event", "session", fmt.Sprintf(`{"id":"fixture","protocol":"%s","action_permission":{"enable_connect":true,"enable_copy":true,"enable_paste":true}}`, proto))
				if err = ws.Write(ctx, websocket.MessageText, []byte(welcome)); err != nil {
					return
				}
				go func() {
					defer upstream.Close()
					for {
						_, b, err := ws.Read(ctx)
						if err != nil {
							return
						}
						if _, err = upstream.Write(b); err != nil {
							return
						}
					}
				}()
				var parser guacamole.Decoder
				buf := make([]byte, 16384)
				for {
					n, err := upstream.Read(buf)
					if err != nil {
						return
					}
					err = parser.Feed(buf[:n], func(f []string) error {
						opMu.Lock()
						last = f[0]

						opMu.Unlock()
						return ws.Write(ctx, websocket.MessageText, []byte(guacamole.Encode(f...)))
					})
					if err != nil {
						return
					}
				}
			}))
			defer server.Close()
			socket, _, err := websocket.Dial(ctx, "wss"+strings.TrimPrefix(server.URL, "https"), &websocket.DialOptions{HTTPClient: server.Client(), Subprotocols: []string{"guacamole"}})
			if err != nil {
				t.Fatal(err)
			}
			policy := remote.NewPolicy(nil)
			peer, err := Open(ctx, socket, proto, policy, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			wake := make(chan struct{}, 1)
			d := remote.NewDisplay(func() {
				select {
				case wake <- struct{}{}:
				default:
				}
			})
			done := make(chan error, 1)
			go func() { done <- peer.Receive(ctx, d) }()
			var size image.Point
			var sample color.RGBA
			wait := func(ready func() bool) {
				t.Helper()
				for !ready() {
					select {
					case <-ctx.Done():
						t.Fatal("timeout", size, sample)
					case err := <-done:
						opMu.Lock()
						op := last
						opMu.Unlock()
						t.Fatal("receive", err, "last relay opcode", op)
					case <-wake:
						d.Present(func(img *image.RGBA) { size = img.Rect.Size(); sample = img.RGBAAt(10, 10) })
					}
				}
			}
			wait(func() bool { return size == image.Pt(1024, 768) })
			t.Log(proto, "first frame", size)
			command := func(script string) {
				t.Helper()
				desktop.Docker(t, "exec", "-u", "desktop", "-e", display, fixture.ID, "sh", "-c", script)
			}
			command(`for i in $(seq 1 100);do if xprop -root _NET_SUPPORTING_WM_CHECK 2>/dev/null |grep -q 'window id';then xsetroot -solid '#345678';exit $?;fi;sleep .1;done;exit 1`)
			wait(func() bool { return sample == (color.RGBA{0x34, 0x56, 0x78, 255}) })
			send := func(e remote.Input) {
				t.Helper()
				if err := peer.Send(ctx, e); err != nil {
					t.Fatal(err)
				}
			}
			send(remote.Input{Kind: remote.Pointer, X: 135, Y: 204})
			command(`for i in $(seq 1 50);do if xdotool getmouselocation|grep -q 'x:135 y:204';then exit 0;fi;sleep .1;done;exit 1`)
			desktop.Docker(t, "exec", "-d", "-u", "desktop", "-e", display, fixture.ID, "sh", "-c", `exec stdbuf -oL xev -name BurrowGuac -event keyboard >/tmp/guac-keys`)
			command(`for i in $(seq 1 50);do if id=$(xdotool search --name BurrowGuac|head -1) && [ -n "$id" ] && xdotool windowmap "$id" windowfocus "$id" 2>/dev/null && [ "$(xdotool getwindowfocus -f)" = "$id" ];then exit 0;fi;sleep .1;done;exit 1`)
			send(remote.Input{Kind: remote.Key, Keysym: 'g', Down: true})
			send(remote.Input{Kind: remote.Release})
			command(`for i in $(seq 1 50);do if grep -q 'keysym 0x67' /tmp/guac-keys && grep -q KeyRelease /tmp/guac-keys;then exit 0;fi;sleep .1;done;exit 1`)
			t.Log(proto, "color, mouse, key down and release verified")
			peer.Close()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("reader blocked")
			}
		})
	}
}
