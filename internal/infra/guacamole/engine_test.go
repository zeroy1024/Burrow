package guacamole

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"reflect"
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/internal/domain/remote"
)

func TestDecoderEverySplit(t *testing.T) {
	frames := [][]string{{"jms_event", "session", `{"name":"中;,.🖥"}`}, {"", "ping", "1234"}, {"sync", "42"}}
	var wire string
	for _, f := range frames {
		wire += Encode(f...)
	}
	for i := 0; i <= len(wire); i++ {
		var d Decoder
		var got [][]string
		for _, part := range []string{wire[:i], wire[i:]} {
			if err := d.Feed([]byte(part), func(f []string) error { got = append(got, f); return nil }); err != nil {
				t.Fatal(i, err)
			}
		}
		if err := d.Finish(); err != nil || !reflect.DeepEqual(got, frames) {
			t.Fatalf("split at %d: %v %q", i, err, got)
		}
	}
}
func TestDecoderRejectsUnboundedOrMalformed(t *testing.T) {
	for _, s := range []string{".;", "-1.;", "1.a:", "1.a", "2.a;", "10000000.x;", "1.\xff;", "1.\xe4\xb8;", strings.Repeat("0.,", 128) + "0.;"} {
		var d Decoder
		if d.Feed([]byte(s), func([]string) error { return nil }) == nil && d.Finish() == nil {
			t.Fatalf("accepted %q", s)
		}
	}
}
func FuzzDecode(f *testing.F) {
	for _, s := range []string{"4.sync,1.1;", "0.,4.ping,1.1;", Encode("v", "🥝;x,."), "7.x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > 1<<16 {
			return
		}
		var d Decoder
		var encoded strings.Builder
		handle := func(fields []string) error { encoded.WriteString(Encode(fields...)); return nil }
		for i := 0; i < len(s); i += 7 {
			if err := d.Feed([]byte(s[i:min(i+7, len(s))]), handle); err != nil {
				return
			}
		}
		if d.Finish() != nil {
			return
		}
		var other Decoder
		if err := other.Feed([]byte(encoded.String()), func([]string) error { return nil }); err != nil || other.Finish() != nil {
			t.Fatal("canonical parse failed")
		}
	})
}

func sendAll(t *testing.T, e *Engine, commands ...[]string) {
	t.Helper()
	for _, cmd := range commands {
		if err := e.Handle(cmd); err != nil {
			t.Fatal(cmd[0], err)
		}
	}
}
func pixelBlob(t *testing.T, c color.RGBA) string {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.SetRGBA(0, 0, c)
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}
func TestDrawOrderOnInterleavedStreams(t *testing.T) {
	var acks []string
	d := remote.NewDisplay(nil)
	e := New(d, remote.NewPolicy(nil), func(f ...string) error { acks = append(acks, Encode(f...)); return nil })
	red, green := color.RGBA{R: 255, A: 255}, color.RGBA{G: 255, A: 255}
	sendAll(t, e,
		[]string{"size", "0", "3", "1"},
		[]string{"img", "1", "12", "0", "image/png", "0", "0"},
		[]string{"copy", "0", "0", "0", "1", "1", "12", "0", "1", "0"},
		[]string{"img", "2", "12", "0", "image/png", "0", "0"},
		[]string{"blob", "2", pixelBlob(t, green)}, []string{"end", "2"},
		[]string{"sync", "1", "1"})
	if d.Pending() || len(acks) != 0 {
		t.Fatal("sync before all images are ready")
	}
	sendAll(t, e, []string{"blob", "1", pixelBlob(t, red)}, []string{"end", "1"})
	var frame *image.RGBA
	d.Present(func(f *image.RGBA) { frame = f })
	if frame == nil || frame.RGBAAt(0, 0) != green || frame.RGBAAt(1, 0) != red || len(acks) != 1 || acks[0] != Encode("sync", "1") {
		t.Fatal("bad order", frame, acks)
	}
	sendAll(t, e, []string{"transfer", "0", "0", "0", "2", "1", "3", "0", "1", "0"}, []string{"sync", "2"})
	d.Present(func(f *image.RGBA) { frame = f })
	if frame.RGBAAt(1, 0) != green || frame.RGBAAt(2, 0) != red {
		t.Fatal("overlapping copy")
	}
}
func TestClippingVisibleLayersOffscreenAndCursor(t *testing.T) {
	d := remote.NewDisplay(nil)
	e := New(d, remote.NewPolicy(nil), func(...string) error { return nil })
	red, blue := color.RGBA{R: 255, A: 255}, color.RGBA{B: 255, A: 255}
	sendAll(t, e, []string{"cursor", "0", "0", "-2", "0", "0", "64", "64"})
	if cur := d.Present(func(*image.RGBA) {}); cur == nil || !cur.Hidden {
		t.Fatal("initial transparent cursor")
	}
	sendAll(t, e,
		[]string{"size", "0", "4", "2"},
		[]string{"push", "0"}, []string{"rect", "0", "1", "0", "2", "1"}, []string{"clip", "0"},
		[]string{"rect", "0", "0", "0", "4", "2"}, []string{"cfill", "12", "0", "255", "0", "0", "255"}, []string{"pop", "0"},
		[]string{"png", "12", "-1", "0", "0", pixelBlob(t, blue)},
		[]string{"size", "1", "1", "1"}, []string{"copy", "-1", "0", "0", "1", "1", "14", "1", "0", "0"},
		[]string{"move", "1", "0", "2", "0", "3"}, []string{"cursor", "0", "0", "-1", "0", "0", "1", "1"}, []string{"sync", "9"})
	var frame *image.RGBA
	cur := d.Present(func(f *image.RGBA) { frame = f })
	if frame == nil || frame.RGBAAt(0, 0).A != 0 || frame.RGBAAt(1, 0) != red || frame.RGBAAt(2, 0) != blue || cur.Pixels.RGBAAt(0, 0) != blue {
		t.Fatal(frame, cur)
	}
	sendAll(t, e, []string{"dispose", "1"}, []string{"sync", "10"})
	d.Present(func(f *image.RGBA) { frame = f })
	if frame.RGBAAt(2, 0) != red {
		t.Fatal("stale layer")
	}
}
func TestEngineResourceLimitsAndClipboardEpoch(t *testing.T) {
	p := remote.NewPolicy(nil)
	p.EnableClipboard(true)
	p.SetGrants(remote.Grants{Copy: true})
	d := remote.NewDisplay(nil)
	e := New(d, p, func(...string) error { return nil })
	for _, cmd := range [][]string{{"size", "0", "8192", "8192"}, {"move", "2", "2", "0", "0", "1"}, {"rect", "0", "0", "0", "-1", "1"}, {"cursor", "0", "0", "0", "0", "0", "513", "1"}, {"img", "1", "12", "0", "text/plain", "0", "0"}, {"img", "1"}, {"png", "0", "0", "0", "0", "!!!"}, {"sync", "one"}, {"copy", "-45", "0", "0", "1", "1", "0", "0", "0", "0"}} {
		if err := e.Handle(cmd); err == nil {
			t.Fatal("accepted", cmd)
		}
	}
	sendAll(t, e, []string{"clipboard", "9", "text/plain"}, []string{"blob", "9", "SGk="})
	p.Pause(true)
	p.Pause(false)
	sendAll(t, e, []string{"end", "9"})
	if d.Clipboard() != "" {
		t.Fatal("revoked stream reappeared")
	}
	sendAll(t, e, []string{"clipboard", "9", "text/plain"}, []string{"blob", "9", "SGk="}, []string{"end", "9"})
	if d.Clipboard() != "Hi" {
		t.Fatal("missing clipboard")
	}
	for i := range 32 {
		sendAll(t, e, []string{"img", fmt.Sprint(i), "12", "0", "image/png", "0", "0"})
	}
	if e.Handle([]string{"img", "32", "12", "0", "image/png", "0", "0"}) != ErrLimit {
		t.Fatal("stream count unbounded")
	}
}
