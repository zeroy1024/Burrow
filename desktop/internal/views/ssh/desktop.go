package sshview

import (
	"image"
	"net"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/core/domain/asset"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/core/domain/remote"
	"github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

func (s *remoteSession) isDesktop() bool {
	if s.managed != nil {
		return profile.IsDesktop(s.managed.Protocol)
	}
	return profile.IsDesktop(s.endpoint.Protocol)
}

func (s *remoteSession) loginLabel() string {
	h := s.endpoint
	if s.managed != nil {
		label := "JumpServer · " + strings.ToUpper(s.managed.Protocol)
		if h.User != "" {
			label += " · " + h.User
		}
		return label
	}
	address := net.JoinHostPort(h.Host, strconv.Itoa(h.Port))
	if h.User != "" {
		address = h.User + "@" + address
	}
	if s.isDesktop() {
		address = strings.ToUpper(h.Protocol) + " · " + address
	}
	return address
}

func (s *remoteSession) paneLabel() string {
	if s.isDesktop() {
		return s.endpoint.Name + " · " + locales.T("remoteDesktop")
	}
	return s.endpoint.Name + locales.T("messageSshTerminal")
}

func (s *remoteSession) desktopStatus() string {
	text := strings.ToUpper(s.endpoint.Protocol)
	if s.endpoint.Display().ReadOnly {
		text += " · " + locales.T("remoteReadOnly")
	} else if s.desktop != nil && s.desktop.session.RequiresScanCodes() {
		text += " · " + locales.T("rdpPhysicalKeys")
	}
	return text
}

func desktopSize(mode profile.DisplayOptions, w, h, scale float32) image.Point {
	if mode.Mode == "fixed" {
		return image.Pt(mode.Width, mode.Height)
	}
	if mode.Mode != "auto" || w <= 0 || h <= 0 || scale <= 0 {
		return image.Pt(1280, 720)
	}
	// Keep a consistent aspect on very large displays. Some RDP servers
	// require even dimensions.
	scale = min(scale, 8192/w, 8192/h)
	for w*h*scale*scale > 16<<20 {
		scale *= 0.95
	}
	return image.Pt(max(320, int(w*scale)&^1), max(200, int(h*scale)&^1))
}

func (v *View) startDesktop(s *remoteSession, run *paneRuntime, refresh bool) {
	var ref asset.Ref
	var prompt app.ManagedPrompt
	if s.managed != nil {
		ref = *s.managed
		prompt = v.managedPrompt(s, run)
	} else if refresh {
		ep, id, _ := v.deps.App.LatestEndpoint(s.endpoint, s.temporary)
		frozen, err := v.deps.App.FreezeDesktop(ep)
		if err != nil {
			v.openFailed(s, run, err)
			return
		}
		s.endpoint, s.host = frozen, id
	}
	mode := s.endpoint.Display()
	w, h := s.layoutRect.W, s.layoutRect.H
	if w <= 0 {
		w, h = v.sshAreaSize.X, v.sshAreaSize.Y
	}
	size := desktopSize(mode, w, h-v.tokens().Size.PaneStatusBar, v.sshAreaScale)
	opts := app.DesktopOptions{Endpoint: profile.CloneEndpoint(s.endpoint), Password: s.tempPassword, Notify: v.invalidate, Width: size.X, Height: size.Y}
	s.tempPassword = ""
	showSSHMessage(s, locales.T("messageConnectingTo")+s.loginLabel()+"…")
	v.workers.Go(func() {
		var handle *app.DesktopSession
		var choice asset.Choice
		var err error
		if ref.SourceID != "" {
			handle, choice, err = v.deps.App.OpenManagedDesktop(run.ctx, ref, size.X, size.Y, prompt, v.invalidate)
		} else {
			handle, err = v.deps.App.OpenDesktop(run.ctx, opts)
		}
		opts.Password = ""
		if err != nil {
			v.runOnUI(func() {
				if s.owns(run) {
					v.openFailed(s, run, err)
				}
			})
			return
		}
		// The handle itself is rooted in the attempt context, so it closes
		// even if the main window discards this callback during shutdown.
		v.runOnUI(func() {
			if !s.owns(run) {
				_ = handle.Close()
				return
			}
			if s.managed != nil {
				s.endpoint = managedDisplay(choice)
			}
			s.desktop = &desktopView{session: handle, mode: mode.Mode}
			s.output, s.state = nil, connected
			s.focusPending = v.sshSessionFocused(s)
			v.notifyDirty()
		})
		exitErr := handle.Wait()
		v.runOnUI(func() {
			if !s.owns(run) {
				return
			}
			s.desktop = nil
			if exitErr != nil {
				v.openFailed(s, run, exitErr)
			} else {
				disconnectSession(s)
				v.notifyDirty()
			}
			s.focusPending = v.sshSessionFocused(s)
		})
	})
}

// desktopView and its textures are owned exclusively by the UI thread.
type desktopView struct {
	network                    desktopNetwork
	waitSince                  time.Time
	session                    *app.DesktopSession
	tiles                      desktopTiles
	cursorImage                *ui.Bitmap
	updateCost                 time.Duration
	cursor                     *remote.Cursor
	mode                       string
	size, candidate, requested image.Point
	requestAt, nextFrame       time.Time
	frame                      ui.Rect
	pointer, pan, panStart     ui.Point
	panning, touched           bool
	panButton                  int
	buttons                    byte
	scroll                     ui.Point
	held                       map[ui.KeyCode]remote.Input
	epoch                      uint64
}

func (v *View) syncDesktops(visible, windowActive bool) {
	for _, tab := range v.tabs.Items {
		if tab == nil || tab.Root == nil {
			continue
		}
		for _, s := range tab.Root.Sessions() {
			if s.managedDone != nil {
				v.clearSignedOutPane(s)
			}
			d := s.desktop
			if d == nil {
				continue
			}
			shown := visible && tab == v.currentTab() && (!tab.Maximized || tab.Focused == s) && !s.closing
			display := d.session.Display()
			display.SetVisible(shown)
			if !shown && d.tiles.clear() {
				d.nextFrame = time.Time{}
				display.RequestFullRepaint()
			}
			if !shown || !windowActive || tab.Focused != s {
				d.release()
			}
		}
	}
}

func (d *desktopView) update(c *ui.Context, focused bool) {
	state := d.session.Policy().State()
	if d.epoch != state.Epoch || !focused {
		d.release()
	}
	d.epoch = state.Epoch
	if !state.Active() {
		return
	}
	display := d.session.Display()
	if len(d.tiles.parts) == 0 && !display.Pending() && display.Size() != (image.Point{}) {
		display.RequestFullRepaint()
	}
	if !display.Pending() {
		return
	}
	delay := d.nextFrame.Sub(c.Now())
	cursor, waiting := display.PresentDamage(delay <= 0, func(img *image.RGBA, damage image.Rectangle) {
		started := time.Now()
		d.tiles.update(img, damage)
		d.size = img.Rect.Size()
		d.updateCost = (3*d.updateCost + time.Since(started)) / 4
		// Let the window's refresh cadence pace normal updates. Back off when
		// copying large frames becomes costly, and cap non-focused panes at 15 Hz.
		interval := min(time.Second/30, max(time.Second/120, 2*d.updateCost))
		if !focused {
			interval = time.Second / 15
		}
		d.nextFrame = c.Now().Add(interval)
	})
	if waiting {
		c.After(delay)
	}
	if cursor != d.cursor {
		d.cursor = cursor
		d.cursorImage = nil
		if cursor != nil && cursor.Pixels != nil && !cursor.Hidden {
			d.cursorImage = ui.NewBitmap(cursor.Pixels)
		}
	}
}

func (d *desktopView) resize(c *ui.Context, mode profile.DisplayOptions, w, h, scale float32, moving bool) {
	if (d.mode != "auto" && d.mode != "fixed") || len(d.tiles.parts) == 0 || mode.ReadOnly || !d.session.Policy().State().Active() {
		return
	}
	mode.Mode = d.mode
	size := desktopSize(mode, w, h, scale)
	if moving {
		d.candidate = image.Point{}
		return
	}
	if size == d.requested {
		return
	}
	if size != d.candidate {
		d.candidate = size
		d.requestAt = c.Now().Add(300 * time.Millisecond)
	}
	if delay := d.requestAt.Sub(c.Now()); delay > 0 {
		c.After(delay)
		return
	}
	if size == d.size || d.session.Send(remote.Input{Kind: remote.Resize, X: size.X, Y: size.Y}) {
		d.requested = size
	}
}

func desktopRect(size image.Point, w, h, scale float32, actual bool, pan ui.Point) ui.Rect {
	if size.X == 0 || size.Y == 0 || w <= 0 || h <= 0 {
		return ui.Rect{}
	}
	k := min(w/float32(size.X), h/float32(size.Y))
	if actual {
		k = 1 / max(scale, 1)
	}
	dw, dh := float32(size.X)*k, float32(size.Y)*k
	x, y := (w-dw)/2, (h-dh)/2
	if x < 0 {
		x = max(w-dw, min(0, pan.X))
	}
	if y < 0 {
		y = max(h-dh, min(0, pan.Y))
	}
	return ui.Rect{X: x, Y: y, W: dw, H: dh}
}

func (v *View) desktopSurface(c *ui.Context, tab *workspaceTab, s *remoteSession, top, bottom float32, rect ui.Rect, moving bool) {
	d := s.desktop
	e := ui.Box(c).Absolute().Top(top).Bottom(bottom).Left(0).Right(0).Clip().Background(ui.Color{A: 255}).
		Label(s.paneLabel()).Focusable().FocusRing(false).Bind(&s.focus)
	if s.focusPending {
		if v.sshSessionFocused(s) {
			e.Focus()
		}
		s.focusPending = false
	}
	if e.Focused() && tab.Focused != s {
		tab.Focused = s
		s.markViewed()
	}
	focused := e.Focused() && c.WindowActive() && v.sshSessionFocused(s)
	d.update(c, focused)
	s.columns, s.rows = d.size.X, d.size.Y
	h := rect.H - top - bottom
	d.resize(c, s.endpoint.Display(), rect.W, h, v.sshAreaScale, moving)
	x, y, over := e.PointerPosition()
	d.frame = desktopRect(d.size, rect.W, h, v.sshAreaScale, d.mode == "actual", d.pan)
	_, inside := d.position(x, y)
	showCursor := d.cursor != nil && over && inside && !d.panning && !s.endpoint.Display().ReadOnly && d.session.Policy().State().Active()
	if showCursor {
		e.Cursor(ui.CursorNone)
	}
	e.InputMethod(!d.session.RequiresScanCodes()).TextCaret(ui.Rect{X: d.pointer.X, Y: d.pointer.Y, W: 1, H: 16}).HandleInput(func(ev ui.InputEvent) bool {
		if s.desktop != d || s.closing || v.currentTab() != tab || !v.isActiveSection() {
			return false
		}
		if ev.Kind == ui.InputPointerDown {
			v.focusSession(tab, s)
		}
		return d.input(ev, tab.Focused == s, s.endpoint.Display().ReadOnly)
	})
	e.Draw(func(p *ui.Painter, r ui.Rect) {
		if len(d.tiles.parts) == 0 {
			return
		}
		dst := desktopRect(d.size, r.W, r.H, p.Scale(), d.mode == "actual", d.pan)
		d.frame = dst
		dst.X += r.X
		dst.Y += r.Y
		d.tiles.paint(p, dst)
		if showCursor && d.cursorImage != nil {
			k := dst.W / float32(d.size.X)
			hot := d.cursor.Hotspot
			w, h := d.cursorImage.Size()
			cur := ui.Rect{X: r.X + x - float32(hot.X)*k, Y: r.Y + y - float32(hot.Y)*k, W: float32(w) * k, H: float32(h) * k}
			p.ImageRegion(d.cursorImage, ui.Rect{}, cur, ui.ImageOptions{})
		}
	})
	if s.endpoint.Protocol == "rdp" && s.managed == nil {
		v.desktopLoginNotice(c, s, d, top)
	}
}

// Keep the desktop visible while waiting. Never repeat authentication
// without an explicit click, and ignore a late click if graphics resumed.
func (v *View) desktopLoginNotice(c *ui.Context, s *remoteSession, d *desktopView, top float32) {
	if !d.session.Display().AwaitingDesktop() {
		d.waitSince = time.Time{}
		return
	}
	if d.waitSince.IsZero() {
		d.waitSince = c.Now()
	}
	if wait := 6*time.Second - c.Now().Sub(d.waitSince); wait > 0 {
		c.After(wait)
		return
	}
	ui.Box(c).Absolute().Top(top + theme.SpaceMD).Left(theme.SpaceMD).Right(theme.SpaceMD).Children(func() {
		notice := uikit.Banner(c, locales.T("rdpWaitingForDesktop"), uikit.BannerProps{
			Tone: uikit.ToneWarning, Action: locales.T("messageReconnect"),
		})
		if notice.Action && s.desktop == d && !s.closing && d.session.Display().AwaitingDesktop() {
			v.connectSession(s)
			c.Invalidate()
		}
	})
}

func (v *View) desktopActions(c *ui.Context, s *remoteSession) {
	d := s.desktop
	services := c.Services()
	button := uikit.IconButton(c, uikit.IconSVG(uikit.IconMore), uikit.IconButtonProps{Label: locales.T("remoteDesktop"), Variant: uikit.IconOnWindow})
	var menu []uikit.MenuEntry
	valid := func() bool { return s.desktop == d && v.sshSessionFocused(s) && !s.closing }
	actualHint := locales.T("remoteActualHintDesktop")
	if runtime.GOOS == "darwin" {
		actualHint = locales.T("remoteActualHint")
	}
	for _, option := range []struct{ mode, label string }{{"fit", locales.T("remoteFit")}, {"actual", actualHint}, {"auto", locales.T("remoteAuto")}, {"fixed", locales.T("remoteFixed")}} {
		if option.mode == "fixed" && s.endpoint.Display().Mode != "fixed" {
			continue
		}
		checked := option.mode == d.mode || option.mode == "fit" && d.mode == ""
		menu = append(menu, uikit.MenuEntry{ID: option.mode, Label: option.label, Disabled: s.endpoint.Display().ReadOnly && option.mode == "auto", Checked: &checked, Radio: true, OnChoose: func() {
			if !valid() {
				return
			}
			d.mode = option.mode
			d.pan = ui.Point{}
			d.candidate, d.requested = image.Point{}, image.Point{}
			v.invalidate()
		}})
	}
	if v.deps.ToggleFullScreen != nil {
		menu = append(menu, uikit.MenuEntry{ID: "fullscreen", Label: locales.T("remoteFullScreen"), OnChoose: v.deps.ToggleFullScreen})
	}
	policy := d.session.Policy()
	readOnly := s.endpoint.Display().ReadOnly
	if d.session.CanRefresh() {
		menu = append(menu, uikit.MenuEntry{ID: "refresh", Label: locales.T("rdpRefreshDesktop"), Disabled: !policy.State().Active(), OnChoose: func() {
			if valid() {
				d.session.Send(remote.Input{Kind: remote.Refresh})
			}
		}})
	}
	menu = append(menu, uikit.MenuEntry{Separator: true}, uikit.MenuEntry{ID: "cad", Label: "Ctrl + Alt + Delete", Disabled: readOnly || !policy.State().Active(), OnChoose: func() {
		if valid() {
			d.secureAttention()
		}
	}})
	menu = append(menu, uikit.MenuEntry{ID: "copy", Label: locales.T("remoteCopy"), Disabled: !policy.AllowsClipboard(false, "") || d.session.Display().Clipboard() == "", OnChoose: func() {
		if !valid() {
			return
		}
		text := d.session.Display().Clipboard()
		if text != "" && policy.AllowsClipboard(false, text) {
			services.WriteClipboard(text)
		}
	}}, uikit.MenuEntry{ID: "paste", Label: locales.T("remotePaste"), Disabled: readOnly || !policy.AllowsClipboard(true, ""), OnChoose: func() {
		if !valid() || !policy.AllowsClipboard(true, "") {
			return
		}
		text := services.ReadClipboard()
		if text == "" {
			return
		}
		if !policy.AllowsClipboard(true, text) {
			v.showToast(nil, host.Toast{Tone: uikit.ToneDanger, TitleText: locales.Key("remoteClipboardLimit")})
			return
		}
		if !d.session.SupportsUnicodeClipboard() && strings.IndexFunc(text, func(r rune) bool { return r > 255 }) >= 0 {
			v.showToast(nil, host.Toast{Tone: uikit.ToneDanger, TitleText: locales.Key("vncLatin1")})
			return
		}
		d.session.Send(remote.Input{Kind: remote.Clipboard, Text: text})
	}})
	uikit.MenuOn(c, button, menu, v.motion(c))
}

// The footer and tray share one latency cadence per connection. First
// observation after a long pause starts a new rate window.
type desktopNetwork struct {
	nextProbe, sampled time.Time
	received, sent     uint64
	down, up           float64
}

func (d *desktopView) sampleLatency(c *ui.Context) {
	now := c.Now()
	if !now.Before(d.network.nextProbe) {
		if !d.session.SampleLatency() {
			return
		}
		d.network.nextProbe = now.Add(sshLatencyInterval)
	}
	c.After(d.network.nextProbe.Sub(now))
}

func (d *desktopView) rates(c *ui.Context) (float64, float64) {
	n := &d.network
	now := c.Now()
	elapsed := now.Sub(n.sampled)
	if n.sampled.IsZero() || elapsed >= time.Second {
		r, w := d.session.Traffic()
		if n.sampled.IsZero() || elapsed > 2*time.Second {
			n.down, n.up = -1, -1
		} else {
			n.down = float64(r-n.received) / elapsed.Seconds()
			n.up = float64(w-n.sent) / elapsed.Seconds()
		}
		n.sampled, n.received, n.sent = now, r, w
	}
	c.After(n.sampled.Add(time.Second).Sub(now))
	return n.down, n.up
}
