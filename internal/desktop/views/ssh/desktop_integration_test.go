//go:build desktopintegration

package sshview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/asset"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"github.com/zeroy1024/Burrow/test/fixtures/desktop"
)

type desktopTestHost struct {
	*delayedHost
	wake chan struct{}
}

func (h *desktopTestHost) CurrentSection() host.Section { return host.SectionSSH }
func (h *desktopTestHost) AnyModalOpen() bool           { return false }
func (h *desktopTestHost) Invalidate() {
	select {
	case h.wake <- struct{}{}:
	default:
	}
}

func fixtureEndpoint(t *testing.T, backend string, i int) (desktop.Fixture, profile.Endpoint) {
	t.Helper()
	f := desktop.Start(t, backend)
	host, port, _ := net.SplitHostPort(f.Address)
	number, _ := strconv.Atoi(port)
	ep := profile.Endpoint{Protocol: "vnc", Name: fmt.Sprintf("%s-%d", backend, i), Host: host, Port: number}
	command := func(script string) string { return desktop.Docker(t, "exec", f.ID, "sh", "-c", script) }
	if backend == "xrdp" {
		command(`for i in $(seq 1 100);do if grep -qi ':0D3D .* 0A ' /proc/net/tcp*;then exit 0;fi;sleep .1;done;exit 1`)
		ep.Protocol, ep.User = "rdp", "desktop"
		pin := strings.Fields(command(`openssl x509 -in /etc/xrdp/cert.pem -outform DER | sha256sum`))[0]
		ep.RDP = &profile.RDPOptions{Security: "tls", DisplayOptions: profile.DisplayOptions{CertificateSHA256: pin, Mode: "fixed", Width: 1024, Height: 768}}
	} else {
		command(`for i in $(seq 1 100); do if grep -qi ':170C .* 0A ' /proc/net/tcp && DISPLAY=:1 xdotool search --class XTerm >/dev/null;then exit 0;fi; sleep .1;done;exit 1`)
	}
	profile.InitializeEndpoint(&ep)

	return f, ep
}

func TestFourDesktopPanes(t *testing.T) {
	duration := time.Duration(0)
	if raw := os.Getenv("BURROW_DESKTOP_DURATION"); raw != "" {
		var err error
		duration, err = time.ParseDuration(raw)
		if err != nil || duration < 0 {
			t.Fatal("invalid duration")
		}
	}
	core := app.New(app.Capabilities{DataDir: t.TempDir()}, app.DesktopProfile())
	t.Cleanup(func() { _ = core.Close() })
	if err := core.Boot(t.Context()); err != nil || !core.BusinessReady() {
		t.Fatal("not ready", err)
	}
	h := &desktopTestHost{delayedHost: &delayedHost{queued: make(chan func(), 32)}, wake: make(chan struct{}, 1)}
	v := New(Deps{App: core, Host: h})
	backends := [...]string{"tiger", "xrdp", "x11", "xrdp"}
	var fixtures [4]desktop.Fixture
	var sessions [4]*remoteSession
	var leaves [4]*terminalLayout
	for i, backend := range backends {
		f, ep := fixtureEndpoint(t, backend, i)
		fixtures[i] = f
		s := v.newDisconnectedSession("", ep, true, nil)
		s.tempPassword = f.Password
		sessions[i] = s
		leaves[i] = &terminalLayout{Session: s}
	}
	t.Cleanup(v.Close)
	tab := &workspaceTab{id: 1, paneTab: paneTab{Focused: sessions[0], Root: &terminalLayout{
		Stacked: true, Ratio: .5, First: &terminalLayout{Ratio: .5, First: leaves[0], Second: leaves[1]}, Second: &terminalLayout{Ratio: .5, First: leaves[2], Second: leaves[3]},
	}}}
	v.tabs.Items = []*workspaceTab{tab}
	v.tabs.Active = 0
	for _, s := range sessions {
		v.startSession(s, false)
	}
	const width, height = 1152, 920
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.BeginFrame(c, ui.Point{}, true)
		ui.Column(c).Fill().Children(func() { v.terminals(c, ui.Point{X: width, Y: height}) })
	}, width, height)
	pump := func() {
		t.Helper()
		for {
			select {
			case fn := <-h.queued:
				fn()
			default:
				view.Advance(80 * time.Millisecond)
				view.Frame()
				for _, s := range sessions {
					if s.state != connecting && s.state != connected {
						t.Fatalf("%s ended: %v", s.endpoint.Name, s.output)
					}
				}
				return
			}
		}
	}
	event := func() {
		select {
		case fn := <-h.queued:
			fn()
		case <-h.wake:
		case <-time.After(60 * time.Millisecond):
		}
	}
	for limit := time.Now().Add(20 * time.Second); ; {
		pump()
		ready := 0
		for _, s := range sessions {
			if s.desktop != nil && s.desktop.size == image.Pt(1024, 768) && s.desktop.session.LatencyMS() >= 0 {
				ready++
			}
		}
		if ready == 4 {
			break
		}
		if time.Now().After(limit) {
			t.Fatal("missing initial desktops or direct TCP latency", ready)
		}
		event()
	}
	for i, s := range sessions {
		rx, tx := s.desktop.session.Traffic()
		if rx == 0 || tx == 0 {
			t.Fatal("missing desktop traffic", backends[i], rx, tx)
		}
		t.Logf("%s RTT %d ms, received %d B, sent %d B", backends[i], s.desktop.session.LatencyMS(), rx, tx)
	}
	if snapshot := v.WorkspaceSnapshot(); snapshot.Version != 3 || snapshot.Validate(nil) != nil || len(snapshot.Connections) != 0 {
		t.Fatal("invalid four pane snapshot", snapshot.Validate(nil))
	}
	// Exercise frame coalescing through window hide/show, active focus changes
	// and independently colored X displays. Check actual rendered pixels.
	start := time.Now()
	var reads int
	for round := 0; ; round++ {
		v.SyncMonitorWindow(true)
		var want [4][3]uint8
		for i, f := range fixtures {
			disp := "DISPLAY=:1"
			if backends[i] == "xrdp" {
				disp = "DISPLAY=:10"
			}
			want[i] = [3]uint8{byte(27 + i*42), byte(30 + round%4*41), byte(180 - i*28)}
			col := want[i]
			desktop.Docker(t, "exec", "-u", "desktop", "-e", disp, f.ID, "sh", "-c", fmt.Sprintf(`for i in $(seq 1 100);do if xprop -root _NET_SUPPORTING_WM_CHECK 2>/dev/null | grep -q 'window id';then xsetroot -solid '#%02x%02x%02x';exit $?;fi;sleep .1;done;exit 1`, col[0], col[1], col[2]))
		}
		v.SyncMonitorWindow(false)
		for limit := time.Now().Add(10 * time.Second); ; {
			pump()
			frame := view.Image()
			ok := 0
			for i, s := range sessions {
				if s.desktop == nil {
					t.Fatal("desktop gone", i)
				}
				r := s.layoutRect
				dst := s.desktop.frame
				x, y := int(r.X+dst.X+12), int(r.Y+v.tokens().Size.PaneHeader+dst.Y+12)
				c := frame.RGBAAt(x, y)
				if want[i] == [3]uint8{c.R, c.G, c.B} {
					ok++
				} else if time.Now().After(limit) {
					t.Fatalf("pane %d at %d,%d: got %v want %v bounds=%v,%v", i, x, y, c, want[i], r, dst)
				}
			}
			if ok == 4 {
				break
			}
			event()
		}
		reads += 4
		// Change focus through the actual UI and verify the transformed
		// pointer on that pane's X server. Vary the position on every visit
		// so a stale sample cannot satisfy the next round.
		index := round % len(sessions)
		target := sessions[index]
		dst := target.desktop.frame
		x, y := 680+(round*23)%210, 120+(round*19)%330
		view.ClickAt(target.layoutRect.X+dst.X+float32(x)*dst.W/1024,
			target.layoutRect.Y+v.tokens().Size.PaneHeader+dst.Y+float32(y)*dst.H/768)
		pump()
		if tab.Focused != target {
			t.Fatal("pointer did not focus pane", index)
		}
		display := "DISPLAY=:1"
		if backends[index] == "xrdp" {
			display = "DISPLAY=:10"
		}
		desktop.Docker(t, "exec", "-u", "desktop", "-e", display, fixtures[index].ID, "sh", "-c", `
for i in $(seq 1 50); do
    if xdotool getmouselocation --shell | awk -F= -v x="$1" -v y="$2" '
        $1 == "X" {dx = $2 - x}
        $1 == "Y" {dy = $2 - y}
        END {exit !(dx != "" && dy != "" && dx*dx <= 4 && dy*dy <= 4)}
    '; then exit 0; fi
    sleep .05
done
xdotool getmouselocation >&2
exit 1`, "sh", strconv.Itoa(x), strconv.Itoa(y))
		if round%10 == 0 || time.Since(start) >= duration {
			var stats runtime.MemStats
			runtime.ReadMemStats(&stats)
			t.Logf("elapsed=%s verified=%d pointer_checks=%d live_go_mib=%.1f goroutines=%d", time.Since(start).Round(time.Second), reads, round+1, float64(stats.HeapAlloc)/(1<<20), runtime.NumGoroutine())
		}
		if round >= len(sessions)-1 && time.Since(start) >= duration {
			break
		}
		if duration > 0 {
			next := time.Now().Add(min(time.Minute, time.Until(start.Add(duration))))
			for time.Now().Before(next) {
				select {
				case fn := <-h.queued:
					fn()
					pump()
				case <-h.wake:
					pump()
				case <-time.After(time.Until(next)):
				}
			}
		}
	}
	var done [4]<-chan struct{}
	for i, s := range sessions {
		done[i] = s.desktop.session.Done()
	}
	core.CloseInteractiveSessions()
	for i, exit := range done {
		select {
		case <-exit:
		case <-time.After(3 * time.Second):
			t.Fatal("session still alive", i)
		}
	}
}

// Run against this test's own endpoints only. Never redirect reconnect tests
// to a configured user profile, address, or host credential.
func TestDesktopReconnects(t *testing.T) {
	count := 3
	if value := os.Getenv("BURROW_DESKTOP_RECONNECTS"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > 1000 {
			t.Fatal("invalid reconnect count")
		}
		count = n
	}
	for _, backend := range []string{"tiger", "xrdp"} {
		t.Run(backend, func(t *testing.T) {
			f, ep := fixtureEndpoint(t, backend, 0)
			core := app.New(app.Capabilities{DataDir: t.TempDir()}, app.DesktopProfile())
			t.Cleanup(func() { _ = core.Close() })
			if err := core.Boot(t.Context()); err != nil || !core.BusinessReady() {
				t.Fatal("not ready", err)
			}
			h := &desktopTestHost{delayedHost: &delayedHost{queued: make(chan func(), 32)}, wake: make(chan struct{}, 1)}
			v := New(Deps{App: core, Host: h})
			t.Cleanup(v.Close)
			s := v.newDisconnectedSession("", ep, true, nil)
			tab := &workspaceTab{id: 1, paneTab: workspace.NewTab(s)}
			v.tabs.Items = []*workspaceTab{tab}
			v.tabs.Active = 0
			firstID := s.id
			var prior *paneRuntime
			for i := 0; i <= count; i++ {
				s.tempPassword = f.Password
				v.startSession(s, i != 0)
				if s.id != firstID || s.runtime == prior || s.tempPassword != "" || s.connection != nil {
					t.Fatal("attempt identity or credential leak", i)
				}
				prior = s.runtime
				timer := time.NewTimer(15 * time.Second)
				ready := false
				for !ready {
					if s.awaitingConnect() {
						t.Fatal("attempt ended without frame", i, s.output)
					}
					if s.desktop != nil {
						// A cursor update can precede every pixel. Consume it as a UI
						// frame so the next decoder update can wake the pane.
						s.desktop.session.Display().Present(func(frame *image.RGBA) {
							ready = frame.Bounds().Size() == image.Pt(1024, 768) && len(frame.Pix) == 4*1024*768
						})
						if ready {
							break
						}
					}
					select {
					case fn := <-h.queued:
						fn()
					case <-h.wake:
					case <-timer.C:
						t.Fatal("missing frame", i)
					}
				}
				timer.Stop()
				handle := s.desktop.session
				disconnectSession(s)
				if s.desktop != nil || s.runtime != nil {
					t.Fatal("pane retained a transport", i)
				}
				select {
				case <-handle.Done():
				case <-time.After(2 * time.Second):
					t.Fatal("session did not drain", i)
				}
				if i == 0 || i%20 == 0 || i == count {
					runtime.GC()
					var stats runtime.MemStats
					runtime.ReadMemStats(&stats)
					t.Logf("completed reconnects=%d live_go_mib=%.1f goroutines=%d", i, float64(stats.HeapAlloc)/(1<<20), runtime.NumGoroutine())
				}
			}
		})
	}
}

// Dock live tabs via the same landing path as a user drag. The fourth
// reference is intentionally signed out: it must never fall back to TCP.
func TestMixedRemoteWorkspace(t *testing.T) {
	ssh, fingerprint := desktop.SSH(t)
	vnc, vncEP := fixtureEndpoint(t, "tiger", 1)
	rdp, rdpEP := fixtureEndpoint(t, "xrdp", 2)
	addr, port, err := net.SplitHostPort(ssh.Address)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(port)
	prompts := app.NewPromptQueue(nil)
	caps := app.Capabilities{DataDir: t.TempDir(), Prompter: prompts}
	a := app.New(caps, app.DesktopProfile())
	t.Cleanup(func() { _ = a.Close() })
	if err = a.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	h := &desktopTestHost{delayedHost: &delayedHost{queued: make(chan func(), 256)}, wake: make(chan struct{}, 1)}
	v := New(Deps{App: a, Host: h})
	t.Cleanup(v.Close)
	const w, hgt = 1280, 860
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.BeginFrame(c, ui.Point{}, true)
		ui.Column(c).Fill().Children(func() { v.terminals(c, ui.Point{X: w, Y: hgt}) })
	}, w, hgt)
	pump := func() {
		t.Helper()
		for _, prompt := range prompts.Pending() {
			if prompt.HostKey == nil || prompt.HostKey.Certificate || prompt.HostKey.Fingerprint != fingerprint {
				prompt.Cancel()
				t.Fatal("unexpected prompt")
			}
			prompt.RespondHostKey(app.HostKeyDecision{Trusted: true})
		}
		for {
			select {
			case fn := <-h.queued:
				fn()
			default:
				tt.Advance(100 * time.Millisecond)
				tt.Frame()
				return
			}
		}
	}
	wait := func(what string, ready func() bool) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); ; {
			pump()
			if ready() {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal(what)
			}
			select {
			case fn := <-h.queued:
				fn()
			case <-h.wake:
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	v.OpenEndpoint(profile.Endpoint{Name: "SSH", Host: addr, User: "burrow", Port: n}, ssh.Password)
	tab := v.currentTab()
	shell := tab.Focused
	wait("SSH connection", func() bool { return shell.state == connected && shell.terminal != nil })
	coreRun := shell.runtime
	tt.Type("printf 'burrow-%s\\n' mixed")
	tt.Key(0, ui.KeyEnter)
	wait("terminal reply", func() bool { return strings.Contains(shell.terminal.view.Text(), "burrow-mixed") })
	dock := func(target *remoteSession, zone dropZone) *remoteSession {
		src := v.currentTab()
		pane := src.Focused
		previous := pane.runtime
		v.dockSession(tab, target, paneTransfer{tab: src, session: pane, fromTab: true}, paneDropPlan{zone: zone})
		tt.Advance(time.Second)
		pump()
		if !v.FocusSessionByID(pane.id) || v.currentTab() != tab || pane.runtime != previous {
			t.Fatal("dock replaced transport")
		}
		return pane
	}
	v.OpenEndpoint(rdpEP, rdp.Password)
	windows := dock(shell, dropRight)
	v.OpenEndpoint(vncEP, vnc.Password)
	linux := dock(shell, dropBottom)
	wait("desktop first frames", func() bool {
		for _, p := range []*remoteSession{linux, windows} {
			if p.awaitingConnect() {
				t.Fatal(p.endpoint.Protocol, p.output)
			}
			if p.desktop == nil || p.desktop.size != image.Pt(1024, 768) {
				return false
			}
		}
		return true
	})
	ref := asset.Ref{SourceID: "site", IdentityID: "operator", OrgID: "org", AssetID: "machine", Protocol: "vnc", AccountID: "acct"}
	v.OpenManaged(asset.Choice{Ref: ref, Name: "placeholder", Address: "managed.test", Account: "private-account"})
	pending := dock(windows, dropBottom)
	wait("missing login did not leave a disconnected placeholder", pending.awaitingConnect)
	if pending.desktop != nil || pending.connection != nil || tab.Root.Count() != 4 || v.TabCount() != 1 || len(v.ActiveSessions()) != 3 {
		t.Fatal("bad mixed tree")
	}
	if !v.FocusSessionByID(windows.id) || v.supportsSSHControls() {
		t.Fatal("SSH commands leaked")
	}
	v.ToggleZoom()
	pump()
	if !tab.Maximized || windows.desktop == nil || shell.runtime != coreRun || !v.FocusSessionByID(shell.id) || !v.supportsSSHControls() {
		t.Fatal("lost session on focus change")
	}
	if tab.Maximized {
		v.ToggleZoom()
	}
	v.focusSession(tab, linux)
	v.ToggleZoom()
	tt.Advance(time.Second)
	pump()
	ws := v.WorkspaceSnapshot()
	if ws.Validate(nil) != nil || ws.Version != workspace.RemoteVersion || len(ws.Tabs) != 1 || len(ws.Connections) != 1 || !ws.Tabs[0].Maximized {
		t.Fatal("invalid workspace", ws.Validate(nil))
	}
	data, err := json.Marshal(ws)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{ssh.Password, rdp.Password, vnc.Password, "private-account", "managed.test"} {
		if bytes.Contains(data, []byte(s)) {
			t.Fatal("private detail in snapshot")
		}
	}
	if err = a.SaveCatalogWithWorkspace(t.Context(), &ws, nil); err != nil {
		t.Fatal(err)
	}
	v.Close()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := app.New(caps, app.DesktopProfile())
	defer restarted.Close()
	if err := restarted.Boot(t.Context()); err != nil || restarted.WorkspaceLoadErr() != nil {
		t.Fatal("restore failed", err, restarted.WorkspaceLoadErr())
	}
	stored := restarted.SavedWorkspace()
	if stored == nil || stored.Validate(nil) != nil {
		t.Fatal("missing persisted workspace")
	}
	restored := New(Deps{App: restarted, Host: h})
	defer restored.Close()
	restored.RestoreWorkspace(*stored)
	clone := restored.currentTab()
	if clone == nil || !clone.Maximized || clone.Root.Count() != 4 || clone.Focused.endpoint.Protocol != "vnc" || clone.Focused.managed != nil {
		t.Fatal("lost focused desktop")
	}
	found := false
	for _, s := range clone.Root.Sessions() {
		if s.runtime != nil || s.desktop != nil || !s.awaitingConnect() || s.localSSH() != (s.connection != nil) {
			t.Fatal("incorrect restore")
		}
		if s.managed != nil {
			found = *s.managed == ref && s.endpoint.Host == ""
		}
	}
	if !found {
		t.Fatal("lost managed placeholder")
	}
	t.Log("SSH input, RDP/VNC surfaces, signed-out managed pane, dock, focus, maximize and V3 restore verified")
}

func TestDesktopRemoteLogout(t *testing.T) {
	f, ep := fixtureEndpoint(t, "xrdp", 0)
	core := app.New(app.Capabilities{DataDir: t.TempDir()}, app.DesktopProfile())
	t.Cleanup(func() { _ = core.Close() })
	if err := core.Boot(t.Context()); err != nil || !core.BusinessReady() {
		t.Fatal("boot", err)
	}
	session, err := core.OpenDesktop(t.Context(), app.DesktopOptions{Endpoint: ep, Password: f.Password})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	// Exit the remote window manager. The host must receive a clean end
	// without requesting a local disconnect or terminating the worker.
	desktop.Docker(t, "exec", "-u", "desktop", "-e", "DISPLAY=:10", f.ID, "sh", "-ec", `
 for i in $(seq 1 120); do
    if xprop -root _NET_SUPPORTING_WM_CHECK 2>/dev/null | grep -q 'window id'; then
        openbox --exit
        sleep .25
        if ! xprop -root _NET_SUPPORTING_WM_CHECK 2>/dev/null | grep -q 'window id'; then exit 0; fi
    fi
    sleep .1
 done
 exit 1`)
	select {
	case <-session.Done():
		if err := session.Wait(); err != nil {
			t.Fatal("remote logout reported as a failure", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("session did not end after logout")
	}
}
