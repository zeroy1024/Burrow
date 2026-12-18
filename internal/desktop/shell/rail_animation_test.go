package shell

import (
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	desktophost "github.com/zeroy1024/Burrow/internal/desktop/host"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
	"github.com/zeroy1024/Burrow/internal/desktop/uikit"
)

func TestMainNavigationSelectionFadesInPlace(t *testing.T) {
	tm := theme.Light()
	previous := theme.Current()
	theme.Set(tm)
	t.Cleanup(func() { theme.Set(previous) })

	for _, policy := range []struct {
		name, preference string
		systemReduced    bool
	}{
		{name: "normal", preference: "off"},
		{name: "application-reduced-motion", preference: "on"},
		{name: "system-reduced-motion", preference: "system", systemReduced: true},
	} {
		t.Run(policy.name, func(t *testing.T) {
			s := New(Config{})
			t.Cleanup(func() {
				s.closeConnections()
				if s.coreDirtyUnsub != nil {
					s.coreDirtyUnsub()
				}
				_ = s.core.Close()
			})
			prefs := s.core.Catalog().Snapshot().Preferences
			prefs.ReduceMotion = policy.preference
			if err := s.core.Catalog().UpdatePreferences(prefs); err != nil {
				t.Fatal(err)
			}
			s.section = desktophost.SectionSSH

			tt := ui.NewTesterWith(func(c *ui.Context) {
				uikit.Install(c)
				c.Root().Background(uikit.Color(tm.Color.Bg.Window))
				ui.Row(c).Fill().Padding(8, 18).Children(func() { s.navigation(c) })
			}, 92, 360, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: policy.systemReduced}})
			const scale = 2
			tt.SetScale(scale)
			bounds := func(label string) ui.Rect {
				t.Helper()
				rect, ok := tt.Find(label)
				if !ok {
					t.Fatalf("navigation item %q is missing", label)
				}
				return rect
			}
			ssh, files := bounds(locales.T("messageRemoteSessions")), bounds("SFTP / FTP")
			mcp, settings := bounds("MCP"), bounds(locales.T("settingsTitle"))
			pixel := func(frame *image.RGBA, x, y float32) color.NRGBA {
				return color.NRGBA(frame.RGBAAt(int(x*scale), int(y*scale)))
			}
			fill := func(rect ui.Rect) color.NRGBA {
				return pixel(tt.Image(), rect.X+5, rect.Y+rect.H/2)
			}
			plain := tm.Color.Bg.Window
			full := theme.Composite(tm.Color.State.RailSelected, plain)
			fading := func(label string, got color.NRGBA) {
				t.Helper()
				if got.R <= full.R || got.R >= plain.R {
					t.Fatalf("%s fill %v should be between selected %v and plain %v", label, got, full, plain)
				}
			}
			clearSpacer := func() {
				t.Helper()
				frame := tt.Image()
				for y := mcp.Y + mcp.H + 1; y < settings.Y-1; y++ {
					if got := pixel(frame, mcp.X+mcp.W/2, y); got != plain {
						t.Fatalf("selection appeared in the empty spacer at %.0f: %v", y, got)
					}
				}
			}
			if fill(ssh) != full || fill(settings) != plain {
				t.Fatal("the first frame should already show the active page")
			}
			tt.Key(0, ui.KeyTab)
			if !tt.Focused(locales.T("messageRemoteSessions")) {
				t.Fatal("keyboard focus did not enter the current page's navigation item")
			}
			if err := tt.Click(locales.T("settingsTitle")); err != nil {
				t.Fatal(err)
			}
			if s.CurrentSection() != desktophost.SectionSettings {
				t.Fatal("clicking the Settings navigation item did not open it")
			}
			tt.Move(90, 2)
			tt.Advance(tm.Motion.Duration.Focus / 4)
			fading("old SSH", fill(ssh))
			fading("new Settings", fill(settings))
			clearSpacer()

			// Interrupt the fade while both endpoints are still visible.
			s.SwitchSection(desktophost.SectionFiles)
			tt.Frame()
			tt.Advance(tm.Motion.Duration.Focus / 4)
			fading("interrupted Settings", fill(settings))
			fading("new Files", fill(files))
			clearSpacer()

			tt.Advance(tm.Motion.Duration.Focus)
			if fill(files) != full || fill(ssh) != plain || fill(settings) != plain {
				t.Fatal("only the final selected item should keep its background")
			}
		})
	}
}

func TestMainNavigationRemainsReadableOnAppearanceChange(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())
	view := ui.NewTester(func(c *ui.Context) {
		uikit.Install(c)
		c.Root().Background(uikit.Color(theme.Current().Color.Bg.Window))
		uikit.RailButton(c, uikit.RailButtonProps{
			Key: "ssh", Label: "SSH", Icon: uikit.IconSVG(uikit.IconTerminal), Selected: true,
		})
	}, 80, 80)
	const scale = 2
	view.SetScale(scale)
	bounds, ok := view.Find("SSH")
	if !ok {
		t.Fatal("SSH rail button not rendered")
	}
	for _, appearance := range []*theme.Theme{theme.Dark(), theme.Light()} {
		theme.Set(appearance)
		view.Frame()
		frame := view.Image()
		cx, cy := int((bounds.X+bounds.W/2)*scale), int((bounds.Y+bounds.H/2)*scale)
		background := color.NRGBA(frame.RGBAAt(int((bounds.X+bounds.W-3)*scale), cy))
		var contrast float64
		for y := cy - 15; y < cy+15; y++ {
			for x := cx - 15; x < cx+15; x++ {
				contrast = max(contrast, theme.Contrast(color.NRGBA(frame.RGBAAt(x, y)), background))
			}
		}
		if contrast < 3 {
			t.Errorf("%s appearance begins with rail icon contrast %.2f:1, want at least 3:1", appearance.Name, contrast)
		}
	}
}
