package uikit

import (
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
)

func TestFormControlColorsFollowHoverFocusAndValidation(t *testing.T) {
	original := theme.Current()
	t.Cleanup(func() { theme.Set(original) })

	const (
		scale    = 2
		name     = "Gateway name"
		host     = "SSH host"
		hostHint = "Select a saved SSH host"
		search   = "Sidebar search"
	)
	for _, surface := range []*theme.Theme{theme.Light(), theme.Dark()} {
		t.Run(surface.Name, func(t *testing.T) {
			theme.Set(surface)

			var value, selection, message, query string
			var disabled bool
			tt := ui.NewTester(func(c *ui.Context) {
				Install(c)
				SetBackdropTranslucent(c, true)
				c.Root().Background(Color(surface.Color.Surface.Card))
				ui.Column(c).Fill().Padding(16).Gap(12).Children(func() {
					Input(c, &value, InputProps{Label: name, Placeholder: "For example, bastion-hk", Error: message, Disabled: disabled})
					Select(c, &selection, []Option[string]{{Value: "bastion", Label: "Bastion"}},
						SelectProps{Label: host, Placeholder: hostHint, Motion: MotionReduce})
					SearchField(c, &query, SearchProps{Variant: SearchSunken, Label: "Search"}).Root.Label(search)
				})
			}, 320, 160)
			tt.SetScale(scale)
			settle := func() { tt.Advance(2 * surface.Motion.Duration.Focus) }
			bounds := func(label string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok {
					t.Fatalf("missing control %q", label)
				}
				return r
			}
			nameBounds, hostBounds := bounds(name), bounds(host)
			searchBounds := bounds(search)
			colors := func(r ui.Rect) (edge, fill color.NRGBA) {
				centerX, topY := int((r.X+r.W/2)*scale), int(r.Y*scale)
				frame := tt.Image()
				// Sample inside the first point of the border and above the text.
				return color.NRGBA(frame.RGBAAt(centerX, topY+scale/2)), color.NRGBA(frame.RGBAAt(centerX, topY+4*scale))
			}
			expectControl := func(label string, original ui.Rect, wantEdge, wantFill color.NRGBA) {
				t.Helper()
				r := bounds(label)
				if r != original {
					t.Errorf("%s bounds changed from %v to %v", label, original, r)
				}
				if edge, fill := colors(r); edge != wantEdge || fill != wantFill {
					t.Errorf("%s edge %v, fill %v, want edge %v, fill %v", label, edge, fill, wantEdge, wantFill)
				}
			}
			rest, hover, active := surface.Color.Surface.InputRest, surface.Color.Surface.InputHover, surface.Color.Surface.Input
			tt.Move(0, 0)
			settle()
			expectControl(name, nameBounds, rest, rest)
			expectControl(host, hostBounds, rest, rest)
			expectControl(search, searchBounds, rest, rest)
			hintBounds := bounds(hostHint)

			tt.Move(nameBounds.X+nameBounds.W/2, nameBounds.Y+nameBounds.H/2)
			settle()
			expectControl(name, nameBounds, hover, hover)

			tt.ClickAt(nameBounds.X+nameBounds.W/2, nameBounds.Y+nameBounds.H/2)
			settle()
			if !tt.Focused(name) {
				t.Fatal("pointer click did not focus the name input")
			}
			expectControl(name, nameBounds, surface.Color.Focus.Ring, active)
			expectControl(host, hostBounds, rest, rest)

			message = "Enter a name"
			tt.Frame()
			settle()
			expectControl(name, nameBounds, surface.Shadow.InputError[0].Color, active)
			message = ""

			tt.Key(0, ui.KeyTab)
			tt.Move(0, 0)
			settle()
			if !tt.Focused(host) {
				t.Fatal("Tab did not reach the host selector")
			}
			expectControl(name, nameBounds, rest, rest)
			expectControl(host, hostBounds, surface.Color.Focus.Ring, active)
			if got := bounds(hostHint); got != hintBounds {
				t.Errorf("selector text moved on focus from %v to %v", hintBounds, got)
			}

			tt.ClickAt(hostBounds.X+hostBounds.W/2, hostBounds.Y+hostBounds.H/2)
			settle()
			if !tt.HasText("Bastion") {
				t.Fatal("clicking the host selector did not open its menu")
			}
			expectControl(host, hostBounds, surface.Color.Focus.Ring, active)
			tt.Key(0, ui.KeyEscape)
			settle()
			if tt.HasText("Bastion") {
				t.Fatal("Escape did not dismiss the host selector")
			}

			tt.Move(searchBounds.X+searchBounds.W/2, searchBounds.Y+searchBounds.H/2)
			settle()
			expectControl(search, searchBounds, hover, hover)
			tt.ClickAt(searchBounds.X+searchBounds.W/2, searchBounds.Y+searchBounds.H/2)
			settle()
			expectControl(search, searchBounds, surface.Color.Focus.Ring, active)

			disabled = true
			tt.Frame()
			settle()
			edge, fill := colors(nameBounds)
			tt.Move(nameBounds.X+nameBounds.W/2, nameBounds.Y+nameBounds.H/2)
			settle()
			expectControl(name, nameBounds, edge, fill)

			disabled = false
			high := theme.WithSurfacePreferences(surface, true, false)
			theme.Set(high)
			tt.SetPreferences(ui.Preferences{HighContrast: true})
			tt.Move(0, 0)
			settle()
			expectControl(name, nameBounds, high.Color.Border.Input, high.Color.Surface.InputRest)

			next := theme.ForAppearance(!surface.IsDark)
			theme.Set(next)
			tt.Frame()
			if _, fill := colors(nameBounds); fill != next.Color.Surface.InputRest {
				t.Errorf("first frame after theme change has fill %v, want %v", fill, next.Color.Surface.InputRest)
			}
		})
	}
}
