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
	"github.com/zeroy1024/Burrow/internal/infra/store"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
	svcconn "github.com/zeroy1024/Burrow/internal/service/conn"
	svctransfer "github.com/zeroy1024/Burrow/internal/service/transfer"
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
	s.wsSnapValid = true
	s.wsSnapMu.Unlock()
}

func (s *Shell) cachedWorkspaceSnapshot() workspace.Snapshot {
	s.wsSnapMu.Lock()
	defer s.wsSnapMu.Unlock()
	if !s.wsSnapValid {
		return workspace.Snapshot{
			Version:  2,
			Tabs:     []workspace.SavedTab{},
			FileTabs: []workspace.FileTab{},
		}
	}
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
	if state.writing || s.core == nil || s.core.Store() == nil || s.core.Catalog().LoadErrors().Catalog != nil ||
		s.isCatalogSaving() || s.lifecyclePhase() == coreapp.PhaseQuitting {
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
	data, err := s.filePreferencesData()
	if err != nil {
		s.filePrefsSave.complete(nil)
		s.persistenceNotice(locales.Fn("messageUnableToSaveFileTransferPreferences2"), err)
		return
	}
	if s.core == nil || s.core.Store() == nil || len(data) == 0 {
		s.filePrefsSave.complete(nil)
		return
	}
	s.awaitPersist(
		s.core.SaveSettingAsync(s.appCtx(), "files", data),
		nil,
		func(err error) {
			s.filePrefsSave.complete(err)
			s.persistenceNotice(locales.Fn("messageUnableToSaveFileTransferPreferences2"), err)
			s.Invalidate()
		},
	)
}

func (s *Shell) filePreferencesData() ([]byte, error) {
	if s.core == nil || s.core.Store() == nil {
		return nil, nil
	}
	if s.files != nil {
		if err := s.core.Catalog().UpdateFilePrefs(s.files.FilePrefs()); err != nil {
			return nil, err
		}
	}
	return s.core.Catalog().EncodeFilePrefs()
}

func (s *Shell) persistBeforeClose(done func(error)) {
	if s.core == nil || s.core.Store() == nil {
		done(nil)
		return
	}
	errs := s.core.Catalog().LoadErrors()
	var ws *workspace.Snapshot
	if errs.Catalog == nil {
		ws = s.workspaceSnapshot()
		s.publishWorkspaceSnapshotValue(*ws)
	}
	if errs.Preferences == nil && s.settings != nil {
		if _, err := s.settings.PreferencesData(); err != nil {
			done(err)
			return
		}
	}
	if errs.FilePrefs == nil {
		if _, err := s.filePreferencesData(); err != nil {
			done(err)
			return
		}
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(s.appCtx()), 10*time.Second)
	s.awaitPersist(s.core.SaveDesktopStateAsync(saveCtx, ws), cancel, done)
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
	return s.catalogSaving ||
		(s.catalog != nil && s.catalog.CatalogSaving()) ||
		(s.gateway != nil && s.gateway.Busy()) ||
		(s.ssh != nil && s.ssh.Busy())
}

// saveCatalogForView commits catalog state + latest cached workspace snapshot +
// optional vault changes synchronously through core.App's serial PersistWriter.
func (s *Shell) saveCatalogForView(ctx context.Context, vaultChanges *store.VaultChanges) error {
	if s.core == nil || s.core.Store() == nil {
		return nil
	}
	return s.core.SaveCatalogWithWorkspace(ctx, nil, vaultChanges)
}

func (s *Shell) saveCatalogForSSH(ctx context.Context) error {
	return s.saveCatalogForView(ctx, nil)
}

func (s *Shell) savePreferencesForView(ctx context.Context) error {
	if s.core == nil || s.core.Store() == nil {
		return nil
	}
	data, err := s.core.Catalog().EncodePreferences()
	if err != nil {
		return err
	}
	return s.core.SaveSetting(ctx, "preferences", data)
}

func (s *Shell) deleteSite(ctx context.Context, hostID string) error {
	if s.core == nil {
		return nil
	}
	return s.core.DeleteSite(ctx, hostID)
}

// whenCatalogIdle serializes UI-thread catalog mutations so concurrent moves
// never interleave checkpoints.
func (s *Shell) whenCatalogIdle(fn func()) {
	if !s.catalogSaving {
		fn()
		return
	}
	s.catalogReady = append(s.catalogReady, func() {
		s.whenCatalogIdle(fn)
	})
}

func (s *Shell) queueCatalogMoveAsync(change func() error, done func(error)) {
	s.whenCatalogIdle(func() {
		s.commitCatalogMoveAsync(change, done)
	})
}

func (s *Shell) commitCatalogMoveAsync(change func() error, done func(error)) {
	if s.core == nil {
		if done != nil {
			done(nil)
		}
		return
	}
	svc := s.core.Catalog()
	cp := svc.Checkpoint()
	if err := change(); err != nil {
		svc.Restore(cp)
		if done != nil {
			done(err)
		}
		return
	}
	if s.core.Store() == nil {
		if done != nil {
			done(nil)
		}
		return
	}
	ws := s.workspaceSnapshot()
	s.publishWorkspaceSnapshotValue(*ws)
	s.catalogSaving = true
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(s.appCtx()), 10*time.Second)
	s.awaitPersist(s.core.SaveCatalogWithWorkspaceAsync(saveCtx, ws, nil), cancel, func(err error) {
		s.catalogSaving = false
		if err != nil {
			svc.Restore(cp)
		}
		if done != nil {
			done(err)
		}
		ready := s.catalogReady
		s.catalogReady = nil
		for _, next := range ready {
			next()
		}
	})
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

func (s *Shell) transferNeedsPassword(spec svctransfer.SessionSpec) bool {
	ep := spec.Endpoint
	if ep.Protocol != "ftp" && ep.Protocol != "ftps" {
		return false
	}
	if ep.Auth == "anonymous" || ep.PasswordSaved {
		return false
	}
	if s.core == nil {
		return true
	}
	groupID := spec.ConnectionID
	if groupID == "" {
		groupID = spec.RestoreID
	}
	return !s.core.Conn().HasCachedFTPPassword(svcconn.ScopeTerminal, svcconn.EndpointSpec{
		ProfileID: spec.ProfileID,
		GroupID:   groupID,
		Endpoint:  ep,
	})
}

func (s *Shell) onCoreTransferComplete(task svctransfer.TaskSnapshot) {
	if s.files != nil {
		s.files.OnTransferComplete(task)
	}
}

func (s *Shell) resolveTransferConflict(ctx context.Context, req svctransfer.ConflictRequest) (svctransfer.ConflictDecision, error) {
	if s.files == nil {
		return svctransfer.ConflictDecision{Action: svctransfer.ConflictCancel}, svctransfer.ErrConflictCanceled
	}
	return s.files.ResolveConflict(ctx, req)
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

func scopeForSection(sec desktophost.Section) svccatalog.Scope {
	if sec == desktophost.SectionFiles {
		return svccatalog.ScopeFiles
	}
	return svccatalog.ScopeSSH
}
