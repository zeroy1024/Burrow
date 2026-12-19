package pluginrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"io"
	"net"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/domain/remote"
	"github.com/zeroy1024/Burrow/internal/infra/desktoptls"
	"github.com/zeroy1024/Burrow/internal/infra/netstats"
)

func eventually(t *testing.T, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("stream did not converge")
		}
		time.Sleep(time.Millisecond)
	}
}

type fakeDesktop struct {
	display chan *remote.Display
	input   chan remote.Input
	closed  atomic.Bool
	scan    atomic.Bool
}

func (d *fakeDesktop) Receive(ctx context.Context, f *remote.Display) error {
	d.display <- f
	<-ctx.Done()
	return ctx.Err()
}
func (d *fakeDesktop) Send(_ context.Context, e remote.Input) error { d.input <- e; return nil }
func (d *fakeDesktop) Close() error                                 { d.closed.Store(true); return nil }
func (d *fakeDesktop) RequiresScanCodes() bool                      { return d.scan.Load() }
func (d *fakeDesktop) CanRefresh() bool                             { return true }

func TestDesktopDamageClipboardAndPolicyAcrossStream(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client, server := net.Pipe()
	wake := make(Wake, 1)
	authority := remote.NewPolicy(wake.Notify)
	authority.SetGrants(remote.Grants{Copy: true, Paste: true})
	meter := new(netstats.Meter)
	meter.Sent.Store(42)
	meter.Received.Store(120)
	backend := &fakeDesktop{display: make(chan *remote.Display, 1), input: make(chan remote.Input, 8)}
	info := StreamDesktop(ctx, server, backend, authority, meter, wake)
	d := newDesktop(client, info, nil, nil, func() {})
	defer d.Close()
	host := remote.NewDisplay(nil)
	end := make(chan error, 1)
	go func() { end <- d.Receive(ctx, host) }()
	worker := <-backend.display
	img := image.NewRGBA(image.Rect(0, 0, 320, 240))
	img.SetRGBA(0, 0, color.RGBA{R: 200, A: 255})
	worker.Publish(img, img.Rect)
	eventually(t, func() bool { return host.Size() == img.Rect.Size() })
	host.PresentDamage(true, func(src *image.RGBA, r image.Rectangle) {
		if r != img.Rect || src.RGBAAt(0, 0).R != 200 {
			t.Fatal("incorrect initial frame", r)
		}
	})
	changed := image.Rect(51, 26, 72, 38)
	img.SetRGBA(52, 26, color.RGBA{G: 32, A: 255})
	backend.scan.Store(true)
	worker.Publish(img, changed)
	eventually(t, host.Pending)
	host.PresentDamage(true, func(src *image.RGBA, r image.Rectangle) {
		if r != changed || src.RGBAAt(0, 0).R != 200 || src.RGBAAt(52, 26).G != 32 {
			t.Fatal("delta lost pixels", r)
		}
	})
	if !d.CanRefresh() || !d.RequiresScanCodes() || d.Meter().Sent.Load() != 42 || d.Meter().Received.Load() != 120 {
		t.Fatal("capabilities or wire counters lost")
	}
	worker.SetAwaitingDesktop(true)
	worker.SetCursor(&remote.Cursor{Hidden: true})
	eventually(t, func() bool {
		cur, _ := host.PresentDamage(true, func(*image.RGBA, image.Rectangle) {})
		return host.AwaitingDesktop() && cur != nil && cur.Hidden
	})
	if d.Policy.AllowsClipboard(true, "test") {
		t.Fatal("remote grant opted into clipboard")
	}
	d.Policy.EnableClipboard(true)
	eventually(t, func() bool {
		return authority.State().Clipboard && d.Policy.SourceEpoch(d.Policy.State().Epoch) == authority.Authorization().State.Epoch
	})
	worker.SetClipboard("permission-bound")
	eventually(t, func() bool { return host.Clipboard() == "permission-bound" })
	old := d.Policy.State().Epoch
	authority.Pause(true)
	eventually(t, func() bool { return d.Policy.State().Paused && host.Clipboard() == "" })
	authority.Pause(false)
	eventually(t, func() bool { return d.Policy.State().Active() })
	if err := d.SendEpoch(ctx, remote.Input{Kind: remote.Key, Keysym: 'X'}, old); err != nil {
		t.Fatal(err)
	}
	if err := d.Send(ctx, remote.Input{Kind: remote.Key, Keysym: 'Y'}); err != nil {
		t.Fatal(err)
	}
	select {
	case input := <-backend.input:
		if input.Keysym != 'Y' {
			t.Fatal("replayed input after resume", input)
		}
	case <-ctx.Done():
		t.Fatal("lost authorized input")
	}
	authority.SetGrants(remote.Grants{})
	eventually(t, func() bool { return !d.Policy.AllowsClipboard(true, "test") })
	d.Close()
	select {
	case <-end:
	case <-ctx.Done():
		t.Fatal("client stuck after close")
	}
	eventually(t, backend.closed.Load)
}

func TestDesktopRejectsMalformedUpdateBeforeAllocation(t *testing.T) {
	for _, msg := range []desktopUpdate{
		{Size: image.Pt(8192, 8192), Damage: image.Rect(0, 0, 8192, 8192)},
		{Size: image.Pt(400, 300), Damage: image.Rect(-1, 0, 300, 200)},
		{ChangeCursor: true, Cursor: &remote.Cursor{Pixels: &image.RGBA{Rect: image.Rect(0, 0, 200, 150), Stride: 800}}},
	} {
		msg.Policy = remote.NewPolicy(nil).Authorization()
		client, server := net.Pipe()
		d := newDesktop(client, msg.DesktopInfo, nil, nil, func() {})
		go func() { defer server.Close(); _ = writePacket(server, msg, nil) }()
		if err := d.Receive(t.Context(), remote.NewDisplay(nil)); !errors.Is(err, plugin.ErrProtocol) {
			t.Fatalf("malformed metadata accepted: %v", err)
		}
		_ = d.Close()
	}
}

type fakeTerminal struct {
	net.Conn
	policy *remote.Policy
	size   chan [2]int
}

func (t *fakeTerminal) Policy() *remote.Policy { return t.policy }
func (t *fakeTerminal) Resize(w, h int) error  { t.size <- [2]int{w, h}; return nil }
func TestTerminalBinaryIOResizeAndPause(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	left, right := net.Pipe()
	console, remotePeer := net.Pipe()
	defer remotePeer.Close()
	deadline, _ := ctx.Deadline()
	_ = remotePeer.SetDeadline(deadline)
	wake := make(Wake, 1)
	driver := &fakeTerminal{console, remote.NewPolicy(wake.Notify), make(chan [2]int, 1)}
	StreamTerminal(ctx, right, driver, wake)
	term := newTerminal(ctx, left, asset.Choice{}, 80, 24, driver.policy.Authorization(), nil, func() {})
	defer term.Close()
	var uses []string
	term.audit = func(key string) { uses = append(uses, key) }
	raw := []byte{0, 0x1b, 0xff, 13}
	go func() { _, _ = remotePeer.Write(raw) }()
	got := make([]byte, len(raw))
	if _, err := io.ReadFull(term, got); err != nil || !bytes.Equal(raw, got) {
		t.Fatal("terminal bytes", err)
	}
	if err := term.Resize(140, 42); err != nil {
		t.Fatal(err)
	}
	select {
	case size := <-driver.size:
		if size != [2]int{140, 42} {
			t.Fatal(size)
		}
	case <-ctx.Done():
		t.Fatal("resize lost")
	}
	driver.policy.Pause(true)
	eventually(t, func() bool { return term.Policy().State().Paused })
	if _, err := term.Write([]byte("forbidden")); err != nil {
		t.Fatal(err)
	}
	if len(uses) != 0 {
		t.Fatal("paused input or resize audited", uses)
	}
	driver.policy.Pause(false)
	eventually(t, func() bool { return term.Policy().State().Active() })
	if _, err := term.Write(raw); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(remotePeer, got); err != nil || !bytes.Equal(raw, got) {
		t.Fatal("unexpected terminal input", err)
	}
	if len(uses) != 1 || uses[0] != "input" {
		t.Fatal("missing input audit", uses)
	}
	_ = term.Close()
	if err := term.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestSiteReverseDialAndPromptAreScoped(t *testing.T) {
	s := &Site{source: asset.Source{Site: "https://example.invalid/jms", Connector: "https://[::1]:8443"}, ctx: t.Context(), prompts: map[uint64]Challenge{}}
	for _, tc := range []struct {
		Network, Addr string
		ok            bool
	}{
		{"tcp", "example.invalid:443", true}, {"tcp6", "[::1]:8443", true},
		{"tcp", "example.invalid:22", false}, {"tcp", "example.invalid.other:443", false}, {"tcp", "127.0.0.1:8443", false}, {"udp", "example.invalid:443", false},
	} {
		if s.allowsDial(DialRequest{Network: tc.Network, Address: tc.Addr}) != tc.ok {
			t.Fatal(tc)
		}
	}
	id, finish := s.prompt(func(context.Context, asset.Challenge) (string, error) { return "accepted", nil })
	b, _ := json.Marshal(SitePrompt{ID: id})
	r := Request{Method: "site.prompt", Body: b}
	if answer, err := s.handle(t.Context(), nil, r, nil); err != nil || answer != "accepted" {
		t.Fatal("prompt", err)
	}
	finish()
	if _, err := s.handle(t.Context(), nil, r, nil); !errors.Is(err, context.Canceled) {
		t.Fatal("stale prompt accepted")
	}
}

func TestDesktopCallbackReleasesPasswordOnceAfterTrust(t *testing.T) {
	site := httptest.NewTLSServer(nil)
	defer site.Close()
	b, _ := json.Marshal(site.Certificate().Raw)
	for _, id := range []string{plugin.RDP, plugin.VNC} {
		for _, trust := range []bool{false, true} {
			calls := 0
			a := directCallbacks{id: id, trust: desktoptls.Options{Host: "desktop.invalid", Verify: func(context.Context, string) error {
				if !trust {
					return errcode.New("desktopCertificate")
				}
				return nil
			}}, password: func(context.Context) (string, error) { calls++; return "one-use", nil }}
			ask := func() error { _, err := a.handle(t.Context(), nil, Request{Method: id + ".password"}, nil); return err }
			if ask() == nil || calls != 0 {
				t.Fatal("credential released before trust")
			}
			_, err := a.handle(t.Context(), nil, Request{Method: id + ".verify", Body: b}, nil)
			if (err == nil) != trust || (ask() == nil) != trust || ask() == nil || calls > 1 {
				t.Fatal("trust boundary violated", trust, err, calls)
			}
		}
	}
}

// Deliberately don't run Receive. No policy echo or background clipboard
// writer can complete before the host sends its first input.

func TestDesktopAuditSeparatesControlFromInput(t *testing.T) {
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	_ = left.SetDeadline(time.Now().Add(3 * time.Second))
	go io.Copy(io.Discard, right)
	d := newDesktop(left, desktopInfo(&fakeDesktop{}, remote.NewPolicy(nil)), nil, nil, func() {})
	var got string
	d.audit = func(key string) { got += key }
	for _, tc := range []struct {
		kind remote.InputKind
		want string
	}{
		{remote.Resize, ""}, {remote.Refresh, ""}, {remote.Release, ""}, {remote.Key, "input"}, {remote.Text, "input"}, {remote.Pointer, "input"}, {remote.Clipboard, "clipboard"},
	} {
		got = ""
		if err := d.Send(t.Context(), remote.Input{Kind: tc.kind}); err != nil || got != tc.want {
			t.Errorf("kind %d: got %q, want %q (err %v)", tc.kind, got, tc.want, err)
		}
	}
}

func TestClipboardToggleImmediateInput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	deadline, _ := ctx.Deadline()
	left.SetDeadline(deadline)
	right.SetDeadline(deadline)
	p := remote.NewPolicy(nil)
	p.SetGrants(remote.Grants{Copy: true, Paste: true})
	driver := &fakeDesktop{input: make(chan remote.Input, 10)}
	display := remote.NewDisplay(nil)
	d := newDesktop(left, desktopInfo(driver, p), nil, nil, func() {})
	go desktopCommands(ctx, right, driver, p, display)
	send := func(e remote.Input) {
		t.Helper()
		if err := d.Send(ctx, e); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-driver.input:
			if got != e {
				t.Fatal("unexpected input", got)
			}
		case <-ctx.Done():
			t.Fatal("input dropped before policy echo", e)
		}
	}
	d.Policy.EnableClipboard(true)
	send(remote.Input{Kind: remote.Clipboard, Text: "now"})
	send(remote.Input{Kind: remote.Key, Keysym: 'A', Down: true})
	prior := p.State().Epoch
	display.SetClipboardForEpoch(p, prior, "old")
	d.Policy.EnableClipboard(false)
	d.Policy.EnableClipboard(true)
	send(remote.Input{Kind: remote.Key, Keysym: 'A'})
	display.SetClipboardForEpoch(p, prior, "late")
	if display.Clipboard() != "" {
		t.Fatal("old clipboard survived re-enable")
	}
	d.Policy.EnableClipboard(false)
	send(remote.Input{Kind: remote.Pointer, X: 12, Y: 5, Buttons: 1})
	if p.State().Clipboard {
		t.Fatal("toggle did not precede input")
	}
	p.Pause(true)
	p.Pause(false)
	if err := d.Send(ctx, remote.Input{Kind: remote.Key, Keysym: 'X'}); err != nil {
		t.Fatal(err)
	}
	d.Policy.Apply(p.Authorization())
	send(remote.Input{Kind: remote.Key, Keysym: 'Y'})
}

type endedDesktop struct {
	*fakeDesktop
	err error
}

func (d endedDesktop) Receive(context.Context, *remote.Display) error { return d.err }

func TestDesktopEndDistinguishesWorkerLoss(t *testing.T) {
	for _, tc := range []struct {
		name         string
		result, want error
	}{
		{"clean", nil, nil},
		{"logout", io.EOF, nil},
		{"failure", plugin.ErrProtocol, plugin.ErrProtocol},
		{"crash", nil, plugin.ErrStopped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			p := remote.NewPolicy(nil)
			backend := endedDesktop{&fakeDesktop{}, tc.result}
			info := desktopInfo(backend, p)
			if tc.name == "crash" {
				b.Close()
			} else {
				info = StreamDesktop(ctx, b, backend, p, nil, make(Wake, 1))
			}
			d := newDesktop(a, info, nil, nil, func() {})
			defer d.Close()
			err := d.Receive(ctx, remote.NewDisplay(nil))
			if tc.want == plugin.ErrProtocol {
				if !errcode.IsCode(err, "pluginProtocol") {
					t.Fatal(err)
				}
			} else if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}
