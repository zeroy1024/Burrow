# Burrow terminal color package (termtheme)

[English](README.md) | [简体中文](README.zh.md)

This package owns terminal scheme data and preferences. The [app theme](../../docs/theme-integration.md#app-themes-and-terminal-colors) owns pane chrome, including the appearance of unfocused panes.

## Files

| File | Purpose |
|---|---|
| [scheme.go](scheme.go) | Parser, formatter, and palette |
| [state.go](state.go) | Embedded schemes, registry, appearance modes, and preferences |
| [LICENSES.md](LICENSES.md) | Full license texts embedded for the About page |

## Built-in schemes

The [bundled scheme files](schemes/) record each scheme's source revision, license, and local changes. [state.go](state.go) selects the light and dark defaults. Verify the rights for each scheme added to the bundle and keep the license text in [LICENSES.md](LICENSES.md).

## Terminal background option

`Prefs.Background` stores the choice as `"scheme"` or `"card"`. `TerminalBackground` returns the scheme background or the application-provided card color. See [background and transparency](../../docs/terminal-themes.md#colors-and-background) for the visible behavior.

## Import more schemes

The [Ghostty-format parser](scheme.go) reads `key = value` lines and `#` comments, ignoring unknown keys. Hex colors accept `rgb`, `rrggbb`, or `rrggbbaa`, each with an optional `#` prefix. Eight digits include alpha. `link-color` is a Burrow extension.

Use `termtheme.Import(path)` to load a scheme and `termtheme.Write(path, s)` to write the format from Go code. The name comes from a `# name:` comment or the filename. See [terminal settings](../../docs/terminal-themes.md#colors-and-background) for UI imports, storage, and the distinction between parser overrides and the native ANSI palette.

## Fonts and cursor settings

[state.go](state.go) defines `Prefs` and `DefaultPrefs()`. These preferences survive scheme changes. See [Fonts and cursor](../../docs/terminal-themes.md#fonts-and-cursor) for the settings and defaults.
