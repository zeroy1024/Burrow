package catalogview

import (
	_ "embed"
	"fmt"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/asset"
)

//go:embed jumpserver.svg
var jumpServerSVG []byte

var (
	jumpServerMark  = ui.MustParseSVG(jumpServerSVG)
	jumpServerColor = ui.Hex("#2B937C")
)

func JumpServerIcon(c *ui.Context) {
	ui.Icon(c, jumpServerMark).Size(32, 32).TextColor(jumpServerColor).PassThrough()
}

func sourceKey(id string) catalogKey {
	return catalogKey{kind: catalogGroupDrag, sourceID: id}
}

func (v *View) sourceByID(id string) asset.Source {
	for _, src := range v.managed.sources {
		if src.ID == id {
			return src
		}
	}
	return asset.Source{}
}

func (v *View) pruneManagedTrees() {
	for id, tree := range v.managedTrees {
		if !tree.live() {
			delete(v.managedTrees, id)
		}
	}
}

func (v *View) sourceGhost(c *ui.Context, id string, returning bool) {
	ink := uikit.Color(v.tokens().Color.Text.Tertiary)
	if v.deps.App.SourceIdentity(id).ID != "" {
		ink = jumpServerColor
	}
	uikit.SiderGroupContents(c, uikit.SiderGroupContentProps{
		Title: v.sourceByID(id).Name, Chevron: chevronIcon, Motion: v.motion(c),
		Expanded: returning && v.managed.id == id, ArrowAnimation: v.catalogDisplaceAnimation(),
		Trailing: func() {
			size := v.tokens().Size.ControlXs
			ui.Box(c).Size(size, size).Center().Children(func() { ui.Icon(c, jumpServerMark).Size(16, 16).TextColor(ink) })
		},
	})
}

func (v *View) openSourceSignIn(src asset.Source) {
	if v.managed.id != src.ID {
		v.selectSource(src.ID)
	}
	if src.OAuth() && !asset.JumpServerOAuth {
		v.editSource(&src, false)
		return
	}
	v.editSource(&src, false)
	v.managed.editor.signIn = true
	v.managed.editor.loginAfterSave = true
}

func (v *View) signInSource(src asset.Source) {
	if v.managed.id != src.ID {
		v.selectSource(src.ID)
	}
	if src.OAuth() && !asset.JumpServerOAuth {
		v.editSource(&src, false)
		return
	}
	if src.OAuth() || src.PasswordSaved {
		v.loginSource("", false)
		return
	}
	v.openSourceSignIn(src)
}

func (v *View) sourceGroup(c *ui.Context, slot catalogSlot, src asset.Source, person asset.Identity) ui.Element {
	open := v.managed.id == src.ID
	t := v.tokens()
	status := locales.T("jmsSignedOut")
	ink := uikit.Color(t.Color.Text.Tertiary)
	if person.ID != "" {
		status = fmt.Sprintf(locales.T("jmsSignedInAs"), person.Name)
		ink = jumpServerColor
	} else if open && v.managed.login {
		status = locales.T("jmsSigningIn")
	} else if v.deps.App.SourceLoginPending(src.ID) {
		status = locales.T("jmsRestoring")
	}
	var action ui.Element
	group := uikit.SiderGroup(c, uikit.SiderGroupProps{
		Key: slot.key, Title: src.Name, Open: &open, Motion: v.motion(c), DeferPresentation: true,
		Trailing: func() {
			action = ui.ButtonBase(c).Key("actions").Size(t.Size.ControlXs, t.Size.ControlXs).Shrink(0).Center().Radius(t.Radius.ControlSm).
				Label(locales.T("messageMoreActionsFor") + src.Name).Description(status)
			target := float32(0)
			if action.Hovered() || action.FocusVisible() || uikit.MenuOpen(action) {
				target = 1
			}
			fade := uikit.Visual(action, "more", target, t.Motion.Duration.Focus)
			if action.Hovered() || action.FocusVisible() {
				action.Background(uikit.Color(t.Color.Surface.ControlStrong))
			}
			action.Children(func() {
				ui.Icon(c, jumpServerMark).Size(16, 16).TextColor(ink).Opacity(1 - fade).PassThrough()
				ui.Icon(c, uikit.IconSVG(uikit.IconMore)).Absolute().TopPercent(50).LeftPercent(50).
					TranslatePercent(-50, -50).Size(t.Size.IconSm, t.Size.IconSm).
					TextColor(uikit.Color(t.Color.Text.Secondary)).Opacity(fade).PassThrough()
			})
		},
	})
	group.Root.Padding(0, 0, 0, 8)
	v.trackCatalogDrag(c, app.ScopeSSH, group.Root, slot)
	dragging := v.state(app.ScopeSSH).catalogDrag != nil
	group.Present(c, uikit.SiderGroupPresentation{DisableToggle: dragging})
	if !dragging {
		uikit.Tip(c, group.Root, status)
		uikit.RowMenuOn(c, group.Root, action, v.sourceMenu(src, person, src.ID == v.managed.id), v.motion(c))
	}
	if group.Toggled {
		if v.managed.id == src.ID {
			v.selectSource("")
		} else {
			v.selectSource(src.ID)
		}
	}
	return group.Root
}

func (v *View) sourceMenu(src asset.Source, person asset.Identity, active bool) []uikit.MenuEntry {
	m := &v.managed
	var menu []uikit.MenuEntry
	if person.ID != "" {
		menu = append(menu, uikit.MenuEntry{ID: "refresh", Label: locales.T("messageRefresh"), Icon: uikit.IconRefresh, Disabled: active && m.busy, OnChoose: func() {
			if !active {
				v.selectSource(src.ID)
				v.showIdentity(person)
				if m.busy {
					return
				}
			}
			v.refreshManaged()
		}})
	}
	if active && person.ID != "" {
		if len(person.Organizations) > 1 {
			orgs := uikit.MenuEntry{ID: "org", Label: locales.T("jmsOrg"), Icon: uikit.IconGlobe, Disabled: m.busy}
			for _, org := range person.Organizations {
				checked := m.org == org.ID
				orgs.Children = append(orgs.Children, uikit.MenuEntry{ID: org.ID, Label: org.Name, Radio: true, Checked: &checked, OnChoose: func() {
					m.org = org.ID
					m.tree = nil
					v.fetchAssets(0)
				}})
			}
			menu = append(menu, orgs)
		}
		dirs := uikit.MenuEntry{ID: "directory", Label: locales.T("jmsDirectory"), Icon: uikit.IconFolder, Disabled: m.busy}
		for _, dir := range []struct {
			value asset.Directory
			label string
		}{
			{asset.All, locales.T("jmsAllAssets")}, {asset.Nodes, locales.T("jmsNodes")}, {asset.Favorites, locales.T("jmsFavorites")}, {asset.Recent, locales.T("jmsRecent")},
		} {
			checked := m.directory == dir.value
			dirs.Children = append(dirs.Children, uikit.MenuEntry{ID: fmt.Sprint(dir.value), Label: dir.label, Radio: true, Checked: &checked, OnChoose: func() {
				m.directory = dir.value
				v.state(app.ScopeSSH).query = ""
				v.fetchAssets(0)
			}})
		}
		menu = append(menu, dirs, uikit.MenuEntry{ID: "separator", Separator: true})
	}
	auth := uikit.MenuEntry{ID: "login", Label: locales.T("jmsLogin"), Icon: uikit.IconKey,
		Disabled: active && m.login || v.deps.App.SourceLoginPending(src.ID),
		OnChoose: func() { v.signInSource(src) }}
	if !v.deps.ExtensionEnabled("jumpserver") && v.deps.OnExtensions != nil {
		auth = uikit.MenuEntry{ID: "extensions", Label: locales.T("extensionManage"), Icon: uikit.IconGrid, OnChoose: v.deps.OnExtensions}
	}
	if person.ID != "" {
		auth = uikit.MenuEntry{ID: "logout", Label: locales.T("jmsLogout"), Icon: uikit.IconPower, OnChoose: func() { v.logoutSource(src.ID) }}
	}
	return append(menu,
		uikit.MenuEntry{ID: "edit", Label: locales.T("jmsEdit"), Icon: uikit.IconEdit, OnChoose: func() { v.editSource(&src, false) }},
		auth,
		uikit.MenuEntry{ID: "remove", Label: locales.T("jmsRemove"), Danger: true, Icon: uikit.IconTrash, OnChoose: func() { v.editSource(&src, true) }},
	)
}
