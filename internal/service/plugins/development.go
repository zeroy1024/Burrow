//go:build burrow_dev_plugins

package plugins

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"

	"github.com/zeroy1024/Burrow/internal/domain/plugin"
	"github.com/zeroy1024/Burrow/internal/infra/localfs"
)

// Only explicit development builds can use a workspace catalog.
// Development installs have a separate registry and never alter production state.
func (m *Manager) Initialize(ctx context.Context) error {
	seed := integrationFixtures() && os.Getenv("BURROW_DEV_PLUGIN_CATALOG_ONLY") != "1"
	if seed {
		ctx = WithApproval(ctx, func(Review) bool { return true })
	}
	if err := m.development(ctx, os.Getenv("BURROW_DEV_PLUGIN_DIR"), seed); err != nil {
		return err
	}
	return nil
}

func (m *Manager) development(ctx context.Context, dir string, seed bool) error {
	if dir == "" {
		return m.Load(ctx)
	}
	if !filepath.IsAbs(dir) {
		return plugin.ErrInvalid
	}
	// A fresh checkout can run the standard host before its first local build.
	// Keep existing installations in their original workspace namespace.
	if !seed {
		if _, err := os.Lstat(dir); os.IsNotExist(err) {
			return m.Load(ctx)
		}
	}
	key, err := localfs.ReadRegularLimited(filepath.Join(dir, "dev.pub"), ed25519.PublicKeySize)
	namespace := hex.EncodeToString(key)
	if os.IsNotExist(err) {
		if _, e := os.Lstat(filepath.Join(dir, plugin.IndexName(plugin.Target()))); e != nil {
			return plugin.ErrInvalid
		}
		namespace = "local-" + hash(dir)
	} else if err != nil || len(key) != ed25519.PublicKeySize {
		return plugin.ErrInvalid
	}
	m.root = filepath.Join(filepath.Dir(m.root), "plugins-dev", namespace)
	if err = m.Load(ctx); err != nil {
		return err
	}
	m.localSource = func(ctx context.Context, name string) (io.ReadCloser, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !localfs.ValidName(name) {
			return nil, plugin.ErrInvalid
		}
		return localfs.OpenFile(filepath.Join(dir, name), os.O_RDONLY, 0)
	}
	if err := m.Refresh(ctx, Source{}); err != nil {
		if seed || ctx.Err() != nil {
			return err
		}
		// The verified store remains available. Only the local catalog failed.
		m.mu.Lock()
		m.catalogErr = err
		m.mu.Unlock()
		return nil
	}
	if !seed {
		return nil
	}
	// Do not re-extract packages on every dev restart, or undo an explicit
	// uninstall. A rebuild may change the bytes without bumping the version.
	for _, a := range m.available {
		r, seen := m.state.Entries[a.ID]
		if seen && (r.Current.Slot == "" || !m.broken[a.ID] && r.Current.DevDigest == a.Archive.SHA256) {
			continue
		}
		if err = m.download(ctx, a, m.localSource, false); err != nil {
			return err
		}
	}
	return nil
}
