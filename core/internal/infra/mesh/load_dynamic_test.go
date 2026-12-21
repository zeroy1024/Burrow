//go:build darwin || linux || windows

package mesh

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestSetLibraryDirAndCacheRetry(t *testing.T) {
	t.Cleanup(func() { SetLibraryDir("") })

	first := t.TempDir()
	SetLibraryDir(filepath.Join(first, "a", ".."))
	got, err := resolveLibraryDir()
	if err != nil {
		t.Fatalf("resolveLibraryDir: %v", err)
	}
	if got != first {
		t.Fatalf("resolveLibraryDir() = %q, want %q", got, first)
	}

	var cache libraryCache[int]
	calls := 0
	boom := errors.New("missing")
	if _, err := cache.load(func(*int) error { calls++; return boom }); !errors.Is(err, boom) {
		t.Fatalf("first load err = %v, want %v", err, boom)
	}
	// Same directory returns cached failure without repeating dlopen.
	if _, err := cache.load(func(*int) error { calls++; return nil }); !errors.Is(err, boom) {
		t.Fatalf("cached load err = %v, want %v", err, boom)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}

	// Updating SetLibraryDir retries loading in the new directory.
	second := t.TempDir()
	SetLibraryDir(second)
	api, err := cache.load(func(v *int) error { calls++; *v = 42; return nil })
	if err != nil || api == nil || *api != 42 {
		t.Fatalf("retry load = (%v, %v), want 42", api, err)
	}
	if calls != 2 {
		t.Fatalf("calls after dir change = %d, want 2", calls)
	}

	SetLibraryDir("")
	fallback, err := resolveLibraryDir()
	if err != nil || fallback == "" || fallback == second {
		t.Fatalf("fallback dir = %q (err=%v), want executable default", fallback, err)
	}
}
