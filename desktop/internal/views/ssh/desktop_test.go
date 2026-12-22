package sshview

import (
	"context"
	"image"
	"image/color"
	"image/draw"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/remote"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/testkit"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

type desktopDriver chan remote.Input

type physicalDesktop struct{ desktopDriver }

func TestRDPVersionFailureOpensHostSettings(t *testing.T) {
	for _, code := range []errcode.Code{"rdpTLSReset", "rdpLegacyTLSRequired"} {
		for _, temporary := range []bool{true, false} {
			calls := 0
			v := New(Deps{OnRDPSettings: func(ep profile.Endpoint, quick bool) {
				if ep.Host != "old.invalid" || quick != temporary {
					t.Fatal("wrong settings target")
				}
				calls++
			}})
			t.Cleanup(v.Close)
			v.sectionActive = true
			ep := profile.Endpoint{Protocol: "rdp", Name: "RDP", Host: "old.invalid", Port: 3389, User: "user"}
			ep.RDP = &profile.RDPOptions{}
			profile.InitializeEndpoint(&ep)
			s := v.newDisconnectedSession(ep.ID, ep, temporary, nil)
			tab := &workspaceTab{id: 1, paneTab: workspace.NewTab(s)}
			v.tabs.Items = []*workspaceTab{tab}
			v.tabs.Active = 0
			s.runtime = &paneRuntime{ctx: t.Context()}
			v.openFailed(s, s.runtime, errcode.New(code))
			tt := ui.NewTester(func(c *ui.Context) {
				uikit.Install(c)
				v.terminals(c, ui.Point{X: 640, Y: 330})
				v.RenderModals(c)
			}, 640, 330)
			busy := true
			v.deps.RDPSettingsBusy = func() bool { return busy }
			tt.Frame()
			if v.ActiveModal() != "" {
				t.Fatal("guide over another prompt")
			}
			busy = false
			tt.Frame()
			tt.Advance(time.Second)
			label := locales.T("rdpTLSSettings")
			if v.ActiveModal() != "rdp-tls-guide" {
				t.Fatal("missing TLS guide")
			}
			if err := tt.Click(label); err != nil {
				t.Fatal(err, tt.Texts())
			}
			tt.Frame()
			tt.Advance(time.Second)
			if calls != 1 || v.ActiveModal() != "" {
				t.Fatal("settings action not clickable", calls, tt.Texts())
			}
			s.runtime = &paneRuntime{ctx: t.Context()}
			v.openFailed(s, s.runtime, errcode.New("rdpNLAStart"))
			tt.Frame()
			tt.Advance(time.Second)
			if _, ok := tt.AccessByRole(ui.RoleButton, label); ok {
				t.Fatal("stale version hint after NLA failure")
			}
		}
	}
}

func (physicalDesktop) RequiresScanCodes() bool { return true }

func TestDesktopHardwareKeyboardDoesNotDuplicateText(t *testing.T) {
	log := make(desktopDriver, 16)
	session := testkit.StartRemoteDesktop(t.Context(), physicalDesktop{log}, remote.NewPolicy(nil), false, nil)
	defer func() { session.Close(); session.Wait() }()
	d := desktopView{session: session}
	for _, key := range []struct {
		ev   ui.InputEvent
		scan uint16
	}{
		{ui.InputEvent{Key: ui.KeyA, PhysicalKey: ui.KeyQ}, 0x10},
		{ui.InputEvent{Code: ui.CodeNumpad5, Key: ui.Key5}, 0x4c},
	} {
		e := key.ev
		e.Kind = ui.InputKeyDown
		if !d.input(e, true, false) || !d.input(ui.InputEvent{Kind: ui.InputText, Text: "a"}, true, false) {
			t.Fatal("physical key or duplicate text was not consumed")
		}
		e.Kind = ui.InputKeyUp
		if !d.input(e, true, false) {
			t.Fatal("missing physical key up")
		}
		for _, down := range []bool{true, false} {
			if got := log.next(t, remote.Key); got.Scan != key.scan || got.Down != down {
				t.Fatalf("wanted scan %#x down=%v, got %#v", key.scan, down, got)
			}
		}
	}
	if session.Send(remote.Input{Kind: remote.Text, Text: "a"}) {
		t.Fatal("scan-only session accepted direct text")
	}
	d.release()
	log.next(t, remote.Release)
}

func (d desktopDriver) Send(_ context.Context, e remote.Input) error { d <- e; return nil }
func (d desktopDriver) Receive(ctx context.Context, _ *remote.Display) error {
	<-ctx.Done()
	return ctx.Err()
}
func (d desktopDriver) Close() error { return nil }
func (d desktopDriver) next(t *testing.T, kind remote.InputKind) remote.Input {
	t.Helper()
	select {
	case e := <-d:
		if e.Kind != kind {
			t.Fatalf("want kind %v, got %#v", kind, e)
		}
		return e
	case <-time.After(time.Second):
		t.Fatalf("event %v missing", kind)
	}
	return remote.Input{}
}

func desktopTestView(t *testing.T) (*View, *workspaceTab, *remoteSession, desktopDriver) {
	t.Helper()
	v := New(Deps{})
	v.sectionActive = true
	s := v.newDisconnectedSession("vnc", profile.Endpoint{Protocol: "vnc", Name: "VNC", Host: "localhost", Port: 5900, Config: profile.Config{VNC: &profile.VNCOptions{}}}, false, nil)
	tab := &workspaceTab{id: 1, paneTab: workspace.NewTab(s)}
	v.tabs.Items = []*workspaceTab{tab}
	v.tabs.Active = 0
	log := make(desktopDriver, 64)
	handle := testkit.StartRemoteDesktop(t.Context(), log, remote.NewPolicy(nil), false, nil)
	s.runtime = &paneRuntime{ctx: t.Context()}
	s.desktop = &desktopView{session: handle}
	s.state = connected
	s.focusPending = true
	t.Cleanup(func() { v.Close(); _ = handle.Close(); _ = handle.Wait() })
	return v, tab, s, log
}

func TestDesktopSurfaceRetinaLetterboxAndFocus(t *testing.T) {
	v, tab, s, log := desktopTestView(t)
	d := s.desktop
	img := image.NewRGBA(image.Rect(0, 0, 800, 400))
	red := color.RGBA{R: 210, G: 11, B: 25, A: 255}
	draw.Draw(img, img.Rect, image.NewUniform(red), image.Point{}, draw.Src)
	d.session.Display().Publish(img, img.Rect)
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.syncDesktops(true, c.WindowActive())
		v.desktopSurface(c, tab, s, 0, 0, ui.Rect{W: 400, H: 300}, false)
	}, 400, 300)
	tt.SetScale(2)
	tt.Frame()
	if got := tt.Image().RGBAAt(400, 300); got != red {
		t.Fatal("missing desktop", got, d.frame)
	}
	if got := tt.Image().RGBAAt(400, 20); got != (color.RGBA{A: 255}) {
		t.Fatal("letterbox", got)
	}
	if _, ok := d.position(50, 10); ok {
		t.Fatal("letterbox interactive")
	}
	tt.Move(100, 100)
	if ev := log.next(t, remote.Pointer); ev.Buttons != 0 || ev.X != 200 || ev.Y != 100 {
		t.Fatal("hover", ev)
	}
	tt.Press(100, 100)
	tt.Release(100, 100)
	ev := log.next(t, remote.Pointer)
	if ev.Buttons != 1 || ev.X != 200 || ev.Y != 100 {
		t.Fatal("pixel conversion", ev)
	}
	if ev = log.next(t, remote.Pointer); ev.Buttons != 0 {
		t.Fatal("button held", ev)
	}
	tt.Type("\u4e2d")
	if ev = log.next(t, remote.Key); !ev.Down || ev.Keysym != 0x1004e2d {
		t.Fatal("wrong IME", ev)
	}
	if ev = log.next(t, remote.Key); ev.Down || ev.Keysym != 0x1004e2d {
		t.Fatal("IME release", ev)
	}
	tt.KeyDown(ui.KeyLeft)
	if ev = log.next(t, remote.Key); !ev.Down || ev.Scan != 0xe04b || ev.Keysym != 0xff51 {
		t.Fatal("wrong scan", ev)
	}
	tt.SetWindowActive(false)
	tt.Frame()
	log.next(t, remote.Release)
	if len(d.held) != 0 {
		t.Fatal("held after blur")
	}
}
func TestDesktopLocalScalingAndStableResize(t *testing.T) {
	v, tab, s, events := desktopTestView(t)
	v.sshAreaScale = 2
	d := s.desktop
	d.mode = "auto"
	img := image.NewRGBA(image.Rect(0, 0, 1024, 768))
	d.session.Display().Publish(img, img.Rect)
	width := float32(480)
	tt := ui.NewTester(func(c *ui.Context) {
		v.desktopSurface(c, tab, s, 0, 0, ui.Rect{W: width, H: 320}, false)
	}, 480, 320)
	tt.Advance(250 * time.Millisecond)
	width = 470
	tt.Frame()
	tt.Advance(100 * time.Millisecond)
	if len(events) != 0 {
		t.Fatal("resize before stable")
	}
	tt.Advance(220 * time.Millisecond)
	ev := events.next(t, remote.Resize)
	if ev.X != 940 || ev.Y != 640 {
		t.Fatal(ev)
	}
	tt.Advance(time.Second)
	if len(events) != 0 {
		t.Fatal("repeated resize")
	}
	if got := desktopRect(image.Pt(2000, 1000), 400, 320, 2, true, ui.Point{X: -700, Y: 20}); got != (ui.Rect{X: -600, Y: 0, W: 1000, H: 500}) {
		t.Fatal(got)
	}
	if size := desktopSize(profile.DisplayOptions{Mode: "auto"}, 7680, 4320, 2); !remote.ValidSize(size.X, size.Y) {
		t.Fatal(size)
	}
	if s.loginLabel() != "VNC · localhost:5900" {
		t.Fatal("no username", s.loginLabel())
	}
}
func TestDesktopInputRestrictionsAndReleases(t *testing.T) {
	v, _, s, log := desktopTestView(t)
	d := s.desktop
	d.size = image.Pt(100, 100)
	d.frame = ui.Rect{W: 100, H: 100}
	e := ui.InputEvent{Kind: ui.InputPointerDown, X: 10, Y: 20, Button: 1}
	if d.input(e, false, false) || d.input(e, true, true) {
		t.Fatal("read only / inactive input")
	}
	if !d.input(e, true, false) {
		t.Fatal("refused right button")
	}
	if ev := log.next(t, remote.Pointer); ev.Buttons != 4 {
		t.Fatal(ev)
	}
	e.Kind, e.X = ui.InputPointerUp, 130
	d.input(e, true, false)
	if ev := log.next(t, remote.Pointer); ev.X != 99 || ev.Buttons != 0 {
		t.Fatal(ev)
	}
	d.input(ui.InputEvent{Kind: ui.InputKeyDown, Code: ui.CodeShiftLeft}, true, false)
	if ev := log.next(t, remote.Key); ev.Scan != 0x2a || !ev.Down {
		t.Fatal(ev)
	}
	v.syncDesktops(false, true)
	log.next(t, remote.Release)
	d.session.Policy().Pause(true)
	if d.input(ui.InputEvent{Kind: ui.InputText, Text: "x"}, true, false) {
		t.Fatal("input while paused")
	}
	d.session.Policy().Pause(false)
	d.secureAttention()
	for i, scan := range []uint16{0x1d, 0x38, 0xe053, 0xe053, 0x38, 0x1d} {
		if e := log.next(t, remote.Key); e.Scan != scan || e.Down != (i < 3) {
			t.Fatal(e)
		}
	}
}

func TestDesktopFooterTraffic(t *testing.T) {
	for _, proto := range []string{"rdp", "vnc"} {
		t.Run(proto, func(t *testing.T) {
			v := New(Deps{})
			defer v.Close()
			m := &testkit.NetMeter{}
			driver := make(desktopDriver, 8)
			handle := testkit.StartMeteredRemoteDesktop(t.Context(), driver, remote.NewPolicy(nil), false, nil, m)
			defer func() { handle.Close(); handle.Wait() }()
			s := &remoteSession{state: connected, endpoint: profile.Endpoint{Protocol: proto}, desktop: &desktopView{session: handle}}
			s.layoutRect.W = 800
			tt := ui.NewTester(func(c *ui.Context) {
				uikit.Install(c)
				uikit.PaneFooter(c, uikit.FooterProps{Surface: v.tokens()}).FillWidth().Children(func() {
					v.paneReadings(c, s, v.tokens())
				})
			}, 800, 40)
			tt.Frame()
			m.Received.Add(2500)
			m.Sent.Add(125)
			tt.Advance(time.Second)
			if !slices.Contains(tt.Texts(), "2.5 KB/s") || !slices.Contains(tt.Texts(), "125 B/s") || !slices.Contains(tt.Texts(), "—") {
				t.Fatal("missing rates or unknown RTT", tt.Texts())
			}
			tt.Advance(time.Second)
			if !slices.Contains(tt.Texts(), "0 B/s") {
				t.Fatal("stale traffic", tt.Texts())
			}
			s.layoutRect.W = 400
			tt.Frame()
			if slices.Contains(tt.Texts(), "0 B/s") || !slices.Contains(tt.Texts(), "—") {
				t.Fatal("narrow pane", tt.Texts())
			}
			s.state = disconnected
			tt.Frame()
			if slices.Contains(tt.Texts(), "—") {
				t.Fatal("stale readings", tt.Texts())
			}
		})
	}
}

func TestDesktopFooterAlignment(t *testing.T) {
	v, _, s, _ := desktopTestView(t)
	s.columns, s.rows = 1280, 720
	ssh := &remoteSession{state: connected, columns: 120, rows: 40}
	for _, width := range []float32{280, 560, 800} {
		var baseline float32
		for _, proto := range []string{"ssh", "rdp", "vnc"} {
			session := s
			if proto == "ssh" {
				session = ssh
			} else {
				session.endpoint.Protocol = proto
			}
			session.layoutRect.W = width
			tt := ui.NewTester(func(c *ui.Context) {
				uikit.Install(c)
				uikit.PaneFooter(c, uikit.FooterProps{Surface: v.tokens()}).FillWidth().Children(func() {
					v.paneFooterContent(c, session, v.tokens())
				})
			}, int(width), 40)
			tt.Frame()
			r, ok := tt.Find("—")
			if !ok {
				t.Fatal("missing latency", proto, tt.Texts())
			}
			if proto == "ssh" {
				baseline = r.X
				continue
			}
			label, yes := tt.Find(session.desktopStatus())
			size, found := tt.Find("1280 × 720")
			if r.X != baseline || !found || !yes || label.X < r.X+r.W || label.X+label.W > size.X || size.X+size.W > width {
				t.Fatalf("width %v %s SSH latency x=%v desktop=%v protocol=%v size=%v", width, proto, baseline, r, label, size)
			}
		}
	}
}

func TestRDPWaitingForDesktop(t *testing.T) {
	v, tab, s, events := desktopTestView(t)
	s.endpoint.Protocol = "rdp"
	s.endpoint.RDP = &profile.RDPOptions{}
	s.endpoint.VNC = nil
	d := s.desktop.session.Display()
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.desktopSurface(c, tab, s, 0, 0, ui.Rect{W: 640, H: 330}, false)
	}, 640, 330)
	message := locales.T("rdpWaitingForDesktop")
	tt.Frame()
	tt.Advance(10 * time.Second)
	if tt.HasText(message) {
		t.Fatal("idle desktop treated as stalled")
	}
	d.SetAwaitingDesktop(true)
	tt.Frame()
	tt.Advance(5 * time.Second)
	if tt.HasText(message) {
		t.Fatal("premature reconnect notice")
	}
	tt.Advance(2 * time.Second)
	if !tt.HasText(message) || !tt.HasText(locales.T("messageReconnect")) {
		t.Fatal(tt.Texts())
	}
	d.SetAwaitingDesktop(false)
	tt.Frame()
	if tt.HasText(message) || len(events) != 0 {
		t.Fatal("stale notice or unintended input", tt.Texts(), len(events))
	}
}

func TestDesktopTrayIdentity(t *testing.T) {
	v, _, s, _ := desktopTestView(t)
	if got := v.ActiveSessions(); len(got) != 1 || got[0].OSLogo != "" || got[0].Subtitle != "VNC · localhost" {
		t.Fatal(got)
	}
	s.endpoint.Protocol = "rdp"
	s.endpoint.User = "operator"
	profile.InitializeEndpoint(&s.endpoint)
	if got := v.ActiveSessions(); len(got) != 1 || got[0].OSLogo != "Windows" || got[0].Subtitle != "operator@localhost" {
		t.Fatal(got)
	}
}

func TestDesktopPanTriggerAcrossPlatforms(t *testing.T) {
	middle := ui.InputEvent{Button: 2}
	superLeft := ui.InputEvent{Button: 0, Mods: ui.Super}
	ctrlAltLeft := ui.InputEvent{Button: 0, Mods: ui.Ctrl | ui.Alt}

	for _, goos := range []string{"darwin", "windows", "linux"} {
		if !desktopPanTrigger(middle, goos) {
			t.Fatalf("middle-button drag should pan on %s", goos)
		}
	}
	if !desktopPanTrigger(superLeft, "darwin") {
		t.Fatal("Super+left drag should pan on darwin")
	}
	if desktopPanTrigger(ctrlAltLeft, "darwin") {
		t.Fatal("Ctrl+Alt+left drag should not pan on darwin")
	}
	for _, goos := range []string{"windows", "linux"} {
		if desktopPanTrigger(superLeft, goos) {
			t.Fatalf("Super+left drag must not trigger pan on %s", goos)
		}
		if !desktopPanTrigger(ctrlAltLeft, goos) {
			t.Fatalf("Ctrl+Alt+left drag should pan on %s", goos)
		}
	}
}

func TestDesktopPanSwallowsOtherPointerDown(t *testing.T) {
	_, _, s, log := desktopTestView(t)
	d := s.desktop
	d.mode = "actual"
	d.size = image.Pt(200, 200)
	d.frame = ui.Rect{W: 200, H: 200}

	if !d.input(ui.InputEvent{Kind: ui.InputPointerDown, X: 20, Y: 20, Button: 2}, true, false) || !d.panning {
		t.Fatal("middle button did not start panning")
	}
	if !d.input(ui.InputEvent{Kind: ui.InputPointerDown, X: 25, Y: 25, Button: 0}, true, false) {
		t.Fatal("pointer down during pan was not consumed")
	}
	if d.buttons != 0 || len(log) != 0 {
		t.Fatalf("pointer down during pan leaked to remote: buttons=%d events=%d", d.buttons, len(log))
	}
	if !d.input(ui.InputEvent{Kind: ui.InputPointerMove, X: 40, Y: 50}, true, false) {
		t.Fatal("pointer move during pan was not consumed")
	}
	if !d.input(ui.InputEvent{Kind: ui.InputPointerUp, X: 40, Y: 50, Button: 0}, true, false) || !d.panning {
		t.Fatal("unrelated pointer up should not end pan")
	}
	if !d.input(ui.InputEvent{Kind: ui.InputPointerUp, X: 40, Y: 50, Button: 2}, true, false) || d.panning {
		t.Fatal("pan button up did not end pan")
	}
	if d.buttons != 0 || len(log) != 0 {
		t.Fatalf("pan gesture leaked remote pointer events: buttons=%d events=%d", d.buttons, len(log))
	}

	if !d.input(ui.InputEvent{Kind: ui.InputPointerDown, X: 50, Y: 50, Button: 0}, true, false) {
		t.Fatal("post-pan click down refused")
	}
	if ev := log.next(t, remote.Pointer); ev.Buttons != 1 {
		t.Fatalf("post-pan click down = %+v, want buttons=1", ev)
	}
	if !d.input(ui.InputEvent{Kind: ui.InputPointerUp, X: 50, Y: 50, Button: 0}, true, false) {
		t.Fatal("post-pan click up refused")
	}
	if ev := log.next(t, remote.Pointer); ev.Buttons != 0 || d.buttons != 0 {
		t.Fatalf("post-pan click up = %+v (buttons=%d), want 0", ev, d.buttons)
	}
}
