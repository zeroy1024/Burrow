//go:build !burrow_dev_plugins

package plugins

import (
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
)

func TestProductionIgnoresDevelopmentCatalog(t *testing.T) {
	root, dev := t.TempDir(), t.TempDir()
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dev, "dev.pub"), pub, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BURROW_DEV_PLUGIN_DIR", dev)
	t.Setenv("BURROW_DEV_PLUGIN_CATALOG_ONLY", "1")
	m := New(root, nil, nil)
	if err = m.Initialize(t.Context()); err != nil {
		t.Fatal(err)
	}
	file, _ := fixturePack(t, key, release("1.0.0"), "", false)
	var review *Review
	if err = m.Import(t.Context(), file); !errors.As(err, &review) || m.Enabled(plugin.Tailscale) {
		t.Fatal("import skipped explicit consent", err)
	}
	review.Discard()
	if m.localSource != nil || m.root != filepath.Join(root, "plugins") {
		t.Fatal("development override reached production")
	}
}
