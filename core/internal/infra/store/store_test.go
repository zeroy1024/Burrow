package store

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "burrow.db")
	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func TestTransferCheckpointPreservesPublishedMCPOutcome(t *testing.T) {
	ctx := t.Context()
	db, _ := openTestStore(t)
	now := time.Now().UTC()
	op := MCPOperation{
		ID: "transfer", KeyID: "key", ConnectionID: "connection",
		Action: "files_upload", Status: "running", StartedAt: now,
	}
	if err := db.MCPBegin(ctx, op, nil); err != nil {
		t.Fatal(err)
	}
	running := MCPTask{
		ID: 1, OperationID: op.ID, KeyID: op.KeyID, ConnectionID: op.ConnectionID,
		State: "running", Total: 3, CreatedAt: now, UpdatedAt: now,
	}
	queue := Transfers{
		NextID: 1, NextBatchID: 1,
		Batches:  []TransferBatch{{ID: 1}},
		Sessions: []TransferValue{{ID: 1, Value: []byte(`{}`)}},
		Tasks:    []TransferTask{{ID: 1, BatchID: 1, SessionID: 1, Value: []byte(`{}`)}},
	}
	if err := db.SaveTransfersWithMCP(ctx, queue, []MCPTask{running}); err != nil {
		t.Fatal(err)
	}
	completed := running
	completed.State, completed.Done, completed.UpdatedAt = "completed", 3, now.Add(time.Second)
	if err := db.MCPSaveTask(ctx, completed); err != nil {
		t.Fatal(err)
	}
	// An older queue snapshot can be encoded with a later write timestamp.
	running.UpdatedAt = now.Add(2 * time.Second)
	if err := db.SaveTransfersWithMCP(ctx, queue, []MCPTask{running}); err != nil {
		t.Fatal(err)
	}
	actual, err := db.MCPTask(ctx, running.ID)
	if err != nil {
		t.Fatal(err)
	}
	if actual.State != completed.State || actual.Done != completed.Done || !actual.UpdatedAt.Equal(completed.UpdatedAt) {
		t.Fatalf("late checkpoint reset the published outcome: %+v", actual)
	}
	// If persisting the audit fails, the same transaction must preserve the queue.
	if _, err := db.db.Exec("CREATE TRIGGER block_mcp_completion BEFORE UPDATE OF status ON mcp_operations BEGIN SELECT RAISE(ABORT, 'fixture write failure'); END"); err != nil {
		t.Fatal(err)
	}
	empty := Transfers{NextID: 1, NextBatchID: 1}
	if err := db.SaveTransfersWithMCP(ctx, empty, nil, MCPTaskFinalization{Task: completed}); err == nil {
		t.Fatal("expected audit write failure")
	}
	preserved, err := db.ReadTransfers(ctx)
	if err != nil || len(preserved.Tasks) != 1 {
		t.Fatalf("lost the recovery row: %+v, %v", preserved.Tasks, err)
	}
	if _, err := db.db.Exec("DROP TRIGGER block_mcp_completion"); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveTransfersWithMCP(ctx, empty, nil, MCPTaskFinalization{Task: completed}); err != nil {
		t.Fatal(err)
	}
	if err := db.MCPInterrupt(ctx); err != nil {
		t.Fatal(err)
	}
	final, err := db.MCPOperation(ctx, op.ID)
	if err != nil || final.Status != "completed" || !final.FinishedAt.Equal(completed.UpdatedAt) {
		t.Fatalf("completion did not survive recovery: %+v, %v", final, err)
	}
	if restored, err := db.ReadTransfers(ctx); err != nil || len(restored.Tasks) != 0 {
		t.Fatalf("completed queue entry survived: %+v, %v", restored.Tasks, err)
	}
}

func TestMCPRecordPromptCannotReopenFinishedOperation(t *testing.T) {
	ctx := t.Context()
	db, _ := openTestStore(t)
	now := time.Now()
	op := MCPOperation{ID: "command", Status: "running", StartedAt: now, Action: "ssh_exec"}
	if err := db.MCPBegin(ctx, op, nil); err != nil {
		t.Fatal(err)
	}
	event := MCPEvent{Stage: "waiting_user", At: now, Detail: "waiting"}
	if err := db.MCPRecordPrompt(ctx, op.ID, 0, event); err != nil {
		t.Fatal(err)
	}
	op, err := db.MCPOperation(ctx, op.ID)
	if err != nil || op.Status != "waiting_user" || len(op.Timeline) != 1 {
		t.Fatalf("pending prompt not recorded: %+v, %v", op, err)
	}
	op.Status, op.FinishedAt, op.Result = "completed", now.Add(time.Second), []byte(`{"exit_code":0}`)
	if err := db.MCPFinish(ctx, op); err != nil {
		t.Fatal(err)
	}
	event.Stage = "running"
	if err := db.MCPRecordPrompt(ctx, op.ID, 0, event); err != nil {
		t.Fatal(err)
	}
	actual, err := db.MCPOperation(ctx, op.ID)
	if err != nil || actual.Status != "completed" || !actual.FinishedAt.Equal(op.FinishedAt) ||
		len(actual.Timeline) != 1 || !bytes.Equal(actual.Result, op.Result) {
		t.Fatalf("late prompt replaced a command result: %+v, %v", actual, err)
	}
}

func testSSHKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestOpenMigrationsAndSingleInstanceLock(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v1.db")
	raw, err := sql.Open("sqlite", sqliteURI(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(t.Context(), schema); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("upgrade v1 -> v6 failed: %v", err)
	}
	var version, appID int
	if err := s.db.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(t.Context(), "PRAGMA application_id").Scan(&appID); err != nil {
		t.Fatal(err)
	}
	if version != schemaVersion || appID != applicationID {
		t.Fatalf("upgraded version/app = %d/%x, want %d/%x", version, appID, schemaVersion, applicationID)
	}
	backups, err := filepath.Glob(dbPath + ".before-vault-*.bak")
	if err != nil || len(backups) != 1 {
		t.Fatalf("expected vault upgrade backup, got %v (err=%v)", backups, err)
	}

	if _, err := Open(t.Context(), dbPath); err == nil {
		t.Fatal("second Store.Open succeeded while database lock was held")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(t.Context(), dbPath)
	if err != nil {
		t.Fatalf("reopen after Close failed: %v", err)
	}
	t.Cleanup(func() { reopened.Close() })
}

func TestVaultEpochCASAndReplace(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()

	snap, err := s.ReadVault(ctx)
	if err != nil || snap.State != "pending_init" {
		t.Fatalf("initial vault = %+v, err=%v", snap, err)
	}
	next := VaultSnapshot{
		State: "ready",
		Header: VaultHeader{
			Version: 1, ID: "v1", Mode: "local", LocalKeyID: "lk1", Epoch: 1,
			Salt: make([]byte, 16), Nonce: make([]byte, 24), WrappedKey: make([]byte, 48),
			Memory: 65536, Iterations: 2, Parallelism: 1,
		},
		Items: []VaultItem{{
			ID: "sec1", Kind: "session_password", Revision: "r1", Epoch: 1,
			Nonce: make([]byte, 24), Ciphertext: make([]byte, 20),
		}},
	}
	if err := s.ReplaceVault(ctx, snap, next, nil); err != nil {
		t.Fatalf("initial ReplaceVault failed: %v", err)
	}

	// Stale previous snapshot must be rejected.
	if err := s.ReplaceVault(ctx, snap, next, nil); !errors.Is(err, ErrVaultConflict) {
		t.Fatalf("ReplaceVault stale snapshot = %v, want ErrVaultConflict", err)
	}

	// Stale epoch in SaveCatalog VaultChanges must be rejected.
	if err := s.SaveCatalog(ctx, Catalog{
		VaultChanges: &VaultChanges{
			Epoch: 99,
			Put: []VaultItem{{
				ID: "sec2", Kind: "session_password", Revision: "r1", Epoch: 99,
				Nonce: make([]byte, 24), Ciphertext: make([]byte, 20),
			}},
		},
	}); !errors.Is(err, ErrVaultConflict) {
		t.Fatalf("SaveCatalog stale epoch = %v, want ErrVaultConflict", err)
	}

	// Matching epoch succeeds.
	if err := s.SaveCatalog(ctx, Catalog{
		VaultChanges: &VaultChanges{
			Epoch: 1,
			Put: []VaultItem{{
				ID: "sec2", Kind: "session_password", Revision: "r1", Epoch: 1,
				Nonce: make([]byte, 24), Ciphertext: make([]byte, 20),
			}},
			Delete: []string{"sec1"},
		},
	}); err != nil {
		t.Fatalf("SaveCatalog with matching epoch failed: %v", err)
	}
	got, err := s.ReadVault(ctx)
	if err != nil || len(got.Items) != 1 || got.Items[0].ID != "sec2" {
		t.Fatalf("vault items after SaveCatalog = %+v, err=%v", got.Items, err)
	}

	// Same-epoch ReplaceVault CAS must reject concurrent item additions,
	// revision updates, in-place ciphertext updates, and deletions.
	nextEpoch2 := VaultSnapshot{
		State: "ready",
		Header: VaultHeader{
			Version: 1, ID: "v1", Mode: "local", LocalKeyID: "lk2", Epoch: 2,
			Salt: make([]byte, 16), Nonce: make([]byte, 24), WrappedKey: make([]byte, 48),
			Memory: 65536, Iterations: 2, Parallelism: 1,
		},
		Items: []VaultItem{{
			ID: "sec2", Kind: "session_password", Revision: "r1", Epoch: 2,
			Nonce: make([]byte, 24), Ciphertext: make([]byte, 20),
		}},
	}

	// 1) Concurrent same-epoch insert between ReadVault and ReplaceVault.
	if err := s.SaveCatalog(ctx, Catalog{
		VaultChanges: &VaultChanges{
			Epoch: 1,
			Put: []VaultItem{{
				ID: "sec3", Kind: "session_password", Revision: "r1", Epoch: 1,
				Nonce: make([]byte, 24), Ciphertext: make([]byte, 20),
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceVault(ctx, got, nextEpoch2, nil); !errors.Is(err, ErrVaultConflict) {
		t.Fatalf("ReplaceVault after same-epoch insert = %v, want ErrVaultConflict", err)
	}

	// 2) Concurrent same-epoch revision update.
	snap2, err := s.ReadVault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveCatalog(ctx, Catalog{
		VaultChanges: &VaultChanges{
			Epoch: 1,
			Put: []VaultItem{{
				ID: "sec3", Kind: "session_password", Revision: "r2", Epoch: 1,
				Nonce: make([]byte, 24), Ciphertext: make([]byte, 20),
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceVault(ctx, snap2, nextEpoch2, nil); !errors.Is(err, ErrVaultConflict) {
		t.Fatalf("ReplaceVault after same-epoch revision update = %v, want ErrVaultConflict", err)
	}

	// 3) Concurrent same-epoch overwrite keeping the same revision with new nonce/ciphertext.
	snap3, err := s.ReadVault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	newNonce := make([]byte, 24)
	newNonce[0] = 7
	if err := s.SaveCatalog(ctx, Catalog{
		VaultChanges: &VaultChanges{
			Epoch: 1,
			Put: []VaultItem{{
				ID: "sec3", Kind: "session_password", Revision: "r2", Epoch: 1,
				Nonce: newNonce, Ciphertext: make([]byte, 20),
			}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceVault(ctx, snap3, nextEpoch2, nil); !errors.Is(err, ErrVaultConflict) {
		t.Fatalf("ReplaceVault after same-epoch ciphertext update = %v, want ErrVaultConflict", err)
	}

	// 4) Concurrent same-epoch delete.
	snap4, err := s.ReadVault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveCatalog(ctx, Catalog{
		VaultChanges: &VaultChanges{
			Epoch:  1,
			Delete: []string{"sec2"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceVault(ctx, snap4, nextEpoch2, nil); !errors.Is(err, ErrVaultConflict) {
		t.Fatalf("ReplaceVault after same-epoch delete = %v, want ErrVaultConflict", err)
	}

	// 5) Fresh snapshot with matching items commits cleanly.
	snap5, err := s.ReadVault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap5.Items) != 1 || snap5.Items[0].ID != "sec3" || snap5.Items[0].Revision != "r2" {
		t.Fatalf("vault items after rejected replacements = %+v, want [sec3@r2]", snap5.Items)
	}
	if err := s.ReplaceVault(ctx, snap5, nextEpoch2, nil); err != nil {
		t.Fatalf("ReplaceVault with fresh matching snapshot failed: %v", err)
	}
}

func TestMCPLifecyclePolicyOpsAndPrune(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Millisecond)

	key := MCPKey{
		ID: "key-1", Name: "Agent", Prefix: "brw_1", State: "active",
		Digest: make([]byte, 32), CreatedAt: now,
		Grants: []MCPGrant{{ConnectionID: "conn-1", EndpointDigest: "ep-1", Read: true}},
	}
	if err := s.MCPCreateKey(ctx, key); err != nil {
		t.Fatal(err)
	}
	if err := s.MCPTouchKey(ctx, key.ID); err != nil {
		t.Fatal(err)
	}
	revoked, err := s.MCPSetKeyState(ctx, key.ID, "revoked")
	if err != nil || revoked.State != "revoked" || len(revoked.Grants) != 0 {
		t.Fatalf("revoked key = %+v, err=%v", revoked, err)
	}
	if _, err := s.MCPSetKeyState(ctx, key.ID, "active"); !errors.Is(err, ErrMCPKeyRevoked) {
		t.Fatalf("reactivating revoked key = %v, want ErrMCPKeyRevoked", err)
	}
	key.State = "active"
	if err := s.MCPUpdateKey(ctx, key); !errors.Is(err, ErrMCPKeyRevoked) {
		t.Fatalf("MCPUpdateKey on revoked key = %v, want ErrMCPKeyRevoked", err)
	}

	policy := MCPPolicy{ID: "pol-1", Name: "Protect /etc", Enabled: true, Version: 1, Category: "files"}
	if err := s.MCPSavePolicy(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if err := s.MCPSavePolicy(ctx, policy); err == nil {
		t.Fatal("MCPSavePolicy allowed non-increasing version")
	}
	policy.Version = 2
	if err := s.MCPSavePolicy(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if err := s.MCPSetPolicyEnabled(ctx, policy.ID, false); err != nil {
		t.Fatal(err)
	}
	policies, err := s.MCPPolicies(ctx)
	if err != nil || len(policies) != 1 || policies[0].Enabled {
		t.Fatalf("policies = %+v, err=%v", policies, err)
	}
	if err := s.MCPDeletePolicy(ctx, policy.ID); err != nil {
		t.Fatal(err)
	}

	oldStart := now.Add(-2 * time.Hour)
	oldOp := MCPOperation{
		ID: "op-old", KeyID: key.ID, KeyName: key.Name, ConnectionID: "conn-1",
		Action: "fs.read", Status: "completed", StartedAt: oldStart, FinishedAt: oldStart.Add(time.Second),
		Hits: []MCPHit{{PolicyID: policy.ID, Name: policy.Name, Version: 2}},
	}
	if err := s.MCPBegin(ctx, oldOp, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.MCPAddFile(ctx, MCPFileEvent{
		OperationID: oldOp.ID, Path: "/etc/hosts", Side: "remote", Action: "read", Status: "ok", Bytes: 12, At: oldStart,
	}); err != nil {
		t.Fatal(err)
	}
	activeOp := MCPOperation{
		ID: "op-active", KeyID: key.ID, KeyName: key.Name, ConnectionID: "conn-1",
		Action: "fs.read", Status: "running", StartedAt: oldStart,
	}
	if err := s.MCPBegin(ctx, activeOp, nil); err != nil {
		t.Fatal(err)
	}
	partialOp := MCPOperation{
		ID: "op-partial", KeyID: key.ID, KeyName: key.Name, ConnectionID: "conn-1",
		Action: "fs.upload", Status: "partial_intercepted", StartedAt: oldStart, FinishedAt: oldStart.Add(time.Minute),
	}
	interruptedOp := MCPOperation{
		ID: "op-interrupted", KeyID: key.ID, KeyName: key.Name, ConnectionID: "conn-1",
		Action: "ssh.exec", Status: "interrupted", StartedAt: oldStart, FinishedAt: oldStart.Add(time.Minute),
	}
	if err := s.MCPBegin(ctx, partialOp, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.MCPBegin(ctx, interruptedOp, nil); err != nil {
		t.Fatal(err)
	}

	ops, total, err := s.MCPOperations(ctx, MCPOperationFilter{ToolsOnly: true, PolicyID: policy.ID})
	if err != nil || total != 1 || len(ops) != 1 || ops[0].ID != oldOp.ID {
		t.Fatalf("filtered ops = %+v (total=%d), err=%v", ops, total, err)
	}
	if err := s.MCPPrune(ctx, time.Time{}); err == nil {
		t.Fatal("MCPPrune accepted zero cutoff")
	}
	if err := s.MCPPrune(ctx, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, prunedID := range []string{oldOp.ID, partialOp.ID, interruptedOp.ID} {
		if _, err := s.MCPOperation(ctx, prunedID); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("%s after prune = %v, want sql.ErrNoRows", prunedID, err)
		}
	}
	if _, err := s.MCPOperation(ctx, activeOp.ID); err != nil {
		t.Fatalf("active op should survive prune: %v", err)
	}
}

func TestHostKeysTOFUMismatchRevokedAndNilAddr(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	key1, key2 := testSSHKey(t), testSSHKey(t)
	addr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 22}

	if err := s.CheckHostKey(ctx, "", nil, key1); err == nil {
		t.Fatal("CheckHostKey with empty address and nil remote did not fail")
	}
	err := s.CheckHostKey(ctx, "Example.COM.:22", addr, key1)
	var mismatch *knownhosts.KeyError
	if !errors.As(err, &mismatch) || len(mismatch.Want) != 0 {
		t.Fatalf("unknown host error = %v", err)
	}
	if err := s.TrustHostKey(ctx, "example.com:22", addr, key1); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckHostKey(ctx, "example.com:22", addr, key1); err != nil {
		t.Fatalf("trusted host key failed: %v", err)
	}
	err = s.CheckHostKey(ctx, "example.com:22", addr, key2)
	if !errors.As(err, &mismatch) || len(mismatch.Want) != 1 {
		t.Fatalf("mismatched key error = %v", err)
	}
	if err := s.TrustHostKey(ctx, "example.com:22", addr, key2); !errors.As(err, &mismatch) {
		t.Fatalf("TrustHostKey replaced existing key: %v", err)
	}
	if err := s.RevokeHostKey(ctx, key1); err != nil {
		t.Fatal(err)
	}
	err = s.CheckHostKey(ctx, "example.com:22", addr, key1)
	var revoked *knownhosts.RevokedError
	if !errors.As(err, &revoked) {
		t.Fatalf("revoked key error = %v, want RevokedError", err)
	}
}

func TestBackupSnapshotAndSQLiteURI(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()

	if err := s.SaveSetting(ctx, "prefs", json.RawMessage(`{"theme":"dark"}`)); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	backupPath := filepath.Join(dir, "backup.db")
	if err := s.Backup(ctx, backupPath); err != nil {
		t.Fatal(err)
	}
	if err := s.Backup(ctx, backupPath); err == nil {
		t.Fatal("Backup overwrote existing destination")
	}

	// OpenSnapshot with relative path exercises filepath.Abs canonicalization.
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relPath := backupPath
	if r, err := filepath.Rel(cwd, backupPath); err == nil {
		relPath = r
	}
	snap, err := OpenSnapshot(ctx, relPath)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	if err := s.ValidateSnapshot(ctx, snap); err != nil {
		t.Fatalf("ValidateSnapshot failed: %v", err)
	}

	// Failed Backup (canceled ctx) must not leave a 0-byte destination file behind.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	failedBackup := filepath.Join(dir, "failed-backup.db")
	if err := s.Backup(canceledCtx, failedBackup); err == nil {
		t.Fatal("Backup succeeded with canceled context")
	}
	if _, err := os.Lstat(failedBackup); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed Backup left destination file behind: %v", err)
	}

	// sqliteURI encoding cases (Unix, special chars, Windows drive, Windows UNC).
	cases := []struct {
		input string
		want  string
	}{
		{"/tmp/burrow.db", "file:///tmp/burrow.db"},
		{"/tmp/a?b#c d.db", "file:///tmp/a%3Fb%23c%20d.db"},
		{"C:/Users/me/burrow.db", "file:///C:/Users/me/burrow.db"},
		{"//host/share/burrow.db", "file:////host/share/burrow.db"},
	}
	for _, tc := range cases {
		got := sqliteURI(tc.input)
		if got != tc.want {
			t.Errorf("sqliteURI(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}

	// Verify schema mismatch is rejected by ValidateSnapshot.
	otherPath := filepath.Join(dir, "other.db")
	other, err := sql.Open("sqlite", sqliteURI(otherPath))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.ExecContext(ctx, schema+"; PRAGMA user_version=5;"); err != nil {
		t.Fatal(err)
	}
	other.Close()
	badSnap, err := OpenSnapshot(ctx, otherPath)
	if err != nil {
		t.Fatal(err)
	}
	defer badSnap.Close()
	if err := s.ValidateSnapshot(ctx, badSnap); err == nil {
		t.Fatal("ValidateSnapshot accepted mismatched schema")
	}

	_ = slices.Contains([]string{""}, "")
	_ = strings.Contains("", "")
}

func TestOpenConfiguresSQLitePragmas(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()

	var foreignKeys, synchronous, busyTimeout int
	var journalMode string
	if err := s.db.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&synchronous); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
		t.Fatal(err)
	}
	if foreignKeys != 1 {
		t.Errorf("PRAGMA foreign_keys = %d, want 1", foreignKeys)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Errorf("PRAGMA journal_mode = %q, want wal", journalMode)
	}
	if synchronous != 2 {
		t.Errorf("PRAGMA synchronous = %d, want 2 (FULL)", synchronous)
	}
	if busyTimeout != 5000 {
		t.Errorf("PRAGMA busy_timeout = %d, want 5000", busyTimeout)
	}
	if got := s.db.Stats().MaxOpenConnections; got != 1 {
		t.Errorf("MaxOpenConnections = %d, want 1", got)
	}
}

func TestMigrateGatewaysHandlesDeletedJumpHostInWorkspaceEndpoint(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "v4.db")
	raw, err := sql.Open("sqlite", sqliteURI(dbPath)+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, schema+mcpSchema+mcpPayloadSchema+vaultSchema+
		"INSERT INTO vault_meta VALUES(1,'ready','{}'); PRAGMA user_version=4;"); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	// Historical workspace endpoint referencing a jumpHostId whose profile was deleted.
	epVal := `{"id":"web","name":"Web","host":"10.0.0.2","port":22,"user":"root","auth":"password","ssh":{"jumpHostId":"deleted-bastion"}}`
	epID := EndpointID([]byte(epVal))
	wsVal := `{"version":2,"tabs":[{"root":{"session":{"endpointRef":"` + epID + `","temporary":true}},"focused":0}]}`
	if _, err := raw.ExecContext(ctx, "INSERT INTO endpoints VALUES(?,NULL,?)", epID, epVal); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, "INSERT INTO workspace VALUES(1,1,?)", wsVal); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, "INSERT INTO workspace_endpoints VALUES(?)", epID); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	raw.Close()

	// Upgrading v4 -> v6 must succeed without bricking on the deleted jump host.
	upgraded, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open(v4 db with deleted jump host in workspace) failed: %v", err)
	}
	defer upgraded.Close()

	var newEP string
	if err := upgraded.db.QueryRowContext(ctx, "SELECT value FROM endpoints LIMIT 1").Scan(&newEP); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(newEP, `"gateway":"ssh-deleted-bastion"`) || strings.Contains(newEP, `"gatewayRoute"`) {
		t.Fatalf("migrated endpoint = %s, want gateway reference without frozen gatewayRoute", newEP)
	}
}

func TestWriteTxUsesBeginImmediateAndAvoidsBusySnapshot(t *testing.T) {
	s, dbPath := openTestStore(t)
	ctx := t.Context()

	extNoWait, err := sql.Open("sqlite", sqliteURI(dbPath)+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatal(err)
	}
	defer extNoWait.Close()
	extNoWait.SetMaxOpenConns(1)

	// 1. Write tx must acquire the write lock at BEGIN before executing any statement.
	if err := s.tx(ctx, false, func(tx *sql.Tx) error {
		conn, err := extNoWait.Conn(ctx)
		if err != nil {
			return err
		}
		defer conn.Close()
		if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err == nil {
			_, _ = conn.ExecContext(ctx, "ROLLBACK")
			t.Fatal("external BEGIN IMMEDIATE succeeded while Store write tx was open (expected BEGIN IMMEDIATE)")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Read-only tx keeps BEGIN DEFERRED: it neither blocks on an external
	// writer nor holds the write lock against one.
	extConn, err := extNoWait.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer extConn.Close()
	if _, err := extConn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	readCtx, cancelRead := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancelRead()
	if err := s.tx(readCtx, true, func(tx *sql.Tx) error {
		var count int
		return tx.QueryRowContext(readCtx, "SELECT count(*) FROM settings").Scan(&count)
	}); err != nil {
		_, _ = extConn.ExecContext(ctx, "ROLLBACK")
		t.Fatalf("read-only tx blocked while external writer held lock: %v", err)
	}
	if _, err := extConn.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatal(err)
	}

	if err := s.tx(ctx, true, func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM settings").Scan(&count); err != nil {
			return err
		}
		if _, err := extConn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
			return fmt.Errorf("external BEGIN IMMEDIATE failed during read-only tx: %w", err)
		}
		if _, err := extConn.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES('ext-during-ro','true')"); err != nil {
			_, _ = extConn.ExecContext(ctx, "ROLLBACK")
			return err
		}
		_, err := extConn.ExecContext(ctx, "COMMIT")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// 3. Read-then-write Store tx racing an external writer waits at BEGIN IMMEDIATE
	// instead of upgrading a stale read snapshot and failing with SQLITE_BUSY_SNAPSHOT.
	if _, err := extConn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	done := make(chan error, 1)
	var sawExt bool
	go func() {
		close(started)
		done <- s.tx(ctx, false, func(tx *sql.Tx) error {
			var raw string
			err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='ext-before-store'").Scan(&raw)
			if err == nil {
				sawExt = true
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			_, err = tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES('store-after-ext','true')")
			return err
		})
	}()
	<-started
	time.Sleep(40 * time.Millisecond)
	if _, err := extConn.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES('ext-before-store','true')"); err != nil {
		_, _ = extConn.ExecContext(ctx, "ROLLBACK")
		t.Fatal(err)
	}
	if _, err := extConn.ExecContext(ctx, "COMMIT"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Store write tx under contention failed: %v", err)
	}
	if !sawExt {
		t.Fatal("Store write tx did not observe committed external write (snapshot was taken before acquiring write lock)")
	}

	// 4. Sustained concurrent read-then-write contention across Store and an
	// external SQLite connection must never produce SQLITE_BUSY_SNAPSHOT.
	extWait, err := sql.Open("sqlite", sqliteURI(dbPath)+"?_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer extWait.Close()
	extWait.SetMaxOpenConns(1)

	const rounds = 20
	var wg sync.WaitGroup
	errCh := make(chan error, 3)
	wg.Add(3)
	for worker := range 2 {
		go func(id int) {
			defer wg.Done()
			for i := range rounds {
				key := fmt.Sprintf("store-%d-%d", id, i)
				if err := s.tx(ctx, false, func(tx *sql.Tx) error {
					var count int
					if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM settings").Scan(&count); err != nil {
						return err
					}
					_, err := tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,?)", key, fmt.Sprintf("%d", count))
					return err
				}); err != nil {
					errCh <- err
					return
				}
			}
		}(worker)
	}
	go func() {
		defer wg.Done()
		for i := range rounds {
			tx, err := extWait.BeginTx(ctx, nil)
			if err != nil {
				errCh <- err
				return
			}
			var count int
			if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM settings").Scan(&count); err != nil {
				_ = tx.Rollback()
				errCh <- err
				return
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,?)", fmt.Sprintf("ext-%d", i), fmt.Sprintf("%d", count)); err != nil {
				_ = tx.Rollback()
				errCh <- err
				return
			}
			if err := tx.Commit(); err != nil {
				errCh <- err
				return
			}
		}
	}()
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent write contention failed: %v", err)
	}
}

func TestHostKeyAlgorithmsReturnsActiveOnly(t *testing.T) {
	ctx := t.Context()
	db, _ := openTestStore(t)

	_, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	edPub, err := ssh.NewPublicKey(edPriv.Public())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.TrustHostKey(ctx, "example.test:22", nil, edPub); err != nil {
		t.Fatalf("TrustHostKey: %v", err)
	}
	algos, err := db.HostKeyAlgorithms(ctx, "example.test", 22)
	if err != nil {
		t.Fatalf("HostKeyAlgorithms: %v", err)
	}
	if !slices.Equal(algos, []string{ssh.KeyAlgoED25519}) {
		t.Fatalf("HostKeyAlgorithms = %v, want [%s]", algos, ssh.KeyAlgoED25519)
	}
	// Revoking the key must exclude it from HostKeyAlgorithms.
	if err := db.RevokeHostKey(ctx, edPub); err != nil {
		t.Fatalf("RevokeHostKey: %v", err)
	}
	algos, err = db.HostKeyAlgorithms(ctx, "example.test", 22)
	if err != nil {
		t.Fatalf("HostKeyAlgorithms after revoke: %v", err)
	}
	if len(algos) != 0 {
		t.Fatalf("HostKeyAlgorithms after revoke = %v, want empty", algos)
	}
}

func TestSaveTransfersWithMCPSyncsQueuedStatesWithoutOverwritingTerminal(t *testing.T) {
	ctx := t.Context()
	db, _ := openTestStore(t)
	now := time.Now().UTC().Truncate(time.Second)

	op := MCPOperation{
		ID: "op-sync", KeyID: "key", ConnectionID: "conn",
		Action: "files_upload", Status: "queued", StartedAt: now,
	}
	if err := db.MCPBegin(ctx, op, nil); err != nil {
		t.Fatal(err)
	}
	queue := Transfers{
		NextID: 2, NextBatchID: 2,
		Batches:  []TransferBatch{{ID: 1}},
		Sessions: []TransferValue{{ID: 1, Value: []byte(`{}`)}},
		Tasks:    []TransferTask{{ID: 1, BatchID: 1, SessionID: 1, Value: []byte(`{}`)}},
	}
	task := MCPTask{
		ID: 1, OperationID: op.ID, KeyID: op.KeyID, ConnectionID: op.ConnectionID,
		State: "queued", Total: 10, CreatedAt: now, UpdatedAt: now,
	}
	if err := db.SaveTransfersWithMCP(ctx, queue, []MCPTask{task}); err != nil {
		t.Fatal(err)
	}

	// A checkpoint for another transfer also contains this active worker.
	if err := db.MCPRecordPrompt(ctx, op.ID, task.ID, MCPEvent{Stage: "waiting_user", At: now}); err != nil {
		t.Fatal(err)
	}
	task.State, task.Done = "running", 2
	if err := db.SaveTransfersWithMCP(ctx, queue, []MCPTask{task}); err != nil {
		t.Fatal(err)
	}
	waiting, err := db.MCPTask(ctx, task.ID)
	if err != nil || waiting.State != "waiting_user" || waiting.Done != task.Done {
		t.Fatalf("checkpoint during approval: task=%+v, err=%v", waiting, err)
	}
	pending, err := db.MCPOperation(ctx, op.ID)
	if err != nil || pending.Status != "waiting_user" || len(pending.Timeline) == 0 || pending.Timeline[len(pending.Timeline)-1].Stage != "waiting_user" {
		t.Fatalf("checkpoint during approval: op=%+v, err=%v", pending, err)
	}

	// Pausing an in-queue task syncs both mcp_tasks and mcp_operations atomically.
	task.State, task.UpdatedAt = "paused", now.Add(time.Second)
	if err := db.SaveTransfersWithMCP(ctx, queue, []MCPTask{task}); err != nil {
		t.Fatal(err)
	}
	gotOp, err := db.MCPOperation(ctx, op.ID)
	if err != nil || gotOp.Status != "paused" || !gotOp.FinishedAt.IsZero() {
		t.Fatalf("paused sync op = %+v, err=%v", gotOp, err)
	}

	// Temporary-file cleanup failure after cancel_requested syncs failure state and reason.
	task.State, task.UpdatedAt = "cancel_requested", now.Add(2*time.Second)
	if err := db.SaveTransfersWithMCP(ctx, queue, []MCPTask{task}); err != nil {
		t.Fatal(err)
	}
	task.State, task.Error, task.UpdatedAt = "failed", "cleanup failed: permission denied", now.Add(3*time.Second)
	if err := db.SaveTransfersWithMCP(ctx, queue, []MCPTask{task}); err != nil {
		t.Fatal(err)
	}
	gotTask, err := db.MCPTask(ctx, task.ID)
	if err != nil || gotTask.State != "failed" || gotTask.Error != task.Error {
		t.Fatalf("failed cleanup sync task = %+v, err=%v", gotTask, err)
	}
	gotOp, err = db.MCPOperation(ctx, op.ID)
	if err != nil || gotOp.Status != "failed" || gotOp.Error != task.Error || gotOp.FinishedAt.IsZero() {
		t.Fatalf("failed cleanup sync op = %+v, err=%v", gotOp, err)
	}

	// Committed terminal cancellation cannot be overwritten by a stale in-queue snapshot.
	cancelled := task
	cancelled.State, cancelled.Error, cancelled.UpdatedAt = "cancelled", "", now.Add(4*time.Second)
	empty := Transfers{NextID: 2, NextBatchID: 2}
	if err := db.SaveTransfersWithMCP(ctx, empty, nil, MCPTaskFinalization{Task: cancelled}); err != nil {
		t.Fatal(err)
	}
	stale := task
	stale.State, stale.UpdatedAt = "running", now.Add(5*time.Second)
	if err := db.SaveTransfersWithMCP(ctx, queue, []MCPTask{stale}); err != nil {
		t.Fatal(err)
	}
	gotTask, _ = db.MCPTask(ctx, task.ID)
	gotOp, _ = db.MCPOperation(ctx, op.ID)
	if gotTask.State != "cancelled" || gotOp.Status != "cancelled" {
		t.Fatalf("stale snapshot overwrote terminal state: task=%q op=%q", gotTask.State, gotOp.Status)
	}
}

func TestMCPApprovalSettledAfterTaskStateChange(t *testing.T) {
	ctx := t.Context()
	db, _ := openTestStore(t)
	now := time.Now().UTC()
	for i, state := range []string{"paused", "cancel_requested", "cancelled"} {
		op := MCPOperation{ID: state, KeyID: "k", ConnectionID: "c", Status: "running", StartedAt: now, Action: "files_upload"}
		task := MCPTask{ID: i + 1, OperationID: op.ID, KeyID: op.KeyID, ConnectionID: op.ConnectionID, State: "running", CreatedAt: now, UpdatedAt: now}
		if err := db.MCPBegin(ctx, op, &task); err != nil {
			t.Fatal(err)
		}
		if err := db.MCPRecordPrompt(ctx, op.ID, task.ID, MCPEvent{Stage: "waiting_user", Approval: "pending", At: now}); err != nil {
			t.Fatal(err)
		}
		task.State = state
		task.UpdatedAt = now.Add(time.Second)
		queue := Transfers{NextID: task.ID + 1, NextBatchID: 2}
		var err error
		if state == "cancelled" {
			err = db.SaveTransfersWithMCP(ctx, queue, nil, MCPTaskFinalization{Task: task})
		} else {
			queue.Batches = []TransferBatch{{ID: 1}}
			queue.Sessions = []TransferValue{{ID: 1, Value: []byte("{}")}}
			queue.Tasks = []TransferTask{{ID: task.ID, BatchID: 1, SessionID: 1, Value: []byte("{}")}}
			err = db.SaveTransfersWithMCP(ctx, queue, []MCPTask{task})
		}
		if err != nil {
			t.Fatal(err)
		}
		result := MCPEvent{Stage: "running", Approval: "cancelled", At: now.Add(2 * time.Second)}
		if err := db.MCPRecordPrompt(ctx, op.ID, task.ID, result); err != nil {
			t.Fatal(err)
		}
		got, err := db.MCPTask(ctx, task.ID)
		if err != nil || got.State != state || !got.UpdatedAt.Equal(task.UpdatedAt) {
			t.Fatalf("%s task overwritten: %+v, %v", state, got, err)
		}
		rows, total, err := db.MCPOperations(ctx, MCPOperationFilter{Approval: "cancelled", Limit: 10})
		if err != nil || total != i+1 {
			t.Fatalf("%s missing decision: %+v, %v", state, rows, err)
		}
		saved, err := db.MCPOperation(ctx, op.ID)
		finished := !saved.FinishedAt.IsZero()
		if err != nil || saved.Status != state || finished != (state == "cancelled") ||
			len(saved.Timeline) != 3 || saved.Timeline[2].Approval != "cancelled" || saved.Timeline[2].Stage != state {
			t.Fatalf("%s changed operation or missing decision: %+v %v", state, saved, err)
		}
	}
}

func TestUpgradeFlatGroupsWithProfiles(t *testing.T) {
	ctx := t.Context()
	current, _ := openTestStore(t)
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	start := strings.Index(schema, "CREATE TABLE catalog_groups (")
	ddl, _, _ := strings.Cut(schema[start:], ";")
	_, err = db.db.ExecContext(ctx, "DROP TABLE catalog_groups;"+ddl+`;
 INSERT INTO catalog_groups VALUES('b','ssh','B',0,1),('a','ssh','A',1,0),('files','files','A',2,0);
 INSERT INTO profiles VALUES('web','b',0,NULL,NULL,'{}');
 PRAGMA user_version=6;`)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	legacy, err := OpenSnapshot(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err = current.ValidateSnapshot(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	before, err := legacy.ReadCatalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = legacy.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	backups, err := filepath.Glob(path + ".before-groups-*.bak")
	if err != nil || len(backups) != 1 {
		t.Fatalf("pre-upgrade backup %v: %v", backups, err)
	}
	backup, err := OpenSnapshot(ctx, backups[0])
	if err != nil {
		t.Fatal(err)
	}
	defer backup.Close()
	if err = current.ValidateSnapshot(ctx, backup); err != nil {
		t.Fatal(err)
	}
	after, err := upgraded.ReadCatalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(before.Groups, after.Groups) || len(after.Groups) != 3 || after.Groups[0].ID != "b" || !after.Groups[0].Collapsed || len(after.Profiles) != 1 || after.Profiles[0].GroupID != "b" {
		t.Fatalf("lost legacy data: %+v", after)
	}
	after.Groups[0].ParentID = "a"
	if err = upgraded.SaveCatalog(ctx, after); err != nil {
		t.Fatal(err)
	}
	got, err := upgraded.ReadCatalog(ctx)
	if err != nil || !slices.Equal(got.Groups, after.Groups) {
		t.Fatalf("nested round trip: %+v %v", got.Groups, err)
	}
}

func TestMCPCallHistoryBuckets(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()

	loc := time.FixedZone("UTC+8", 8*3600)
	start := time.Date(2026, 12, 22, 18, 0, 0, 0, loc)

	ops := []MCPOperation{
		// Before window: excluded.
		{ID: "op-before", KeyID: "k1", KeyName: "Agent", Action: "ssh_exec", Status: "completed", StartedAt: start.Add(-time.Second)},
		// Bucket 0: 1 completed + 1 intercepted + 1 auth (excluded) + 1 admin (excluded) + 1 empty key (excluded).
		{ID: "op-b0-ok", KeyID: "k1", KeyName: "Agent", Action: "ssh_exec", Status: "completed", StartedAt: start.Add(5 * time.Minute)},
		{ID: "op-b0-block", KeyID: "k1", KeyName: "Agent", Action: "files_read", Status: "intercepted", StartedAt: start.Add(45 * time.Minute)},
		{ID: "op-b0-auth", KeyID: "k1", KeyName: "Agent", Action: "authentication", Status: "auth_failed", StartedAt: start.Add(10 * time.Minute)},
		{ID: "op-b0-admin", KeyID: "k1", KeyName: "Agent", Action: "mcp.key.create", Status: "completed", StartedAt: start.Add(12 * time.Minute)},
		{ID: "op-b0-local", KeyID: "", KeyName: LocalUserKeyName, Action: "ssh_exec", Status: "completed", StartedAt: start.Add(15 * time.Minute)},
		// Bucket 23: 1 running + 1 failed + 1 permission_denied.
		{ID: "op-b23-run", KeyID: "k1", KeyName: "Agent", Action: "ssh_exec", Status: "running", StartedAt: start.Add(23*time.Hour + time.Minute)},
		{ID: "op-b23-fail", KeyID: "k1", KeyName: "Agent", Action: "files_write", Status: "failed", StartedAt: start.Add(23*time.Hour + 20*time.Minute)},
		{ID: "op-b23-deny", KeyID: "k1", KeyName: "Agent", Action: "files_read", Status: "permission_denied", StartedAt: start.Add(23*time.Hour + 59*time.Minute)},
		// Exact end boundary: excluded.
		{ID: "op-after", KeyID: "k1", KeyName: "Agent", Action: "ssh_exec", Status: "completed", StartedAt: start.Add(24 * time.Hour)},
	}
	for _, op := range ops {
		if err := s.MCPBegin(ctx, op, nil); err != nil {
			t.Fatalf("MCPBegin(%s): %v", op.ID, err)
		}
	}

	buckets, err := s.MCPCallHistory(ctx, start, time.Hour, 24)
	if err != nil {
		t.Fatalf("MCPCallHistory: %v", err)
	}
	if len(buckets) != 24 {
		t.Fatalf("len(buckets) = %d, want 24", len(buckets))
	}
	if !buckets[0].Start.Equal(start) || buckets[0].Total != 2 || buckets[0].Issues != 1 {
		t.Fatalf("bucket[0] = %+v, want total=2 issues=1 start=%v", buckets[0], start)
	}
	for i := 1; i < 23; i++ {
		if buckets[i].Total != 0 || buckets[i].Issues != 0 {
			t.Fatalf("bucket[%d] = %+v, want empty", i, buckets[i])
		}
	}
	if buckets[23].Total != 3 || buckets[23].Issues != 2 {
		t.Fatalf("bucket[23] = %+v, want total=3 issues=2", buckets[23])
	}

	empty, err := s.MCPCallHistory(ctx, start, 0, 24)
	if err != nil || len(empty) != 0 {
		t.Fatalf("zero bucket = (%v, %v), want nil, nil", empty, err)
	}
}
