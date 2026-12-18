package sshview

import (
	"context"
	"errors"
	"net"
	"strconv"

	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

// A pane outlives its transport. The attempt pointer is its generation token:
// reconnecting never lets a late open, error or exit mutate a newer attempt.
type paneRuntime struct {
	awaitingApproval bool
	tlsGuide         *host.RDPTLSGuide
	ctx              context.Context
	cancel           context.CancelFunc
	terminal         terminalHandle
}

type terminalHandle interface {
	Stream() app.ShellStream
	Close() error
}

func (run *paneRuntime) Stream() app.ShellStream {
	if run == nil || run.terminal == nil {
		return nil
	}
	return run.terminal.Stream()
}

func (run *paneRuntime) Close() {
	if run == nil {
		return
	}
	if run.cancel != nil {
		run.cancel()
	}
	if handle := run.terminal; handle != nil {
		run.terminal = nil
		_ = handle.Close()
	}
}

func (session *remoteSession) owns(run *paneRuntime) bool {
	return run != nil && session.runtime == run && !session.closing && run.ctx.Err() == nil
}

func (session *remoteSession) localSSH() bool {
	return session != nil && session.managed == nil && profile.IsSSH(session.endpoint.Protocol)
}

func (session *remoteSession) sshHandle() *app.TerminalSession {
	if !session.localSSH() || session.runtime == nil {
		return nil
	}
	h, _ := session.runtime.terminal.(*app.TerminalSession)
	return h
}

func (v *View) supportsSSHControls() bool {
	tab := v.currentTab()
	return tab == nil || tab.Focused == nil || tab.Focused.localSSH()
}

func (v *View) connectSession(session *remoteSession) { v.startSession(session, true) }

func (v *View) startSession(session *remoteSession, refresh bool) {
	if session == nil || session.closing || v.closed.Load() || !v.businessReady() {
		return
	}
	if session.managed != nil {
		v.clearSignedOutPane(session)
		session.managedDone = v.deps.App.ManagedLoginDone(*session.managed)
	}
	stopSession(session)
	ctx, cancel := context.WithCancel(v.viewCtx())
	run := &paneRuntime{ctx: ctx, cancel: cancel}
	session.runtime, session.state = run, connecting
	session.hasNewOutput, session.hasBell = false, false
	if session.isDesktop() {
		v.startDesktop(session, run, refresh)
		return
	}
	if session.managed != nil {
		v.startManaged(session, run)
		return
	}
	if !session.localSSH() || session.connection == nil {
		v.openFailed(session, run, errcode.New("remoteUnsupported"))
		return
	}
	if refresh {
		session.connection, session.endpoint, session.host = v.deps.App.ReconnectTerminal(ctx, session.connection, session.endpoint, session.temporary)
	}
	h := session.endpoint
	showSSHMessage(session, locales.T("messageConnectingTo")+h.User+"@"+net.JoinHostPort(h.Host, strconv.Itoa(h.Port))+"…")
	group := session.connection
	if err := group.PlanError(); err != nil {
		v.openFailed(session, run, err)
		return
	}
	columns, rows := v.initialTerminalSize(session)
	opts := app.TerminalOptions{Startup: h.SSH, Columns: columns, Rows: rows, Temporary: session.temporary, Password: session.tempPassword}
	session.tempPassword = ""
	opts.OnError = func(err error) {
		v.runOnUI(func() {
			if session.owns(run) && session.state != connectionFailed {
				session.state = connectionFailed
				showSSHMessage(session, locales.ErrorText(err).String())
				showReconnectHint(session, false)
				v.notifyDirty()
			}
		})
	}
	v.openTerminal(session, run, func(ctx context.Context) (terminalHandle, error) {
		h, err := group.Open(ctx, opts)
		if err != nil {
			return nil, err
		}
		return h, nil
	})
}

// The opener owns cancellation until delivery, including while the UI is
// shutting down and a queued callback may never run.
func (v *View) openTerminal(session *remoteSession, run *paneRuntime, open func(context.Context) (terminalHandle, error)) {
	v.workers.Go(func() {
		handle, err := open(run.ctx)
		if run.ctx.Err() != nil || v.closed.Load() {
			if handle != nil {
				_ = handle.Close()
			}
			return
		}
		if err != nil {
			if handle != nil {
				_ = handle.Close()
			}
			v.runOnUI(func() {
				if session.owns(run) {
					v.openFailed(session, run, err)
				}
			})
			return
		}
		// Transfer close responsibility exactly once, even if the host drops
		// a queued UI callback while the window is closing.
		stop := context.AfterFunc(run.ctx, func() { _ = handle.Close() })
		v.runOnUI(func() {
			if !stop() {
				return
			}
			if !session.owns(run) {
				v.workers.Go(func() { _ = handle.Close() })
				return
			}
			if h, ok := handle.(*app.ManagedTerminal); ok {
				session.endpoint = managedDisplay(h.Choice())
			}
			run.terminal = handle
			v.attachTerminal(session, run)
		})
	})
}

func (v *View) openFailed(session *remoteSession, run *paneRuntime, err error) {
	run.Close()
	session.state = connectionFailed
	if session.managed != nil && errors.Is(err, app.ErrManagedAssetUnavailable) && v.deps.OnManagedUnavailable != nil {
		v.deps.OnManagedUnavailable(*session.managed)
	}
	message := locales.ErrorText(err).String()
	ep := session.endpoint
	if run != nil && session.managed == nil && ep.Protocol == "rdp" && ep.RDP != nil && !ep.RDP.LegacyTLS && v.deps.OnRDPSettings != nil {
		run.tlsGuide = host.NewRDPTLSGuide(err, net.JoinHostPort(ep.Host, strconv.Itoa(ep.Port)))
		if run.tlsGuide.Open() {
			message = run.tlsGuide.Title()
		}
	}
	if errors.Is(err, app.ErrCanceled) || errors.Is(err, context.Canceled) {
		session.state = disconnected
	} else {
		message = locales.T("messageConnectionFailed2") + message
	}
	showSSHMessage(session, message)
	showReconnectHint(session, false)
	v.notifyDirty()
}

// Invalidate ownership before cancellation can trigger transport callbacks.
func stopSession(session *remoteSession) {
	if session == nil {
		return
	}
	run := session.runtime
	session.runtime = nil
	if session.desktop != nil {
		_ = session.desktop.session.Close()
		session.desktop = nil
	}
	run.Close()
}
