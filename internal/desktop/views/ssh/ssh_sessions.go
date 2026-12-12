package sshview

import (
	"context"
	"errors"
	"net"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

type sshConnectionGroup = app.TerminalGroup

type sshRuntime struct {
	ctx    context.Context
	cancel context.CancelFunc
	handle *app.TerminalSession
}

func (run *sshRuntime) Context() context.Context {
	if run == nil {
		return nil
	}
	return run.ctx
}

func (run *sshRuntime) Stream() app.ShellStream {
	if run == nil || run.handle == nil {
		return nil
	}
	return run.handle.Stream()
}

func (run *sshRuntime) Close() {
	if run == nil {
		return
	}
	if run.cancel != nil {
		run.cancel()
	}
	if run.handle != nil {
		_ = run.handle.Close()
	}
}

func (v *View) newSSHGroup(ep profile.Endpoint) *sshConnectionGroup {
	if v.deps.App == nil {
		return nil
	}
	return v.deps.App.NewTerminalGroup(ep)
}

// A reused connection can open its shell before the new pane has ever painted.
func (v *View) initialSSHSize(session *remoteSession) (int, int) {
	t := v.tokens()
	for _, tab := range v.tabs.Items {
		if tab == nil || tab.Root.Find(session) == nil {
			continue
		}
		size := tab.workspaceSize
		if tab == v.currentTab() || size.X <= 0 {
			size = v.sshAreaSize
		}
		if size.X <= 0 || size.Y <= 0 || v.sshAreaScale <= 0 {
			break
		}
		minimum := minimumLayoutSize(tab.Root, t)
		bounds := ui.Rect{W: max(size.X, minimum.X), H: max(size.Y, minimum.Y)}
		var panes []panePlacement
		var splits []splitPlacement
		placeLayout(tab.Root, bounds, t, &panes, &splits)
		for _, pane := range panes {
			if pane.session != session {
				continue
			}
			rect := pane.rect
			if tab.Maximized && tab.Focused == session {
				rect = bounds
			}
			var header float32
			if len(panes) > 1 {
				header = t.Size.PaneHeader
			}
			grid := vt.Measure(rect.W, rect.H, header, t.Size.PaneStatusBar, 8, v.sshFont(), v.sshAreaScale)
			return grid.Columns, grid.Rows
		}
	}
	if session.columns > 0 && session.rows > 0 {
		return session.columns, session.rows
	}
	return 80, 24
}

func (v *View) connectSession(session *remoteSession) { v.startSSHSession(session, true) }

func (v *View) startSSHSession(session *remoteSession, refresh bool) {
	if !v.businessReady() || v.deps.App == nil {
		return
	}
	stopSSH(session)
	if refresh {
		session.connection, session.endpoint, session.host = v.deps.App.ReconnectTerminal(v.viewCtx(), session.connection, session.endpoint, session.temporary)
	}
	ctx, cancel := context.WithCancel(v.viewCtx())
	run := &sshRuntime{ctx: ctx, cancel: cancel}
	session.ssh, session.state = run, connecting
	session.hasNewOutput, session.hasBell = false, false
	h := session.endpoint
	showSSHMessage(session, locales.T("messageConnectingTo")+h.User+"@"+net.JoinHostPort(h.Host, strconv.Itoa(h.Port))+"…")

	group := session.connection
	if group.PlanError() != nil {
		planErr := group.PlanError()
		run.Close()
		session.state = connectionFailed
		showSSHMessage(session, locales.T("messageConnectionFailed2")+locales.ErrorText(planErr).String())
		showReconnectHint(session, false)
		return
	}

	columns, rows := v.initialSSHSize(session)
	opts := app.TerminalOptions{Startup: session.endpoint.SSH, Columns: columns, Rows: rows, Temporary: session.temporary, Password: session.tempPassword}
	session.tempPassword = ""
	opts.OnError = func(err error) {
		v.runOnUI(func() {
			if session.ssh == run && ctx.Err() == nil && session.state != connectionFailed {
				session.state = connectionFailed
				showSSHMessage(session, locales.ErrorText(err).String())
				showReconnectHint(session, false)
				v.notifyDirty()
			}
		})
	}
	v.workers.Go(func() {
		handle, err := group.Open(ctx, opts)
		if ctx.Err() != nil || v.closed.Load() {
			if handle != nil {
				_ = handle.Close()
			}
			return
		}
		v.runOnUI(func() {
			if session.ssh != run || ctx.Err() != nil {
				if handle != nil {
					v.workers.Go(func() { _ = handle.Close() })
				}
				return
			}
			if err != nil {
				run.Close()
				session.state = connectionFailed
				if errors.Is(err, app.ErrCanceled) || errors.Is(err, context.Canceled) {
					session.state = disconnected
					showSSHMessage(session, locales.ErrorText(err).String())
				} else {
					showSSHMessage(session, locales.T("messageConnectionFailed2")+locales.ErrorText(err).String())
				}
				showReconnectHint(session, false)
				v.notifyDirty()
				return
			}
			run.handle = handle
			v.attachSSH(session, run)
		})
	})
}

// Invalidate the view before canceling so late callbacks cannot reattach a channel.
func stopSSH(session *remoteSession) {
	if session == nil {
		return
	}
	if run := session.ssh; run != nil {
		session.ssh = nil
		run.Close()
	}
}

const sshLatencyInterval = 5 * time.Second

func (v *View) updateSSHLatency(c *ui.Context) {
	if !v.isActiveSection() || !v.windowVisible() || v.viewCtx().Err() != nil {
		return
	}
	tab := v.currentTab()
	if tab == nil || tab.Root == nil {
		return
	}
	var sessions []*remoteSession
	for _, session := range tab.Root.Sessions() {
		if !tab.Maximized || session == tab.Focused {
			sessions = append(sessions, session)
		}
	}
	v.sampleSSHLatency(c, sessions)
}

func (v *View) sampleSSHLatency(c *ui.Context, sessions []*remoteSession) {
	seen := map[string]bool{}
	anyActive := false
	for _, session := range sessions {
		if session.closing || session.state != connected || session.ssh == nil || session.ssh.Stream() == nil {
			continue
		}
		group := session.connection
		if group == nil || group.ID() == "" || seen[group.ID()] {
			continue
		}
		seen[group.ID()] = true
		if group.SampleLatency() {
			anyActive = true
		}
	}
	if anyActive {
		c.After(sshLatencyInterval)
	}
}

func (v *View) sshLatencyMS(session *remoteSession) int {
	if session == nil || session.state != connected || session.connection == nil {
		return -1
	}
	return session.connection.LatencyMS()
}

// sshPlatform is the platform the user pinned for an SSH host, or "" for
// automatic detection.
func sshPlatform(ep profile.Endpoint) profile.Platform {
	if ep.SSH == nil {
		return ""
	}
	return profile.Platform(ep.SSH.Platform)
}

func (v *View) hostSystem(ep profile.Endpoint) (osName, systemName string) {
	if ep.Protocol != "" && ep.Protocol != "ssh" {
		return systemIndexOSName(ep.OS), ep.System
	}
	var facts *app.HostFacts
	if v.deps.App != nil {
		facts = v.deps.App.SavedHostFacts(ep)
	}
	if platform := sshPlatform(ep); platform != "" && (facts == nil || facts.Platform != platform) {
		return factsOSName(app.HostFacts{Platform: platform}), platformDisplayName(platform)
	}
	if facts != nil {
		return factsOSName(*facts), facts.OSName
	}
	return "Linux", ""
}

func factsOSName(f app.HostFacts) string {
	switch f.Platform {
	case profile.PlatformDarwin:
		return "macOS"
	case profile.PlatformWindows:
		return "Windows"
	}
	switch f.OSID {
	case "ubuntu":
		return "Ubuntu"
	case "debian":
		return "Debian"
	case "centos":
		return "CentOS"
	case "alpine":
		return "Alpine"
	case "fedora":
		return "Fedora"
	case "arch":
		return "Arch"
	case "macos":
		return "macOS"
	case "windows":
		return "Windows"
	case "rhel":
		return "Red Hat"
	case "rocky":
		return "Rocky Linux"
	case "almalinux":
		return "AlmaLinux"
	case "opensuse", "opensuse-leap", "opensuse-tumbleweed", "opensuse-slowroll", "opensuse-microos":
		return "openSUSE"
	case "kali":
		return "Kali"
	case "linuxmint":
		return "Linux Mint"
	case "raspbian":
		return "Raspberry Pi OS"
	case "deepin":
		return "deepin"
	case "freebsd":
		return "FreeBSD"
	default:
		return "Linux"
	}
}

func systemIndexOSName(index int) string {
	switch index {
	case profile.SystemUbuntu:
		return "Ubuntu"
	case profile.SystemDebian:
		return "Debian"
	case profile.SystemCentOS:
		return "CentOS"
	case profile.SystemAlpine:
		return "Alpine"
	case profile.SystemFedora:
		return "Fedora"
	case profile.SystemArch:
		return "Arch"
	case profile.SystemMacOS:
		return "macOS"
	case profile.SystemWindows:
		return "Windows"
	case profile.SystemRedHat:
		return "Red Hat"
	case profile.SystemRockyLinux:
		return "Rocky Linux"
	case profile.SystemAlmaLinux:
		return "AlmaLinux"
	case profile.SystemOpenSUSE:
		return "openSUSE"
	case profile.SystemKali:
		return "Kali"
	case profile.SystemLinuxMint:
		return "Linux Mint"
	case profile.SystemRaspberryPiOS:
		return "Raspberry Pi OS"
	case profile.SystemDeepin:
		return "deepin"
	case profile.SystemFreeBSD:
		return "FreeBSD"
	default:
		return "Linux"
	}
}
