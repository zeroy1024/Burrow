package uikit

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
)

func TestCompactSiderActionOverlaysLabels(t *testing.T) {
	const title, subtitle = "Production-linux-001", "operator@192.168.2.254"
	var clicked, disabled, near bool
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		row := SiderRow(c, SiderRowProps{Key: "host", Title: title, Subtitle: subtitle, MoreLabel: "actions", Compact: true, DeferPresentation: true})
		row.Present(c, SiderRowPresentation{InteractionDisabled: disabled})
		near = siderActionHovered(row.Root, true)
		if row.More.Clicked() {
			clicked = true
		}
	}, 192, 80)
	tt.Frame()
	tt.Advance(time.Second)
	bounds := func(text string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(text)
		if !ok {
			t.Fatalf("missing %q: %v", text, tt.Texts())
		}
		return r
	}
	name, address := bounds(title), bounds(subtitle)
	check := func() {
		t.Helper()
		if bounds(title) != name || bounds(subtitle) != address {
			t.Fatalf("labels resized: %v %v -> %v %v", name, address, bounds(title), bounds(subtitle))
		}
	}
	center := theme.Current().Size.CatalogRowHeight / 2
	tt.Move(30, center)
	tt.Advance(60 * time.Millisecond)
	check()
	tt.Advance(time.Second)
	check()
	if near {
		t.Fatal("hovering the title revealed actions")
	}
	button := bounds("actions")
	tt.Move(button.X-5, center)
	tt.Advance(time.Second)
	if !near {
		t.Fatal("approaching the button did not reveal actions")
	}
	check()
	tt.Move(75, center)
	tt.Advance(time.Second)
	if near {
		t.Fatal("moving back to the title kept actions visible")
	}
	check()
	if button.Y+button.H/2 != center || button.X >= name.X+name.W || button.X+button.W+theme.SpaceMD != 192 {
		t.Fatalf("button does not overlay label area at row center: %v, %v", button, name)
	}
	tt.ClickAt(button.X+button.W/2, center)
	if !clicked {
		t.Fatal("mask intercepted action")
	}
	tt.Move(20, 60)
	tt.Advance(time.Second)
	check()
	disabled = true
	tt.Move(button.X-5, center)
	tt.Advance(time.Second)
	check()
}
