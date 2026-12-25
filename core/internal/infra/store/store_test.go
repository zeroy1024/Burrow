package store

import (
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

func TestMCPLifecycleOpsHistoryAndPrune(t *testing.T) {
	s, _ := openTestStore(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Millisecond)

	key := MCPKey{
		ID: "key-1", Name: "Agent", Prefix: "brw_1", State: "active",
		ApprovalMode: MCPApprovalAll,
		Digest:       make([]byte, 32), CreatedAt: now,
		Grants: []MCPGrant{{ConnectionID: "conn-1", EndpointDigest: "ep-1", Read: true, ApprovalMode: MCPApprovalAuto}},
	}
	if err := s.MCPCreateKey(ctx, key); err != nil {
		t.Fatal(err)
	}
	gotKey, err := s.MCPKey(ctx, key.ID)
	if err != nil || gotKey.ApprovalMode != MCPApprovalAll || len(gotKey.Grants) != 1 || gotKey.Grants[0].ApprovalMode != MCPApprovalAuto {
		t.Fatalf("loaded key = %+v, err=%v", gotKey, err)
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

	oldStart := now.Add(-2 * time.Hour)
	oldOp := MCPOperation{
		ID: "op-old", KeyID: key.ID, KeyName: key.Name, ConnectionID: "conn-1", ConnectionName: "prod",
		Action: "files_read", Summary: "/etc/hosts", Status: "completed", StartedAt: oldStart, FinishedAt: oldStart.Add(time.Second),
	}
	if err := s.MCPBegin(ctx, oldOp); err != nil {
		t.Fatal(err)
	}
	activeOp := MCPOperation{
		ID: "op-active", KeyID: key.ID, KeyName: key.Name, ConnectionID: "conn-1", ConnectionName: "prod",
		Action: "ssh_exec", Summary: "uptime", Status: "running", StartedAt: oldStart,
	}
	if err := s.MCPBegin(ctx, activeOp); err != nil {
		t.Fatal(err)
	}
	failedOp := MCPOperation{
		ID: "op-failed", KeyID: key.ID, KeyName: key.Name, ConnectionID: "conn-1", ConnectionName: "prod",
		Action: "ssh_exec", Summary: "bad", Status: "approval_denied", ErrorCode: "approval_denied", Error: "denied",
		StartedAt: oldStart.Add(time.Minute), FinishedAt: oldStart.Add(2 * time.Minute),
	}
	if err := s.MCPBegin(ctx, failedOp); err != nil {
		t.Fatal(err)
	}

	ops, total, err := s.MCPOperations(ctx, MCPOperationFilter{ToolsOnly: true, Action: "files_read"})
	if err != nil || total != 1 || len(ops) != 1 || ops[0].ID != oldOp.ID || ops[0].Summary != "/etc/hosts" {
		t.Fatalf("filtered ops = %+v (total=%d), err=%v", ops, total, err)
	}
	buckets, err := s.MCPCallHistory(ctx, oldStart.Add(-time.Minute), time.Hour, 4)
	if err != nil || len(buckets) != 4 || buckets[0].Total != 3 || buckets[0].Issues != 1 {
		t.Fatalf("MCPCallHistory = %+v, err=%v", buckets, err)
	}
	if err := s.MCPPrune(ctx, time.Time{}); err == nil {
		t.Fatal("MCPPrune accepted zero cutoff")
	}
	if err := s.MCPPrune(ctx, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, prunedID := range []string{oldOp.ID, failedOp.ID} {
		if _, err := s.MCPOperation(ctx, prunedID); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("%s after prune = %v, want sql.ErrNoRows", prunedID, err)
		}
	}
	if _, err := s.MCPOperation(ctx, activeOp.ID); err != nil {
		t.Fatalf("active op should survive prune: %v", err)
	}
	if err := s.MCPInterrupt(ctx); err != nil {
		t.Fatal(err)
	}
	interrupted, err := s.MCPOperation(ctx, activeOp.ID)
	if err != nil || interrupted.Status != "interrupted" || interrupted.FinishedAt.IsZero() {
		t.Fatalf("MCPInterrupt did not mark running op: %+v err=%v", interrupted, err)
	}
}

func TestUpgradeV7ToV8SlimMCP(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "v7.db")

	raw, err := sql.Open("sqlite", sqliteURI(dbPath)+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		schema,
		mcpSchema,
		mcpPayloadSchema,
		vaultSchema,
		`INSERT INTO vault_meta VALUES(1,'pending_init','{}'); PRAGMA user_version=5;`,
		`CREATE TABLE transfer_checkpoints (task_id INTEGER NOT NULL REFERENCES transfer_tasks(id) ON DELETE CASCADE, source TEXT NOT NULL, value TEXT NOT NULL CHECK(json_valid(value)), PRIMARY KEY(task_id, source)) STRICT, WITHOUT ROWID; PRAGMA user_version=6;`,
		`PRAGMA user_version=7;`,
	} {
		if _, err := raw.ExecContext(ctx, stmt); err != nil {
			raw.Close()
			t.Fatalf("seed v7 schema: %v", err)
		}
	}
	now := time.Now().UTC().Format(mcpDateLayout)
	if _, err := raw.ExecContext(ctx, `
		INSERT INTO mcp_keys VALUES('k1','Claude','brw_1','active',zeroblob(32),?,?,'[{"connection_id":"c1","endpoint_digest":"d1","Read":true,"Write":false,"Exec":true}]','["/tmp"]','["/tmp"]');
		INSERT INTO mcp_policies VALUES('p1',1,1,'ssh','{}');
		INSERT INTO mcp_operations VALUES('op1','k1','Claude','c1','ssh_exec','completed','','',?,?, '{"name":"prod-1"}','{"command":"uname -a"}','{}','[]','[]',0);
		INSERT INTO mcp_payloads VALUES('op1','{}','{}');
		INSERT INTO transfer_state VALUES(1,2,2);
		INSERT INTO transfer_batches VALUES(1,1),(2,1);
		INSERT INTO transfer_sessions VALUES(1,'{"session":{"connection":0}}'),(2,'{"session":{"connection":0}}');
		INSERT INTO transfer_tasks VALUES(1,1,1,'{"id":1,"mcp":{"KeyID":"k1"}}'),(2,2,2,'{"id":2}');
	`, now, now, now, now); err != nil {
		raw.Close()
		t.Fatalf("seed v7 rows: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open v7 -> v8: %v", err)
	}
	defer s.Close()

	backups, err := filepath.Glob(dbPath + ".before-mcp-slim-*.bak")
	if err != nil || len(backups) != 1 {
		t.Fatalf("expected 1 before-mcp-slim backup, got %v (err=%v)", backups, err)
	}

	for _, legacy := range []string{"mcp_policies", "mcp_tasks", "mcp_files", "mcp_payloads"} {
		var count int
		if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name=?", legacy).Scan(&count); err != nil || count != 0 {
			t.Fatalf("legacy table %s still exists (count=%d, err=%v)", legacy, count, err)
		}
	}

	k, err := s.MCPKey(ctx, "k1")
	if err != nil || k.Name != "Claude" || k.ApprovalMode != MCPApprovalWritesAndExec || len(k.Grants) != 1 || !k.Grants[0].Exec {
		t.Fatalf("migrated key mismatch: %+v err=%v", k, err)
	}
	op, err := s.MCPOperation(ctx, "op1")
	if err != nil || op.ConnectionName != "prod-1" || op.Summary != "uname -a" {
		t.Fatalf("migrated op mismatch: %+v err=%v", op, err)
	}

	tr, err := s.ReadTransfers(ctx)
	if err != nil || len(tr.Tasks) != 1 || tr.Tasks[0].ID != 2 || len(tr.Batches) != 1 || tr.Batches[0].ID != 2 {
		t.Fatalf("migrated transfers mismatch: %+v err=%v", tr, err)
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
		if err := s.MCPBegin(ctx, op); err != nil {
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
