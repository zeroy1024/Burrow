package desktop

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/fileclient"
	"github.com/zeroy1024/Burrow/internal/hostinfo"
	"github.com/zeroy1024/Burrow/internal/locales"
	sshsession "github.com/zeroy1024/Burrow/internal/session"
	"github.com/zeroy1024/Burrow/internal/sshclient"
	"github.com/zeroy1024/Burrow/internal/terminalpane"
	"github.com/zeroy1024/Burrow/internal/theme"
	"github.com/zeroy1024/Burrow/internal/uikit"
	"github.com/zeroy1024/Burrow/internal/vault"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

var errSSHConnectCanceled = locales.Err("messageSshConnectionCancelled")

// Connection settings and published UI snapshots belong to the desktop owner.
type sshConnectionGroup struct {
	transport  sshsession.Group
	id         int
	endpoint   host
	plan       sshDialPlan
	planErr    error
	latency    sshLatencyState
	facts      hostFactsProbe
	monitor    *monitorState
	forwarding *sshForwardState
}

type sshRuntime struct {
	*sshsession.Shell
	group      *sshConnectionGroup
	monitor    *monitorState
	forwarding *sshForwardState
}

func (a *app) newSSHGroup(endpoint host) *sshConnectionGroup {
	a.nextConnection++
	endpoint = sshHostSnapshot(endpoint)
	plan, err := a.captureSSHPlan(endpoint)
	if err == nil {
		route := plan.route
		endpoint.session.GatewayRoute = &route
	}
	return &sshConnectionGroup{id: a.nextConnection, endpoint: endpoint, plan: plan, planErr: err}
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
			grid := terminalpane.Measure(rect.W, rect.H, header, surface.Size.PaneStatusBar, 8, a.sshFont(), a.sshAreaScale)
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
	if !a.businessReady() {
		return
	}
	stopSSH(session)
	if refresh {
		endpoint, id, _ := a.latestSessionEndpoint(session.endpoint, session.temporary)
		session.endpoint, session.config, session.host = endpoint, endpoint.session, id
		session.connection = a.reconnectSSHGroup(session.connection, endpoint)
		if session.connection.planErr == nil {
			route := session.connection.plan.route
			session.endpoint.session.GatewayRoute = &route
			session.config = session.endpoint.session
		}
	}
	run := &sshRuntime{Shell: sshsession.NewShell(a.ctx), group: session.connection}
	ctx := run.Context()
	session.ssh, session.state = run, connecting
	session.hasNewOutput, session.hasBell = false, false
	h := session.endpoint
	showSSHMessage(session, locales.T("messageConnectingTo")+h.user+"@"+net.JoinHostPort(h.address, strconv.Itoa(h.port))+"…")
	request := &run.Request
	request.Failed = func(err error) {
		if session.ssh != run || ctx.Err() != nil {
			return
		}
		run.Close()
		session.state = connectionFailed
		if errors.Is(err, errSSHConnectCanceled) {
			session.state = disconnected
			showSSHMessage(session, err.Error())
		} else {
			showSSHMessage(session, locales.T("messageConnectionFailed2")+err.Error())
		}
		showReconnectHint(session, false)
	}
	request.Ready = func(connection *sshclient.Connection) {
		columns, rows := a.initialSSHSize(session)
		var env []string
		var initCommand string
		if options := session.config.SSH; options != nil {
			env, initCommand = slices.Clone(options.Env), options.InitCommand
		}
		onError := func(err error) {
			a.window.Update(func() {
				if session.ssh == run && ctx.Err() == nil && session.state != connectionFailed {
					run.detachServices()
					session.state = connectionFailed
					showSSHMessage(session, err.Error())
					showReconnectHint(session, false)
				}
			})
		}
		opts := sshclient.ShellOptions{Columns: columns, Rows: rows, Env: env, InitCommand: initCommand, OnError: onError}
		a.sshWorkers.Go(func() {
			run.Open(connection, opts, a.window.Update, func() {
				if session.ssh != run || session.state == connectionFailed {
					run.Close()
					return
				}
				a.attachSSH(session, run)
			})
		})
	}
	a.acquireSSH(session.connection, request)
}

func (a *app) acquireSSH(group *sshConnectionGroup, request *sshsession.Request) {
	if !a.businessReady() {
		request.Failed(errAppUnavailable)
		return
	}
	attempt := group.transport.Acquire(a.ctx, request)
	if attempt == nil {
		return
	}
	plan, planErr := group.plan, group.planErr
	a.sshWorkers.Go(func() {
		attempt.Run(func(ctx context.Context) (*sshclient.Connection, error) {
			if planErr != nil {
				return nil, planErr
			}
			return a.dialSSHPlan(ctx, plan, sshSecretsOverride{}, nil)
		}, a.window.Update)
	})
}

// detachServices drops any presentation state belonging to a finished generation.
func (run *sshRuntime) detachServices() {
	run.EndServices()
	if m := run.monitor; m != nil && m.Context().Err() != nil && run.group.monitor == m {
		run.group.monitor = nil
	}
	if state := run.forwarding; state != nil && state.Context().Err() != nil && run.group.forwarding == state {
		run.group.forwarding = nil
	}
	run.monitor, run.forwarding = nil, nil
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
	a.cancel()
	a.syncLifecycle()
	for _, session := range a.fileSessions {
		a.disconnectFileSession(session)
		a.closeLocalFiles(session)
		session.ftpSecret = ""
	}
	for _, tab := range a.tabs.Items {
		for _, session := range tab.Root.Sessions() {
			releaseSSH(session)
		}
	}
	for _, prompt := range a.sshPrompts {
		prompt.secret = ""
	}
	a.sshPrompts = nil
}

// A reconnect may see changed jump credentials while the leaf is unchanged.
// Refresh the complete immutable plan for this consumer; siblings keep theirs.
func (a *app) reconnectSSHGroup(previous *sshConnectionGroup, endpoint host) *sshConnectionGroup {
	plan, err := a.captureSSHPlan(endpoint)
	if err == nil && previous != nil && previous.planErr == nil && sameSSHPlan(previous.plan, plan) {
		return previous
	}
	a.nextConnection++
	if err == nil {
		route := plan.route
		endpoint.session.GatewayRoute = &route
	}
	return &sshConnectionGroup{id: a.nextConnection, endpoint: cloneHostEndpoint(endpoint), plan: plan, planErr: err}
}

func sameSSHPlan(left, right sshDialPlan) bool {
	if gatewayRuntimeKey(left.route, left.steps, left.gatewayScope) != gatewayRuntimeKey(right.route, right.steps, right.gatewayScope) {
		return false
	}
	if left.trust != right.trust || len(left.steps) != len(right.steps) {
		return false
	}
	liveness := func(h host) [2]int {
		if h.session.SSH != nil {
			return [2]int{h.session.SSH.KeepAlive, h.session.SSH.HealthCheck}
		}
		return [2]int{}
	}
	for index, one := range left.steps {
		two := right.steps[index]
		a, b := one.endpoint, two.endpoint
		if a.address != b.address || a.port != b.port || a.user != b.user || a.session.ID != b.session.ID ||
			a.session.Auth != b.session.Auth || a.session.KeyID != b.session.KeyID || a.session.PasswordSaved != b.session.PasswordSaved || a.session.PasswordRevision != b.session.PasswordRevision ||
			!a.session.UpdatedAt.Equal(b.session.UpdatedAt) || liveness(a) != liveness(b) ||
			one.key.ID != two.key.ID || one.key.SecretID != two.key.SecretID || one.key.Fingerprint != two.key.Fingerprint {
			return false
		}
	}
	return true
}

type sshPrompt struct {
	modal                uikit.ModalController
	ctx                  context.Context
	address              string
	title                locales.Text
	confirmLabel, detail locales.Text
	fingerprint, keyType string
	secret               string
	open                 bool
	responded            bool
	echo                 bool
	answer               chan sshAnswer
}

type sshAnswer struct {
	accepted bool
	secret   string
}

// SSH workers wait here; only the window's main thread owns the prompt queue.
func (a *app) askSSH(ctx context.Context, prompt *sshPrompt) sshAnswer {
	a.mcpPromptChanged(ctx, true, prompt.title.String())
	defer a.mcpPromptChanged(ctx, false, prompt.title.String())
	prompt.ctx, prompt.open, prompt.answer = ctx, true, make(chan sshAnswer, 1)
	a.window.Update(func() {
		if ctx.Err() == nil {
			a.sshPrompts = append(a.sshPrompts, prompt)
			if !a.window.IsVisible() {
				a.showMainWindow()
			}
		}
	})
	select {
	case answer := <-prompt.answer:
		return answer
	case <-ctx.Done():
		a.window.Invalidate()
		return sshAnswer{}
	}
}

func (a *app) sshDialogs(c *ui.Context) {
	a.sshPrompts = slices.DeleteFunc(a.sshPrompts, func(p *sshPrompt) bool {
		if p.responded || p.ctx.Err() == nil {
			return false
		}
		p.secret = ""
		return true
	})
	if len(a.sshPrompts) == 0 {
		return
	}
	p := a.sshPrompts[0]
	t := theme.Current()
	answer := func(accepted bool) {
		if p.responded {
			return
		}
		p.responded = true
		p.answer <- sshAnswer{accepted: accepted, secret: p.secret}
		p.secret = ""
		p.modal.Close()
	}
	result := uikit.Modal(c.Key("ssh-prompt").Key(p), &p.open, uikit.ModalProps{
		Controller: &p.modal,
		Title:      p.title.String(), Compact: true, Width: t.Size.HostDialogWidth,
		Motion: a.motion(c),
	}, func(parts uikit.ModalParts) {
		uikit.Text(c, p.address, uikit.TextProps{Style: uikit.TextSmall})
		if p.fingerprint != "" {
			uikit.Text(c, locales.T("messageThisIsYourFirstConnectionToThisServerVerifyTheHostKeyFingerprint"), uikit.TextProps{Style: uikit.TextSmall})
			uikit.Text(c, fmt.Sprintf("%s\n%s", p.keyType, p.fingerprint), uikit.TextProps{Style: uikit.TextMono}).Selectable()
		} else {
			if p.echo {
				uikit.Input(c, &p.secret, uikit.InputProps{Label: p.title.String(), Mono: true}).FillWidth().AutoFocus()
			} else {
				uikit.PasswordInput(c, &p.secret, uikit.InputProps{Label: p.title.String(), Mono: true}).Input.FillWidth().AutoFocus()
			}
			detail := p.detail.String()
			if detail == "" {
				detail = locales.T("messageUsedOnlyForThisConnectionAndNotSavedInTheConfiguration")
			}
			uikit.Text(c, detail, uikit.TextProps{Style: uikit.TextSmall, Tone: uikit.ToneSecondary})
		}
		ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
			uikit.Button(c, locales.T("commonCancel"), uikit.ButtonProps{}).OnClick(parts.RequestDismiss)
			label := locales.T("messageConnect")
			if p.fingerprint != "" {
				label = locales.T("messageTrustAndConnect")
			}
			if !p.confirmLabel.Empty() {
				label = p.confirmLabel.String()
			}
			uikit.Button(c, label, uikit.ButtonProps{Variant: uikit.ButtonPrimary}).OnClick(func() { answer(true) })
		})
	})
	if result.Submit {
		answer(true)
	}
	if !p.open {
		// Escape and clicking the backdrop cancel through the same path as the button.
		if !p.responded {
			answer(false)
		}
		p.secret = ""
		a.sshPrompts = a.sshPrompts[1:]
		if len(a.sshPrompts) > 0 {
			c.Invalidate()
		}
	}
}

const (
	sshLatencyInterval = 5 * time.Second
	sshLatencyMaxAge   = 2 * sshLatencyInterval
)

// Window-thread state belongs to the connection group, not a focused Shell or
// the monitor panel. Moving panes keeps the same sample and transport.
type sshLatencyState struct {
	connection  *sshclient.Connection
	pending     bool
	unsupported bool
	next        time.Time
	updated     time.Time
	elapsed     time.Duration
}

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

// sampleSSHLatency reads passive TCP RTT for shown connections, once per
// interval for each connection group, whichever window shows them.
func (a *app) sampleSSHLatency(c *ui.Context, sessions []*remoteSession) {
	seen := map[*sshConnectionGroup]bool{}
	for _, session := range sessions {
		if session.closing || session.state != connected || session.ssh == nil || session.ssh.Stream() == nil {
			continue
		}
		group := session.connection
		if group == nil || group.transport.Connection() == nil || seen[group] {
			continue
		}
		seen[group] = true
		connection := group.transport.Connection()
		state := &group.latency
		if state.connection != connection {
			*state = sshLatencyState{connection: connection}
		}
		if state.unsupported || state.pending {
			continue
		}
		if remaining := state.next.Sub(c.Now()); remaining > 0 {
			c.After(remaining)
			continue
		}
		state.pending, state.next = true, c.Now().Add(sshLatencyInterval)
		c.After(sshLatencyInterval)
		a.sshWorkers.Go(func() {
			elapsed, err := connection.TCPRTT()
			a.window.Update(func() {
				if a.ctx.Err() != nil || group.transport.Connection() != connection || state.connection != connection {
					return
				}
				state.pending = false
				if err != nil {
					state.updated = time.Time{}
					if errors.Is(err, errors.ErrUnsupported) {
						state.unsupported = true
					}
					return
				}
				state.elapsed, state.updated = elapsed, time.Now()
			})
		})
	}
}

func sshLatencyMS(session *remoteSession, now time.Time) int {
	if session.state != connected || session.connection == nil {
		return -1
	}
	state := &session.connection.latency
	if state.connection != session.connection.transport.Connection() || state.updated.IsZero() || now.Sub(state.updated) >= sshLatencyMaxAge {
		return -1
	}
	return int(state.elapsed.Milliseconds())
}

type sshDialStep struct {
	endpoint host
	key      managedKey
}

// Plans contain value snapshots only. Workers never inspect the live catalogs
// while the window thread edits or reorders them.
type sshDialPlan struct {
	route         []gatewayHop
	gatewayScope  string
	promptChanged func(bool, string)
	// hopProgress observes actual connection/authentication stages; a ready SSH
	// gateway also proves the upstream hops that its transport passed through.
	hopProgress func(index int, ready bool)
	steps       []sshDialStep
	trust       sshclient.HostKeyStore
}

type sshSecretsOverride struct {
	password, passphrase *string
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

// captureSSHPlan is called on the window thread before starting a worker.
func (a *app) captureSSHPlan(endpoint host) (sshDialPlan, error) {
	route, err := a.captureGatewayRoute(endpoint)
	if err != nil {
		return sshDialPlan{}, err
	}
	plan, err := a.captureGatewayPlan(route)
	if err != nil {
		return plan, err
	}
	step := sshDialStep{endpoint: sshHostSnapshot(endpoint)}
	if endpoint.session.Auth == "key" {
		step.key, err = a.keyByID(endpoint.session.KeyID)
		if err != nil {
			return plan, err
		}
	}
	plan.steps = append(plan.steps, step)
	return plan, nil
}

func (a *app) captureGatewayPlan(route []gatewayHop) (sshDialPlan, error) {
	plan := sshDialPlan{trust: a.store, route: route}
	for _, hop := range route {
		if hop.Kind != "ssh" {
			continue
		}
		h := transferStoredHost(*hop.SSH)
		step := sshDialStep{endpoint: h}
		if h.session.Auth == "key" {
			var err error
			step.key, err = a.keyByID(h.session.KeyID)
			if err != nil {
				return plan, err
			}
		}
		plan.steps = append(plan.steps, step)
	}
	return plan, nil
}

func (a *app) dialSSHPlan(ctx context.Context, plan sshDialPlan, override sshSecretsOverride, result *connectionTestResult) (*sshclient.Connection, error) {
	if plan.promptChanged != nil {
		ctx = context.WithValue(ctx, mcpPromptObserverKey{}, plan.promptChanged)
	}
	dial, release, err := a.gatewayDialer(ctx, plan)
	if err != nil {
		return nil, err
	}
	connection, err := a.openSSHStep(ctx, plan.steps[len(plan.steps)-1], plan.trust, dial, override, result)
	if err != nil {
		release()
		return nil, err
	}
	a.sshWorkers.Go(func() { connection.Wait(); release() })
	return connection, nil
}

func (a *app) sshRuntimeConfig(ctx context.Context, step sshDialStep, override sshSecretsOverride) (sshclient.Config, error) {
	h := step.endpoint
	cfg := sshclient.Config{Host: strings.Trim(h.address, "[]"), Port: h.port, User: h.user, Auth: h.session.Auth, KeepAlive: 30 * time.Second}
	if cfg.User == "" {
		current, err := user.Current()
		if err != nil {
			return cfg, err
		}
		cfg.User = current.Username
	}
	if options := h.session.SSH; options != nil {
		cfg.KeepAlive = time.Duration(options.KeepAlive) * time.Second
		cfg.HealthCheck = time.Duration(options.HealthCheck) * time.Second
	}
	address := cfg.User + "@" + net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	cfg.KeyboardInteractive = func(user, instruction string, questions []string, echoes []bool) ([]string, error) {
		answers := make([]string, 0, len(questions))
		for index, question := range questions {
			answer := a.askSSH(ctx, &sshPrompt{
				title: locales.Key("messageSshInteractiveAuthentication"), address: address, detail: locales.Raw(instruction + "\n" + question),
				echo: index < len(echoes) && echoes[index],
			})
			if !answer.accepted {
				clear(answers)
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, errSSHConnectCanceled
			}
			answers = append(answers, answer.secret)
		}
		return answers, nil
	}
	switch cfg.Auth {
	case "", "password":
		cfg.Auth = "password"
		if override.password != nil {
			cfg.Password = *override.password
			return cfg, nil
		}
		if h.session.PasswordSaved {
			secret, err := a.sessionPassword(h)
			if err == nil {
				cfg.Password = secret
				return cfg, nil
			}
			if !errors.Is(err, vault.ErrNotFound) {
				return cfg, locales.Errf("messageReadSessionPassword", err)
			}
		}
		answer := a.askSSH(ctx, &sshPrompt{title: locales.Key("messageEnterSshPassword"), address: address})
		if !answer.accepted {
			if ctx.Err() != nil {
				return cfg, ctx.Err()
			}
			return cfg, errSSHConnectCanceled
		}
		cfg.Password = answer.secret
	case "key":
		data, err := a.vault.Get(ctx, step.key.SecretID)
		if err != nil {
			return cfg, locales.Errf("messageReadPrivateKey", err)
		}
		defer clear(data)
		cfg.Signer, err = ssh.ParsePrivateKey(data)
		var encrypted *ssh.PassphraseMissingError
		if err == nil {
			return cfg, nil
		}
		if !errors.As(err, &encrypted) {
			return cfg, locales.Errf("messageParsePrivateKey", err)
		}
		if override.passphrase != nil {
			cfg.Passphrase = *override.passphrase
		} else {
			secret, err := a.vault.Get(ctx, "key/"+step.key.ID+"/passphrase")
			if err != nil && !errors.Is(err, vault.ErrNotFound) {
				return cfg, locales.Errf("messageReadPrivateKeyPassphrase", err)
			}
			cfg.Passphrase = string(secret)
			clear(secret)
		}
		if cfg.Passphrase == "" {
			answer := a.askSSH(ctx, &sshPrompt{title: locales.Key("messageEnterPrivateKeyPassphrase"), address: address})
			if !answer.accepted {
				if ctx.Err() != nil {
					return cfg, ctx.Err()
				}
				return cfg, errSSHConnectCanceled
			}
			cfg.Passphrase = answer.secret
		}
		cfg.Signer, err = ssh.ParsePrivateKeyWithPassphrase(data, []byte(cfg.Passphrase))
		cfg.Passphrase = ""
		if err != nil {
			return cfg, locales.Errf("messageParsePrivateKey", err)
		}
	case "agent":
	default:
		return cfg, locales.Errf("messageUnsupportedSshAuthenticationMethod", cfg.Auth)
	}
	return cfg, nil
}

func (a *app) sshHostKeyAlgorithms(ctx context.Context, trust sshclient.HostKeyStore, host string, port int) []string {
	return sshclient.PreferredHostKeyAlgorithms(ctx, trust, host, port)
}

func (a *app) sshHostKeyCallback(ctx context.Context, trust sshclient.HostKeyStore, result *connectionTestResult) ssh.HostKeyCallback {
	verify := sshclient.KnownHosts(ctx, trust, func(hostname, fingerprint, keyType string) bool {
		accepted := a.askSSH(ctx, &sshPrompt{title: locales.Key("messageTrustTheServerSHostKey"), address: hostname,
			fingerprint: fingerprint, keyType: keyType}).accepted
		if accepted && result != nil {
			result.NewHost, result.Fingerprint = true, fingerprint
		}
		return accepted
	})
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := verify(hostname, remote, key)
		var mismatch *knownhosts.KeyError
		if errors.As(err, &mismatch) && len(mismatch.Want) > 0 {
			return &hostKeyChangedError{old: ssh.FingerprintSHA256(mismatch.Want[0].Key), current: ssh.FingerprintSHA256(key)}
		}
		return err
	}
}

type connectionTestResult struct {
	Summary, Detail locales.Text
	Fingerprint     string
	Elapsed         time.Duration
	startedAt       time.Time
	Err             error
	NewHost         bool
	HostFacts       *hostinfo.Facts
	HostFactsKey    string
	HostFactsErr    error
}

type hostKeyChangedError struct{ old, current string }

func (e *hostKeyChangedError) Error() string {
	return locales.T("messageHostKeyChangedPreviousFingerprint") + e.old + locales.T("messageNewFingerprint") + e.current
}

// prepareConnectionTest captures catalog and key metadata on the window thread.
// The returned worker shares the runtime's trust and authentication rules.
func (a *app) prepareConnectionTest(h host, password, passphrase string, passphraseEdited bool) func(context.Context) connectionTestResult {
	h = sshHostSnapshot(h)
	var plan sshDialPlan
	var planErr error
	plan, planErr = a.captureSSHPlan(h)
	return func(parent context.Context) connectionTestResult {
		timeout := theme.Current().Motion.Duration.Test
		interactive := h.protocol != "ftp" || h.session.Auth == "password" && password == ""
		if interactive || len(plan.route) > 0 {
			// Interactive authentication must not inherit the prototype's ten
			// second UI budget while the user is answering server challenges.
			timeout = 2 * time.Minute
		}
		ctx, cancel := context.WithTimeout(parent, timeout)
		defer cancel()
		result := connectionTestResult{startedAt: time.Now()}
		err := planErr
		if err == nil {
			if h.protocol == "ftp" {
				var dial gatewayDialFunc
				var release func()
				dial, release, err = a.gatewayDialer(ctx, plan)
				if err == nil {
					defer release()
					if password == "" && h.session.Auth != "anonymous" {
						answer := a.askSSH(ctx, &sshPrompt{title: locales.Key("messageEnterFtpPassword"), address: h.user + "@" + h.address})
						if answer.accepted {
							password = answer.secret
						} else {
							err = errSSHConnectCanceled
						}
					}
					if err == nil {
						err = testFTP(ctx, h, password, &result, dial)
					}
				}
			} else {
				override := sshSecretsOverride{}
				if password != "" || h.session.PasswordSaved {
					override.password = &password
				}
				if passphraseEdited || passphrase != "" {
					override.passphrase = &passphrase
				}
				var connection *sshclient.Connection
				connection, err = a.dialSSHPlan(ctx, plan, override, &result)
				if err == nil {
					if h.protocol == "sftp" {
						encoding := "UTF-8"
						if h.session.Files != nil {
							encoding = h.session.Files.Encoding
						}
						var client fileclient.Client
						client, err = fileclient.NewSFTP(ctx, connection, fileclient.SFTPOptions{Encoding: encoding})
						if err == nil {
							err = testFileDirectory(ctx, client, h)
							closeErr := client.Close()
							if err == nil {
								err = closeErr
							}
						}
					}
					if h.protocol == "" || h.protocol == "ssh" {
						// Keep the test transport alive until Exec has delivered its
						// result; releasing its final command lease closes the transport.
						var facts hostinfo.Facts
						release, factsErr := connection.Retain()
						if factsErr == nil {
							facts, factsErr = hostinfo.Collect(ctx, sshHostRunner{connection}, connection.ServerVersion(), sshPlatform(h))
							release()
						}
						result.HostFactsErr = factsErr
						if factsErr == nil {
							result.HostFacts, result.HostFactsKey = &facts, hostFactsKey(plan)
						}
					}
					connection.Close()
					connection.Wait()
				}
			}
		}
		if err != nil || result.Elapsed == 0 {
			result.Elapsed = time.Since(result.startedAt)
		}
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		result.Err = err
		if err == nil {
			result.Summary = locales.Format(locales.Fn("messageConnectedMs"), result.Elapsed.Milliseconds())
			if result.NewHost {
				result.Summary = locales.Concat(result.Summary, locales.Key("messageHostFingerprintVerified"))
				result.Detail = locales.Raw(result.Fingerprint)
			}
			if facts := result.HostFacts; facts != nil {
				for _, line := range []struct {
					label func() string
					value string
				}{
					{label: locales.Fn("messageHostname"), value: facts.Hostname},
					{label: locales.Fn("messageOperatingSystem"), value: facts.OSName},
					{label: locales.Fn("messageKernel"), value: facts.Kernel},
					{label: locales.Fn("messageArchitecture"), value: facts.Arch},
					{label: locales.Fn("messageDefaultShell"), value: facts.Shell},
				} {
					if line.value != "" {
						result.Detail = locales.Concat(result.Detail, locales.Raw("\n"), locales.Deferred(line.label), locales.Raw(": "+line.value)).TrimSpace()
					}
				}
			}
			if result.HostFactsErr != nil {
				result.Summary = locales.Concat(result.Summary, locales.Key("messageUnableToRetrieveHostInformation"))
				detail := sanitizeConnectionError(result.HostFactsErr.Error(), password, passphrase)
				result.Detail = locales.Concat(result.Detail, locales.Raw("\n"+detail)).TrimSpace()
			}
		} else {
			result.Summary = locales.Deferred(func() string { return connectionErrorSummary(err) })
			result.Detail = locales.Raw(
				fmt.Sprintf("%s\n%dms", sanitizeConnectionError(err.Error(), password, passphrase), result.Elapsed.Milliseconds()),
			)
		}
		return result
	}
}

func sanitizeConnectionError(detail string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			detail = strings.ReplaceAll(detail, secret, locales.T("messageHidden"))
		}
	}
	return detail
}

func connectionErrorSummary(err error) string {
	var changed *hostKeyChangedError
	var revoked *knownhosts.RevokedError
	var cert *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var op *net.OpError
	switch {
	case errors.As(err, &changed):
		return locales.T("messageHostKeyChanged")
	case errors.As(err, &revoked):
		return locales.T("messageRevoked")
	case errors.Is(err, context.DeadlineExceeded):
		return locales.T("messageConnectionTimedOut")
	case errors.Is(err, context.Canceled), errors.Is(err, errSSHConnectCanceled):
		return locales.T("messageTestCancelled")
	case errors.As(err, &cert), errors.As(err, &unknown):
		return locales.T("messageUntrustedCertificate")
	case strings.Contains(err.Error(), "unable to authenticate"), strings.Contains(err.Error(), "530"), strings.Contains(err.Error(), "no supported methods"):
		return locales.T("messageAuthenticationFailed")
	case strings.Contains(err.Error(), "connection refused"):
		return locales.T("messageConnectionRefused")
	case errors.As(err, &op):
		if op.Timeout() {
			return locales.T("messageConnectionTimedOut")
		}
		return locales.T("messageHostUnreachable")
	default:
		return locales.T("messageProtocolError")
	}
}

func closeOnCancel(ctx context.Context, conn net.Conn) func() bool {
	return context.AfterFunc(ctx, func() { conn.Close() })
}

func testFTP(ctx context.Context, h host, password string, result *connectionTestResult, dial gatewayDialFunc) error {
	options := h.session.Files
	if options == nil {
		return locales.Err("messageMissingFtpSettings")
	}
	user := h.user
	if h.session.Auth == "anonymous" {
		user, password = "anonymous", "anonymous@"
	}
	client, err := fileclient.DialFTP(ctx, fileclient.FTPConfig{
		DialContext: dial,
		Host:        h.address, Port: h.port, User: user, Password: password,
		TLSMode: options.FTPTLS, Mode: options.FTPMode, Encoding: options.Encoding,
	})
	if err != nil {
		return err
	}
	defer client.Close()
	err = testFileDirectory(ctx, client, h)
	if err == nil {
		result.Elapsed = time.Since(result.startedAt)
	}
	return err
}

func testFileDirectory(ctx context.Context, client fileclient.Client, h host) error {
	initial, err := client.InitialPath(ctx)
	if err != nil {
		return err
	}
	location := initial
	if h.session.Files != nil && h.session.Files.RemoteDir != "" {
		location = remoteFileLocation(initial, h.session.Files.RemoteDir)
	}
	_, err = client.ReadDir(ctx, location)
	return err
}

type hostFactsState struct {
	values  map[string]hostinfo.Facts
	loadErr error
}

type hostFactsProbe struct {
	connection *sshclient.Connection
	pending    bool
	errorText  locales.Text
}

// Identity includes the captured jump route, but excludes credentials and
// configuration revisions. Refreshing facts must not change a connection plan.
func hostFactsKey(plan sshDialPlan) string {
	var target strings.Builder
	for _, hop := range plan.route {
		if hop.WG != nil {
			config := *hop.WG
			config.CredentialRevision = ""
			data, _ := json.Marshal(config)
			fmt.Fprintf(&target, "wireguard %s\n", data)
		}
		if hop.SOCKS != nil {
			fmt.Fprintf(&target, "socks5 %q %d\n", hop.SOCKS.Address, hop.SOCKS.Port)
		}
	}
	for _, step := range plan.steps {
		h := step.endpoint
		fmt.Fprintf(&target, "%q %q %d %q\n", h.session.ID, h.address, h.port, h.user)
	}
	sum := sha256.Sum256([]byte(target.String()))
	return hex.EncodeToString(sum[:])
}

func (a *app) loadHostFacts() error {
	a.hostFacts.values = map[string]hostinfo.Facts{}
	a.hostFacts.loadErr = a.readHostFacts()
	return a.hostFacts.loadErr
}

func (a *app) readHostFacts() error {
	var data []byte
	found, err := a.store.ReadSetting(a.ctx, "hostFacts", &data)
	if err != nil || !found {
		return err
	}
	values := map[string]hostinfo.Facts{}
	if err := json.Unmarshal(data, &values); err != nil {
		return err
	}
	if values == nil {
		return locales.Err("messageInvalidHostInformationFormat")
	}
	for key, facts := range values {
		// Records saved before platform detection were all collected from Linux.
		if facts.Platform == "" {
			facts.Platform = hostinfo.Linux
			values[key] = facts
		}
		if key == "" || !facts.Valid() {
			return locales.Err("messageInvalidHostInformationRecord")
		}
	}
	a.hostFacts.values = values
	return nil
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

// groupPlatform chooses the collector for a transport; known is false until
// the platform is pinned or detected.
func (a *app) groupPlatform(group *sshConnectionGroup) (platform hostinfo.Platform, known bool) {
	if platform := sshPlatform(group.endpoint); platform != "" {
		return platform, true
	}
	if group.planErr != nil {
		return "", false
	}
	facts, ok := a.hostFacts.values[hostFactsKey(group.plan)]
	return facts.Platform, ok
}

func (a *app) savedHostFacts(h host) *hostinfo.Facts {
	if h.protocol != "" && h.protocol != "ssh" {
		return nil
	}
	plan, err := a.captureSSHPlan(h)
	if err != nil {
		return nil
	}
	facts, ok := a.hostFacts.values[hostFactsKey(plan)]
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
	if previous, ok := a.hostFacts.values[key]; ok && !facts.CollectedAt.After(previous.CollectedAt) {
		return
	}
	a.hostFacts.values[key] = facts
	if a.hostFacts.loadErr != nil {
		a.persistenceNotice(locales.Fn("messageUnableToSaveHostInformation"), a.hostFacts.loadErr)
		return
	}
	data, err := json.Marshal(a.hostFacts.values)
	if err != nil {
		a.persistenceNotice(locales.Fn("messageUnableToSaveHostInformation"), err)
		return
	}
	a.persist(func() error {
		return a.store.SaveSetting(a.ctx, "hostFacts", data)
	}, func(err error) {
		a.persistenceNotice(locales.Fn("messageUnableToSaveHostInformation"), err)
	})
}

// A split reuses its transport's probe. Shell creation has priority; callers
// start this only after the first terminal has attached successfully.
func (a *app) startSSHHostFacts(group *sshConnectionGroup) {
	connection := group.transport.Connection()
	if connection == nil || group.facts.connection == connection {
		return
	}
	group.facts = hostFactsProbe{connection: connection, pending: true}
	release, err := connection.Retain()
	if err != nil {
		group.facts.pending, group.facts.errorText = false, locales.ErrorText(err)
		return
	}
	lifetime := group.transport.Lifetime()
	key, generation, platform := hostFactsKey(group.plan), group.transport.Generation(), sshPlatform(group.endpoint)
	a.sshWorkers.Go(func() {
		defer release()
		facts, err := hostinfo.Collect(lifetime, sshHostRunner{connection}, connection.ServerVersion(), platform)
		a.window.Update(func() {
			if group.transport.Generation() != generation || group.transport.Connection() != connection || lifetime.Err() != nil {
				return
			}
			group.facts.pending = false
			if err != nil {
				group.facts.errorText = locales.ErrorText(err)
				a.persistenceNotice(locales.Fn("messageUnableToRetrieveHostInformation2"), err)
			} else {
				a.rememberHostFacts(key, facts)
			}
			a.startMonitor(group)
		})
	})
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
	plan, err := a.captureSSHPlan(h)
	if err != nil {
		return nil
	}
	result := d.testResult
	if result != nil && result.Err == nil && result.HostFactsKey == hostFactsKey(plan) {
		return result.HostFacts
	}
	return a.savedHostFacts(h)
}

// sshHostRunner gives collectors command and SFTP access to one transport.
type sshHostRunner struct{ connection *sshclient.Connection }

func (r sshHostRunner) Exec(ctx context.Context, command string) ([]byte, error) {
	return r.connection.Exec(ctx, command)
}

func (r sshHostRunner) Files(ctx context.Context) (hostinfo.Files, error) {
	for {
		if err := r.connection.WaitChannelReady(ctx); err != nil {
			return nil, err
		}
		if err := fileclient.WaitSFTPReady(ctx, r.connection); err != nil {
			return nil, err
		}
		client, err := fileclient.NewSFTP(ctx, r.connection)
		if errors.Is(err, sshclient.ErrChannelPending) || errors.Is(err, fileclient.ErrSFTPInitPending) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return sftpHostFiles{client}, nil
	}
}

type sftpHostFiles struct{ client fileclient.Client }

func (f sftpHostFiles) StatFilesystem(ctx context.Context, name string) (hostinfo.Usage, error) {
	stats, err := f.client.(fileclient.FilesystemStatter).StatFilesystem(ctx, name)
	return hostinfo.Usage{Total: stats.Total, Free: stats.Free}, err
}

func (f sftpHostFiles) ReadFile(ctx context.Context, name string, limit int64) ([]byte, error) {
	stream, err := f.client.OpenRead(ctx, name, 0)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(stream, limit+1))
	if err := errors.Join(readErr, stream.Close()); err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New(locales.T("messageSftpReadOf") + name + locales.T("messageExceededTheCollectionLimit"))
	}
	return data, nil
}

func (f sftpHostFiles) Close() error { return f.client.Close() }
