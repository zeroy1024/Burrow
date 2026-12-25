package uikit

import (
	"errors"
	"image/color"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
)

func TestInsetIconButtonGeometry(t *testing.T) {
	base := theme.Current()
	value := "secret"
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		ui.Column(c).Fill().Children(func() {
			PasswordInput(c, &value, InputProps{Label: "Password"})
		})
	}, 240, 64)
	tt.Frame()
	field, found := tt.Find("Password")
	toggle, shown := tt.Find(locales.T("messageShowPassword"))
	inset := (field.H - toggle.H) / 2
	if !found || !shown || field.H != base.Size.Control || toggle.H != base.Size.ControlXs ||
		toggle.W != toggle.H || toggle.Y-field.Y != inset || field.X+field.W-toggle.X-toggle.W != inset {
		t.Fatalf("password field %v and reveal button %v are not concentric", field, toggle)
	}
	for _, gap := range []float32{inset, base.Space.XS, (base.Size.Control - base.Size.TabContentHeight) / 2, 2 * base.Space.XS} {
		if got := iconButtonRadius(base, IconButtonProps{ControlInset: gap}); got != max(0, base.Radius.Control-gap) {
			t.Errorf("button radius %v and inset %v do not match control radius %v", got, gap, base.Radius.Control)
		}
	}
}

func TestSearchClearFeedbackStaysInsideField(t *testing.T) {
	th := theme.Current()
	for _, height := range []float32{th.Size.ControlMd, th.Size.ControlLg} {
		query := "prod"
		tt := ui.NewTester(func(c *ui.Context) {
			Install(c)
			ui.Column(c).Fill().Padding(8).Children(func() {
				SearchField(c, &query, SearchProps{Variant: SearchFilter, Height: height, Label: "Query"}).Root.Label("Search")
			})
		}, 240, 64)
		tt.Frame()
		field, found := tt.Find("Search")
		clear, shown := tt.Find(locales.T("messageClearSearch"))
		if !found || !shown || clear.W != height || clear.H != height || clear.Y != field.Y ||
			clear.X+clear.W != field.X+field.W {
			t.Fatalf("clear target %v does not fill the trailing edge of %v", clear, field)
		}
		x, y := clear.X+clear.W/2, clear.Y
		tt.Move(x, y+height/2)
		tt.Advance(2 * th.Motion.Duration.Focus)
		frame := tt.Image()
		if frame.RGBAAt(int(x), int(y+1)) == frame.RGBAAt(int(x), int(y+th.Space.XXS+1)) {
			t.Errorf("missing inset hover feedback for a %vpx filter", height)
		}
		tt.ClickAt(x, y+1)
		if query != "" {
			t.Fatalf("clicking outside the hover fill did not clear %q", query)
		}
	}
}

func TestGroupedControlsUseLocalFills(t *testing.T) {
	original := theme.Current()
	t.Cleanup(func() { theme.Set(original) })
	for _, base := range []*theme.Theme{theme.Light(), theme.Dark()} {
		t.Run(base.Name, func(t *testing.T) {
			theme.Set(base)
			font, size, value := "Mono", 13.0, ""
			tt := ui.NewTester(func(c *ui.Context) {
				Install(c)
				SetBackdropTranslucent(c, true)
				ui.Column(c).Fill().Padding(8).Gap(8).Children(func() {
					SettingsGroupBody(c).Padding(8).Gap(6).Children(func() {
						Select(c, &font, StringOptions([]string{"Mono"}), SelectProps{Label: "Font"})
						NumberInput(c, &size, NumberInputProps{Label: "Size", Width: 64, Min: 9, Max: 24, Step: 0.5})
						ui.Row(c).Gap(6).Children(func() {
							ShortcutField(c, ShortcutFieldProps{Label: "Binding", Keys: []string{"Ctrl", "K"}})
							IconButton(c, IconRetry, IconButtonProps{Label: "Reset", Variant: IconOnGroup})
						})
					})
					Inset(c).Children(func() { Button(c, "Pause", ButtonProps{}) })
					Input(c, &value, InputProps{Label: "Outside"})
				})
			}, 240, 244)
			tt.SetScale(2)
			tt.Move(0, 0)
			check := func(label string, want color.NRGBA) ui.Rect {
				t.Helper()
				tt.Advance(2 * base.Motion.Duration.Focus)
				r, ok := tt.Find(label)
				if !ok {
					t.Fatalf("missing control %q", label)
				}
				if got := color.NRGBA(tt.Image().RGBAAt(int((r.X+r.W/2)*2), int((r.Y+4)*2))); got != want {
					t.Errorf("%s fill %v, want %v", label, got, want)
				}
				return r
			}
			s := base.Color.Surface
			if got := color.NRGBA(tt.Image().RGBAAt(24, 24)); got != s.SettingsGroup {
				t.Errorf("settings group fill %v, want %v", got, s.SettingsGroup)
			}
			check("Font", s.ControlStrong)
			number := check("Size", s.ControlStrong)
			// Sample the stepper fill left of its upper arrow.
			if got := color.NRGBA(tt.Image().RGBAAt(int((number.X+number.W+base.Space.XS+5)*2), int((number.Y+4)*2))); got != s.ControlStrong {
				t.Errorf("stepper fill %v, want %v", got, s.ControlStrong)
			}
			button := check("Pause", s.ControlStrong)
			check("Outside", s.Control)
			binding := check("Binding", s.ControlStrong)
			tt.Move(binding.X+8, binding.Y+8)
			check("Binding", s.ControlPressed)
			key, ok := tt.Find("Ctrl")
			if !ok || color.NRGBA(tt.Image().RGBAAt(int((key.X+3)*2), int((key.Y+5)*2))) == s.ControlPressed {
				t.Error("shortcut keycap disappeared on hover")
			}
			reset, ok := tt.Find("Reset")
			if !ok {
				t.Fatal("missing reset button")
			}
			tt.Move(reset.X+8, reset.Y+8)
			check("Reset", s.ControlStrong)
			tt.Move(button.X+button.W/2, button.Y+button.H/2)
			check("Pause", s.ControlPressed)
			tt.Press(button.X+button.W/2, button.Y+button.H/2)
			check("Pause", s.GroupControlPressed)
			tt.Release(button.X+button.W/2, button.Y+button.H/2)
			tt.Move(number.X+8, number.Y+8)
			check("Size", s.ControlPressed)
			tt.ClickAt(number.X+8, number.Y+8)
			check("Size", s.Card)
			theme.Set(theme.WithSurfacePreferences(base, true, false))
			tt.SetPreferences(ui.Preferences{HighContrast: true})
			check("Font", s.Control)
		})
	}
}

func TestGroupedAuxiliaryControlsAndRaisedFill(t *testing.T) {
	original := theme.Current()
	t.Cleanup(func() { theme.Set(original) })
	for _, base := range []*theme.Theme{theme.Light(), theme.Dark()} {
		t.Run(base.Name, func(t *testing.T) {
			theme.Set(base)
			tt := ui.NewTester(func(c *ui.Context) {
				Install(c)
				ui.Column(c).Fill().Padding(8).Gap(8).Background(Color(base.Color.Surface.Card)).Children(func() {
					Inset(c, InsetProps{Raised: true}).FillWidth().Gap(6).Children(func() {
						SchemeCard(c, SchemeCardProps{Name: "Nord", Background: base.Color.Surface.Terminal}, func() {})
						DirectoryListEditor(c, []string{"/tmp/work"}, DirectoryListEditorProps{
							Title: "Upload", Icon: IconUpload,
						})
					})
					node := ui.ButtonBase(c).Label("Hop").Height(32).FillWidth().FocusRing(false)
					node.Background(RaisedFill(base, node))
				})
			}, 260, 320)
			tt.SetScale(2)
			settle := func() { tt.Advance(2 * base.Motion.Duration.Focus) }
			sample := func(rect ui.Rect) color.NRGBA {
				return color.NRGBA(tt.Image().RGBAAt(int((rect.X+rect.W/2)*2), int((rect.Y+4)*2)))
			}
			mustFind := func(label string) ui.Rect {
				t.Helper()
				rect, ok := tt.Find(label)
				if !ok {
					t.Fatalf("missing control %q", label)
				}
				return rect
			}

			surface := base.Color.Surface
			tt.Move(0, 0)
			settle()
			schemeRect := mustFind("Nord")
			if got := color.NRGBA(tt.Image().RGBAAt(int((schemeRect.X+3)*2), int((schemeRect.Y+schemeRect.H/2)*2))); got != surface.ControlStrong {
				t.Errorf("grouped scheme card fill = %v, want %v", got, surface.ControlStrong)
			}
			if schemeRect.H < base.Size.SchemePreviewHeight {
				t.Fatalf("scheme preview must fit its card: card=%v", schemeRect)
			}
			rmRect := mustFind(locales.T("messageRemoveDirectory") + "/tmp/work")
			tt.Move(rmRect.X+rmRect.W/2, rmRect.Y+rmRect.H/2)
			settle()
			if got := sample(rmRect); got != surface.ControlStrong {
				t.Errorf("directory remove hover fill = %v, want %v", got, surface.ControlStrong)
			}

			hopRect := mustFind("Hop")
			tt.Move(0, 0)
			settle()
			if got := sample(hopRect); got != surface.Raised {
				t.Errorf("raised rest fill = %v, want %v", got, surface.Raised)
			}
			wantHover, wantPressed := base.Color.State.Hover, surface.SettingsGroup
			if base.IsDark {
				wantHover, wantPressed = surface.Control, surface.ControlStrong
			}
			tt.Move(hopRect.X+hopRect.W/2, hopRect.Y+hopRect.H/2)
			settle()
			if got := sample(hopRect); got != wantHover || got == surface.Sunken {
				t.Errorf("raised hover fill = %v, want %v distinct from sunken %v", got, wantHover, surface.Sunken)
			}
			tt.Press(hopRect.X+hopRect.W/2, hopRect.Y+hopRect.H/2)
			settle()
			if got := sample(hopRect); got != wantPressed || got == surface.Sunken {
				t.Errorf("raised pressed fill = %v, want %v distinct from sunken %v", got, wantPressed, surface.Sunken)
			}
			tt.Release(hopRect.X+hopRect.W/2, hopRect.Y+hopRect.H/2)
		})
	}
}

func TestFocusedFieldMatchesModalPanel(t *testing.T) {
	original := theme.Current()
	t.Cleanup(func() { theme.Set(original) })
	th := theme.Dark()
	theme.Set(th)
	for _, compact := range []bool{true, false} {
		open, value := true, ""
		tt := ui.NewTester(func(c *ui.Context) {
			Install(c)
			Modal(c, &open, ModalProps{Title: "Panel", Compact: compact, Motion: MotionReduce}, func(ModalParts) {
				Input(c, &value, InputProps{Label: "Name"}).AutoFocus()
			})
		}, 640, 480)
		tt.Advance(2 * th.Motion.Duration.Focus)
		field, ok := tt.Find("Name")
		if !ok || !tt.Focused("Name") {
			t.Fatal("expected focused modal input")
		}
		want := th.Color.Surface.Card
		if compact {
			want = th.Color.Surface.Raised
		}
		got := color.NRGBA(tt.Image().RGBAAt(int(field.X+field.W/2), int(field.Y+4)))
		if got != want {
			t.Errorf("compact=%v: focused input fill %v, want panel fill %v", compact, got, want)
		}
	}
}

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
			rest, hover, active := surface.Color.Surface.Control, surface.Color.Surface.ControlStrong, surface.Color.Surface.Card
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
			expectControl(name, nameBounds, high.Color.Border.Input, high.Color.Surface.Control)

			next := theme.ForAppearance(!surface.IsDark)
			theme.Set(next)
			tt.Frame()
			if _, fill := colors(nameBounds); fill != next.Color.Surface.Control {
				t.Errorf("first frame after theme change has fill %v, want %v", fill, next.Color.Surface.Control)
			}
		})
	}
}

func TestNestedFieldInsetsAndControlHeights(t *testing.T) {
	th := theme.Current()
	for _, compact := range []bool{false, true} {
		size, height := SizeDefault, th.Size.Control
		if compact {
			size, height = SizeSm, th.Size.ControlSm
		}
		selected, values := 0, []string{"KEY=value"}
		tt := ui.NewTester(func(c *ui.Context) {
			Install(c)
			ui.Column(c).Fill().Children(func() {
				Segmented(c, &selected, SegmentItems([]string{"First", "Last"}), SegmentedProps{
					Size: size, Label: "Track", Motion: MotionReduce,
				})
				ChipInput(c, &values, ChipInputProps{Label: "Tags", ReadOnly: true})
			})
		}, 280, 100)
		tt.Frame()
		find := func(label string) ui.Rect {
			t.Helper()
			r, ok := tt.Find(label)
			if !ok {
				t.Fatalf("missing %q in %v", label, tt.Texts())
			}
			return r
		}
		track, first, last := find("Track"), find("First"), find("Last")
		if track.H != height || first.X-track.X != th.Space.XXS || first.Y-track.Y != th.Space.XXS ||
			track.X+track.W-last.X-last.W != th.Space.XXS || track.H-first.H != 2*th.Space.XXS {
			t.Errorf("uneven segment insets: track=%v first=%v last=%v", track, first, last)
		}
		field, text := find("Tags"), find(values[0])
		if field.H != th.Size.Control || text.X-field.X != th.Space.XXS+th.Space.XS {
			t.Errorf("chip field must count its own border in the inset: field=%v text=%v", field, text)
		}
	}
}

func TestFieldErrorBubbleAvoidsLayoutShiftAndFollowsFocusOrHover(t *testing.T) {
	original := theme.Current()
	t.Cleanup(func() { theme.Set(original) })
	theme.Set(theme.Light())

	var host, user, errMsg, key string
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		c.Root().Background(Color(theme.Current().Color.Surface.Card))
		FormSection(c, "", func() {
			FormRow(c, "Host", FormRowProps{Key: "host"}, func() ui.Element {
				return Input(c, &host, InputProps{Label: "Host", Error: errMsg}).FillWidth()
			})
			FormRow(c, "User", FormRowProps{Key: "user"}, func() ui.Element {
				return Input(c, &user, InputProps{Label: "User"}).FillWidth()
			})
			FormRow(c, "Key", FormRowProps{Key: "key"}, func() ui.Element {
				return Select(c, &key, []Option[string]{{Value: "id_ed25519", Label: "id_ed25519"}}, SelectProps{
					Label: "Key", Error: errMsg, Motion: MotionReduce,
				})
			})
		}).Padding(16)
	}, 360, 220)
	settle := func() { tt.Advance(2 * theme.Current().Motion.Duration.Focus) }
	tt.Move(0, 0)
	settle()

	hostBounds, ok := tt.Find("Host")
	if !ok {
		t.Fatal("missing Host input")
	}
	userBoundsBefore, ok := tt.Find("User")
	if !ok {
		t.Fatal("missing User input")
	}
	keyBoundsBefore, ok := tt.Find("Key")
	if !ok {
		t.Fatal("missing Key selector")
	}

	// Trigger error while unfocused: layout must stay pixel-identical and bubble stays hidden.
	errMsg = "Host is required"
	tt.Frame()
	settle()
	if got, _ := tt.Find("User"); got != userBoundsBefore {
		t.Fatalf("User shifted from %v to %v when Host error appeared", userBoundsBefore, got)
	}
	if got, _ := tt.Find("Key"); got != keyBoundsBefore {
		t.Fatalf("Key shifted from %v to %v when Host error appeared", keyBoundsBefore, got)
	}
	if tt.HasText(errMsg) {
		t.Fatal("error bubble showed while errored fields were neither focused nor hovered")
	}

	// Focusing Host shows the floating bubble without shifting sibling rows,
	// and does not duplicate the accessible error description.
	tt.ClickAt(hostBounds.X+hostBounds.W/2, hostBounds.Y+hostBounds.H/2)
	settle()
	if !tt.HasText(errMsg) {
		t.Fatal("error bubble did not appear on focused errored input")
	}
	if info, ok := tt.AccessByRole(ui.RoleTextField, "Host"); !ok || !info.Invalid || info.Description != errMsg {
		t.Fatalf("Host Access = (%+v, ok=%v), want Invalid=true Description=%q", info, ok, errMsg)
	}
	if got, _ := tt.Find("User"); got != userBoundsBefore {
		t.Fatalf("User shifted from %v to %v while error bubble was visible", userBoundsBefore, got)
	}

	// Clicking User right beneath the pass-through bubble focuses User and hides Host's bubble.
	tt.ClickAt(userBoundsBefore.X+userBoundsBefore.W/2, userBoundsBefore.Y+userBoundsBefore.H/2)
	settle()
	if !tt.Focused("User") {
		t.Fatal("clicking User behind pass-through error bubble did not focus User")
	}
	if tt.HasText(errMsg) {
		t.Fatal("error bubble stayed visible after moving focus to a valid field")
	}

	// Hovering Host reveals the error bubble without needing focus.
	tt.Move(hostBounds.X+hostBounds.W/2, hostBounds.Y+hostBounds.H/2)
	settle()
	if !tt.HasText(errMsg) {
		t.Fatal("hovering errored input did not reveal floating error bubble")
	}

	// Opening Select suppresses its error bubble so dropdown options stay unobstructed.
	tt.ClickAt(keyBoundsBefore.X+keyBoundsBefore.W/2, keyBoundsBefore.Y+keyBoundsBefore.H/2)
	settle()
	if !tt.HasText("id_ed25519") {
		t.Fatal("Select dropdown did not open")
	}
	if tt.HasText(errMsg) {
		t.Fatal("Select error bubble remained visible over its open popup")
	}
}

func TestFieldErrorBubbleScrollClippingAndPlacement(t *testing.T) {
	original := theme.Current()
	t.Cleanup(func() { theme.Set(original) })
	theme.Set(theme.Light())

	var scroll ui.ScrollState
	var topVal, aboveVal string
	topErr := "Top field invalid"
	aboveErr := "Above field invalid"
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		c.Root().Background(Color(theme.Current().Color.Surface.Card))
		ui.Column(c).Fill().Padding(16).Gap(12).Children(func() {
			// Reserve a header area above the scroll container so scrolling TopField
			// slightly above the viewport keeps its raw coordinates inside the window.
			ui.Box(c).FillWidth().Height(80).Shrink(0)
			ui.Scroll(c).Key("form-scroll").FillWidth().Height(90).TrackScroll(&scroll).Children(func() {
				ui.Column(c).FillWidth().Shrink(0).Gap(8).Children(func() {
					Input(c, &topVal, InputProps{Label: "TopField", Error: topErr}).FillWidth().Shrink(0)
					ui.Box(c).FillWidth().Height(260).Shrink(0)
				})
			})
			Input(c, &aboveVal, InputProps{Label: "AboveField", Error: aboveErr, ErrorAbove: true}).FillWidth()
		})
	}, 360, 320)
	settle := func() { tt.Advance(2 * theme.Current().Motion.Duration.Focus) }
	tt.Move(0, 0)
	settle()

	// Focus TopField while visible in the scroll viewport -> bubble shows.
	topBounds, ok := tt.Find("TopField")
	if !ok {
		t.Fatal("missing TopField")
	}
	tt.ClickAt(topBounds.X+topBounds.W/2, topBounds.Y+topBounds.H/2)
	settle()
	if !tt.HasText(topErr) {
		t.Fatal("expected TopField error bubble while visible")
	}

	// Scroll TopField just above the scroll viewport (still inside window over header) -> bubble must hide.
	if scroll.MaxY < 150 {
		t.Fatalf("scroll container did not overflow: MaxY=%v", scroll.MaxY)
	}
	scroll.Y = 48
	tt.Frame()
	settle()
	if tt.HasText(topErr) {
		t.Fatal("error bubble floated over header after scrolling anchor above scroll viewport")
	}

	// Scroll TopField far above the entire window -> bubble must remain hidden.
	scroll.Y = 200
	tt.Frame()
	settle()
	if tt.HasText(topErr) {
		t.Fatal("error bubble stayed visible after scrolling anchor far out of window")
	}

	// Scroll TopField back into view -> bubble reappears while still focused.
	scroll.Y = 0
	tt.Frame()
	settle()
	if !tt.HasText(topErr) {
		t.Fatal("error bubble did not reappear after scrolling anchor back into viewport")
	}

	// ErrorAbove places the bubble above the input rather than below it.
	aboveBounds, ok := tt.Find("AboveField")
	if !ok {
		t.Fatal("missing AboveField")
	}
	tt.ClickAt(aboveBounds.X+aboveBounds.W/2, aboveBounds.Y+aboveBounds.H/2)
	settle()
	bubbleBounds, ok := tt.Find(aboveErr)
	if !ok {
		t.Fatal("missing AboveField error bubble")
	}
	if bubbleBounds.Y+bubbleBounds.H > aboveBounds.Y {
		t.Fatalf("ErrorAbove bubble %v was not placed above input %v", bubbleBounds, aboveBounds)
	}
}

func TestFieldErrorNarrowPortChipMultiSelectAndShortcut(t *testing.T) {
	original := theme.Current()
	t.Cleanup(func() { theme.Set(original) })
	theme.Set(theme.Light())

	var port = "99999"
	portErr := "Port out of range"
	var chips = []string{"BAD"}
	chipPropErr := "Use KEY=VALUE"
	var selected = []string{"prod"}
	multiErr := "Pick a target"
	var multiHandle ui.Handle
	shortcutErr := "Shortcut already used"

	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		c.Root().Background(Color(theme.Current().Color.Surface.Card))
		ui.Column(c).Fill().Padding(16).Gap(12).Children(func() {
			PortInput(c, &port, InputProps{Label: "Port", Width: theme.Current().Size.FormLabel, Error: portErr})
			res := ChipInput(c, &chips, ChipInputProps{
				Label: "Env", Error: chipPropErr,
				Validate: func(v string) error {
					if !strings.Contains(v, "=") {
						return errors.New(chipPropErr)
					}
					return nil
				},
			})
			if res.Changed && res.Error == "" {
				chipPropErr = ""
			}
			MultiSelect(c, &selected, []Option[string]{{Value: "prod", Label: "Prod"}}, MultiSelectProps{
				Label: "Targets", Handle: &multiHandle, Error: multiErr, Motion: MotionReduce,
			})
			ShortcutField(c, ShortcutFieldProps{
				Label: "Binding", Keys: []string{"Cmd", "N"}, Recording: true, Error: shortcutErr,
			})
		})
	}, 400, 280)
	tt.UseScreenReader()
	settle := func() { tt.Advance(2 * theme.Current().Motion.Duration.Focus) }
	tt.Move(0, 0)
	settle()

	// ShortcutField must not emit a floating error bubble or announce duplicate errors.
	if tt.HasText(shortcutErr) {
		t.Fatal("ShortcutField unexpectedly rendered a floating error bubble")
	}
	// None of the errored fields are focused yet, so no announcement storm should fire.
	if got := tt.Announcements(); len(got) != 0 {
		t.Fatalf("unfocused errored fields triggered announcements %v, want none", got)
	}

	// Narrow 72px PortInput must draw the danger (!) indicator inside the right side even when unfocused.
	portBounds, ok := tt.Find("Port")
	if !ok {
		t.Fatal("missing Port input")
	}
	img := tt.Image()
	dangerText := theme.Current().Color.Danger.Text
	foundDangerIcon := false
	for y := int(portBounds.Y) + 4; y < int(portBounds.Y+portBounds.H)-4; y++ {
		for x := int(portBounds.X+portBounds.W) - 24; x < int(portBounds.X+portBounds.W)-4; x++ {
			px := img.RGBAAt(x, y)
			if absDiffU8(px.R, dangerText.R) < 40 && absDiffU8(px.G, dangerText.G) < 40 && absDiffU8(px.B, dangerText.B) < 40 {
				foundDangerIcon = true
				break
			}
		}
		if foundDangerIcon {
			break
		}
	}
	if !foundDangerIcon {
		t.Fatal("narrow 72px PortInput did not render its trailing danger indicator icon")
	}

	// ChipInput exposes error on its text input and clears immediately when removing the last invalid chip.
	if info, ok := tt.AccessByRole(ui.RoleTextField, "Env"); !ok || !info.Invalid || info.Description != chipPropErr {
		t.Fatalf("ChipInput text field Access = (%+v, ok=%v), want Invalid=true Description=%q", info, ok, chipPropErr)
	}
	if err := tt.Click(locales.T("messageDelete3") + "BAD"); err != nil {
		t.Fatalf("click remove invalid chip: %v", err)
	}
	settle()
	if len(chips) != 0 {
		t.Fatalf("chips after remove = %v, want empty", chips)
	}
	if info, ok := tt.AccessByRole(ui.RoleTextField, "Env"); !ok || info.Invalid {
		t.Fatalf("ChipInput remained invalid after removing last invalid chip: %+v", info)
	}

	// MultiSelect supports Handle.Focus(), announces once on focus, and hides bubble when popup opens.
	_ = tt.Announcements()
	multiHandle.Focus()
	tt.Frame()
	settle()
	if !tt.HasText(multiErr) {
		t.Fatal("MultiSelect error bubble did not appear after Handle.Focus()")
	}
	if got := tt.Announcements(); len(got) != 1 || got[0] != multiErr {
		t.Fatalf("Announcements after focusing MultiSelect = %v, want [%q]", got, multiErr)
	}
	multiBounds, _ := tt.Find("Targets")
	tt.ClickAt(multiBounds.X+multiBounds.W/2, multiBounds.Y+multiBounds.H/2)
	settle()
	if tt.HasText(multiErr) {
		t.Fatal("MultiSelect error bubble stayed visible while dropdown popup was open")
	}
}

func TestMicroInsetSegmentedChipAndHeaderGeometry(t *testing.T) {
	th := theme.Current()

	// Compact Segmented uses 2px micro-inset: 28px -> 24px and 24px -> 20px.
	selA, selB := 0, 0
	var chips []string
	var multi []string
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		ui.Column(c).Fill().Padding(th.Space.SM).Gap(th.Space.SM).Children(func() {
			Segmented(c, &selA, SegmentItems([]string{"Alpha", "Beta"}), SegmentedProps{Label: "DefaultSeg", Motion: MotionReduce})
			Segmented(c, &selB, SegmentItems([]string{"One", "Two"}), SegmentedProps{Label: "SmallSeg", Size: SizeSm, Motion: MotionReduce})
			ChipInput(c, &chips, ChipInputProps{Label: "ChipField", Placeholder: "Add"})
			MultiSelect(c, &multi, StringOptions([]string{"Prod"}), MultiSelectProps{Label: "MultiField", Placeholder: "Pick", Motion: MotionReduce})
			SiderHeader(c, SiderHeaderProps{Title: "Hosts", AddLabel: "AddHost", AddIcon: IconSVG(IconPlus)})
		})
	}, 360, 260)
	tt.Frame()

	must := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %q", label)
		}
		return r
	}

	defTrack, defSeg := must("DefaultSeg"), must("Alpha")
	if defTrack.H != th.Size.Control || defSeg.H != th.Size.Control-2*th.Space.XXS || defSeg.Y-defTrack.Y != th.Space.XXS {
		t.Fatalf("default Segmented track=%v seg=%v, want 2px micro-inset", defTrack, defSeg)
	}
	smTrack, smSeg := must("SmallSeg"), must("One")
	if smTrack.H != th.Size.ControlSm || smSeg.H != th.Size.ControlSm-2*th.Space.XXS || smSeg.Y-smTrack.Y != th.Space.XXS {
		t.Fatalf("small Segmented track=%v seg=%v, want 2px micro-inset", smTrack, smSeg)
	}

	// ChipInput and MultiSelect must keep their 28px height when populated.
	emptyChipH := must("ChipField").H
	emptyMultiH := must("MultiField").H
	chips = []string{"prod"}
	multi = []string{"Prod"}
	tt.Frame()
	if got := must("ChipField").H; got != emptyChipH || got != th.Size.Control {
		t.Fatalf("ChipInput height jumped from %v to %v (want %v)", emptyChipH, got, th.Size.Control)
	}
	if got := must("MultiField").H; got != emptyMultiH || got != th.Size.Control {
		t.Fatalf("MultiSelect height jumped from %v to %v (want %v)", emptyMultiH, got, th.Size.Control)
	}
	if got := iconButtonRadius(th, IconButtonProps{ControlInset: th.Space.XS}); got != th.Radius.Chip {
		t.Fatalf("chip remove button radius = %v, want %v", got, th.Radius.Chip)
	}

	// SiderHeader add button sits symmetrically 8px from top, bottom, and right of the 44px header.
	addBtn := must("AddHost")
	if addBtn.W != th.Size.Control || addBtn.H != th.Size.Control {
		t.Fatalf("SiderHeader add button = %v, want %vx%v", addBtn, th.Size.Control, th.Size.Control)
	}
}

func TestModalCloseButtonAlignsWithFooterRightEdge(t *testing.T) {
	th := theme.Current()
	open := true
	var panelRect, footerBtn ui.Rect
	tt := ui.NewTester(func(c *ui.Context) {
		Install(c)
		Modal(c, &open, ModalProps{Title: "Settings", Icon: IconSVG(IconSettings), CloseLabel: "CloseDialog", Motion: MotionReduce}, func(parts ModalParts) {
			ModalBody(c).Children(func() { Text(c, "Body", TextProps{}) })
			ModalFooter(c).Children(func() {
				ui.Spacer(c)
				Button(c, "SaveAction", ButtonProps{})
			})
			panelRect = parts.Panel.LayoutBounds()
		})
	}, 720, 480)
	tt.Frame()
	tt.Frame()
	closeBtn, ok := tt.Find("CloseDialog")
	if !ok {
		t.Fatal("missing CloseDialog")
	}
	footerBtn, ok = tt.Find("SaveAction")
	if !ok {
		t.Fatal("missing SaveAction")
	}
	closeRight := panelRect.X + panelRect.W - (closeBtn.X + closeBtn.W)
	footerRight := panelRect.X + panelRect.W - (footerBtn.X + footerBtn.W)
	if closeRight != th.Space.XXL || closeRight != footerRight {
		t.Fatalf("close right inset = %v, footer right inset = %v, want %v", closeRight, footerRight, th.Space.XXL)
	}
}
