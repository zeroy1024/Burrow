package uikit

import (
	"image"
	"image/color"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
)

func TestFirstSessionTabAlignsWithWorkspace(t *testing.T) {
	base := theme.Current()
	for _, sidebar := range []float32{base.Size.Sider, 320, 0} {
		left := base.Size.Rail
		if sidebar != 0 {
			left += sidebar + WorkspaceGap
		}
		tt := ui.NewTester(func(c *ui.Context) {
			Install(c)
			c.Root().Column()
			TitleBar(c).FillWidth().Children(func() {
				TitleBarLeading(c, left)
				SessionTabs(c, SessionTabsProps{BuildTabs: func(ui.Element) {
					SessionTab(c, SessionTabProps{Key: "first", Title: "Atlas", Selected: true, ReduceMotion: true})
				}})
			})
		}, 1000, 640)
		tt.SetTitleBar(ui.TitleBar{Left: 80, Height: base.Size.Titlebar})
		tt.Frame()
		tab, ok := tt.Find("Atlas")
		want := left
		if sidebar == 0 {
			want = 80 + base.Size.Titlebar + base.Space.XS + SessionTabsInset(base)
		}
		if !ok || tab.X != want || tab.H != base.Size.Control {
			t.Errorf("sidebar %v: tab %v, want left %v and height %v", sidebar, tab, want, base.Size.Control)
		}
	}
}

func TestLongSessionTabKeepsCloseAndNextTabVisible(t *testing.T) {
	const name = "production-cluster-database-replica-04.cache.region.example.internal.net"
	for _, variant := range []SessionTabVariant{SessionTabTerminal, SessionTabFiles} {
		props := SessionTabProps{
			Key: name, Title: name, Selected: true, Variant: variant, ReduceMotion: true,
			CloseLabel: "close", CloseIcon: IconSVG(IconClose),
		}
		tt := ui.NewTester(func(c *ui.Context) {
			Install(c)
			c.Root().Row()
			SessionTabs(c, SessionTabsProps{BuildTabs: func(ui.Element) {
				tab := SessionTab(c, props)
				tab.Children(func() { SessionTabContents(c, tab, props) })
				SessionTab(c, SessionTabProps{Key: "next", Title: "Next", Variant: variant, ReduceMotion: true})
			}})
		}, 350, 44)
		tt.Advance(time.Second)
		tab, found := tt.Find(name)
		closeButton, closeFound := tt.Find("close")
		next, nextFound := tt.Find("Next")
		if !found || !closeFound || !nextFound || next.W <= 0 || closeButton.W <= 0 ||
			closeButton.X+closeButton.W > next.X || math.Abs(float64(tab.W-SessionTabWidth(props))) > 1 {
			t.Fatalf("tab=%v, preview width=%v, close=%v, next=%v", tab, SessionTabWidth(props), closeButton, next)
		}
	}
}

func TestSessionTabsCloseMotion(t *testing.T) {
	for _, test := range []struct {
		name    string
		variant SessionTabVariant
		reduced bool
	}{
		{"terminal", SessionTabTerminal, false},
		{"files", SessionTabFiles, false},
		{"reduced", SessionTabTerminal, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			titles := []string{"Atlas", "Studio", "Cloud"}
			tt := ui.NewTester(func(c *ui.Context) {
				Install(c)
				c.Root().Row()
				closing := -1
				SessionTabs(c, SessionTabsProps{
					Motion: MotionOverride(test.reduced),
					BuildTabs: func(list ui.Element) {
						for i, title := range titles {
							props := SessionTabProps{
								Key: title, Title: title, Selected: i == min(1, len(titles)-1), Variant: test.variant,
								CloseLabel: "close " + title, CloseIcon: IconSVG(IconClose), ReduceMotion: test.reduced,
							}
							tab := SessionTab(c, props)
							if SessionTabInput(c, list, tab, i, len(titles)).Close {
								closing = i
							}
							tab.Children(func() {
								SessionTabContents(c, tab, props).Close.OnClick(func() {
									titles = slices.Delete(titles, i, i+1)
								})
							})
						}
					},
					BuildAdd: func() { ui.ButtonBase(c).Fill().Label("add") },
				})
				if closing >= 0 {
					titles = slices.Delete(titles, closing, closing+1)
					c.Invalidate()
				}
			}, 500, 44)
			rect := func(label string) ui.Rect {
				t.Helper()
				r, ok := tt.Find(label)
				if !ok {
					t.Fatalf("missing %q", label)
				}
				return r
			}
			tt.Advance(time.Second)
			first, middle, last, add := rect("Atlas"), rect("Studio"), rect("Cloud"), rect("add")
			if button := rect("close Studio"); button.W != button.H || button.H != theme.Current().Size.TabContentHeight {
				t.Fatalf("expected a square close button at full content height, got %v", button)
			}
			if err := tt.Click("close Studio"); err != nil {
				t.Fatal(err)
			}
			if !test.reduced {
				if rect("Cloud") != last || rect("add") != add {
					t.Fatal("closing a tab jumped the add button or clipped the trailing tab")
				}
				tt.Advance(80 * time.Millisecond)
				tabShift, addShift := last.X-rect("Cloud").X, add.X-rect("add").X
				if tabShift <= 0 || tabShift >= last.X-middle.X || math.Abs(float64(tabShift-addShift)) > 0.01 {
					t.Fatalf("tab and add button should move together, got %v and %v", tabShift, addShift)
				}
				moving := rect("Cloud")
				tt.PressButton(2, moving.X+moving.W/2, moving.Y+moving.H/2)
				tt.CancelPress()
				tt.Advance(time.Second)
			}
			if rect("Atlas") != first || rect("Cloud").X != middle.X {
				t.Fatal("closing the middle tab should only move its successors")
			}
			before := rect("add").X
			x, y := middle.X+last.W/2, middle.Y+middle.H/2
			tt.PressButton(2, x, y)
			tt.ReleaseButton(2, x, y)
			if !test.reduced {
				tt.Advance(80 * time.Millisecond)
				if x := rect("add").X; x <= middle.X || x >= before {
					t.Fatalf("add button did not slide after the last tab closed, x=%v", x)
				}
				tt.Advance(time.Second)
			}
			if x := rect("add").X; x != middle.X {
				t.Fatalf("add button landed at %v, want %v", x, middle.X)
			}
		})
	}
}

func TestTabTitleFollowsTheWindowMaterialImmediately(t *testing.T) {
	previous := theme.Current()
	t.Cleanup(func() { theme.Set(previous) })

	const scale = 3
	for _, props := range []SessionTabProps{
		{Variant: SessionTabTerminal, Title: "Atlas Terminal", State: ConnDisconnected},
		{Variant: SessionTabFiles, Title: "Atlas Files", State: ConnError, Selected: true},
	} {
		props.ReduceMotion = true
		var material color.NRGBA
		tt := ui.NewTester(func(c *ui.Context) {
			Install(c)
			c.Root().Background(Color(material))
			tab := SessionTab(c, props).Absolute().Top(16).Left(18)
			tab.Children(func() { SessionTabContents(c, tab, props) })
		}, 300, 76)
		tt.SetScale(scale)
		// Use sampled macOS backdrops; revisit light before the transition settles.
		for _, dark := range []bool{false, true, false} {
			theme.Set(theme.ForAppearance(dark))
			material = theme.Hex("#e7e5e6")
			if dark {
				material = theme.Hex("#424142")
			}
			tt.Frame()
			for _, advance := range []time.Duration{0, 80 * time.Millisecond} {
				tt.Advance(advance)
				img := tt.Image()
				bg := color.NRGBA(img.RGBAAt(24*scale, 30*scale))
				_, ratio := strongestButtonInk(img, image.Rect(52*scale, 23*scale, 98*scale, 37*scale), bg)
				if ratio < 4.5 {
					t.Fatalf("%s dark=%t after %s: title contrast %.2f", props.Title, dark, advance, ratio)
				}
			}
		}
	}
}
