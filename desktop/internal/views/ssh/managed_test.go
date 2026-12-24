package sshview

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/app"
	"github.com/zeroy1024/Burrow/core/domain/asset"
	"github.com/zeroy1024/Burrow/core/domain/remote"
	"github.com/zeroy1024/Burrow/core/domain/workspace"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
	"github.com/zeroy1024/Burrow/desktop/internal/uikit"
)

func TestManagedReviewKeepsActionsVisibleWithLongReviewerList(t *testing.T) {
	v := New(Deps{})
	defer v.Close()
	q := &challenge{ctx: t.Context(), target: "staging", open: true, reply: make(chan string, 1), Challenge: asset.Challenge{Step: "review"}}
	for range 12 {
		q.Reviewers = append(q.Reviewers, strings.Repeat("审批人组", 20))
	}
	v.challenges = []*challenge{q}
	tt := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.renderChallenge(c)
	}, 1000, 640)
	tt.SetScale(1.25)
	tt.Advance(time.Second)
	for _, key := range []string{"commonCancel", "jmsContinue"} {
		r, ok := tt.Find(locales.T(key))
		if !ok || r.H < v.tokens().Size.Control-0.01 || r.Y+r.H > 640-v.tokens().Space.XL {
			t.Errorf("review action %s clipped at %v", key, r)
		}
	}
}

func TestManagedClipboardToggleDiscardsPreviousGrant(t *testing.T) {
	v, _, s, _ := desktopTestView(t)
	s.managed = &asset.Ref{Protocol: "vnc"}
	p := s.policy()
	p.SetGrants(remote.Grants{Copy: true})
	p.EnableClipboard(true)
	epoch := p.State().Epoch
	display := s.desktop.session.Display()
	display.SetClipboardForEpoch(p, epoch, "initial")
	if display.Clipboard() != "initial" {
		t.Fatal("missing clipboard from active grant")
	}
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		v.managedActions(c, s)
	}, 160, 60)
	view.Advance(time.Second)
	for _, enabled := range []bool{false, true} {
		if err := view.Click(locales.T("jmsClipboard")); err != nil {
			t.Fatal(err)
		}
		view.Advance(time.Second)
		display.SetClipboardForEpoch(p, epoch, "late")
		if p.State().Clipboard != enabled || display.Clipboard() != "" {
			t.Fatal("previous grant survived clipboard toggle")
		}
	}
}

func TestManagedLogoutClearsHiddenAndClosedPanes(t *testing.T) {
	v, _, s, _ := desktopTestView(t)
	ref := &asset.Ref{SourceID: "example", IdentityID: "owner", OrgID: "org", AssetID: "vm", Protocol: "vnc", AccountID: "account"}
	done := make(chan struct{})
	s.managed, s.managedDone = ref, done
	s.endpoint = managedDisplay(asset.Choice{Name: "private-name", Address: "private-host", Account: "private-user"})
	showSSHMessage(s, "private-log")
	v.pushClosedTab(s.reopenTarget())
	v.drag = &paneDragState{session: s, capture: &terminalCapture{}}
	v.syncDesktops(false, false)
	if s.desktop == nil || s.endpoint.Host == "" {
		t.Fatal("hidden pane lost an active login")
	}
	close(done)
	v.syncDesktops(false, false)
	if s.desktop != nil || s.runtime != nil || !s.awaitingConnect() || s.managed != ref || v.drag.capture != nil {
		t.Fatal("logout retained the previous runtime or lost its reference")
	}
	if s.endpoint.Host != "" || s.endpoint.User != "" || strings.Contains(s.endpoint.Name, "private") || len(s.output) != 1 || strings.Contains(s.output[0][0].Text, "private") {
		t.Fatal("logout retained managed content")
	}
	tab := v.closedTabs[0]
	if tab.managed != ref || tab.endpoint.Name != "" || tab.endpoint.Host != "" || tab.endpoint.User != "" {
		t.Fatal("closed tab retained a managed label or lost the reference")
	}
}

func TestManagedPaneIsReferenceOnly(t *testing.T) {
	core := app.New(app.Capabilities{}, app.DesktopProfile())
	t.Cleanup(func() { _ = core.Close() })
	v := New(Deps{App: core})
	t.Cleanup(v.Close)
	target := asset.Choice{Ref: asset.Ref{SourceID: "server", IdentityID: "user", OrgID: "org", AssetID: "id", Protocol: "ssh", AccountID: "acct"}, Name: "Host", Address: "secret-address", Account: "private-name"}
	v.OpenManaged(target)
	tab := v.currentTab()
	if tab == nil || tab.Focused.localSSH() || tab.Focused.connection != nil || v.forwardSession() != nil {
		t.Fatal("invalid managed pane")
	}
	v.ToggleStatus()
	v.ToggleForwards()
	if v.StatusVisible() || v.ForwardsVisible() {
		t.Fatal("local tools on managed session")
	}
	snap := v.WorkspaceSnapshotExcluding("other")
	if snap.Version != workspace.RemoteVersion || len(snap.Connections) != 0 || snap.Validate(nil) != nil {
		t.Fatal("wrong snapshot")
	}
	data, err := json.Marshal(snap)
	if err != nil || strings.Contains(string(data), "secret-address") || strings.Contains(string(data), "private-name") {
		t.Fatal("saved managed asset details")
	}
	v.closeTab(0)
	if !v.ReopenLastClosedTab() || *v.currentTab().Focused.managed != target.Ref {
		t.Fatal("lost source on reopen")
	}
	other := New(Deps{App: core})
	t.Cleanup(other.Close)
	other.RestoreWorkspace(snap)
	s := other.currentTab().Focused
	if !s.awaitingConnect() || s.localSSH() || s.runtime != nil || s.connection != nil || s.endpoint.Host != "" || *s.managed != target.Ref {
		t.Fatalf("invalid restore %+v", s)
	}
}
