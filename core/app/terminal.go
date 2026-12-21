package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	sshsession "github.com/zeroy1024/Burrow/core/internal/infra/session"
	"github.com/zeroy1024/Burrow/core/internal/service/conn"
)

var ErrCanceled = conn.ErrCanceled

type (
	PromptQueue     = conn.PromptQueue
	AuthPromptReply = conn.AuthPromptReply
	HostKeyDecision = conn.HostKeyDecision
)

func NewPromptQueue(onChange func()) *PromptQueue { return conn.NewPromptQueue(onChange) }

func (a *App) CloseInteractiveSessions() {
	a.closeManaged()
	a.closeDesktops()
	a.conn.CloseScope(conn.ScopeTerminal)
}

type ShellStream interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
	Size() (cols, rows int)
	Wait() error
}

type TerminalOptions struct {
	Startup       *profile.SSHOptions
	Columns, Rows int
	Temporary     bool
	Password      string
	OnError       func(error)
}

// Each split gets its own shell, but keeps the original group's frozen route.
// A changed dial plan on reconnect only replaces the requesting pane's group.
type TerminalGroup struct {
	app        *App
	id         string
	planErr    error
	endpointMu sync.RWMutex
	endpoint   profile.Endpoint
	mu         sync.Mutex
	services   *sshsession.ShellServices
}

func (g *TerminalGroup) ID() string       { return g.id }
func (g *TerminalGroup) PlanError() error { return g.planErr }

func (g *TerminalGroup) Endpoint() profile.Endpoint {
	g.endpointMu.RLock()
	defer g.endpointMu.RUnlock()
	return profile.CloneEndpoint(g.endpoint)
}

func (g *TerminalGroup) ClearPasswords(ids map[string]bool) {
	g.endpointMu.Lock()
	defer g.endpointMu.Unlock()
	if ids[g.endpoint.ID] {
		g.endpoint.PasswordSaved = false
		g.endpoint.PasswordRevision = ""
	}
}

func connEndpointSpec(groupID string, ep profile.Endpoint, temporary bool, tempPassword string) conn.EndpointSpec {
	cloned := profile.CloneEndpoint(ep)
	var route []profile.GatewayHop
	if cloned.GatewayRoute != nil {
		route = *cloned.GatewayRoute
	}
	spec := conn.EndpointSpec{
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

func (a *App) LatestEndpoint(current profile.Endpoint, temporary bool) (profile.Endpoint, string, bool) {
	return a.catalog.LatestEndpoint(current, temporary)
}

func (a *App) NewTerminalGroup(ep profile.Endpoint) *TerminalGroup {
	frozen, err := a.catalog.FreezeGatewayRoute(ep)
	if !profile.IsSSH(ep.Protocol) {
		err = errcode.New("remoteUnsupported")
	}
	return &TerminalGroup{app: a, id: fmt.Sprintf("term:%d", a.nextTerminal.Add(1)), endpoint: frozen, planErr: err}
}

func (a *App) ReconnectTerminal(ctx context.Context, previous *TerminalGroup, current profile.Endpoint, temporary bool) (*TerminalGroup, profile.Endpoint, string) {
	ep, id, _ := a.LatestEndpoint(current, temporary)
	next := a.NewTerminalGroup(ep)
	if next.planErr == nil && previous != nil && previous.planErr == nil {
		spec := connEndpointSpec(previous.id, next.endpoint, temporary, "")
		groupID, err := a.conn.ReconnectGroup(ctx, conn.ScopeTerminal, previous.id, spec)
		switch {
		case err != nil:
			next.planErr = err
		case groupID == previous.id:
			next = previous
		case groupID != "":
			next.id = groupID
		}
	}
	if next.planErr == nil {
		ep.GatewayRoute = next.Endpoint().GatewayRoute
	}
	return next, ep, id
}

type TerminalSession struct {
	group     *TerminalGroup
	handle    *conn.ShellHandle
	stopClose func() bool
}

// Open ties the shell to the pane context, including the time before the host
// receives the result. Canceling the context releases just this shell.
func (g *TerminalGroup) Open(ctx context.Context, opts TerminalOptions) (*TerminalSession, error) {
	if err := g.app.checkBusinessReady(); err != nil {
		return nil, err
	}
	if g.planErr != nil {
		return nil, g.planErr
	}
	spec := connEndpointSpec(g.id, g.Endpoint(), opts.Temporary, opts.Password)
	// A reconnect may reuse the transport even if just the shell environment changed.
	if opts.Startup != nil && spec.Endpoint.SSH != nil {
		spec.Endpoint.SSH.Env = slices.Clone(opts.Startup.Env)
		spec.Endpoint.SSH.InitCommand = opts.Startup.InitCommand
	}
	handle, err := g.app.conn.OpenShell(ctx, conn.ScopeTerminal, spec, conn.PTYOptions{
		Columns: opts.Columns, Rows: opts.Rows, OnError: opts.OnError,
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = handle.Close()
		return nil, err
	}
	if err := g.attach(handle, opts.Temporary); err != nil {
		_ = handle.Close()
		return nil, err
	}
	return &TerminalSession{group: g, handle: handle, stopClose: context.AfterFunc(ctx, func() { _ = handle.Close() })}, nil
}

func (s *TerminalSession) Stream() ShellStream { return s.handle.Stream() }

func (s *TerminalSession) Close() error {
	s.stopClose()
	return s.handle.Close()
}

func (s *TerminalSession) Active() bool {
	if s == nil || s.handle.Context().Err() != nil {
		return false
	}
	services, ok := s.group.app.conn.ShellServices(conn.ScopeTerminal, s.group.id)
	return ok && services == s.handle.Services() && services.Context().Err() == nil
}

func (s *TerminalSession) MonitorReadings() MonitorReadings {
	if !s.Active() {
		return MonitorReadings{}
	}
	return s.group.app.monitor.Readings(s.group.monitorKey())
}

func (s *TerminalSession) CachedMonitorSnapshot(cache *MonitorCache) (MonitorSnapshot, bool) {
	if !s.Active() {
		return MonitorSnapshot{}, false
	}
	return s.group.app.monitor.CachedSnapshot(s.group.monitorKey(), cache)
}

func (s *TerminalSession) MonitorSnapshot() (MonitorSnapshot, bool) {
	if !s.Active() {
		return MonitorSnapshot{}, false
	}
	return s.group.app.monitor.Snapshot(s.group.monitorKey())
}

func (g *TerminalGroup) monitorKey() string { return "ssh-group:" + g.id }

func (g *TerminalGroup) attach(handle *conn.ShellHandle, temporary bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	services := handle.Services()
	if services == nil || services.Context().Err() != nil {
		return conn.ErrGroupNotFound
	}
	if g.services == services {
		return nil
	}
	current, ok := g.app.conn.ShellServices(conn.ScopeTerminal, g.id)
	if !ok || current != services {
		return conn.ErrGroupNotFound
	}
	if !temporary {
		if err := g.app.conn.SyncForwards(conn.ScopeTerminal, g.id, g.app.SavedForwardRules(g.Endpoint()), true); err != nil {
			return err
		}
	}
	g.services = services
	g.app.conn.CollectHostFactsWithResult(conn.ScopeTerminal, g.id, func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.services == services {
			g.refreshMonitor()
		}
	})
	platform, _ := g.platform()
	g.app.monitor.AttachShellServices(g.monitorKey(), services, handle.Runner(), platform)
	g.refreshMonitor()
	context.AfterFunc(services.Context(), func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.services == services {
			g.app.monitor.Detach(g.monitorKey())
			g.services = nil
		}
	})
	return nil
}

type TerminalFacts struct {
	Facts   *HostFacts
	Pending bool
	Error   errcode.Text
}

func (g *TerminalGroup) Facts() TerminalFacts {
	var status TerminalFacts
	if snap, ok := g.app.conn.GroupSnapshot(conn.ScopeTerminal, g.id); ok {
		status = TerminalFacts{Facts: snap.Facts, Pending: snap.FactsPending && snap.Connected, Error: snap.FactsError}
	}
	if status.Facts == nil && g.planErr == nil {
		status.Facts = g.app.SavedHostFacts(g.Endpoint())
	}
	return status
}

func (g *TerminalGroup) platform() (profile.Platform, errcode.Text) {
	if ssh := g.Endpoint().SSH; ssh != nil && ssh.Platform != "" {
		return profile.Platform(ssh.Platform), errcode.Text{}
	}
	status := g.Facts()
	if status.Facts != nil {
		return status.Facts.Platform, errcode.Text{}
	}
	return "", status.Error
}

func (g *TerminalGroup) refreshMonitor() {
	platform, problem := g.platform()
	if platform != "" {
		g.app.monitor.SetPlatform(g.monitorKey(), platform)
	} else if !problem.Empty() {
		cause := problem.Err
		if cause == nil {
			cause = errors.New(problem.String())
		}
		g.app.monitor.SetError(g.monitorKey(), errcode.Wrap("messageUnableToRetrieveHostInformation2", cause))
	}
}

func (g *TerminalGroup) SampleLatency() bool {
	snap, ok := g.app.conn.GroupSnapshot(conn.ScopeTerminal, g.id)
	if !ok || !snap.Connected || snap.LatencyUnsupported {
		return false
	}
	g.app.conn.SampleLatency(conn.ScopeTerminal, g.id)
	return true
}

func (g *TerminalGroup) LatencyMS() int {
	snap, ok := g.app.conn.GroupSnapshot(conn.ScopeTerminal, g.id)
	if !ok || !snap.Connected || !snap.LatencyKnown {
		return -1
	}
	return snap.LatencyMS
}
