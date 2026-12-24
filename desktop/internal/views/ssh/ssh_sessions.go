package sshview

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/domain/profile"
	"github.com/zeroy1024/Burrow/desktop/internal/vt"
)

type sshConnectionGroup = app.TerminalGroup

func (v *View) newSSHGroup(ep profile.Endpoint) *sshConnectionGroup {
	if v.deps.App == nil {
		return nil
	}
	return v.deps.App.NewTerminalGroup(ep)
}

// A reused connection can open its shell before the new pane has ever painted.
func (v *View) initialTerminalSize(session *remoteSession) (int, int) {
	t := v.tokens()
	for _, tab := range v.tabs.Items {
		if tab == nil || tab.Root.Find(session) == nil {
			continue
		}
		size := tab.workspaceSize
		if tab == v.currentTab() || size.X <= 0 {
			size = v.sshAreaSize
		}
		if size.X <= 0 || size.Y <= 0 || v.sshAreaScale <= 0 {
			break
		}
		minimum := minimumLayoutSize(tab.Root, t)
		bounds := ui.Rect{W: max(size.X, minimum.X), H: max(size.Y, minimum.Y)}
		var panes []panePlacement
		placeLayout(tab.Root, bounds, t, &panes, nil)
		for _, pane := range panes {
			if pane.session != session {
				continue
			}
			rect := pane.rect
			if tab.Maximized && tab.Focused == session {
				rect = bounds
			}
			var header float32
			if len(panes) > 1 {
				header = t.Size.PaneHeader
			}
			grid := vt.Measure(rect.W, rect.H, header, t.Size.PaneStatusBar, terminalInset, v.sshFont(), v.sshAreaScale)
			return grid.Columns, grid.Rows
		}
	}
	if session.columns > 0 && session.rows > 0 {
		return session.columns, session.rows
	}
	return 80, 24
}

const sshLatencyInterval = 5 * time.Second

type monitorView struct {
	hidden, active bool
	footers        [maxTerminalPanes]*sshConnectionGroup
	panel          *sshConnectionGroup
}

// Hiding or minimizing the native window can stop frames altogether.
func (v *View) SyncMonitorWindow(hidden bool) {
	v.windowHidden = hidden
	v.syncDesktops(!hidden && v.isActiveSection(), false)
	v.syncMonitoring(nil, !hidden && v.isActiveSection(), hidden)
}

func (v *View) syncMonitoring(c *ui.Context, active, hidden bool) {
	if v.deps.App == nil || v.viewCtx().Err() != nil {
		return
	}
	view := monitorView{hidden: hidden, active: active && !hidden}
	n := 0
	if tab := v.currentTab(); view.active && tab != nil {
		sessions := tab.Root.Sessions()
		visible := sessions[:0]
		for _, session := range sessions {
			if session.closing || session.connection == nil || session.state == disconnected || session.state == connectionFailed || tab.Maximized && session != tab.Focused {
				continue
			}
			visible = append(visible, session)
			view.footers[n] = session.connection
			n++
			if v.StatusVisible() && session == tab.Focused {
				view.panel = session.connection
			}
		}
		if c != nil {
			v.sampleSSHLatency(c, visible)
		}
	}
	if v.monitorView != view {
		v.monitorView = view
		v.deps.App.SetTerminalMonitorView(view.hidden, view.active, view.footers[:n], view.panel)
	}
}

func (v *View) sampleSSHLatency(c *ui.Context, sessions []*remoteSession) {
	seen := map[string]bool{}
	anyActive := false
	for _, session := range sessions {
		if session.closing || session.state != connected || session.runtime == nil || session.runtime.Stream() == nil {
			continue
		}
		group := session.connection
		if group == nil || group.ID() == "" || seen[group.ID()] {
			continue
		}
		seen[group.ID()] = true
		if group.SampleLatency() {
			anyActive = true
		}
	}
	if anyActive {
		c.After(sshLatencyInterval)
	}
}

func (v *View) sessionLatencyMS(session *remoteSession) int {
	if session != nil && session.state == connected && session.desktop != nil {
		return session.desktop.session.LatencyMS()
	}
	if session == nil || session.state != connected || session.connection == nil {
		return -1
	}
	return session.connection.LatencyMS()
}

// sshPlatform is the platform the user pinned for an SSH host, or "" for
// automatic detection.
func sshPlatform(ep profile.Endpoint) profile.Platform {
	if ep.SSH == nil {
		return ""
	}
	return profile.Platform(ep.SSH.Platform)
}

func (v *View) hostSystem(ep profile.Endpoint) (osName, systemName string) {
	if ep.Protocol != "" && ep.Protocol != "ssh" {
		return systemIndexOSName(ep.OS), ep.System
	}
	var facts *app.HostFacts
	if v.deps.App != nil {
		facts = v.deps.App.SavedHostFacts(ep)
	}
	if platform := sshPlatform(ep); platform != "" && (facts == nil || facts.Platform != platform) {
		return factsOSName(app.HostFacts{Platform: platform}), platformDisplayName(platform)
	}
	if facts != nil {
		return factsOSName(*facts), facts.OSName
	}
	return "Linux", ""
}

func factsOSName(f app.HostFacts) string {
	return profile.ResolveSystemName(f.Platform, f.OSID)
}

func systemIndexOSName(index int) string {
	return profile.SystemNameByIndex(index)
}
