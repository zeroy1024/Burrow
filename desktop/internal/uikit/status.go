package uikit

import (
	"fmt"
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/zeroy1024/Burrow/core/design/theme"
	"github.com/zeroy1024/Burrow/desktop/internal/locales"
)

type BadgeProps struct {
	Tone    Tone
	Dot     bool
	Size    Size
	Surface *theme.Theme
}

func Badge(c *ui.Context, text string, props BadgeProps) ui.Element {
	t := theme.Current()
	if props.Surface != nil {
		t = props.Surface
	}
	height, font := t.Size.BadgeSmall, t.Font.Size.Caption
	if props.Size == SizeMd || props.Size == SizeLg {
		height, font = t.Size.BadgeMedium, t.Font.Size.Footnote
	}
	background, ink, dot := BadgeColors(t, props.Tone)
	return ui.Row(c).Height(height).Shrink(0).PaddingX(t.Space.SM).Gap(t.Space.XS).AlignItems(ui.Center).
		Radius(t.Radius.Pill).Background(Color(background)).TextColor(Color(ink)).Children(func() {
		if props.Dot {
			ui.Box(c).Size(t.Size.DotSm, t.Size.DotSm).Radius(t.Radius.Pill).Background(Color(dot)).PassThrough()
		}
		ui.Text(c, text).FontSize(font).SingleLine().PassThrough()
	})
}

// BadgeColors returns the background, label, and dot colors for a status tone.
func BadgeColors(t *theme.Theme, tone Tone) (background, ink, dot color.NRGBA) {
	switch tone {
	case ToneAccent:
		return t.Color.Accent.Subtle, t.Color.Text.AccentStrong, t.Color.Accent.Indicator
	case ToneSuccess:
		return t.Color.Success.Subtle, t.Color.Success.Text, t.Color.Success.Default
	case ToneWarning:
		return t.Color.Warning.Subtle, t.Color.Warning.TextStrong, t.Color.Warning.Default
	case ToneDanger:
		return t.Color.Danger.Subtle, t.Color.Danger.Text, t.Color.Danger.Default
	case ToneMuted, ToneSecondary, ToneTertiary:
		return t.Color.Surface.Field, t.Color.Text.Tertiary, t.Color.Status.Offline
	case ToneOnAccent:
		return t.Color.Accent.Solid, t.Color.Text.OnAccent, t.Color.Text.OnAccent
	}
	return t.Color.Surface.Control, t.Color.Text.NeutralBadge, t.Color.Status.Offline
}

type CountStyle uint8

const (
	CountQuiet CountStyle = iota
	CountAccent
	CountInline
)

type CountProps struct {
	Style CountStyle
	Max   int
}

func Count(c *ui.Context, count int, props CountProps) ui.Element {
	t := theme.Current()
	label := strconv.Itoa(count)
	if props.Max > 0 {
		label = strconv.Itoa(max(0, count))
		if count > props.Max {
			label = strconv.Itoa(props.Max) + "+"
		}
	}
	if props.Style == CountInline {
		label = "+" + label
	}
	e := ui.Text(c, label).FontFeatures("tnum").SingleLine().PassThrough()
	switch props.Style {
	case CountAccent:
		e.Height(t.Size.Keycap).MinWidth(t.Size.Keycap).PaddingX(t.Space.XS).Radius(t.Radius.Pill).
			FontSize(t.Font.Size.Caption).FixedLineHeight(t.Size.Keycap).TextAlign(ui.Center).
			Background(Color(t.Color.Accent.Solid)).TextColor(Color(t.Color.Text.OnAccent))
	case CountInline:
		e.FontSize(t.Font.Size.Caption)
	default:
		e.FontSize(t.Font.Size.Caption).TextColor(Color(t.Color.Text.Quaternary))
	}
	return e
}

type StatusPillProps struct{ Surface *theme.Theme }

func StatusPill(c *ui.Context, status Status, options ...StatusPillProps) ui.Element {
	var props StatusPillProps
	if len(options) != 0 {
		props = options[0]
	}
	var label string
	var tone Tone
	switch status {
	case StatusConnecting:
		label, tone = locales.T("messageConnecting2"), ToneWarning
	case StatusDisconnected:
		label, tone = locales.T("messageDisconnected"), ToneNeutral
	case StatusError:
		label, tone = locales.T("messageFailed"), ToneDanger
	case StatusRunning:
		label, tone = locales.T("messageInProgress"), ToneAccent
	case StatusDone:
		label, tone = locales.T("messageCompleted"), ToneSuccess
	case StatusPaused:
		label, tone = locales.T("messagePaused"), ToneMuted
	case StatusIntercepted:
		label, tone = locales.T("messageBlockedByPolicy"), ToneWarning
	case StatusPartialIntercepted:
		label, tone = locales.T("messagePartiallyBlocked"), ToneWarning
	case StatusPermissionDenied:
		label, tone = locales.T("messagePermissionDenied"), ToneDanger
	case StatusAuthFailed:
		label, tone = locales.T("messageAuthenticationFailed"), ToneDanger
	case StatusPartialFailed:
		label, tone = locales.T("messagePartiallyFailed"), ToneWarning
	case StatusRevoked:
		label, tone = locales.T("messageRevoked"), ToneMuted
	case StatusDisabled:
		label, tone = locales.T("messageDisabled"), ToneWarning
	case StatusEnabled:
		label, tone = locales.T("messageEnabled"), ToneSuccess
	case StatusStopping:
		label, tone = locales.T("messageStopping"), ToneWarning
	case StatusInterrupted:
		label, tone = locales.T("messageInterruptedUnknown"), ToneMuted
	default:
		label, tone = locales.T("messageConnected"), ToneSuccess
	}
	return Badge(c, label, BadgeProps{Tone: tone, Dot: true, Surface: props.Surface}).Role(ui.RoleStatus).Label(label)
}

type ActivityBadgeKind uint8

const (
	ActivityNewOutput ActivityBadgeKind = iota
	ActivityBell
)

func ActivityBadge(c *ui.Context, kind ActivityBadgeKind, surface *theme.Theme) ui.Element {
	t := theme.Current()
	if surface != nil {
		t = surface
	}
	badge := ui.Row(c).Shrink(0).Height(t.Size.BadgeSmall).PaddingX(t.Space.SM).AlignItems(ui.Center).Radius(t.Radius.Badge)
	if kind == ActivityBell {
		return Tip(c, badge.Label(locales.T("messageSessionBell")), locales.T("messageSessionBell")).
			Background(Color(t.Color.Warning.Tint14)).Children(func() {
			ui.Icon(c, IconSVG(IconBell)).Size(t.Size.BellIcon, t.Size.BellIcon).TextColor(Color(t.Color.Pane.BellText)).PassThrough()
		})
	}
	return badge.Gap(t.Space.XS).Background(Color(t.Color.Accent.Tint10)).PassThrough().Children(func() {
		ui.Box(c).Size(t.Size.DotSm, t.Size.DotSm).Radius(t.Radius.Pill).Background(Color(t.Color.Accent.Indicator)).PassThrough()
		ui.Text(c, locales.T("messageNewOutput")).FontSize(t.Font.Size.Caption).TextColor(Color(t.Color.Text.Accent)).SingleLine().PassThrough()
	})
}

type BannerProps struct {
	Tone     Tone
	Icon     *ui.SVG
	Action   string
	Actions  []string
	Trailing func()
}

type BannerResult struct {
	Root        ui.Element
	Action      bool
	ActionIndex int
}

func Banner(c *ui.Context, message string, props BannerProps) BannerResult {
	t := theme.Current()
	background, ink, glyph := t.Color.Surface.Control, t.Color.Text.Strong, t.Color.Text.Secondary
	switch props.Tone {
	case ToneAccent:
		background, ink, glyph = t.Color.Accent.Subtle, t.Color.Text.AccentStrong, t.Color.Accent.Indicator
	case ToneWarning:
		background, ink, glyph = t.Color.Warning.Subtle, t.Color.Warning.TextStrong, t.Color.Warning.Default
	case ToneDanger:
		background, ink, glyph = t.Color.Danger.Subtle, t.Color.Danger.Text, t.Color.Danger.Default
	}
	result := BannerResult{
		Root: ui.Row(c).FillWidth().Shrink(0).Padding(t.Space.SM, t.Space.MD).AlignItems(ui.Center).
			Radius(t.Radius.RailButton).Gap(t.Space.SM).Role(ui.RoleStatus).Label(message),
		ActionIndex: -1,
	}
	SurfaceFill(result.Root, Color(background))
	if props.Tone == ToneDanger {
		announced := ui.Local(result.Root, "uikit.banner.announced", func() string { return "" })
		if *announced != message {
			c.Announce(message)
			*announced = message
		}
	}
	result.Root.Children(func() {
		if props.Icon != nil {
			ui.Icon(c, props.Icon).Size(t.Size.IconSm, t.Size.IconSm).TextColor(Color(glyph)).PassThrough()
		}
		ui.Text(c, message).FontSize(t.Font.Size.Small).TextColor(Color(ink)).Grow(1).MinWidth(0).PassThrough()
		for index, label := range props.Actions {
			if Button(c.Key(label), label, ButtonProps{Size: SizeSm}).Clicked() {
				result.ActionIndex = index
				result.Action = result.Action || index == 0
			}
		}
		if props.Action != "" {
			result.Action = Button(c, props.Action, ButtonProps{Variant: ButtonPlain}).TextColor(Color(ink)).Clicked()
			if result.Action {
				result.ActionIndex = 0
			}
		}
		if props.Trailing != nil {
			props.Trailing()
		}
	})
	return result
}

type TestResultState uint8

const (
	TestPending TestResultState = iota
	TestOK
	TestFailed
)

type TestState struct {
	State               TestResultState
	Visible             bool
	Summary, Detail, ID string
	Elapsed             time.Duration
}

type TestResultProps struct {
	SuccessIcon, FailureIcon, InfoIcon *ui.SVG
	Motion                             MotionMode
}

type TestResultParts struct {
	Root, Label, Info ui.Element
}

func TestResult(c *ui.Context, state *TestState, props TestResultProps) TestResultParts {
	p := theme.Current()
	row := ui.Row(c).MinWidth(0).Shrink(1).Gap(p.Space.XS).AlignItems(ui.Center).
		Transition(ui.ElementTransition{Duration: p.Motion.Duration.Focus, Enter: &ui.Motion{}})
	parts := TestResultParts{Root: row}
	shown := float32(0)
	if state.Visible {
		shown = 1
	}
	alpha := Visual(row, "result-alpha", shown, p.Motion.Duration.Focus)
	row.Opacity(alpha).Hidden(alpha == 0 && !state.Visible)
	summary := state.Summary
	if summary == "" {
		switch state.State {
		case TestOK:
			summary = fmt.Sprintf(locales.T("messageConnectedMs2"), state.Elapsed.Milliseconds())
		case TestFailed:
			summary = locales.T("messageConnectionFailed")
		default:
			summary = locales.T("messageConnecting")
		}
	}
	announced := ui.Local(row, "uikit.testresult.announced", func() string { return "" })
	if state.State == TestPending {
		*announced = ""
	} else if state.Visible {
		if id := fmt.Sprintf("%d|%s|%s|%s", state.State, state.ID, summary, state.Detail); *announced != id {
			c.Announce(summary)
			*announced = id
		}
	}
	if props.SuccessIcon == nil {
		props.SuccessIcon = IconSVG(IconCheckCircle)
	}
	if props.FailureIcon == nil {
		props.FailureIcon = IconSVG(IconAlertCircle)
	}
	if props.InfoIcon == nil {
		props.InfoIcon = IconSVG(IconInfo)
	}
	row.Children(func() {
		stage := "testing"
		if state.State == TestOK {
			stage = "success"
		} else if state.State == TestFailed {
			stage = "failure"
		}
		ui.Row(c).Key(stage).MinWidth(0).Gap(p.Space.XS).AlignItems(ui.Center).
			Transition(ui.ElementTransition{Duration: p.Motion.Duration.Focus, Enter: &ui.Motion{}, Exit: &ui.Motion{}}).Children(func() {
			if state.State == TestPending {
				Spinner(c, SpinnerProps{Size: SizeXs, Tone: ToneSecondary, Label: locales.T("messageConnecting3"), Motion: props.Motion}).Size(p.Size.TestSpinner, p.Size.TestSpinner).Shrink(0)
				ui.Text(c, locales.T("messageConnecting")).FontSize(p.Font.Size.Small).TextColor(Color(p.Color.Text.Secondary)).MinWidth(0).SingleLine()
				return
			}
			icon, ink, glyph := props.SuccessIcon, p.Color.Success.Text, p.Color.Success.Default
			if state.State == TestFailed {
				icon, ink, glyph = props.FailureIcon, p.Color.Danger.Text, p.Color.Danger.Default
			}
			ui.Icon(c, icon).Size(p.Size.IconSm, p.Size.IconSm).Shrink(0).TextColor(Color(glyph))
			parts.Label = ui.Text(c, summary).FontSize(p.Font.Size.Small).TextColor(Color(ink)).MinWidth(0).SingleLine()
			if state.Detail != "" {
				TestResultTooltip(c, parts.Label, state.Detail)
			}
			if state.State == TestFailed {
				parts.Info = ui.Icon(c, props.InfoIcon).Size(p.Size.FormErrorIcon, p.Size.FormErrorIcon).Shrink(0).TextColor(Color(p.Color.Text.Tertiary))
				TestResultTooltip(c, parts.Info, state.Detail)
			}
		})
	})
	return parts
}

func TestResultTooltip(c *ui.Context, anchor ui.Element, detail string) {
	t := theme.Current()
	lines := strings.Split(detail, "\n")
	if len(lines) > 3 {
		lines = append(lines[:2], lines[len(lines)-1])
	}
	text := strings.Join(lines, "\n")
	anchor.Description(text)
	ui.TooltipBase(c, anchor, func(panel ui.Element) {
		StyleTooltip(panel).AttachTo(anchor, ui.AnchorTop, ui.AnchorBottom).Margin(0, 0, t.Space.SM, 0).
			Children(func() { ui.Text(c, text).Font(t.Font.Family.Mono).FontSize(t.Font.Size.Footnote) })
	})
}

type SpinnerProps struct {
	Size   Size
	Tone   Tone
	Label  string
	Motion MotionMode
}

func Spinner(c *ui.Context, props SpinnerProps) ui.Element {
	ink := Color(theme.Current().Color.Icon.Default)
	if props.Tone != ToneNeutral {
		ink = ToneColor(props.Tone)
	}
	return spinner(c, props, ink)
}

func spinner(c *ui.Context, props SpinnerProps, ink ui.Color) ui.Element {
	t := theme.Current()
	size := iconPx(t, props.Size)
	label := props.Label
	if label == "" {
		label = locales.T("messageProcessing2")
	}
	reduced, period := MotionReduced(c, props.Motion), t.Motion.Duration.Spin
	box := ui.Spinner(c).Size(size, size).Label(label).TextColor(ink)
	type cachedSpokes struct {
		rect  ui.Rect
		paths [12]ui.Path
	}
	cache := ui.Local(box, "uikit.spinner.spokes", func() cachedSpokes { return cachedSpokes{} })
	return box.Draw(func(p *ui.Painter, r ui.Rect) {
		const spokes = 12
		lead := 0
		if !reduced {
			elapsed := p.Now().UnixNano() % int64(period)
			step := int64(period) / spokes
			lead = int(elapsed / step)
			p.After(time.Duration(step - elapsed%step))
		}
		if cache.rect != r {
			cache.rect = r
			cx, cy := r.X+r.W/2, r.Y+r.H/2
			inner, outer := r.W*0.22, r.W*0.46
			for index := range spokes {
				angle := float64(index) * 2 * math.Pi / spokes
				sn, cs := math.Sincos(angle)
				x, y := float32(sn), float32(-cs)
				cache.paths[index].Reset().MoveTo(cx+x*inner, cy+y*inner).LineTo(cx+x*outer, cy+y*outer)
			}
		}
		width := r.W * 0.09
		for index := range spokes {
			alpha := 1 - float32((lead-index+spokes)%spokes)/spokes*0.85
			p.StrokePath(&cache.paths[index], width, ink.Alpha(alpha))
		}
	})
}

func TabSpinner(c *ui.Context, props SpinnerProps) ui.Element {
	t := theme.Current()
	reduced := MotionReduced(c, props.Motion)
	box := ui.Box(c).Size(t.Size.TabSpinner, t.Size.TabSpinner).Shrink(0).Role(ui.RoleProgress).
		Range(0, 1, -1).Label(locales.T("messageConnecting2"))
	type tabSpinnerPaths struct {
		rect       ui.Rect
		track, arc ui.Path
	}
	paths := ui.Local(box, "uikit.tabspinner.paths", func() tabSpinnerPaths { return tabSpinnerPaths{} })
	return box.Draw(func(p *ui.Painter, r ui.Rect) {
		stroke := t.Size.IconStroke
		cx, cy, radius := r.X+r.W/2, r.Y+r.H/2, (r.W-stroke)/2
		if paths.rect != r {
			paths.rect = r
			paths.track.Reset().Circle(cx, cy, radius)
		}
		p.StrokePath(&paths.track, stroke, Color(t.Color.Warning.Halo))
		phase := float32(0)
		if !reduced {
			phase = float32(p.Now().UnixNano()%int64(t.Motion.Duration.Spin)) / float32(t.Motion.Duration.Spin)
			p.AnimationFrame()
		}
		const steps = 24
		sn0, cs0 := math.Sincos(float64(phase) * 2 * math.Pi)
		ds, dc := math.Sincos(0.75 * 2 * math.Pi / steps)
		vx, vy := cs0, sn0
		paths.arc.Reset().MoveTo(cx+radius*float32(vx), cy+radius*float32(vy))
		for range steps {
			vx, vy = vx*dc-vy*ds, vx*ds+vy*dc
			paths.arc.LineTo(cx+radius*float32(vx), cy+radius*float32(vy))
		}
		p.StrokePath(&paths.arc, stroke, Color(t.Color.Warning.Default))
	})
}

type StatusDotProps struct{ Motion MotionMode }

func StatusDot(c *ui.Context, state ConnState, options ...StatusDotProps) ui.Element {
	var props StatusDotProps
	if len(options) != 0 {
		props = options[0]
	}
	if state == ConnConnecting {
		return TabSpinner(c, SpinnerProps{Motion: props.Motion})
	}
	t := theme.Current()
	label, ink := state.Label(), Color(t.Color.Text.Tertiary)
	if state == ConnConnected {
		ink = Color(t.Color.Success.Default)
	} else if state == ConnError {
		ink = Color(t.Color.Danger.Default)
	}
	return ui.Box(c).Size(t.Size.TabSpinner, t.Size.TabSpinner).Role(ui.RoleImage).Label(label).PassThrough().Draw(func(painter *ui.Painter, r ui.Rect) {
		dot := ui.Rect{X: r.X + (r.W-t.Size.DotSm)/2, Y: r.Y + (r.H-t.Size.DotSm)/2, W: t.Size.DotSm, H: t.Size.DotSm}
		if state == ConnDisconnected {
			painter.Stroke(dot, ink, t.Size.DotSm/2, t.Size.FocusRing)
			return
		}
		if state == ConnConnected {
			halo := t.Size.DotHalo
			painter.Fill(ui.Rect{X: dot.X - halo, Y: dot.Y - halo, W: dot.W + 2*halo, H: dot.H + 2*halo}, Color(t.Color.Success.Halo), (t.Size.DotSm+2*halo)/2)
		}
		painter.Fill(dot, ink, t.Size.DotSm/2)
	})
}
