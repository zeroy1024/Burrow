// Package updater implements Burrow's headless software update coordinator,
// verified GitHub release source, bilingual release-note parser, and
// persistence state machine. The host supplies installation and OS callbacks.
package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/semver"
)

const (
	updaterStateFilename   = "updater.json"
	defaultUpdateInterval  = 24 * time.Hour
	defaultUpdateRetryWait = time.Hour
	defaultUpdateFirstWait = 10 * time.Second
	progressNotifyInterval = 60 * time.Millisecond
	changelogChineseMarker = "**\u7b80\u4f53\u4e2d\u6587**"
)

// Phase identifies the current lifecycle state of Manager.
type Phase int

const (
	PhaseIdle Phase = iota
	PhaseChecking
	PhaseUpToDate
	PhaseUnavailable
	PhaseAvailable
	PhaseDownloading
	PhaseInstalling
	PhaseReadyToRelaunch
	PhaseError
)

// ErrorStage distinguishes check errors from download/install errors.
type ErrorStage int

const (
	ErrorNone ErrorStage = iota
	ErrorCheck
	ErrorInstall
)

// Snapshot is an immutable point-in-time view of the application updater.
type Snapshot struct {
	Phase              Phase      `json:"phase"`
	UserInitiated      bool       `json:"userInitiated"`
	DevBuild           bool       `json:"devBuild"`
	Version            string     `json:"version,omitempty"`
	Notes              string     `json:"notes,omitempty"`
	Date               time.Time  `json:"date,omitzero"`
	Downloaded         int64      `json:"downloaded"`
	Total              int64      `json:"total"`
	ErrorStage         ErrorStage `json:"errorStage"`
	Err                error      `json:"-"`
	AutomaticChecks    bool       `json:"automaticChecks"`
	AutomaticDownloads bool       `json:"automaticDownloads"`
	SkippedVersion     string     `json:"skippedVersion,omitempty"`
	LastCheck          time.Time  `json:"lastCheck,omitzero"`
	HasAttention       bool       `json:"hasAttention"`
}

// Options configures a Manager.
type Options struct {
	Backend       Backend
	DataDir       string
	IsDev         func() bool
	IsReady       func() bool
	OnResume      func(func()) func()
	Now           func() time.Time
	Interval      time.Duration
	RetryInterval time.Duration
	FirstWait     time.Duration
	OnChange      func(Snapshot)
	OnPresent     func(Snapshot)
	OnStateError  func(error)
}

type updaterDiskState struct {
	AutomaticChecks    *bool     `json:"automaticChecks,omitempty"`
	AutomaticDownloads bool      `json:"automaticDownloads,omitempty"`
	SkippedVersion     string    `json:"skippedVersion,omitempty"`
	LastCheck          time.Time `json:"lastCheck,omitempty"`
}

// Manager coordinates Burrow's in-app software update checks, downloads,
// installation progress, and persistence independently of any UI toolkit.
type Manager struct {
	opts Options

	loadOnce sync.Once
	wg       sync.WaitGroup

	mu                 sync.Mutex
	statePath          string
	stateErr           error
	disk               updaterDiskState
	running            bool
	closed             bool
	quitting           bool
	launchChecked      bool
	failedAt           time.Time
	timer              *time.Timer
	stopResume         func()
	phase              Phase
	userInitiated      bool
	available          *ReleaseUpdate
	installed          *ReleaseUpdate
	downloaded         int64
	total              int64
	lastProgressNotify time.Time
	errorStage         ErrorStage
	lastErr            error
	checkInFlight      bool
	configGen          uint64
	opGen              uint64
	opCancel           context.CancelFunc
}

// NewManager constructs a Manager with normalized headless defaults.
func NewManager(opts Options) *Manager {
	if opts.Backend == nil {
		opts.Backend = DisabledBackend{}
	}
	if opts.IsDev == nil {
		opts.IsDev = func() bool { return false }
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Interval <= 0 {
		opts.Interval = defaultUpdateInterval
	}
	if opts.RetryInterval <= 0 {
		opts.RetryInterval = defaultUpdateRetryWait
	}
	if opts.FirstWait <= 0 {
		opts.FirstWait = defaultUpdateFirstWait
	}
	return &Manager{opts: opts}
}

// Start loads persisted updater preferences, attaches power-resume rescheduling,
// and arms the background update check timer when self-updates are enabled.
func (m *Manager) Start() {
	m.load()
	m.mu.Lock()
	if m.closed || m.running {
		m.mu.Unlock()
		return
	}
	m.running = true
	onResume := m.opts.OnResume
	m.mu.Unlock()

	if onResume != nil {
		off := onResume(func() {
			m.schedule()
		})
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			if off != nil {
				off()
			}
			return
		}
		m.stopResume = off
		m.mu.Unlock()
	}
	m.schedule()
}

// Close stops background scheduling, cancels any in-flight check or download,
// and waits for active workers to exit.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		m.wg.Wait()
		return
	}
	m.closed = true
	m.running = false
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	stopResume := m.stopResume
	m.stopResume = nil
	var cancel context.CancelFunc
	if m.checkInFlight || m.phase == PhaseChecking || m.phase == PhaseDownloading {
		cancel = m.opCancel
	}
	m.mu.Unlock()

	if stopResume != nil {
		stopResume()
	}
	if cancel != nil {
		cancel()
	}
	m.wg.Wait()
}

// Snapshot returns an immutable copy of the current updater state.
func (m *Manager) Snapshot() Snapshot {
	m.load()
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked()
}

func (m *Manager) snapshotLocked() Snapshot {
	snap := Snapshot{
		Phase:              m.phase,
		UserInitiated:      m.userInitiated,
		DevBuild:           m.opts.IsDev(),
		Downloaded:         m.downloaded,
		Total:              m.total,
		ErrorStage:         m.errorStage,
		Err:                m.lastErr,
		AutomaticChecks:    m.automaticChecksLocked(),
		AutomaticDownloads: m.disk.AutomaticDownloads,
		SkippedVersion:     m.disk.SkippedVersion,
		LastCheck:          m.disk.LastCheck,
	}
	switch {
	case m.installed != nil && m.phase == PhaseReadyToRelaunch:
		snap.Version = m.installed.Version
		snap.Notes = m.installed.Notes
		snap.Date = m.installed.Date
	case m.available != nil:
		snap.Version = m.available.Version
		snap.Notes = m.available.Notes
		snap.Date = m.available.Date
	}
	if snap.Phase == PhaseReadyToRelaunch {
		snap.HasAttention = true
	} else if snap.Phase == PhaseAvailable && snap.Version != "" && snap.Version != snap.SkippedVersion {
		snap.HasAttention = true
	}
	return snap
}

// AutomaticChecks reports whether background update checks are enabled.
func (m *Manager) AutomaticChecks() bool {
	m.load()
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.automaticChecksLocked()
}

// SetAutomaticChecks toggles background update checks and persists the choice.
func (m *Manager) SetAutomaticChecks(on bool) error {
	m.load()
	m.mu.Lock()
	changed := m.automaticChecksLocked() != on
	next := m.disk
	next.AutomaticChecks = &on
	if err := m.saveLocked(next); err != nil {
		m.mu.Unlock()
		return err
	}
	snap := m.snapshotLocked()
	m.mu.Unlock()
	m.schedule()
	if changed {
		m.notifyChange(snap)
	}
	return nil
}

// AutomaticDownloads reports whether background checks install updates without
// asking first.
func (m *Manager) AutomaticDownloads() bool {
	m.load()
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.disk.AutomaticDownloads
}

// SetAutomaticDownloads toggles silent background downloads and persists it.
func (m *Manager) SetAutomaticDownloads(on bool) error {
	m.load()
	m.mu.Lock()
	changed := m.disk.AutomaticDownloads != on
	next := m.disk
	next.AutomaticDownloads = on
	if err := m.saveLocked(next); err != nil {
		m.mu.Unlock()
		return err
	}
	snap := m.snapshotLocked()
	m.mu.Unlock()
	if changed {
		m.notifyChange(snap)
	}
	return nil
}

// IsInstalling reports whether an update is in the non-cancellable local
// extraction/swap phase.
func (m *Manager) IsInstalling() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.phase == PhaseInstalling
}

// PrepareQuit atomically checks whether an irreversible local installation is
// in progress and, if not, blocks new update work while canceling any active
// check or download. Returns false when PhaseInstalling is active and quitting
// must wait until installation finishes.
func (m *Manager) PrepareQuit() bool {
	m.mu.Lock()
	if m.phase == PhaseInstalling {
		m.mu.Unlock()
		return false
	}
	m.quitting = true
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	var cancel context.CancelFunc
	changed := false
	if m.checkInFlight || m.phase == PhaseChecking || m.phase == PhaseDownloading {
		m.opGen++
		cancel = m.opCancel
		m.opCancel = nil
		m.checkInFlight = false
		m.downloaded = 0
		m.total = 0
		if m.available != nil {
			m.phase = PhaseAvailable
		} else {
			m.phase = PhaseIdle
		}
		m.userInitiated = false
		changed = true
	}
	snap := m.snapshotLocked()
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if changed {
		m.notifyChange(snap)
	}
	return true
}

// CancelPrepareQuit resumes normal background update scheduling after a quit
// attempt is aborted.
func (m *Manager) CancelPrepareQuit() {
	m.mu.Lock()
	if !m.quitting {
		m.mu.Unlock()
		return
	}
	m.quitting = false
	m.mu.Unlock()
	m.schedule()
}

// NotifyReadyChanged aligns background checks and active network work with the
// application's business readiness (PhaseReady vs Locked/Migrating/Quitting).
func (m *Manager) NotifyReadyChanged(ready bool) {
	if !ready {
		m.mu.Lock()
		if m.timer != nil {
			m.timer.Stop()
			m.timer = nil
		}
		var cancel context.CancelFunc
		if m.checkInFlight || m.phase == PhaseChecking || m.phase == PhaseDownloading {
			cancel = m.opCancel
		}
		m.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return
	}
	m.mu.Lock()
	alreadyArmed := m.timer != nil
	m.mu.Unlock()
	if !alreadyArmed {
		m.schedule()
	}
}

// Reschedule recalculates the background check timer (for example after system
// wake from sleep, when monotonic timers may have paused).
func (m *Manager) Reschedule() {
	m.schedule()
}

// ConfigChanged invalidates stale checks, in-flight downloads, and
// non-installed results after channel, proxy, or mirror preferences change so
// old-channel responses or downloads cannot surface or install under the new setting.
func (m *Manager) ConfigChanged() {
	m.mu.Lock()
	m.configGen++
	changed := false
	var cancel context.CancelFunc
	if m.installed == nil {
		switch {
		case m.checkInFlight || m.phase == PhaseChecking || m.phase == PhaseDownloading:
			m.opGen++
			cancel = m.opCancel
			m.opCancel = nil
			m.checkInFlight = false
			m.phase = PhaseIdle
			m.userInitiated = false
			m.available = nil
			m.downloaded = 0
			m.total = 0
			m.errorStage = ErrorNone
			m.lastErr = nil
			changed = true
		case m.phase == PhaseInstalling:
			// Cancel the install context so the backend aborts before falling
			// back from a failed delta to a full-archive download or before
			// swapping files, while keeping PhaseInstalling intact until Install
			// returns in case the final swap has already started.
			cancel = m.opCancel
			m.opCancel = nil
		case m.phase == PhaseAvailable || m.phase == PhaseUpToDate || m.phase == PhaseError:
			m.opGen++
			m.phase = PhaseIdle
			m.userInitiated = false
			m.available = nil
			m.errorStage = ErrorNone
			m.lastErr = nil
			changed = true
		}
	}
	snap := m.snapshotLocked()
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if changed {
		m.notifyChange(snap)
		m.schedule()
	}
}

// CheckForUpdates starts an interactive update check or brings an active check,
// download, installation, or ready-to-relaunch prompt to the foreground.
func (m *Manager) CheckForUpdates() {
	m.load()
	m.mu.Lock()
	if m.closed || m.quitting {
		m.mu.Unlock()
		return
	}
	if m.checkInFlight {
		m.userInitiated = true
		m.phase = PhaseChecking
		snap := m.snapshotLocked()
		m.mu.Unlock()
		m.notifyChange(snap)
		m.notifyPresent(snap)
		return
	}
	switch m.phase {
	case PhaseReadyToRelaunch, PhaseChecking, PhaseDownloading, PhaseInstalling:
		m.userInitiated = true
		snap := m.snapshotLocked()
		m.mu.Unlock()
		m.notifyChange(snap)
		m.notifyPresent(snap)
		return
	}
	m.mu.Unlock()
	m.startCheck(true)
}

// InstallUpdate starts downloading and installing the currently available
// release (performing a quick recheck first to pick up any newer version).
func (m *Manager) InstallUpdate() {
	m.load()
	m.mu.Lock()
	if m.closed || m.quitting || m.available == nil || m.available.Install == nil {
		m.mu.Unlock()
		return
	}
	if m.phase != PhaseAvailable && !(m.phase == PhaseError && m.errorStage == ErrorInstall) {
		m.mu.Unlock()
		return
	}
	var prevCancel context.CancelFunc
	if m.checkInFlight {
		prevCancel = m.opCancel
		m.checkInFlight = false
	}
	runInstall, snap := m.beginInstallLocked(m.available, true)
	m.mu.Unlock()

	if prevCancel != nil {
		prevCancel()
	}
	m.notifyChange(snap)
	go runInstall()
}

// Cancel aborts an active check or download. Local installation (PhaseInstalling)
// cannot be canceled safely and ignores Cancel.
func (m *Manager) Cancel() {
	m.mu.Lock()
	var cancel context.CancelFunc
	if m.checkInFlight || m.phase == PhaseChecking || m.phase == PhaseDownloading {
		cancel = m.opCancel
	}
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// SkipAvailableVersion persists the currently available version as skipped and
// clears the active update prompt.
func (m *Manager) SkipAvailableVersion() error {
	m.load()
	m.mu.Lock()
	if m.available == nil || m.phase == PhaseDownloading || m.phase == PhaseInstalling || m.phase == PhaseReadyToRelaunch {
		m.mu.Unlock()
		return nil
	}
	next := m.disk
	next.SkippedVersion = m.available.Version
	if err := m.saveLocked(next); err != nil {
		m.mu.Unlock()
		return err
	}
	var cancel context.CancelFunc
	if m.checkInFlight {
		m.opGen++
		cancel = m.opCancel
		m.opCancel = nil
		m.checkInFlight = false
	}
	m.available = nil
	m.phase = PhaseIdle
	m.userInitiated = false
	m.errorStage = ErrorNone
	m.lastErr = nil
	snap := m.snapshotLocked()
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.notifyChange(snap)
	m.schedule()
	return nil
}

// Dismiss acknowledges a modal closure while preserving Available and
// ReadyToRelaunch states for Settings and the navigation badge.
func (m *Manager) Dismiss() {
	m.mu.Lock()
	changed := false
	switch m.phase {
	case PhaseUpToDate, PhaseUnavailable:
		m.phase = PhaseIdle
		m.userInitiated = false
		changed = true
	case PhaseError:
		if m.available != nil {
			m.phase = PhaseAvailable
		} else {
			m.phase = PhaseIdle
		}
		m.errorStage = ErrorNone
		m.lastErr = nil
		m.userInitiated = false
		changed = true
	}
	snap := m.snapshotLocked()
	m.mu.Unlock()
	if changed {
		m.notifyChange(snap)
	}
}

func (m *Manager) startCheck(user bool) {
	if !user && m.opts.IsReady != nil && !m.opts.IsReady() {
		return
	}
	if !m.opts.Backend.Enabled() {
		if !user {
			return
		}
		m.mu.Lock()
		if m.closed || m.quitting {
			m.mu.Unlock()
			return
		}
		if m.installed != nil || m.phase == PhaseReadyToRelaunch ||
			m.phase == PhaseDownloading || m.phase == PhaseInstalling {
			m.userInitiated = true
			snap := m.snapshotLocked()
			m.mu.Unlock()
			m.notifyChange(snap)
			m.notifyPresent(snap)
			return
		}
		m.phase = PhaseUnavailable
		m.userInitiated = true
		m.errorStage = ErrorNone
		m.lastErr = nil
		snap := m.snapshotLocked()
		m.mu.Unlock()
		m.notifyChange(snap)
		m.notifyPresent(snap)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	if m.closed || m.quitting {
		m.mu.Unlock()
		cancel()
		return
	}
	if m.installed != nil || m.phase == PhaseReadyToRelaunch ||
		m.phase == PhaseDownloading || m.phase == PhaseInstalling {
		if !user {
			m.mu.Unlock()
			cancel()
			return
		}
		m.userInitiated = true
		snap := m.snapshotLocked()
		m.mu.Unlock()
		cancel()
		m.notifyChange(snap)
		m.notifyPresent(snap)
		return
	}
	if m.checkInFlight || m.phase == PhaseChecking {
		if !user {
			m.mu.Unlock()
			cancel()
			return
		}
		m.userInitiated = true
		m.phase = PhaseChecking
		snap := m.snapshotLocked()
		m.mu.Unlock()
		cancel()
		m.notifyChange(snap)
		m.notifyPresent(snap)
		return
	}
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	m.launchChecked = true
	m.opGen++
	gen := m.opGen
	m.opCancel = cancel
	m.checkInFlight = true
	if user || m.phase != PhaseAvailable {
		m.phase = PhaseChecking
	}
	m.userInitiated = user
	m.errorStage = ErrorNone
	m.lastErr = nil
	snap := m.snapshotLocked()
	m.wg.Add(1)
	m.mu.Unlock()

	if user {
		m.notifyChange(snap)
		m.notifyPresent(snap)
	}

	go func() {
		defer m.wg.Done()
		defer cancel()
		up, err := m.opts.Backend.Check(ctx)
		m.finishCheck(gen, user, ctx.Err(), up, err)
	}()
}

func (m *Manager) finishCheck(gen uint64, user bool, ctxErr error, up *ReleaseUpdate, err error) {
	now := m.opts.Now()
	var (
		snap       Snapshot
		changed    bool
		present    bool
		runInstall func()
		saveErr    error
	)

	m.mu.Lock()
	if m.closed || m.opGen != gen {
		m.mu.Unlock()
		return
	}
	m.opCancel = nil
	m.checkInFlight = false
	effectiveUser := user || m.userInitiated

	if ctxErr != nil {
		if m.available != nil {
			m.phase = PhaseAvailable
		} else {
			m.phase = PhaseIdle
		}
		m.userInitiated = false
		snap = m.snapshotLocked()
		changed = true
		m.mu.Unlock()
		if changed {
			m.notifyChange(snap)
		}
		m.schedule()
		return
	}

	if err == nil {
		// Keep the timer interval even when the timestamp cannot be saved.
		m.failedAt = time.Time{}
		m.disk.LastCheck = now
		saveErr = m.saveLocked(m.disk)
	}
	switch {
	case errors.Is(err, ErrUpdatesDisabled):
		if effectiveUser {
			m.phase = PhaseUnavailable
			m.errorStage = ErrorNone
			m.lastErr = nil
			changed = true
		} else {
			m.phase = PhaseIdle
		}
	case err != nil:
		m.failedAt = now
		if effectiveUser {
			m.phase = PhaseError
			m.errorStage = ErrorCheck
			m.lastErr = err
			changed = true
		} else if m.available != nil {
			m.phase = PhaseAvailable
		} else {
			m.phase = PhaseIdle
		}
	case up == nil:
		hadAvailable := m.available != nil
		m.available = nil
		if effectiveUser {
			m.phase = PhaseUpToDate
			changed = true
		} else {
			m.phase = PhaseIdle
			changed = hadAvailable
		}
	default:
		if !effectiveUser && m.disk.SkippedVersion == up.Version {
			hadAvailable := m.available != nil
			m.available = nil
			m.phase = PhaseIdle
			changed = hadAvailable
		} else if !effectiveUser && m.disk.AutomaticDownloads && up.Install != nil {
			// Transition directly into PhaseDownloading while holding m.mu so
			// a concurrent ConfigChanged cannot race between check completion and
			// download startup.
			runInstall, snap = m.beginInstallLocked(up, false)
			changed = true
		} else {
			m.available = up
			m.phase = PhaseAvailable
			changed = true
			if !effectiveUser {
				present = true
			}
		}
	}
	if runInstall == nil {
		snap = m.snapshotLocked()
	}
	m.mu.Unlock()

	m.notifyStateError(saveErr)
	if changed {
		m.notifyChange(snap)
	}
	if present {
		m.notifyPresent(snap)
	}
	if runInstall != nil {
		go runInstall()
		return
	}
	m.schedule()
}

// beginInstallLocked atomically transitions into PhaseDownloading under m.mu
// and returns the worker closure to launch after unlocking.
func (m *Manager) beginInstallLocked(target *ReleaseUpdate, user bool) (func(), Snapshot) {
	ctx, cancel := context.WithCancel(context.Background())
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	m.opGen++
	gen := m.opGen
	startCfgGen := m.configGen
	m.opCancel = cancel
	m.available = target
	m.phase = PhaseDownloading
	m.userInitiated = user
	m.downloaded = 0
	m.total = 0
	m.lastProgressNotify = time.Time{}
	m.errorStage = ErrorNone
	m.lastErr = nil
	snap := m.snapshotLocked()
	m.wg.Add(1)

	run := func() {
		defer m.wg.Done()
		defer cancel()

		selected := target
		if user && ctx.Err() == nil {
			if newer, err := m.opts.Backend.Check(ctx); err == nil && newer != nil && newer.Install != nil &&
				compareVersions(newer.Version, selected.Version) > 0 {
				selected = newer
				m.mu.Lock()
				if !m.closed && m.opGen == gen && m.configGen == startCfgGen {
					m.available = newer
					m.disk.LastCheck = m.opts.Now()
					saveErr := m.saveLocked(m.disk)
					updatedSnap := m.snapshotLocked()
					m.mu.Unlock()
					m.notifyStateError(saveErr)
					m.notifyChange(updatedSnap)
				} else {
					m.mu.Unlock()
				}
			}
		}
		if ctx.Err() != nil {
			m.finishInstall(gen, startCfgGen, selected, ctx.Err(), ctx.Err())
			return
		}

		err := selected.Install(ctx, func(downloaded, total int64) {
			m.recordProgress(gen, downloaded, total)
		})
		m.finishInstall(gen, startCfgGen, selected, ctx.Err(), err)
	}
	return run, snap
}

func (m *Manager) recordProgress(gen uint64, downloaded, total int64) {
	now := m.opts.Now()
	var (
		snap   Snapshot
		notify bool
	)
	m.mu.Lock()
	if m.closed || m.opGen != gen {
		m.mu.Unlock()
		return
	}
	m.downloaded = downloaded
	m.total = total
	prevPhase := m.phase
	if total > 0 && downloaded >= total {
		m.phase = PhaseInstalling
	} else {
		// Some backends fall back from a failed delta to downloading the full
		// archive, resetting progress below total; return to PhaseDownloading so
		// the UI shows download progress and Cancel/quit remain responsive.
		m.phase = PhaseDownloading
	}
	if m.phase != prevPhase || m.lastProgressNotify.IsZero() || now.Sub(m.lastProgressNotify) >= progressNotifyInterval {
		m.lastProgressNotify = now
		snap = m.snapshotLocked()
		notify = true
	}
	m.mu.Unlock()
	if notify {
		m.notifyChange(snap)
	}
}

func (m *Manager) finishInstall(gen, startCfgGen uint64, target *ReleaseUpdate, ctxErr error, err error) {
	var (
		snap    Snapshot
		changed bool
		present bool
	)
	m.mu.Lock()
	if m.closed || m.opGen != gen {
		m.mu.Unlock()
		return
	}
	m.opCancel = nil
	effectiveUser := m.userInitiated
	staleConfig := m.configGen != startCfgGen

	switch {
	case err == nil:
		m.installed = target
		m.available = nil
		m.phase = PhaseReadyToRelaunch
		m.downloaded = m.total
		m.errorStage = ErrorNone
		m.lastErr = nil
		changed = true
		present = effectiveUser
	case staleConfig:
		m.available = nil
		m.phase = PhaseIdle
		m.userInitiated = false
		m.downloaded = 0
		m.total = 0
		m.errorStage = ErrorNone
		m.lastErr = nil
		changed = true
	case ctxErr != nil || errors.Is(err, context.Canceled):
		m.available = target
		m.phase = PhaseAvailable
		m.downloaded = 0
		m.total = 0
		m.errorStage = ErrorNone
		m.lastErr = nil
		changed = true
	default:
		m.available = target
		m.downloaded = 0
		m.total = 0
		if effectiveUser {
			m.phase = PhaseError
			m.errorStage = ErrorInstall
			m.lastErr = err
			changed = true
		} else {
			m.failedAt = m.opts.Now()
			m.phase = PhaseAvailable
			changed = true
		}
	}
	snap = m.snapshotLocked()
	m.mu.Unlock()

	if changed {
		m.notifyChange(snap)
	}
	if present {
		m.notifyPresent(snap)
	}
	if err != nil {
		m.schedule()
	}
}

func (m *Manager) load() {
	var loadErr error
	m.loadOnce.Do(func() {
		if strings.TrimSpace(m.opts.DataDir) == "" {
			return
		}
		path := filepath.Join(m.opts.DataDir, updaterStateFilename)
		data, err := os.ReadFile(path)
		m.mu.Lock()
		defer m.mu.Unlock()
		m.statePath = path
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		var state *updaterDiskState
		if err == nil {
			err = json.Unmarshal(data, &state)
			if err == nil && state == nil {
				err = fmt.Errorf("%s: expected a JSON object", path)
			}
		}
		if err != nil {
			loadErr, m.stateErr = err, err
			return
		}
		m.disk = *state
	})
	m.notifyStateError(loadErr)
}

func (m *Manager) notifyStateError(err error) {
	if err != nil && m.opts.OnStateError != nil {
		m.opts.OnStateError(err)
	}
}

func (m *Manager) saveLocked(next updaterDiskState) error {
	if m.stateErr != nil {
		return m.stateErr
	}
	if m.statePath != "" {
		if err := writeUpdaterState(m.statePath, next); err != nil {
			return err
		}
	}
	m.disk = next
	return nil
}

func writeUpdaterState(path string, state updaterDiskState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".updater-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}

func (m *Manager) automaticChecksLocked() bool {
	if m.stateErr != nil {
		return false
	}
	if m.disk.AutomaticChecks != nil {
		return *m.disk.AutomaticChecks
	}
	return true
}

func (m *Manager) schedule() {
	m.load()
	if !m.opts.Backend.Enabled() {
		return
	}
	if m.opts.IsReady != nil && !m.opts.IsReady() {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.timer != nil {
		m.timer.Stop()
		m.timer = nil
	}
	if m.closed || m.quitting || !m.running || !m.automaticChecksLocked() || m.installed != nil {
		return
	}
	if m.checkInFlight || m.phase == PhaseChecking || m.phase == PhaseDownloading || m.phase == PhaseInstalling {
		return
	}
	wait := m.opts.FirstWait
	if m.launchChecked {
		now := m.opts.Now()
		due := nextUpdateCheckTime(m.disk.LastCheck, m.failedAt, m.opts.Interval, m.opts.RetryInterval, now)
		wait = max(due.Sub(now), m.opts.FirstWait)
	}
	m.timer = time.AfterFunc(wait, func() {
		m.startCheck(false)
	})
}

func nextUpdateCheckTime(last, failed time.Time, interval, retryInterval time.Duration, now time.Time) time.Time {
	if last.After(now) {
		last = now
	}
	due := last.Add(interval)
	if retry := failed.Add(min(interval, retryInterval)); !failed.IsZero() && retry.After(due) {
		due = retry
	}
	return due
}

func (m *Manager) notifyChange(snap Snapshot) {
	if m.opts.OnChange != nil {
		m.opts.OnChange(snap)
	}
}

func (m *Manager) notifyPresent(snap Snapshot) {
	if m.opts.OnPresent != nil {
		m.opts.OnPresent(snap)
	}
}

func compareVersions(a, b string) int {
	na, nb := normalizeSemver(a), normalizeSemver(b)
	if semver.IsValid(na) && semver.IsValid(nb) {
		return semver.Compare(na, nb)
	}
	return strings.Compare(strings.TrimSpace(a), strings.TrimSpace(b))
}

func normalizeSemver(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if !strings.HasPrefix(v, "v") && !strings.HasPrefix(v, "V") {
		return "v" + v
	}
	return "v" + v[1:]
}

// ExtractLocalizedNotes selects the Simplified Chinese or English section from
// Burrow's bilingual CHANGELOG release notes, falling back to the full notes
// when no language divider is present.
func ExtractLocalizedNotes(notes, locale string) string {
	normalized := strings.ReplaceAll(notes, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	markerIndex := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == changelogChineseMarker {
			markerIndex = i
			break
		}
	}
	if markerIndex < 0 {
		return strings.TrimSpace(normalized)
	}
	english := strings.TrimSpace(strings.Join(lines[:markerIndex], "\n"))
	chinese := strings.TrimSpace(strings.Join(lines[markerIndex+1:], "\n"))
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "zh") {
		if chinese != "" {
			return chinese
		}
		return english
	}
	if english != "" {
		return english
	}
	return chinese
}

// NoteBlockKind distinguishes headings, bullet items, and plain paragraphs in
// parsed release notes.
type NoteBlockKind int

const (
	NoteParagraph NoteBlockKind = iota
	NoteHeading
	NoteBullet
)

// NoteBlock is one cleaned display block parsed from Markdown release notes.
type NoteBlock struct {
	Kind NoteBlockKind `json:"kind"`
	Text string        `json:"text"`
}

// ParseReleaseNotes converts Markdown release notes into clean display blocks
// (headings, bullet list items, and paragraphs) without external dependencies.
func ParseReleaseNotes(notes string) []NoteBlock {
	normalized := strings.ReplaceAll(notes, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	var (
		blocks []NoteBlock
		para   []string
	)
	flushPara := func() {
		if len(para) == 0 {
			return
		}
		text := cleanInlineMarkdown(strings.Join(para, " "))
		if text != "" {
			blocks = append(blocks, NoteBlock{Kind: NoteParagraph, Text: text})
		}
		para = nil
	}
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			flushPara()
			continue
		}
		if heading, ok := stripMarkdownHeading(line); ok {
			flushPara()
			if cleaned := cleanInlineMarkdown(heading); cleaned != "" {
				blocks = append(blocks, NoteBlock{Kind: NoteHeading, Text: cleaned})
			}
			continue
		}
		if bullet, ok := stripMarkdownBullet(line); ok {
			flushPara()
			if cleaned := cleanInlineMarkdown(bullet); cleaned != "" {
				blocks = append(blocks, NoteBlock{Kind: NoteBullet, Text: cleaned})
			}
			continue
		}
		para = append(para, line)
	}
	flushPara()
	return blocks
}

func stripMarkdownHeading(line string) (string, bool) {
	trimmed := strings.TrimLeft(line, "#")
	hashes := len(line) - len(trimmed)
	if hashes == 0 || hashes > 6 || !strings.HasPrefix(trimmed, " ") {
		return "", false
	}
	return strings.TrimSpace(trimmed), true
}

func stripMarkdownBullet(line string) (string, bool) {
	for _, prefix := range []string{"- ", "* ", "+ "} {
		if rest, ok := strings.CutPrefix(line, prefix); ok {
			return strings.TrimSpace(rest), true
		}
	}
	return "", false
}

func cleanInlineMarkdown(s string) string {
	// Convert inline links [label](url) to label.
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '[' {
			closeBracket := strings.IndexByte(s[i+1:], ']')
			if closeBracket >= 0 {
				after := i + 1 + closeBracket + 1
				if after < len(s) && s[after] == '(' {
					closeParen := strings.IndexByte(s[after+1:], ')')
					if closeParen >= 0 {
						b.WriteString(s[i+1 : i+1+closeBracket])
						i = after + 1 + closeParen + 1
						continue
					}
				}
			}
		}
		b.WriteByte(s[i])
		i++
	}
	out := b.String()
	out = strings.ReplaceAll(out, "**", "")
	out = strings.ReplaceAll(out, "__", "")
	out = strings.ReplaceAll(out, "`", "")
	return strings.TrimSpace(out)
}

// FormatBytes formats a download byte counter in compact human-readable units.
func FormatBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	value := float64(n)
	unit := "KB"
	for _, next := range []string{"KB", "MB", "GB", "TB"} {
		value /= 1024
		unit = next
		if value < 1024 {
			break
		}
	}
	if value >= 100 {
		return fmt.Sprintf("%.0f %s", value, unit)
	}
	return fmt.Sprintf("%.1f %s", value, unit)
}
