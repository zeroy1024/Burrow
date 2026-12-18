package sshview

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
)

type delayedHost struct {
	host.ShellActions
	queued chan func()
}

func (h *delayedHost) RunOnUI(fn func()) { h.queued <- fn }

type undeliveredTerminal struct {
	closed chan struct{}
	count  atomic.Int32
}

func (h *undeliveredTerminal) Stream() app.ShellStream { panic("stale terminal attached") }
func (h *undeliveredTerminal) Close() error {
	if h.count.Add(1) == 1 {
		close(h.closed)
	}
	return nil
}

func TestPaneDropsStaleAndUndeliveredHandles(t *testing.T) {
	for _, tc := range []string{"replaced", "shutdown"} {
		t.Run(tc, func(t *testing.T) {
			host := &delayedHost{queued: make(chan func(), 1)}
			v := New(Deps{Host: host})
			t.Cleanup(v.Close)
			ctx, cancel := context.WithCancel(v.viewCtx())
			defer cancel()
			run := &paneRuntime{ctx: ctx, cancel: cancel}
			session := &remoteSession{runtime: run, state: connecting}
			h := &undeliveredTerminal{closed: make(chan struct{})}
			v.openTerminal(session, run, func(context.Context) (terminalHandle, error) { return h, nil })
			callback := <-host.queued
			if tc == "replaced" {
				stopSession(session)
				session.runtime = &paneRuntime{ctx: v.viewCtx()}
				callback()
				if session.state != connecting || session.runtime == nil || session.runtime.terminal != nil {
					t.Fatal("stale open affected replacement")
				}
			} else {
				v.Close() // A closed window may never invoke callback.
			}
			select {
			case <-h.closed:
			case <-time.After(2 * time.Second):
				t.Fatal("leaked handle")
			}
			v.workers.Wait()
			if n := h.count.Load(); n != 1 {
				t.Fatalf("closed %d times", n)
			}
		})
	}
}

func TestForeignPaneCannotInheritSSHServices(t *testing.T) {
	core := app.New(app.Capabilities{}, app.DesktopProfile())
	t.Cleanup(func() { _ = core.Close() })
	v := New(Deps{App: core})
	t.Cleanup(v.Close)
	group := core.NewTerminalGroup(profile.Endpoint{Host: "192.0.2.2"})
	pane := v.newDisconnectedSession("", profile.Endpoint{Protocol: "vnc"}, true, group)
	v.tabs.Items = []*workspaceTab{{paneTab: workspace.NewTab(pane)}}
	v.statusVisible, v.forwardUI.visible = true, true
	if pane.connection != nil || pane.endpoint.SSH != nil || pane.localSSH() || v.forwardSession() != nil || v.StatusVisible() || v.ForwardsVisible() {
		t.Fatal("inherited SSH capability")
	}
	v.OpenEndpoint(profile.Endpoint{Protocol: "unknown"}, "")
	if v.TabCount() != 1 {
		t.Fatal("unknown protocol opened as SSH")
	}
}
