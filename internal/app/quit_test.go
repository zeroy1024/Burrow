package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
	"github.com/zeroy1024/Burrow/internal/infra/store"
)

func TestPrepareQuitCanRetryAfterWorkspaceSaveFailure(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	a := New(Capabilities{DataDir: dir}, DesktopProfile())
	t.Cleanup(func() { _ = a.Close() })
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	a.SetWorkspaceSnapshot(func() workspace.Snapshot {
		return workspace.Snapshot{Version: -1}
	})
	if err := a.PrepareQuit(ctx); err == nil {
		t.Fatal("quit accepted a workspace that could not be saved")
	}
	if !a.BusinessReady() || a.Store() == nil || a.Context().Err() != nil || a.Transfer().Snapshot().Quitting {
		t.Fatal("failed quit left the application unavailable")
	}
	name := filepath.Join(dir, DatabaseFilename)
	if db, err := store.Open(ctx, name); err == nil {
		_ = db.Close()
		t.Fatal("failed quit released the data-directory lock")
	}
	valid := workspace.Snapshot{Version: 2, Section: workspace.SSH}
	a.SetWorkspaceSnapshot(func() workspace.Snapshot { return valid })
	if err := a.PrepareQuit(ctx); err != nil {
		t.Fatalf("retry quit: %v", err)
	}
	db, err := store.Open(ctx, name)
	if err != nil {
		t.Fatalf("reopen after quit: %v", err)
	}
	defer db.Close()
	cat, err := db.ReadCatalog(ctx)
	if err != nil || cat.Workspace == nil {
		t.Fatalf("workspace was not saved after retry: %v", err)
	}
}

func TestShutdownPreservesUnreadableWorkspace(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	name := filepath.Join(dir, DatabaseFilename)
	db, err := store.Open(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	layout := `[]`
	if err := db.SaveWorkspace(ctx, store.Workspace{Layout: []byte(layout)}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	a := New(Capabilities{DataDir: dir, WorkspaceSnapshot: func() workspace.Snapshot {
		return workspace.Snapshot{Version: 2, Section: workspace.SSH}
	}}, DesktopProfile())
	t.Cleanup(func() { _ = a.Close() })
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	if a.WorkspaceLoadErr() == nil {
		t.Fatal("the fixture did not fail to load")
	}
	if err := a.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cat, err := db.ReadCatalog(ctx)
	if err != nil || cat.Workspace == nil || string(cat.Workspace.Layout) != layout {
		t.Fatalf("shutdown overwrote the unreadable workspace: %+v (%v)", cat.Workspace, err)
	}
}

func TestPrepareQuitCanRetryMigrationScheduling(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	a := New(Capabilities{DataDir: dir}, DesktopProfile())
	t.Cleanup(func() { _ = a.Close() })
	if err := a.Boot(ctx); err != nil {
		t.Fatal(err)
	}
	pending := filepath.Join(dir, ".migration-pending")
	if err := os.Mkdir(pending, 0700); err != nil {
		t.Fatal(err)
	}
	stage, err := os.MkdirTemp(dir, ".migration-staging-")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "fixture"), []byte("incoming"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.StageMigration(ctx, stage); err != nil {
		t.Fatal(err)
	}
	if err := a.PrepareQuit(ctx); !errcode.IsCode(err, "migrationScheduleFailed") {
		t.Fatalf("expected scheduling failure, got %v", err)
	}
	if a.Phase() != PhaseMigrating || a.Context().Err() != nil || a.Transfer().Snapshot().Quitting {
		t.Fatal("scheduling failure tore down the running app or left its queue blocked")
	}
	if a.MigrationStage() != stage {
		t.Fatal("scheduling failure lost the staged migration")
	}
	if db, err := store.Open(ctx, filepath.Join(dir, DatabaseFilename)); err == nil {
		_ = db.Close()
		t.Fatal("scheduling failure released the data-directory lock")
	}
	if err := os.Rename(pending, filepath.Join(dir, "other-migration")); err != nil {
		t.Fatal(err)
	}
	if err := a.PrepareQuit(ctx); err != nil {
		t.Fatalf("retry quit with migration: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(pending, "fixture")); err != nil || string(data) != "incoming" {
		t.Fatalf("migration did not publish the staged data: %q (%v)", data, err)
	}
}
