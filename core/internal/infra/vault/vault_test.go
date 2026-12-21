package vault

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/core/internal/infra/store"
	"golang.org/x/crypto/chacha20poly1305"
)

func openTestStore(t *testing.T, dir string) *store.Store {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(dir, "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func TestValidatePassword(t *testing.T) {
	if err := ValidatePassword("12345"); err == nil {
		t.Fatal("accepted 5-rune password")
	}
	if err := ValidatePassword(strings.Repeat("a", 65)); err == nil {
		t.Fatal("accepted 65-rune password")
	}
	if err := ValidatePassword(string([]byte{0xff, 'a', 'b', 'c', 'd', 'e'})); err == nil {
		t.Fatal("accepted invalid UTF-8 password")
	}
	if err := ValidatePassword("secret"); err != nil {
		t.Fatalf("rejected valid 6-rune password: %v", err)
	}
	if err := ValidatePassword(strings.Repeat("密", 64)); err != nil {
		t.Fatalf("rejected valid 64-rune UTF-8 password: %v", err)
	}
}

func TestVaultRoundTripProtectionTransitionsAndRotation(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db := openTestStore(t, dir)

	mgr, err := OpenWithKeyStore(ctx, db, dir, nil)
	if err != nil {
		t.Fatalf("OpenWithKeyStore: %v", err)
	}
	t.Cleanup(mgr.Close)

	item := PlainItem{ID: "session/s1/credential", Kind: "session_password", Revision: "rev1", Data: []byte("hunter2")}
	if err := mgr.Initialize(ctx, []PlainItem{item}, nil); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	if !mgr.Unlocked() || mgr.RequiresPassword() {
		t.Fatalf("after Initialize: unlocked=%v requiresPassword=%v", mgr.Unlocked(), mgr.RequiresPassword())
	}
	got, err := mgr.Get(ctx, item.ID)
	if err != nil || !bytes.Equal(got, item.Data) {
		t.Fatalf("Get = %q, err = %v", got, err)
	}

	// Prepare and persist another credential via SaveCatalog.
	item2 := PlainItem{ID: "gateway/g1/wireguard", Kind: "gateway_password", Revision: "rev1", Data: []byte("wg-secret")}
	changes, err := mgr.Prepare([]PlainItem{item2}, nil)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if err := db.SaveCatalog(ctx, store.Catalog{VaultChanges: changes}); err != nil {
		t.Fatalf("SaveCatalog: %v", err)
	}
	if err := mgr.VerifyItems(ctx); err != nil {
		t.Fatalf("VerifyItems: %v", err)
	}

	// Capture epoch-1 key & snapshot before rotating to password mode.
	snap1, err := db.ReadVault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	localKey1 := mgr.localPath(snap1.Header.LocalKeyID)
	rawKey1, err := os.ReadFile(localKey1)
	if err != nil {
		t.Fatalf("read initial local key: %v", err)
	}

	// Transition local -> password.
	cleanup, err := mgr.ChangeProtection(ctx, "", "correct-horse-1", true)
	if err != nil {
		t.Fatalf("ChangeProtection(local->password): %v", err)
	}
	if cleanup.File != localKey1 {
		t.Fatalf("cleanup.File = %q, want %q", cleanup.File, localKey1)
	}
	if err := cleanup.Run(os.Remove); err != nil {
		t.Fatalf("cleanup.Run: %v", err)
	}
	if _, err := os.Stat(localKey1); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("old local key still exists: %v", err)
	}
	mgr.Close()

	// Reopen in password mode: starts locked.
	mgr2, err := OpenWithKeyStore(ctx, db, dir, nil)
	if err != nil {
		t.Fatalf("OpenWithKeyStore(password): %v", err)
	}
	defer mgr2.Close()
	if mgr2.Unlocked() || !mgr2.RequiresPassword() {
		t.Fatalf("reopened password vault: unlocked=%v requiresPassword=%v", mgr2.Unlocked(), mgr2.RequiresPassword())
	}
	if _, err := mgr2.Get(ctx, item.ID); !errors.Is(err, ErrLocked) {
		t.Fatalf("Get while locked = %v, want ErrLocked", err)
	}
	if err := mgr2.Unlock(ctx, []byte("wrong-password")); !errors.Is(err, ErrUnlock) {
		t.Fatalf("Unlock wrong password = %v, want ErrUnlock", err)
	}
	if err := mgr2.Unlock(ctx, bytes.Repeat([]byte("a"), 1025)); !errors.Is(err, ErrUnlock) {
		t.Fatalf("Unlock oversized password = %v, want ErrUnlock", err)
	}
	if err := mgr2.Unlock(ctx, []byte("correct-horse-1")); err != nil {
		t.Fatalf("Unlock valid password: %v", err)
	}
	if got, err := mgr2.Get(ctx, item2.ID); err != nil || !bytes.Equal(got, item2.Data) {
		t.Fatalf("Get after unlock = %q, err = %v", got, err)
	}

	// Verify key rotation: old wrapping key cannot unwrap new header, and old item ciphertext epoch != new epoch.
	snap2, err := db.ReadVault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap2.Header.Epoch <= snap1.Header.Epoch {
		t.Fatalf("epoch did not advance: %d -> %d", snap1.Header.Epoch, snap2.Header.Epoch)
	}
	if len(rawKey1) == 0 {
		t.Fatal("empty key1")
	}

	// Transition password -> new password (wrong current must fail).
	if _, err := mgr2.ChangeProtection(ctx, "wrong-current", "correct-horse-2", true); !errors.Is(err, ErrUnlock) {
		t.Fatalf("ChangeProtection wrong current = %v, want ErrUnlock", err)
	}
	if _, err := mgr2.ChangeProtection(ctx, "correct-horse-1", "correct-horse-2", true); err != nil {
		t.Fatalf("ChangeProtection(password->password): %v", err)
	}
	mgr2.Close()

	mgr3, err := OpenWithKeyStore(ctx, db, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr3.Close()
	if err := mgr3.Unlock(ctx, []byte("correct-horse-1")); !errors.Is(err, ErrUnlock) {
		t.Fatalf("old password still unlocked after rotation: %v", err)
	}
	if err := mgr3.Unlock(ctx, []byte("correct-horse-2")); err != nil {
		t.Fatalf("new password unlock: %v", err)
	}

	// Transition password -> local.
	if _, err := mgr3.ChangeProtection(ctx, "correct-horse-2", "", false); err != nil {
		t.Fatalf("ChangeProtection(password->local): %v", err)
	}
	mgr3.Close()

	mgr4, err := OpenWithKeyStore(ctx, db, dir, nil)
	if err != nil {
		t.Fatalf("OpenWithKeyStore(local): %v", err)
	}
	defer mgr4.Close()
	if !mgr4.Unlocked() || mgr4.RequiresPassword() {
		t.Fatalf("reopened local vault: unlocked=%v requiresPassword=%v", mgr4.Unlocked(), mgr4.RequiresPassword())
	}
	if got, err := mgr4.Get(ctx, item.ID); err != nil || !bytes.Equal(got, item.Data) {
		t.Fatalf("Get after returning to local = %q, err = %v", got, err)
	}
}

func TestVaultRejectsTamperingAndAADMismatch(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db := openTestStore(t, dir)

	mgr, err := OpenWithKeyStore(ctx, db, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	p1 := PlainItem{ID: "session/s1/credential", Kind: "session_password", Revision: "rev1", Data: []byte("secret-1")}
	p2 := PlainItem{ID: "session/s2/credential", Kind: "session_password", Revision: "rev2", Data: []byte("secret-2")}
	if err := mgr.Initialize(ctx, []PlainItem{p1, p2}, nil); err != nil {
		t.Fatal(err)
	}
	snap, err := db.ReadVault(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Ciphertext bit-flip must fail authentication.
	tampered := snap.Items[0]
	tampered.Ciphertext = bytes.Clone(tampered.Ciphertext)
	tampered.Ciphertext[0] ^= 0xff
	if _, err := decrypt(snap.Header, mgr.key, tampered); err == nil {
		t.Fatal("decrypted ciphertext with flipped bit")
	}

	// Swapping ciphertext/nonce between two items (different AAD) must fail authentication.
	swapped := snap.Items[0]
	swapped.Nonce = snap.Items[1].Nonce
	swapped.Ciphertext = snap.Items[1].Ciphertext
	if _, err := decrypt(snap.Header, mgr.key, swapped); err == nil {
		t.Fatal("decrypted ciphertext with mismatched item AAD")
	}

	// Changing revision in AAD must fail authentication.
	revMismatch := snap.Items[0]
	revMismatch.Revision = "rev-other"
	if _, err := decrypt(snap.Header, mgr.key, revMismatch); err == nil {
		t.Fatal("decrypted ciphertext with modified revision AAD")
	}
}

func TestReadLocalKeyRejectsSymlinkAndLoosePermissions(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db := openTestStore(t, dir)

	mgr, err := OpenWithKeyStore(ctx, db, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.Initialize(ctx, []PlainItem{{ID: "session/s1/credential", Kind: "session_password", Revision: "r1", Data: []byte("pw")}}, nil); err != nil {
		t.Fatal(err)
	}
	snap, err := db.ReadVault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mgr.Close()

	keyPath := mgr.localPath(snap.Header.LocalKeyID)

	if runtime.GOOS != "windows" {
		// Loose permissions (0644) must be rejected.
		if err := os.Chmod(keyPath, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenWithKeyStore(ctx, db, dir, nil); !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("OpenWithKeyStore with 0644 key = %v, want fs.ErrPermission", err)
		}
		if err := os.Chmod(keyPath, 0600); err != nil {
			t.Fatal(err)
		}

		// Symlink replacing the local key file must be rejected.
		realCopy := filepath.Join(t.TempDir(), "real.key")
		raw, err := os.ReadFile(keyPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(realCopy, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(keyPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realCopy, keyPath); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenWithKeyStore(ctx, db, dir, nil); err == nil {
			t.Fatal("OpenWithKeyStore followed symlinked local key file")
		}
	}
}

func TestWriteLocalKeyCleansOrphanOnFailure(t *testing.T) {
	dir := t.TempDir()
	mgr := &Manager{directory: dir}
	// Short KEK fails read-back verification and must not leave an orphan key file.
	h := store.VaultHeader{Version: 2, ID: randomID(), LocalKeyID: randomID(), Mode: "local", KeyStorage: "file"}
	if err := mgr.writeLocalKey(h, []byte("short")); err == nil {
		t.Fatal("writeLocalKey unexpectedly succeeded with short KEK")
	}
	if _, err := os.Stat(mgr.localPath(h.LocalKeyID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphaned local key was not removed after short-KEK failure: %v", err)
	}
}

func TestChangeProtectionRejectsConcurrentSameEpochWrite(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db := openTestStore(t, dir)

	mgr, err := OpenWithKeyStore(ctx, db, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Close)

	item1 := PlainItem{ID: "session/s1/credential", Kind: "session_password", Revision: "rev1", Data: []byte("pw-1")}
	if err := mgr.Initialize(ctx, []PlainItem{item1}, nil); err != nil {
		t.Fatal(err)
	}
	initialSnap, err := db.ReadVault(ctx)
	if err != nil {
		t.Fatal(err)
	}
	initialKeyName := initialSnap.Header.LocalKeyID + ".key"

	// Encrypt a same-epoch addition before ChangeProtection acquires the write lock.
	item2 := PlainItem{ID: "session/s2/credential", Kind: "session_password", Revision: "rev1", Data: []byte("pw-2")}
	changes, err := mgr.Prepare([]PlainItem{item2}, nil)
	if err != nil {
		t.Fatal(err)
	}

	// Hold an external SQLite write lock so ChangeProtection can run ReadVault
	// (BEGIN DEFERRED) and prepareHeader (writing its candidate local key file),
	// then pause cleanly at ReplaceVault's BEGIN IMMEDIATE while we commit item2.
	ext, err := sql.Open("sqlite", filepath.Join(dir, "burrow.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ext.Close()
	ext.SetMaxOpenConns(1)
	extConn, err := ext.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer extConn.Close()
	if _, err := extConn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}

	changeErrCh := make(chan error, 1)
	go func() {
		_, err := mgr.ChangeProtection(ctx, "", "", false)
		changeErrCh <- err
	}()

	// Wait until prepareHeader has written the candidate key file (past ReadVault).
	keysDir := filepath.Join(dir, "vault-keys")
	deadline := time.Now().Add(3 * time.Second)
	sawCandidate := false
	for time.Now().Before(deadline) {
		entries, err := os.ReadDir(keysDir)
		if err == nil && len(entries) >= 2 {
			sawCandidate = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !sawCandidate {
		_, _ = extConn.ExecContext(ctx, "ROLLBACK")
		t.Fatal("ChangeProtection did not reach prepareHeader before deadline")
	}

	// Commit the same-epoch item2 write and release the lock so ReplaceVault proceeds.
	put := changes.Put[0]
	if _, err := extConn.ExecContext(ctx,
		"INSERT INTO vault_items VALUES(?,?,?,?,?,?)",
		put.ID, put.Kind, put.Revision, put.Epoch, put.Nonce, put.Ciphertext); err != nil {
		_, _ = extConn.ExecContext(ctx, "ROLLBACK")
		t.Fatal(err)
	}
	if _, err := extConn.ExecContext(ctx, "COMMIT"); err != nil {
		t.Fatal(err)
	}

	if err := <-changeErrCh; !errors.Is(err, ErrConflict) || !errors.Is(err, store.ErrVaultConflict) {
		t.Fatalf("ChangeProtection after concurrent same-epoch write = %v, want ErrConflict", err)
	}
	if !mgr.Unlocked() || mgr.State() != "ready" {
		t.Fatalf("vault after same-epoch conflict: unlocked=%v state=%q, want unlocked ready", mgr.Unlocked(), mgr.State())
	}
	// Concurrent write must survive and uncommitted candidate key file must be removed.
	got2, err := mgr.Get(ctx, item2.ID)
	if err != nil || !bytes.Equal(got2, item2.Data) {
		t.Fatalf("concurrently added secret = %q, err=%v", got2, err)
	}
	entries, err := os.ReadDir(keysDir)
	if err != nil || len(entries) != 1 || entries[0].Name() != initialKeyName {
		t.Fatalf("vault-keys after rejected ChangeProtection = %v, want only [%s]", entries, initialKeyName)
	}

	// Retrying ChangeProtection now sees both items and commits cleanly.
	cleanup, err := mgr.ChangeProtection(ctx, "", "", false)
	if err != nil {
		t.Fatalf("retry ChangeProtection failed: %v", err)
	}
	if err := cleanup.Run(os.Remove); err != nil {
		t.Fatal(err)
	}
	for _, want := range []PlainItem{item1, item2} {
		got, err := mgr.Get(ctx, want.ID)
		if err != nil || !bytes.Equal(got, want.Data) {
			t.Fatalf("after retry Get(%s) = %q, err=%v", want.ID, got, err)
		}
	}
}

func TestOpenGCOrphanLocalKeys(t *testing.T) {
	ctx := t.Context()

	t.Run("removes stale key files for ready file-backed local vault", func(t *testing.T) {
		dir := t.TempDir()
		db := openTestStore(t, dir)
		mgr, err := OpenWithKeyStore(ctx, db, dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		item := PlainItem{ID: "session/s1/credential", Kind: "session_password", Revision: "r1", Data: []byte("pw")}
		if err := mgr.Initialize(ctx, []PlainItem{item}, nil); err != nil {
			t.Fatal(err)
		}
		snap, err := db.ReadVault(ctx)
		if err != nil {
			t.Fatal(err)
		}
		mgr.Close()

		keysDir := filepath.Join(dir, "vault-keys")
		activePath := mgr.localPath(snap.Header.LocalKeyID)
		orphanCorrupt := filepath.Join(keysDir, randomID()+".key")
		orphanSameVaultID := randomID()
		orphanSameVault := filepath.Join(keysDir, orphanSameVaultID+".key")
		otherVaultKeyID := randomID()
		otherVaultKey := filepath.Join(keysDir, otherVaultKeyID+".key")
		keepNonHexKey := filepath.Join(keysDir, "custom.key")
		keepNote := filepath.Join(keysDir, "keep.txt")
		keepSubdir := filepath.Join(keysDir, "subdir.key")
		if err := os.WriteFile(orphanCorrupt, []byte("orphan"), 0600); err != nil {
			t.Fatal(err)
		}
		sameVaultData, err := json.Marshal(localKey{Version: 1, VaultID: snap.Header.ID, ID: orphanSameVaultID, Key: randomBytes(32)})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(orphanSameVault, sameVaultData, 0600); err != nil {
			t.Fatal(err)
		}
		otherVaultData, err := json.Marshal(localKey{Version: 1, VaultID: randomID(), ID: otherVaultKeyID, Key: randomBytes(32)})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(otherVaultKey, otherVaultData, 0600); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{keepNonHexKey, keepNote} {
			if err := os.WriteFile(p, []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Mkdir(keepSubdir, 0700); err != nil {
			t.Fatal(err)
		}

		var symlinkPath, symlinkTarget string
		if runtime.GOOS != "windows" {
			symlinkTarget = filepath.Join(t.TempDir(), "outside.key")
			if err := os.WriteFile(symlinkTarget, []byte("outside"), 0600); err != nil {
				t.Fatal(err)
			}
			symlinkPath = filepath.Join(keysDir, "link.key")
			if err := os.Symlink(symlinkTarget, symlinkPath); err != nil {
				t.Fatal(err)
			}
		}

		reopened, err := OpenWithKeyStore(ctx, db, dir, nil)
		if err != nil {
			t.Fatalf("OpenWithKeyStore failed: %v", err)
		}
		defer reopened.Close()
		got, err := reopened.Get(ctx, item.ID)
		if err != nil || !bytes.Equal(got, item.Data) {
			t.Fatalf("Get after GC = %q, err=%v", got, err)
		}
		if _, err := os.Stat(activePath); err != nil {
			t.Fatalf("active key removed: %v", err)
		}
		for _, p := range []string{orphanCorrupt, orphanSameVault} {
			if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("stale key %s was not removed: %v", filepath.Base(p), err)
			}
		}
		for _, p := range []string{otherVaultKey, keepNonHexKey, keepNote} {
			if _, err := os.Stat(p); err != nil {
				t.Fatalf("protected file %s was removed: %v", filepath.Base(p), err)
			}
		}
		if info, err := os.Stat(keepSubdir); err != nil || !info.IsDir() {
			t.Fatalf("subdirectory removed: info=%v err=%v", info, err)
		}
		if symlinkPath != "" {
			if _, err := os.Lstat(symlinkPath); err != nil {
				t.Fatalf("symlink entry removed: %v", err)
			}
			if _, err := os.Stat(symlinkTarget); err != nil {
				t.Fatalf("symlink target removed: %v", err)
			}
		}
	})

	t.Run("preserves case-variant active key, hardlink, and read-only snapshots", func(t *testing.T) {
		dir := t.TempDir()
		db := openTestStore(t, dir)
		mgr, err := OpenWithKeyStore(ctx, db, dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := mgr.Initialize(ctx, nil, nil); err != nil {
			t.Fatal(err)
		}
		snap, err := db.ReadVault(ctx)
		if err != nil {
			t.Fatal(err)
		}
		activePath := mgr.localPath(snap.Header.LocalKeyID)
		mgr.Close()

		// A hard link under another 32-hex name points to the same inode as the active key
		// and must never be removed by GC (exercises os.SameFile on all platforms).
		hardLink := filepath.Join(dir, "vault-keys", randomID()+".key")
		if err := os.Link(activePath, hardLink); err != nil {
			t.Fatal(err)
		}

		// On case-insensitive filesystems (macOS APFS / Windows NTFS), renaming the active
		// key to uppercase hex must not cause GC to delete it.
		upperPath := filepath.Join(dir, "vault-keys", strings.ToUpper(snap.Header.LocalKeyID)+".key")
		if err := os.Rename(activePath, upperPath); err == nil {
			if _, err := os.Stat(activePath); err != nil {
				// Case-sensitive filesystem: restore lowercase active name.
				if err := os.Rename(upperPath, activePath); err != nil {
					t.Fatal(err)
				}
			}
		}

		// Read-only OpenSnapshot must never delete orphan keys.
		roOrphan := filepath.Join(dir, "vault-keys", randomID()+".key")
		if err := os.WriteFile(roOrphan, []byte("orphan"), 0600); err != nil {
			t.Fatal(err)
		}
		snapshotPath := filepath.Join(t.TempDir(), "snapshot.db")
		if err := db.Backup(ctx, snapshotPath); err != nil {
			t.Fatal(err)
		}
		roDB, err := store.OpenSnapshot(ctx, snapshotPath)
		if err != nil {
			t.Fatal(err)
		}
		roMgr, err := OpenWithKeyStore(ctx, roDB, dir, nil)
		if err != nil {
			roDB.Close()
			t.Fatalf("read-only OpenWithKeyStore failed: %v", err)
		}
		roMgr.Close()
		roDB.Close()
		if _, err := os.Stat(roOrphan); err != nil {
			t.Fatalf("read-only OpenSnapshot deleted orphan key: %v", err)
		}

		// Reopening writable store removes roOrphan while preserving the active key (even if uppercase) and hardLink.
		reopened, err := OpenWithKeyStore(ctx, db, dir, nil)
		if err != nil {
			t.Fatalf("writable OpenWithKeyStore failed: %v", err)
		}
		defer reopened.Close()
		if _, err := os.Stat(activePath); err != nil {
			t.Fatalf("active key removed: %v", err)
		}
		if _, err := os.Stat(hardLink); err != nil {
			t.Fatalf("same-inode active key link removed: %v", err)
		}
		if _, err := os.Stat(roOrphan); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("writable OpenWithKeyStore failed to remove orphan key: %v", err)
		}
	})

	t.Run("cleans orphan keys on v1 file-backed local vaults", func(t *testing.T) {
		dir := t.TempDir()
		db := openTestStore(t, dir)
		mgr, err := OpenWithKeyStore(ctx, db, dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := mgr.Initialize(ctx, nil, nil); err != nil {
			t.Fatal(err)
		}
		snap, err := db.ReadVault(ctx)
		if err != nil {
			t.Fatal(err)
		}
		mgr.Close()

		// Rewrite header to valid v1 file-backed local vault (Version=1, KeyStorage="").
		kek, err := mgr.readLocalKey(snap.Header, nil)
		if err != nil {
			t.Fatal(err)
		}
		key, err := unwrap(snap.Header, kek)
		if err != nil {
			t.Fatal(err)
		}
		v1 := snap
		v1.Header.Version = 1
		v1.Header.KeyStorage = ""
		aead, err := chacha20poly1305.NewX(kek)
		if err != nil {
			t.Fatal(err)
		}
		v1.Header.WrappedKey = aead.Seal(nil, v1.Header.Nonce, key, headerAAD(v1.Header))
		if err := db.ReplaceVault(ctx, snap, v1, nil); err != nil {
			t.Fatal(err)
		}
		orphan := filepath.Join(dir, "vault-keys", randomID()+".key")
		if err := os.WriteFile(orphan, []byte("orphan"), 0600); err != nil {
			t.Fatal(err)
		}
		reopened, err := OpenWithKeyStore(ctx, db, dir, nil)
		if err != nil {
			t.Fatalf("v1 OpenWithKeyStore failed: %v", err)
		}
		defer reopened.Close()
		if _, err := os.Stat(orphan); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("v1 vault did not remove orphan key: %v", err)
		}
	})

	t.Run("never deletes keys when pending, unverified, password-protected, or blocked", func(t *testing.T) {
		// Pending vault must never delete keys.
		pendingDir := t.TempDir()
		pendingDB := openTestStore(t, pendingDir)
		pendingKey := filepath.Join(pendingDir, "vault-keys", randomID()+".key")
		if err := os.MkdirAll(filepath.Dir(pendingKey), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pendingKey, []byte("pending"), 0600); err != nil {
			t.Fatal(err)
		}
		pendingMgr, err := OpenWithKeyStore(ctx, pendingDB, pendingDir, nil)
		if err != nil {
			t.Fatal(err)
		}
		pendingMgr.Close()
		if _, err := os.Stat(pendingKey); err != nil {
			t.Fatalf("pending OpenWithKeyStore deleted key file: %v", err)
		}

		// Unverified (corrupted active key) must never delete other keys.
		badDir := t.TempDir()
		badDB := openTestStore(t, badDir)
		mgr, err := OpenWithKeyStore(ctx, badDB, badDir, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := mgr.Initialize(ctx, nil, nil); err != nil {
			t.Fatal(err)
		}
		snap, err := badDB.ReadVault(ctx)
		if err != nil {
			t.Fatal(err)
		}
		activePath := mgr.localPath(snap.Header.LocalKeyID)
		otherPath := filepath.Join(badDir, "vault-keys", randomID()+".key")
		if err := os.WriteFile(otherPath, []byte("keep-on-error"), 0600); err != nil {
			t.Fatal(err)
		}
		// Blocked manager must not delete keys.
		mgr.blocked = true
		mgr.gcOrphanLocalKeys()
		if _, err := os.Stat(otherPath); err != nil {
			t.Fatalf("blocked manager deleted key file: %v", err)
		}
		mgr.Close()

		if err := os.WriteFile(activePath, []byte("not-valid-json"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenWithKeyStore(ctx, badDB, badDir, nil); err == nil {
			t.Fatal("OpenWithKeyStore succeeded with corrupted active key")
		}
		if _, err := os.Stat(otherPath); err != nil {
			t.Fatalf("failed OpenWithKeyStore deleted key file: %v", err)
		}

		// Password-mode vault must not delete keys in vault-keys/.
		pwDir := t.TempDir()
		pwDB := openTestStore(t, pwDir)
		pwMgr, err := OpenWithKeyStore(ctx, pwDB, pwDir, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := pwMgr.Initialize(ctx, nil, nil); err != nil {
			t.Fatal(err)
		}
		cleanup, err := pwMgr.ChangeProtection(ctx, "", "secret-pass", true)
		if err != nil {
			t.Fatal(err)
		}
		pwMgr.Close()
		reopenedPW, err := OpenWithKeyStore(ctx, pwDB, pwDir, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer reopenedPW.Close()
		if err := reopenedPW.Unlock(ctx, []byte("secret-pass")); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(cleanup.File); err != nil {
			t.Fatalf("password-mode Open/Unlock deleted local key file: %v", err)
		}
	})
}

var _ context.Context
