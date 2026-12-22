package uikit

import (
	"bytes"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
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

func TestControlAnimationRepaintsOnlyTheControl(t *testing.T) {
	for _, name := range []string{"checkbox", "mixed", "radio", "icon", "rail", "primary", "plain"} {
		t.Run(name, func(t *testing.T) {
			on, builds := false, 0
			tt := ui.NewTester(func(c *ui.Context) {
				builds++
				Install(c)
				c.Root().Background(Color(theme.Current().Color.Bg.Window))
				switch name {
				case "checkbox":
					Checkbox(c, &on, "Read")
				case "mixed":
					var checked bool
					Checkbox(c, &checked, "All", CheckProps{Mixed: on, Motion: MotionReduce})
				case "radio":
					Radio(c, &on, true, "Light")
				case "icon":
					IconButton(c, IconFolder, IconButtonProps{Label: "Files", On: &on})
				case "rail":
					RailButton(c, RailButtonProps{Key: "files", Label: "Files", Icon: IconSVG(IconFolder), Selected: on})
				case "primary":
					Button(c, "Save", ButtonProps{Variant: ButtonPrimary})
				case "plain":
					Button(c, "Cancel", ButtonProps{Variant: ButtonPlain})
				}
			}, 120, 48)
			tt.Advance(time.Second)
			initial := tt.Image()
			if name == "primary" || name == "plain" {
				tt.Move(10, 10)
			} else {
				on = true
				tt.Frame()
			}
			builds = 0
			tt.Advance(theme.Current().Motion.Duration.Focus / 2)
			mid := tt.Image()
			tt.Advance(time.Second)
			end := tt.Image()
			if builds != 0 || tt.FramePending() {
				t.Fatalf("animation rebuilt the view %d times or did not settle", builds)
			}
			if bytes.Equal(initial.Pix, mid.Pix) || bytes.Equal(mid.Pix, end.Pix) || bytes.Equal(initial.Pix, end.Pix) {
				t.Fatal("missing intermediate or final frame")
			}
		})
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

func TestPaintColorInterruptedBetweenFrames(t *testing.T) {
	var pc paintColor
	start, anim := time.Unix(100, 0), Tween(100*time.Millisecond)
	pc.Set(start, ui.RGB(0, 0, 0), anim, false)
	pc.Set(start, ui.RGB(255, 255, 255), anim, false)
	shown, _ := pc.Sample(start.Add(30 * time.Millisecond))
	press := start.Add(40 * time.Millisecond)
	pc.Set(press, ui.RGB(0, 0, 0), anim, false)
	if got, moving := pc.Sample(press); got != shown || !moving {
		t.Fatalf("interrupted fade started at %v, want last displayed color %v", got, shown)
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

func TestStartupSplashZeroDimensionsAndScrollbarMaxFloat32(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	// Zero-duration progress must not produce NaN.
	if p := splashProgress(0, 0); math.IsNaN(float64(p)) || p != 1 {
		t.Fatalf("splashProgress(0, 0) = %v, want 1", p)
	}
	if p := splashProgress(-time.Millisecond, 0); math.IsNaN(float64(p)) || p != 0 {
		t.Fatalf("splashProgress(-1ms, 0) = %v, want 0", p)
	}

	// DrawStartupSplash must not panic at zero height, tiny height, or zero StillFade.
	for _, size := range [][2]int{{0, 0}, {400, 0}, {8, 8}} {
		tt := ui.NewTester(func(c *ui.Context) {
			DrawStartupSplash(c, StartupSplashFrame{
				Age: time.Second, Opening: true, Reduced: true, StillFade: 0, Window: ui.Hex("#ffffff"),
			})
		}, size[0], size[1])
		tt.Frame()
	}

	// Scrollbars with unclamped offset.Y = math.MaxFloat32 must clamp cleanly to finite coordinates.
	var scroll ui.ScrollState
	scroll.Y = math.MaxFloat32
	scroll.MaxY = 300
	var state ScrollbarState
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		host := ui.Box(c).Size(200, 120)
		host.Children(func() {
			scroller := ui.Scroll(c).Fill().TrackScroll(&scroll)
			scroller.Children(func() { ui.Box(c).Height(420) })
			Scrollbars(c, host, scroller, &scroll, ScrollbarProps{Vertical: true, State: &state, Color: ui.RGB(0, 0, 0)})
		})
	}, 200, 120)
	tt.Frame()
	if math.IsNaN(float64(state.y.last)) || math.IsInf(float64(state.y.last), 0) || state.y.last != 300 {
		t.Fatalf("scrollbar clamped position = %v, want 300", state.y.last)
	}
}

func TestEmptySearchFieldLetsEscapeCloseModal(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	open := true
	query := "abc"
	var searchHandle ui.Handle
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		Modal(c.Key("test-modal"), &open, ModalProps{Title: "Modal", Width: 320}, func(ModalParts) {
			SearchField(c, &query, SearchProps{Label: "Filter", Handle: &searchHandle})
		})
	}, 480, 320)
	tt.Frame()
	searchHandle.Focus()
	tt.Frame()
	// First Escape clears non-empty query without dismissing the modal.
	tt.KeyDown(ui.KeyEscape)
	tt.Advance(500 * time.Millisecond)
	if query != "" || !open {
		t.Fatalf("first Escape gave query=%q open=%v, want empty query and open modal", query, open)
	}
	// Second Escape on empty SearchField bubbles to Modal and dismisses it.
	tt.KeyDown(ui.KeyEscape)
	tt.Advance(500 * time.Millisecond)
	if open {
		t.Fatal("Escape on empty SearchField inside Modal did not dismiss Modal")
	}
}

func TestMenuOnChoosePreservesNewFocus(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	chosen := false
	var targetHandle, triggerHandle ui.Handle
	targetFocused := false
	triggerFocused := false
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		ui.Column(c).Fill().Children(func() {
			trigger := Button(c.Key("trigger"), "Actions", ButtonProps{})
			trigger.Bind(&triggerHandle)
			triggerFocused = trigger.Focused()
			MenuOn(c, trigger, []MenuEntry{
				{ID: "go", Label: "Focus Target", ShortcutKey: ui.KeyEnter, OnChoose: func() {
					chosen = true
					targetHandle.Focus()
				}},
			}, MotionSystem)
			target := Button(c.Key("target"), "Terminal", ButtonProps{})
			target.Bind(&targetHandle)
			targetFocused = target.Focused()
		})
	}, 400, 260)
	tt.Frame()
	triggerHandle.Focus()
	tt.Frame()
	// Open the menu with Down arrow, then choose the entry with Enter.
	tt.KeyDown(ui.KeyDown)
	tt.Frame()
	tt.KeyDown(ui.KeyEnter)
	tt.Frame()
	if !chosen {
		t.Fatal("menu entry OnChoose did not run")
	}
	if !targetFocused || triggerFocused {
		t.Fatalf("menu stole focus back to trigger: targetFocused=%v triggerFocused=%v", targetFocused, triggerFocused)
	}
}

func TestSpringPhysicsBoundaryInvariants(t *testing.T) {
	cases := []struct {
		name string
		opts ui.SpringOptions
	}{
		{"bounce_nan", ui.SpringOptions{Duration: 200 * time.Millisecond, Bounce: math.NaN()}},
		{"bounce_pos_inf", ui.SpringOptions{Duration: 200 * time.Millisecond, Bounce: math.Inf(1)}},
		{"bounce_neg_inf", ui.SpringOptions{Duration: 200 * time.Millisecond, Bounce: math.Inf(-1)}},
		{"bounce_one", ui.SpringOptions{Duration: 200 * time.Millisecond, Bounce: 1}},
		{"bounce_gt_one", ui.SpringOptions{Duration: 200 * time.Millisecond, Bounce: 2.5}},
		{"bounce_neg_one", ui.SpringOptions{Duration: 200 * time.Millisecond, Bounce: -1}},
		{"bounce_lt_neg_one", ui.SpringOptions{Duration: 200 * time.Millisecond, Bounce: -3}},
		{"duration_zero", ui.SpringOptions{Duration: 0, Bounce: 0.2}},
		{"duration_negative", ui.SpringOptions{Duration: -250 * time.Millisecond, Bounce: 0.2}},
		{"non_finite_mass_stiffness", ui.SpringOptions{Mass: math.NaN(), Stiffness: math.Inf(1), Damping: -5, Precision: -1}},
		{"non_finite_velocity", ui.SpringOptions{Duration: 200 * time.Millisecond, Velocity: float32(math.NaN())}},
		{"huge_damping_overflow", ui.SpringOptions{Mass: 1, Stiffness: 170, Damping: 1e160}},
		{"tiny_mass_overflow", ui.SpringOptions{Mass: 1e-200, Stiffness: 170, Damping: 26}},
		{"tiny_damping_undamped", ui.SpringOptions{Mass: 1, Stiffness: 170, Damping: 1e-20}},
		{"extreme_overdamped_stall", ui.SpringOptions{Mass: 1, Stiffness: 170, Damping: 1e10}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, k, c, eps := springPhysics(tc.opts)
			for label, v := range map[string]float64{"m": m, "k": k, "c": c, "eps": eps} {
				if !(v > 0) || math.IsInf(v, 0) {
					t.Fatalf("springPhysics %s = %v, want finite > 0", label, v)
				}
			}
			var s paintScalar
			t0 := time.Unix(100, 0)
			s.Set(t0, 0, ui.Animation{Spring: tc.opts}, false)
			s.Set(t0, 1, ui.Animation{Spring: tc.opts}, false)
			settled := false
			for step := 1; step <= 600; step++ {
				v, moving := s.Sample(t0.Add(time.Duration(step) * 500 * time.Millisecond))
				if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || math.Abs(float64(v)) > 1e6 {
					t.Fatalf("spring diverged at step %d: value=%v", step, v)
				}
				if !moving {
					if v != 1 {
						t.Fatalf("spring settled at %v, want 1", v)
					}
					settled = true
					break
				}
			}
			if !settled {
				t.Fatalf("spring never settled: value=%v velocity=%v", s.value, s.velocity)
			}
		})
	}
}

func TestDrawFadeOverNonPositiveDurationSettlesImmediately(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	for _, duration := range []time.Duration{0, -100 * time.Millisecond} {
		t.Run(duration.String(), func(t *testing.T) {
			target := float32(0)
			var painted []float32
			tt := ui.NewTester(func(c *ui.Context) {
				Install(c)
				box := ui.Box(c).Size(40, 40)
				DrawFadeOver(c, box, "fade", target, duration, func(p *ui.Painter, r ui.Rect, opacity float32) {
					painted = append(painted, opacity)
					p.Fill(r, ui.RGBA(0, 0, 0, opacity), 0)
				})
			}, 60, 60)
			tt.Frame()
			if len(painted) != 0 {
				t.Fatalf("initial hidden fade painted %v, want none", painted)
			}

			// Show with duration <= 0 must jump straight to 1 without a 500ms fallback spring.
			target = 1
			tt.Frame()
			if len(painted) != 1 || painted[0] != 1 {
				t.Fatalf("show painted %v, want [1]", painted)
			}
			// Advancing 16ms must NOT keep animating intermediate frames.
			painted = nil
			tt.Advance(16 * time.Millisecond)
			if len(painted) != 0 {
				t.Fatalf("settled show kept scheduling animation frames: %v", painted)
			}

			// Hide with duration <= 0 must settle to 0 immediately without painting.
			target = 0
			tt.Frame()
			if len(painted) != 0 {
				t.Fatalf("hide painted %v, want immediate settle with no draw", painted)
			}
		})
	}
}

func TestSparklineNonPositiveWindowGuard(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	th := theme.Light()
	theme.Set(th)

	render := func(samples []SparklinePoint, props SparklineProps) []byte {
		return slices.Clone(ui.Render(func(c *ui.Context) {
			Install(c)
			c.Root().Background(Color(th.Color.Surface.Card))
			Sparkline(c, samples, props).Width(100)
		}, 100, 42, 2).Pix)
	}

	now := time.Unix(1000, 0)
	v := 0.5
	samples := []SparklinePoint{
		{At: now.Add(-time.Second), Value: &v},
		{At: now, Value: &v},
	}

	for _, grid := range []bool{false, true} {
		emptyPix := render(nil, SparklineProps{Height: 40, Window: time.Second, Grid: grid})
		for _, tc := range []struct {
			name   string
			window time.Duration
			maxVal float64
		}{
			{"zero_window", 0, 1},
			{"negative_window", -time.Second, 1},
			{"zero_window_nan_max", 0, math.NaN()},
		} {
			got := render(samples, SparklineProps{Height: 40, Window: tc.window, Max: tc.maxVal, Grid: grid})
			if !bytes.Equal(got, emptyPix) {
				t.Fatalf("grid=%v %s: non-positive window drew unexpected pixels", grid, tc.name)
			}
		}
	}
}

func TestProgressPixelAwareScheduling(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	th := theme.Light()
	theme.Set(th)

	value := float32(0.2)
	var builds int
	tt := ui.NewTester(func(c *ui.Context) {
		builds++
		Install(c)
		c.Root().Background(Color(th.Color.Surface.Card))
		Progress(c, ProgressProps{
			Value:     value,
			Height:    6,
			Tone:      ProgressRunning,
			Motion:    MotionAllow,
			Animation: ui.Animation{Spring: ui.SpringOptions{Duration: th.Motion.Duration.Focus, Precision: 0.003}},
		}).Width(180)
	}, 200, 24)
	tt.SetScale(2)
	tt.Advance(400 * time.Millisecond)

	// Subpixel / <=1px increments on a stationary bar should not spin up
	// multi-frame animation, while still accumulating accurately.
	startPix := slices.Clone(tt.Image().Pix)
	for range 4 {
		value += 0.001 // 0.36 physical px per step
		tt.Frame()
		if tt.FramePending() {
			t.Fatalf("subpixel progress step scheduled an animation frame at value=%.3f", value)
		}
	}
	if bytes.Equal(tt.Image().Pix, startPix) {
		t.Fatal("accumulated subpixel steps did not advance rendered pixels")
	}

	// A multi-pixel transfer tick (~8.8 physical px at 1 MiB/s on an 8 MiB file)
	// must animate smoothly with 0 view rebuilds and settle cleanly.
	beforeTick := slices.Clone(tt.Image().Pix)
	value += 0.0244
	tt.Frame()
	builds = 0
	tt.Advance(32 * time.Millisecond)
	midTick := slices.Clone(tt.Image().Pix)
	tt.Advance(250 * time.Millisecond)
	endTick := slices.Clone(tt.Image().Pix)

	if builds != 0 {
		t.Fatalf("progress animation rebuilt the view %d times, want 0", builds)
	}
	if tt.FramePending() {
		t.Fatal("progress animation did not settle after 282ms")
	}
	if bytes.Equal(beforeTick, midTick) || bytes.Equal(midTick, endTick) {
		t.Fatal("multi-pixel progress tick skipped intermediate animation frames")
	}
}

func TestStyleDragPillSeedsScaleAnimation(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	th := theme.Light()
	theme.Set(th)

	show := false
	var pillBounds ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		c.Root().Background(Color(th.Color.Bg.Window))
		if !show {
			return
		}
		pill := DragPill(c, "drag-pill").Left(20).Top(20).Width(100)
		StyleDragPill(c, pill, DragPillProps{
			Dragging:  true,
			Animation: Tween(120 * time.Millisecond),
			Motion:    MotionAllow,
		})
		pill.Children(func() {
			DragPillLabel(c, "host-01")
		})
		pill.DrawOver(func(_ *ui.Painter, _ ui.Rect) {
			pillBounds = pill.Bounds()
		})
	}, 200, 80)

	show = true
	tt.Frame()
	if pillBounds.W <= 0 || pillBounds.W >= 99 {
		t.Fatalf("expected newly mounted drag pill to seed scale below 1.0, got width %.2f", pillBounds.W)
	}
	if !tt.FramePending() {
		t.Fatal("expected drag pill lift-in animation to keep running after initial frame")
	}

	tt.Advance(200 * time.Millisecond)
	if math.Abs(float64(pillBounds.W-100)) > 0.5 {
		t.Fatalf("expected drag pill to settle at full width 100, got %.2f", pillBounds.W)
	}
}
