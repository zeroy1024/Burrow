package uikit

import (
	"image/color"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/internal/design/theme"
	"github.com/zeroy1024/Burrow/internal/desktop/locales"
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
