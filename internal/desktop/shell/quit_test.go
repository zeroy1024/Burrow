package shell

import (
	"testing"

	"github.com/zeroy1024/Burrow/internal/domain/workspace"
)

func TestQuitAttemptKeepsWindowUsableOnSaveFailure(t *testing.T) {
	s := newTestShell(t, t.TempDir())
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.security.initialized, s.security.ready = true, true
	s.core.SetWorkspaceSnapshot(func() workspace.Snapshot {
		return workspace.Snapshot{Version: -1}
	})
	s.beginQuitAttempt()
	s.workers.Wait()
	if s.quitPending || s.quitReady || !s.businessReady() || s.core.Store() == nil {
		t.Fatal("failed save did not cancel the desktop quit attempt")
	}
}

func TestRunOnUIDropsCallbacksWhenClosing(t *testing.T) {
	s := newTestShell(t, t.TempDir())
	s.uiDispatch = nil
	s.windowAtomic.Store(nil)
	s.closing.Store(true)

	called := false
	s.RunOnUI(func() { called = true })
	if called {
		t.Fatal("RunOnUI invoked callback after Shell entered closing state")
	}
}
