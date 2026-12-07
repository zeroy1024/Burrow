package app

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/persistence"
	"github.com/zeroy1024/Burrow/internal/service/catalog"
	"github.com/zeroy1024/Burrow/internal/service/transfer"
	"github.com/zeroy1024/Burrow/internal/store"
	coretransfer "github.com/zeroy1024/Burrow/internal/transfer"
	"github.com/zeroy1024/Burrow/internal/workspace"
)

type persistJob struct {
	ctx  context.Context
	work func(context.Context) error
	done chan error
}

// PersistWriter serializes database writes in strict FIFO order on one
// dedicated background goroutine without UI-thread dispatch.
type PersistWriter struct {
	mu      sync.Mutex
	cond    *sync.Cond
	queue   []persistJob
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
		w.queue[0] = persistJob{}
		w.queue = w.queue[1:]
		if len(w.queue) == 0 {
			w.queue = nil
		}
		w.mu.Unlock()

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
// receiving its error once executed.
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
	w.queue = append(w.queue, persistJob{ctx: ctx, work: fn, done: done})
	w.cond.Signal()
	w.mu.Unlock()
	return done
}

// Submit enqueues fn on the FIFO persistence worker and waits for its result
// or ctx cancellation.
func (w *PersistWriter) Submit(ctx context.Context, fn func(context.Context) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	done := w.SubmitAsync(ctx, fn)
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Flush inserts a FIFO barrier and returns once every previously submitted
// write has completed, or when ctx expires.
func (w *PersistWriter) Flush(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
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
	w.queue = append(w.queue, persistJob{done: done})
	w.cond.Signal()
	w.mu.Unlock()

	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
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

// SaveCatalogWithWorkspace encodes the current catalog, optional workspace
// snapshot (falling back to Capabilities.WorkspaceSnapshot when ws is nil),
// and optional encrypted vault changes, then commits them atomically via
// PersistWriter -> store.SaveCatalog.
func (a *App) SaveCatalogWithWorkspace(ctx context.Context, ws *workspace.Snapshot, vaultChanges *store.VaultChanges) error {
	if ctx == nil {
		ctx = context.Background()
	}
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}
	cat, err := a.catalog.EncodeStoreCatalog()
	if err != nil {
		return err
	}
	cat.VaultChanges = vaultChanges

	if ws == nil {
		ws = a.captureWorkspaceSnapshot()
	}
	if ws != nil {
		keyIDs := make(map[string]bool, len(cat.Keys))
		for _, k := range cat.Keys {
			keyIDs[k.ID] = true
		}
		if err := ws.Validate(keyIDs); err != nil {
			return err
		}
		encodedWS, err := persistence.EncodeWorkspace(ws)
		if err != nil {
			return err
		}
		cat.Workspace = &encodedWS
	}

	if err := a.writer.Submit(ctx, func(wctx context.Context) error {
		return db.SaveCatalog(wctx, cat)
	}); err != nil {
		return err
	}
	if ws != nil {
		a.stateMu.Lock()
		a.savedWorkspace = cloneWorkspaceSnapshot(ws)
		a.stateMu.Unlock()
	}
	return nil
}

// SaveTransfersWithMCP validates and encodes payload via persistence.EncodeTransfers,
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
	encoded, err := persistence.EncodeTransfers(payload.Snapshot)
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
	return a.writer.Submit(ctx, func(wctx context.Context) error {
		return db.SaveTransfersWithMCP(wctx, encoded, owners)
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

func encodeMCPTaskRow(task transfer.TaskSnapshot, now time.Time) store.MCPTask {
	state := map[coretransfer.State]string{
		coretransfer.Queued:  "queued",
		coretransfer.Running: "running",
		coretransfer.Paused:  "paused",
		coretransfer.Done:    "completed",
		coretransfer.Failed:  "failed",
	}[task.State]
	if task.State == coretransfer.Failed && task.MCPOutcome != "" {
		state = task.MCPOutcome
	}
	if task.RemoveRequested {
		state = "cancelled"
		if task.Active {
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

// SaveDesktopState atomically saves the workspace snapshot (using
// Capabilities.WorkspaceSnapshot when ws is nil) together with preferences and
// file preferences via PersistWriter -> store.SaveDesktopState. Sections with
// initial load errors are skipped rather than overwriting unreadable data.
func (a *App) SaveDesktopState(ctx context.Context, ws *workspace.Snapshot) error {
	if ctx == nil {
		ctx = context.Background()
	}
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}
	if ws == nil {
		ws = a.captureWorkspaceSnapshot()
	}

	var encodedWS *store.Workspace
	if ws != nil {
		snap := a.catalog.Snapshot()
		keyIDs := make(map[string]bool, len(snap.Keys))
		for _, k := range snap.Keys {
			keyIDs[k.ID] = true
		}
		if err := ws.Validate(keyIDs); err != nil {
			return err
		}
		encoded, err := persistence.EncodeWorkspace(ws)
		if err != nil {
			return err
		}
		encodedWS = &encoded
	}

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

	if err := a.writer.Submit(ctx, func(wctx context.Context) error {
		return db.SaveDesktopState(wctx, encodedWS, settings)
	}); err != nil {
		return err
	}
	if ws != nil {
		a.stateMu.Lock()
		a.savedWorkspace = cloneWorkspaceSnapshot(ws)
		a.stateMu.Unlock()
	}
	return nil
}

// SaveSetting serializes a settings key/value update on PersistWriter.
func (a *App) SaveSetting(ctx context.Context, key string, value []byte) error {
	if ctx == nil {
		ctx = context.Background()
	}
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}
	data := slices.Clone(value)
	return a.writer.Submit(ctx, func(wctx context.Context) error {
		return db.SaveSetting(wctx, key, data)
	})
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

// DeleteTheme serializes deletion of an imported terminal color scheme on
// PersistWriter.
func (a *App) DeleteTheme(ctx context.Context, name string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	db := a.Store()
	if db == nil {
		return ErrNotBooted
	}
	return a.writer.Submit(ctx, func(wctx context.Context) error {
		return db.DeleteTheme(wctx, name)
	})
}

// ValidateDatabase validates an incoming or standby SQLite store completely in
// memory without mutating any running service or global theme registry. It
// composes catalog.ValidateMigrationStore (including workspace validation),
// persistence.DecodeTransfers + transfer.Snapshot.Validate, and any optional
// MCP validators.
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
			decoded, err := persistence.DecodeWorkspace(*ws)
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
	decodedTransfers, err := persistence.DecodeTransfers(rawTransfers)
	if err != nil {
		return errcode.Wrap("migrationTransferHistoryInvalid", err)
	}
	if err := decodedTransfers.Validate(); err != nil {
		return errcode.Wrap("migrationTransferHistoryInvalid", err)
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
