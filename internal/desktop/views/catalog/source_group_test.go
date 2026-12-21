package catalogview

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/asset"
)

func TestSourceGroupActionAndFold(t *testing.T) {
	core := newBootedTestApp(t, nil)
	v := New(Deps{App: core, ExtensionEnabled: func(string) bool { return true }})
	t.Cleanup(v.Close)
	if _, err := core.SaveGroup(t.Context(), app.ScopeSSH, "", "Local"); err != nil {
		t.Fatal(err)
	}
	v.managed.sources = []asset.Source{{ID: "a", Name: "Self JMS"}, {ID: "b", Name: "Office JMS"}}
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.BeginFrame(c, app.ScopeSSH)
		uikit.Workspace(c, app.ScopeSSH).Children(func() { v.RenderSidebar(c, app.ScopeSSH) })
	}, 360, 600)
	settle := func() { tt.Advance(time.Second); tt.Frame() }
	settle()
	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %q: %v", label, tt.Texts())
		}
		return r
	}
	site := find("Self JMS")
	find("Office JMS")
	label := locales.T("messageMoreActionsFor") + "Self JMS"
	button := find(label)
	count := find("0")
	if delta := (button.X + button.W/2) - (count.X + count.W/2); delta < -0.5 || delta > 0.5 {
		t.Fatalf("action and count centers differ by %v: %v vs %v", delta, button, count)
	}
	tt.Move(site.X+38, site.Y+site.H/2)
	settle()
	if find(label) != button || find("Self JMS") != site {
		t.Fatal("hover shifted site group")
	}
	tt.ClickAt(button.X+button.W/2, button.Y+button.H/2)
	settle()
	find(locales.T("jmsEdit"))
	if v.managed.id != "" {
		t.Fatal("menu expanded the group")
	}
	tt.Key(0, ui.KeyEscape)
	settle()
	tt.ClickAt(site.X+38, site.Y+site.H/2)
	settle()
	if v.managed.id != "a" {
		t.Fatal("site did not open", tt.Texts())
	}
	find(locales.T("jmsSignedOut"))
	office, local := find("Office JMS"), find("Local")
	slots := v.state(app.ScopeSSH).catalogSlots
	if len(slots) != 3 || slots[2].rect.Y != slots[2].headerRect.Y || local.Y <= office.Y || office.Y <= find(locales.T("jmsSignedOut")).Y {
		t.Fatalf("managed and local rows out of order or drag geometry shifted: %+v", slots)
	}
	if _, ok := tt.Find(locales.T("jmsLogin")); ok {
		t.Fatal("unexpected login button")
	}
	tt.ClickAt(site.X+38, site.Y+site.H/2)
	settle()
	if v.managed.id != "" {
		t.Fatal("site did not collapse")
	}
	find("Office JMS")
	tt.RightClickAt(site.X+38, site.Y+site.H/2)
	settle()
	find(locales.T("jmsLogin"))
	if _, ok := tt.Find(locales.T("jmsLogout")); ok {
		t.Fatal("signed out site exposed logout")
	}
	if err := tt.Click(locales.T("jmsLogin")); err != nil {
		t.Fatal(err)
	}
	settle()
	if !v.managed.editor.signIn || !v.managed.editor.open || v.managed.id != "a" {
		t.Fatal("login for collapsed site did not open")
	}
}

func TestSourceGroupStatus(t *testing.T) {
	v := New(Deps{App: newBootedTestApp(t, nil)})
	t.Cleanup(v.Close)
	who := asset.Identity{ID: "active", Name: "Operator"}
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		ui.Column(c).Fill().Children(func() {
			v.sourceGroup(c, catalogSlot{key: sourceKey("site")}, asset.Source{ID: "site", Name: "Self JMS"}, who).Height(catalogGroupHeight)
		})
	}, 236, 64)
	tt.SetScale(2)
	hasBrand := func() bool {
		tt.Advance(time.Second)
		tt.Frame()
		img := tt.Image()
		for y := 0; y < 52; y++ {
			for x := 380; x < 472; x++ {
				p := img.RGBAAt(x, y)
				if int(p.G)-int(p.R) > 50 && p.B > p.R {
					return true
				}
			}
		}
		return false
	}
	if !hasBrand() {
		t.Fatal("signed-in mark missing")
	}
	tt.Move(80, 12)
	if !hasBrand() {
		t.Fatal("hovering the title hid the site icon")
	}
	button, ok := tt.Find(locales.T("messageMoreActionsFor") + "Self JMS")
	if !ok {
		t.Fatal("missing site actions")
	}
	tt.Move(button.X+1, button.Y+button.H/2)
	if hasBrand() {
		t.Fatal("mark still visible over actions")
	}
	tt.Move(80, 12)
	if !hasBrand() {
		t.Fatal("mark did not return")
	}
	who = asset.Identity{}
	if hasBrand() {
		t.Fatal("signed-out mark still colored")
	}
}

func TestSourceSessionMenu(t *testing.T) {
	v := New(Deps{App: newBootedTestApp(t, nil)})
	t.Cleanup(v.Close)
	src := asset.Source{ID: "site", Name: "Self JMS"}
	for _, identity := range []string{"", "user"} {
		person := asset.Identity{ID: identity, Organizations: []asset.Organization{{ID: "one"}, {ID: "two"}}}
		for _, active := range []bool{false, true} {
			found := 0
			for _, entry := range v.sourceMenu(src, person, active) {
				if !entry.Separator && entry.Icon == "" {
					t.Fatalf("missing icon for %s", entry.ID)
				}
				if entry.ID == "login" || entry.ID == "logout" {
					found++
					if (entry.ID == "login") != (identity == "") || entry.Disabled {
						t.Fatalf("wrong session action: %+v", entry)
					}
				}
			}
			if found != 1 {
				t.Fatalf("expected exactly one sign-in/out action, got %d", found)
			}
		}
	}
}

func TestSourceRootDrag(t *testing.T) {
	core := newBootedTestApp(t, nil)
	scope := app.ScopeSSH
	local, err := core.SaveGroup(t.Context(), scope, "", "Local")
	if err != nil {
		t.Fatal(err)
	}
	src, err := core.SaveSource(t.Context(), asset.Source{Site: "https://example.invalid/jms", Name: "Self JMS", Gateway: app.DirectGateway})
	if err != nil {
		t.Fatal(err)
	}
	host := &catalogFrameHost{pending: make(chan func(), 16)}
	v := New(Deps{App: core, Host: host, ExtensionEnabled: func(string) bool { return false }, OnExtensions: func() {}})
	t.Cleanup(v.Close)
	v.LoadSources()
	page := v.state(scope)
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.BeginFrame(c, scope)
		ui.Column(c).Fill().Children(func() {
			uikit.Workspace(c, scope).Children(func() { v.RenderSidebar(c, scope) })
			v.RenderDragOverlay(c, scope)
		})
	}, 400, 640)
	settle := func() {
		for range 75 {
			tt.Advance(16 * time.Millisecond)
		}
		tt.Frame()
	}
	tt.Frame()
	settle()
	siteKey, localKey := sourceKey(src.ID), catalogGroupKey(local.ID)
	check := func(first, second catalogKey) {
		t.Helper()
		if slots := page.catalogSlots; len(slots) != 2 || slots[0].key != first || slots[1].key != second || slots[1].indent != 0 {
			t.Fatalf("unexpected root order: %+v", slots)
		}
	}
	drag := func(from, to int, cancel bool) {
		t.Helper()
		a, b := page.catalogSlots[from].rect, page.catalogSlots[to].rect
		x, y := a.X+50, b.Y+b.H/2
		tt.Move(x, a.Y+a.H/2)
		tt.Press(x, a.Y+a.H/2)
		tt.Move(x, y)
		for range 5 {
			tt.Advance(16 * time.Millisecond)
		}
		if page.catalogDrag == nil || !page.catalogSlots[to].placeholder {
			t.Fatalf("missing preview: %+v %+v", page.catalogDrag, page.catalogSlots)
		}
		if cancel {
			tt.Key(0, ui.KeyEscape)
		}
		tt.Release(x, y)
		v.Wait()
		host.drain()
		settle()
	}
	check(siteKey, localKey)
	drag(0, 1, false)
	check(localKey, siteKey)
	v.sourceOrder = nil
	v.LoadSources()
	settle()
	check(localKey, siteKey)
	drag(1, 0, true)
	check(localKey, siteKey)
	drag(0, 1, false)
	check(siteKey, localKey)
	if v.managed.id != "" {
		t.Fatal("drag toggled site")
	}
	v.selectSource(src.ID)
	settle()
	drag(0, 1, false)
	check(localKey, siteKey)
	if v.managed.id != src.ID {
		t.Fatal("expanded site folded after drag")
	}
	drag(1, 0, false)
	check(siteKey, localKey)
	if _, ok := tt.AccessByRole(ui.RoleStatus, locales.T("jmsExtensionInactive")); !ok || tt.HasText(locales.T("extensionManage")) {
		t.Fatal("expected a passive extension status in the site body", tt.Texts())
	}
	slots := page.catalogSlots
	if id, _ := catalogHostTarget(slots, ui.Point{X: 50, Y: slots[0].rect.Y + catalogGroupHeight + 6}); id != "" {
		t.Fatal("site body accepted a local host")
	}
	if slots[1].rect.Y != slots[1].headerRect.Y {
		t.Fatalf("incorrect geometry after restoring site: %+v", slots)
	}

}

func TestSidebarAddMenuSeparatesJumpServer(t *testing.T) {
	core := newBootedTestApp(t, nil)
	for _, enabled := range []bool{false, true} {
		v := New(Deps{App: core, ExtensionEnabled: func(id string) bool {
			return enabled && id == "jumpserver"
		}})
		t.Cleanup(v.Close)
		tt := ui.NewTester(func(c *ui.Context) {
			uikit.Install(c)
			v.BeginFrame(c, app.ScopeSSH)
			uikit.Workspace(c, app.ScopeSSH).Children(func() { v.RenderSidebar(c, app.ScopeSSH) })
		}, 500, 600)
		if err := tt.Click(locales.T("commonAdd")); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
		group, g := tt.Find(locales.T("messageNewGroup"))
		host, h := tt.Find(locales.T("messageAddHost"))
		jms, j := tt.Find(locales.T("jmsAdd"))
		if !g || !h || j != enabled {
			t.Fatalf("unexpected menu for JumpServer enabled=%t: %v", enabled, tt.Texts())
		}
		step := host.Y - group.Y
		if step <= 0 || (enabled && jms.Y-host.Y <= step) {
			t.Fatalf("unexpected row spacing: group=%v host=%v jms=%v", group, host, jms)
		}
	}
}
