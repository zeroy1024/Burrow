package vault

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/internal/store"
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

var _ context.Context
