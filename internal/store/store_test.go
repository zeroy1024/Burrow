package store

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	if err := s.ReplaceVault(ctx, snap, next, nil); err == nil {
		t.Fatal("ReplaceVault accepted stale previous snapshot")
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
	}); err == nil {
		t.Fatal("SaveCatalog accepted stale vault epoch")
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
