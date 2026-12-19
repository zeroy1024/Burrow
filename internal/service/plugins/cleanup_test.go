package plugins

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
)

func TestStartupCleanupKeepsBothSlots(t *testing.T) {
	m, key := fixture(t)
	ctx := WithApproval(t.Context(), func(Review) bool { return true })
	for _, v := range []string{"1.0.0", "2.0.0"} {
		path, _ := fixturePack(t, key, release(v), "", false)
		if err := m.Import(ctx, path); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name string) string {
		t.Helper()
		path := filepath.Join(m.root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("partial"), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	orphan := "tailscale-" + strings.Repeat("a", 32)
	write(orphan + "/plugin.json")
	write(".install-123/" + release("1.0.0").Executable())
	write(".package-456")
	write(".state-789")
	keep := []string{write(".package-notes"), write(".install-222/personal.txt"), write("other-" + strings.Repeat("a", 32) + "/plugin.json")}
	if os.Symlink(filepath.Dir(keep[1]), filepath.Join(m.root, ".install-987")) == nil {
		keep = append(keep, filepath.Join(m.root, ".install-987"))
	}
	next := New(filepath.Dir(m.root), nil, nil)
	if err := next.Load(ctx); err != nil || next.CatalogError() != nil {
		t.Fatal(err, next.CatalogError())
	}
	for _, name := range []string{orphan, ".install-123", ".package-456", ".state-789"} {
		if _, err := os.Lstat(filepath.Join(m.root, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(name, err)
		}
	}
	for _, path := range keep {
		if _, err := os.Lstat(path); err != nil {
			t.Fatal(err)
		}
	}
	if !next.Enabled(plugin.Tailscale) {
		t.Fatal("current lost")
	}
	if err := next.Change(t.Context(), plugin.Tailscale, "rollback"); err != nil {
		t.Fatal(err)
	}
}

func TestStartupCleanupRequiresValidState(t *testing.T) {
	m, _ := fixture(t)
	path := filepath.Join(m.root, ".package-123")
	if err := os.WriteFile(path, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"{", "{}", "null", `{"Entries":null}`} {
		if err := os.WriteFile(filepath.Join(m.root, "state.json"), []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		next := New(filepath.Dir(m.root), nil, nil)
		if !errors.Is(next.Load(t.Context()), plugin.ErrInvalid) {
			t.Fatal("accepted corrupt state", bad)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}
