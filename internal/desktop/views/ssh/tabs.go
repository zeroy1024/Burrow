package sshview

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/app"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
)

// RenderTabs builds the SSH session tab strip, new-session dropdown menu, and
// tab-strip drag/drop target for the title bar.
func (v *View) RenderTabs(c *ui.Context) {
	tabs := uikit.SessionTabs(c, uikit.SessionTabsProps{
		Scroll:    &v.tabScroll,
		ScrollKey: "session-tabs",
		Motion:    v.motion(c),
		StripInput: func(ev ui.InputEvent) bool {
			if ev.Kind == ui.InputPointerDown && ev.Button == 0 {
				v.tabPress = ui.Point{X: ev.X, Y: ev.Y}
			}
			return false
		},
		BuildTabs: func(list ui.Element) {
			var pendingAction func()
			for i, tab := range v.tabs.Items {
				if action := v.tabButton(c, list, i, tab); action != nil {
					pendingAction = action
				}
			}
			if pendingAction != nil {
				pendingAction()
			}
		},
		BuildAdd: func() { v.titleBarAddMenu(c) },
	})
	v.tabStripTarget(c, tabs)
	if tabs.Select >= 0 {
		v.selectTab(tabs.Select)
	}
}

// RenderTitleBarActions builds the SSH title-bar action buttons (port
// forwarding dock toggle with active dot, and server monitoring sidebar toggle).
func (v *View) RenderTitleBarActions(c *ui.Context) {
	if !v.supportsSSHControls() {
		if tab := v.currentTab(); tab != nil && tab.Focused != nil {
			if tab.Focused.managed != nil {
				v.managedActions(c, tab.Focused)
			}
			if tab.Focused.desktop != nil {
				v.desktopActions(c, tab.Focused)
			}
		}
		return
	}
	v.forwardToggle(c)
	uikit.IconButton(c, uikit.IconSVG(uikit.IconActivity), uikit.IconButtonProps{
		Key:     locales.T("messageServerMonitoring"),
		Label:   locales.T("messageServerMonitoring"),
		Variant: uikit.IconOnWindow,
		On:      &v.statusVisible,
	}).Expanded(v.statusVisible)
}

func (v *View) titleBarAddMenu(c *ui.Context) {
	var snap app.CatalogSnapshot
	if v.deps.App != nil {
		snap = v.deps.App.CatalogSnapshot()
	}
	hostByID := make(map[string]app.HostRecord, len(snap.Hosts))
	for _, rec := range snap.Hosts {
		hostByID[rec.ID] = rec
	}
	var menu []uikit.MenuEntry
	tree := app.IndexGroups(snap.Groups)
	for _, group := range tree.Ordered {
		if group.Scope != app.ScopeSSH {
			continue
		}
		entry := uikit.MenuEntry{ID: "group-" + group.ID, Label: tree.Path[group.ID]}
		for _, id := range group.HostIDs {
			rec, ok := hostByID[id]
			if !ok || !profile.IsRemote(rec.Endpoint.Protocol) {
				continue
			}
			hostID := id
			entry.Children = append(entry.Children, uikit.MenuEntry{
				ID:       "host-" + hostID,
				Label:    rec.Endpoint.Name,
				OnChoose: func() { v.OpenHost(hostID) },
			})
		}
		entry.Disabled = len(entry.Children) == 0
		menu = append(menu, entry)
	}
	label := locales.T("messageNewSession")
	add := uikit.IconButton(c, uikit.IconSVG(uikit.IconPlus), uikit.IconButtonProps{
		Key:     label,
		Label:   label,
		Variant: uikit.IconOnWindow,
	})
	uikit.MenuOn(c, add, menu, v.motion(c))
}

func (v *View) tabButton(c *ui.Context, list ui.Element, index int, tab *workspaceTab) func() {
	var pendingAction func()
	session := tab.Focused
	h := session.endpoint
	hint := session.loginLabel()
	switch session.state {
	case connecting:
		hint = locales.T("messageConnectingTo") + session.loginLabel() + "…"
	case disconnected:
		hint = locales.T("messageDisconnectedReconnectFromTheMenu")
	}
	dragLabel := locales.T("messageDragTab") + h.Name
	if tab.Root.Count() > 1 {
		dragLabel = ""
	}
	props := uikit.SessionTabProps{
		Key:          tab.id,
		Title:        h.Name,
		Hint:         hint,
		Selected:     v.tabs.Active == index,
		State:        connectionIndicatorState(session.state),
		Handle:       &tab.frame,
		ReduceMotion: v.reduceMotion(c),
		Extra:        tab.Root.Count() - 1,
		CloseLabel:   locales.T("messageCloseTab2") + h.Name,
		DragLabel:    dragLabel,
		CloseIcon:    uikit.IconSVG(uikit.IconClose),
	}
	button := uikit.SessionTab(c, props)
	input := uikit.SessionTabInput(c, list, button, index, len(v.tabs.Items))
	if input.Select >= 0 {
		v.selectTab(input.Select)
	}
	if input.Close {
		pendingAction = func() { v.requestCloseTab(slices.Index(v.tabs.Items, tab)) }
	}
	button.OnClick(func() { v.activateTab(slices.Index(v.tabs.Items, tab)) })
	var menu []uikit.MenuEntry
	if tab.Root.Count() > 1 {
		menu = append(menu, uikit.MenuEntry{
			ID:       "ungroup",
			Label:    locales.T("messageUngroupSessions"),
			Icon:     uikit.IconGrid,
			Disabled: v.drag != nil || !tab.canSeparateSessions(),
			OnChoose: func() { pendingAction = func() { v.ungroupTab(tab) } },
		})
	} else {
		hostID := session.host
		menu = append(menu, uikit.MenuEntry{
			ID:       "edit",
			Label:    locales.T("messageEditSession"),
			Icon:     uikit.IconEdit,
			Disabled: session.temporary || hostID == "" || v.deps.OnEditHost == nil,
			OnChoose: func() {
				if v.deps.OnEditHost != nil {
					v.deps.OnEditHost(hostID)
				}
			},
		})
		if session.localSSH() && v.deps.OnOpenFilesForHost != nil && !session.temporary && hostID != "" {
			menu = append(menu, uikit.MenuEntry{
				ID:    "open-files",
				Label: locales.T("filesTitle"),
				Icon:  uikit.IconFiles,
				OnChoose: func() {
					v.deps.OnOpenFilesForHost(hostID)
				},
			})
		}
		menu = append(menu, uikit.MenuEntry{ID: "after-edit", Separator: true})
		if session.state == connected || session.state == connecting {
			label, icon := locales.T("messageDisconnectSession"), uikit.IconPause
			if session.state == connecting {
				label, icon = locales.T("messageCancelConnection"), uikit.IconClose
			}
			menu = append(menu, uikit.MenuEntry{ID: "disconnect", Label: label, Icon: icon, OnChoose: func() { disconnectSession(session) }})
		} else {
			menu = append(menu, uikit.MenuEntry{ID: "connect", Label: locales.T("messageConnectSession"), Icon: uikit.IconTerminal, OnChoose: func() { v.connectSession(session) }})
		}
	}
	menu = append(menu,
		uikit.MenuEntry{ID: "before-close", Separator: true},
		uikit.MenuEntry{
			ID:       "close",
			Label:    locales.T("messageCloseTab"),
			Icon:     uikit.IconClose,
			Danger:   true,
			OnChoose: func() { pendingAction = func() { v.requestCloseTab(slices.Index(v.tabs.Items, tab)) } },
		},
	)
	button.Children(func() {
		props.State = connectionIndicatorState(session.state)
		parts := uikit.SessionTabContents(c, button, props)
		parts.Close.OnClick(func() { v.requestCloseTab(slices.Index(v.tabs.Items, tab)) })
		parts.DragHandle.OnClick(func() { v.activateTab(slices.Index(v.tabs.Items, tab)) })
		v.paneDragHandle(c, parts.DragHandle, paneTransfer{tab: tab, session: tab.Focused, fromTab: true})
		uikit.ContextMenuOn(c, button, menu, v.motion(c), parts.DragHandle, parts.Close)
	})
	if d := v.drag; d != nil && ((d.kind == dragTab && d.originTab == tab && (d.phase == dragActive || d.phase == dragReturning)) || (d.phase == dragTabLanding && d.landingTab == tab)) {
		button.Opacity(0)
	}
	return pendingAction
}
