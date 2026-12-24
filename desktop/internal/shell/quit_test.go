package shell

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/testkit"
	desktophost "github.com/zeroy1024/Burrow/desktop/internal/host"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
)

type shellTestUpdaterBackend struct {
	mu      sync.Mutex
	enabled bool
	check   func(context.Context) (*desktophost.ReleaseUpdate, error)
}

func (b *shellTestUpdaterBackend) Enabled() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.enabled
}

func (b *shellTestUpdaterBackend) Check(ctx context.Context) (*desktophost.ReleaseUpdate, error) {
	b.mu.Lock()
	fn := b.check
	b.mu.Unlock()
	if fn == nil {
		return nil, nil
	}
	return fn(ctx)
}

func newTestUIQueue() (dispatch func(func()), drain func()) {
	ch := make(chan func(), 64)
	dispatch = func(fn func()) { ch <- fn }
	drain = func() {
		for {
			select {
			case fn := <-ch:
				fn()
			default:
				return
			}
		}
	}
	return dispatch, drain
}

func waitShellUpdatePhase(t *testing.T, s *Shell, drain func(), want desktophost.UpdatePhase) desktophost.UpdateSnapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if drain != nil {
			drain()
		}
		snap := s.updater.Snapshot()
		if snap.Phase == want {
			// Give a brief turn for any trailing OnChange/OnPresent queued right after state unlock.
			time.Sleep(10 * time.Millisecond)
			if drain != nil {
				drain()
			}
			return snap
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for updater phase %v, got %+v", want, s.updater.Snapshot())
	return desktophost.UpdateSnapshot{}
}

func TestQuitBeforeWorkspaceInitializationPreservesSavedLayout(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	path := filepath.Join(dir, coreapp.DatabaseFilename)
	db, err := testkit.OpenStore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	saved, err := coreapp.EncodeWorkspace(&workspace.Snapshot{Version: 2, Section: workspace.Files})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SaveWorkspace(ctx, saved); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveSetting(ctx, "files", []byte("[]")); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s := newTestShell(t, dir)
	if err := s.core.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	s.beginStartup()
	if s.workspaceInitialized || s.core.StartupError() == nil || s.core.SavedWorkspace() == nil {
		t.Fatal("expected a loaded layout blocked by invalid file preferences")
	}
	s.handleBeforeQuit(nil)
	if err := s.core.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	reopened, err := testkit.OpenStore(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	catalog, err := reopened.ReadCatalog(ctx)
	if err != nil || catalog.Workspace == nil {
		t.Fatalf("workspace not saved: %v", err)
	}
	got, err := coreapp.DecodeWorkspace(*catalog.Workspace)
	if err != nil || got.Section != workspace.Files {
		t.Fatalf("blocked startup overwrote the workspace: %+v, %v", got, err)
	}
}

func TestQuitAttemptKeepsWindowUsableOnSaveFailure(t *testing.T) {
	s := newTestShell(t, t.TempDir())
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.observeLifecycle()
	s.core.SetWorkspaceSnapshot(func() workspace.Snapshot {
		return workspace.Snapshot{Version: -1}
	})
	s.beginQuitAttempt()
	s.workers.Wait()
	if s.quitPending || s.quitReady || !s.businessReady() || s.core.Store() == nil {
		t.Fatal("failed save did not cancel the desktop quit attempt")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	done := make(chan error, 2)
	go func() {
		_, err := s.promptQueue.PromptAuth(ctx, testkit.AuthPromptRequest{})
		done <- err
		_, err = s.promptQueue.PromptHostKey(ctx, testkit.HostKeyPromptRequest{})
		done <- err
	}()
	for range 2 {
		pending := s.promptQueue.Pending()
		for len(pending) == 0 {
			select {
			case err := <-done:
				t.Fatalf("new prompt rejected after aborting quit: %v", err)
			case <-time.After(time.Millisecond):
				pending = s.promptQueue.Pending()
			}
		}
		if pending[0].Auth != nil {
			pending[0].RespondAuth(coreapp.AuthPromptReply{Accepted: true, Secret: "answer"})
		} else {
			pending[0].RespondHostKey(coreapp.HostKeyDecision{Trusted: true})
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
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

func TestRequestRelaunchPreservesRelaunchAcrossAsyncQuitAttempt(t *testing.T) {
	dispatch, drain := newTestUIQueue()
	var quitAllowed, relaunchAllowed atomic.Int32
	var s *Shell
	s = New(Config{
		DataDir:    t.TempDir(),
		AppVersion: "0.1.16",
		UIDispatch: dispatch,
		QuitHost: func() {
			ev := &mygo.QuitEvent{}
			s.handleBeforeQuit(ev)
			if !ev.DefaultPrevented() {
				quitAllowed.Add(1)
			}
		},
		RelaunchHost: func() {
			ev := &mygo.QuitEvent{}
			s.handleBeforeQuit(ev)
			if !ev.DefaultPrevented() {
				relaunchAllowed.Add(1)
			}
		},
	})
	t.Cleanup(func() {
		s.updater.Close()
		s.cancel()
		_ = s.core.Close()
		s.workers.Wait()
		drain()
	})
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.observeLifecycle()
	if !s.workspaceInitialized {
		t.Fatal("expected workspace to be initialized")
	}

	s.RequestRelaunch()
	s.workers.Wait()
	drain()

	if relaunchAllowed.Load() != 1 || quitAllowed.Load() != 0 {
		t.Fatalf("RequestRelaunch outcomes: relaunch=%d quit=%d, want relaunch=1 quit=0", relaunchAllowed.Load(), quitAllowed.Load())
	}
}

func TestNormalQuitAfterInstalledUpdateDoesNotRelaunch(t *testing.T) {
	dispatch, drain := newTestUIQueue()
	backend := &shellTestUpdaterBackend{
		enabled: true,
		check: func(context.Context) (*desktophost.ReleaseUpdate, error) {
			return &desktophost.ReleaseUpdate{
				Version: "0.2.0",
				Install: func(_ context.Context, progress func(int64, int64)) error {
					progress(100, 100)
					return nil
				},
			}, nil
		},
	}

	var quitAllowed, relaunchAllowed atomic.Int32
	var s *Shell
	s = New(Config{
		DataDir:        t.TempDir(),
		AppVersion:     "0.1.16",
		UIDispatch:     dispatch,
		UpdaterBackend: backend,
		QuitHost: func() {
			ev := &mygo.QuitEvent{}
			s.handleBeforeQuit(ev)
			if !ev.DefaultPrevented() {
				quitAllowed.Add(1)
			}
		},
		RelaunchHost: func() {
			ev := &mygo.QuitEvent{}
			s.handleBeforeQuit(ev)
			if !ev.DefaultPrevented() {
				relaunchAllowed.Add(1)
			}
		},
	})
	t.Cleanup(func() {
		s.updater.Close()
		s.cancel()
		_ = s.core.Close()
		s.workers.Wait()
		drain()
	})
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.observeLifecycle()

	s.updater.CheckForUpdates()
	waitShellUpdatePhase(t, s, drain, desktophost.UpdateAvailable)
	s.updater.InstallUpdate()
	waitShellUpdatePhase(t, s, drain, desktophost.UpdateReadyToRelaunch)
	// User chose "Later": update stays installed, normal Cmd+Q must quit without relaunching.
	s.updater.Dismiss()
	s.updateModalOpen = false

	stage, err := os.MkdirTemp(s.dataDirectory, ".migration-staging-")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.core.StageMigration(t.Context(), stage); err != nil {
		t.Fatal(err)
	}
	s.RequestQuit()
	s.workers.Wait()
	drain()
	if !s.businessReady() || !s.updateModalOpen || s.core.MigrationStage() != "" || quitAllowed.Load()+relaunchAllowed.Load() != 0 {
		t.Fatal("pending update did not block an incompatible staged import")
	}
	s.updateModalOpen = false
	s.RequestQuit()
	s.workers.Wait()
	drain()

	if quitAllowed.Load() != 1 || relaunchAllowed.Load() != 0 {
		t.Fatalf("normal quit after Later: quit=%d relaunch=%d, want quit=1 relaunch=0", quitAllowed.Load(), relaunchAllowed.Load())
	}
}

func TestFailedRelaunchSaveClearsRelaunchIntentAndKeepsUpdateReady(t *testing.T) {
	dispatch, drain := newTestUIQueue()
	backend := &shellTestUpdaterBackend{
		enabled: true,
		check: func(context.Context) (*desktophost.ReleaseUpdate, error) {
			return &desktophost.ReleaseUpdate{
				Version: "0.2.0",
				Install: func(_ context.Context, progress func(int64, int64)) error {
					progress(100, 100)
					return nil
				},
			}, nil
		},
	}

	var quitAllowed, relaunchAllowed atomic.Int32
	var s *Shell
	s = New(Config{
		DataDir:        t.TempDir(),
		AppVersion:     "0.1.16",
		UIDispatch:     dispatch,
		UpdaterBackend: backend,
		QuitHost: func() {
			ev := &mygo.QuitEvent{}
			s.handleBeforeQuit(ev)
			if !ev.DefaultPrevented() {
				quitAllowed.Add(1)
			}
		},
		RelaunchHost: func() {
			ev := &mygo.QuitEvent{}
			s.handleBeforeQuit(ev)
			if !ev.DefaultPrevented() {
				relaunchAllowed.Add(1)
			}
		},
	})
	t.Cleanup(func() {
		s.updater.Close()
		s.cancel()
		_ = s.core.Close()
		s.workers.Wait()
		drain()
	})
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.observeLifecycle()

	s.updater.CheckForUpdates()
	waitShellUpdatePhase(t, s, drain, desktophost.UpdateAvailable)
	s.updater.InstallUpdate()
	waitShellUpdatePhase(t, s, drain, desktophost.UpdateReadyToRelaunch)

	// Fail workspace save on relaunch attempt.
	s.core.SetWorkspaceSnapshot(func() workspace.Snapshot {
		return workspace.Snapshot{Version: -1}
	})
	s.RequestRelaunch()
	s.workers.Wait()
	drain()

	if relaunchAllowed.Load() != 0 || quitAllowed.Load() != 0 || s.quitRelaunch || s.quitReady || s.quitPending {
		t.Fatalf("failed relaunch left dirty quit state: relaunch=%d quit=%d quitRelaunch=%v quitReady=%v quitPending=%v",
			relaunchAllowed.Load(), quitAllowed.Load(), s.quitRelaunch, s.quitReady, s.quitPending)
	}
	if snap := s.updater.Snapshot(); snap.Phase != desktophost.UpdateReadyToRelaunch || snap.Version != "0.2.0" {
		t.Fatalf("failed relaunch lost ReadyToRelaunch update state: %+v", snap)
	}

	// Restore valid workspace; a subsequent normal quit must NOT reuse stale relaunch intent.
	s.core.SetWorkspaceSnapshot(s.cachedWorkspaceSnapshot)
	s.RequestQuit()
	s.workers.Wait()
	drain()
	if quitAllowed.Load() != 1 || relaunchAllowed.Load() != 0 {
		t.Fatalf("normal quit after failed relaunch: quit=%d relaunch=%d, want quit=1 relaunch=0", quitAllowed.Load(), relaunchAllowed.Load())
	}
}

func TestBeforeQuitBlockedWhileUpdateInstalling(t *testing.T) {
	dispatch, drain := newTestUIQueue()
	installing := make(chan struct{})
	release := make(chan struct{})
	backend := &shellTestUpdaterBackend{
		enabled: true,
		check: func(context.Context) (*desktophost.ReleaseUpdate, error) {
			return &desktophost.ReleaseUpdate{
				Version: "0.2.0",
				Install: func(_ context.Context, progress func(int64, int64)) error {
					progress(100, 100)
					close(installing)
					<-release
					return nil
				},
			}, nil
		},
	}

	s := New(Config{
		DataDir:        t.TempDir(),
		AppVersion:     "0.1.16",
		UIDispatch:     dispatch,
		UpdaterBackend: backend,
		QuitHost:       func() {},
		RelaunchHost:   func() {},
	})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		s.updater.Close()
		s.cancel()
		_ = s.core.Close()
		s.workers.Wait()
		drain()
	})
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.observeLifecycle()

	s.updater.CheckForUpdates()
	waitShellUpdatePhase(t, s, drain, desktophost.UpdateAvailable)
	s.updater.InstallUpdate()
	<-installing
	drain()

	ev := &mygo.QuitEvent{}
	s.handleBeforeQuit(ev)
	if !ev.DefaultPrevented() {
		t.Fatal("OnBeforeQuit allowed quitting while update installation was in progress")
	}
	if s.quitPending || s.quitReady || !s.updateModalOpen {
		t.Fatalf("unexpected quit/modal state while installing: quitPending=%v quitReady=%v updateModalOpen=%v",
			s.quitPending, s.quitReady, s.updateModalOpen)
	}

	// Simulate the race where update transitions into UpdateInstalling right before
	// beginQuitAttempt runs: PrepareQuit must reject BEFORE closing core/SQLite.
	s.updateModalOpen = false
	s.beginQuitAttempt()
	s.workers.Wait()
	drain()
	if s.core.Store() == nil || s.core.Context().Err() != nil || !s.businessReady() {
		t.Fatal("beginQuitAttempt closed core services while UpdateInstalling was active")
	}
	if s.quitPending || s.quitReady || !s.updateModalOpen {
		t.Fatalf("beginQuitAttempt left inconsistent state while installing: quitPending=%v quitReady=%v updateModalOpen=%v",
			s.quitPending, s.quitReady, s.updateModalOpen)
	}

	// Once quitReady is already true (core services already closed), handleBeforeQuit
	// must never block the final exit even if an installing flag is set.
	s.quitReady = true
	finalEv := &mygo.QuitEvent{}
	s.handleBeforeQuit(finalEv)
	if finalEv.DefaultPrevented() {
		t.Fatal("handleBeforeQuit blocked exit after quitReady was already true")
	}
	s.quitReady = false

	close(release)
	waitShellUpdatePhase(t, s, drain, desktophost.UpdateReadyToRelaunch)
}

func TestUpdateModalRendersAcrossPhases(t *testing.T) {
	dispatch, drain := newTestUIQueue()
	installGate := make(chan struct{})
	var phaseMode atomic.Int32
	backend := &shellTestUpdaterBackend{
		enabled: true,
		check: func(context.Context) (*desktophost.ReleaseUpdate, error) {
			switch phaseMode.Load() {
			case 0:
				return nil, nil
			case 1:
				return nil, errors.New("offline")
			default:
				return &desktophost.ReleaseUpdate{
					Version: "0.2.0",
					Notes:   strings.Repeat("- English item\n", 40) + "\n**简体中文**\n\n" + strings.Repeat("- 中文更新内容\n", 40),
					Install: func(_ context.Context, progress func(int64, int64)) error {
						progress(50, 100)
						<-installGate
						progress(100, 100)
						return nil
					},
				}, nil
			}
		},
	}

	s := New(Config{
		DataDir:        t.TempDir(),
		AppVersion:     "0.1.16",
		UIDispatch:     dispatch,
		UpdaterBackend: backend,
		QuitHost:       func() {},
		RelaunchHost:   func() {},
	})
	t.Cleanup(func() {
		select {
		case <-installGate:
		default:
			close(installGate)
		}
		s.updater.Close()
		s.cancel()
		_ = s.core.Close()
		s.workers.Wait()
		drain()
	})
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.observeLifecycle()
	s.splash.dismiss()

	tt := ui.NewTester(s.view, 960, 720)

	// UpToDate
	s.checkForUpdates()
	waitShellUpdatePhase(t, s, drain, desktophost.UpdateUpToDate)
	tt.Frame()
	if s.ActiveModal() != "update-modal" {
		t.Fatalf("ActiveModal = %q, want update-modal", s.ActiveModal())
	}

	// Error
	phaseMode.Store(1)
	s.checkForUpdates()
	waitShellUpdatePhase(t, s, drain, desktophost.UpdateError)
	tt.Frame()

	// Available -> Downloading -> ReadyToRelaunch
	phaseMode.Store(2)
	s.checkForUpdates()
	waitShellUpdatePhase(t, s, drain, desktophost.UpdateAvailable)
	tt.SetSize(960, 480)
	tt.Frame()
	tt.Advance(time.Second)
	checkbox, found := tt.Find(locales.T("updateAutomaticDownloads"))
	install, visible := tt.Find(locales.T("updateInstallAction"))
	if !found || !visible || s.updateNotesScroll.MaxY <= 0 || checkbox.Y+checkbox.H > install.Y || install.Y+install.H > 480 {
		t.Fatalf("long release notes displaced controls: scroll=%v checkbox=%v install=%v", s.updateNotesScroll.MaxY, checkbox, install)
	}

	s.updater.InstallUpdate()
	waitShellUpdatePhase(t, s, drain, desktophost.UpdateDownloading)
	tt.Frame()

	close(installGate)
	waitShellUpdatePhase(t, s, drain, desktophost.UpdateReadyToRelaunch)
	tt.Frame()
}
