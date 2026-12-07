package uikit

import (
	"bytes"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/theme"
)

func TestPaintMotionAnimatesWithoutRebuildingView(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	th := theme.Light()
	theme.Set(th)

	value := float32(0.1)
	share := float32(0.1)
	level := 0.2
	on := false
	var builds int
	tt := ui.NewTester(func(c *ui.Context) {
		builds++
		Install(c)
		c.Root().Background(Color(th.Color.Surface.Card))
		ui.Column(c).Fill().Padding(8).Gap(8).Children(func() {
			Progress(c, ProgressProps{
				Value: value, Height: 8, Tone: ProgressRunning, Motion: MotionAllow,
				Animation: ui.Animation{Spring: Spring(th.Motion.Spring.Smooth)},
			}).Width(100)
			Meter(c, level, 0, 1, MeterProps{Label: "CPU", Value: "20%", Motion: MotionAllow}).Width(100)
			Switch(c, &on, ToggleProps{Label: "Toggle", Motion: MotionAllow})
			bar := ui.Box(c).Size(100, 8)
			DrawScalar(c, bar, "share", share, Tween(th.Motion.Duration.Focus), false, func(p *ui.Painter, r ui.Rect, v float32) {
				p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W * v, H: r.H}, Color(th.Color.Accent.Default), 2)
			})
		})
	}, 160, 120)
	tt.Advance(500 * time.Millisecond)

	startPix := slices.Clone(tt.Image().Pix)
	value, share, level, on = 0.9, 0.9, 0.85, true
	tt.Frame()
	builds = 0

	tt.Advance(64 * time.Millisecond)
	midPix := slices.Clone(tt.Image().Pix)
	tt.Advance(500 * time.Millisecond)
	endPix := slices.Clone(tt.Image().Pix)

	if builds != 0 {
		t.Fatalf("paint-only widget animations triggered %d view rebuilds, want 0", builds)
	}
	if bytes.Equal(midPix, startPix) || bytes.Equal(midPix, endPix) {
		t.Fatal("paint-only widgets skipped intermediate animation frames")
	}
}

func TestPaintScalarCurveAndReducedMotion(t *testing.T) {
	var s paintScalar
	t0 := time.Unix(100, 0)
	s.Set(t0, 0, Tween(100*time.Millisecond), false)
	if v, moving := s.Sample(t0); v != 0 || moving {
		t.Fatalf("initial sample = (%v, %t), want (0, false)", v, moving)
	}
	s.Set(t0, 1, Tween(100*time.Millisecond), false)
	mid, moving := s.Sample(t0.Add(50 * time.Millisecond))
	if !moving || mid <= 0 || mid >= 1 {
		t.Fatalf("mid-curve sample = (%v, %t), want moving in (0, 1)", mid, moving)
	}
	end, moving := s.Sample(t0.Add(100 * time.Millisecond))
	if moving || end != 1 {
		t.Fatalf("end-curve sample = (%v, %t), want (1, false)", end, moving)
	}
	// Instant snap (reduced motion) finishes immediately without scheduling frames.
	s.Set(t0.Add(120*time.Millisecond), 0, Tween(100*time.Millisecond), true)
	if v, moving := s.Sample(t0.Add(120 * time.Millisecond)); v != 0 || moving {
		t.Fatalf("instant snap = (%v, %t), want (0, false)", v, moving)
	}
}

func TestPaintColorInstantSnapMidTransition(t *testing.T) {
	var pc paintColor
	t0 := time.Unix(100, 0)
	from, to := ui.RGB(0, 0, 0), ui.RGB(200, 100, 50)
	pc.Set(t0, from, Tween(100*time.Millisecond), false)
	pc.Set(t0, to, Tween(100*time.Millisecond), false)
	if _, moving := pc.Sample(t0.Add(40 * time.Millisecond)); !moving {
		t.Fatal("color should be mid-transition at 40ms")
	}
	// Calling Set with the same target and instant=true must snap immediately.
	pc.Set(t0.Add(40*time.Millisecond), to, Tween(100*time.Millisecond), true)
	got, moving := pc.Sample(t0.Add(40 * time.Millisecond))
	if moving || got != to {
		t.Fatalf("instant mid-transition snap = (%v, %t), want (%v, false)", got, moving, to)
	}
}

func TestIconButtonToggleAndEmptyStateMountSingleElement(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	on := true
	var toggleBounds, emptyBounds ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		ui.Column(c).Fill().Children(func() {
			row := ui.Row(c).Gap(20)
			row.Children(func() {
				btn := IconButton(c, IconServer, IconButtonProps{Key: "monitor", Label: "Monitor", On: &on})
				row.DrawOver(func(_ *ui.Painter, _ ui.Rect) { toggleBounds = btn.Bounds() })
			})
			col := ui.Column(c).Gap(20).Size(200, 120)
			col.Children(func() {
				parts := EmptyState(c, EmptyProps{Kind: EmptyTerminal, Title: "Empty"})
				col.DrawOver(func(_ *ui.Painter, _ ui.Rect) { emptyBounds = parts.Root.Bounds() })
			})
		})
	}, 240, 200)
	tt.Frame()
	if toggleBounds.X != 0 {
		t.Fatalf("IconButton with On != nil shifted to X=%v (phantom sibling mounted before ToggleBase)", toggleBounds.X)
	}
	if emptyBounds.Y != toggleBounds.H {
		t.Fatalf("EmptyState(EmptyTerminal) shifted to Y=%v, want %v (phantom Column mounted before Card)", emptyBounds.Y, toggleBounds.H)
	}
}
