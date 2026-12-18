package settingsview

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
)

func TestPluginPermissionScopes(t *testing.T) {
	declared := []string{"route", "credentials", "clipboard", "future.scope"}
	view := ui.NewTester(func(c *ui.Context) { permissionList(c, declared) }, 400, 600)
	view.Frame()
	for _, label := range []string{locales.T("pluginAccessRoute"), locales.T("pluginAccessCredentials"), locales.T("pluginAccessClipboard"), "future.scope"} {
		if !view.HasText(label) {
			t.Fatal("missing scope", label, view.Texts())
		}
	}
	declared = nil
	view.Frame()
	if !view.HasText(locales.T("pluginNoAccess")) || view.HasText(locales.T("pluginAccessRoute")) {
		t.Fatal(view.Texts())
	}
}
