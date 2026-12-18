//go:build pluginintegration && burrow_dev_plugins

package plugins

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/zeroy1024/Burrow/internal/domain/errcode"
	"github.com/zeroy1024/Burrow/internal/domain/plugin"
)

func TestSignedWorkerLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if os.Getenv("BURROW_DEV_PLUGIN_DIR") == "" {
		t.Fatal("missing test catalog")
	}
	m := New(t.TempDir(), nil, nil)
	if err := m.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	defer m.StopAll()
	if err := m.Refresh(ctx, Source{}); err != nil {
		t.Fatal(err)
	}
	ids := plugin.IDs()
	if os.Getenv("BURROW_TEST_WITHOUT_NATIVE_MESH") == "1" {
		ids = []string{plugin.WireGuard, plugin.Tailscale, plugin.JumpServer, plugin.RDP, plugin.VNC}
	}
	for _, info := range m.List(false) {
		if !slices.Contains(ids, info.ID) {
			if info.Installed || info.Latest != "" {
				t.Fatal("unexpected package", info.ID)
			}
			continue
		}
		if !info.Enabled || info.Running != 0 || info.Update || info.DownloadBytes == 0 {
			t.Fatal("invalid initial state", info)
		}
		if err := m.Change(ctx, info.ID, "uninstall"); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range ids {
		t.Run(id, func(t *testing.T) {
			if err := m.Download(WithApproval(ctx, func(Review) bool { return true }), id, Source{}); err != nil {
				t.Fatal(err)
			}
			for _, info := range m.List(false) {
				if info.Installed != (info.ID == id) || info.Running != 0 {
					t.Fatal("installation activated another plugin", info)
				}
			}
			if err := m.Change(ctx, id, "disable"); err != nil {
				t.Fatal(err)
			}
			if _, err := m.Start(ctx, id, nil); !errcode.IsCode(err, "pluginDisabled") {
				t.Fatal("disabled plugin started", err)
			}
			if err := m.Change(ctx, id, "enable"); err != nil {
				t.Fatal(err)
			}
			if id == plugin.WireGuard && runtime.GOOS != "windows" {
				v := m.state.Entries[id].Current
				path := filepath.Join(m.root, v.Slot, m.available[id].Executable())
				if err := os.Chmod(path, 0600); err != nil {
					t.Fatal(err)
				}
				if proc, err := m.Start(ctx, id, nil); err == nil || !errors.Is(err, os.ErrPermission) || !m.Enabled(id) || len(m.running[id]) != 0 {
					t.Fatal("temporary launch failure damaged installation", proc, err)
				}
				if err := os.Chmod(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			p, err := m.Start(ctx, id, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := m.Change(ctx, id, "uninstall"); !errors.Is(err, plugin.ErrBusy) {
				t.Fatal("busy instance replaced", err)
			}
			if id == plugin.ZeroTier {
				if _, err = m.Start(ctx, id, nil); err == nil {
					t.Fatal("second ZeroTier identity admitted")
				}
			}
			p.Stop()
			p, err = m.Start(ctx, id, nil)
			if err != nil {
				t.Fatal("immediate restart", err)
			}
			if id == plugin.JumpServer {
				child, err := os.FindProcess(p.PID())
				if err != nil {
					t.Fatal(err)
				}
				if err = child.Kill(); err != nil {
					t.Fatal(err)
				}
				_ = child.Release()
				select {
				case <-p.Exited():
				case <-ctx.Done():
					t.Fatal("orphan worker")
				}
			} else {
				m.StopAll()
			}
			if err = m.Change(ctx, id, "uninstall"); err != nil {
				t.Fatal("unreleased process", err)
			}
		})
	}
}

func TestSignedSubsetRebuild(t *testing.T) {
	ctx := WithApproval(t.Context(), func(Review) bool { return true })
	dir := t.TempDir()
	m := New(dir, nil, nil)
	if err := m.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	wg := m.state.Entries[plugin.WireGuard]
	if !m.Enabled(plugin.WireGuard) || !m.Enabled(plugin.JumpServer) {
		t.Fatal("expected full installation")
	}
	if err := m.Change(ctx, plugin.Tailscale, "disable"); err != nil {
		t.Fatal(err)
	}
	if err := m.Change(ctx, plugin.RDP, "uninstall"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BURROW_DEV_PLUGIN_DIR", os.Getenv("BURROW_TEST_SUBSET_DIR"))
	next := New(dir, nil, nil)
	if err := next.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	defer next.StopAll()
	if len(next.available) != 1 || !next.Enabled(plugin.JumpServer) || !next.Enabled(plugin.WireGuard) || next.state.Entries[plugin.WireGuard] != wg {
		t.Fatal("partial build changed another installation")
	}
	if !errcode.IsCode(next.Check(plugin.Tailscale), "pluginDisabled") || !errcode.IsCode(next.Check(plugin.RDP), "pluginMissing") {
		t.Fatal("activation state lost")
	}
	p, err := next.Start(ctx, plugin.WireGuard, nil)
	if err != nil {
		t.Fatal("previously installed worker failed", err)
	}
	p.Stop()
}
