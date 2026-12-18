package shell

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	settingsview "github.com/zeroy1024/Burrow/internal/desktop/views/settings"
)

func TestPluginSettingsAndDefaultAddMenu(t *testing.T) {
	t.Setenv("BURROW_DEV_PLUGIN_DIR", "")
	s := newTestShell(t, t.TempDir())
	queue, drain := newTestUIQueue()
	s.uiDispatch = queue
	if err := s.core.Boot(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.observeLifecycle()
	s.splash.dismiss()
	view := ui.NewTester(s.view, 1120, 800)
	step := func() { drain(); view.Advance(400 * time.Millisecond); view.Frame() }
	step()
	click := func(key string) {
		t.Helper()
		if err := view.Click(locales.T(key)); err != nil {
			t.Fatal(key, err, view.Texts())
		}
		step()
	}
	click("commonAdd")
	if view.HasText(locales.T("jmsAdd")) {
		t.Fatal("uninstalled JumpServer visible")
	}
	view.Key(0, ui.KeyEscape)
	step()
	s.openSettingsCategory(settingsview.CategoryPlugins)
	s.settings.Wait()
	step()
	if s.settings.Category() != settingsview.CategoryPlugins {
		t.Fatal("wrong settings category")
	}
	for _, info := range s.core.Plugins() {
		if info.Installed || info.Running != 0 || !view.HasText(info.Name) {
			t.Fatal("unexpected default state", info.Name, view.Texts())
		}
	}
	for _, key := range []string{"pluginImport", "pluginRefresh", "pluginInstall"} {
		if !view.HasText(locales.T(key)) {
			t.Fatal("missing action", key)
		}
	}
	click("pluginInstalled")
	if view.HasText("WireGuard") || !view.HasText(locales.T("pluginsEmpty")) {
		t.Fatal("empty filter", view.Texts())
	}
	click("pluginUpdates")
	if !view.HasText(locales.T("pluginsNoUpdates")) {
		t.Fatal("updates filter", view.Texts())
	}
	click("pluginAll")
	if !view.HasText("WireGuard") {
		t.Fatal("failed to restore all plugins")
	}
}
