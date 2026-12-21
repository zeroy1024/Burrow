//go:build darwin || linux || windows

package rdp

import (
	"path/filepath"
	"testing"
)

func TestSetLibraryDirOverridesAndResetsLookup(t *testing.T) {
	t.Cleanup(func() { SetLibraryDir("") })

	custom := filepath.Join(t.TempDir(), "nested", "..", "libs")
	SetLibraryDir(custom)

	libraryMu.Lock()
	got, err := resolveLibraryDirLocked()
	libraryMu.Unlock()
	if err != nil {
		t.Fatalf("resolveLibraryDirLocked: %v", err)
	}
	want := filepath.Clean(custom)
	if got != want {
		t.Fatalf("resolveLibraryDirLocked() = %q, want %q", got, want)
	}

	// Missing library in an isolated directory fails with rdpLibrary and retries
	// cleanly after SetLibraryDir points elsewhere.
	if err := Available(); err == nil {
		t.Fatal("expected Available() to fail for empty library dir")
	}
	other := t.TempDir()
	SetLibraryDir(other)
	libraryMu.Lock()
	retryPending := !loadedLibDone
	libraryMu.Unlock()
	if !retryPending {
		t.Fatal("SetLibraryDir should clear cached failure when no library is loaded yet")
	}

	SetLibraryDir("")
	libraryMu.Lock()
	fallback, err := resolveLibraryDirLocked()
	libraryMu.Unlock()
	if err != nil || fallback == "" || fallback == other {
		t.Fatalf("fallback dir = %q (err=%v), want executable default", fallback, err)
	}
}
