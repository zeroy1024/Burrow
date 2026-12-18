package uikit

import (
	"bytes"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
)

func TestRevealRing(t *testing.T) {
	for _, mode := range []MotionMode{MotionAllow, MotionReduce} {
		trigger, on := false, false
		tt := ui.NewTester(func(c *ui.Context) {
			Install(c)
			ui.Row(c).Padding(12).Children(func() {
				sw := Switch(c, &on, ToggleProps{Label: "TLS", Motion: mode})
				RevealRing(c, sw, trigger, mode)
			})
		}, 110, 60)
		tt.Advance(time.Second)
		before := bytes.Clone(tt.Image().Pix)
		trigger = true
		tt.Frame()
		trigger = false
		d := theme.Current().Motion.Duration
		tt.Advance(d.Focus)
		for step := 1; step <= 4; step++ {
			tt.Advance(d.Flash / 2)
			visible := !bytes.Equal(before, tt.Image().Pix)
			want := step%2 == 1 || mode == MotionReduce && step < 4
			if visible != want || on {
				t.Fatalf("mode=%v step=%d visible=%v want=%v", mode, step, visible, want)
			}
		}
	}
}
