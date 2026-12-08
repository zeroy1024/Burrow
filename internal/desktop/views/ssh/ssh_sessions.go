package sshview

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/hostinfo"
	sshsession "github.com/zeroy1024/Burrow/internal/infra/session"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
)

// sshConnectionGroup is the lightweight desktop handle referencing a single
// ScopeTerminal connection group owned by App.Conn().
type sshConnectionGroup struct {
	id        string
	endpoint  profile.Endpoint
	planErr   error
	monitor   *monitorHandle
	fwdSynced *sshsession.ShellServices
}

type sshRuntime struct {
	ctx     context.Context
	cancel  context.CancelFunc
	handle  *svcconn.ShellHandle
	group   *sshConnectionGroup
	monitor *monitorHandle
}

func (run *sshRuntime) Context() context.Context {
	if run == nil {
		return nil
	}
	return run.ctx
}

func (run *sshRuntime) Stream() svcconn.ShellStream {
	if run == nil || run.handle == nil {
		return nil
	}
	return run.handle.Stream()
}

func (run *sshRuntime) Services() *sshsession.ShellServices {
	if run == nil || run.handle == nil {
		return nil
	}
	return run.handle.Services()
}

func (run *sshRuntime) Runner() hostinfo.Runner {
	if run == nil || run.handle == nil {
		return nil
	}
	return run.handle.Runner()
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
		run.handle = nil
	}
}

func (v *View) nextTermGroupID() string {
	v.nextConnection++
	return fmt.Sprintf("term:%d", v.nextConnection)
}

func connEndpointSpec(groupID string, ep profile.Endpoint, temporary bool, tempPassword string) svcconn.EndpointSpec {
	cloned := svccatalog.CloneEndpoint(ep)
	var route []profile.GatewayHop
	if cloned.GatewayRoute != nil {
		route = *cloned.GatewayRoute
	}
	spec := svcconn.EndpointSpec{
		ProfileID: cloned.ID,
		GroupID:   groupID,
		Endpoint:  cloned,
		Route:     route,
		Temporary: temporary,
	}
	if tempPassword != "" {
		pw := tempPassword
		spec.TempPassword = &pw
	}
	return spec
}

func (v *View) newSSHGroup(ep profile.Endpoint) *sshConnectionGroup {
	ep = svccatalog.CloneEndpoint(ep)
	frozen, err := v.catalogSvc().FreezeGatewayRoute(ep)
	if err == nil {
		ep = frozen
	}
	return &sshConnectionGroup{id: v.nextTermGroupID(), endpoint: ep, planErr: err}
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
		ep, id, _ := v.latestSessionEndpoint(session.endpoint, session.temporary)
		session.endpoint, session.host = ep, id
		session.connection = v.reconnectSSHGroup(session.connection, ep)
		if session.connection.planErr == nil {
			session.endpoint.GatewayRoute = session.connection.endpoint.GatewayRoute
		}
	}
	ctx, cancel := context.WithCancel(v.viewCtx())
	run := &sshRuntime{ctx: ctx, cancel: cancel, group: session.connection}
	session.ssh, session.state = run, connecting
	session.hasNewOutput, session.hasBell = false, false
	h := session.endpoint
	showSSHMessage(session, locales.T("messageConnectingTo")+h.User+"@"+net.JoinHostPort(h.Host, strconv.Itoa(h.Port))+"…")

	group := session.connection
	if group.planErr != nil {
		planErr := group.planErr
		run.Close()
		session.state = connectionFailed
		showSSHMessage(session, locales.T("messageConnectionFailed2")+locales.ErrorText(planErr).String())
		showReconnectHint(session, false)
		return
	}

	columns, rows := v.initialSSHSize(session)
	var env []string
	var initCommand string
	if options := session.endpoint.SSH; options != nil {
		env, initCommand = slices.Clone(options.Env), options.InitCommand
	}
	tempPassword := session.tempPassword
	session.tempPassword = ""
	spec := connEndpointSpec(group.id, group.endpoint, session.temporary, tempPassword)
	onError := func(err error) {
		v.runOnUI(func() {
			if session.ssh == run && ctx.Err() == nil && session.state != connectionFailed {
				run.detachServices()
				session.state = connectionFailed
				showSSHMessage(session, locales.ErrorText(err).String())
				showReconnectHint(session, false)
				v.notifyDirty()
			}
		})
	}
	ptyOpts := svcconn.PTYOptions{
		Columns:     columns,
		Rows:        rows,
		Env:         env,
		InitCommand: initCommand,
		OnError:     onError,
	}
	conn := v.deps.App.Conn()
	v.workers.Go(func() {
		handle, err := conn.OpenShell(ctx, svcconn.ScopeTerminal, spec, ptyOpts)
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
				if errors.Is(err, svcconn.ErrCanceled) || errors.Is(err, context.Canceled) {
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

// detachServices drops any presentation state belonging to a finished generation.
func (run *sshRuntime) detachServices() {
	if run == nil {
		return
	}
	if m := run.monitor; m != nil && m.services != nil && m.services.Context().Err() != nil && run.group != nil && run.group.monitor == m {
		m.detach()
		run.group.monitor = nil
	}
	run.monitor = nil
}

// Invalidate the view before canceling so late callbacks cannot reattach a channel.
func stopSSH(session *remoteSession) {
	if session == nil {
		return
	}
	if run := session.ssh; run != nil {
		session.ssh = nil
		run.detachServices()
		run.Close()
	}
}

// A reconnect may see changed jump credentials while the leaf is unchanged.
// Delegate dial-plan comparison to App.Conn().ReconnectGroup.
func (v *View) reconnectSSHGroup(previous *sshConnectionGroup, ep profile.Endpoint) *sshConnectionGroup {
	ep = svccatalog.CloneEndpoint(ep)
	frozen, err := v.catalogSvc().FreezeGatewayRoute(ep)
	if err == nil {
		ep = frozen
	}
	if err == nil && previous != nil && previous.planErr == nil && v.connSvc() != nil {
		spec := connEndpointSpec(previous.id, ep, false, "")
		groupID, recErr := v.connSvc().ReconnectGroup(v.viewCtx(), svcconn.ScopeTerminal, previous.id, spec)
		if recErr == nil && groupID == previous.id {
			return previous
		}
		if recErr == nil && groupID != "" {
			return &sshConnectionGroup{id: groupID, endpoint: svccatalog.CloneEndpoint(ep)}
		}
		if recErr != nil {
			return &sshConnectionGroup{id: v.nextTermGroupID(), endpoint: svccatalog.CloneEndpoint(ep), planErr: recErr}
		}
	}
	return &sshConnectionGroup{id: v.nextTermGroupID(), endpoint: svccatalog.CloneEndpoint(ep), planErr: err}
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
	conn := v.connSvc()
	if conn == nil {
		return
	}
	seen := map[string]bool{}
	anyActive := false
	for _, session := range sessions {
		if session.closing || session.state != connected || session.ssh == nil || session.ssh.Stream() == nil {
			continue
		}
		group := session.connection
		if group == nil || group.id == "" || seen[group.id] {
			continue
		}
		seen[group.id] = true
		snap, ok := conn.GroupSnapshot(svcconn.ScopeTerminal, group.id)
		if !ok || !snap.Connected || snap.LatencyUnsupported {
			continue
		}
		conn.SampleLatency(svcconn.ScopeTerminal, group.id)
		anyActive = true
	}
	if anyActive {
		c.After(sshLatencyInterval)
	}
}

func (v *View) sshLatencyMS(session *remoteSession) int {
	conn := v.connSvc()
	if conn == nil || session == nil || session.state != connected || session.connection == nil {
		return -1
	}
	snap, ok := conn.GroupSnapshot(svcconn.ScopeTerminal, session.connection.id)
	if !ok || !snap.Connected || !snap.LatencyKnown {
		return -1
	}
	return snap.LatencyMS
}

func (v *View) startSSHHostFacts(group *sshConnectionGroup) {
	conn := v.connSvc()
	if conn == nil || group == nil || group.id == "" {
		return
	}
	conn.CollectHostFacts(svcconn.ScopeTerminal, group.id)
}

// sshPlatform is the platform the user pinned for an SSH host, or "" for
// automatic detection.
func sshPlatform(ep profile.Endpoint) hostinfo.Platform {
	if ep.SSH == nil {
		return ""
	}
	return hostinfo.Platform(ep.SSH.Platform)
}

func (v *View) groupFactsKey(group *sshConnectionGroup) (string, bool) {
	if group == nil || group.planErr != nil {
		return "", false
	}
	route, err := v.catalogSvc().CaptureGatewayRoute(group.endpoint)
	if err != nil {
		return "", false
	}
	return svccatalog.HostFactsKey(route, group.endpoint), true
}

// groupPlatform chooses the collector for a transport; known is false until
// the platform is pinned or detected.
func (v *View) groupPlatform(group *sshConnectionGroup) (platform hostinfo.Platform, known bool) {
	if group == nil {
		return "", false
	}
	if platform := sshPlatform(group.endpoint); platform != "" {
		return platform, true
	}
	if conn := v.connSvc(); conn != nil {
		if snap, ok := conn.GroupSnapshot(svcconn.ScopeTerminal, group.id); ok && snap.Facts != nil {
			return snap.Facts.Platform, true
		}
	}
	if key, ok := v.groupFactsKey(group); ok {
		if facts, found := v.catalogSvc().HostFactsByKey(key); found {
			return facts.Platform, true
		}
	}
	return "", false
}

func (v *View) savedHostFacts(ep profile.Endpoint) *hostinfo.Facts {
	if ep.Protocol != "" && ep.Protocol != "ssh" {
		return nil
	}
	route, err := v.catalogSvc().CaptureGatewayRoute(ep)
	if err != nil {
		return nil
	}
	facts, ok := v.catalogSvc().HostFactsByKey(svccatalog.HostFactsKey(route, ep))
	if !ok {
		return nil
	}
	return &facts
}

func (v *View) hostSystem(ep profile.Endpoint) (osName, systemName string) {
	if ep.Protocol != "" && ep.Protocol != "ssh" {
		return systemIndexOSName(ep.OS), ep.System
	}
	facts := v.savedHostFacts(ep)
	if platform := sshPlatform(ep); platform != "" && (facts == nil || facts.Platform != platform) {
		return factsOSName(hostinfo.Facts{Platform: platform}), platformDisplayName(platform)
	}
	if facts != nil {
		return factsOSName(*facts), facts.OSName
	}
	return "Linux", ""
}

func factsOSName(f hostinfo.Facts) string {
	switch f.Platform {
	case hostinfo.Darwin:
		return "macOS"
	case hostinfo.Windows:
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
