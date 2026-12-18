//go:build desktopintegration

package rdp

import (
	"context"
	"crypto/tls"
	"image"
	"image/color"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
	"github.com/zeroy1024/Burrow/test/fixtures/desktop"
)

func TestDockerXRDP(t *testing.T) {
	for _, backend := range []string{"xrdp", "xrdp-tls10"} {
		t.Run(backend, func(t *testing.T) { testXRDP(t, backend) })
	}
}

func testXRDP(t *testing.T, backend string) {
	api, err := loadLibrary(os.Getenv("BURROW_RDP_LIB"))
	if err != nil {
		t.Fatal(err)
	}
	f := desktop.Start(t, backend)
	sh := func(script string) string { return desktop.Docker(t, "exec", f.ID, "sh", "-c", script) }
	sh(`for i in $(seq 1 100);do if grep -qi ':0D3D .* 0A ' /proc/net/tcp*;then exit 0;fi;sleep .1;done;exit 1`)
	pin := strings.Fields(sh(`openssl x509 -in /etc/xrdp/cert.pem -outform DER | sha256sum`))[0]
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	opts := Options{Host: "127.0.0.1", User: "desktop", Width: 1024, Height: 768, Policy: remote.NewPolicy(nil)}
	opts.Settings.DisplayOptions = profile.DisplayOptions{CertificateSHA256: pin, Clipboard: "both"}
	opts.Policy.SetGrants(remote.Grants{Copy: true, Paste: true})
	opts.Policy.EnableClipboard(true)
	asked := 0
	opts.Password = func(context.Context) (string, error) { asked++; return f.Password, nil }
	dial := func() net.Conn {
		conn, err := new(net.Dialer).DialContext(ctx, "tcp", f.Address)
		if err != nil {
			t.Fatal(err)
		}
		return conn
	}
	legacy := backend == "xrdp-tls10"
	if legacy {
		strict := opts
		strict.Settings.Security = "tls"
		if c, err := api.open(ctx, dial(), strict); err == nil {
			c.Close()
			t.Fatal("TLS 1.0 allowed without opt-in")
		} else if !errcode.IsCode(err, "rdpLegacyTLSRequired") {
			t.Fatal("expected per-host legacy TLS guidance", err)
		} else {
			t.Log("default refused TLS 1.0:", err)
		}
		opts.Settings.LegacyTLS = true
	}
	if c, err := api.open(ctx, dial(), opts); err == nil {
		c.Close()
		t.Fatal("NLA fallback")
	}
	opts.Settings.Security = "tls"
	opts.Settings.CertificateSHA256 = strings.Repeat("0", 64)
	if c, err := api.open(ctx, dial(), opts); err == nil {
		c.Close()
		t.Fatal("bad pin allowed")
	} else if !errcode.IsCode(err, "desktopCertificateChanged") {
		t.Fatal("unexpected pin failure", err)
	}
	if asked != 0 {
		t.Fatal("password requested before server verification")
	}
	opts.Settings.CertificateSHA256 = pin
	start := time.Now()
	c, err := api.open(ctx, dial(), opts)
	if err != nil {
		t.Fatal("open", err, "prompt count", asked)
	}
	defer c.Close()
	version := c.conn.(*opensslConn).version
	t.Log("negotiated", tls.VersionName(version))
	if legacy && version != tls.VersionTLS10 || !legacy && version < tls.VersionTLS12 {
		t.Fatal("unexpected TLS version", version)
	}
	if asked != 1 {
		t.Fatal("replayed credentials")
	}
	t.Logf("active after %s, capabilities %d", time.Since(start), c.capabilities)
	// Hold the reader until the blank check has run against the newly
	// activated, untouched canvas. The same check must be silent after paint.
	checkRedraw := func(want bool) {
		t.Helper()
		c.mu.Lock()
		capable := c.capabilities&4 != 0
		result, err := c.invoke(redrawBlank, nil)
		c.mu.Unlock()
		if !capable || err != nil || (result.length > 0) != want {
			t.Fatalf("blank recovery capable=%v bytes=%d want redraw=%v err=%v", capable, result.length, want, err)
		}
	}
	checkRedraw(true)
	wake := make(chan struct{}, 1)
	d := remote.NewDisplay(func() {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	exit := make(chan error, 1)
	go func() { exit <- c.Receive(ctx, d) }()
	var size image.Point
	var sample color.RGBA
	wait := func(match func() bool) {
		t.Helper()
		for !match() {
			select {
			case <-wake:
				d.Present(func(img *image.RGBA) { size = img.Rect.Size(); sample = img.RGBAAt(10, 10) })
			case err := <-exit:
				t.Fatal("decoder stopped", err)
			case <-ctx.Done():
				t.Fatal("frame timeout", size, sample)
			}
		}
	}
	wait(func() bool { return size == image.Pt(1024, 768) })
	t.Logf("first frame after %s", time.Since(start))
	run := func(script string) string {
		t.Helper()
		return desktop.Docker(t, "exec", "-u", "desktop", "-e", "DISPLAY=:10", f.ID, "sh", "-c", script)
	}
	run(`for i in $(seq 1 100); do if xdpyinfo >/dev/null 2>&1 && xprop -root _NET_SUPPORTING_WM_CHECK | grep -q 'window id'; then exit 0;fi;sleep .1;done;exit 1`)
	run(`xsetroot -solid '#285073'`)
	wait(func() bool { return sample == (color.RGBA{40, 80, 115, 255}) })
	checkRedraw(false)
	send := func(e remote.Input) {
		t.Helper()
		if err := c.Send(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if !c.CanRefresh() {
		t.Fatal("refresh not negotiated")
	}
	send(remote.Input{Kind: remote.Refresh})
	sample = color.RGBA{}
	wait(func() bool { return sample == (color.RGBA{40, 80, 115, 255}) })
	if asked != 1 {
		t.Fatal("refresh reauthenticated")
	}
	send(remote.Input{Kind: remote.Pointer, X: 121, Y: 183})
	run(`for i in $(seq 1 40);do if xdotool getmouselocation | grep -q 'x:121 y:183';then exit 0;fi;sleep .05;done;exit 1`)
	desktop.Docker(t, "exec", "-d", "-u", "desktop", "-e", "DISPLAY=:10", f.ID, "sh", "-c", `exec stdbuf -oL xev -name BurrowEvents -event keyboard >/tmp/rdp-inputs 2>&1`)
	run(`for i in $(seq 1 80);do if id=$(xdotool search --name BurrowEvents | head -1) && [ -n "$id" ] && xdotool windowmap "$id" windowfocus "$id" 2>/dev/null && [ "$(xdotool getwindowfocus -f)" = "$id" ];then exit 0;fi;sleep .05;done;xwininfo -name BurrowEvents >&2;xdotool getwindowfocus -f >&2;ps -C openbox -o stat,wchan >&2;cat /tmp/rdp-inputs >&2;exit 1`)
	for _, down := range []bool{true, false} {
		send(remote.Input{Kind: remote.Key, Keysym: 'x', Scan: 45, Down: down})
	}
	run(`for i in $(seq 1 40);do if grep -q KeyRelease /tmp/rdp-inputs && grep -q 'keysym 0x78' /tmp/rdp-inputs;then exit 0;fi;sleep .05;done;cat /tmp/rdp-inputs >&2;exit 1`)
	t.Log("key and pointer verified")
	send(remote.Input{Kind: remote.Resize, X: 960, Y: 640})
	run(`for i in $(seq 1 50);do if xdpyinfo|grep -q "960x640 pixels";then xsetroot -solid "#336699"; exit 0;fi;sleep .05;done;exit 1`)
	wait(func() bool { return size == image.Pt(960, 640) && sample == (color.RGBA{51, 102, 153, 255}) })
	t.Log("resized and repainted")
	send(remote.Input{Kind: remote.Clipboard, Text: "Burrow-\u4e2d\u6587"})
	got := run(`for i in $(seq 1 20);do if text=$(python3 /usr/local/bin/clipboard.py 2>/dev/null) && [ -n "$text" ];then printf '%s' "$text";exit 0;fi;sleep .1;done;exit 1`)
	if got != "Burrow-\u4e2d\u6587" {
		t.Fatalf("wrong remote text %q", got)
	}
	desktop.Docker(t, "exec", "-d", "-u", "desktop", "-e", "DISPLAY=:10", f.ID, "python3", "/usr/local/bin/clipboard.py", "\u4e2d\u6587-Return")
	for until := time.Now().Add(3 * time.Second); d.Clipboard() != "\u4e2d\u6587-Return"; {
		if time.Now().After(until) {
			t.Fatalf("wrong local text %q", d.Clipboard())
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Log("bidirectional Unicode clipboard verified")
	c.Close()
	select {
	case <-exit:
	case <-time.After(time.Second):
		t.Fatal("read did not exit")
	}
}
