package uikit

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestLiveCodeBlockFollowsTailAndRespectsManualScroll(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&b, "line %02d\n", i)
	}
	text := b.String()
	var scroll *ui.ScrollState

	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		ui.Column(c).Fill().Padding(8).Children(func() {
			res := LiveCodeBlock(c.Key("live"), "Output", text)
			scroll = res.Scroll
		})
	}, 420, 320)
	tt.Frame()

	if scroll == nil || scroll.MaxY <= 0 {
		t.Fatalf("expected overflowing live output, got scroll=%+v", scroll)
	}
	if scroll.Y < scroll.MaxY-1 {
		t.Fatalf("initial render did not pin to bottom: Y=%v MaxY=%v", scroll.Y, scroll.MaxY)
	}

	// Appending lines keeps the viewport pinned to the new bottom.
	prevMax := scroll.MaxY
	for i := 26; i <= 35; i++ {
		fmt.Fprintf(&b, "line %02d\n", i)
	}
	text = b.String()
	tt.Frame()
	if scroll.MaxY <= prevMax {
		t.Fatalf("expected MaxY to grow after appending lines: prev=%v now=%v", prevMax, scroll.MaxY)
	}
	if scroll.Y < scroll.MaxY-1 {
		t.Fatalf("appending lines did not stay pinned to bottom: Y=%v MaxY=%v", scroll.Y, scroll.MaxY)
	}

	// Manually scrolling up pauses tail-following so reading earlier lines is uninterrupted.
	scroll.Y = 0
	tt.Frame()
	for i := 36; i <= 40; i++ {
		fmt.Fprintf(&b, "line %02d\n", i)
	}
	text = b.String()
	tt.Frame()
	if scroll.Y != 0 {
		t.Fatalf("appending lines yanked scrolled-up user away from top: Y=%v MaxY=%v", scroll.Y, scroll.MaxY)
	}

	// Scrolling back to bottom resumes automatic tail-following.
	scroll.Y = scroll.MaxY
	tt.Frame()
	for i := 41; i <= 45; i++ {
		fmt.Fprintf(&b, "line %02d\n", i)
	}
	text = b.String()
	tt.Frame()
	if scroll.Y < scroll.MaxY-1 {
		t.Fatalf("scrolling back to bottom did not resume tail-following: Y=%v MaxY=%v", scroll.Y, scroll.MaxY)
	}
}
