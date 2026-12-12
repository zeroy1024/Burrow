package host

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeUpdaterBackend struct {
	mu      sync.Mutex
	enabled bool
	check   func(ctx context.Context) (*ReleaseUpdate, error)
	calls   int
}

func (f *fakeUpdaterBackend) Enabled() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.enabled
}

func (f *fakeUpdaterBackend) Check(ctx context.Context) (*ReleaseUpdate, error) {
	f.mu.Lock()
	f.calls++
	fn := f.check
	f.mu.Unlock()
	if fn == nil {
		return nil, nil
	}
	return fn(ctx)
}

func newTestGate() (<-chan struct{}, func()) {
	ch := make(chan struct{})
	var once sync.Once
	return ch, func() { once.Do(func() { close(ch) }) }
}

func waitUpdatePhase(t *testing.T, m *UpdateManager, want UpdatePhase) UpdateSnapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := m.Snapshot()
		if snap.Phase == want {
			return snap
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for phase %v, current snapshot = %+v", want, m.Snapshot())
	return UpdateSnapshot{}
}

func TestUpdateManagerManualCheckInstallAndRelaunchState(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

	installGate, releaseInstall := newTestGate()
	defer releaseInstall()
	var installCalls atomic.Int32
	release := &ReleaseUpdate{
		Version: "0.2.0",
		Notes:   "- English note\n\n**\u7b80\u4f53\u4e2d\u6587**\n\n- Chinese note",
		Install: func(ctx context.Context, progress func(downloaded, total int64)) error {
			installCalls.Add(1)
			progress(50, 100)
			<-installGate
			progress(100, 100)
			return nil
		},
	}

	backend := &fakeUpdaterBackend{
		enabled: true,
		check: func(context.Context) (*ReleaseUpdate, error) {
			return release, nil
		},
	}

	var presentCount atomic.Int32
	m := NewUpdateManager(UpdateManagerOptions{
		Backend:   backend,
		DataDir:   dir,
		IsDev:     func() bool { return false },
		IsReady:   func() bool { return true },
		Now:       func() time.Time { return now },
		FirstWait: time.Hour,
		OnPresent: func(UpdateSnapshot) { presentCount.Add(1) },
	})
	t.Cleanup(m.Close)

	m.CheckForUpdates()
	snap := waitUpdatePhase(t, m, UpdateAvailable)
	if snap.Version != "0.2.0" || !snap.HasAttention {
		t.Fatalf("unexpected available snapshot: %+v", snap)
	}
	if !snap.LastCheck.Equal(now) {
		t.Fatalf("LastCheck = %v, want %v", snap.LastCheck, now)
	}

	m.InstallUpdate()
	snap = waitUpdatePhase(t, m, UpdateDownloading)
	if snap.Version != "0.2.0" {
		t.Fatalf("downloading version = %q, want 0.2.0", snap.Version)
	}
	releaseInstall()

	snap = waitUpdatePhase(t, m, UpdateReadyToRelaunch)
	if snap.Version != "0.2.0" || !snap.HasAttention || installCalls.Load() != 1 {
		t.Fatalf("ready snapshot = %+v, installCalls = %d", snap, installCalls.Load())
	}

	// Dismissing ReadyToRelaunch keeps the installed state intact for Settings and later relaunch.
	m.Dismiss()
	if after := m.Snapshot(); after.Phase != UpdateReadyToRelaunch || !after.HasAttention {
		t.Fatalf("Dismiss lost ReadyToRelaunch state: %+v", after)
	}

	// Calling CheckForUpdates again after installation re-presents ReadyToRelaunch without re-downloading.
	beforePresent := presentCount.Load()
	m.CheckForUpdates()
	if presentCount.Load() <= beforePresent {
		t.Fatal("CheckForUpdates while ReadyToRelaunch did not present the relaunch prompt")
	}
	if installCalls.Load() != 1 {
		t.Fatalf("install ran again after ReadyToRelaunch: %d", installCalls.Load())
	}
}

func TestUpdateManagerInstallRechecksAndSwitchesToNewerRelease(t *testing.T) {
	var installedVersion string
	older := &ReleaseUpdate{
		Version: "0.2.0",
		Install: func(context.Context, func(int64, int64)) error {
			installedVersion = "0.2.0"
			return nil
		},
	}
	newer := &ReleaseUpdate{
		Version: "0.2.1",
		Install: func(context.Context, func(int64, int64)) error {
			installedVersion = "0.2.1"
			return nil
		},
	}
	var checks atomic.Int32
	backend := &fakeUpdaterBackend{
		enabled: true,
		check: func(context.Context) (*ReleaseUpdate, error) {
			if checks.Add(1) == 1 {
				return older, nil
			}
			return newer, nil
		},
	}
	m := NewUpdateManager(UpdateManagerOptions{
		Backend: backend,
		DataDir: t.TempDir(),
		IsDev:   func() bool { return false },
	})
	t.Cleanup(m.Close)

	m.CheckForUpdates()
	waitUpdatePhase(t, m, UpdateAvailable)

	m.InstallUpdate()
	snap := waitUpdatePhase(t, m, UpdateReadyToRelaunch)
	if installedVersion != "0.2.1" || snap.Version != "0.2.1" {
		t.Fatalf("installed = %q, snap.Version = %q, want 0.2.1", installedVersion, snap.Version)
	}
}

func TestUpdateManagerCancelDownloadAndBlockCancelWhileInstalling(t *testing.T) {
	startedDownload := make(chan struct{})
	enterInstall := make(chan struct{})
	finishInstall, releaseInstall := newTestGate()
	defer releaseInstall()
	var attempt atomic.Int32

	release := &ReleaseUpdate{
		Version: "0.3.0",
		Install: func(ctx context.Context, progress func(int64, int64)) error {
			if attempt.Add(1) == 1 {
				progress(10, 100)
				close(startedDownload)
				<-ctx.Done()
				return ctx.Err()
			}
			progress(100, 100)
			close(enterInstall)
			<-finishInstall
			return nil
		},
	}
	backend := &fakeUpdaterBackend{
		enabled: true,
		check: func(context.Context) (*ReleaseUpdate, error) {
			return release, nil
		},
	}
	m := NewUpdateManager(UpdateManagerOptions{
		Backend: backend,
		DataDir: t.TempDir(),
		IsDev:   func() bool { return false },
	})
	t.Cleanup(m.Close)

	m.CheckForUpdates()
	waitUpdatePhase(t, m, UpdateAvailable)

	// Cancel during download returns to UpdateAvailable.
	m.InstallUpdate()
	<-startedDownload
	m.Cancel()
	snap := waitUpdatePhase(t, m, UpdateAvailable)
	if snap.Version != "0.3.0" {
		t.Fatalf("phase after cancel = %+v", snap)
	}

	// Once progress reaches 100%, Cancel and CancelForQuit must not abort UpdateInstalling.
	m.InstallUpdate()
	<-enterInstall
	if !m.IsInstalling() {
		t.Fatalf("expected IsInstalling=true, got phase=%v", m.Snapshot().Phase)
	}
	m.Cancel()
	if m.PrepareQuit() {
		t.Fatal("PrepareQuit allowed quitting while UpdateInstalling")
	}
	if !m.IsInstalling() {
		t.Fatal("Cancel or PrepareQuit aborted UpdateInstalling")
	}
	releaseInstall()
	waitUpdatePhase(t, m, UpdateReadyToRelaunch)
}

func TestUpdaterRejectsUnwritableSettingsAndPreservesInvalidState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, updaterStateFilename)
	m := NewUpdateManager(UpdateManagerOptions{DataDir: dir, Backend: &fakeUpdaterBackend{}})
	defer m.Close()
	m.load()
	// A directory in place of the final file forces the atomic rename to fail.
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := m.SetAutomaticChecks(false); err == nil || !m.AutomaticChecks() {
		t.Fatal("failed write changed automatic checks")
	}
	if err := m.SetAutomaticDownloads(true); err == nil || m.AutomaticDownloads() {
		t.Fatal("failed write changed automatic downloads")
	}
	m.available = &ReleaseUpdate{Version: "1.2.3"}
	m.phase = UpdateAvailable
	if err := m.SkipAvailableVersion(); err == nil || m.Snapshot().Phase != UpdateAvailable || m.Snapshot().SkippedVersion != "" {
		t.Fatal("failed write dismissed the available version")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("temporary files after failed save: %v, %v", entries, err)
	}

	dir = t.TempDir()
	path = filepath.Join(dir, updaterStateFilename)
	const invalid = `{"automaticDownloads":true,"lastCheck":"invalid"}`
	if err := os.WriteFile(path, []byte(invalid), 0600); err != nil {
		t.Fatal(err)
	}
	var reported error
	broken := NewUpdateManager(UpdateManagerOptions{DataDir: dir, OnStateError: func(err error) { reported = err }})
	defer broken.Close()
	if broken.AutomaticChecks() || broken.AutomaticDownloads() || reported == nil {
		t.Fatal("loaded partial preferences from invalid state")
	}
	if err := broken.SetAutomaticChecks(true); err == nil {
		t.Fatal("accepted a preference change over invalid state")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != invalid {
		t.Fatalf("invalid state was overwritten: %q, %v", data, err)
	}
}

func TestUpdateManagerBackgroundSkipAutoDownloadAndDiskCompatibility(t *testing.T) {
	dir := t.TempDir()
	// Seed an existing updater.json matching mygo/plugins/updater schema.
	seed := `{"automaticChecks":true,"automaticDownloads":false,"skippedVersion":"0.2.0"}`
	if err := os.WriteFile(filepath.Join(dir, updaterStateFilename), []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}

	var currentRelease atomic.Pointer[ReleaseUpdate]
	currentRelease.Store(&ReleaseUpdate{
		Version: "0.2.0",
		Install: func(context.Context, func(int64, int64)) error { return nil },
	})

	backend := &fakeUpdaterBackend{
		enabled: true,
		check: func(context.Context) (*ReleaseUpdate, error) {
			return currentRelease.Load(), nil
		},
	}

	var presented atomic.Int32
	m := NewUpdateManager(UpdateManagerOptions{
		Backend:   backend,
		DataDir:   dir,
		IsDev:     func() bool { return false },
		IsReady:   func() bool { return true },
		FirstWait: 10 * time.Millisecond,
		Interval:  24 * time.Hour,
		OnPresent: func(UpdateSnapshot) { presented.Add(1) },
	})
	t.Cleanup(m.Close)

	if !m.AutomaticChecks() || m.AutomaticDownloads() {
		t.Fatalf("loaded state mismatch: autoChecks=%v autoDownloads=%v", m.AutomaticChecks(), m.AutomaticDownloads())
	}

	// Background check for skipped version 0.2.0 must stay silent.
	m.Start()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !m.Snapshot().LastCheck.IsZero() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if m.Snapshot().LastCheck.IsZero() {
		t.Fatal("background check did not run")
	}
	if presented.Load() != 0 || m.Snapshot().Phase != UpdateIdle {
		t.Fatalf("skipped version interrupted user: presented=%d snap=%+v", presented.Load(), m.Snapshot())
	}

	// Turn on AutomaticDownloads and publish 0.2.1 -> background check installs silently without OnPresent.
	m.SetAutomaticDownloads(true)
	currentRelease.Store(&ReleaseUpdate{
		Version: "0.2.1",
		Install: func(_ context.Context, progress func(int64, int64)) error {
			progress(100, 100)
			return nil
		},
	})
	m.startCheck(false)
	snap := waitUpdatePhase(t, m, UpdateReadyToRelaunch)
	if snap.Version != "0.2.1" || !snap.HasAttention {
		t.Fatalf("auto-download snapshot = %+v", snap)
	}
	if presented.Load() != 0 {
		t.Fatalf("silent auto-download unexpectedly presented modal: %d", presented.Load())
	}

	// Verify persisted updater.json round-trips cleanly.
	raw, err := os.ReadFile(filepath.Join(dir, updaterStateFilename))
	if err != nil {
		t.Fatal(err)
	}
	var saved updaterDiskState
	if err := json.Unmarshal(raw, &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.AutomaticDownloads || saved.SkippedVersion != "0.2.0" || saved.LastCheck.IsZero() {
		t.Fatalf("persisted updater.json = %+v", saved)
	}
}

func TestUpdateManagerUnavailableErrorAndSkipFlow(t *testing.T) {
	backend := &fakeUpdaterBackend{enabled: false}
	m := NewUpdateManager(UpdateManagerOptions{
		Backend: backend,
		DataDir: t.TempDir(),
		IsDev:   func() bool { return true },
	})
	t.Cleanup(m.Close)

	m.CheckForUpdates()
	snap := m.Snapshot()
	if snap.Phase != UpdateUnavailable || !snap.DevBuild {
		t.Fatalf("disabled dev build snapshot = %+v", snap)
	}
	m.Dismiss()
	if m.Snapshot().Phase != UpdateIdle {
		t.Fatalf("Dismiss did not reset UpdateUnavailable: %+v", m.Snapshot())
	}

	checkErr := errors.New("network unreachable")
	backend.mu.Lock()
	backend.enabled = true
	backend.check = func(context.Context) (*ReleaseUpdate, error) {
		return nil, checkErr
	}
	backend.mu.Unlock()

	m.CheckForUpdates()
	snap = waitUpdatePhase(t, m, UpdateError)
	if snap.ErrorStage != UpdateErrorCheck || !errors.Is(snap.Err, checkErr) {
		t.Fatalf("check error snapshot = %+v", snap)
	}

	backend.mu.Lock()
	backend.check = func(context.Context) (*ReleaseUpdate, error) {
		return &ReleaseUpdate{Version: "0.4.0"}, nil
	}
	backend.mu.Unlock()

	m.CheckForUpdates()
	waitUpdatePhase(t, m, UpdateAvailable)
	m.SkipAvailableVersion()
	snap = m.Snapshot()
	if snap.Phase != UpdateIdle || snap.SkippedVersion != "0.4.0" || snap.HasAttention {
		t.Fatalf("after SkipAvailableVersion: %+v", snap)
	}
}

func TestUpdateManagerNotifyReadyCancelsInFlightCheck(t *testing.T) {
	entered := make(chan struct{})
	canceled := make(chan struct{})
	backend := &fakeUpdaterBackend{
		enabled: true,
		check: func(ctx context.Context) (*ReleaseUpdate, error) {
			close(entered)
			<-ctx.Done()
			close(canceled)
			return nil, ctx.Err()
		},
	}
	m := NewUpdateManager(UpdateManagerOptions{
		Backend: backend,
		DataDir: t.TempDir(),
		IsDev:   func() bool { return false },
	})
	t.Cleanup(m.Close)

	m.CheckForUpdates()
	<-entered
	m.NotifyReadyChanged(false)
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("NotifyReadyChanged(false) did not cancel in-flight update check")
	}
	waitUpdatePhase(t, m, UpdateIdle)
}

func TestExtractLocalizedNotesAndParseReleaseNotes(t *testing.T) {
	bilingual := "- English improvement with `code` and **bold**.\n- See [docs](https://example.com).\n\n**\u7b80\u4f53\u4e2d\u6587**\n\n### \u65b0\u7279\u6027\n- \u4e2d\u6587\u6539\u8fdb\n"

	zh := ExtractLocalizedNotes(bilingual, "zh-Hans")
	if zh != "### \u65b0\u7279\u6027\n- \u4e2d\u6587\u6539\u8fdb" {
		t.Fatalf("zh notes = %q", zh)
	}
	en := ExtractLocalizedNotes(bilingual, "en-US")
	if en != "- English improvement with `code` and **bold**.\n- See [docs](https://example.com)." {
		t.Fatalf("en notes = %q", en)
	}

	blocks := ParseReleaseNotes(en)
	if len(blocks) != 2 || blocks[0].Kind != NoteBullet || blocks[0].Text != "English improvement with code and bold." ||
		blocks[1].Kind != NoteBullet || blocks[1].Text != "See docs." {
		t.Fatalf("parsed english blocks = %+v", blocks)
	}

	zhBlocks := ParseReleaseNotes(zh)
	if len(zhBlocks) != 2 || zhBlocks[0].Kind != NoteHeading || zhBlocks[1].Kind != NoteBullet {
		t.Fatalf("parsed zh blocks = %+v", zhBlocks)
	}
}

func TestUpdateManagerConfigChangedInvalidatesInFlightPreviewCheck(t *testing.T) {
	entered := make(chan struct{})
	release, releaseCheck := newTestGate()
	defer releaseCheck()
	var installCalls atomic.Int32
	var presented atomic.Int32

	previewRelease := &ReleaseUpdate{
		Version: "0.2.0-rc.1",
		Install: func(context.Context, func(int64, int64)) error {
			installCalls.Add(1)
			return nil
		},
	}

	backend := &fakeUpdaterBackend{
		enabled: true,
		check: func(context.Context) (*ReleaseUpdate, error) {
			close(entered)
			<-release
			// Return the old preview release even though ctx was canceled to verify
			// generation invalidation prevents surfacing or auto-installing it.
			return previewRelease, nil
		},
	}

	m := NewUpdateManager(UpdateManagerOptions{
		Backend:   backend,
		DataDir:   t.TempDir(),
		IsDev:     func() bool { return false },
		IsReady:   func() bool { return true },
		FirstWait: time.Hour,
		OnPresent: func(UpdateSnapshot) { presented.Add(1) },
	})
	t.Cleanup(m.Close)
	m.SetAutomaticDownloads(true)

	m.startCheck(false)
	<-entered

	// Switch channel from preview -> stable while the old background check is in flight.
	m.ConfigChanged()
	releaseCheck()
	m.wg.Wait()

	snap := m.Snapshot()
	if installCalls.Load() != 0 || presented.Load() != 0 {
		t.Fatalf("stale preview check triggered install=%d present=%d", installCalls.Load(), presented.Load())
	}
	if snap.Phase != UpdateIdle || snap.Version != "" {
		t.Fatalf("snapshot after ConfigChanged = %+v, want UpdateIdle with empty version", snap)
	}
}

func TestUpdateManagerRemindLaterContinuesBackgroundChecks(t *testing.T) {
	var nowMu sync.Mutex
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		now = now.Add(d)
		nowMu.Unlock()
	}

	var currentRelease atomic.Pointer[ReleaseUpdate]
	currentRelease.Store(&ReleaseUpdate{
		Version: "0.2.0",
		Install: func(context.Context, func(int64, int64)) error { return nil },
	})

	backend := &fakeUpdaterBackend{
		enabled: true,
		check: func(context.Context) (*ReleaseUpdate, error) {
			return currentRelease.Load(), nil
		},
	}

	presentedCh := make(chan string, 4)
	m := NewUpdateManager(UpdateManagerOptions{
		Backend:   backend,
		DataDir:   t.TempDir(),
		IsDev:     func() bool { return false },
		IsReady:   func() bool { return true },
		Now:       getNow,
		FirstWait: 15 * time.Millisecond,
		Interval:  30 * time.Millisecond,
		OnPresent: func(snap UpdateSnapshot) {
			select {
			case presentedCh <- snap.Version:
			default:
			}
		},
	})
	t.Cleanup(m.Close)

	m.Start()
	select {
	case v := <-presentedCh:
		if v != "0.2.0" {
			t.Fatalf("first presented version = %q, want 0.2.0", v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("initial background check did not present 0.2.0")
	}

	// User chooses "Remind me later": modal closes while keeping UpdateAvailable.
	m.Dismiss()
	if snap := m.Snapshot(); snap.Phase != UpdateAvailable || snap.Version != "0.2.0" {
		t.Fatalf("after Dismiss: %+v", snap)
	}

	// A newer version ships later; background checks must keep running and notify it.
	currentRelease.Store(&ReleaseUpdate{
		Version: "0.2.1",
		Install: func(context.Context, func(int64, int64)) error { return nil },
	})
	advance(time.Hour)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if snap := m.Snapshot(); snap.Phase == UpdateAvailable && snap.Version == "0.2.1" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if snap := m.Snapshot(); snap.Phase != UpdateAvailable || snap.Version != "0.2.1" {
		t.Fatalf("scheduled background check did not pick up 0.2.1 after Remind Later: %+v", snap)
	}
	select {
	case v := <-presentedCh:
		for v == "0.2.0" {
			select {
			case v = <-presentedCh:
			case <-time.After(2 * time.Second):
				t.Fatal("timed out waiting for 0.2.1 presentation")
			}
		}
		if v != "0.2.1" {
			t.Fatalf("presented version = %q, want 0.2.1", v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("background check did not re-present after 0.2.1 became available")
	}
}

func TestUpdateManagerDeltaFallbackToFullArchiveRestoresCancelability(t *testing.T) {
	deltaComplete := make(chan struct{})
	startFallback, releaseFallback := newTestGate()
	defer releaseFallback()
	fallbackProgress := make(chan struct{})
	canceled := make(chan struct{})

	release := &ReleaseUpdate{
		Version: "0.3.1",
		Install: func(ctx context.Context, progress func(downloaded, total int64)) error {
			// 1. Delta reaches 100%, entering UpdateInstalling while delta applies.
			progress(100, 100)
			close(deltaComplete)
			<-startFallback
			// 2. Delta fails and MyGo falls back to downloading the full archive.
			progress(10, 1000)
			close(fallbackProgress)
			<-ctx.Done()
			close(canceled)
			return ctx.Err()
		},
	}

	backend := &fakeUpdaterBackend{
		enabled: true,
		check: func(context.Context) (*ReleaseUpdate, error) {
			return release, nil
		},
	}
	m := NewUpdateManager(UpdateManagerOptions{
		Backend: backend,
		DataDir: t.TempDir(),
		IsDev:   func() bool { return false },
	})
	t.Cleanup(m.Close)

	m.CheckForUpdates()
	waitUpdatePhase(t, m, UpdateAvailable)

	m.InstallUpdate()
	<-deltaComplete
	if !m.IsInstalling() || m.Snapshot().Phase != UpdateInstalling {
		t.Fatalf("expected UpdateInstalling at 100%% delta, got %+v", m.Snapshot())
	}
	// Cancel is ignored while delta apply is in UpdateInstalling.
	m.Cancel()

	// Fallback to full archive download must transition back to UpdateDownloading and allow Cancel.
	releaseFallback()
	<-fallbackProgress

	snap := m.Snapshot()
	if snap.Phase != UpdateDownloading || m.IsInstalling() {
		t.Fatalf("expected UpdateDownloading after delta fallback, got %+v", snap)
	}
	if snap.Downloaded != 10 || snap.Total != 1000 {
		t.Fatalf("fallback progress = %d/%d, want 10/1000", snap.Downloaded, snap.Total)
	}

	m.Cancel()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("Cancel did not abort full-archive download after delta fallback")
	}
	waitUpdatePhase(t, m, UpdateAvailable)
}

func TestUpdateManagerConfigChangedDuringAutoInstallHandoffSkipsInstall(t *testing.T) {
	var installCalls atomic.Int32
	previewRelease := &ReleaseUpdate{
		Version: "0.2.0-rc.1",
		Install: func(context.Context, func(int64, int64)) error {
			installCalls.Add(1)
			return nil
		},
	}
	backend := &fakeUpdaterBackend{
		enabled: true,
		check: func(context.Context) (*ReleaseUpdate, error) {
			return previewRelease, nil
		},
	}

	var switched atomic.Bool
	var m *UpdateManager
	m = NewUpdateManager(UpdateManagerOptions{
		Backend:   backend,
		DataDir:   t.TempDir(),
		IsDev:     func() bool { return false },
		IsReady:   func() bool { return true },
		FirstWait: time.Hour,
		OnChange: func(snap UpdateSnapshot) {
			// Simulate channel switch firing at the exact boundary between
			// background check completion and download goroutine start.
			if snap.Phase == UpdateDownloading && switched.CompareAndSwap(false, true) {
				m.ConfigChanged()
			}
		},
	})
	t.Cleanup(m.Close)
	m.SetAutomaticDownloads(true)

	m.startCheck(false)
	m.wg.Wait()

	if !switched.Load() {
		t.Fatal("OnChange did not observe UpdateDownloading transition")
	}
	if installCalls.Load() != 0 {
		t.Fatalf("Install ran %d times after ConfigChanged invalidated handoff", installCalls.Load())
	}
	if snap := m.Snapshot(); snap.Phase != UpdateIdle || snap.Version != "" {
		t.Fatalf("snapshot = %+v, want UpdateIdle with empty version", snap)
	}
}

func TestUpdateManagerConfigChangedCancelsDownloadAfterViewingProgress(t *testing.T) {
	downloading := make(chan struct{})
	canceled := make(chan struct{})
	previewRelease := &ReleaseUpdate{
		Version: "0.2.0-rc.1",
		Install: func(ctx context.Context, progress func(downloaded, total int64)) error {
			progress(40, 100)
			close(downloading)
			<-ctx.Done()
			close(canceled)
			return ctx.Err()
		},
	}
	backend := &fakeUpdaterBackend{
		enabled: true,
		check: func(context.Context) (*ReleaseUpdate, error) {
			return previewRelease, nil
		},
	}

	m := NewUpdateManager(UpdateManagerOptions{
		Backend:   backend,
		DataDir:   t.TempDir(),
		IsDev:     func() bool { return false },
		IsReady:   func() bool { return true },
		FirstWait: time.Hour,
	})
	t.Cleanup(m.Close)
	m.SetAutomaticDownloads(true)

	// Background check starts silent download of preview release.
	m.startCheck(false)
	<-downloading

	// User opens progress modal via menu "Check for Updates..." (sets userInitiated=true),
	// then closes the modal and switches channel from preview -> stable.
	m.CheckForUpdates()
	m.Dismiss()
	m.ConfigChanged()

	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("ConfigChanged did not cancel preview download after viewing progress")
	}
	m.wg.Wait()

	if snap := m.Snapshot(); snap.Phase != UpdateIdle || snap.Version != "" {
		t.Fatalf("snapshot after channel switch = %+v, want UpdateIdle with empty version", snap)
	}
}

func TestUpdateManagerConfigChangedDuringDeltaApplyAbortsFullArchiveFallback(t *testing.T) {
	deltaApplying := make(chan struct{})
	releaseDelta, unblockDelta := newTestGate()
	defer unblockDelta()
	var fullArchiveDownloaded atomic.Bool

	previewRelease := &ReleaseUpdate{
		Version: "0.2.0-rc.1",
		Install: func(ctx context.Context, progress func(downloaded, total int64)) error {
			// Delta reaches 100%, entering UpdateInstalling while MyGo verifies/applies delta.
			progress(100, 100)
			close(deltaApplying)
			<-releaseDelta
			// Mirror MyGo's installUpdate fallback check (updater.go:357): abort when ctx canceled.
			if err := ctx.Err(); err != nil {
				return err
			}
			fullArchiveDownloaded.Store(true)
			progress(10, 1000)
			progress(1000, 1000)
			return nil
		},
	}
	backend := &fakeUpdaterBackend{
		enabled: true,
		check: func(context.Context) (*ReleaseUpdate, error) {
			return previewRelease, nil
		},
	}

	m := NewUpdateManager(UpdateManagerOptions{
		Backend:   backend,
		DataDir:   t.TempDir(),
		IsDev:     func() bool { return false },
		IsReady:   func() bool { return true },
		FirstWait: time.Hour,
	})
	t.Cleanup(m.Close)
	m.SetAutomaticDownloads(true)

	m.startCheck(false)
	<-deltaApplying
	if !m.IsInstalling() {
		t.Fatalf("expected UpdateInstalling during delta apply, got %+v", m.Snapshot())
	}

	// User switches channel from preview -> stable while delta verification/apply is in flight.
	m.ConfigChanged()
	unblockDelta()
	m.wg.Wait()

	if fullArchiveDownloaded.Load() {
		t.Fatal("delta failure fell back to downloading the full preview archive after ConfigChanged")
	}
	if snap := m.Snapshot(); snap.Phase != UpdateIdle || snap.Version != "" {
		t.Fatalf("snapshot after aborted delta fallback = %+v, want UpdateIdle with empty version", snap)
	}
}

func TestUpdateManagerConfigChangedAfterSwapCommittedStillReportsReady(t *testing.T) {
	swapping := make(chan struct{})
	finishSwap, releaseSwap := newTestGate()
	defer releaseSwap()

	release := &ReleaseUpdate{
		Version: "0.2.0-rc.1",
		Install: func(_ context.Context, progress func(downloaded, total int64)) error {
			progress(100, 100)
			close(swapping)
			<-finishSwap
			// Final swap already succeeded despite config changing mid-swap.
			return nil
		},
	}
	backend := &fakeUpdaterBackend{
		enabled: true,
		check: func(context.Context) (*ReleaseUpdate, error) {
			return release, nil
		},
	}

	m := NewUpdateManager(UpdateManagerOptions{
		Backend:   backend,
		DataDir:   t.TempDir(),
		IsDev:     func() bool { return false },
		IsReady:   func() bool { return true },
		FirstWait: time.Hour,
	})
	t.Cleanup(m.Close)
	m.SetAutomaticDownloads(true)

	m.startCheck(false)
	<-swapping
	m.ConfigChanged()
	releaseSwap()
	m.wg.Wait()

	if snap := m.Snapshot(); snap.Phase != UpdateReadyToRelaunch || snap.Version != "0.2.0-rc.1" {
		t.Fatalf("committed swap lost ReadyToRelaunch state: %+v", snap)
	}
}

type gatedEnabledBackend struct {
	enabled func() bool
	check   func(context.Context) (*ReleaseUpdate, error)
}

func (b *gatedEnabledBackend) Enabled() bool { return b.enabled() }
func (b *gatedEnabledBackend) Check(ctx context.Context) (*ReleaseUpdate, error) {
	return b.check(ctx)
}

func TestUpdateManagerManualCheckAdoptsConcurrentBackgroundInstall(t *testing.T) {
	manualInEnabled := make(chan struct{})
	resumeManual, releaseManual := newTestGate()
	defer releaseManual()
	installStarted := make(chan struct{})
	finishInstall, releaseInstall := newTestGate()
	defer releaseInstall()

	var enabledCalls atomic.Int32
	var checkCalls atomic.Int32
	release := &ReleaseUpdate{
		Version: "0.2.5",
		Install: func(_ context.Context, progress func(downloaded, total int64)) error {
			progress(40, 100)
			close(installStarted)
			<-finishInstall
			progress(100, 100)
			return nil
		},
	}

	backend := &gatedEnabledBackend{
		enabled: func() bool {
			// Call 1 comes from manual CheckForUpdates -> startCheck(true).
			// Pause right before startCheck(true) acquires m.mu so a background
			// check+auto-install starts concurrently.
			if enabledCalls.Add(1) == 1 {
				close(manualInEnabled)
				<-resumeManual
			}
			return true
		},
		check: func(context.Context) (*ReleaseUpdate, error) {
			checkCalls.Add(1)
			return release, nil
		},
	}

	presentedPhases := make(chan UpdatePhase, 8)
	m := NewUpdateManager(UpdateManagerOptions{
		Backend:   backend,
		DataDir:   t.TempDir(),
		IsDev:     func() bool { return false },
		IsReady:   func() bool { return true },
		FirstWait: time.Hour,
		OnPresent: func(snap UpdateSnapshot) {
			select {
			case presentedPhases <- snap.Phase:
			default:
			}
		},
	})
	t.Cleanup(m.Close)
	m.SetAutomaticDownloads(true)

	// Start manual check in a goroutine; it pauses inside Backend.Enabled().
	manualDone := make(chan struct{})
	go func() {
		defer close(manualDone)
		m.CheckForUpdates()
	}()
	<-manualInEnabled

	// Concurrently, background check discovers 0.2.5 and starts auto-installing it.
	m.startCheck(false)
	<-installStarted

	// Let manual CheckForUpdates finish acquiring m.mu. It must adopt the running
	// background install rather than clobbering m.opGen/m.phase.
	releaseManual()
	<-manualDone

	snap := m.Snapshot()
	if snap.Phase != UpdateDownloading || !snap.UserInitiated || snap.Version != "0.2.5" {
		t.Fatalf("manual check clobbered background install: %+v", snap)
	}
	if checkCalls.Load() != 1 {
		t.Fatalf("manual check started a duplicate backend check: %d", checkCalls.Load())
	}

	// Completing the background install must now reach UpdateReadyToRelaunch and present it.
	releaseInstall()
	snap = waitUpdatePhase(t, m, UpdateReadyToRelaunch)
	if snap.Version != "0.2.5" {
		t.Fatalf("ready version = %q, want 0.2.5", snap.Version)
	}
	sawReady := false
	deadline := time.After(2 * time.Second)
	for !sawReady {
		select {
		case p := <-presentedPhases:
			if p == UpdateReadyToRelaunch {
				sawReady = true
			}
		case <-deadline:
			t.Fatal("adopted background install did not present UpdateReadyToRelaunch")
		}
	}
}
