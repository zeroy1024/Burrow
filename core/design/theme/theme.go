// Package theme holds the semantic UI design tokens (light/dark, Radix scales,
// accent presets, and contrast preferences) without UI framework dependencies.
package theme

import (
	"image/color"
	"math"
	"strings"
	"sync"
	"time"
)

// ShadowLayer is one box-shadow layer. Spread>0 with Blur=0 draws a ring (outline).
type ShadowLayer struct {
	X, Y, Blur, Spread float32
	Color              color.NRGBA
	Inset              bool
}

// Shadow is an ordered list of layers (first drawn on top, like CSS).
type Shadow []ShadowLayer

// Spring describes a spring animation (physical stiffness/damping or perceptual duration/bounce).
type Spring struct {
	Stiffness, Damping float64
	Duration           time.Duration
	Bounce             float64
}

// Bezier is a cubic-bezier easing curve (x1, y1, x2, y2).
type Bezier [4]float32

func rgb(r, g, b uint8) color.NRGBA     { return color.NRGBA{R: r, G: g, B: b, A: 0xff} }
func rgba(r, g, b, a uint8) color.NRGBA { return color.NRGBA{R: r, G: g, B: b, A: a} }
func blk(a uint8) color.NRGBA           { return color.NRGBA{A: a} }
func wht(a uint8) color.NRGBA           { return color.NRGBA{R: 0xff, G: 0xff, B: 0xff, A: a} }
func blu(a uint8) color.NRGBA           { return color.NRGBA{G: 0x90, B: 0xff, A: a} }
func ms(n int) time.Duration            { return time.Duration(n) * time.Millisecond }
func sh(y, blur, spread float32, c color.NRGBA) ShadowLayer {
	return ShadowLayer{Y: y, Blur: blur, Spread: spread, Color: c}
}
func shi(y, blur, spread float32, c color.NRGBA) ShadowLayer {
	return ShadowLayer{Y: y, Blur: blur, Spread: spread, Color: c, Inset: true}
}

func parseScale(spec string) (out [12]color.NRGBA) {
	for i, hex := range strings.Fields(spec) {
		out[i] = Hex(hex)
	}
	return out
}

// RadixScales holds the official @radix-ui/colors 3.0.0 sRGB shades, indexed by step minus one.
type RadixScales struct {
	Slate, Gray, Blue, Violet, Pink, Red, Green, Amber, Orange, Yellow [12]color.NRGBA
}

var RadixLight = RadixScales{
	Slate:  parseScale("#fcfcfd #f9f9fb #f0f0f3 #e8e8ec #e0e1e6 #d9d9e0 #cdced6 #b9bbc6 #8b8d98 #80838d #60646c #1c2024"),
	Gray:   parseScale("#fcfcfc #f9f9f9 #f0f0f0 #e8e8e8 #e0e0e0 #d9d9d9 #cecece #bbbbbb #8d8d8d #838383 #646464 #202020"),
	Blue:   parseScale("#fbfdff #f4faff #e6f4fe #d5efff #c2e5ff #acd8fc #8ec8f6 #5eb1ef #0090ff #0588f0 #0d74ce #113264"),
	Violet: parseScale("#fdfcfe #faf8ff #f4f0fe #ebe4ff #e1d9ff #d4cafe #c2b5f5 #aa99ec #6e56cf #654dc4 #6550b9 #2f265f"),
	Pink:   parseScale("#fffcfe #fef7fb #fee9f5 #fbdcef #f6cee7 #efbfdd #e7acd0 #dd93c2 #d6409f #cf3897 #c2298a #651249"),
	Red:    parseScale("#fffcfc #fff7f7 #feebec #ffdbdc #ffcdce #fdbdbe #f4a9aa #eb8e90 #e5484d #dc3e42 #ce2c31 #641723"),
	Green:  parseScale("#fbfefc #f4fbf6 #e6f6eb #d6f1df #c4e8d1 #adddc0 #8eceaa #5bb98b #30a46c #2b9a66 #218358 #193b2d"),
	Amber:  parseScale("#fefdfb #fefbe9 #fff7c2 #ffee9c #fbe577 #f3d673 #e9c162 #e2a336 #ffc53d #ffba18 #ab6400 #4f3422"),
	Orange: parseScale("#fefcfb #fff7ed #ffefd6 #ffdfb5 #ffd19a #ffc182 #f5ae73 #ec9455 #f76b15 #ef5f00 #cc4e00 #582d1d"),
	Yellow: parseScale("#fdfdf9 #fefce9 #fffab8 #fff394 #ffe770 #f3d768 #e4c767 #d5ae39 #ffe629 #ffdc00 #9e6c00 #473b1f"),
}

var RadixDark = RadixScales{
	Slate:  parseScale("#111113 #18191b #212225 #272a2d #2e3135 #363a3f #43484e #5a6169 #696e77 #777b84 #b0b4ba #edeef0"),
	Gray:   parseScale("#111111 #191919 #222222 #2a2a2a #313131 #3a3a3a #484848 #606060 #6e6e6e #7b7b7b #b4b4b4 #eeeeee"),
	Blue:   parseScale("#0d1520 #111927 #0d2847 #003362 #004074 #104d87 #205d9e #2870bd #0090ff #3b9eff #70b8ff #c2e6ff"),
	Violet: parseScale("#14121f #1b1525 #291f43 #33255b #3c2e69 #473876 #56468b #6958ad #6e56cf #7d66d9 #baa7ff #e2ddfe"),
	Pink:   parseScale("#191117 #21121d #37172f #4b143d #591c47 #692955 #833869 #a84885 #d6409f #de51a8 #ff8dcc #fdd1ea"),
	Red:    parseScale("#191111 #201314 #3b1219 #500f1c #611623 #72232d #8c333a #b54548 #e5484d #ec5d5e #ff9592 #ffd1d9"),
	Green:  parseScale("#0e1512 #121b17 #132d21 #113b29 #174933 #20573e #28684a #2f7c57 #30a46c #33b074 #3dd68c #b1f1cb"),
	Amber:  parseScale("#16120c #1d180f #302008 #3f2700 #4d3000 #5c3d05 #714f19 #8f6424 #ffc53d #ffd60a #ffca16 #ffe7b3"),
	Orange: parseScale("#17120e #1e160f #331e0b #462100 #562800 #66350c #7e451d #a35829 #f76b15 #ff801f #ffa057 #ffe0c2"),
	Yellow: parseScale("#14120b #1b180f #2d2305 #362b00 #433500 #524202 #665417 #836a21 #ffe629 #ffff57 #f5e147 #f6eeb4"),
}

var RadixLightAlpha = RadixScales{
	Slate:  parseScale("#00005503 #00005506 #0000330f #00002d17 #0009321f #00002f26 #00062e32 #00083046 #00051d74 #00071b7f #0007149f #000509e3"),
	Gray:   parseScale("#00000003 #00000006 #0000000f #00000017 #0000001f #00000026 #00000031 #00000044 #00000072 #0000007c #0000009b #000000df"),
	Blue:   parseScale("#0080ff04 #008cff0b #008ff519 #009eff2a #0093ff3d #0088f653 #0083eb71 #0084e6a1 #0090ff #0086f0fa #006dcbf2 #002359ee"),
	Violet: parseScale("#5500aa03 #4900ff07 #4400ee0f #4300ff1b #3600ff26 #3100fb35 #2d01dd4a #2b00d066 #2400b7a9 #2300abb2 #1f0099af #0b0043d9"),
	Pink:   parseScale("#ff00aa03 #e0008008 #f4008c16 #e2008b23 #d1008331 #c0007840 #b6006f53 #af006f6c #c8007fbf #c2007ac7 #b60074d6 #59003bed"),
	Red:    parseScale("#ff000003 #ff000008 #f3000d14 #ff000824 #ff000632 #f8000442 #df000356 #d2000571 #db0007b7 #d10005c1 #c40006d3 #55000de8"),
	Green:  parseScale("#00c04004 #00a32f0b #00a43319 #00a83829 #019c393b #00963c52 #00914071 #00924ba4 #008f4acf #008647d4 #00713fde #002616e6"),
	Amber:  parseScale("#c0800004 #f4d10016 #ffde003d #ffd40063 #f8cf0088 #eab5008c #dc9b009d #da8a00c9 #ffb300c2 #ffb300e7 #ab6400 #341500dd"),
	Orange: parseScale("#c0400004 #ff8e0012 #ff9c0029 #ff91014a #ff8b0065 #ff81007d #ed6c008c #e35f00aa #f65e00ea #ef5f00 #cc4e00 #431200e2"),
	Yellow: parseScale("#aaaa0006 #f4dd0016 #ffee0047 #ffe3016b #ffd5008f #ebbc0097 #d2a10098 #c99700c6 #ffe100d6 #ffdc00 #9e6c00 #2e2000e0"),
}

var RadixDarkAlpha = RadixScales{
	Slate:  parseScale("#00000000 #d8f4f609 #ddeaf814 #d3edf81d #d9edfe25 #d6ebfd30 #d9edff40 #d9edff5d #dfebfd6d #e5edfd7b #f1f7feb5 #fcfdffef"),
	Gray:   parseScale("#00000000 #ffffff09 #ffffff12 #ffffff1b #ffffff22 #ffffff2c #ffffff3b #ffffff55 #ffffff64 #ffffff72 #ffffffaf #ffffffed"),
	Blue:   parseScale("#004df211 #1166fb18 #0077ff3a #0075ff57 #0081fd6b #0f89fd7f #2a91fe98 #3094feb9 #0090ff #3b9eff #70b8ff #c2e6ff"),
	Violet: parseScale("#4422ff0f #853ff916 #8354fe36 #7d51fd50 #845ffd5f #8f6cfd6d #9879ff83 #977dfea8 #8668ffcc #9176fed7 #baa7ff #e3defffe"),
	Pink:   parseScale("#f412bc09 #f420bb12 #fe37cc29 #fc1ec43f #fd35c24e #fd51c75f #fd62c87b #ff68c8a2 #fe49bcd4 #ff5cc0dc #ff8dcc #ffd3ecfd"),
	Red:    parseScale("#f4121209 #f22f3e11 #ff173f2d #fe0a3b44 #ff204756 #ff3e5668 #ff536184 #ff5d61b0 #fe4e54e4 #ff6465eb #ff9592 #ffd1d9"),
	Green:  parseScale("#00de4505 #29f99d0b #22ff991e #11ff992d #2bffa23c #44ffaa4b #50fdac5e #54ffad73 #44ffa49e #43fea4ab #46fea5d4 #bbffd7f0"),
	Amber:  parseScale("#e63c0006 #fd9b000d #fa820022 #fc820032 #fd8b0041 #fd9b0051 #ffab2567 #ffae3587 #ffc53d #ffd60a #ffca16 #ffe7b3"),
	Orange: parseScale("#ec360007 #fe6d000e #fb6a0025 #ff590039 #ff61004a #fd75045c #ff832c75 #fe84389d #fe6d15f7 #ff801f #ffa057 #ffe0c2"),
	Yellow: parseScale("#d1510004 #f9b4000b #ffaa001e #fdb70028 #febb0036 #fec40046 #fdcb225c #fdca327b #ffe629 #ffff57 #fee949f5 #fef6baf6"),
}

type (
	ColorsPane          struct{ KbdText, BellText color.NRGBA }
	ColorsBg            struct{ Window color.NRGBA }
	ColorsSurface       struct{ Card, Terminal, Raised, Sunken, Input, InputChip, Field, Zebra, SettingsGroup, Control, ControlStrong, ControlPressed, GroupControlPressed, SegmentTrack, SegmentSelected, Keycap, LiftStack color.NRGBA }
	ColorsState         struct{ Hover, Selected, RowHover, RowSelected, PopupHover, Pressed, OnWindow, RailSelected, SelectedAccent, TabHover, RailHover, RailPressed color.NRGBA }
	ColorsBorder        struct{ Card, Terminal, Subtle, Divider, PopupDivider, Tab, Control, Field, FieldHover, Input, InputHover, SettingsRow, Check, Outline, OnGlass, Raised, ControlHover color.NRGBA }
	ColorsText          struct{ Primary, Secondary, Tertiary, Quaternary, Muted, Strong, Action, NeutralBadge, Disabled, Placeholder, InputPlaceholder, OnAccent, Accent, AccentStrong, SelectedAccent color.NRGBA }
	ColorsIcon          struct{ Default, Subtle, Faint, Folder color.NRGBA }
	ColorsFocus         struct{ Ring color.NRGBA }
	ColorsAccent        struct{ Default, Solid, Hover, Pressed, Indicator, OnIndicator, Subtle, Tint035, Tint06, Tint08, Tint10, Tint13, Tint15, Tint16, Tint18, Tint28, Tint35, Tint50 color.NRGBA }
	ColorsSuccess       struct{ Default, Text, Subtle, Halo, OnGlass color.NRGBA }
	ColorsWarning       struct{ Default, Text, TextStrong, Subtle, Tint14, Halo color.NRGBA }
	ColorsStatus        struct{ Offline, Paused, Scrollbar, DividerHandle, Danger color.NRGBA }
	ColorsFill          struct{ Quiet, Quieter, Placeholder, Strong, Shimmer, Skeleton color.NRGBA }
	ColorsTraffic       struct{ Close, Zoom color.NRGBA }
	ColorsTooltip       struct{ Bg, Text, Kbd color.NRGBA }
	ColorsGlass         struct{ TitleTab, Float, Bar, RowHover, PopupBg, TrayBg, DangerHover, DangerText, ModalScrim, DialogScrim color.NRGBA }
	ColorsDanger        struct{ Default, Text, OnTitleTab, Subtle, Solid, Hover, Pressed, OnSolid, Tint14 color.NRGBA }
	ColorsProtocol      struct{ SftpBg, SftpGlyph, FtpBg, FtpGlyph color.NRGBA }
	ColorsOverlay       struct{ Backdrop color.NRGBA }
	ColorsAccentChoices struct{ Blue, Purple, Pink, Red, Orange, Yellow, Green, Graphite color.NRGBA }
	ColorsSwitch        struct{ KnobOff color.NRGBA }
	ColorsKeycap        struct{ InkBg, InkText, AccentBg, DangerBg color.NRGBA }
	ColorsToast         struct{ Action, Ok, Error, Warning color.NRGBA }
)

type Colors struct {
	Bg            ColorsBg
	Surface       ColorsSurface
	State         ColorsState
	Border        ColorsBorder
	Text          ColorsText
	Icon          ColorsIcon
	Focus         ColorsFocus
	Accent        ColorsAccent
	Success       ColorsSuccess
	Warning       ColorsWarning
	Status        ColorsStatus
	Fill          ColorsFill
	Traffic       ColorsTraffic
	Tooltip       ColorsTooltip
	Glass         ColorsGlass
	Danger        ColorsDanger
	Protocol      ColorsProtocol
	Overlay       ColorsOverlay
	AccentChoices ColorsAccentChoices
	Scrim         color.NRGBA
	Switch        ColorsSwitch
	Keycap        ColorsKeycap
	Toast         ColorsToast
	Pane          ColorsPane
}

type Radii struct {
	Window, Card, Pane, Lift, RailButton, DropZone float32
	Control, ControlSm, Chip, Keycap, Bar, Pill    float32
	Badge, Hair, Popover                           float32
}

// InsetRadius keeps adjacent outlines concentric. The inset is the distance
// between the painted edges, including any space occupied by a border.
func InsetRadius(outer, inset float32) float32 { return max(0, outer-inset) }

// Layout uses logical pixels. Constants also serve layout planners that
// compute hit targets and drag previews before a UI context exists.
const (
	// SpaceXXS is the half-step micro-inset (2px) reserved for tight inner
	// offsets inside compact controls (height <= 30px) so inner surfaces stay
	// concentric without cramping their content.
	SpaceXXS  = SpaceXS / 2
	SpaceXS   = 4
	SpaceSM   = 2 * SpaceXS
	SpaceMD   = 3 * SpaceXS
	SpaceLG   = 4 * SpaceXS
	SpaceXL   = 5 * SpaceXS
	SpaceXXL  = 6 * SpaceXS
	SpaceXXXL = 8 * SpaceXS

	TerminalInset = SpaceSM
	// Leave a half step below the split header to preserve terminal density.
	TerminalSplitInset = SpaceXXS
	DragPillMaxWidth   = 176
)

type Spacing struct {
	XXS, XS, SM, MD, LG, XL, XXL, XXXL float32
}

type Sizes struct {
	Hairline, Divider, FocusRing, Dot, DotSm, DotHalo                                                                                float32
	Icon, IconMd, IconSm, IconStroke, ControlXs, ControlSm                                                                           float32
	ControlMd, Control, ControlLg, RailButton, Titlebar, Rail                                                                        float32
	Sider, PaneHeader, StatusBar, PaneStatusBar, ListRow, FileHeader                                                                 float32
	GroupRow, OsLogo, OsGlyph, Progress, ProgressThin, FadeExtent, TabTitleMaxWidth, ResizeKeyboardStep                              float32
	StatsPanel, AutoScrollZone, SeparatorShort, WindowWidth, WindowHeight, WindowMinWidth                                            float32
	WindowMinHeight, TrafficLightY, SiderMinWidth, SiderMaxWidth, PaneMinWidth, PaneMinHeight                                        float32
	DragPreviewWidth, DragPreviewHeight, TabDetachDistance, DragGrabX, DragGrabY, DividerHandleWidth                                 float32
	DividerHandleHeight, DividerKeyboardStep, PreviewInset, PaneActionRevealPadding, HostDialogWidth, GroupDialogWidth               float32
	PortFieldWidth, DialogTitleSize, TabContentHeight, TabStripHeight, TabDragHandleInset, TabTitleOffset                            float32
	TabCountOffset, ScrollbarWidth, ScrollbarMinThumb, ScrollbarRevealZone, StatsChartHeight, StatsSectionGap, PaneMetricsMinWidth   float32
	PaneMetricsNetMinWidth, StatsNetChartHeight, StatsValueLarge, StatsSkeletonLine, BellIcon                                        float32
	CatalogRowHeight, PaneMinLocal, PaneMinRemote, Popover, TrayPanel, TraySessionListMaxHeight                                      float32
	DockHeader, DockRow, TabSpinner, FileToolbar, FileRow, FileCompactWidth, FileSearchWidth                                         float32
	FileSizeWidth, FileDateWidth, FilePermissionsWidth, FileOwnerWidth, TransferProgressWidth, TransferSpeedWidth                    float32
	TransferStatusWidth, SplitGripWidth, SplitGripHeight, FileNameMinWidth, TransferDockMaxRows, TooltipMaxWidth, PreviewLineHeight  float32
	PreviewLineLong, PreviewLineMedium, PreviewLineShort, Modal, FormLabel, SettingsContent                                          float32
	ModalTopRatio, ModalTopMin, ModalIconTile, InputMonoSize, FormErrorIcon, TestSpinner                                             float32
	CollapseChevron, CollapseChevronRotate, SwitchWidth, SwitchHeight, SwitchKnob, SettingsHeaderPaddingX                            float32
	SettingsRowHeight, SettingsFadeHeight, SchemePreviewHeight, SchemePreviewFont, SchemePreviewLineHeight, ThemeAspect              float32
	AccentSwatch, AccentRing, AccentRingGap, CredentialModal, SettingsSelect, SettingsNumber                                         float32
	SettingsShortcut, Keycap, ButtonLarge, BadgeSmall, BadgeMedium, Check                                                            float32
	RadioDot, PanelHeader, Toast, EmptyMaxWidth, KeyValueRow, SparklineHeight                                                        float32
	SparklineStroke, MeterHeight, IconXs, SegmentedItem, LatencyWarn, LatencyBad                                                     float32
	TableNameMinWidth, SparklineDotRadius, SparklineHaloRadius, MeterWarnRatio, MeterCriticalRatio, McpTableMinWidth                 float32
	McpNameColumn, McpBadgeColumn, McpScopeColumn, McpTimeColumn, McpKeysColumn, McpAuditTimeColumn                                  float32
	McpAuditKeyColumn, McpAuditConnectionColumn, McpAuditActionColumn, McpAuditStatusColumn, McpAuditDurationColumn, McpPolicyModal  float32
	McpKeyModal, McpDialog, McpDrawerMinWidth, McpDrawerWidth, McpMainMinWidth, McpRuleModeWidth                                     float32
	GatewayEndMinWidth, GatewayHopMinWidth, GatewaySummaryWidth, GatewayArrowHeight                                                  float32
	ManagedLabelWidth, ManagedPortWidth, ExtensionIcon, ExtensionGlyph, StepperWidth, EmptyIcon, TLSGuideWidth, UpdateNotesMaxHeight float32
	McpApprovalMinWidth, McpApprovalKeyWidth, McpDiffHeight                                                                          float32
	McpPermissionColumn, McpSessionListWidth                                                                                         float32
}

type (
	TypographyFamily     struct{ Ui, Mono string }
	TypographySize       struct{ Caption3, Caption2, Caption, Footnote, Small, Body, BodyLg, Title float32 }
	TypographyWeight     struct{ Regular, Medium, Semibold int }
	TypographyLineHeight struct{ Sub, Body, Name, Keycap, Input float32 }
	TypographyTracking   struct{ Mono, InputMono float32 }
	Typography           struct {
		Family     TypographyFamily
		Size       TypographySize
		Weight     TypographyWeight
		LineHeight TypographyLineHeight
		Tracking   TypographyTracking
	}
)

type Shadows struct {
	Window, Card, PaneOutline, TitleTab, Segment, Float                    Shadow
	Tooltip, Ghost, Lift, LiftStack, FocusRing, HoverRing                  Shadow
	Flash, Placeholder, PlaceholderAccent, DotOnline, Popover, Dialog      Shadow
	Modal, InputFocus, InputError, SwitchKnob, ThemeSelected, ControlFocus Shadow
	CardInset, CardTranslucent, PopupGlass                                 Shadow
}

type (
	GlassFade  struct{ Blur1, Blur2, Blur3, Mask1Solid, Mask1End, Mask2Solid, Mask2End, Mask3Solid, Mask3End, TintStart, TintMid, TintMidStop, TintEnd, TextBandOpacity, TextBandExtent float32 }
	GlassFloat struct{ Blur float32 }
	GlassBar   struct{ Blur float32 }
	Glass      struct {
		Fade                                                 GlassFade
		Float                                                GlassFloat
		Bar                                                  GlassBar
		PaneActionBlur, PaneRevealBlur, PopupBlur, ModalBlur float32
	}
)

type Opacities struct {
	WindowTint, TitlebarTint, DragSource, LiftStackBack, Hidden                                 float32
	LiveBeatScale, PaneCloseScale, DropEdgeRatio, PaneActionTint, RevealFrom, PopoverEnterScale float32
	SplitDefaultRatio, Disabled, ModalEnterScale, ModalExitScale, SparklineFill, SparklineHalo  float32
	CardFrosted, SidebarFrosted                                                                 float32
}

type (
	MotionDuration struct {
		Instant, Lift, Focus, Collapse, Restore, Cancel, Drop, AutoExpand, Flash, Shimmer, LiveBeat time.Duration
		FrameInterval, Zoom, PaneEnter, PaneClose, DividerFade, Sidebar, ScrollbarHold              time.Duration
		ScrollbarFade, InstantNonzero, Exit, Spin, PaneReveal, Test, Fast, Base, AutoHide           time.Duration
		ScrollGesture                                                                               time.Duration
	}
	MotionEasing struct{ Out, Pane, Search, In Bezier }
	MotionSpring struct{ Displace, Drop, Smooth, Zoom, Content Spring }
	MotionDrag   struct{ LiftScale, AutoScrollMax, AutoScrollZone, StandardScale, StandardRotation float32 }
	Motion       struct {
		Duration MotionDuration
		Easing   MotionEasing
		Spring   MotionSpring
		Drag     MotionDrag
	}
)

type Semantic struct {
	Color   Colors
	Space   Spacing
	Radius  Radii
	Size    Sizes
	Font    Typography
	Shadow  Shadows
	Glass   Glass
	Opacity Opacities
	Motion  Motion
}

type radixAccentStyle struct {
	Base, Subtle, Selected, Solid, Hover, Pressed, OnSolid color.NRGBA
	IndicatorCandidates                                    [4]color.NRGBA
	TextCandidates                                         []color.NRGBA
}

func radixAccent(preset AccentPreset, dark bool) (radixAccentStyle, bool) {
	scales := &RadixLight
	if dark {
		scales = &RadixDark
	}
	var s, ls [12]color.NRGBA
	onSolid := white
	switch preset {
	case AccentBlue:
		s, ls = scales.Blue, RadixLight.Blue
	case AccentPurple:
		s, ls = scales.Violet, RadixLight.Violet
	case AccentPink:
		s, ls = scales.Pink, RadixLight.Pink
	case AccentRed:
		s, ls = scales.Red, RadixLight.Red
	case AccentOrange:
		s, ls = scales.Orange, RadixLight.Orange
	case AccentYellow:
		s, ls, onSolid = scales.Yellow, RadixLight.Yellow, RadixLight.Gray[11]
	case AccentGreen:
		s, ls = scales.Green, RadixLight.Green
	case AccentGraphite:
		s, ls = scales.Gray, RadixLight.Gray
	default:
		return radixAccentStyle{}, false
	}
	pressed := ls[10]
	if preset == AccentYellow {
		pressed = ls[7]
	} else if preset == AccentGraphite && dark {
		pressed = scales.Gray[7]
	}
	subtleIdx, selIdx := 2, 3
	if preset == AccentGraphite && dark {
		subtleIdx, selIdx = 3, 4
	}
	return radixAccentStyle{
		Base: s[8], Solid: s[8], Hover: s[9], Pressed: pressed, OnSolid: onSolid,
		Subtle: s[subtleIdx], Selected: s[selIdx],
		IndicatorCandidates: [4]color.NRGBA{s[8], s[9], s[10], s[11]},
		TextCandidates:      []color.NRGBA{s[10], s[11]},
	}, true
}

func buildSemantic(dark bool) Semantic {
	r, ra := &RadixLight, &RadixLightAlpha
	card := white
	if dark {
		r, ra = &RadixDark, &RadixDarkAlpha
		card = r.Gray[2]
	}
	s := Semantic{
		Color: Colors{
			Bg: ColorsBg{Window: r.Gray[3]},
			Surface: ColorsSurface{
				Card: card, Input: card, Terminal: r.Gray[0], Raised: white, Sunken: r.Gray[2],
				InputChip: blk(0x10),
				Field:     rgb(0xf6, 0xf6, 0xf6), Zebra: r.Gray[1], SettingsGroup: rgb(0xf6, 0xf6, 0xf6),
				Control: r.Gray[2], ControlStrong: r.Gray[3], ControlPressed: r.Gray[4], GroupControlPressed: r.Gray[5],
				SegmentTrack: r.Gray[2], SegmentSelected: white, Keycap: white, LiftStack: r.Gray[1],
			},
			State: ColorsState{
				Hover: r.Gray[1], Selected: r.Gray[2], RowHover: r.Gray[2], RowSelected: r.Gray[3], PopupHover: r.Gray[3], Pressed: r.Gray[3],
				OnWindow: r.Gray[5], RailSelected: ra.Gray[4], SelectedAccent: r.Blue[3], TabHover: wht(0x6b),
				RailHover: ra.Gray[2], RailPressed: ra.Gray[4],
			},
			Border: ColorsBorder{
				Card: ra.Gray[2], Terminal: ra.Gray[3], Subtle: r.Gray[2], Divider: r.Gray[2], PopupDivider: r.Gray[2], Tab: r.Gray[3],
				Control: r.Gray[4], Field: r.Gray[5], FieldHover: r.Gray[6], SettingsRow: r.Gray[3], Check: r.Gray[8],
				OnGlass: ra.Gray[3], Raised: ra.Gray[3], ControlHover: r.Gray[6],
			},
			Text: ColorsText{
				Primary: r.Gray[11], Secondary: r.Gray[10], Tertiary: r.Gray[10], Quaternary: r.Gray[9], Muted: r.Gray[10],
				Strong: r.Gray[11], Action: r.Gray[11], NeutralBadge: r.Gray[10], Disabled: r.Gray[7], Placeholder: r.Gray[8],
				OnAccent: white, Accent: r.Blue[10], AccentStrong: r.Blue[10], SelectedAccent: r.Blue[10],
				InputPlaceholder: rgb(0x68, 0x68, 0x68),
			},
			Icon:  ColorsIcon{Default: r.Gray[10], Subtle: r.Gray[9], Faint: r.Gray[8], Folder: r.Blue[8]},
			Focus: ColorsFocus{Ring: r.Blue[9]},
			Accent: ColorsAccent{
				Default: r.Blue[8], Solid: r.Blue[8], Hover: r.Blue[9], Pressed: RadixLight.Blue[10], Indicator: r.Blue[8],
				OnIndicator: white, Subtle: r.Blue[2],
				Tint035: blu(0x09), Tint06: blu(0x0f), Tint08: blu(0x14), Tint10: blu(0x1a), Tint13: blu(0x21), Tint15: blu(0x26),
				Tint16: blu(0x29), Tint18: blu(0x2e), Tint28: blu(0x47), Tint35: blu(0x59), Tint50: blu(0x80),
			},
			Success: ColorsSuccess{Default: r.Green[8], Text: r.Green[10], Subtle: r.Green[2], Halo: ra.Green[3], OnGlass: ra.Green[3]},
			Warning: ColorsWarning{Default: r.Amber[8], Text: r.Amber[10], TextStrong: r.Amber[10], Subtle: r.Amber[2], Tint14: ra.Amber[2], Halo: ra.Amber[2]},
			Status:  ColorsStatus{Offline: r.Gray[7], Paused: r.Gray[7], Scrollbar: rgba(0x20, 0x20, 0x20, 0x52), DividerHandle: r.Gray[7], Danger: r.Red[10]},
			Fill:    ColorsFill{Quiet: ra.Gray[2], Quieter: ra.Gray[1], Placeholder: ra.Gray[1], Strong: r.Gray[11], Shimmer: r.Gray[1], Skeleton: r.Gray[3]},
			Traffic: ColorsTraffic{Close: rgb(0xff, 0x5f, 0x57), Zoom: rgb(0x28, 0xc8, 0x40)},
			Tooltip: ColorsTooltip{Bg: rgba(0x20, 0x20, 0x20, 0xeb), Text: white, Kbd: wht(0xb2)},
			Glass: ColorsGlass{
				TitleTab: wht(0xd9), Float: wht(0xb2), Bar: wht(0x6b), RowHover: ra.Gray[2],
				PopupBg: wht(0xb8), TrayBg: wht(0xe8),
				DangerHover: ra.Red[3], DangerText: r.Red[11], ModalScrim: blk(0x1f), DialogScrim: blk(0x38),
			},
			Danger:   ColorsDanger{Default: r.Red[8], Text: r.Red[10], OnTitleTab: r.Red[10], Subtle: r.Red[2], Solid: r.Red[8], Hover: r.Red[9], Pressed: RadixLight.Red[10], OnSolid: white, Tint14: ra.Red[3]},
			Protocol: ColorsProtocol{SftpBg: r.Blue[2], SftpGlyph: r.Blue[10], FtpBg: r.Gray[2], FtpGlyph: r.Gray[10]},
			Overlay:  ColorsOverlay{Backdrop: blk(0x66)},
			AccentChoices: ColorsAccentChoices{
				Blue: RadixLight.Blue[8], Purple: RadixLight.Violet[8], Pink: RadixLight.Pink[8], Red: RadixLight.Red[8],
				Orange: RadixLight.Orange[8], Yellow: RadixLight.Yellow[8], Green: RadixLight.Green[8], Graphite: RadixLight.Gray[8],
			},
			Scrim:  blk(0x2e),
			Switch: ColorsSwitch{KnobOff: white},
			Keycap: ColorsKeycap{InkBg: wht(0x29), InkText: wht(0xbf), AccentBg: blk(0x33), DangerBg: blk(0x33)},
			Toast:  ColorsToast{Action: RadixDark.Blue[10], Ok: RadixDark.Green[10], Error: RadixDark.Red[10], Warning: RadixDark.Amber[10]},
		},
		Space: Spacing{XXS: SpaceXXS, XS: SpaceXS, SM: SpaceSM, MD: SpaceMD, LG: SpaceLG, XL: SpaceXL, XXL: SpaceXXL, XXXL: SpaceXXXL},
		Radius: Radii{
			Window: 16, Card: 12, Pane: 12, Lift: 12, RailButton: 8, DropZone: 8, Control: 8, ControlSm: 6,
			Chip: 4, Keycap: 4, Bar: 4, Pill: 20, Badge: 20, Hair: 2, Popover: 12,
		},
		Size: Sizes{
			Hairline: 0.5, Divider: 1, FocusRing: 1.5, Dot: 7, DotSm: 6, DotHalo: 3, Icon: 16, IconMd: 15,
			IconSm: 14, IconStroke: 1.75, ControlXs: 22, ControlSm: 24, ControlMd: 26, Control: 28, ControlLg: 30, RailButton: 34,
			Titlebar: 44, Rail: 52, Sider: 236, PaneHeader: 36, StatusBar: 32, PaneStatusBar: 32, ListRow: 30, FileHeader: 40,
			GroupRow: 28, OsLogo: 26, OsGlyph: 15, Progress: 5, ProgressThin: 2, FadeExtent: 24, StatsPanel: 204, AutoScrollZone: 48,
			SeparatorShort: 12, WindowWidth: 1180, WindowHeight: 780, WindowMinWidth: 1000, WindowMinHeight: 640, TrafficLightY: 17,
			SiderMinWidth: 236, SiderMaxWidth: 320, PaneMinWidth: 280, PaneMinHeight: 160, DragPreviewWidth: 220, DragPreviewHeight: 140,
			TabDetachDistance: 8, DragGrabX: 30, DragGrabY: 18, DividerHandleWidth: 3, DividerHandleHeight: 28, DividerKeyboardStep: 8, ResizeKeyboardStep: 10,
			PreviewInset: 4, PaneActionRevealPadding: 40, HostDialogWidth: 340, GroupDialogWidth: 320, PortFieldWidth: 90, DialogTitleSize: 18,
			TabContentHeight: 20, TabTitleMaxWidth: 164, TabStripHeight: 36, TabDragHandleInset: 30, TabTitleOffset: -1.5, TabCountOffset: -0.5, ScrollbarWidth: 6, ScrollbarMinThumb: 24,
			ScrollbarRevealZone: 24, StatsChartHeight: 44, StatsSectionGap: SpaceLG, PaneMetricsMinWidth: 380, PaneMetricsNetMinWidth: 560,
			StatsNetChartHeight: 20, StatsValueLarge: 28, StatsSkeletonLine: 10, BellIcon: 13, CatalogRowHeight: 40, PaneMinLocal: 320,
			PaneMinRemote: 420, Popover: 384, TrayPanel: 300, TraySessionListMaxHeight: 180, DockHeader: 44, DockRow: 48, TabSpinner: 10,
			FileToolbar: 44, FileRow: 28, FileCompactWidth: 720, FileSearchWidth: 160, FileSizeWidth: 80, FileDateWidth: 140, FilePermissionsWidth: 100,
			FileOwnerWidth: 90, TransferProgressWidth: 180, TransferSpeedWidth: 120, TransferStatusWidth: 80, SplitGripWidth: SpaceXS, SplitGripHeight: 32,
			FileNameMinWidth: 100, TransferDockMaxRows: 5, TooltipMaxWidth: 320, PreviewLineHeight: 6, PreviewLineLong: 0.78, PreviewLineMedium: 0.6,
			PreviewLineShort: 0.45, Modal: 560, FormLabel: 72, SettingsContent: 720, ModalTopRatio: 0.12, ModalTopMin: 72, ModalIconTile: 32,
			InputMonoSize: 12, FormErrorIcon: 12, TestSpinner: 13, CollapseChevron: 12, CollapseChevronRotate: 90, SwitchWidth: 32,
			SwitchHeight: 19, SwitchKnob: 15, SettingsHeaderPaddingX: 32, SettingsRowHeight: 48, SettingsFadeHeight: 40, SchemePreviewHeight: 66,
			SchemePreviewFont: 10, SchemePreviewLineHeight: 16, ThemeAspect: 1.6, AccentSwatch: 20, AccentRing: 1.5, AccentRingGap: 2,
			CredentialModal: 420, SettingsSelect: 220, SettingsNumber: 64, SettingsShortcut: 176, Keycap: 18, ButtonLarge: 32, BadgeSmall: 18,
			BadgeMedium: 20, Check: 14, RadioDot: 4.5, PanelHeader: 44, Toast: 340, EmptyMaxWidth: 220, KeyValueRow: 22, SparklineHeight: 34,
			SparklineStroke: 1.5, MeterHeight: 4, IconXs: 12, LatencyWarn: 150, LatencyBad: 400, TableNameMinWidth: 160,
			SparklineDotRadius: 2.5, SparklineHaloRadius: 5, MeterWarnRatio: 0.7, MeterCriticalRatio: 0.9, McpTableMinWidth: 1024,
			McpNameColumn: 210, McpBadgeColumn: 86, McpScopeColumn: 130, McpTimeColumn: 150, McpKeysColumn: 115, McpAuditTimeColumn: 72,
			McpAuditKeyColumn: 148, McpAuditConnectionColumn: 120, McpAuditActionColumn: 96, McpAuditStatusColumn: 104, McpAuditDurationColumn: 56,
			McpPolicyModal: 720, McpKeyModal: 680, McpDialog: 440, McpDrawerMinWidth: 340, McpDrawerWidth: 500, McpMainMinWidth: 360,
			GatewayEndMinWidth: 72, GatewayHopMinWidth: 96, GatewaySummaryWidth: 384, GatewayArrowHeight: 10,
			ManagedLabelWidth: 105, ManagedPortWidth: 82, ExtensionIcon: 32, ExtensionGlyph: 20, StepperWidth: 20, EmptyIcon: 28, TLSGuideWidth: 380, UpdateNotesMaxHeight: 280,
			McpApprovalMinWidth: 610, McpApprovalKeyWidth: 170, McpDiffHeight: 166,
			McpRuleModeWidth: 120, McpPermissionColumn: 76, McpSessionListWidth: 276,
		},
		Font: Typography{
			Family:     TypographyFamily{Ui: "system-ui", Mono: "JetBrains Mono, Menlo, monospace"},
			Size:       TypographySize{Caption3: 10, Caption2: 10.5, Caption: 11, Footnote: 11.5, Small: 12, Body: 12.5, BodyLg: 13, Title: 15},
			Weight:     TypographyWeight{Regular: 400, Medium: 500, Semibold: 600},
			LineHeight: TypographyLineHeight{Sub: 15, Body: 16, Name: 17, Keycap: 12, Input: 18},
			Tracking:   TypographyTracking{Mono: -0.2, InputMono: -0.1},
		},
		Shadow: Shadows{
			Window:            Shadow{sh(0, 0, 0.5, blk(0x2e)), sh(24, 60, 0, blk(0x2e)), sh(4, 14, 0, blk(0x14))},
			Card:              nil,
			PaneOutline:       Shadow{shi(0, 0, 0.5, blk(0x14))},
			TitleTab:          Shadow{sh(1, 2, 0, blk(0x0d))},
			Segment:           Shadow{sh(1, 2, 0, blk(0x14))},
			Float:             Shadow{sh(4, 12, 0, blk(0x14))},
			Tooltip:           Shadow{sh(4, 12, 0, blk(0x2e))},
			Ghost:             Shadow{sh(8, 24, 0, blk(0x1f))},
			Lift:              Shadow{sh(10, 28, 0, blk(0x29)), sh(2, 6, 0, blk(0x14))},
			LiftStack:         Shadow{sh(4, 10, 0, blk(0x0f))},
			FocusRing:         Shadow{sh(0, 0, 1.5, r.Blue[9])},
			HoverRing:         Shadow{sh(0, 0, 1, blk(0x24))},
			Flash:             Shadow{shi(0, 0, 1, blu(0x2e))},
			Placeholder:       Shadow{shi(0, 0, 1, blk(0x0d))},
			PlaceholderAccent: Shadow{shi(0, 0, 1, blu(0x47))},
			DotOnline:         Shadow{sh(0, 0, 3, ra.Green[3])},
			Popover:           Shadow{sh(10, 28, 0, blk(0x1f)), sh(2, 6, 0, blk(0x0f))},
			Dialog:            Shadow{sh(10, 30, 0, blk(0x4c))},
			Modal:             Shadow{sh(24, 64, 0, blk(0x38)), sh(4, 16, 0, blk(0x14))},
			InputFocus:        Shadow{shi(0, 0, 1, r.Blue[9])},
			InputError:        Shadow{shi(0, 0, 1.5, r.Red[8])},
			SwitchKnob:        Shadow{sh(1, 2, 0, blk(0x33))},
			ThemeSelected:     Shadow{sh(0, 0, 3, blu(0x29))},
			ControlFocus:      Shadow{sh(0, 0, 1.5, r.Blue[9]), sh(0, 0, 5.5, blu(0x29))},
			CardInset:         nil,
			CardTranslucent:   nil,
			PopupGlass:        Shadow{sh(6, 20, 0, blk(0x1a)), sh(1, 5, 0, blk(0x0e))},
		},
		Glass: Glass{
			Fade:           GlassFade{Blur1: 1, Blur2: 3, Blur3: 5, Mask1Solid: 0.45, Mask1End: 1, Mask2Solid: 0.4, Mask2End: 0.78, Mask3Solid: 0.3, Mask3End: 0.6, TintStart: 0.92, TintMid: 0.78, TintMidStop: 0.45, TintEnd: 0, TextBandOpacity: 0.95, TextBandExtent: 0.83},
			Float:          GlassFloat{Blur: 16},
			Bar:            GlassBar{Blur: 3},
			PaneActionBlur: 4, PaneRevealBlur: 8, PopupBlur: 12, ModalBlur: 4,
		},
		Opacity: Opacities{
			WindowTint: 0.18, TitlebarTint: 0.92, DragSource: 0.4, LiftStackBack: 0.8, Hidden: 0,
			LiveBeatScale: 1.35, PaneCloseScale: 0.97, DropEdgeRatio: 0.3, PaneActionTint: 0.9, RevealFrom: 0.6, PopoverEnterScale: 0.96,
			SplitDefaultRatio: 0.5, Disabled: 0.4, ModalEnterScale: 0.96, ModalExitScale: 0.98, SparklineFill: 0.2, SparklineHalo: 0.18,
			CardFrosted: 1, SidebarFrosted: 1,
		},
		Motion: Motion{
			Duration: MotionDuration{
				Instant: 0, Lift: ms(120), Focus: ms(160), Collapse: ms(180), Restore: ms(220), Cancel: ms(300), Drop: ms(320),
				AutoExpand: ms(500), Flash: ms(600), Shimmer: ms(1400), LiveBeat: ms(500), FrameInterval: ms(16), Zoom: ms(240),
				PaneEnter: ms(220), PaneClose: ms(160), DividerFade: ms(120), Sidebar: ms(220), ScrollbarHold: ms(700),
				ScrollbarFade: ms(180), InstantNonzero: time.Nanosecond, Exit: ms(120), Spin: ms(800), PaneReveal: ms(220),
				Test: ms(10000), Fast: ms(120), Base: ms(160), AutoHide: ms(3000), ScrollGesture: ms(300),
			},
			Easing: MotionEasing{Out: Bezier{0, 0, 0.58, 1}, Pane: Bezier{0.2, 0.8, 0.2, 1}, Search: Bezier{0.42, 0, 0.58, 1}, In: Bezier{0.42, 0, 1, 1}},
			Spring: MotionSpring{
				Displace: Spring{Stiffness: 420, Damping: 34}, Drop: Spring{Duration: ms(320), Bounce: 0.15},
				Smooth: Spring{Duration: ms(300)}, Zoom: Spring{Duration: ms(240)}, Content: Spring{Duration: ms(350)},
			},
			Drag: MotionDrag{LiftScale: 1.03, AutoScrollMax: 900, AutoScrollZone: 48, StandardScale: 1.02, StandardRotation: -0.6},
		},
	}
	s.Size.SegmentedItem = s.Size.Control - 2*s.Space.XXS
	if !dark {
		return s
	}
	c := &s.Color
	c.Bg.Window = r.Gray[0]
	c.Surface = ColorsSurface{
		Card: card, Input: card, Terminal: r.Gray[1], Raised: r.Gray[3], Sunken: r.Gray[1],
		InputChip: wht(0x19),
		Field:     r.Gray[3], Zebra: r.Gray[3], SettingsGroup: r.Gray[3],
		Control: r.Gray[4], ControlStrong: r.Gray[5], ControlPressed: rgb(0x41, 0x41, 0x41), GroupControlPressed: r.Gray[6],
		SegmentTrack: r.Gray[1], SegmentSelected: r.Gray[5], Keycap: r.Gray[6], LiftStack: r.Gray[4],
	}
	c.State.Hover, c.State.Selected, c.State.Pressed, c.State.OnWindow, c.State.TabHover =
		r.Gray[3], r.Gray[4], r.Gray[5], r.Gray[3], wht(0x1a)
	c.State.RowHover, c.State.RowSelected = r.Gray[4], r.Gray[5]
	c.State.PopupHover, c.Border.PopupDivider = r.Gray[5], r.Gray[4]
	c.Border.Subtle, c.Border.Divider, c.Border.Tab, c.Border.Control, c.Border.SettingsRow, c.Border.Check =
		r.Gray[4], r.Gray[3], r.Gray[4], r.Gray[5], r.Gray[4], r.Gray[7]
	c.Text.InputPlaceholder = rgb(0xae, 0xae, 0xae)
	c.Icon.Folder, c.Focus.Ring = r.Blue[10], r.Blue[8]
	c.Accent.Tint10, c.Accent.Tint16 = blu(0x2e), blu(0x3d)
	c.Warning.Tint14, c.Warning.Halo = ra.Amber[3], ra.Amber[3]
	c.Status.Scrollbar = rgba(0xee, 0xee, 0xee, 0x59)
	c.Fill.Shimmer, c.Fill.Skeleton = r.Gray[3], r.Gray[6]
	c.Tooltip.Bg = rgba(0x31, 0x31, 0x31, 0xf2)
	c.Glass = ColorsGlass{
		TitleTab: wht(0x1f), Float: wht(0x1a), Bar: wht(0x14), RowHover: ra.Gray[2],
		PopupBg: rgba(0x2a, 0x2a, 0x2a, 0xc2), TrayBg: rgba(0x2a, 0x2a, 0x2a, 0xe6),
		DangerHover: ra.Red[2], DangerText: r.Red[10], ModalScrim: blk(0x52), DialogScrim: blk(0x66),
	}
	c.Danger.OnTitleTab, c.Protocol.FtpBg = r.Red[11], r.Gray[3]
	c.Scrim, c.Keycap.InkText, c.Toast.Action = blk(0x73), wht(0xd9), RadixDark.Blue[11]
	s.Opacity.CardFrosted, s.Opacity.SidebarFrosted = 1, 1
	s.Shadow.Window = Shadow{sh(0, 0, 0.5, wht(0x24)), sh(24, 60, 0, blk(0x80)), sh(4, 14, 0, blk(0x4c))}
	s.Shadow.Card = nil
	s.Shadow.PaneOutline = Shadow{shi(0, 0, 0.5, wht(0x1a))}
	s.Shadow.TitleTab = nil
	s.Shadow.Float = Shadow{sh(4, 12, 0, blk(0x4c))}
	s.Shadow.Tooltip = Shadow{sh(4, 12, 0, blk(0x66))}
	s.Shadow.Ghost = Shadow{sh(8, 24, 0, blk(0x73))}
	s.Shadow.Lift = Shadow{sh(10, 28, 0, blk(0x73)), sh(2, 6, 0, blk(0x40))}
	s.Shadow.FocusRing = Shadow{sh(0, 0, 1.5, r.Blue[8])}
	s.Shadow.HoverRing = Shadow{sh(0, 0, 1, wht(0x33))}
	s.Shadow.Placeholder = Shadow{shi(0, 0, 1, wht(0x14))}
	s.Shadow.Popover = Shadow{sh(10, 28, 0, blk(0x73)), sh(2, 6, 0, blk(0x40))}
	s.Shadow.Dialog = Shadow{sh(10, 30, 0, blk(0x80))}
	s.Shadow.Modal = Shadow{sh(24, 64, 0, blk(0x8c)), sh(4, 16, 0, blk(0x4c))}
	s.Shadow.InputFocus = Shadow{shi(0, 0, 1, r.Blue[8])}
	s.Shadow.ThemeSelected = Shadow{sh(0, 0, 3, blu(0x3d))}
	s.Shadow.ControlFocus = Shadow{sh(0, 0, 1.5, r.Blue[8]), sh(0, 0, 5.5, blu(0x3d))}
	s.Shadow.CardInset = nil
	s.Shadow.CardTranslucent = nil
	s.Shadow.PopupGlass = Shadow{sh(6, 20, 0, blk(0x52)), sh(1, 5, 0, blk(0x29))}
	return s
}

// Theme is a resolved semantic theme.
type Theme struct {
	Name   string
	IsDark bool
	Semantic
}

// New builds a theme from a semantic tier, syncing pane defaults from semantic colors.
func New(name string, dark bool, s Semantic) *Theme {
	s.Color.Pane = ColorsPane{KbdText: s.Color.Text.Secondary, BellText: s.Color.Warning.Text}
	return &Theme{Name: name, IsDark: dark, Semantic: s}
}

func LightSemantic() Semantic { return buildSemantic(false) }
func DarkSemantic() Semantic  { return buildSemantic(true) }
func Light() *Theme           { return New("light", false, LightSemantic()) }
func Dark() *Theme            { return New("dark", true, DarkSemantic()) }

func ForAppearance(dark bool) *Theme {
	if dark {
		return Dark()
	}
	return Light()
}

var (
	mu        sync.RWMutex
	current   = Light()
	listeners = map[int]func(*Theme){}
	nextID    int
)

func Current() *Theme {
	mu.RLock()
	defer mu.RUnlock()
	return current
}

func Set(t *Theme) {
	if t == nil {
		return
	}
	mu.Lock()
	current = t
	ls := make([]func(*Theme), 0, len(listeners))
	for _, f := range listeners {
		ls = append(ls, f)
	}
	mu.Unlock()
	for _, f := range ls {
		f(t)
	}
}

func OnChange(f func(*Theme)) (cancel func()) {
	mu.Lock()
	defer mu.Unlock()
	id := nextID
	nextID++
	listeners[id] = f
	return func() {
		mu.Lock()
		delete(listeners, id)
		mu.Unlock()
	}
}

func WithAlpha(c color.NRGBA, a float64) color.NRGBA {
	c.A = uint8(math.Round(clamp01(a) * 255))
	return c
}

func Mix(a, b color.NRGBA, t float64) color.NRGBA {
	t = clamp01(t)
	l := func(x, y uint8) uint8 { return uint8(math.Round(float64(x)*(1-t) + float64(y)*t)) }
	return color.NRGBA{R: l(a.R, b.R), G: l(a.G, b.G), B: l(a.B, b.B), A: l(a.A, b.A)}
}

// PopupBadge uses translucent ink and fill to keep the count readable as
// the desktop behind the panel changes.
func (t *Theme) PopupBadge(translucent bool) (fill, ink color.NRGBA) {
	if !translucent {
		return t.Color.Surface.Control, t.Color.Text.Tertiary
	}
	if t.IsDark {
		return RadixDarkAlpha.Gray[1], RadixDarkAlpha.Gray[10]
	}
	return RadixLightAlpha.Gray[2], RadixLightAlpha.Gray[10]
}

// PopupActionFills keeps highlights distinct from the panel even on bright backdrops.
func (t *Theme) PopupActionFills(translucent bool) (hover, pressed color.NRGBA) {
	if !translucent {
		return t.Color.State.PopupHover, t.Color.Surface.ControlPressed
	}
	if t.IsDark {
		return RadixDarkAlpha.Gray[3], RadixDarkAlpha.Gray[5]
	}
	return RadixLightAlpha.Gray[3], RadixLightAlpha.Gray[4]
}

func (t *Theme) OSLogoTint() float64 {
	if t.IsDark {
		return 0.18
	}
	return 0.09
}

func (t *Theme) OSLogoBg(brand color.NRGBA) color.NRGBA {
	return Mix(t.Color.Surface.Card, brand, t.OSLogoTint())
}

func Hex(s string) color.NRGBA {
	if len(s) > 0 && s[0] == '#' {
		s = s[1:]
	}
	if len(s) != 6 && len(s) != 8 {
		return color.NRGBA{A: 0xff}
	}
	var v [4]uint8
	v[3] = 0xff
	for i := 0; i < len(s)/2; i++ {
		v[i] = hexByte(s[2*i])<<4 | hexByte(s[2*i+1])
	}
	return color.NRGBA{R: v[0], G: v[1], B: v[2], A: v[3]}
}

func hexByte(c byte) uint8 {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10
	}
	return 0
}

func clamp01(x float64) float64 { return math.Max(0, math.Min(1, x)) }
