# Themes and design tokens

[English](theme-integration.md) | [简体中文](theme-integration.zh.md)

## Sources and generated output

The app uses the light and dark sRGB scales from Radix Colors 3.0.0. A pinned copy of the upstream values used by Burrow supports offline generation and rendering. [Upstream release](https://www.radix-ui.com/colors/docs/overview/releases) · [Palette data](../internal/theme/radix_scales.py)

| File | Purpose |
|---|---|
| `radix_scales.py` | Pinned upstream scales and archive checksum |
| `tokens_src.py` | Design tokens, light/dark semantic roles and component mappings |
| `gen.py` | Generates `theme.go` and `tokens.json` |
| `mdgen.py` | Generates English [tokens.md](../internal/theme/tokens.md) and Chinese [tokens.zh.md](../internal/theme/tokens.zh.md) |
| `theme.go` | Go types, light/dark themes, and component mappings consumed by the app |
| `accent.go` | Accent adaptation |

The layers are `palette → semantic → component`. UI reads component tokens first, then semantic tokens when needed, rather than reading the primitive palette directly.

| Radix steps | Typical use in Burrow |
|---|---|
| 1–2 | Content surfaces, light groups and the dark window backdrop |
| 3–5 | Control, hover, pressed and selected backgrounds |
| 6–8 | Separators, borders and interaction indicators |
| 9–10 | Solid accents and status indicators |
| 11–12 | Secondary, body and high-emphasis text |

Choose foreground and background together. Primary buttons use blue or the selected accent, and destructive confirmations use red. For small labels choose a shade in the family that supports the intended foreground in every interaction state. Check the composited backdrop for system materials, translucent overlays and custom colors. Success, warning and danger have independent semantic roles. [Radix scale guidance](https://www.radix-ui.com/colors/docs/palette-composition/understanding-the-scale) · [Composing a palette](https://www.radix-ui.com/colors/docs/palette-composition/composing-a-palette)

The light workspace uses a Slate 4 window backdrop, white cards and Slate 2 groups. The dark workspace uses Slate 2, 3 and 5 for the same layers. Plain accent text, tinted badge labels and selected-row labels are paired with their respective backgrounds. Chart strokes, endpoints and progress fills adapt to the area, halo or track drawn beside them.

For example, **Clean up records** uses light Red 11 at rest, dark Red 8 on hover, and dark Red 7 when pressed, all with white lettering. Both window appearances share these button fills. The surrounding card, text and borders use their own appearance's scales.

## Edit and generate

Edit `tokens_src.py`, then run from the repository root:

```sh
(
  cd internal/theme
  python3 -B gen.py
  python3 -B mdgen.py
  gofmt -w theme.go
)
```

English token descriptions live in `tokens_docs.en.json`. Update them with new/changed Chinese descriptions; missing translations fail documentation generation.

Inspect changes in both source and generated files, then run [appropriate checks](development.md#existing-checks). Do not edit only `theme.go`, `tokens.json`, or `tokens.md`; generation will overwrite those changes.

## Appearance and component adaptation

Each root view build calls [uikit.Install](../internal/uikit/theme.go) to map current semantic colors into MyGo's theme. App preferences control light/dark/system appearance and accent. Components read `theme.Current()` while building.

Settings keep their v1 storage format. The original hex values identify the eight picker choices and select the corresponding Radix scales at runtime. System accents and other custom RGB/RGBA values generate their own variants. Fully transparent inputs retain the default blue fallback.

When the system requests increased contrast, Burrow strengthens secondary text, field boundaries, keyboard focus and scrollbars on both surfaces. This also applies when the user has chosen a fixed accent or a terminal scheme with a different appearance from the window.

Form fields use a Slate 7 border at rest and Slate 8 on hover. Editing text, focusing a selector with the keyboard, or opening its options replaces the gray edge with a blue outline. Validation errors use a red outline. Increase Contrast strengthens the neutral edge and widens the focus ring.

The macOS window adds an 18% neutral tint over the native material. Session tabs use a separate text color, and the content cards have solid fills. Turning off translucency or enabling system Reduce Transparency also makes notifications and tooltips opaque. High contrast adds an outline around menus, popovers and dialogs.

UIKit centralizes color conversion, layered shadows, motion, and native theme adaptation. Shadow layers are appended in reverse so the first layer remains on top. App and system reduced-motion preferences both participate; layout movement and presentation opacity are handled separately.

For new colors, dimensions, or motion, define semantics in the source and map components to them. Rendering, hit areas, row calculations, and drag previews of one interaction must use consistent geometry sources.

## App themes and terminal colors

App themes control navigation, controls, panes, and layout. [internal/termtheme](../internal/termtheme/) controls terminal foreground/background, ANSI colors, cursor, and selection. Changing app appearance does not reset fonts or a fixed terminal scheme.

`TerminalBackground` selects the scheme or card background. The live grid and history share the pane's painted surface. For a transparent background, the title and status bars use its composite over the window color to choose a stable backing and legible text. The inner edge of each bar fades into the scrolling output.

`C.Pane.ContentSide` supplies terminal spacing. Top/bottom blur covers only its own bar height. History backdrop uses actual grid boundaries; bar edges must not be treated as text clip boundaries.

See [shared UI components](uikit.md) for component responsibilities.
