//go:build remote_p0

package remotep0

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"
)

// Exercise the same headless bitmap path for both protocols.
func assertSurface(t *testing.T, frame image.Image) {
	t.Helper()
	bitmap := ui.NewBitmap(image.NewRGBA(frame.Bounds())).Pixelated()
	bitmap.Update(frame)
	shown := ui.Render(func(c *ui.Context) { ui.Image(c, bitmap).Fill() }, 64, 32, 1)
	if shown.RGBAAt(16, 16) != (color.RGBA{255, 0, 0, 255}) || shown.RGBAAt(48, 16) != (color.RGBA{0, 255, 0, 255}) {
		t.Fatalf("surface colors %v %v", shown.RGBAAt(16, 16), shown.RGBAAt(48, 16))
	}
}

func guac(fields ...string) string {
	var parts []string
	for _, s := range fields {
		parts = append(parts, fmt.Sprintf("%d.%s", utf8.RuneCountInString(s), s))
	}
	return strings.Join(parts, ",") + ";"
}

// Read a bounded fixture batch. Element lengths count Unicode characters.
// Delimiters inside a JSON value must not terminate it.
func parseGuac(s string, dispatch func([]string) error) error {
	bad := errors.New("invalid guacamole batch")
	if s == "" || len(s) > 1<<20 || !utf8.ValidString(s) {
		return bad
	}
	var args []string
	for s != "" {
		prefix, rest, ok := strings.Cut(s, ".")
		if !ok || len(prefix) > 7 || len(args) >= 16 {
			return bad
		}
		n, err := strconv.ParseUint(prefix, 10, 32)
		if err != nil || n > uint64(len(rest)) {
			return bad
		}
		pos := 0
		for ; n > 0; n-- {
			_, size := utf8.DecodeRuneInString(rest[pos:])
			if size == 0 {
				return bad
			}
			pos += size
		}
		if pos >= len(rest) {
			return bad
		}
		args = append(args, rest[:pos])
		switch rest[pos] {
		case ';':
			if err := dispatch(args); err != nil {
				return err
			}
			args = nil
		case ',':
		default:
			return bad
		}
		s = rest[pos+1:]
	}
	if len(args) > 0 {
		return bad
	}
	return nil
}

type lionState struct {
	active, paused, expired, paste bool
	frame                          image.Image
}

func (s *lionState) allowPaste() bool { return s.active && s.paste && !s.paused && !s.expired }

func (s *lionState) apply(a []string) error {
	switch a[0] {
	case "jms_event":
		var event struct {
			Action struct {
				Paste bool `json:"enable_paste"`
			} `json:"action_permission"`
		}
		if len(a) != 3 || json.Unmarshal([]byte(a[2]), &event) != nil {
			return errors.New("bad event")
		}
		switch a[1] {
		case "session":
			s.active = true
			s.paste = event.Action.Paste
		case "session_pause":
			s.paused = true
		case "session_resume":
			s.paused = false
		case "perm_expired":
			s.expired = true
		case "perm_valid":
			s.expired = false
		default:
			return errors.New("unsupported event")
		}
	case "png":
		// Legacy Guacamole png instruction, SRC_OVER, layer 0, origin only.
		if len(a) != 6 || a[1] != "14" || a[2] != "0" || a[3] != "0" || a[4] != "0" {
			return errors.New("unsupported drawing operation")
		}
		b, err := base64.StdEncoding.DecodeString(a[5])
		if err != nil {
			return err
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(b))
		if err != nil || cfg.Width != 2 || cfg.Height != 1 {
			return errors.New("unexpected PNG size")
		}
		s.frame, err = png.Decode(bytes.NewReader(b))
		return err
	default:
		return errors.New("unsupported instruction")
	}
	return nil
}

func TestLion(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 2, 1))
	copy(img.Pix, []byte{255, 0, 0, 255, 0, 255, 0, 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	batch := guac("jms_event", "session", `{"name":"主机;A","action_permission":{"enable_paste":true}}`) +
		guac("png", "14", "0", "0", "0", base64.StdEncoding.EncodeToString(buf.Bytes())) +
		guac("jms_event", "session_pause", "{}") + guac("sync", "123")
	var state lionState
	exchange(t, "/koko/lion/ws/", "guacamole", func(ctx context.Context, c *websocket.Conn) error {
		if err := c.Write(ctx, websocket.MessageText, []byte(batch)); err != nil {
			return err
		}
		typ, b, err := c.Read(ctx)
		if err != nil {
			return err
		}
		if typ != websocket.MessageText || string(b) != "4.sync,3.123;" {
			return errors.New("invalid sync")
		}
		return nil
	}, func(ctx context.Context, c *websocket.Conn) error {
		typ, b, err := c.Read(ctx)
		if err != nil {
			return err
		}
		if typ != websocket.MessageText {
			return errors.New("expected text")
		}
		return parseGuac(string(b), func(a []string) error {
			if a[0] == "sync" && len(a) == 2 {
				if state.frame == nil || !state.paused || state.allowPaste() {
					return errors.New("incomplete update before sync")
				}
				return c.Write(ctx, websocket.MessageText, []byte(guac("sync", a[1])))
			}
			return state.apply(a)
		})
	})
	if state.frame == nil {
		t.Fatal("missing desktop")
	}
	assertSurface(t, state.frame)
	for _, tc := range []struct {
		event   string
		allowed bool
	}{{"session_resume", true}, {"perm_expired", false}, {"session_pause", false}, {"perm_valid", false}, {"session_resume", true}} {
		if err := state.apply([]string{"jms_event", tc.event, "{}"}); err != nil || state.allowPaste() != tc.allowed {
			t.Fatal(tc.event, err)
		}
	}
}
func TestRejectGuac(t *testing.T) {
	for _, bad := range []string{"4.sync,3.12;", "9.a;", "1.a,", "10000000.b;", "1.\xff;"} {
		if parseGuac(bad, func([]string) error { return nil }) == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
