package desktop

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/desktop/vt"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/infra/hostinfo"
	sshsession "github.com/zeroy1024/Burrow/internal/infra/session"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
)

var errSSHConnectCanceled = svcconn.ErrCanceled

// sshConnectionGroup is the lightweight desktop handle referencing a single
// ScopeTerminal connection group owned by core.Conn().
type sshConnectionGroup struct {
	id        string
	endpoint  host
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

func (a *app) nextTermGroupID() string {
	a.nextConnection++
	return fmt.Sprintf("term:%d", a.nextConnection)
}

func (a *app) connEndpointSpec(groupID string, endpoint host, temporary bool) svcconn.EndpointSpec {
	ep := endpointFromHost(endpoint)
	var route []profile.GatewayHop
	if ep.GatewayRoute != nil {
		route = *ep.GatewayRoute
	}
	return svcconn.EndpointSpec{
		ProfileID: ep.ID,
		GroupID:   groupID,
		Endpoint:  ep,
		Route:     route,
		Temporary: temporary,
	}
}

func (a *app) newSSHGroup(endpoint host) *sshConnectionGroup {
	endpoint = sshHostSnapshot(endpoint)
	frozen, err := a.catalogSvc().FreezeGatewayRoute(endpointFromHost(endpoint))
	if err == nil {
		endpoint = hostFromEndpoint(frozen)
	}
	return &sshConnectionGroup{id: a.nextTermGroupID(), endpoint: endpoint, planErr: err}
}

// A reused connection can open its shell before the new pane has ever painted.
func (a *app) initialSSHSize(session *remoteSession) (int, int) {
	for _, tab := range a.tabs.Items {
		if tab.Root.Find(session) == nil {
			continue
		}
		size := tab.workspaceSize
		if tab == a.currentTab() || size.X <= 0 {
			size = a.sshAreaSize
		}
		if size.X <= 0 || size.Y <= 0 || a.sshAreaScale <= 0 {
			break
		}
		minimum := minimumLayoutSize(tab.Root)
		bounds := ui.Rect{W: max(size.X, minimum.X), H: max(size.Y, minimum.Y)}
		var panes []panePlacement
		var splits []splitPlacement
		placeLayout(tab.Root, bounds, &panes, &splits)
		for _, pane := range panes {
			if pane.session != session {
				continue
			}
			rect := pane.rect
			if tab.Maximized && tab.Focused == session {
				rect = bounds
			}
			surface := theme.Current()
			var header float32
			if len(panes) > 1 {
				header = surface.Size.PaneHeader
			}
			grid := vt.Measure(rect.W, rect.H, header, surface.Size.PaneStatusBar, 8, a.sshFont(), a.sshAreaScale)
			return grid.Columns, grid.Rows
		}
	}
	if session.columns > 0 && session.rows > 0 {
		return session.columns, session.rows
	}
	return 80, 24
}

func (a *app) connectSession(session *remoteSession) { a.startSSHSession(session, true) }

func (a *app) startSSHSession(session *remoteSession, refresh bool) {
	if !a.businessReady() || a.core == nil {
		return
	}
	stopSSH(session)
	if refresh {
		endpoint, id, _ := a.latestSessionEndpoint(session.endpoint, session.temporary)
		session.endpoint, session.config, session.host = endpoint, endpoint.session, id
		session.connection = a.reconnectSSHGroup(session.connection, endpoint)
		if session.connection.planErr == nil {
			session.endpoint.session.GatewayRoute = session.connection.endpoint.session.GatewayRoute
			session.config = session.endpoint.session
		}
	}
	ctx, cancel := context.WithCancel(a.appCtx())
	run := &sshRuntime{ctx: ctx, cancel: cancel, group: session.connection}
	session.ssh, session.state = run, connecting
	session.hasNewOutput, session.hasBell = false, false
	h := session.endpoint
	showSSHMessage(session, locales.T("messageConnectingTo")+h.user+"@"+net.JoinHostPort(h.address, strconv.Itoa(h.port))+"…")

	group := session.connection
	if group.planErr != nil {
		planErr := group.planErr
		run.Close()
		session.state = connectionFailed
		showSSHMessage(session, locales.T("messageConnectionFailed2")+locales.ErrorText(planErr).String())
		showReconnectHint(session, false)
		return
	}

	columns, rows := a.initialSSHSize(session)
	var env []string
	var initCommand string
	if options := session.config.SSH; options != nil {
		env, initCommand = slices.Clone(options.Env), options.InitCommand
	}
	spec := a.connEndpointSpec(group.id, group.endpoint, session.temporary)
	onError := func(err error) {
		a.dispatchUI(func() {
			if session.ssh == run && ctx.Err() == nil && session.state != connectionFailed {
				run.detachServices()
				session.state = connectionFailed
				showSSHMessage(session, locales.ErrorText(err).String())
				showReconnectHint(session, false)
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
	a.sshWorkers.Go(func() {
		handle, err := a.core.Conn().OpenShell(ctx, svcconn.ScopeTerminal, spec, ptyOpts)
		a.dispatchUI(func() {
			if session.ssh != run || ctx.Err() != nil {
				if handle != nil {
					a.sshWorkers.Go(func() { _ = handle.Close() })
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
				return
			}
			run.handle = handle
			a.attachSSH(session, run)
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
	if run := session.ssh; run != nil {
		session.ssh = nil
		run.detachServices()
		run.Close()
	}
}

func (a *app) closeConnections() {
	if a.cancel != nil {
		a.cancel()
	}
	a.syncLifecycle()
	for _, session := range a.fileSessions {
		a.disconnectFileSession(session)
		a.closeLocalFiles(session)
	}
	for _, tab := range a.tabs.Items {
		for _, session := range tab.Root.Sessions() {
			releaseSSH(session)
		}
	}
	a.promptUI.secret = ""
	if a.promptQueue != nil {
		a.promptQueue.CancelAll()
	}
	if a.core != nil {
		a.core.Conn().CloseScope(svcconn.ScopeTerminal)
	}
}

// A reconnect may see changed jump credentials while the leaf is unchanged.
// Delegate dial-plan comparison to core.Conn().ReconnectGroup.
func (a *app) reconnectSSHGroup(previous *sshConnectionGroup, endpoint host) *sshConnectionGroup {
	endpoint = sshHostSnapshot(endpoint)
	frozen, err := a.catalogSvc().FreezeGatewayRoute(endpointFromHost(endpoint))
	if err == nil {
		endpoint = hostFromEndpoint(frozen)
	}
	if err == nil && previous != nil && previous.planErr == nil && a.core != nil {
		spec := a.connEndpointSpec(previous.id, endpoint, false)
		groupID, recErr := a.core.Conn().ReconnectGroup(a.appCtx(), svcconn.ScopeTerminal, previous.id, spec)
		if recErr == nil && groupID == previous.id {
			return previous
		}
		if recErr == nil && groupID != "" {
			return &sshConnectionGroup{id: groupID, endpoint: cloneHostEndpoint(endpoint)}
		}
		if recErr != nil {
			return &sshConnectionGroup{id: a.nextTermGroupID(), endpoint: cloneHostEndpoint(endpoint), planErr: recErr}
		}
	}
	return &sshConnectionGroup{id: a.nextTermGroupID(), endpoint: cloneHostEndpoint(endpoint), planErr: err}
}

type sshPromptUIState struct {
	activeID string
	modal    uikit.ModalController
	secret   string
	open     bool
}

func (a *app) hasSSHPrompt() bool {
	return a.promptQueue != nil && a.promptQueue.Len() > 0
}

func (a *app) onConnPromptChange() {
	w := a.windowAtomic.Load()
	if w == nil {
		return
	}
	w.Update(func() {
		if a.hasSSHPrompt() && !w.IsVisible() {
			a.showMainWindow()
		}
		w.Invalidate()
	})
}

func (a *app) sshDialogs(c *ui.Context) {
	if a.promptQueue == nil {
		return
	}
	pending := a.promptQueue.Pending()
	if len(pending) == 0 {
		if a.promptUI.activeID != "" {
			a.promptUI.secret = ""
			a.promptUI.activeID = ""
			a.promptUI.open = false
		}
		return
	}
	p := pending[0]
	if a.promptUI.activeID != p.ID {
		a.promptUI.activeID = p.ID
		a.promptUI.secret = ""
		a.promptUI.open = true
		a.promptUI.modal = uikit.ModalController{}
	}
	var address string
	var title locales.Text
	var detail locales.Text
	var fingerprint, keyType string
	var echo bool
	isHostKey := p.HostKey != nil
	if isHostKey {
		address = p.HostKey.Hostname
		title = locales.FromText(p.HostKey.Title)
		if title.Empty() {
			title = locales.Key("messageTrustTheServerSHostKey")
		}
		fingerprint, keyType = p.HostKey.Fingerprint, p.HostKey.KeyType
	} else {
		address = p.Auth.Address
		title = locales.FromText(p.Auth.Title)
		if title.Empty() {
			title = locales.Key("messageEnterSshPassword")
		}
		echo = p.Auth.Echo
		parts := make([]string, 0, 3)
		if s := locales.FromText(p.Auth.Detail).String(); s != "" {
			parts = append(parts, s)
		}
		if p.Auth.Instruction != "" {
			parts = append(parts, p.Auth.Instruction)
		}
		if p.Auth.Question != "" {
			parts = append(parts, p.Auth.Question)
		}
		if len(parts) > 0 {
			detail = locales.Raw(strings.Join(parts, "\n"))
		}
	}

	t := theme.Current()
	answer := func(accepted bool) {
		if isHostKey {
			if accepted {
				p.RespondHostKey(svcconn.HostKeyDecision{Trusted: true})
			} else {
				p.Cancel()
			}
		} else {
			secret := a.promptUI.secret
			a.promptUI.secret = ""
			if accepted {
				p.RespondAuth(svcconn.AuthPromptReply{Accepted: true, Secret: secret})
			} else {
				p.Cancel()
			}
		}
		a.promptUI.modal.Close()
	}
	result := uikit.Modal(c.Key("ssh-prompt").Key(p.ID), &a.promptUI.open, uikit.ModalProps{
		Controller: &a.promptUI.modal,
		Title:      title.String(), Compact: true, Width: t.Size.HostDialogWidth,
		Motion: a.motion(c),
	}, func(parts uikit.ModalParts) {
		uikit.Text(c, address, uikit.TextProps{Style: uikit.TextSmall})
		if isHostKey {
			uikit.Text(c, locales.T("messageThisIsYourFirstConnectionToThisServerVerifyTheHostKeyFingerprint"), uikit.TextProps{Style: uikit.TextSmall})
			uikit.Text(c, fmt.Sprintf("%s\n%s", keyType, fingerprint), uikit.TextProps{Style: uikit.TextMono}).Selectable()
		} else {
			if echo {
				uikit.Input(c, &a.promptUI.secret, uikit.InputProps{Label: title.String(), Mono: true}).FillWidth().AutoFocus()
			} else {
				uikit.PasswordInput(c, &a.promptUI.secret, uikit.InputProps{Label: title.String(), Mono: true}).Input.FillWidth().AutoFocus()
			}
			d := detail.String()
			if d == "" {
				d = locales.T("messageUsedOnlyForThisConnectionAndNotSavedInTheConfiguration")
			}
			uikit.Text(c, d, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
		}
		ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			label := locales.T("messageConnect")
			if isHostKey {
				label = locales.T("messageTrustAndConnect")
			}
			uikit.Button(c, label, uikit.ButtonProps{Variant: uikit.ButtonPrimary}).OnClick(func() { answer(true) })
		})
	})
	if result.Submit {
		answer(true)
	}
	if !a.promptUI.open {
		p.Cancel()
		a.promptUI.secret = ""
		a.promptUI.activeID = ""
		if a.promptQueue.Len() > 0 {
			c.Invalidate()
		}
	}
}

const (
	sshLatencyInterval = 5 * time.Second
)

func (a *app) updateSSHLatency(c *ui.Context) {
	if a.activeSection() != sectionSSH || a.window == nil || !a.window.IsVisible() || a.ctx.Err() != nil {
		return
	}
	tab := a.currentTab()
	if tab == nil {
		return
	}
	var sessions []*remoteSession
	for _, session := range tab.Root.Sessions() {
		if !tab.Maximized || session == tab.Focused {
			sessions = append(sessions, session)
		}
	}
	a.sampleSSHLatency(c, sessions)
}

func (a *app) sampleSSHLatency(c *ui.Context, sessions []*remoteSession) {
	if a.core == nil {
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
		snap, ok := a.core.Conn().GroupSnapshot(svcconn.ScopeTerminal, group.id)
		if !ok || !snap.Connected || snap.LatencyUnsupported {
			continue
		}
		a.core.Conn().SampleLatency(svcconn.ScopeTerminal, group.id)
		anyActive = true
	}
	if anyActive {
		c.After(sshLatencyInterval)
	}
}

func (a *app) sshLatencyMS(session *remoteSession) int {
	if a.core == nil || session == nil || session.state != connected || session.connection == nil {
		return -1
	}
	snap, ok := a.core.Conn().GroupSnapshot(svcconn.ScopeTerminal, session.connection.id)
	if !ok || !snap.Connected || !snap.LatencyKnown {
		return -1
	}
	return snap.LatencyMS
}

func sshHostSnapshot(h host) host {
	if h.session.SSH != nil {
		options := *h.session.SSH
		options.Env = slices.Clone(options.Env)
		options.Forwards = slices.Clone(options.Forwards)
		h.session.SSH = &options
	}
	if h.session.Files != nil {
		options := *h.session.Files
		h.session.Files = &options
	}
	return h
}

func factsStyle(f hostinfo.Facts) systemStyle {
	switch f.Platform {
	case hostinfo.Darwin:
		return systems[macOSSystem]
	case hostinfo.Windows:
		return systems[windowsSystem]
	}
	for _, style := range systems {
		if slices.Contains(style.ids, f.OSID) {
			return style
		}
	}
	return systems[linuxSystem]
}

// sshPlatform is the platform the user pinned for an SSH host, or "" for
// automatic detection.
func sshPlatform(h host) hostinfo.Platform {
	if h.session.SSH == nil {
		return ""
	}
	return hostinfo.Platform(h.session.SSH.Platform)
}

// knownPlatform is the pinned platform, else the last detected one, else "".
func (a *app) knownPlatform(h host) hostinfo.Platform {
	if platform := sshPlatform(h); platform != "" {
		return platform
	}
	if facts := a.savedHostFacts(h); facts != nil {
		return facts.Platform
	}
	return ""
}

func (a *app) groupFactsKey(group *sshConnectionGroup) (string, bool) {
	if group == nil || group.planErr != nil {
		return "", false
	}
	ep := endpointFromHost(group.endpoint)
	route, err := a.catalogSvc().CaptureGatewayRoute(ep)
	if err != nil {
		return "", false
	}
	return svccatalog.HostFactsKey(route, ep), true
}

// groupPlatform chooses the collector for a transport; known is false until
// the platform is pinned or detected.
func (a *app) groupPlatform(group *sshConnectionGroup) (platform hostinfo.Platform, known bool) {
	if group == nil {
		return "", false
	}
	if platform := sshPlatform(group.endpoint); platform != "" {
		return platform, true
	}
	if a.core != nil {
		if snap, ok := a.core.Conn().GroupSnapshot(svcconn.ScopeTerminal, group.id); ok && snap.Facts != nil {
			return snap.Facts.Platform, true
		}
	}
	if key, ok := a.groupFactsKey(group); ok {
		if facts, found := a.catalogSvc().HostFactsByKey(key); found {
			return facts.Platform, true
		}
	}
	return "", false
}

func (a *app) savedHostFacts(h host) *hostinfo.Facts {
	if h.protocol != "" && h.protocol != "ssh" {
		return nil
	}
	ep := endpointFromHost(h)
	route, err := a.catalogSvc().CaptureGatewayRoute(ep)
	if err != nil {
		return nil
	}
	facts, ok := a.catalogSvc().HostFactsByKey(svccatalog.HostFactsKey(route, ep))
	if !ok {
		return nil
	}
	return &facts
}

func (a *app) hostSystem(h host) (systemStyle, string) {
	if h.protocol != "" && h.protocol != "ssh" {
		return systems[h.os], h.system
	}
	facts := a.savedHostFacts(h)
	if platform := sshPlatform(h); platform != "" && (facts == nil || facts.Platform != platform) {
		return factsStyle(hostinfo.Facts{Platform: platform}), platformDisplayName(platform)
	}
	if facts != nil {
		return factsStyle(*facts), facts.OSName
	}
	return systems[linuxSystem], ""
}

func (a *app) rememberHostFacts(key string, facts hostinfo.Facts) {
	updated, err := a.catalogSvc().UpdateHostFacts(key, facts)
	if err != nil {
		a.persistenceNotice(locales.Fn("messageUnableToSaveHostInformation"), err)
		return
	}
	if !updated || a.core == nil || a.core.Store() == nil {
		return
	}
	data, err := a.catalogSvc().EncodeHostFacts()
	if err != nil {
		a.persistenceNotice(locales.Fn("messageUnableToSaveHostInformation"), err)
		return
	}
	a.awaitPersist(
		a.core.SaveSettingAsync(a.appCtx(), "hostFacts", data),
		nil,
		func(err error) {
			a.persistenceNotice(locales.Fn("messageUnableToSaveHostInformation"), err)
		},
	)
}

func (a *app) startSSHHostFacts(group *sshConnectionGroup) {
	if a.core == nil || group == nil || group.id == "" {
		return
	}
	a.core.Conn().CollectHostFacts(svcconn.ScopeTerminal, group.id)
}

// draftSystemStyle prefers detected facts that agree with a pinned platform.
func (a *app) draftSystemStyle(d *hostDraft) (systemStyle, bool) {
	facts := a.draftHostFacts(d)
	if platform := hostinfo.Platform(d.platform); platform != "" && (facts == nil || facts.Platform != platform) {
		return factsStyle(hostinfo.Facts{Platform: platform}), true
	}
	if facts == nil {
		return systemStyle{}, false
	}
	return factsStyle(*facts), true
}

func (a *app) draftHostFacts(d *hostDraft) *hostinfo.Facts {
	if d.files {
		return nil
	}
	h := a.draftHost(d)
	ep := endpointFromHost(h)
	route, err := a.catalogSvc().CaptureGatewayRoute(ep)
	if err != nil {
		return nil
	}
	key := svccatalog.HostFactsKey(route, ep)
	if result := d.testResult; result != nil && result.Err == nil && result.HostFacts != nil {
		facts := *result.HostFacts
		return &facts
	}
	if facts, ok := a.catalogSvc().HostFactsByKey(key); ok {
		return &facts
	}
	return nil
}
