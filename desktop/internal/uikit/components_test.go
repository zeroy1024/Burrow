package uikit

import (
	"image/color"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
)

func TestModalCmdEnterSubmitsAndClampsSmallViewport(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	open := true
	var gotBounds ModalBounds
	submitted := false
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		res := Modal(c, &open, ModalProps{
			Title: "Test Modal", Motion: MotionReduce,
		}, func(parts ModalParts) {
			gotBounds = parts.Bounds
			Text(c, "Body", TextProps{})
		})
		if res.Submit {
			submitted = true
		}
	}, 20, 20)
	tt.Frame()
	if gotBounds.MaxWidth < 0 || gotBounds.MaxHeight < 0 {
		t.Fatalf("small viewport produced negative bounds: %+v", gotBounds)
	}

	tt.SetSize(640, 480)
	tt.Frame()
	if gotBounds.MaxWidth <= 0 || gotBounds.MaxHeight <= 0 {
		t.Fatalf("normal viewport bounds should be positive: %+v", gotBounds)
	}
	tt.Key(ui.Cmd, ui.KeyEnter)
	tt.Frame()
	if !submitted {
		t.Fatal("Modal did not submit on ui.Cmd+KeyEnter")
	}
}

func TestModalScrollBodyFitsBetweenHeaderAndActions(t *testing.T) {
	open := true
	var panel, footer, viewport ui.Rect
	var scroll ui.ScrollState
	var limit float32
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		Modal(c, &open, ModalProps{Title: "Connection", Icon: IconSVG(IconServer), Motion: MotionReduce}, func(parts ModalParts) {
			parts.ScrollBody("form", &scroll, "Fields", func() {
				ui.Box(c).Height(1000).FillWidth()
			})
			actions := ModalFooter(c).Children(func() { Button(c, "Save", ButtonProps{}) })
			panel, footer, viewport = parts.Panel.LayoutBounds(), actions.LayoutBounds(), scroll.Bounds(c)
			limit = parts.BodyMaxHeight()
		})
	}, 720, 420)
	tt.Advance(time.Second)
	tt.Frame()
	tt.Frame()
	if viewport.H <= 0 || viewport.H != limit || viewport.Y+viewport.H != footer.Y ||
		footer.Y+footer.H != panel.Y+panel.H || scroll.MaxY <= 0 {
		t.Fatalf("panel=%v viewport=%v limit=%v footer=%v scroll range=%v", panel, viewport, limit, footer, scroll.MaxY)
	}
}

func TestPaginationSlotsAndInteraction(t *testing.T) {
	cases := []struct {
		page, total int
		want        []int
	}{
		{1, 1, []int{1}},
		{4, 7, []int{1, 2, 3, 4, 5, 6, 7}},
		{1, 10, []int{1, 2, 3, -2, 10}},
		{4, 10, []int{1, 2, 3, 4, 5, -2, 10}},
		{5, 10, []int{1, -1, 4, 5, 6, -2, 10}},
		{6, 10, []int{1, -1, 5, 6, 7, -2, 10}},
		{7, 10, []int{1, -1, 6, 7, 8, 9, 10}},
		{10, 10, []int{1, -1, 8, 9, 10}},
	}
	for _, tc := range cases {
		if got := paginationSlots(tc.page, tc.total); !slices.Equal(got, tc.want) {
			t.Errorf("paginationSlots(%d, %d) = %v, want %v", tc.page, tc.total, got, tc.want)
		}
	}

	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	page := 5
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		Pagination(c, &page, PaginationProps{Total: 100, PageSize: 10, Summary: "100 items"})
	}, 600, 60)
	tt.Frame()
	for _, label := range []string{"1", "4", "5", "6", "10", "…"} {
		if !tt.HasText(label) {
			t.Fatalf("pagination missing %q at page 5", label)
		}
	}
	if err := tt.Click("6"); err != nil {
		t.Fatalf("click page 6: %v", err)
	}
	if page != 6 {
		t.Fatalf("page after clicking 6 = %d, want 6", page)
	}
}

func TestPaginationShowsFullPageNumbers(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	page := 999
	var truncated bool
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		truncated = Pagination(c, &page, PaginationProps{Total: 1024, PageSize: 1, Summary: "1024 items"}).Truncated()
	}, 540, 60)
	tt.Frame()
	if truncated {
		t.Fatal("pagination truncated a page number")
	}
	if err := tt.Click("1000"); err != nil || page != 1000 {
		t.Fatalf("click page 1000: page = %d, err = %v", page, err)
	}

	tt.SetSize(360, 60)
	if !tt.HasText("1000 / 1024") {
		t.Fatalf("missing compact page count: %v", tt.Texts())
	}
	if err := tt.Click(locales.T("messagePreviousPage")); err != nil || page != 999 {
		t.Fatalf("compact previous page: page = %d, err = %v", page, err)
	}
	tt.SetSize(540, 60)
	if _, ok := tt.Find("999"); !ok {
		t.Fatalf("missing page buttons after expanding: %v", tt.Texts())
	}
}

func TestCopyFieldImmediateFeedback(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	copied := false
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		res := CopyField(c, "secret-value", CopyFieldProps{ButtonLabel: "Copy"})
		if res.Copied {
			copied = true
		}
	}, 300, 60)
	tt.Frame()
	if tt.HasText(locales.T("messageCopied")) {
		t.Fatal("copied label should not show before click")
	}
	if err := tt.Click("Copy"); err != nil {
		t.Fatalf("click copy field: %v", err)
	}
	if !copied {
		t.Fatal("CopyFieldResult.Copied = false on click")
	}
	if !tt.HasText(locales.T("messageCopied")) {
		t.Fatal("copied feedback had 1-frame delay; expected immediate feedback on click frame")
	}
}

func TestDragMorphGhostAlphaAndSettled(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	th := theme.Light()
	theme.Set(th)

	isTab := false
	settling := false
	motion := MotionAllow
	settled := false
	alphaSettled := false
	liftSettled := false
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		ghost := DragMorphGhost(c, DragMorphGhostProps{
			Key:      "ghost",
			PaneRect: ui.Rect{X: 0, Y: 0, W: 200, H: 120},
			TabRect:  ui.Rect{X: 10, Y: 0, W: 140, H: 28},
			Tab:      isTab,
			Settling: settling,
			Motion:   motion,
		}, func() {
			ui.Text(c, "pane-body")
		}, func() {
			ui.Text(c, "tab-body")
		})
		settled = DragMorphSettled(ghost)
		alphaSettled = ghost.Settled(dragMorphAlpha)
		liftSettled = ghost.Settled(dragMorphLift)
	}, 240, 160)
	tt.Frame()
	if liftSettled || settled {
		t.Fatal("freshly lifted ghost should animate dragMorphLift and not report settled immediately")
	}
	if !alphaSettled {
		t.Fatal("initial dragMorphAlpha should start settled at initial target")
	}
	tt.Advance(2 * th.Motion.Duration.Lift)
	if !settled || !liftSettled {
		t.Fatal("ghost should settle after initial lift duration")
	}

	// Crossfade to tab: dragMorphAlpha (Visual color channel) must report unsettled mid-fade.
	isTab = true
	tt.Frame()
	tt.Advance(th.Motion.Duration.Lift / 2)
	if alphaSettled || settled {
		t.Fatalf("mid-crossfade: alphaSettled=%t settled=%t, both want false", alphaSettled, settled)
	}
	tt.Advance(2 * th.Motion.Duration.Lift)
	if !alphaSettled || !settled {
		t.Fatalf("after crossfade: alphaSettled=%t settled=%t, both want true", alphaSettled, settled)
	}

	// Settling drop: dragMorphLift returns from 1->0 and must keep DragMorphSettled false until complete.
	settling = true
	tt.Frame()
	tt.Advance(th.Motion.Duration.Lift / 2)
	if liftSettled || settled {
		t.Fatalf("mid-settling: liftSettled=%t settled=%t, both want false", liftSettled, settled)
	}
	tt.Advance(time.Second)
	if !liftSettled || !settled {
		t.Fatalf("after settling: liftSettled=%t settled=%t, both want true", liftSettled, settled)
	}

	// Switching under reduced motion should snap immediately.
	motion = MotionReduce
	isTab = false
	tt.Frame()
	if !settled {
		t.Fatal("DragMorphSettled = false under MotionReduce, want true")
	}
}

func TestToastViewportHandlesNonPropsData(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	added := false
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		if !added {
			added = true
			c.AddToast(ui.Toast{ID: "plain", Title: "Raw notice", Description: "Plain payload", Timeout: time.Second})
			Toast(c, ToastProps{ID: "typed", Title: locales.Raw("Typed notice"), Tone: ToneSuccess})
		}
		ToastViewport(c, MotionReduce)
	}, 400, 200)
	tt.Frame()
	if !tt.HasText("Raw notice") || !tt.HasText("Typed notice") {
		t.Fatalf("missing expected toast texts: %v", tt.Texts())
	}
}

func TestMenuShortcutAndDangerOnGlass(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	th := theme.Light()
	theme.Set(th)

	chosen := ""
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		SetBackdropTranslucent(c, true)
		c.Root().Background(Color(color.NRGBA{A: 255}))
		btn := Button(c, "Menu", ButtonProps{})
		MenuOn(c, btn, []MenuEntry{
			{ID: "new", Label: "New Item", Shortcut: "Cmd+N", Modifiers: ui.Cmd, ShortcutKey: ui.KeyN, OnChoose: func() { chosen = "new" }},
			{ID: "del", Label: "Delete", Danger: true, OnChoose: func() { chosen = "del" }},
		}, MotionReduce)
	}, 300, 200)
	tt.Frame()
	if err := tt.Click("Menu"); err != nil {
		t.Fatalf("click menu trigger: %v", err)
	}
	if !tt.HasText("New Item") || !tt.HasText("Delete") {
		t.Fatal("menu entries not shown")
	}
	tt.Key(ui.Cmd, ui.KeyN)
	tt.Frame()
	if chosen != "new" {
		t.Fatalf("chosen after Cmd+N = %q, want %q", chosen, "new")
	}
	if tt.HasText("New Item") {
		t.Fatal("menu should close after shortcut trigger")
	}
}

func TestMultiSelectSingleActiveHighlightAndSelection(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	selected := []string{"alpha"}
	options := []Option[string]{
		{Value: "alpha", Label: "Alpha"},
		{Value: "beta", Label: "Beta"},
		{Value: "gamma", Label: "Gamma"},
	}
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		MultiSelect(c, &selected, options, MultiSelectProps{
			Label: "Tags", Placeholder: "Pick tags", Motion: MotionReduce,
		})
	}, 320, 240)
	tt.Frame()
	if err := tt.Click("Tags"); err != nil {
		t.Fatalf("click multiselect: %v", err)
	}
	if !tt.HasText("Beta") {
		t.Fatal("multiselect popup did not open")
	}
	if err := tt.Click("Beta"); err != nil {
		t.Fatalf("click Beta option: %v", err)
	}
	if !slices.Equal(selected, []string{"alpha", "beta"}) {
		t.Fatalf("selected = %v, want [alpha beta]", selected)
	}
}

func TestBackdropTranslucentFallbackRespectsReduceTransparency(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("vibrancy backdrop fallback only applies to darwin/windows")
	}
	var got bool
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		got = BackdropTranslucent(c)
	}, 100, 100)
	tt.SetVibrancy(true)
	tt.SetPreferences(ui.Preferences{})
	tt.Frame()
	if !got {
		t.Fatal("BackdropTranslucent = false with vibrancy enabled and transparency allowed")
	}

	tt.SetPreferences(ui.Preferences{ReduceTransparency: true})
	tt.Frame()
	if got {
		t.Fatal("BackdropTranslucent = true with ReduceTransparency enabled, want false")
	}
}

func TestBackdropTranslucentConfiguredRespectsReduceTransparencyAndHighContrast(t *testing.T) {
	var got bool
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		SetBackdropTranslucent(c, true)
		got = BackdropTranslucent(c)
	}, 100, 100)
	tt.SetPreferences(ui.Preferences{})
	tt.Frame()
	if !got {
		t.Fatal("BackdropTranslucent = false when configured active with default preferences")
	}
	tt.SetPreferences(ui.Preferences{ReduceTransparency: true})
	tt.Frame()
	if got {
		t.Fatal("BackdropTranslucent = true with ReduceTransparency even when configured active, want false")
	}
	tt.SetPreferences(ui.Preferences{HighContrast: true})
	tt.Frame()
	if got {
		t.Fatal("BackdropTranslucent = true with HighContrast even when configured active, want false")
	}
}

func TestSearchFieldHidesKbdWhenClearVisible(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	theme.Set(theme.Light())

	query := ""
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		SearchField(c, &query, SearchProps{Variant: SearchFilter, Label: "Search", Kbd: "Cmd+F"})
	}, 260, 60)
	tt.Frame()
	if !tt.HasText("Cmd+F") {
		t.Fatal("shortcut badge should be visible when query is empty")
	}
	query = "prod"
	tt.Frame()
	if tt.HasText("Cmd+F") {
		t.Fatal("shortcut badge should be hidden when clear button is visible")
	}
}

type testBackdropMaterial struct {
	modalBackdropMaterial
	accelerated bool
}

func (m testBackdropMaterial) PaintMaterial(p *ui.Painter, box ui.Rect, radii [4]float32) {
	m.paint(p, box, radii, m.accelerated)
}

func TestModalBackdropBlurAndFallbacks(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })

	white := color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	black := color.NRGBA{A: 0xff}

	for _, th := range []*theme.Theme{theme.Light(), theme.Dark()} {
		t.Run(th.Name, func(t *testing.T) {
			theme.Set(th)
			mat := modalBackdropMaterial{
				radius:   th.Glass.ModalBlur,
				windowBg: Color(th.Color.Bg.Window),
				scrim:    Color(th.Color.Glass.ModalScrim),
				fallback: Color(th.Color.Scrim),
			}
			render := func(accelerated, reduceTransparency bool) (leftNear, rightNear, rightFar color.NRGBA) {
				tt := ui.NewTester(func(c *ui.Context) {
					Install(c)
					ui.Row(c).Fill().Children(func() {
						ui.Box(c).Width(100).FillHeight().Background(Color(black))
						ui.Box(c).Width(100).FillHeight().Background(Color(white))
					})
					ui.Box(c).Absolute().Fill().Material(testBackdropMaterial{
						modalBackdropMaterial: mat,
						accelerated:           accelerated,
					})
				}, 200, 120)
				tt.SetPreferences(ui.Preferences{ReduceTransparency: reduceTransparency})
				tt.Frame()
				img := tt.Image()
				return color.NRGBA(img.RGBAAt(98, 60)), color.NRGBA(img.RGBAAt(102, 60)), color.NRGBA(img.RGBAAt(170, 60))
			}

			leftNear, rightNear, rightFar := render(true, false)
			if jump := int(rightNear.R) - int(leftNear.R); jump <= 0 || jump >= 140 {
				t.Errorf("blurred seam jump = %d (left=%v right=%v), want smooth partial blur", jump, leftNear, rightNear)
			}
			wantGlass := theme.Composite(th.Color.Glass.ModalScrim, white)
			if diff := absDiffU8(rightFar.R, wantGlass.R); diff > 2 {
				t.Errorf("blurred white scrim = %v, want ~%v", rightFar, wantGlass)
			}

			// A high-contrast thin stroke over transparent vibrancy chrome must blur
			// cleanly with opaque output rather than ghosting sharp pixels through SrcOver.
			stroke := black
			if th.IsDark {
				stroke = white
			}
			tt := ui.NewTester(func(c *ui.Context) {
				Install(c)
				c.Root().Background(ui.Transparent)
				ui.Box(c).Absolute().Left(50).Top(20).Size(2, 40).Background(Color(stroke))
				ui.Box(c).Absolute().Fill().Material(testBackdropMaterial{
					modalBackdropMaterial: mat,
					accelerated:           true,
				})
			}, 100, 80)
			tt.Frame()
			img := tt.Image()
			onStrokeRaw := img.RGBAAt(50, 40)
			besideStrokeRaw := img.RGBAAt(52, 40)
			if onStrokeRaw.A != 0xff || besideStrokeRaw.A != 0xff {
				t.Errorf("transparent chrome backdrop alpha = (%d, %d), want (255, 255)", onStrokeRaw.A, besideStrokeRaw.A)
			}
			onStroke, besideStroke := color.NRGBA(onStrokeRaw), color.NRGBA(besideStrokeRaw)
			if jump := absDiffU8(besideStroke.R, onStroke.R); jump > 16 {
				t.Errorf("sharp icon leaked through blurred transparent chrome: on=%v beside=%v (jump=%d)", onStroke, besideStroke, jump)
			}

			// Verify HiDPI (scale=2) keeps the blurred seam centered and opaque.
			hi := ui.NewTester(func(c *ui.Context) {
				Install(c)
				ui.Row(c).Fill().Children(func() {
					ui.Box(c).Width(100).FillHeight().Background(Color(black))
					ui.Box(c).Width(100).FillHeight().Background(Color(white))
				})
				ui.Box(c).Absolute().Fill().Material(testBackdropMaterial{
					modalBackdropMaterial: mat,
					accelerated:           true,
				})
			}, 200, 120)
			hi.SetScale(2)
			hi.Frame()
			hiImg := hi.Image()
			hiLeft := hiImg.RGBAAt(196, 120)
			hiRight := hiImg.RGBAAt(204, 120)
			if hiLeft.A != 0xff || hiRight.A != 0xff {
				t.Errorf("HiDPI backdrop alpha = (%d, %d), want (255, 255)", hiLeft.A, hiRight.A)
			}
			if jump := int(hiRight.R) - int(hiLeft.R); jump <= 0 || jump >= 140 {
				t.Errorf("HiDPI blurred seam jump = %d (left=%v right=%v), want smooth partial blur", jump, hiLeft, hiRight)
			}

			wantFallback := theme.Composite(th.Color.Scrim, white)
			for _, tc := range []struct {
				name               string
				accelerated        bool
				reduceTransparency bool
			}{
				{"software_fallback", false, false},
				{"reduce_transparency", true, true},
			} {
				l, r, far := render(tc.accelerated, tc.reduceTransparency)
				if l.R != 0 || absDiffU8(r.R, wantFallback.R) > 2 || absDiffU8(far.R, wantFallback.R) > 2 {
					t.Errorf("%s: got left=%v right=%v far=%v, want sharp fallback (0 / ~%v)", tc.name, l, r, far, wantFallback)
				}
			}
		})
	}
}

func TestModalOverlayDismissRestoresFocusAndRespectsTranslucency(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })
	th := theme.Light()
	theme.Set(th)

	var open, compact, childOpen, dismissed, childDismissed bool
	translucent := false
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		SetBackdropTranslucent(c, translucent)
		c.Root().Background(Color(color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}))
		if Button(c, "Open Dialog", ButtonProps{}).Clicked() {
			open = true
		}
		res := Modal(c, &open, ModalProps{
			Title: "Session", Compact: compact, Motion: MotionReduce,
		}, func(ModalParts) {
			Text(c, "Dialog body", TextProps{})
			if Button(c, "Open Child", ButtonProps{}).Clicked() {
				childOpen = true
			}
		})
		if res.Dismissed {
			dismissed = true
		}
		childRes := Modal(c.Key("child"), &childOpen, ModalProps{
			Title: "Confirm", Compact: true, Motion: MotionReduce,
		}, func(ModalParts) {
			Text(c, "Child body", TextProps{})
		})
		if childRes.Dismissed {
			childDismissed = true
		}
	}, 640, 480)
	tt.Frame()

	for _, tc := range []struct {
		name        string
		translucent bool
		compact     bool
		wantScrim   color.NRGBA
	}{
		{"opaque_regular", false, false, th.Color.Scrim},
		{"translucent_regular_software_fallback", true, false, th.Color.Scrim},
		{"opaque_compact", false, true, th.Color.Overlay.Backdrop},
	} {
		t.Run(tc.name, func(t *testing.T) {
			translucent, compact = tc.translucent, tc.compact
			open, childOpen, dismissed, childDismissed = false, false, false, false
			tt.Frame()
			if err := tt.Click("Open Dialog"); err != nil {
				t.Fatalf("click opener: %v", err)
			}
			tt.Advance(300 * time.Millisecond)
			if !tt.HasText("Dialog body") {
				t.Fatal("modal body not visible after open")
			}

			gotRaw := tt.Image().RGBAAt(620, 460)
			if gotRaw.A != 0xff {
				t.Fatalf("modal scrim alpha = %d, want 255", gotRaw.A)
			}
			gotBg := color.NRGBA(gotRaw)
			wantBg := theme.Composite(tc.wantScrim, color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff})
			if absDiffU8(gotBg.R, wantBg.R) > 2 {
				t.Errorf("modal scrim = %v, want ~%v", gotBg, wantBg)
			}

			// Clicking outside the panel on the backdrop must dismiss the modal cleanly.
			tt.ClickAt(620, 460)
			tt.Advance(300 * time.Millisecond)
			if open || !dismissed {
				t.Fatalf("after backdrop click: open=%v dismissed=%v, want false/true", open, dismissed)
			}
			if !tt.Focused("Open Dialog") {
				t.Error("opener button did not regain focus after modal dismiss")
			}
		})
	}

	// Nested modals: clicking backdrop dismisses only the top child modal while keeping parent open.
	translucent, compact = true, false
	open, childOpen, dismissed, childDismissed = false, false, false, false
	tt.Frame()
	if err := tt.Click("Open Dialog"); err != nil {
		t.Fatalf("click opener: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	if err := tt.Click("Open Child"); err != nil {
		t.Fatalf("click Open Child: %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	if !tt.HasText("Child body") {
		t.Fatal("child modal body not visible")
	}
	tt.ClickAt(620, 460)
	tt.Advance(300 * time.Millisecond)
	if childOpen || !childDismissed {
		t.Fatalf("child modal state after backdrop click: open=%v dismissed=%v, want false/true", childOpen, childDismissed)
	}
	if !open || !tt.HasText("Dialog body") {
		t.Fatal("parent modal unexpectedly closed when dismissing nested child modal")
	}
}

func absDiffU8(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

func TestFileTableKeyboardAndRangeAfterCommandDeselect(t *testing.T) {
	rows := []string{"a", "b", "c", "d", "e"}
	props := TableProps{Count: len(rows), Key: func(i int) string { return rows[i] }}
	state := TableState{Cursor: -1}
	tt := ui.NewTester(func(c *ui.Context) {
		list := ui.Box(c).Fill().Focusable().AutoFocus()
		state.tableKeys(list, props)
	}, 400, 200)
	tt.Frame()
	tt.Key(0, ui.KeyUp)
	if state.Cursor != 0 || !state.Selection.Has("a") {
		t.Fatal("first up should select first visible row")
	}
	state.choose(2, ui.Cmd, props)
	state.choose(0, ui.Cmd, props)
	if state.Selection.Len() != 1 || !state.Selection.Has("c") {
		t.Fatal("command-toggle lost another choice")
	}
	tt.Key(ui.Shift, ui.KeyEnd)
	if state.Selection.Len() != 5 || state.Cursor != 4 {
		t.Fatalf("range from deselected anchor: %+v", state)
	}
	tt.Key(ui.Shift, ui.KeyUp)
	if state.Selection.Len() != 4 || state.Selection.Has("e") {
		t.Fatal("range did not shrink")
	}
	tt.Key(ui.Cmd, ui.KeyA)
	if state.Selection.Len() != 5 {
		t.Fatal("select all missed rows")
	}
	props.Count = 0
	state.RetainRows(props.Count, props.Key)
	tt.Key(0, ui.KeyDown)
	if state.Cursor != -1 || state.Selection.Len() != 0 {
		t.Fatal("empty table kept a cursor")
	}
}

func TestModalShowsAndAdvancesOnFirstTwoFrames(t *testing.T) {
	open := false
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		c.Root().Background(ui.RGB(255, 255, 255))
		Modal(c, &open, ModalProps{Title: "New session", Motion: MotionAllow}, func(parts ModalParts) { ui.Box(c).Height(60).FillWidth() })
	}, 720, 500)
	value := func() uint8 { return tt.Image().RGBAAt(12, 12).R }
	before := value()
	open = true
	tt.Frame()
	first := value()
	tt.Advance(time.Second / 60)
	next := value()
	if first >= before || next >= first {
		t.Fatalf("scrim brightness before and after opening: %d, %d, %d", before, first, next)
	}
}

func TestModalReplacementSurvivesPreviousExit(t *testing.T) {
	for _, motion := range []MotionMode{MotionAllow, MotionReduce} {
		open := true
		controller := new(ModalController)
		var result ModalResult
		builds := 0
		tt := ui.NewTester(func(c *ui.Context) {
			Install(c)
			result = Modal(c, &open, ModalProps{Title: "Draft", Controller: controller, Motion: motion}, func(ModalParts) { builds++ })
		}, 640, 460)
		tt.Frame()
		controller.Close()
		tt.Frame()
		if !result.Closing {
			t.Fatal("old form did not start closing")
		}
		controller = new(ModalController)
		tt.Frame()
		tt.Advance(time.Second)
		if !open || result.Closing || result.Dismissed {
			t.Fatal("old exit closed the replacement")
		}
		open = false
		before := builds
		tt.Frame()
		if builds != before {
			t.Fatal("closed modal built hidden form")
		}
	}
}
