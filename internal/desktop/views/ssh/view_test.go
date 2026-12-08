package sshview

import (
	"context"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	svccatalog "github.com/zeroy1024/Burrow/internal/service/catalog"
)

func TestViewPublicLifecycleWorkspaceSnapshotAndCloseByProfile(t *testing.T) {
	var saveCount, dirtyCount int
	v := New(Deps{
		ThemeEnv:      func() host.ThemeEnv { return host.ThemeEnv{ReduceMotion: "on"} },
		SaveWorkspace: func() { saveCount++ },
		OnDirty:       func() { dirtyCount++ },
	})
	t.Cleanup(v.Close)

	// Seed a saved SSH host in the view's catalog.
	grp, err := v.catalogSvc().UpsertGroup(svccatalog.ScopeSSH, "", "Prod")
	if err != nil {
		t.Fatal(err)
	}
	ep1 := profile.Endpoint{
		Config: profile.Config{ID: "host-1", Auth: "agent"},
		Name:   "prod-web",
		Host:   "192.0.2.10",
		Port:   22,
		User:   "ops",
	}
	if _, err := v.catalogSvc().UpsertHost(svccatalog.HostRecord{ID: ep1.ID, Endpoint: ep1}, grp.ID); err != nil {
		t.Fatal(err)
	}

	v.OpenHost("host-1")
	if v.TabCount() != 1 || v.ActiveTabIndex() != 0 {
		t.Fatalf("after OpenHost: tabs=%d active=%d", v.TabCount(), v.ActiveTabIndex())
	}
	if v.OpenTabCountForHost("host-1") != 1 {
		t.Fatalf("OpenTabCountForHost = %d, want 1", v.OpenTabCountForHost("host-1"))
	}

	// Open a temporary ad-hoc endpoint with one-time password.
	v.OpenEndpoint(profile.Endpoint{
		Name: "quick-box",
		Host: "192.0.2.99",
		Port: 2222,
		User: "root",
	}, "secret-once")
	if v.TabCount() != 2 || v.ActiveTabIndex() != 1 {
		t.Fatalf("after OpenEndpoint: tabs=%d active=%d", v.TabCount(), v.ActiveTabIndex())
	}

	// Render full view, titlebar tabs, actions, overlay, and modals without panic.
	v.ToggleStatus()
	v.ToggleForwards()
	if !v.StatusVisible() || !v.ForwardsVisible() {
		t.Fatalf("expected status and forwards visible: status=%v forwards=%v", v.StatusVisible(), v.ForwardsVisible())
	}
	tester := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.BeginFrame(c, ui.Point{}, true)
		ui.Column(c).Fill().Children(func() {
			uikit.TitleBar(c).Children(func() {
				v.RenderTabs(c)
				uikit.TitleBarActions(c).Children(func() { v.RenderTitleBarActions(c) })
			})
			v.Render(c)
		})
		v.RenderDragOverlay(c)
		v.RenderModals(c)
	}, 1100, 700)
	tester.Advance(32 * time.Millisecond)

	// Split active pane, toggle zoom, snapshot, and restore into a second isolated view.
	v.SplitActivePane(false)
	if v.currentTab().Root.Count() != 2 {
		t.Fatalf("after SplitActivePane: pane count = %d, want 2", v.currentTab().Root.Count())
	}
	v.ToggleZoom()
	if !v.currentTab().Maximized {
		t.Fatal("ToggleZoom did not maximize split tab")
	}

	snap := v.WorkspaceSnapshot()
	if len(snap.Tabs) != 2 || snap.ActiveSSH != 1 || len(snap.Connections) == 0 {
		t.Fatalf("unexpected workspace snapshot: tabs=%d active=%d conns=%d", len(snap.Tabs), snap.ActiveSSH, len(snap.Connections))
	}

	v2 := New(Deps{})
	t.Cleanup(v2.Close)
	grp2, _ := v2.catalogSvc().UpsertGroup(svccatalog.ScopeSSH, "", "Prod")
	_, _ = v2.catalogSvc().UpsertHost(svccatalog.HostRecord{ID: ep1.ID, Endpoint: ep1}, grp2.ID)
	v2.RestoreWorkspace(snap)
	if v2.TabCount() != 2 || v2.ActiveTabIndex() != 1 || v2.currentTab().Root.Count() != 2 || !v2.currentTab().Maximized {
		t.Fatalf("restored workspace mismatch: tabs=%d active=%d panes=%d max=%v",
			v2.TabCount(), v2.ActiveTabIndex(), v2.currentTab().Root.Count(), v2.currentTab().Maximized)
	}

	// CloseByProfile removes only non-temporary sessions matching host-1.
	v2.CloseByProfile("host-1")
	if v2.TabCount() != 1 || v2.OpenTabCountForHost("host-1") != 0 {
		t.Fatalf("after CloseByProfile(host-1): tabs=%d host1=%d", v2.TabCount(), v2.OpenTabCountForHost("host-1"))
	}

	// ClearTransientGestures and SyncTerminalConfig must succeed cleanly.
	v2.ClearTransientGestures()
	v2.SyncTerminalConfig()
	if saveCount == 0 || dirtyCount == 0 {
		t.Fatalf("expected save and dirty callbacks to fire: save=%d dirty=%d", saveCount, dirtyCount)
	}
}

func TestForwardPersistAddsAndRollsBackOnSaveError(t *testing.T) {
	saveErr := error(nil)
	v := New(Deps{
		SaveCatalog: func(context.Context) error { return saveErr },
	})
	t.Cleanup(v.Close)

	grp, err := v.catalogSvc().UpsertGroup(svccatalog.ScopeSSH, "", "Prod")
	if err != nil {
		t.Fatal(err)
	}
	ep := profile.Endpoint{
		Config: profile.Config{ID: "fwd-host", Auth: "agent"},
		Name:   "fwd-box",
		Host:   "192.0.2.20",
		Port:   22,
		User:   "ops",
	}
	if _, err := v.catalogSvc().UpsertHost(svccatalog.HostRecord{ID: ep.ID, Endpoint: ep}, grp.ID); err != nil {
		t.Fatal(err)
	}
	rule := profile.ForwardRule{
		ID:         "r-1",
		Name:       "DB",
		ListenHost: "127.0.0.1",
		LocalPort:  15432,
		TargetHost: "127.0.0.1",
		TargetPort: 5432,
	}

	done := make(chan error, 1)
	v.persistForward(ep, nil, &rule, func(err error) { done <- err })
	if err := <-done; err != nil {
		t.Fatalf("persistForward save failed: %v", err)
	}
	if got := v.savedForwardRules(ep); len(got) != 1 || got[0].ID != "r-1" {
		t.Fatalf("savedForwardRules = %+v, want [r-1]", got)
	}

	// Failed save rolls back catalog state cleanly.
	saveErr = os.ErrPermission
	rule2 := rule
	rule2.ID = "r-2"
	rule2.LocalPort = 15433
	v.persistForward(ep, nil, &rule2, func(err error) { done <- err })
	if err := <-done; err != os.ErrPermission {
		t.Fatalf("persistForward error = %v, want ErrPermission", err)
	}
	if got := v.savedForwardRules(ep); len(got) != 1 || got[0].ID != "r-1" {
		t.Fatalf("savedForwardRules after rollback = %+v, want [r-1]", got)
	}
}

func TestStrictImportBoundaries(t *testing.T) {
	const modulePrefix = "github.com/zeroy1024/Burrow/"
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Clean(name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, spec := range file.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("unquote %s: %v", name, err)
			}
			if imp == "github.com/egoist/mygo" || strings.HasPrefix(imp, "github.com/egoist/mygo/transfer") {
				t.Errorf("%s imports disallowed root mygo package %q", name, imp)
			}
			if !strings.HasPrefix(imp, modulePrefix) {
				continue
			}
			rel := strings.TrimPrefix(imp, modulePrefix)
			switch {
			case rel == "internal/desktop",
				rel == "internal/desktop/shell",
				strings.HasPrefix(rel, "internal/desktop/views/"):
				t.Errorf("%s imports forbidden package %q", name, rel)
			}
		}
	}
}
