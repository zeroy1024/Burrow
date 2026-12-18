//go:build desktopintegration

package vnc

import (
	"context"
	"crypto/x509"
	"fmt"
	"image"
	"image/color"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
	"github.com/zeroy1024/Burrow/internal/infra/desktoptls"
	"github.com/zeroy1024/Burrow/test/fixtures/desktop"
)

func TestDockerVNC(t *testing.T) {
	for _, backend := range []string{"tiger", "x11"} {
		t.Run(backend, func(t *testing.T) {
			fixture := desktop.Start(t, backend)
			id, address, password := fixture.ID, fixture.Address, fixture.Password
			desktop.Docker(t, "exec", id, "sh", "-c", `for i in $(seq 1 100); do if grep -qi ':170C .* 0A ' /proc/net/tcp && DISPLAY=:1 xdotool search --class XTerm >/dev/null; then exit 0;fi; sleep 0.1;done;exit 1`)
			for i, encoding := range []string{"raw", "hextile", "zrle", "tight", "auto"} {
				if !t.Run(encoding, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
					defer cancel()
					conn, err := new(net.Dialer).DialContext(ctx, "tcp", address)
					if err != nil {
						t.Fatal(err)
					}
					policy := remote.NewPolicy(nil)
					c, err := Open(ctx, conn, Options{Host: "127.0.0.1", Password: func(context.Context) (string, error) { return password, nil }, Policy: policy, Settings: profile.VNCOptions{Encoding: encoding}})
					if err != nil {
						t.Fatal(err)
					}
					defer c.Close()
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
								t.Fatalf("timeout %v sample=%v", size, sample)
							}
						}
					}
					wait(func() bool { return size.X > 0 })
					t.Logf("%s %s: first frame %v", backend, encoding, size)
					for j := 0; j < 2; j++ {
						want := color.RGBA{uint8(40 + 20*j + i), 80, 115, 255}
						desktop.Docker(t, "exec", "-e", "DISPLAY=:1", id, "xsetroot", "-solid", fmt.Sprintf("#%02x%02x%02x", want.R, want.G, want.B))
						wait(func() bool { return sample == want })
					}
					if err := c.Send(ctx, remote.Input{Kind: remote.Pointer, X: 121 + i, Y: 183}); err != nil {
						t.Fatal(err)
					}
					where := desktop.Docker(t, "exec", "-e", "DISPLAY=:1", id, "xdotool", "getmouselocation", "--shell")
					if !strings.Contains(where, "X="+strconv.Itoa(121+i)+"\nY=183") {
						t.Fatal(where)
					}
					if i == 0 {
						desktop.Docker(t, "exec", "-d", "-e", "DISPLAY=:1", id, "sh", "-c", `exec stdbuf -oL xev -name BurrowEvents -event keyboard >/tmp/inputs`)
						desktop.Docker(t, "exec", "-e", "DISPLAY=:1", id, "sh", "-c", `xdotool search --sync --onlyvisible --name BurrowEvents windowfocus --sync`)
						for _, down := range []bool{true, false} {
							if err = c.Send(ctx, remote.Input{Kind: remote.Key, Keysym: 'x', Down: down}); err != nil {
								t.Fatal(err)
							}
						}
						desktop.Docker(t, "exec", id, "sh", "-c", `for i in $(seq 1 40);do if grep -q KeyRelease /tmp/inputs && grep -q 'keysym 0x78' /tmp/inputs;then exit 0;fi;sleep .05;done;cat /tmp/inputs >&2;exit 1`)
					}
					if backend == "tiger" && encoding == "auto" {
						if err = c.Send(ctx, remote.Input{Kind: remote.Resize, X: 960, Y: 640}); err != nil {
							t.Fatal(err)
						}
						wait(func() bool { return size == image.Pt(960, 640) })
					}
					c.Close()
					select {
					case <-exit:
					case <-time.After(time.Second):
						t.Fatal("receive loop did not exit")
					}
				}) {
					break
				}
			}
		})
	}
}

func TestDockerVNCVeNCrypt(t *testing.T) {
	f := desktop.Start(t, "tiger-tls")
	desktop.Docker(t, "exec", f.ID, "sh", "-c", `for i in $(seq 1 100);do if grep -qi ':170C .* 0A ' /proc/net/tcp && DISPLAY=:1 xdotool search --class XTerm >/dev/null;then exit 0;fi;sleep .1;done;exit 1`)
	pin := desktop.Docker(t, "exec", f.ID, "openssl", "x509", "-in", "/tmp/server.crt", "-noout", "-fingerprint", "-sha256")
	_, pin, found := strings.Cut(pin, "=")
	if !found || len(pin) != 95 {
		t.Fatal("missing fixture fingerprint")
	}
	for _, tc := range []struct {
		security, pin  string
		allow, confirm bool
	}{
		{"password", "", false, false},
		{"x509-vnc", strings.Repeat("00", 32), false, false},
		{"x509-vnc", pin, true, false},
		{"x509-plain", "", true, true},
	} {
		t.Run(tc.security, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			conn, err := new(net.Dialer).DialContext(ctx, "tcp", f.Address)
			if err != nil {
				t.Fatal(err)
			}
			asked, verified := false, false
			opts := Options{Host: "127.0.0.1", User: "desktop", Policy: remote.NewPolicy(nil),
				Settings: profile.VNCOptions{Security: tc.security, DisplayOptions: profile.DisplayOptions{CertificateSHA256: tc.pin}},
				VerifyChain: func(ctx context.Context, der []byte) error {
					chain, err := x509.ParseCertificates(der)
					if err != nil {
						return err
					}
					return desktoptls.VerifyPeer(ctx, desktoptls.Options{Host: "127.0.0.1", CertificateSHA256: tc.pin, Verify: func(_ context.Context, hash string) error {
						if verified || !tc.confirm || !strings.EqualFold(hash, strings.ReplaceAll(pin, ":", "")) {
							t.Fatal("unexpected certificate prompt")
						}
						verified = true
						return nil
					}}, chain)
				},
				Password: func(context.Context) (string, error) {
					if !tc.allow || asked || tc.confirm != verified {
						t.Fatal("password requested before trust")
					}
					asked = true
					return f.Password, nil
				},
			}
			c, err := Open(ctx, conn, opts)
			if c != nil {
				defer c.Close()
			}
			if (err == nil) != tc.allow || asked != tc.allow || verified != tc.confirm {
				t.Fatalf("VeNCrypt: asked=%v verified=%v err=%v", asked, verified, err)
			}
			if tc.allow && c.canvas.Rect.Size() != image.Pt(1024, 768) {
				t.Fatal("missing initialization")
			}
		})
	}
}

func TestDockerVNCClipboard(t *testing.T) {
	for _, backend := range []string{"tiger", "x11"} {
		t.Run(backend, func(t *testing.T) {
			f := desktop.Start(t, backend)
			desktop.Docker(t, "exec", f.ID, "sh", "-c", `for i in $(seq 1 100);do if grep -qi ':170C .* 0A ' /proc/net/tcp && DISPLAY=:1 xdotool search --class XTerm >/dev/null;then exit 0;fi;sleep .1;done;exit 1`)
			// x11vnc 0.9.16 waits 15 seconds before its first server cut text.
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			conn, err := new(net.Dialer).DialContext(ctx, "tcp", f.Address)
			if err != nil {
				t.Fatal(err)
			}
			p := remote.NewPolicy(nil)
			p.SetGrants(remote.Grants{Copy: true, Paste: true})
			p.EnableClipboard(true)
			c, err := Open(ctx, conn, Options{Policy: p, Password: func(context.Context) (string, error) { return f.Password, nil }})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			d := remote.NewDisplay(nil)
			exit := make(chan error, 1)
			go func() { exit <- c.Receive(ctx, d) }()
			wait := func(ok func() bool) {
				t.Helper()
				for !ok() {
					select {
					case err := <-exit:
						t.Fatal("reader", err)
					case <-ctx.Done():
						t.Fatal("VNC clipboard timeout")
					case <-time.After(10 * time.Millisecond):
					}
				}
			}
			wait(func() bool { return d.Size().X > 0 })
			paste, copyText := "to-asset", "from-asset"
			if backend == "tiger" {
				wait(c.SupportsUnicodeClipboard)
				paste += "-中文💡"
				copyText += "-测试"
			}
			t.Log("Unicode clipboard", c.SupportsUnicodeClipboard())
			if err = c.Send(ctx, remote.Input{Kind: remote.Clipboard, Text: paste}); err != nil {
				t.Fatal(err)
			}
			desktop.Docker(t, "exec", "-u", "desktop", "-e", "DISPLAY=:1", f.ID, "sh", "-c", "for i in $(seq 1 30); do if [ \"$(python3 /usr/local/bin/clipboard.py 2>/dev/null)\" = '"+paste+"' ];then exit 0;fi;sleep .1;done;exit 1")
			desktop.Docker(t, "exec", "-d", "-u", "desktop", "-e", "DISPLAY=:1", f.ID, "python3", "/usr/local/bin/clipboard.py", copyText)
			wait(func() bool { return d.Clipboard() == copyText })
			_ = c.Close()
			select {
			case <-exit:
			case <-time.After(time.Second):
				t.Fatal("reader still active")
			}
		})
	}
}
