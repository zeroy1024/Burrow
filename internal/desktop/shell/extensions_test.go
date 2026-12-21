package shell

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	settingsview "github.com/zeroy1024/Burrow/internal/desktop/views/settings"
	"github.com/zeroy1024/Burrow/internal/domain/extension"
)

func TestExtensionSettingsAndDefaultAddMenu(t *testing.T) {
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

	// On fresh install JumpServer is disabled by default so Add menu hides jmsAdd.
	click("commonAdd")
	if view.HasText(locales.T("jmsAdd")) {
		t.Fatal("disabled JumpServer unexpectedly visible in Add menu")
	}
	view.Key(0, ui.KeyEscape)
	step()

	// Legacy "plugins" category ID maps to CategoryExtensions.
	if cat, ok := settingsview.CategoryByID("plugins"); !ok || cat != settingsview.CategoryExtensions {
		t.Fatalf("CategoryByID(plugins) = (%v, %v), want CategoryExtensions", cat, ok)
	}

	s.openSettingsCategory(settingsview.CategoryExtensions)
	s.settings.Wait()
	step()
	if s.settings.Category() != settingsview.CategoryExtensions {
		t.Fatal("wrong settings category")
	}
	if !view.HasText(locales.T("gatewayTunnelsAndNetworks")) || !view.HasText(locales.T("extensionsCategoryBastion")) {
		t.Fatalf("missing extension category headers: %v", view.Texts())
	}
	for _, info := range s.core.Extensions() {
		if info.Enabled || info.Active != 0 || !view.HasText(info.Name) {
			t.Fatalf("unexpected default extension state: %+v texts=%v", info, view.Texts())
		}
	}

	// Enabling JumpServer immediately makes jmsAdd visible in SSH Add menu.
	if err := s.core.SetExtensionEnabled(t.Context(), extension.JumpServer, true); err != nil {
		t.Fatal(err)
	}
	s.SwitchSection(desktophost.SectionSSH)
	step()
	click("commonAdd")
	if !view.HasText(locales.T("jmsAdd")) {
		t.Fatalf("enabled JumpServer missing from Add menu: %v", view.Texts())
	}
}
