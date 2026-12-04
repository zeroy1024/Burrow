package uikit

import (
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/theme"
)

func TestFormControlBordersFollowFocusAndValidation(t *testing.T) {
	original := theme.Current()
	t.Cleanup(func() { theme.Set(original) })

	const (
		scale = 2
		name  = "Gateway name"
		host  = "SSH host"
	)
	for _, surface := range []*theme.Theme{theme.Light(), theme.Dark()} {
		t.Run(surface.Name, func(t *testing.T) {
			theme.Set(surface)
			p := surface.C.Input
			var value, selection, message string
			tt := ui.NewTester(func(c *ui.Context) {
				Install(c)
				c.Root().Background(Color(surface.C.Card.Bg))
				ui.Column(c).Fill().Padding(surface.Space.N16).Gap(surface.Space.N12).Children(func() {
					Input(c, &value, InputProps{Label: name, Placeholder: "For example, bastion-hk", Error: message})
					Select(c, &selection, []Option[string]{{Value: "bastion", Label: "Bastion"}},
						SelectProps{Label: host, Placeholder: "Select a saved SSH host", Motion: MotionReduce})
				})
			}, 320, 160)
			tt.SetScale(scale)
			settle := func() { tt.Advance(2 * p.Transition) }
			bounds := func(label string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok {
					t.Fatalf("missing control %q", label)
				}
				return r
			}
			nameBounds, hostBounds := bounds(name), bounds(host)
			expectEdge := func(label string, original ui.Rect, want color.NRGBA) {
				t.Helper()
				r := bounds(label)
				if r != original {
					t.Errorf("%s bounds changed from %v to %v", label, original, r)
				}
				centerX, topY := int((r.X+r.W/2)*scale), int(r.Y*scale)
				frame := tt.Image()
				for y := topY; y < topY+int(2*scale); y++ {
					if color.NRGBA(frame.RGBAAt(centerX, y)) == want {
						return
					}
				}
				t.Errorf("%s edge pixel %v, want %v", label, frame.RGBAAt(centerX, topY), want)
			}
			tt.Move(0, 0)
			settle()
			expectEdge(name, nameBounds, p.Border)
			expectEdge(host, hostBounds, p.Border)

			tt.Move(nameBounds.X+nameBounds.W/2, nameBounds.Y+nameBounds.H/2)
			settle()
			expectEdge(name, nameBounds, p.BorderHover)

			tt.ClickAt(nameBounds.X+nameBounds.W/2, nameBounds.Y+nameBounds.H/2)
			settle()
			if !tt.Focused(name) {
				t.Fatal("pointer click did not focus the name input")
			}
			expectEdge(name, nameBounds, p.BorderFocus)
			expectEdge(host, hostBounds, p.Border)

			message = "Enter a name"
			tt.Frame()
			settle()
			expectEdge(name, nameBounds, p.ErrorShadow[0].Color)
			message = ""

			tt.Key(0, ui.KeyTab)
			tt.Move(0, 0)
			settle()
			if !tt.Focused(host) {
				t.Fatal("Tab did not reach the host selector")
			}
			expectEdge(name, nameBounds, p.Border)
			expectEdge(host, hostBounds, p.BorderFocus)

			tt.ClickAt(hostBounds.X+hostBounds.W/2, hostBounds.Y+hostBounds.H/2)
			settle()
			if !tt.HasText("Bastion") {
				t.Fatal("clicking the host selector did not open its menu")
			}
			expectEdge(host, hostBounds, p.BorderFocus)
			tt.Key(0, ui.KeyEscape)
			settle()
			if tt.HasText("Bastion") {
				t.Fatal("Escape did not dismiss the host selector")
			}
		})
	}
}
