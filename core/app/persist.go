package app

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/core/domain/errcode"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"github.com/zeroy1024/Burrow/core/internal/service/catalog"
	"github.com/zeroy1024/Burrow/core/internal/service/transfer"
)

type persistJob struct {
	ctx        context.Context
	work       func(context.Context) error
	done       chan error
	stopCancel func() bool
	queued     bool
}

// PersistWriter serializes database writes in strict FIFO order on one
// dedicated background goroutine without UI-thread dispatch.
type PersistWriter struct {
	mu      sync.Mutex
	cond    *sync.Cond
	queue   []*persistJob
	closed  bool
	stopped chan struct{}
}

// NewPersistWriter creates and starts a headless FIFO PersistWriter.
func NewPersistWriter() *PersistWriter {
	w := &PersistWriter{
		stopped: make(chan struct{}),
	}
	w.cond = sync.NewCond(&w.mu)
	go w.loop()
	return w
}

func (w *PersistWriter) cancelQueued(target *persistJob) {
	w.mu.Lock()
	if !target.queued {
		w.mu.Unlock()
		return
	}
	target.queued = false
	target.stopCancel = nil
	if idx := slices.Index(w.queue, target); idx >= 0 {
		copy(w.queue[idx:], w.queue[idx+1:])
		w.queue[len(w.queue)-1] = nil
		w.queue = w.queue[:len(w.queue)-1]
		if len(w.queue) == 0 {
			w.queue = nil
		}
	}
	w.mu.Unlock()

	if target.done != nil {
		target.done <- target.ctx.Err()
	}
}

func (w *PersistWriter) loop() {
	defer close(w.stopped)
	for {
		w.mu.Lock()
		for len(w.queue) == 0 && !w.closed {
			w.cond.Wait()
		}
		if len(w.queue) == 0 && w.closed {
			w.mu.Unlock()
			return
		}
		job := w.queue[0]
		w.queue[0] = nil
		w.queue = w.queue[1:]
		if len(w.queue) == 0 {
			w.queue = nil
		}
		job.queued = false
		stopCancel := job.stopCancel
		job.stopCancel = nil
		w.mu.Unlock()

		if stopCancel != nil {
			stopCancel()
		}

		var err error
		if job.work != nil {
			if job.ctx != nil && job.ctx.Err() != nil {
				err = job.ctx.Err()
			} else {
				workCtx := job.ctx
				if workCtx == nil {
					workCtx = context.Background()
				}
				err = job.work(workCtx)
			}
		}
		if job.done != nil {
			job.done <- err
		}
	}
}

// SubmitAsync enqueues fn in strict FIFO order and returns a buffered channel
// receiving its error once executed (or ctx.Err() immediately if ctx cancels
// while the job is still queued).
func (w *PersistWriter) SubmitAsync(ctx context.Context, fn func(context.Context) error) <-chan error {
	if ctx == nil {
		ctx = context.Background()
	}
	done := make(chan error, 1)
	if err := ctx.Err(); err != nil {
		done <- err
		return done
	}

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		done <- ErrPersistWriterClosed
		return done
	}
	job := &persistJob{ctx: ctx, work: fn, done: done, queued: true}
	w.queue = append(w.queue, job)
	if ctx.Done() != nil {
		job.stopCancel = context.AfterFunc(ctx, func() {
			w.cancelQueued(job)
		})
	}
	w.cond.Signal()
	w.mu.Unlock()
	return done
}

// Submit enqueues fn on the FIFO persistence worker and waits for its actual
// completion outcome. If ctx cancels before fn starts, fn is removed from the
// queue and ctx.Err() is returned immediately; once fn starts, Submit waits for
// fn to finish so callers never observe split-brain rollback or race with cleanup.
func (w *PersistWriter) Submit(ctx context.Context, fn func(context.Context) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return <-w.SubmitAsync(ctx, fn)
}

// Flush inserts a FIFO barrier and returns once every previously submitted
// write has completed, or when ctx expires.
func (w *PersistWriter) Flush(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	done := make(chan error, 1)

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		select {
		case <-w.stopped:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	job := &persistJob{ctx: ctx, done: done, queued: true}
	w.queue = append(w.queue, job)
	if ctx.Done() != nil {
		job.stopCancel = context.AfterFunc(ctx, func() {
			w.cancelQueued(job)
		})
	}
	w.cond.Signal()
	w.mu.Unlock()

	return <-done
}

// Close stops accepting new writes, drains all already-queued writes in FIFO
// order, and waits for the worker goroutine to exit. Close is idempotent.
func (w *PersistWriter) Close() {
	w.mu.Lock()
	if !w.closed {
		w.closed = true
		w.cond.Broadcast()
	}
	w.mu.Unlock()
	<-w.stopped
}

func errChan(err error) <-chan error {
	ch := make(chan error, 1)
	ch <- err
	return ch
}

func waitPersistResult(_ context.Context, ch <-chan error) error {
	return <-ch
}

// SaveCatalogWithWorkspaceAsync validates and encodes the current catalog,
// optional workspace snapshot, and optional encrypted vault changes, then
// enqueues the SQLite commit in strict FIFO order on PersistWriter.
func (a *App) SaveCatalogWithWorkspaceAsync(ctx context.Context, ws *workspace.Snapshot, vaultChanges *store.VaultChanges) <-chan error {
	return a.saveCatalogAsync(ctx, a.catalog, ws, vaultChanges, nil)
}

func (a *App) saveCatalogAsync(ctx context.Context, source *catalog.Service, ws *workspace.Snapshot, vaultChanges *store.VaultChanges, order []SourcePlacement) <-chan error {
	if ctx == nil {
		ctx = context.Background()
	}
	db := a.Store()
	if db == nil {
		return errChan(ErrNotBooted)
	}
	cat, err := source.EncodeStoreCatalog()
	if err != nil {
		return errChan(err)
	}
	cat.VaultChanges = vaultChanges
	cat.SourceOrder = slices.Clone(order)

	if a.WorkspaceLoadErr() != nil {
		ws = nil
	} else if ws == nil {
		ws = a.captureWorkspaceSnapshot()
	}
	var savedWS *workspace.Snapshot
	if ws != nil {
		keyIDs := make(map[string]bool, len(cat.Keys))
		for _, k := range cat.Keys {
			keyIDs[k.ID] = true
		}
		if err := ws.Validate(keyIDs); err != nil {
			return errChan(err)
		}
		encodedWS, err := EncodeWorkspace(ws)
		if err != nil {
			return errChan(err)
		}
		cat.Workspace = &encodedWS
		savedWS = cloneWorkspaceSnapshot(ws)
	}

	return a.writer.SubmitAsync(ctx, func(wctx context.Context) error {
		if err := db.SaveCatalog(wctx, cat); err != nil {
			return err
		}
		if savedWS != nil {
			a.stateMu.Lock()
			a.savedWorkspace = savedWS
			a.stateMu.Unlock()
		}
		return nil
	})
}

// SaveCatalogWithWorkspace encodes the current catalog, optional workspace
// snapshot (falling back to Capabilities.WorkspaceSnapshot when ws is nil),
// and optional encrypted vault changes, then commits them atomically via
// PersistWriter -> store.SaveCatalog.
func (a *App) SaveCatalogWithWorkspace(ctx context.Context, ws *workspace.Snapshot, vaultChanges *store.VaultChanges) error {
	return waitPersistResult(ctx, a.SaveCatalogWithWorkspaceAsync(ctx, ws, vaultChanges))
}

// SaveTransfersWithMCP validates and encodes payload via EncodeTransfers,
// derives store.MCPTask rows from payload.MCPTasks, and commits them atomically
// via PersistWriter -> store.SaveTransfersWithMCP.
func (a *App) SaveTransfersWithMCP(ctx context.Context, payload transfer.PersistPayload) error {
	if ctx == nil {
		ctx = context.Background()
	}
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}
	if payload.Snapshot == nil {
		return errors.New("transfer snapshot is nil")
	}
	if err := payload.Snapshot.Validate(); err != nil {
		return err
	}
	encoded, err := EncodeTransfers(payload.Snapshot)
	if err != nil {
		return err
	}
	for i := range encoded.Tasks {
		encoded.Tasks[i].PreserveManifest = payload.PreserveManifest[encoded.Tasks[i].ID]
	}
	now := time.Now().UTC()
	owners := make([]store.MCPTask, 0, len(payload.MCPTasks))
	for _, task := range payload.MCPTasks {
		owners = append(owners, encodeMCPTaskRow(task, now))
	}
	var finalized []store.MCPTaskFinalization
	for _, task := range payload.MCPFinalized {
		finalized = append(finalized, store.MCPTaskFinalization{
			Task: encodeMCPTaskRow(task, task.MCPFinalizedAt), CleanupOnly: task.MCPCleanupOnly,
		})
	}
	return a.writer.Submit(ctx, func(wctx context.Context) error {
		return db.SaveTransfersWithMCP(wctx, encoded, owners, finalized...)
	})
}

func (a *App) persistTransferPayload(ctx context.Context, payload transfer.PersistPayload) error {
	if a.Store() == nil {
		return nil
	}
	return a.SaveTransfersWithMCP(ctx, payload)
}

func (a *App) saveTransferManifest(ctx context.Context, update transfer.ManifestUpdate) error {
	db := a.Store()
	if db == nil {
		return nil
	}
	return db.SaveManifest(ctx, update.TaskID, store.Manifest{
		Root:       update.Root,
		Temporary:  update.Temporary,
		Total:      update.Total,
		Done:       update.Done,
		SourcePath: update.SourcePath,
		TargetPath: update.TargetPath,
		EntryName:  update.EntryName,
	})
}

func (a *App) saveTransferCheckpoint(ctx context.Context, update transfer.CheckpointUpdate) error {
	db := a.Store()
	if db == nil {
		return nil
	}
	return db.SaveTransferCheckpoint(ctx, update.TaskID, update.Source, update.Node, update.Header)
}

func (a *App) saveMCPTransferProgress(ctx context.Context, taskID int, transferred, total int64) error {
	db := a.Store()
	if db == nil {
		return nil
	}
	return db.MCPProgress(ctx, taskID, max(transferred, 0), max(total, 0))
}

// RecordMCPTransferNode records per-file MCP transfer audit events through
// PersistWriter so active MCP operations and post-close draining transfers
// share one durable persistence path ordered before database close on shutdown.
func (a *App) RecordMCPTransferNode(ctx context.Context, task transfer.TaskSnapshot, node *transfer.Node, result error) error {
	if node == nil {
		return nil
	}
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}
	if ctx == nil {
		ctx = context.Background()
	}
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	now := time.Now().UTC()
	if node.Skipped {
		sourceSide := "local"
		if task.SourceRemote {
			sourceSide = "remote"
		}
		events := []store.MCPFileEvent{
			{OperationID: task.MCPOperationID, Path: node.MCPPath, Side: node.MCPSide, Action: node.MCPAction, Status: "skipped", At: now},
			{OperationID: task.MCPOperationID, Path: node.Source, Side: sourceSide, Action: "read", Status: "skipped", At: now},
		}
		return a.writer.Submit(auditCtx, func(wctx context.Context) error {
			return db.MCPAddFiles(wctx, events)
		})
	}
	event := store.MCPFileEvent{
		OperationID: task.MCPOperationID,
		Path:        node.MCPPath,
		Side:        node.MCPSide,
		Action:      node.MCPAction,
		Bytes:       max(node.Entry.Size, 0),
		At:          now,
		Status:      "completed",
	}
	if result != nil {
		event.Status, event.Error = "failed", result.Error()
		var coded interface{ MCPFailureCode() string }
		if errors.As(result, &coded) && coded.MCPFailureCode() == "intercepted" {
			event.Status = "intercepted"
		}
	}
	return a.writer.Submit(auditCtx, func(wctx context.Context) error {
		return db.MCPAddFile(wctx, event)
	})
}

func encodeMCPTaskRow(task transfer.TaskSnapshot, now time.Time) store.MCPTask {
	state := map[transfer.State]string{
		transfer.Queued:  "queued",
		transfer.Running: "running",
		transfer.Paused:  "paused",
		transfer.Done:    "completed",
		transfer.Failed:  "failed",
	}[task.State]
	if task.State == transfer.Failed && task.MCPOutcome != "" {
		state = task.MCPOutcome
	}
	if task.RemoveRequested {
		state = "cancelled"
		if task.MCPFinalizedAt.IsZero() && (task.Active || task.CleanupPending) {
			state = "cancel_requested"
		}
	}
	if task.MCPCleanupOnly {
		state = "cleanup_pending"
		if task.Active {
			state = "cleaning"
		} else if !task.HasTemporary {
			state = "completed"
		}
	}
	message := task.ErrorText.String()
	if task.MCPCleanupOnly && state == "completed" {
		message = ""
	}
	done := max(task.Transferred, 0)
	total := max(task.Total, done)
	return store.MCPTask{
		ID:           task.ID,
		OperationID:  task.MCPOperationID,
		KeyID:        task.MCPKeyID,
		ConnectionID: task.MCPConnectionID,
		State:        state,
		Error:        message,
		Done:         done,
		Total:        total,
		CreatedAt:    task.MCPCreatedAt,
		UpdatedAt:    now,
	}
}

// SaveWorkspaceAsync validates and encodes ws, then enqueues the SQLite write
// in strict FIFO order on PersistWriter.
func (a *App) SaveWorkspaceAsync(ctx context.Context, ws *workspace.Snapshot) <-chan error {
	if ctx == nil {
		ctx = context.Background()
	}
	db := a.Store()
	if db == nil {
		return errChan(ErrNotBooted)
	}
	if a.WorkspaceLoadErr() != nil {
		return errChan(a.WorkspaceLoadErr())
	}
	if ws == nil {
		ws = a.captureWorkspaceSnapshot()
	}
	if ws == nil {
		return errChan(nil)
	}
	snap := a.catalog.Snapshot()
	keyIDs := make(map[string]bool, len(snap.Keys))
	for _, k := range snap.Keys {
		keyIDs[k.ID] = true
	}
	if err := ws.Validate(keyIDs); err != nil {
		return errChan(err)
	}
	encoded, err := EncodeWorkspace(ws)
	if err != nil {
		return errChan(err)
	}
	savedWS := cloneWorkspaceSnapshot(ws)
	return a.writer.SubmitAsync(ctx, func(wctx context.Context) error {
		if err := db.SaveWorkspace(wctx, encoded); err != nil {
			return err
		}
		a.stateMu.Lock()
		a.savedWorkspace = savedWS
		a.stateMu.Unlock()
		return nil
	})
}

// SaveWorkspace validates and encodes ws (falling back to
// Capabilities.WorkspaceSnapshot when ws is nil) and writes it via
// PersistWriter -> store.SaveWorkspace.
func (a *App) SaveWorkspace(ctx context.Context, ws *workspace.Snapshot) error {
	return waitPersistResult(ctx, a.SaveWorkspaceAsync(ctx, ws))
}

// SaveDesktopStateAsync validates and encodes the workspace snapshot together
// with preferences and file preferences, then enqueues the atomic SQLite write
// in strict FIFO order on PersistWriter.
func (a *App) SaveDesktopStateAsync(ctx context.Context, ws *workspace.Snapshot) <-chan error {
	return a.saveDesktopStateAsync(ctx, ws, true)
}

func (a *App) saveDesktopStateAsync(ctx context.Context, ws *workspace.Snapshot, captureWorkspace bool) <-chan error {
	if ctx == nil {
		ctx = context.Background()
	}
	db := a.Store()
	if db == nil {
		return errChan(ErrNotBooted)
	}
	if a.WorkspaceLoadErr() != nil {
		ws = nil
	} else if ws == nil && captureWorkspace {
		ws = a.captureWorkspaceSnapshot()
	}

	var encodedWS *store.Workspace
	var savedWS *workspace.Snapshot
	if ws != nil {
		snap := a.catalog.Snapshot()
		keyIDs := make(map[string]bool, len(snap.Keys))
		for _, k := range snap.Keys {
			keyIDs[k.ID] = true
		}
		if err := ws.Validate(keyIDs); err != nil {
			return errChan(err)
		}
		encoded, err := EncodeWorkspace(ws)
		if err != nil {
			return errChan(err)
		}
		encodedWS = &encoded
		savedWS = cloneWorkspaceSnapshot(ws)
	}

	return a.writer.SubmitAsync(ctx, func(wctx context.Context) error {
		settings := map[string][]byte{}
		if prefsData, err := a.catalog.EncodePreferences(); err == nil {
			settings["preferences"] = prefsData
		} else if !errcode.IsCode(err, "messageTheOriginalSettingsCouldNotBeReadOverwritingBlocked") {
			return err
		}
		if filePrefsData, err := a.catalog.EncodeFilePrefs(); err == nil {
			settings["files"] = filePrefsData
		} else if !errcode.IsCode(err, "messageTheOriginalConfigurationCouldNotBeReadOverwritingBlocked") {
			return err
		}
		if encodedWS == nil && len(settings) == 0 {
			return nil
		}
		if err := db.SaveDesktopState(wctx, encodedWS, settings); err != nil {
			return err
		}
		if savedWS != nil {
			a.stateMu.Lock()
			a.savedWorkspace = savedWS
			a.stateMu.Unlock()
		}
		return nil
	})
}

// SaveDesktopState atomically saves the workspace snapshot (using
// Capabilities.WorkspaceSnapshot when ws is nil) together with preferences and
// file preferences via PersistWriter -> store.SaveDesktopState. Sections with
// initial load errors are skipped rather than overwriting unreadable data.
func (a *App) SaveDesktopState(ctx context.Context, ws *workspace.Snapshot) error {
	return waitPersistResult(ctx, a.SaveDesktopStateAsync(ctx, ws))
}

// SaveSettingAsync enqueues a settings key/value update in strict FIFO order on
// PersistWriter.
func (a *App) SaveSettingAsync(ctx context.Context, key string, value []byte) <-chan error {
	if ctx == nil {
		ctx = context.Background()
	}
	db := a.Store()
	if db == nil {
		return errChan(ErrNotBooted)
	}
	data := slices.Clone(value)
	return a.writer.SubmitAsync(ctx, func(wctx context.Context) error {
		return db.SaveSetting(wctx, key, data)
	})
}

// SaveSetting serializes a settings key/value update on PersistWriter.
func (a *App) SaveSetting(ctx context.Context, key string, value []byte) error {
	return waitPersistResult(ctx, a.SaveSettingAsync(ctx, key, value))
}

// SaveTheme serializes an imported terminal color scheme write on PersistWriter.
func (a *App) SaveTheme(ctx context.Context, theme store.Theme) error {
	if ctx == nil {
		ctx = context.Background()
	}
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}
	theme.Source = slices.Clone(theme.Source)
	return a.writer.Submit(ctx, func(wctx context.Context) error {
		return db.SaveTheme(wctx, theme)
	})
}

// DeleteThemeAsync enqueues deletion of an imported terminal color scheme in
// strict FIFO order on PersistWriter.
func (a *App) DeleteThemeAsync(ctx context.Context, name string) <-chan error {
	if ctx == nil {
		ctx = context.Background()
	}
	db := a.Store()
	if db == nil {
		return errChan(ErrNotBooted)
	}
	return a.writer.SubmitAsync(ctx, func(wctx context.Context) error {
		return db.DeleteTheme(wctx, name)
	})
}

// DeleteTheme serializes deletion of an imported terminal color scheme on
// PersistWriter.
func (a *App) DeleteTheme(ctx context.Context, name string) error {
	return waitPersistResult(ctx, a.DeleteThemeAsync(ctx, name))
}

// ValidateDatabase validates an incoming or standby SQLite store completely in
// memory without mutating any running service or global theme registry. It
// checks the catalog and workspace, transfer snapshots and their durable MCP
// ownership, and any optional MCP validators.
func ValidateDatabase(
	ctx context.Context,
	db *store.Store,
	opts catalog.Options,
	validateMCP ...func(context.Context, *store.Store) error,
) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if db == nil {
		return errors.New("database store is nil")
	}

	_, err := catalog.ValidateMigrationStore(ctx, db, catalog.ValidationOptions{
		SupportedLocales: opts.SupportedLocales,
		ValidateWorkspace: func(ws *store.Workspace, keyIDs map[string]bool) error {
			decoded, err := DecodeWorkspace(*ws)
			if err != nil {
				return err
			}
			return decoded.Validate(keyIDs)
		},
	})
	if err != nil {
		return err
	}

	rawTransfers, err := db.ReadTransfers(ctx)
	if err != nil {
		return errcode.Wrap("migrationTransferHistoryInvalid", err)
	}
	decodedTransfers, err := DecodeTransfers(rawTransfers)
	if err != nil {
		return errcode.Wrap("migrationTransferHistoryInvalid", err)
	}
	if err := decodedTransfers.Validate(); err != nil {
		return errcode.Wrap("migrationTransferHistoryInvalid", err)
	}
	for _, task := range decodedTransfers.Tasks {
		if task.MCP == nil {
			continue
		}
		if _, err := verifyMCPTransferOwner(ctx, db, store.MCPTask{
			ID: task.ID, KeyID: task.MCP.KeyID,
			OperationID: task.MCP.OperationID, ConnectionID: task.MCP.ConnectionID,
		}); err != nil {
			return errcode.Wrap("migrationTransferHistoryInvalid", err)
		}
	}

	for _, fn := range validateMCP {
		if fn != nil {
			if err := fn(ctx, db); err != nil {
				return err
			}
		}
	}
	return nil
}

func verifyMCPTransferOwner(ctx context.Context, db *store.Store, task store.MCPTask) (string, error) {
	owner, err := db.MCPTask(ctx, task.ID)
	if err != nil {
		return "", err
	}
	if owner.KeyID != task.KeyID || owner.OperationID != task.OperationID || owner.ConnectionID != task.ConnectionID {
		return "", errcode.New("messageMcpTransferOwnershipDoesNotMatchTheQueue")
	}
	return owner.State, nil
}
