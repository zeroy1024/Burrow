//go:build jumpserverintegration

package shell

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"fmt"
	"image/color"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/domain/asset"
	fixture "github.com/zeroy1024/Burrow/test/fixtures/jumpserver"
)

// Run in a dedicated test process. Trust the temporary HTTPS proxy only in
// this process, without modifying OS trust or production certificate checks.
func TestJumpServerWorkspace(t *testing.T) {
	t.Setenv("BURROW_DEV_PLUGIN_CATALOG_ONLY", "1")
	site := fixture.Start(t)
	t.Setenv("GODEBUG", os.Getenv("GODEBUG")+",x509usefallbackroots=1")
	roots := x509.NewCertPool()
	roots.AddCert(site.Server.Certificate())
	x509.SetFallbackRoots(roots)
	ctx, cancel := context.WithTimeout(t.Context(), 160*time.Second)
	defer cancel()
	s := newTestShell(t, t.TempDir())
	dispatch, drain := newTestUIQueue()
	s.uiDispatch = dispatch
	if err := s.core.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	var review *app.PluginReview
	if err := s.core.PluginOperation(ctx, "jumpserver", "install", ""); !errors.As(err, &review) || s.core.PluginEnabled("jumpserver") {
		t.Fatal("missing permission review", err)
	}
	if err := s.core.ConfirmPlugin(ctx, "jumpserver", "install", "", *review); err != nil {
		t.Fatal(err)
	}
	for _, info := range s.core.Plugins() {
		if info.Installed != (info.ID == "jumpserver") {
			t.Fatal("expected JumpServer as the only installed plugin", info)
		}
	}
	s.observeLifecycle()
	s.splash.dismiss()
	view := ui.NewTester(s.view, 1280, 860)
	step := func() {
		drain()
		view.Advance(100 * time.Millisecond)
		view.Frame()
	}
	settle := func() { step(); view.Advance(500 * time.Millisecond); step() }
	wait := func(what string, ready func() bool) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); ; {
			step()
			if ready() {
				settle()
				return
			}
			if ctx.Err() != nil || time.Now().After(deadline) {
				t.Fatal("timeout", what, s.ActiveModal(), view.Texts())
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	click := func(label string) {
		t.Helper()
		if err := view.Click(label); err != nil {
			t.Fatal(label, err, view.Texts())
		}
		settle()
	}
	tr := locales.T
	settle()
	click(tr("commonAdd"))
	click(tr("jmsAdd"))
	for _, field := range []struct{ name, value string }{
		{"commonName", site.Source.Name}, {"jmsSite", site.Source.Site}, {"messageUsername", site.Source.Username}, {"commonPassword", site.Password},
	} {
		r, ok := view.Find(tr(field.name))
		if !ok {
			t.Fatal("missing source field", field.name)
		}
		// Click the form label. It should focus the actual editor, including the masked password.
		view.ClickAt(r.X+80, r.Y+r.H/2)
		if !view.Focused(tr(field.name)) {
			t.Fatal("unfocused field", field.name)
		}
		view.Key(ui.Super, ui.KeyA)
		view.Type(field.value)
	}
	settle()
	click(tr("jmsSaveLogin"))
	expandRoot := func() {
		wait("authorized groups", func() bool { return view.HasText("DEFAULT") })
		click("DEFAULT")
		wait("direct assets", func() bool { return view.HasText("burrow-ssh") && view.HasText("burrow-rdp") })
	}
	expandRoot()
	if view.HasText("burrow-vnc") {
		t.Fatal("VNC asset leaked into the parent")
	}
	click("Burrow fixtures")
	wait("authorized sidebar", func() bool {
		return view.HasText("burrow-ssh") && view.HasText("burrow-vnc") && view.HasText("burrow-rdp")
	})
	sources, err := s.core.Sources(ctx)
	if err != nil || len(sources) != 1 || sources[0].PasswordSaved || sources[0].Username != site.Source.Username || sources[0].Site != site.Source.Site || len(view.OpenedURLs()) != 0 {
		t.Fatal("invalid source or browser launch", err)
	}
	id := sources[0].ID
	if view.HasText("burrow-ungranted") || s.core.SourceIdentity(id).Name != "Burrow integration" {
		t.Fatal("wrong identity or ungranted asset")
	}
	click(site.Source.Name)
	if view.HasText("burrow-ssh") {
		t.Fatal("collapsed group still rendered")
	}
	click(site.Source.Name)
	if !view.HasText("burrow-vnc") || !view.HasText("burrow-ssh") {
		t.Fatal("missing cached nested assets")
	}
	click(tr("messageMoreActionsFor") + site.Source.Name)
	click(tr("messageRefresh"))
	wait("refreshed tree", func() bool { return view.HasText("burrow-vnc") && view.HasText("burrow-rdp") })
	t.Log("verified authorized groups, direct assets, cached reopening and explicit refresh")
	open := func(proto string) {
		t.Helper()
		label := locales.Named("uikitLabelWithDetail", "label", "burrow-"+proto, "detail", proto)
		if err := view.Click(label); err != nil {
			t.Fatal("missing asset", proto, err)
		}
		if err := view.Click(label); err != nil {
			t.Fatal("cannot open asset", proto, err)
		}
		wait("choice", func() bool { return view.HasText(tr("jmsChoose")) })
		click(tr("messageConnectSession"))
	}
	ready := func(count int) bool {
		list := s.ssh.ActiveSessions()
		if len(list) != count {
			return false
		}
		for _, item := range list {
			if item.Connecting || !item.Managed {
				return false
			}
		}
		return true
	}
	submitReview := func(decision string) {
		t.Helper()
		open("ssh")
		wait("reason", func() bool { return view.HasText(tr("jmsReason")) })
		view.Type("Burrow test " + decision)
		click(tr("jmsContinue"))
		wait("review", func() bool {
			return s.ActiveModal() == "managed-authorization" && view.HasText(tr("jmsContinue")) && !view.HasText(tr("jmsReason"))
		})
		click(tr("jmsContinue"))
		if string(site.Django(t, "review.py", "TEST_REVIEW="+decision)) != "1" {
			t.Fatal("missing review", decision)
		}
	}
	submitReview("approve")
	wait("approved SSH", func() bool { return ready(1) })
	// A keystroke typed through the actual VT should reach the SSH asset.
	// The marker is random per test so a previous run cannot satisfy it.
	marker := rand.Text()
	view.Type("printf '%s' " + marker + " > /tmp/burrow-ui-session")
	view.Key(0, ui.KeyEnter)
	if err := exec.CommandContext(ctx, "docker", "exec", site.Project+"-ssh-1", "sh", "-c", `for i in $(seq 1 40); do if grep -qx "$1" /tmp/burrow-ui-session 2>/dev/null;then exit 0;fi;sleep .1;done;exit 1`, "sh", marker).Run(); err != nil {
		t.Fatal("managed SSH input", err)
	}
	if details, err := s.core.PluginDetails("jumpserver"); err != nil || details.Uses["input"].Last == 0 {
		t.Fatal("missing SSH input audit before opening a desktop", err)
	}
	t.Log("approved managed SSH and verified VT input and SSH-only audit")
	open("rdp")
	wait("RDP", func() bool { return ready(2) })
	open("vnc")
	wait("VNC", func() bool { return ready(3) })
	recent, err := s.core.ManagedAssets(ctx, id, asset.AllOrganizations, asset.Query{Directory: asset.Recent})
	if err != nil || len(recent.Items) != 3 {
		t.Fatal("missing recent assets", err, len(recent.Items))
	}
	t.Log("all three sessions active")
	snapshot := s.ssh.WorkspaceSnapshot()
	if len(snapshot.Tabs) != 3 || snapshot.Version != 3 || snapshot.Validate(nil) != nil || len(snapshot.Connections) != 0 {
		t.Fatal("invalid managed snapshot")
	}
	// Dock each inactive desktop tab at a visible edge of the SSH pane.
	s.ssh.SelectTab(0)
	settle()
	dock := func(proto, display string, col color.RGBA, remaining int) {
		t.Helper()
		name := "burrow-" + proto
		// Lion can accept the session before the X server is ready to paint.
		wait(proto+" X display", func() bool {
			return exec.CommandContext(ctx, "docker", "exec", "-u", "desktop", "-e", "DISPLAY="+display, site.Project+"-"+proto+"-1", "xdpyinfo").Run() == nil
		})
		if err := exec.CommandContext(ctx, "docker", "exec", "-u", "desktop", "-e", "DISPLAY="+display, site.Project+"-"+proto+"-1", "xsetroot", "-solid", fmt.Sprintf("#%02x%02x%02x", col.R, col.G, col.B)).Run(); err != nil {
			t.Fatal("set desktop color", proto, err)
		}
		r, ok := view.Find(tr("messageDragTab") + name)
		if !ok {
			t.Fatal("missing tab handle", proto, view.Texts())
		}
		dst, ok := view.Find("burrow-ssh" + tr("messageSshTerminal"))
		if !ok {
			t.Fatal("missing SSH pane", view.Texts())
		}
		x, y := dst.X+dst.W-22, dst.Y+dst.H/2
		if proto == "vnc" {
			x, y = dst.X+dst.W/2, dst.Y+dst.H-36
		}
		view.Press(r.X+r.W/2, r.Y+r.H/2)
		view.Move(r.X+r.W/2, r.Y+r.H+64)
		step()
		view.Move(x, y)
		step()
		view.Move(x-1, y-1)
		step()
		view.Release(x-1, y-1)
		settle()
		if s.ssh.TabCount() != remaining {
			t.Fatal("dock failed", proto, r, dst, s.ssh.TabCount())
		}
		// Verify both directions through the scaled desktop surface. The
		// X11 marker only changes color after it receives the click.
		var marker ui.Point
		hasColor := func(want color.RGBA) bool {
			bounds, found := view.Find(name + " · " + tr("remoteDesktop"))
			if !found {
				return false
			}
			pixels := view.Image()
			n := 0
			for y := int(bounds.Y); y < int(bounds.Y+bounds.H); y += 10 {
				for x := int(bounds.X); x < int(bounds.X+bounds.W); x += 10 {
					if pixels.RGBAAt(x, y) == want {
						if n == 0 {
							marker = ui.Point{X: float32(x) + 10, Y: float32(y) + 10}
						}
						n++
					}
				}
			}
			return n > 12
		}
		wait("visible "+proto+" pixels", func() bool { return hasColor(col) })
		if err := exec.CommandContext(ctx, "docker", "exec", "-d", "-u", "desktop", "-e", "DISPLAY="+display, site.Project+"-"+proto+"-1", "python3", "/usr/local/bin/paint.py").Run(); err != nil {
			t.Fatal("marker", err)
		}
		wait("green "+proto+" marker", func() bool { return hasColor(color.RGBA{G: 255, A: 255}) })
		// Do not wait for a policy round trip before sending the click.
		for _, item := range s.ssh.ActiveSessions() {
			if item.Name == name && !s.ssh.FocusSessionByID(item.SessionID) {
				t.Fatal("focus", name)
			}
		}
		settle()
		if err := view.Click(tr("jmsClipboard")); err != nil {
			t.Fatal("clipboard toggle", proto, err)
		}
		view.ClickAt(marker.X, marker.Y)
		view.Move(440, 25)
		wait("blue "+proto+" marker after clicking", func() bool { return hasColor(color.RGBA{B: 255, A: 255}) })
		if err := exec.CommandContext(ctx, "docker", "exec", "-u", "desktop", "-e", "DISPLAY="+display, site.Project+"-"+proto+"-1", "xdotool", "search", "--name", "^BurrowClickPaint$", "windowunmap").Run(); err != nil {
			t.Fatal("remove marker", err)
		}
		t.Log("toggled clipboard and immediately clicked live managed desktop", proto)
	}
	dock("rdp", ":10", color.RGBA{R: 255, A: 255}, 2)
	dock("vnc", ":1", color.RGBA{G: 255, B: 255, A: 255}, 1)
	snapshot = s.ssh.WorkspaceSnapshot()
	if !ready(3) || len(snapshot.Tabs) != 1 || snapshot.Tabs[0].Root.Count() != 3 || snapshot.Validate(nil) != nil {
		t.Fatal("invalid docked workspace")
	}
	for _, item := range s.ssh.ActiveSessions() {
		if item.Name == "burrow-rdp" && !s.ssh.FocusSessionByID(item.SessionID) {
			t.Fatal("unable to focus the RDP pane")
		}
	}
	settle()
	bounds, ok := view.Find("burrow-rdp · " + tr("remoteDesktop"))
	if !ok {
		t.Fatal("RDP pane hidden after dock")
	}
	size := theme.Current().Size
	w, h := int(bounds.W)&^1, int(bounds.H-size.PaneHeader-size.PaneStatusBar)&^1
	click(tr("remoteDesktop"))
	click(tr("remoteAuto"))
	wait("Lion resize", func() bool { return view.HasText(fmt.Sprintf("%d × %d", w, h)) })
	geometry, err := exec.CommandContext(ctx, "docker", "exec", "-u", "desktop", "-e", "DISPLAY=:10", site.Project+"-rdp-1", "xdotool", "getdisplaygeometry").Output()
	if err != nil || strings.TrimSpace(string(geometry)) != fmt.Sprintf("%d %d", w, h) {
		t.Fatal("remote and rendered sizes differ", err, w, h)
	}
	t.Log("verified Lion RDP desktop resize", w, h)
	if string(site.Django(t, "login_state.py")) != "active" {
		t.Fatal("missing password login before sign-out")
	}
	// Keep a second request pending. Sign-out needs to cancel this
	// ticket while the grant and gateway still authorize the cancellation.
	submitReview("cancel")
	wait("pending review", func() bool { return view.HasText(tr("jmsWaiting")) })
	click(tr("messageMoreActionsFor") + site.Source.Name)
	click(tr("jmsLogout"))
	wait("logout", func() bool {
		return s.core.SourceIdentity(id).ID == "" && len(s.ssh.ActiveSessions()) == 0 && view.HasText(tr("jmsSignedOut"))
	})
	if view.HasText("burrow-ssh") || view.HasText("burrow-rdp") || view.HasText("burrow-vnc") || view.HasText("JumpServer · SSH · burrow") || view.HasText("Burrow integration") {
		t.Fatal("signed-out workspace retained asset or account labels")
	}
	if saved := s.ssh.WorkspaceSnapshot(); len(saved.Tabs) != 2 || saved.Tabs[0].Root.Count() != 3 || saved.Tabs[1].Root.Count() != 1 || saved.Validate(nil) != nil {
		t.Fatal("lost managed references on logout")
	}
	if _, err := s.core.ManagedAssets(ctx, id, asset.AllOrganizations, asset.Query{Directory: asset.Recent}); err == nil {
		t.Fatal("recent assets accessible after logout")
	}
	if string(site.Django(t, "review.py", "TEST_REVIEW=closed")) != "1" {
		t.Fatal("pending approval left open")
	}
	t.Log("logout closed panes, canceled the open ticket and cleared local login")
	// Reopen the saved source. Only the username should be prefilled.
	otp := string(site.Django(t, "enroll.py"))
	click(tr("messageMoreActionsFor") + site.Source.Name)
	click(tr("jmsLogin"))
	if !view.Focused(tr("commonPassword")) || len(otp) != 6 {
		t.Fatal("missing password focus or OTP")
	}
	view.Type(site.Password)
	click(tr("jmsSavePassword"))
	view.Key(ui.Cmd, ui.KeyEnter)
	wait("login OTP", func() bool { return view.HasText(tr("jmsCode") + " · otp") })
	view.Type(otp)
	click(tr("jmsContinue"))
	expandRoot()
	wait("reopened asset list", func() bool { return view.HasText("burrow-ssh") })
	if len(view.OpenedURLs()) != 0 {
		t.Fatal("unexpected external navigation")
	}
	click(tr("messageMoreActionsFor") + site.Source.Name)
	click(tr("jmsLogout"))
	wait("second logout", func() bool { return s.core.SourceIdentity(id).ID == "" })
	sources, err = s.core.Sources(ctx)
	if err != nil || len(sources) != 1 || !sources[0].PasswordSaved {
		t.Fatal("password opt-in not persisted", err)
	}
	otp = string(site.Django(t, "enroll.py"))
	click(tr("messageMoreActionsFor") + site.Source.Name)
	click(tr("jmsLogin"))
	wait("vault OTP", func() bool { return view.HasText(tr("jmsCode") + " · otp") })
	view.Type(otp)
	click(tr("jmsContinue"))
	expandRoot()
	wait("vault asset list", func() bool { return view.HasText("burrow-ssh") })
	click(tr("messageMoreActionsFor") + site.Source.Name)
	click(tr("jmsLogout"))
	wait("vault logout", func() bool { return s.core.SourceIdentity(id).ID == "" })
	t.Log("verified opt-in vault password reuse with fresh OTP")
	details, err := s.core.PluginDetails("jumpserver")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"credentials", "challenge", "route", "assets", "terminal", "display", "input"} {
		if details.Uses[key].Last == 0 {
			t.Errorf("missing activity %s: %v", key, details.Uses)
		}
	}

}
