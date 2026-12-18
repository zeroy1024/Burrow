package shell

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/egoist/mygo/ui"
	coreapp "github.com/zeroy1024/Burrow/internal/app"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
)

type workspaceSaveState struct {
	committed, pending []byte
	dirtyAt            time.Time
	checkedAt          time.Time
	dirty              bool
	writing            bool
}

type preferenceSaveState struct {
	dirty   bool
	saving  bool
	dirtyAt time.Time
}

func (p *preferenceSaveState) ready(c *ui.Context) bool {
	if !p.dirty || p.saving {
		return false
	}
	now := c.Now()
	if p.dirtyAt.IsZero() {
		p.dirtyAt = now
	}
	if remaining := 300*time.Millisecond - now.Sub(p.dirtyAt); remaining > 0 {
		c.After(remaining)
		return false
	}
	p.dirty = false
	p.saving = true
	return true
}

func (p *preferenceSaveState) complete(err error) {
	p.saving = false
	if err != nil {
		p.dirty = true
		p.dirtyAt = time.Time{}
	}
}

func (s *Shell) workspaceSnapshot() *workspace.Snapshot {
	result := workspace.Snapshot{
		Version:  2,
		Tabs:     []workspace.SavedTab{},
		FileTabs: []workspace.FileTab{},
		Section:  s.section,
	}
	if s.ssh != nil {
		sshSnap := s.ssh.WorkspaceSnapshotExcluding("")
		result.Version = sshSnap.Version
		result.Tabs = sshSnap.Tabs
		result.ActiveSSH = sshSnap.ActiveSSH
		result.Connections = sshSnap.Connections
	}
	if s.files != nil {
		s.files.AppendWorkspaceSnapshot(&result, "")
	}
	return &result
}

func (s *Shell) publishWorkspaceSnapshot() {
	s.workspaceSave.dirty = true
	ws := s.workspaceSnapshot()
	if ws != nil {
		s.publishWorkspaceSnapshotValue(*ws)
	}
}

func (s *Shell) publishWorkspaceSnapshotValue(ws workspace.Snapshot) {
	s.wsSnapMu.Lock()
	s.wsSnapCached = ws
	s.wsSnapMu.Unlock()
}

func (s *Shell) cachedWorkspaceSnapshot() workspace.Snapshot {
	s.wsSnapMu.Lock()
	defer s.wsSnapMu.Unlock()
	return s.wsSnapCached
}

func (s *Shell) restoreWorkspace() {
	saved := s.savedWorkspace
	if saved == nil && s.core != nil {
		saved = s.core.SavedWorkspace()
		s.savedWorkspace = saved
	}
	if s.prefs().RestoreSessions && saved != nil {
		s.ssh.RestoreWorkspace(*saved)
		s.files.RestoreWorkspace(saved)
		s.section = saved.Section
	}
	s.syncActiveTransferViews(s.files.ActiveViewIDs())
	s.publishWorkspaceSnapshot()
}

func (s *Shell) tickWorkspace(c *ui.Context) {
	state := &s.workspaceSave
	if state.writing || s.core == nil || !s.core.StorageReady() || s.core.LoadErrors().Catalog != nil ||
		s.isCatalogSaving() || s.core.Phase() == coreapp.PhaseQuitting {
		return
	}
	now := c.Now()
	if state.pending == nil && !state.dirty && len(state.committed) > 0 &&
		!state.checkedAt.IsZero() && now.Sub(state.checkedAt) < 250*time.Millisecond {
		return
	}
	saved := s.workspaceSnapshot()
	data, err := json.Marshal(saved)
	if err != nil {
		s.persistenceNotice(locales.Fn("messageUnableToSaveWorkspace"), err)
		return
	}
	if bytes.Equal(data, state.committed) {
		state.pending = nil
		state.dirty = false
		state.checkedAt = now
		return
	}
	if !bytes.Equal(data, state.pending) {
		state.pending = data
		state.dirtyAt = now
	}
	remaining := 300*time.Millisecond - now.Sub(state.dirtyAt)
	if remaining > 0 {
		c.After(remaining)
		return
	}
	state.writing = true
	s.publishWorkspaceSnapshotValue(*saved)
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(s.appCtx()), 10*time.Second)
	s.awaitPersist(s.core.SaveWorkspaceAsync(saveCtx, saved), cancel, func(err error) {
		state.writing = false
		state.pending = nil
		state.checkedAt = time.Time{}
		if err == nil {
			state.committed = data
			state.dirty = false
			s.savedWorkspace = saved
		} else {
			s.persistenceNotice(locales.Fn("messageUnableToSaveWorkspace"), err)
		}
		s.Invalidate()
	})
}

func (s *Shell) tickFilePreferences(c *ui.Context) {
	if !s.filePrefsSave.ready(c) {
		return
	}
	if s.core == nil || !s.core.StorageReady() {
		s.filePrefsSave.complete(nil)
		return
	}
	s.awaitPersist(
		s.core.SaveFilePrefsAsync(s.appCtx()),
		nil,
		func(err error) {
			s.filePrefsSave.complete(err)
			s.persistenceNotice(locales.Fn("messageUnableToSaveFileTransferPreferences2"), err)
			s.Invalidate()
		},
	)
}

func (s *Shell) syncFilePreferences() error {
	if s.files == nil {
		return nil
	}
	return s.core.UpdateFilePrefs(s.files.FilePrefs())
}

func (s *Shell) prepareDesktopState() error {
	errs := s.core.LoadErrors()
	if errs.Catalog == nil {
		s.publishWorkspaceSnapshot()
	}
	// Settings commands have already updated App. Only the live file pane
	// can have an uncommitted layout change during a drag.
	if errs.FilePrefs == nil {
		return s.syncFilePreferences()
	}
	return nil
}

func (s *Shell) persistBeforeClose(done func(error)) {
	if s.core == nil || !s.core.StorageReady() {
		done(nil)
		return
	}
	if err := s.prepareDesktopState(); err != nil {
		done(err)
		return
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(s.appCtx()), 10*time.Second)
	s.awaitPersist(s.core.SaveDesktopStateAsync(saveCtx, nil), cancel, done)
}

func (s *Shell) awaitPersist(ch <-chan error, cancel context.CancelFunc, done func(error)) {
	if ch == nil {
		if cancel != nil {
			cancel()
		}
		if done != nil {
			s.RunOnUI(func() { done(nil) })
		}
		return
	}
	if done == nil && cancel == nil {
		return
	}
	s.workers.Go(func() {
		err := <-ch
		if cancel != nil {
			cancel()
		}
		if done == nil || (s.ctx != nil && s.ctx.Err() != nil) {
			return
		}
		s.RunOnUI(func() {
			if s.ctx != nil && s.ctx.Err() != nil {
				return
			}
			done(err)
		})
	})
}

func (s *Shell) isCatalogSaving() bool {
	return (s.catalog != nil && s.catalog.CatalogSaving()) ||
		(s.gateway != nil && s.gateway.Busy()) ||
		(s.ssh != nil && s.ssh.Busy())
}

func (s *Shell) syncActiveTransferViews(views map[string]bool) {
	s.activeViewsMu.Lock()
	s.activeViews = views
	s.activeViewsMu.Unlock()
}

func (s *Shell) shouldKeepCompletedForView(viewID string) bool {
	if viewID == "" || !s.restoreSessionsFlag.Load() {
		return false
	}
	s.activeViewsMu.RLock()
	open := s.activeViews[viewID]
	s.activeViewsMu.RUnlock()
	return open
}

func (s *Shell) onCoreTransferComplete(task coreapp.TransferTask) {
	if s.files != nil {
		s.files.OnTransferComplete(task)
	}
}

func (s *Shell) persistenceNotice(title func() string, err error) {
	if err == nil {
		return
	}
	s.ShowToast(desktophost.Toast{
		ID:         "database-write-error",
		Tone:       uikit.ToneDanger,
		TitleText:  locales.Deferred(title),
		DetailText: locales.ErrorText(err),
	})
}

func scopeForSection(sec desktophost.Section) coreapp.Scope {
	if sec == desktophost.SectionFiles {
		return coreapp.ScopeFiles
	}
	return coreapp.ScopeSSH
}
