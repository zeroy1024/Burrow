# Terminal and color schemes

[English](terminal-themes.md) | [简体中文](terminal-themes.zh.md)

## Fonts and cursor

In **Settings → Terminal**, adjust font, size, line height, cursor shape, and blinking. New configurations use JetBrains Mono 13px, a 19px line height, and a blinking block cursor, with Menlo and the system monospace font as fallbacks.

Font, cursor, and background preferences are independent of the color scheme. Changing a scheme does not reset them. Remote programs may change cursor style with terminal control sequences.

## Colors and background

Built-in schemes are Catppuccin Latte, Catppuccin Mocha, Dracula, and Nord. Fix one scheme or follow the app appearance with separate light/dark selections. Session advanced settings can also choose a scheme.

Terminal background has two sources:

| Option | Behavior |
|---|---|
| Scheme background | Use the scheme's background; this is the default |
| Match card | Use the app card background while retaining terminal text colors; check readability yourself |

An imported scheme background can include an alpha channel. With window translucency enabled, the terminal canvas shows that alpha. Its controls use a backing derived from the scheme color over the application's window background. Turning off window translucency or turning on the system's Reduce Transparency setting gives the canvas that same opaque backing. The imported file and the terminal's text palette retain their stored colors.

A remote program can set the terminal background with OSC 11. A color that matches the scheme's RGB keeps the scheme's alpha, and a different color is shown opaque. While a remote application changes the foreground, background, or indexed palette, the pane's header and border still indicate focus, and the terminal canvas keeps its current background.

Import Ghostty-format color scheme files. Scheme names, original filenames, and source bytes are saved in SQLite's `themes` table and reloaded on startup. See [data and credentials](storage.md). Built-in scheme licenses are available in About.

The native terminal theme interface receives ANSI colors 0–15. Indices 16–255 retain the terminal's default indexed palette. The parser can retain imported overrides for those indices, but they are not passed to the native terminal. True-color output keeps its own RGB values.

## Scrollback

Each SSH terminal uses MyGo’s default 10 MiB scrollback budget. The number of retained lines depends on the terminal width and output.

Clear Terminal (⌘K on macOS) keeps scrollback and the current input. Clearing the display remotely also leaves saved rows available for review. A remote request to erase saved lines clears that history.

Terminal scrollbars use a translucent thumb. Dragging the thumb or using the scroll wheel moves through the same history.

## Splits and frosted bars

The terminal keeps 8 pt of horizontal padding. The body starts 2 pt below the header and fits as many whole rows as the configured line height allows. The first overflow consumes any spare space before scrolling, leaving a slice of the preceding row at the top and the last row flush with the status bar.

When a pane dims on focus loss, its title bar, terminal body and status bar share the same background tint throughout the transition. With translucency enabled, Burrow draws the terminal rows across the pane and then blurs the rows beneath the bars. Live output and scrollback share this viewport.

Drag previews prefer terminal content captured on pointer press. Hidden sources or capture failures use an independent terminal-state snapshot; this fallback cannot guarantee pixel alignment in the middle of history.

Entry points: [ssh_terminal.go](../internal/desktop/views/ssh/ssh_terminal.go), [terminal.go](../internal/desktop/views/ssh/terminal.go), and [chrome.go](../internal/desktop/uikit/chrome.go). See [known limitations](limitations.md) for acceptance boundaries.
