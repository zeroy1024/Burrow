# Themes and design tokens

[English](theme-integration.md) | [简体中文](theme-integration.zh.md)

## Sources and generated output

The app uses the light and dark sRGB scales from Radix Colors 3.0.0. A pinned copy of the upstream values used by Burrow supports offline generation and rendering. [Upstream release](https://www.radix-ui.com/colors/docs/overview/releases) · [Palette data](../internal/theme/radix_scales.py)

Edit the palette, semantic roles, and component mappings in [tokens_src.py](../internal/theme/tokens_src.py). [gen.py](../internal/theme/gen.py) generates the Go and JSON outputs. [mdgen.py](../internal/theme/mdgen.py) generates the [English](../internal/theme/tokens.md) and [Chinese](../internal/theme/tokens.zh.md) references, including the resolved values and layer rules. UI components read component tokens first, then semantic roles where needed.

Choose foreground and background together. Primary buttons use blue or the selected accent, and destructive confirmations use red. For small labels choose a shade in the family that supports the intended foreground in every interaction state. Check the composited backdrop for system materials, translucent overlays and custom colors. Success, warning and danger have independent semantic roles. [Radix scale guidance](https://www.radix-ui.com/colors/docs/palette-composition/understanding-the-scale) · [Composing a palette](https://www.radix-ui.com/colors/docs/palette-composition/composing-a-palette)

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

Review the source and regenerated outputs together, then run the [relevant checks](development.md#existing-checks).

## Appearance and component adaptation

The [appearance preferences](../internal/desktop/settings_config.go) resolve the window and terminal surfaces. The saved v1 hex values still identify the eight accent presets. [Accent adaptation](../internal/theme/accent.go) derives variants for other RGB/RGBA values. [Surface preferences](../internal/theme/contrast_preferences.go) apply system contrast and transparency settings before [uikit.Install](../internal/uikit/theme.go) maps colors into MyGo.

For new colors, dimensions, or motion, define semantics in the source and map components to them. Rendering, hit areas, row calculations, and drag previews of one interaction must use consistent geometry sources.

## App themes and terminal colors

The app theme owns pane chrome and geometry. [The terminal scheme package](../internal/termtheme/README.md) owns scheme data. See [Terminal and color schemes](terminal-themes.md) for background selection, transparency, and frosted-bar behavior, and [Shared UI components](uikit.md) for component ownership.
