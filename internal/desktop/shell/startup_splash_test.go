package shell

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/domain/profile"
	"github.com/zeroy1024/Burrow/internal/domain/workspace"
)

func TestStartupSplashRevealsSSHWorkspace(t *testing.T) {
	terminalLabel := locales.T("messageSshTerminal")
	for _, restored := range []bool{false, true} {
		name := "empty"
		labels := []string{locales.T("messageSelectAHostToStartASession")}
		if restored {
			name = "restored-split"
			labels = []string{"Primary" + terminalLabel, "Secondary" + terminalLabel, locales.T("messageServerStatus")}
		}
		t.Run(name, func(t *testing.T) {
			s := bootedShellForCatalogTest(t, t.TempDir())
			if restored {
				pane := func(name string) *workspace.Layout[workspace.Session] {
					return &workspace.Layout[workspace.Session]{Session: &workspace.Session{Endpoint: profile.Endpoint{Name: name}}}
				}
				split := &workspace.Layout[workspace.Session]{
					First:  pane("Primary"),
					Second: pane("Secondary"),
					Ratio:  .5,
				}
				s.ssh.RestoreWorkspace(workspace.Snapshot{Tabs: []workspace.SavedTab{{Root: split}}})
				s.ssh.ToggleStatus()
			}
			s.splash.arm()
			tt := ui.NewTester(s.view, 1200, 720)
			bounds := func(label string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok {
					t.Fatalf("workspace element %q is missing", label)
				}
				return r
			}

			tt.Advance(splashOpeningAt + 170*time.Millisecond)
			initial := make([]ui.Rect, len(labels))
			for i, label := range labels {
				initial[i] = bounds(label)
			}
			tt.Advance(65 * time.Millisecond)
			// Pose animations can repaint without rebuilding the label bounds read by Find.
			tt.Frame()
			if got := bounds(labels[0]); got.W <= initial[0].W {
				t.Errorf("main card did not start expanding %v after opening: %v -> %v", tt.Now().Sub(s.splash.opening), initial[0], got)
			}
			for i, label := range labels[1:] {
				if got := bounds(label); got != initial[i+1] {
					t.Errorf("%q moved before its turn: %v -> %v", label, initial[i+1], got)
				}
			}
			if restored {
				tt.Advance(130 * time.Millisecond)
				tt.Frame()
				for i, label := range labels[1:] {
					if got := bounds(label); got.W <= initial[i+1].W {
						t.Errorf("%q did not expand during the reveal: %v -> %v", label, initial[i+1], got)
					}
				}
			}
			tt.Advance(splashOpeningTime)
			for i, label := range labels {
				if got := bounds(label); got.W <= 2*initial[i].W {
					t.Errorf("%q did not expand from the splash to full size: %v -> %v", label, initial[i], got)
				}
			}
		})
	}
}
