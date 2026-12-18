//go:build pluginintegration && burrow_dev_plugins

package shell

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	settingsview "github.com/zeroy1024/Burrow/internal/desktop/views/settings"
	"github.com/zeroy1024/Burrow/internal/domain/plugin"
)

func TestSignedPluginSettings(t *testing.T) {
	t.Run("catalog-recovery", testPluginCatalogRecovery)
	for _, mode := range []string{"preinstalled", "catalog"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("BURROW_DEV_PLUGIN_CATALOG_ONLY", "0")
			if mode == "catalog" {
				t.Setenv("BURROW_DEV_PLUGIN_CATALOG_ONLY", "1")
			}
			testSignedPluginSettings(t, mode == "catalog")
		})
	}
}

func testSignedPluginSettings(t *testing.T, catalogOnly bool) {
	s := newTestShell(t, t.TempDir())
	dispatch, drain := newTestUIQueue()
	s.uiDispatch = dispatch
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.core.PluginLoadError(); err != nil {
		t.Fatal(err)
	}
	s.observeLifecycle()
	s.splash.dismiss()
	s.openSettingsCategory(settingsview.CategoryPlugins)
	view := ui.NewTester(s.view, 1100, 960)
	step := func() { drain(); view.Advance(400 * time.Millisecond); view.Frame() }
	settle := func() { step(); s.settings.Wait(); step(); step() }
	click := func(label string) {
		t.Helper()
		if err := view.Click(label); err != nil {
			t.Fatal("action", label, err, view.Texts())
		}
		settle()
	}
	settle()
	active := func(id string) bool { return s.core.PluginEnabled(id) }
	if catalogOnly {
		partial := os.Getenv("BURROW_TEST_WITHOUT_NATIVE_MESH") == "1"
		for _, item := range s.core.Plugins() {
			omitted := partial && (item.ID == plugin.EasyTier || item.ID == plugin.ZeroTier)
			if item.Installed || item.Running != 0 || (item.Latest == "") != omitted || item.Unavailable != omitted {
				t.Fatal("unexpected entry in empty registry", item)
			}
		}
		if view.HasText(locales.T("pluginUnavailable")) != partial {
			t.Fatal("incorrect catalog availability", view.Texts())
		}
		click(locales.T("pluginRefresh"))
		click(locales.T("pluginInstall"))
		for _, key := range []string{"pluginReviewTitle", "pluginAccessAuthGroup", "pluginAccessNetworkGroup", "pluginAccessNetwork", "pluginReviewNote"} {
			if !view.HasText(locales.T(key)) {
				t.Fatal("missing review content", key, view.Texts())
			}
		}
		click(locales.T("pluginIntegrity"))
		if !view.HasText(locales.T("pluginManifestDigest")) {
			t.Fatal("missing manifest digest", view.Texts())
		}
		click(locales.T("pluginIntegrity"))
		click(locales.T("commonCancel"))
		if active(plugin.WireGuard) {
			t.Fatal("installed after cancel")
		}
		// Install in display order so the next available row owns the first Install button.
		var installed []string
		for _, item := range s.core.Plugins() {
			if item.Unavailable {
				continue
			}
			click(locales.T("pluginInstall"))
			if !view.HasText(locales.T("pluginDeclared")) {
				t.Fatal("missing permissions", view.Texts())
			}
			click(locales.T("pluginAgree"))
			if !active(item.ID) {
				t.Fatal("local installation failed", item.ID, view.Texts())
			}
			installed = append(installed, item.ID)
			t.Log("installed", item.Name, item.Latest)
		}
		for _, item := range s.core.Plugins() {
			if item.Running != 0 || item.Update || item.Installed == item.Unavailable {
				t.Fatal("unexpected state after local installs", item)
			}
		}
		for _, id := range installed {
			click(locales.Named("pluginActions", "name", plugin.Name(id)))
			click(locales.T("pluginUninstall"))
			click(locales.T("pluginUninstall"))
			if active(id) {
				t.Fatal("uninstall failed", id)
			}
			t.Log("uninstalled", id)
		}
		click(locales.T("pluginRefresh"))
		for _, item := range s.core.Plugins() {
			if item.Installed || item.Running != 0 || item.Bytes != 0 {
				t.Fatal("refresh restored an uninstalled plugin", item)
			}
		}
		return
	}
	if !active(plugin.WireGuard) || !active(plugin.JumpServer) {
		t.Fatal("expected local test catalog")
	}
	click(locales.Named("pluginActions", "name", "WireGuard"))
	click(locales.T("pluginDetails"))
	if !view.HasText(locales.T("pluginNoUse")) {
		t.Fatal(view.Texts())
	}
	click(locales.T("commonClose"))
	click(locales.T("pluginDisable"))
	if s.settings.ActiveModal() != "plugin-dialog" {
		t.Fatal("disable did not confirm")
	}
	click(locales.T("commonCancel"))
	if !active(plugin.WireGuard) {
		t.Fatal("cancel disabled the plugin")
	}
	click(locales.T("pluginDisable"))
	click(locales.T("pluginDisable"))
	if active(plugin.WireGuard) {
		t.Fatal("disable failed")
	}
	click(locales.T("pluginEnable"))
	if !active(plugin.WireGuard) {
		t.Fatal("enable failed")
	}
	click(locales.Named("pluginActions", "name", "WireGuard"))
	click(locales.T("pluginUninstall"))
	click(locales.T("pluginUninstall"))
	if active(plugin.WireGuard) || !active(plugin.JumpServer) {
		t.Fatal("removal was not independent")
	}
	click(locales.T("pluginRefresh"))
	click(locales.T("pluginInstall"))
	if !view.HasText(locales.T("pluginDeclared")) {
		t.Fatal("missing permissions", view.Texts())
	}
	click(locales.T("pluginAgree"))
	if !active(plugin.WireGuard) {
		t.Fatal("reinstall failed", view.Texts())
	}
	for _, item := range s.core.Plugins() {
		if item.Running != 0 {
			t.Fatal("management started a worker", item)
		}
	}
}

// Exercise the UI with a real signed development package. Only the temporary
// copy of the catalog and archive is changed.
func testPluginCatalogRecovery(t *testing.T) {
	source, dir := os.Getenv("BURROW_DEV_PLUGIN_DIR"), t.TempDir()
	copyAsset := func(name string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(source, name))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	copyAsset("dev.pub")
	t.Setenv("BURROW_DEV_PLUGIN_DIR", dir)
	t.Setenv("BURROW_DEV_PLUGIN_CATALOG_ONLY", "1")
	s := newTestShell(t, t.TempDir())
	queue, drain := newTestUIQueue()
	s.uiDispatch = queue
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.observeLifecycle()
	s.splash.dismiss()
	s.openSettingsCategory(settingsview.CategoryPlugins)
	view := ui.NewTester(s.view, 1100, 960)
	step := func() { drain(); view.Advance(400 * time.Millisecond); view.Frame() }
	settle := func() { step(); s.settings.Wait(); step(); step() }
	click := func(key string) {
		t.Helper()
		if err := view.Click(locales.T(key)); err != nil {
			t.Fatal(key, err, view.Texts())
		}
		settle()
	}
	settle()
	if s.core.PluginLoadError() != nil || !view.HasText(locales.T("pluginCatalogFailed")) {
		t.Fatal("missing recoverable warning", view.Texts())
	}
	copyAsset(plugin.IndexName(plugin.Target()))
	click("pluginRefresh")
	if view.HasText(locales.T("pluginCatalogFailed")) {
		t.Fatal("stale warning", view.Texts())
	}
	var archive string
	for _, item := range s.core.Plugins() {
		if item.ID == plugin.WireGuard && item.Latest != "" {
			archive = plugin.Release{ID: item.ID, Target: plugin.Target(), Version: item.Latest}.ArchiveName()
		}
	}
	if archive == "" {
		t.Fatal("no WireGuard package after refresh")
	}
	copyAsset(archive)
	click("pluginInstall")
	if !view.HasText(locales.T("pluginReviewTitle")) {
		t.Fatal(view.Texts())
	}
	path := filepath.Join(dir, archive)
	if err := os.Rename(path, path+".offline"); err != nil {
		t.Fatal(err)
	}
	click("pluginAgree")
	if !s.core.PluginEnabled(plugin.WireGuard) {
		t.Fatal("confirmation needed a second fetch", view.Texts())
	}
}
