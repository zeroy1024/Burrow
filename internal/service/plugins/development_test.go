//go:build burrow_dev_plugins

package plugins

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
)

func TestDevelopmentBeforeFirstBuild(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dev")
	t.Setenv("BURROW_DEV_PLUGIN_DIR", dir)
	t.Setenv("BURROW_DEV_PLUGIN_CATALOG_ONLY", "1")
	root := t.TempDir()
	m := New(root, nil, nil)
	if err := m.Initialize(t.Context()); err != nil || !m.ready || m.localSource != nil {
		t.Fatal("fresh checkout failed to load the host", err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := New(root, nil, nil).Initialize(t.Context()); err != plugin.ErrInvalid {
		t.Fatal("incomplete local catalog was silently ignored", err)
	}
}

func TestDevelopmentRebuildSameVersion(t *testing.T) {
	ctx := WithApproval(t.Context(), func(Review) bool { return true })
	dir, root := t.TempDir(), t.TempDir()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("dev.pub", pub)
	rel := release("1.0.0")
	_, data := fixturePack(t, key, rel, "", false)
	now := time.Now().Unix()
	publish := func(b []byte) {
		a := plugin.Artifact{Release: rel, Archive: plugin.File{Name: rel.ArchiveName(), SHA256: digest(b), Size: int64(len(b))}}
		write(a.Archive.Name, b)
		write(plugin.IndexName(plugin.Target()), sign(t, key, "index", plugin.Index{Target: plugin.Target(), Issued: now, Expires: now + 3600, Artifacts: []plugin.Artifact{a}}))
	}
	boot := func() *Manager {
		t.Helper()
		m := New(root, nil, nil)
		if err := m.development(ctx, dir, true); err != nil {
			t.Fatal(err)
		}
		return m
	}
	publish(data)
	t.Setenv("BURROW_DEV_PLUGIN_DIR", dir)
	t.Setenv("BURROW_DEV_PLUGIN_CATALOG_ONLY", "1")
	local := New(t.TempDir(), nil, nil)
	if err := local.Initialize(ctx); err != nil || local.Enabled(rel.ID) {
		t.Fatal("development startup should only load the catalog", err)
	}
	if err := local.Download(ctx, rel.ID, Source{}); err != nil {
		t.Fatal(err)
	}
	updated := func() bool {
		t.Helper()
		for _, info := range local.List(false) {
			if info.ID == rel.ID && info.Installed {
				return info.Update
			}
		}
		t.Fatal("development plugin not installed")
		return false
	}
	if updated() {
		t.Fatal("identical package advertised as update")
	}
	m := boot()
	slot := m.state.Entries[rel.ID].Current.Slot
	if slot == "" || boot().state.Entries[rel.ID].Current.Slot != slot {
		t.Fatal("identical archive installed twice")
	}
	if err := m.Change(ctx, rel.ID, "disable"); err != nil {
		t.Fatal(err)
	}
	// Change the ZIP comment without changing the signed version or executable.
	data[len(data)-2] = 1
	publish(append(data, 'x'))
	previous := local.state.Entries[rel.ID].Current
	if err := local.Refresh(ctx, Source{}); err != nil || !updated() || local.state.Entries[rel.ID].Current != previous {
		t.Fatal("refresh should advertise the rebuild without installing it", err)
	}
	if err := local.Download(ctx, rel.ID, Source{}); err != nil || updated() || previous == local.state.Entries[rel.ID].Current {
		t.Fatal("same-version update failed", err)
	}
	m = boot()
	r := m.state.Entries[rel.ID]
	if r.Current.Slot == slot || r.Enabled || r.Previous.Slot != "" {
		t.Fatal("rebuild lost activation state or retained a duplicate version", r)
	}
	if err := m.Change(ctx, rel.ID, "uninstall"); err != nil {
		t.Fatal(err)
	}
	if boot().state.Entries[rel.ID].Current.Slot != "" {
		t.Fatal("startup undid an explicit uninstall")
	}
}

func TestDevelopmentExpiredCatalogKeepsInstalledPluginsManageable(t *testing.T) {
	_, key := fixture(t)
	ctx := t.Context()
	dir := t.TempDir()
	t.Setenv("BURROW_DEV_PLUGIN_DIR", dir)
	t.Setenv("BURROW_DEV_PLUGIN_CATALOG_ONLY", "1")
	// A local directory with an index can also work without dev.pub.
	r := release("1.0.0")
	path, b := fixturePack(t, key, r, "", false)
	now := time.Now().Unix()
	publish := func(expires int64) {
		index := plugin.Index{Target: r.Target, Issued: now - 100, Expires: expires, Artifacts: []plugin.Artifact{{Release: r, Archive: plugin.File{Name: r.ArchiveName(), Size: int64(len(b)), SHA256: digest(b)}}}}
		if err := os.WriteFile(filepath.Join(dir, plugin.IndexName(r.Target)), sign(t, key, "index", index), 0600); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	publish(now + 600)
	first := New(root, nil, nil)
	if err := first.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	if err := first.Import(WithApproval(ctx, func(Review) bool { return true }), path); err != nil {
		t.Fatal(err)
	}
	publish(now - 1)
	next := New(root, nil, nil)
	if err := next.Initialize(ctx); err != nil {
		t.Fatal("catalog failure blocked management", err)
	}
	if next.CatalogError() == nil {
		t.Fatal("missing catalog warning")
	}
	if !next.Enabled(r.ID) {
		t.Fatal("lost installation")
	}
	if err := next.Change(ctx, r.ID, "disable"); err != nil {
		t.Fatal(err)
	}
	publish(now + 600)
	if err := next.Refresh(ctx, Source{}); err != nil {
		t.Fatal(err)
	}
	if next.CatalogError() != nil {
		t.Fatal("stale catalog warning")
	}
	if err := next.Change(ctx, r.ID, "uninstall"); err != nil {
		t.Fatal(err)
	}
}
