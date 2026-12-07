package desktop

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
)

func TestSplitDividerClampingAndZeroAxisGuards(t *testing.T) {
	first := &remoteSession{id: 1}
	second := &remoteSession{id: 2}
	root := &terminalLayout{
		First:  &terminalLayout{Session: first},
		Second: &terminalLayout{Session: second},
		Ratio:  0.5,
	}

	// Zero / negative rect axis must not produce NaN, Inf, or negative dimensions.
	for _, stacked := range []bool{false, true} {
		root.Stacked = stacked
		f, s, g := divideLayout(root, ui.Rect{W: 4, H: 4})
		if f.W < 0 || f.H < 0 || s.W < 0 || s.H < 0 || g.W < 0 || g.H < 0 {
			t.Fatalf("negative rects on tiny axis (stacked=%v): f=%+v s=%+v g=%+v", stacked, f, s, g)
		}
		copied := copyLayoutAt(root, ui.Rect{W: 4, H: 4})
		if math.IsNaN(float64(copied.Ratio)) || copied.Ratio < 0.05 || copied.Ratio > 0.95 {
			t.Fatalf("copyLayoutAt invalid ratio on tiny axis: %v", copied.Ratio)
		}
	}

	// Inverted minimums (lo >= hi) fall back to firstMin/(firstMin+secondMin) clamped to [0.05, 0.95].
	if got := clampSplitRatio(0.9, 100, 80, 80); math.Abs(float64(got-0.5)) > 1e-4 {
		t.Fatalf("equal inverted mins gave %v, want 0.5", got)
	}
	if got := clampSplitRatio(0.1, 100, 90, 30); math.Abs(float64(got-0.75)) > 1e-4 {
		t.Fatalf("3:1 inverted mins gave %v, want 0.75", got)
	}
	if got := clampSplitRatio(0.99, 100, 99, 1); got != 0.95 {
		t.Fatalf("upper clamp gave %v, want 0.95", got)
	}
	if got := clampSplitRatio(0.01, 100, 1, 99); got != 0.05 {
		t.Fatalf("lower clamp gave %v, want 0.05", got)
	}
	if got := clampSplitRatio(float32(math.NaN()), 100, 10, 10); got != 0.5 {
		t.Fatalf("NaN ratio gave %v, want 0.5", got)
	}

	// zoneAt zero/negative dimension guards.
	if z := zoneAt(10, 10, 0, 100, false); z != dropCenter {
		t.Fatalf("zoneAt w=0 edgeOnly=false got %v, want dropCenter", z)
	}
	if z := zoneAt(10, 10, 100, 0, true); z != dropLeft {
		t.Fatalf("zoneAt h=0 edgeOnly=true got %v, want dropLeft", z)
	}
}

func TestTrayNilErrorSafety(t *testing.T) {
	a := &app{}
	a.reportTrayError(nil)
	if !a.settingsUI.notice.Empty() || a.files.notice != nil {
		t.Fatalf("reportTrayError(nil) mutated notices: settings=%q files=%+v", a.settingsUI.notice.String(), a.files.notice)
	}
	a.reportTrayError(errors.New("tray failed"))
	if a.settingsUI.notice.Empty() || a.files.notice == nil {
		t.Fatal("reportTrayError(non-nil) did not populate notices")
	}
}

func TestShowSSHMessageStripsControlChars(t *testing.T) {
	session := &remoteSession{}
	raw := "ok\x1b[2J\x1b]52;c;ZXZpbA==\x07\x08\x9b31m\u0085\r\nnext\rline\x7f"
	showSSHMessage(session, raw)
	if len(session.output) != 1 || len(session.output[0]) != 1 {
		t.Fatalf("unexpected output lines: %+v", session.output)
	}
	got := session.output[0][0].Text
	if strings.ContainsAny(got, "\x1b\x07\x08\x9b\r\x7f") || strings.ContainsRune(got, '\u0085') || strings.ContainsRune(got, '\uFFFD') {
		t.Fatalf("control chars survived sanitization: %q", got)
	}
	if !strings.Contains(got, "\nnextline") {
		t.Fatalf("normalized newline was lost: %q", got)
	}
}

func TestKeyToBindingModifierGuard(t *testing.T) {
	for _, rejected := range []struct {
		mods ui.Modifiers
		key  ui.Key
	}{
		{0, ui.KeyA},
		{ui.Shift, ui.KeyA},
		{0, ui.KeySpace},
		{ui.Shift, ui.KeyEnter},
	} {
		if b, ok := keyToBinding(rejected.mods, rejected.key); ok {
			t.Errorf("keyToBinding(%v, %v) = %q, want rejected", rejected.mods, rejected.key, b)
		}
	}
	type bindingCase struct {
		mods ui.Modifiers
		key  ui.Key
		want string
	}
	nonCmd := bindingCase{ui.Ctrl | ui.Shift, ui.KeyP, "Ctrl+Shift+P"}
	if ui.Cmd == ui.Ctrl {
		nonCmd = bindingCase{ui.Super | ui.Shift, ui.KeyP, "Super+Shift+P"}
	}
	for _, accepted := range []bindingCase{
		{ui.Cmd, ui.KeyK, "Cmd+K"},
		{ui.Cmd | ui.Shift, ui.KeyP, "Cmd+Shift+P"},
		nonCmd,
		{ui.Alt, ui.Key1, "Alt+1"},
		{0, ui.KeyF5, "F5"},
		{ui.Shift, ui.KeyF12, "Shift+F12"},
	} {
		got, ok := keyToBinding(accepted.mods, accepted.key)
		if !ok || got != accepted.want {
			t.Errorf("keyToBinding(%v, %v) = (%q, %v), want (%q, true)", accepted.mods, accepted.key, got, ok, accepted.want)
		}
	}
}

func TestClosedTabsCapAndRemovePaneClosesEmptyTab(t *testing.T) {
	a := &app{}
	for i := range maxClosedTabs + 5 {
		a.pushClosedTab(closedWorkspaceTab{host: hostID(fmt.Sprintf("host-%d", i)), section: sectionSSH})
	}
	if len(a.closedTabs) != maxClosedTabs {
		t.Fatalf("len(closedTabs) = %d, want %d", len(a.closedTabs), maxClosedTabs)
	}
	if a.closedTabs[0].host != "host-5" {
		t.Fatalf("oldest retained closedTab host = %q, want %q", a.closedTabs[0].host, "host-5")
	}

	s := &remoteSession{id: 1}
	tab := &workspaceTab{id: 1, paneTab: workspace.NewTab(s)}
	a.tabs.Items = []*workspaceTab{tab}
	a.tabs.Active = 0
	a.removePane(tab, s)
	if len(a.tabs.Items) != 0 {
		t.Fatalf("removePane left empty tab in a.tabs.Items: %+v", a.tabs.Items)
	}
}

func TestCatalogSaveSerializationDoesNotOverlap(t *testing.T) {
	a := catalogAppForTest(t, filepath.Join(t.TempDir(), "burrow.db"))
	pending := make(chan func(), 8)
	a.uiDispatch = func(fn func()) {
		pending <- fn
	}

	var order []string
	var active, maxActive int
	record := func(name string, groupIdx int, newName string) {
		groupID := a.groups[groupIdx].stableID
		a.queueCatalogMoveAsync(func() error {
			active++
			maxActive = max(maxActive, active)
			if _, err := a.catalogSvc().RenameGroup(groupID, newName); err != nil {
				return err
			}
			order = append(order, name+"-start")
			return nil
		}, func(err error) {
			active--
			if err != nil {
				t.Errorf("%s failed: %v", name, err)
			}
			order = append(order, name+"-done")
		})
	}

	record("op1", 0, "Group-1")
	record("op2", 1, "Group-2")
	record("op3", 2, "Group-3")

	// While op1 is in-flight, op2 and op3 must wait in catalogReady without running their mutations.
	if !a.catalogSaving || len(a.catalogReady) != 2 || len(order) != 1 || order[0] != "op1-start" {
		t.Fatalf("unexpected initial state: saving=%v ready=%d order=%v", a.catalogSaving, len(a.catalogReady), order)
	}
	if a.groups[1].name == "Group-2" || a.groups[2].name == "Group-3" {
		t.Fatalf("queued mutations ran prematurely: %q %q", a.groups[1].name, a.groups[2].name)
	}

	// Drain each UI callback one by one, verifying strict sequential execution.
	(<-pending)()
	if !a.catalogSaving || len(a.catalogReady) != 1 || len(order) != 3 {
		t.Fatalf("after op1-done: saving=%v ready=%d order=%v", a.catalogSaving, len(a.catalogReady), order)
	}
	(<-pending)()
	if !a.catalogSaving || len(a.catalogReady) != 0 || len(order) != 5 {
		t.Fatalf("after op2-done: saving=%v ready=%d order=%v", a.catalogSaving, len(a.catalogReady), order)
	}
	(<-pending)()
	want := []string{"op1-start", "op1-done", "op2-start", "op2-done", "op3-start", "op3-done"}
	if a.catalogSaving || maxActive != 1 || strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("final state: saving=%v maxActive=%d order=%v, want=%v", a.catalogSaving, maxActive, order, want)
	}
}
