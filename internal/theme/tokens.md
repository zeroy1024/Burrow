# Burrow UI design tokens

[English](tokens.md) | [简体中文](tokens.zh.md)
Scope: the app UI, including windows, title bars, rail, sidebar, groups, host rows, tabs, splits/focus, status bars, glass fades, buttons, inputs, badges, tooltips, file lists, transfers, and drag ordering.
**Terminal contents are separate**: foreground/ANSI colors, terminal fonts, and cursor shapes are outside this model, except `paneFocus.cursorRingUnfocused`. Terminal card containers belong to surface tokens.

UI color scales come from the sRGB palettes in [Radix Colors 3.0.0](https://www.radix-ui.com/colors). The app defines its own material opacities, shadows, brand colors and geometry. Theme overrides and inferred values are marked **derived** (`$extensions.app.derived = true` in JSON and `[derived]` in Go).

| Layer | Count | Purpose |
|---|---|---|
| palette (primitives) | 689 | Literal colors/scales, including 17 derived values |
| semantic (per theme) | 540 | Light provides the base and Dark overrides 153 values |
| component | 1149 | Semantic references only; follows the current theme |

## 1. Layers and reference rules

```
palette.radix.light.slate.12 (#1c2024)  <- light Slate step 12
   ^
color.text.primary             <- semantic, overridden by themes
   ^
siderItem.nameColor             <- component, references semantics only
```

- **palette** contains literals only.
- **semantic** (`theme.light` / `theme.dark`) references only `{palette.*}`.
- **component** references semantic paths without theme prefixes, such as `{color.text.primary}`, resolved by the current theme. No literals or direct palette references.
- Dark uses `"$extends": "light"` and contains overrides only.

## 2. Naming

- Dot-separated lowerCamelCase paths: `color.surface.controlStrong`, `siderItem.dotConnectingHalo`.
- Name semantics by purpose: `color.border.subtle`, not `color.gray125`.
- Radix scales use steps 1–12 with separate light, dark and alpha variants. Materials use an opacity suffix, such as `black.a06` for 6% black and `blueOverlay.a16` for 16% accent. Decimal keys use underscores, as in `fontSize.12_5`.
- State suffixes: `bgHover`, `bgSelected`, `bgPressed`, `bgOn`; focus: `…Focused`, `…Unfocused`, `…Hover`.
- Glass variants use `OnGlass`, such as `badge.okBgOnGlass`.
- App code uses `theme.Current().C.SiderItem.NameColor` or `t.Color.Text.Primary`. Themes can read the original values, such as `RadixLight.Gray[11]` for light Gray step 12.

## 3. Go / MyGo usage

`theme.go` is an independent standard-library-only `package theme` and calls no MyGo APIs:

- Colors: non-premultiplied `image/color.NRGBA`; adapt to UI color types with a function such as `func toUI(c color.NRGBA) ui.Color`.
- Dimensions: `float32` logical pixels, corresponding 1:1 with design CSS px.
- Shadows: `theme.Shadow` (`[]ShadowLayer{X,Y,Blur,Spread,Color,Inset}`). `Blur=0, Spread>0` creates a border ring. Stack layers or combine border/shadow when only one native layer is available.
- Motion: `time.Duration`; `theme.Spring` has `Stiffness/Damping` for displacement or `Duration/Bounce` for drop/cancel, matching MyGo `ui.SpringOptions{Stiffness, Damping}` / `{Duration, Bounce}`. `motion.spring.smooth` approximates `ui.Smooth`.
- Glass fades: `C.FadeBar` specifies three blur radii/mask stops and tint alpha endpoints using the containing card color. Without GPU backdrop blur, draw tint gradients only.
- Current theme: `theme.Current()`; switch with `theme.Set(theme.Dark())`; subscribe with `cancel := theme.OnChange(func(t *theme.Theme){ /* request redraw */ })`.
- System appearance: call `theme.Set(theme.ForAppearance(isDark))` from appearance callbacks; use current official MyGo APIs.
- Controls: `internal/uikit` consumes component tokens and maps native themes while retaining framework layout behavior.
- Transitions use explicit `motion.easing.out` and `motion.duration.focus` (160ms). Search geometry uses `search.easing`; counter motion uses `groupHeader.countMotion`.
- Reduced motion ends geometric translation/scale/rotation immediately. Visual alpha retains fades independently of geometry progress.
- General SVGs use themed stroke widths and cache by logical icon/stroke width; brand marks stay separate.
- OS logo backgrounds use `t.OSLogoBg(brand)`, mixing brand into card via `opacity.osTint` (light 9%, dark 18%).

## 4. Add a theme

1. Add new primitives to `PALETTE` in `tokens_src.py`, such as `PALETTE['solarized']`.
2. Create semantic overrides like `DARK`: `{'color.bg.window': P('solarized.base3'), ...}`.
3. Register in `gen.py`, or in Go: `s := theme.LightSemantic(); s.Color.Accent.Default = theme.Hex("#268bd2"); t := theme.New("solar", false, s)`.
4. In `internal/theme`, run `python3 -B gen.py && python3 -B mdgen.py && gofmt -w theme.go`, then existing builds/vet/tests from the repository root.
5. Components need no changes. A theme-specific component issue usually needs a missing semantic token, not hardcoded component values.

## 5. Derived values

- Missing from designs: pressed state, `size.dropLine` (2px MyGo `ListState.Reorder` line), `menu.*` derived from raised/dragged surfaces, button hover/pressed, icon-button hover.
- Tab/pane drag reuse sidebar springs: `reorderMotion.tabDisplace / paneDisplace / paneDrop`.
- Dark overrides 153 values with dark Radix scales and material settings.
- Extra native-pane dimensions and demo throughput are derived. Deprecated sidebar connection/selection tokens remain for compatibility. `siderItem.bgActive` denotes catalog focus.
- Check dark brand-glyph contrast (for example CentOS/Debian); glyph rendering can mix toward white without rewriting the original brand palette.

## 6. Palette

### palette.radix
| token | Value | Notes |
|---|---|---|
| `palette.radix.light.slate.1` | #fcfcfd |  |
| `palette.radix.light.slate.2` | #f9f9fb |  |
| `palette.radix.light.slate.3` | #f0f0f3 |  |
| `palette.radix.light.slate.4` | #e8e8ec |  |
| `palette.radix.light.slate.5` | #e0e1e6 |  |
| `palette.radix.light.slate.6` | #d9d9e0 |  |
| `palette.radix.light.slate.7` | #cdced6 |  |
| `palette.radix.light.slate.8` | #b9bbc6 |  |
| `palette.radix.light.slate.9` | #8b8d98 |  |
| `palette.radix.light.slate.10` | #80838d |  |
| `palette.radix.light.slate.11` | #60646c |  |
| `palette.radix.light.slate.12` | #1c2024 |  |
| `palette.radix.light.gray.1` | #fcfcfc |  |
| `palette.radix.light.gray.2` | #f9f9f9 |  |
| `palette.radix.light.gray.3` | #f0f0f0 |  |
| `palette.radix.light.gray.4` | #e8e8e8 |  |
| `palette.radix.light.gray.5` | #e0e0e0 |  |
| `palette.radix.light.gray.6` | #d9d9d9 |  |
| `palette.radix.light.gray.7` | #cecece |  |
| `palette.radix.light.gray.8` | #bbbbbb |  |
| `palette.radix.light.gray.9` | #8d8d8d |  |
| `palette.radix.light.gray.10` | #838383 |  |
| `palette.radix.light.gray.11` | #646464 |  |
| `palette.radix.light.gray.12` | #202020 |  |
| `palette.radix.light.blue.1` | #fbfdff |  |
| `palette.radix.light.blue.2` | #f4faff |  |
| `palette.radix.light.blue.3` | #e6f4fe |  |
| `palette.radix.light.blue.4` | #d5efff |  |
| `palette.radix.light.blue.5` | #c2e5ff |  |
| `palette.radix.light.blue.6` | #acd8fc |  |
| `palette.radix.light.blue.7` | #8ec8f6 |  |
| `palette.radix.light.blue.8` | #5eb1ef |  |
| `palette.radix.light.blue.9` | #0090ff |  |
| `palette.radix.light.blue.10` | #0588f0 |  |
| `palette.radix.light.blue.11` | #0d74ce |  |
| `palette.radix.light.blue.12` | #113264 |  |
| `palette.radix.light.violet.1` | #fdfcfe |  |
| `palette.radix.light.violet.2` | #faf8ff |  |
| `palette.radix.light.violet.3` | #f4f0fe |  |
| `palette.radix.light.violet.4` | #ebe4ff |  |
| `palette.radix.light.violet.5` | #e1d9ff |  |
| `palette.radix.light.violet.6` | #d4cafe |  |
| `palette.radix.light.violet.7` | #c2b5f5 |  |
| `palette.radix.light.violet.8` | #aa99ec |  |
| `palette.radix.light.violet.9` | #6e56cf |  |
| `palette.radix.light.violet.10` | #654dc4 |  |
| `palette.radix.light.violet.11` | #6550b9 |  |
| `palette.radix.light.violet.12` | #2f265f |  |
| `palette.radix.light.pink.1` | #fffcfe |  |
| `palette.radix.light.pink.2` | #fef7fb |  |
| `palette.radix.light.pink.3` | #fee9f5 |  |
| `palette.radix.light.pink.4` | #fbdcef |  |
| `palette.radix.light.pink.5` | #f6cee7 |  |
| `palette.radix.light.pink.6` | #efbfdd |  |
| `palette.radix.light.pink.7` | #e7acd0 |  |
| `palette.radix.light.pink.8` | #dd93c2 |  |
| `palette.radix.light.pink.9` | #d6409f |  |
| `palette.radix.light.pink.10` | #cf3897 |  |
| `palette.radix.light.pink.11` | #c2298a |  |
| `palette.radix.light.pink.12` | #651249 |  |
| `palette.radix.light.red.1` | #fffcfc |  |
| `palette.radix.light.red.2` | #fff7f7 |  |
| `palette.radix.light.red.3` | #feebec |  |
| `palette.radix.light.red.4` | #ffdbdc |  |
| `palette.radix.light.red.5` | #ffcdce |  |
| `palette.radix.light.red.6` | #fdbdbe |  |
| `palette.radix.light.red.7` | #f4a9aa |  |
| `palette.radix.light.red.8` | #eb8e90 |  |
| `palette.radix.light.red.9` | #e5484d |  |
| `palette.radix.light.red.10` | #dc3e42 |  |
| `palette.radix.light.red.11` | #ce2c31 |  |
| `palette.radix.light.red.12` | #641723 |  |
| `palette.radix.light.green.1` | #fbfefc |  |
| `palette.radix.light.green.2` | #f4fbf6 |  |
| `palette.radix.light.green.3` | #e6f6eb |  |
| `palette.radix.light.green.4` | #d6f1df |  |
| `palette.radix.light.green.5` | #c4e8d1 |  |
| `palette.radix.light.green.6` | #adddc0 |  |
| `palette.radix.light.green.7` | #8eceaa |  |
| `palette.radix.light.green.8` | #5bb98b |  |
| `palette.radix.light.green.9` | #30a46c |  |
| `palette.radix.light.green.10` | #2b9a66 |  |
| `palette.radix.light.green.11` | #218358 |  |
| `palette.radix.light.green.12` | #193b2d |  |
| `palette.radix.light.amber.1` | #fefdfb |  |
| `palette.radix.light.amber.2` | #fefbe9 |  |
| `palette.radix.light.amber.3` | #fff7c2 |  |
| `palette.radix.light.amber.4` | #ffee9c |  |
| `palette.radix.light.amber.5` | #fbe577 |  |
| `palette.radix.light.amber.6` | #f3d673 |  |
| `palette.radix.light.amber.7` | #e9c162 |  |
| `palette.radix.light.amber.8` | #e2a336 |  |
| `palette.radix.light.amber.9` | #ffc53d |  |
| `palette.radix.light.amber.10` | #ffba18 |  |
| `palette.radix.light.amber.11` | #ab6400 |  |
| `palette.radix.light.amber.12` | #4f3422 |  |
| `palette.radix.light.orange.1` | #fefcfb |  |
| `palette.radix.light.orange.2` | #fff7ed |  |
| `palette.radix.light.orange.3` | #ffefd6 |  |
| `palette.radix.light.orange.4` | #ffdfb5 |  |
| `palette.radix.light.orange.5` | #ffd19a |  |
| `palette.radix.light.orange.6` | #ffc182 |  |
| `palette.radix.light.orange.7` | #f5ae73 |  |
| `palette.radix.light.orange.8` | #ec9455 |  |
| `palette.radix.light.orange.9` | #f76b15 |  |
| `palette.radix.light.orange.10` | #ef5f00 |  |
| `palette.radix.light.orange.11` | #cc4e00 |  |
| `palette.radix.light.orange.12` | #582d1d |  |
| `palette.radix.light.yellow.1` | #fdfdf9 |  |
| `palette.radix.light.yellow.2` | #fefce9 |  |
| `palette.radix.light.yellow.3` | #fffab8 |  |
| `palette.radix.light.yellow.4` | #fff394 |  |
| `palette.radix.light.yellow.5` | #ffe770 |  |
| `palette.radix.light.yellow.6` | #f3d768 |  |
| `palette.radix.light.yellow.7` | #e4c767 |  |
| `palette.radix.light.yellow.8` | #d5ae39 |  |
| `palette.radix.light.yellow.9` | #ffe629 |  |
| `palette.radix.light.yellow.10` | #ffdc00 |  |
| `palette.radix.light.yellow.11` | #9e6c00 |  |
| `palette.radix.light.yellow.12` | #473b1f |  |
| `palette.radix.dark.slate.1` | #111113 |  |
| `palette.radix.dark.slate.2` | #18191b |  |
| `palette.radix.dark.slate.3` | #212225 |  |
| `palette.radix.dark.slate.4` | #272a2d |  |
| `palette.radix.dark.slate.5` | #2e3135 |  |
| `palette.radix.dark.slate.6` | #363a3f |  |
| `palette.radix.dark.slate.7` | #43484e |  |
| `palette.radix.dark.slate.8` | #5a6169 |  |
| `palette.radix.dark.slate.9` | #696e77 |  |
| `palette.radix.dark.slate.10` | #777b84 |  |
| `palette.radix.dark.slate.11` | #b0b4ba |  |
| `palette.radix.dark.slate.12` | #edeef0 |  |
| `palette.radix.dark.gray.1` | #111111 |  |
| `palette.radix.dark.gray.2` | #191919 |  |
| `palette.radix.dark.gray.3` | #222222 |  |
| `palette.radix.dark.gray.4` | #2a2a2a |  |
| `palette.radix.dark.gray.5` | #313131 |  |
| `palette.radix.dark.gray.6` | #3a3a3a |  |
| `palette.radix.dark.gray.7` | #484848 |  |
| `palette.radix.dark.gray.8` | #606060 |  |
| `palette.radix.dark.gray.9` | #6e6e6e |  |
| `palette.radix.dark.gray.10` | #7b7b7b |  |
| `palette.radix.dark.gray.11` | #b4b4b4 |  |
| `palette.radix.dark.gray.12` | #eeeeee |  |
| `palette.radix.dark.blue.1` | #0d1520 |  |
| `palette.radix.dark.blue.2` | #111927 |  |
| `palette.radix.dark.blue.3` | #0d2847 |  |
| `palette.radix.dark.blue.4` | #003362 |  |
| `palette.radix.dark.blue.5` | #004074 |  |
| `palette.radix.dark.blue.6` | #104d87 |  |
| `palette.radix.dark.blue.7` | #205d9e |  |
| `palette.radix.dark.blue.8` | #2870bd |  |
| `palette.radix.dark.blue.9` | #0090ff |  |
| `palette.radix.dark.blue.10` | #3b9eff |  |
| `palette.radix.dark.blue.11` | #70b8ff |  |
| `palette.radix.dark.blue.12` | #c2e6ff |  |
| `palette.radix.dark.violet.1` | #14121f |  |
| `palette.radix.dark.violet.2` | #1b1525 |  |
| `palette.radix.dark.violet.3` | #291f43 |  |
| `palette.radix.dark.violet.4` | #33255b |  |
| `palette.radix.dark.violet.5` | #3c2e69 |  |
| `palette.radix.dark.violet.6` | #473876 |  |
| `palette.radix.dark.violet.7` | #56468b |  |
| `palette.radix.dark.violet.8` | #6958ad |  |
| `palette.radix.dark.violet.9` | #6e56cf |  |
| `palette.radix.dark.violet.10` | #7d66d9 |  |
| `palette.radix.dark.violet.11` | #baa7ff |  |
| `palette.radix.dark.violet.12` | #e2ddfe |  |
| `palette.radix.dark.pink.1` | #191117 |  |
| `palette.radix.dark.pink.2` | #21121d |  |
| `palette.radix.dark.pink.3` | #37172f |  |
| `palette.radix.dark.pink.4` | #4b143d |  |
| `palette.radix.dark.pink.5` | #591c47 |  |
| `palette.radix.dark.pink.6` | #692955 |  |
| `palette.radix.dark.pink.7` | #833869 |  |
| `palette.radix.dark.pink.8` | #a84885 |  |
| `palette.radix.dark.pink.9` | #d6409f |  |
| `palette.radix.dark.pink.10` | #de51a8 |  |
| `palette.radix.dark.pink.11` | #ff8dcc |  |
| `palette.radix.dark.pink.12` | #fdd1ea |  |
| `palette.radix.dark.red.1` | #191111 |  |
| `palette.radix.dark.red.2` | #201314 |  |
| `palette.radix.dark.red.3` | #3b1219 |  |
| `palette.radix.dark.red.4` | #500f1c |  |
| `palette.radix.dark.red.5` | #611623 |  |
| `palette.radix.dark.red.6` | #72232d |  |
| `palette.radix.dark.red.7` | #8c333a |  |
| `palette.radix.dark.red.8` | #b54548 |  |
| `palette.radix.dark.red.9` | #e5484d |  |
| `palette.radix.dark.red.10` | #ec5d5e |  |
| `palette.radix.dark.red.11` | #ff9592 |  |
| `palette.radix.dark.red.12` | #ffd1d9 |  |
| `palette.radix.dark.green.1` | #0e1512 |  |
| `palette.radix.dark.green.2` | #121b17 |  |
| `palette.radix.dark.green.3` | #132d21 |  |
| `palette.radix.dark.green.4` | #113b29 |  |
| `palette.radix.dark.green.5` | #174933 |  |
| `palette.radix.dark.green.6` | #20573e |  |
| `palette.radix.dark.green.7` | #28684a |  |
| `palette.radix.dark.green.8` | #2f7c57 |  |
| `palette.radix.dark.green.9` | #30a46c |  |
| `palette.radix.dark.green.10` | #33b074 |  |
| `palette.radix.dark.green.11` | #3dd68c |  |
| `palette.radix.dark.green.12` | #b1f1cb |  |
| `palette.radix.dark.amber.1` | #16120c |  |
| `palette.radix.dark.amber.2` | #1d180f |  |
| `palette.radix.dark.amber.3` | #302008 |  |
| `palette.radix.dark.amber.4` | #3f2700 |  |
| `palette.radix.dark.amber.5` | #4d3000 |  |
| `palette.radix.dark.amber.6` | #5c3d05 |  |
| `palette.radix.dark.amber.7` | #714f19 |  |
| `palette.radix.dark.amber.8` | #8f6424 |  |
| `palette.radix.dark.amber.9` | #ffc53d |  |
| `palette.radix.dark.amber.10` | #ffd60a |  |
| `palette.radix.dark.amber.11` | #ffca16 |  |
| `palette.radix.dark.amber.12` | #ffe7b3 |  |
| `palette.radix.dark.orange.1` | #17120e |  |
| `palette.radix.dark.orange.2` | #1e160f |  |
| `palette.radix.dark.orange.3` | #331e0b |  |
| `palette.radix.dark.orange.4` | #462100 |  |
| `palette.radix.dark.orange.5` | #562800 |  |
| `palette.radix.dark.orange.6` | #66350c |  |
| `palette.radix.dark.orange.7` | #7e451d |  |
| `palette.radix.dark.orange.8` | #a35829 |  |
| `palette.radix.dark.orange.9` | #f76b15 |  |
| `palette.radix.dark.orange.10` | #ff801f |  |
| `palette.radix.dark.orange.11` | #ffa057 |  |
| `palette.radix.dark.orange.12` | #ffe0c2 |  |
| `palette.radix.dark.yellow.1` | #14120b |  |
| `palette.radix.dark.yellow.2` | #1b180f |  |
| `palette.radix.dark.yellow.3` | #2d2305 |  |
| `palette.radix.dark.yellow.4` | #362b00 |  |
| `palette.radix.dark.yellow.5` | #433500 |  |
| `palette.radix.dark.yellow.6` | #524202 |  |
| `palette.radix.dark.yellow.7` | #665417 |  |
| `palette.radix.dark.yellow.8` | #836a21 |  |
| `palette.radix.dark.yellow.9` | #ffe629 |  |
| `palette.radix.dark.yellow.10` | #ffff57 |  |
| `palette.radix.dark.yellow.11` | #f5e147 |  |
| `palette.radix.dark.yellow.12` | #f6eeb4 |  |
| `palette.radix.lightAlpha.slate.1` | rgba(0,0,85,0.0117647) |  |
| `palette.radix.lightAlpha.slate.2` | rgba(0,0,85,0.0235294) |  |
| `palette.radix.lightAlpha.slate.3` | rgba(0,0,51,0.0588235) |  |
| `palette.radix.lightAlpha.slate.4` | rgba(0,0,45,0.0901961) |  |
| `palette.radix.lightAlpha.slate.5` | rgba(0,9,50,0.121569) |  |
| `palette.radix.lightAlpha.slate.6` | rgba(0,0,47,0.14902) |  |
| `palette.radix.lightAlpha.slate.7` | rgba(0,6,46,0.196078) |  |
| `palette.radix.lightAlpha.slate.8` | rgba(0,8,48,0.27451) |  |
| `palette.radix.lightAlpha.slate.9` | rgba(0,5,29,0.454902) |  |
| `palette.radix.lightAlpha.slate.10` | rgba(0,7,27,0.498039) |  |
| `palette.radix.lightAlpha.slate.11` | rgba(0,7,20,0.623529) |  |
| `palette.radix.lightAlpha.slate.12` | rgba(0,5,9,0.890196) |  |
| `palette.radix.lightAlpha.gray.1` | rgba(0,0,0,0.0117647) |  |
| `palette.radix.lightAlpha.gray.2` | rgba(0,0,0,0.0235294) |  |
| `palette.radix.lightAlpha.gray.3` | rgba(0,0,0,0.0588235) |  |
| `palette.radix.lightAlpha.gray.4` | rgba(0,0,0,0.0901961) |  |
| `palette.radix.lightAlpha.gray.5` | rgba(0,0,0,0.121569) |  |
| `palette.radix.lightAlpha.gray.6` | rgba(0,0,0,0.14902) |  |
| `palette.radix.lightAlpha.gray.7` | rgba(0,0,0,0.192157) |  |
| `palette.radix.lightAlpha.gray.8` | rgba(0,0,0,0.266667) |  |
| `palette.radix.lightAlpha.gray.9` | rgba(0,0,0,0.447059) |  |
| `palette.radix.lightAlpha.gray.10` | rgba(0,0,0,0.486275) |  |
| `palette.radix.lightAlpha.gray.11` | rgba(0,0,0,0.607843) |  |
| `palette.radix.lightAlpha.gray.12` | rgba(0,0,0,0.87451) |  |
| `palette.radix.lightAlpha.blue.1` | rgba(0,128,255,0.0156863) |  |
| `palette.radix.lightAlpha.blue.2` | rgba(0,140,255,0.0431373) |  |
| `palette.radix.lightAlpha.blue.3` | rgba(0,143,245,0.0980392) |  |
| `palette.radix.lightAlpha.blue.4` | rgba(0,158,255,0.164706) |  |
| `palette.radix.lightAlpha.blue.5` | rgba(0,147,255,0.239216) |  |
| `palette.radix.lightAlpha.blue.6` | rgba(0,136,246,0.32549) |  |
| `palette.radix.lightAlpha.blue.7` | rgba(0,131,235,0.443137) |  |
| `palette.radix.lightAlpha.blue.8` | rgba(0,132,230,0.631373) |  |
| `palette.radix.lightAlpha.blue.9` | #0090ff |  |
| `palette.radix.lightAlpha.blue.10` | rgba(0,134,240,0.980392) |  |
| `palette.radix.lightAlpha.blue.11` | rgba(0,109,203,0.94902) |  |
| `palette.radix.lightAlpha.blue.12` | rgba(0,35,89,0.933333) |  |
| `palette.radix.lightAlpha.violet.1` | rgba(85,0,170,0.0117647) |  |
| `palette.radix.lightAlpha.violet.2` | rgba(73,0,255,0.027451) |  |
| `palette.radix.lightAlpha.violet.3` | rgba(68,0,238,0.0588235) |  |
| `palette.radix.lightAlpha.violet.4` | rgba(67,0,255,0.105882) |  |
| `palette.radix.lightAlpha.violet.5` | rgba(54,0,255,0.14902) |  |
| `palette.radix.lightAlpha.violet.6` | rgba(49,0,251,0.207843) |  |
| `palette.radix.lightAlpha.violet.7` | rgba(45,1,221,0.290196) |  |
| `palette.radix.lightAlpha.violet.8` | rgba(43,0,208,0.4) |  |
| `palette.radix.lightAlpha.violet.9` | rgba(36,0,183,0.662745) |  |
| `palette.radix.lightAlpha.violet.10` | rgba(35,0,171,0.698039) |  |
| `palette.radix.lightAlpha.violet.11` | rgba(31,0,153,0.686275) |  |
| `palette.radix.lightAlpha.violet.12` | rgba(11,0,67,0.85098) |  |
| `palette.radix.lightAlpha.pink.1` | rgba(255,0,170,0.0117647) |  |
| `palette.radix.lightAlpha.pink.2` | rgba(224,0,128,0.0313725) |  |
| `palette.radix.lightAlpha.pink.3` | rgba(244,0,140,0.0862745) |  |
| `palette.radix.lightAlpha.pink.4` | rgba(226,0,139,0.137255) |  |
| `palette.radix.lightAlpha.pink.5` | rgba(209,0,131,0.192157) |  |
| `palette.radix.lightAlpha.pink.6` | rgba(192,0,120,0.25098) |  |
| `palette.radix.lightAlpha.pink.7` | rgba(182,0,111,0.32549) |  |
| `palette.radix.lightAlpha.pink.8` | rgba(175,0,111,0.423529) |  |
| `palette.radix.lightAlpha.pink.9` | rgba(200,0,127,0.74902) |  |
| `palette.radix.lightAlpha.pink.10` | rgba(194,0,122,0.780392) |  |
| `palette.radix.lightAlpha.pink.11` | rgba(182,0,116,0.839216) |  |
| `palette.radix.lightAlpha.pink.12` | rgba(89,0,59,0.929412) |  |
| `palette.radix.lightAlpha.red.1` | rgba(255,0,0,0.0117647) |  |
| `palette.radix.lightAlpha.red.2` | rgba(255,0,0,0.0313725) |  |
| `palette.radix.lightAlpha.red.3` | rgba(243,0,13,0.0784314) |  |
| `palette.radix.lightAlpha.red.4` | rgba(255,0,8,0.141176) |  |
| `palette.radix.lightAlpha.red.5` | rgba(255,0,6,0.196078) |  |
| `palette.radix.lightAlpha.red.6` | rgba(248,0,4,0.258824) |  |
| `palette.radix.lightAlpha.red.7` | rgba(223,0,3,0.337255) |  |
| `palette.radix.lightAlpha.red.8` | rgba(210,0,5,0.443137) |  |
| `palette.radix.lightAlpha.red.9` | rgba(219,0,7,0.717647) |  |
| `palette.radix.lightAlpha.red.10` | rgba(209,0,5,0.756863) |  |
| `palette.radix.lightAlpha.red.11` | rgba(196,0,6,0.827451) |  |
| `palette.radix.lightAlpha.red.12` | rgba(85,0,13,0.909804) |  |
| `palette.radix.lightAlpha.green.1` | rgba(0,192,64,0.0156863) |  |
| `palette.radix.lightAlpha.green.2` | rgba(0,163,47,0.0431373) |  |
| `palette.radix.lightAlpha.green.3` | rgba(0,164,51,0.0980392) |  |
| `palette.radix.lightAlpha.green.4` | rgba(0,168,56,0.160784) |  |
| `palette.radix.lightAlpha.green.5` | rgba(1,156,57,0.231373) |  |
| `palette.radix.lightAlpha.green.6` | rgba(0,150,60,0.321569) |  |
| `palette.radix.lightAlpha.green.7` | rgba(0,145,64,0.443137) |  |
| `palette.radix.lightAlpha.green.8` | rgba(0,146,75,0.643137) |  |
| `palette.radix.lightAlpha.green.9` | rgba(0,143,74,0.811765) |  |
| `palette.radix.lightAlpha.green.10` | rgba(0,134,71,0.831373) |  |
| `palette.radix.lightAlpha.green.11` | rgba(0,113,63,0.870588) |  |
| `palette.radix.lightAlpha.green.12` | rgba(0,38,22,0.901961) |  |
| `palette.radix.lightAlpha.amber.1` | rgba(192,128,0,0.0156863) |  |
| `palette.radix.lightAlpha.amber.2` | rgba(244,209,0,0.0862745) |  |
| `palette.radix.lightAlpha.amber.3` | rgba(255,222,0,0.239216) |  |
| `palette.radix.lightAlpha.amber.4` | rgba(255,212,0,0.388235) |  |
| `palette.radix.lightAlpha.amber.5` | rgba(248,207,0,0.533333) |  |
| `palette.radix.lightAlpha.amber.6` | rgba(234,181,0,0.54902) |  |
| `palette.radix.lightAlpha.amber.7` | rgba(220,155,0,0.615686) |  |
| `palette.radix.lightAlpha.amber.8` | rgba(218,138,0,0.788235) |  |
| `palette.radix.lightAlpha.amber.9` | rgba(255,179,0,0.760784) |  |
| `palette.radix.lightAlpha.amber.10` | rgba(255,179,0,0.905882) |  |
| `palette.radix.lightAlpha.amber.11` | #ab6400 |  |
| `palette.radix.lightAlpha.amber.12` | rgba(52,21,0,0.866667) |  |
| `palette.radix.lightAlpha.orange.1` | rgba(192,64,0,0.0156863) |  |
| `palette.radix.lightAlpha.orange.2` | rgba(255,142,0,0.0705882) |  |
| `palette.radix.lightAlpha.orange.3` | rgba(255,156,0,0.160784) |  |
| `palette.radix.lightAlpha.orange.4` | rgba(255,145,1,0.290196) |  |
| `palette.radix.lightAlpha.orange.5` | rgba(255,139,0,0.396078) |  |
| `palette.radix.lightAlpha.orange.6` | rgba(255,129,0,0.490196) |  |
| `palette.radix.lightAlpha.orange.7` | rgba(237,108,0,0.54902) |  |
| `palette.radix.lightAlpha.orange.8` | rgba(227,95,0,0.666667) |  |
| `palette.radix.lightAlpha.orange.9` | rgba(246,94,0,0.917647) |  |
| `palette.radix.lightAlpha.orange.10` | #ef5f00 |  |
| `palette.radix.lightAlpha.orange.11` | #cc4e00 |  |
| `palette.radix.lightAlpha.orange.12` | rgba(67,18,0,0.886275) |  |
| `palette.radix.lightAlpha.yellow.1` | rgba(170,170,0,0.0235294) |  |
| `palette.radix.lightAlpha.yellow.2` | rgba(244,221,0,0.0862745) |  |
| `palette.radix.lightAlpha.yellow.3` | rgba(255,238,0,0.278431) |  |
| `palette.radix.lightAlpha.yellow.4` | rgba(255,227,1,0.419608) |  |
| `palette.radix.lightAlpha.yellow.5` | rgba(255,213,0,0.560784) |  |
| `palette.radix.lightAlpha.yellow.6` | rgba(235,188,0,0.592157) |  |
| `palette.radix.lightAlpha.yellow.7` | rgba(210,161,0,0.596078) |  |
| `palette.radix.lightAlpha.yellow.8` | rgba(201,151,0,0.776471) |  |
| `palette.radix.lightAlpha.yellow.9` | rgba(255,225,0,0.839216) |  |
| `palette.radix.lightAlpha.yellow.10` | #ffdc00 |  |
| `palette.radix.lightAlpha.yellow.11` | #9e6c00 |  |
| `palette.radix.lightAlpha.yellow.12` | rgba(46,32,0,0.878431) |  |
| `palette.radix.darkAlpha.slate.1` | rgba(0,0,0,0) |  |
| `palette.radix.darkAlpha.slate.2` | rgba(216,244,246,0.0352941) |  |
| `palette.radix.darkAlpha.slate.3` | rgba(221,234,248,0.0784314) |  |
| `palette.radix.darkAlpha.slate.4` | rgba(211,237,248,0.113725) |  |
| `palette.radix.darkAlpha.slate.5` | rgba(217,237,254,0.145098) |  |
| `palette.radix.darkAlpha.slate.6` | rgba(214,235,253,0.188235) |  |
| `palette.radix.darkAlpha.slate.7` | rgba(217,237,255,0.25098) |  |
| `palette.radix.darkAlpha.slate.8` | rgba(217,237,255,0.364706) |  |
| `palette.radix.darkAlpha.slate.9` | rgba(223,235,253,0.427451) |  |
| `palette.radix.darkAlpha.slate.10` | rgba(229,237,253,0.482353) |  |
| `palette.radix.darkAlpha.slate.11` | rgba(241,247,254,0.709804) |  |
| `palette.radix.darkAlpha.slate.12` | rgba(252,253,255,0.937255) |  |
| `palette.radix.darkAlpha.gray.1` | rgba(0,0,0,0) |  |
| `palette.radix.darkAlpha.gray.2` | rgba(255,255,255,0.0352941) |  |
| `palette.radix.darkAlpha.gray.3` | rgba(255,255,255,0.0705882) |  |
| `palette.radix.darkAlpha.gray.4` | rgba(255,255,255,0.105882) |  |
| `palette.radix.darkAlpha.gray.5` | rgba(255,255,255,0.133333) |  |
| `palette.radix.darkAlpha.gray.6` | rgba(255,255,255,0.172549) |  |
| `palette.radix.darkAlpha.gray.7` | rgba(255,255,255,0.231373) |  |
| `palette.radix.darkAlpha.gray.8` | rgba(255,255,255,0.333333) |  |
| `palette.radix.darkAlpha.gray.9` | rgba(255,255,255,0.392157) |  |
| `palette.radix.darkAlpha.gray.10` | rgba(255,255,255,0.447059) |  |
| `palette.radix.darkAlpha.gray.11` | rgba(255,255,255,0.686275) |  |
| `palette.radix.darkAlpha.gray.12` | rgba(255,255,255,0.929412) |  |
| `palette.radix.darkAlpha.blue.1` | rgba(0,77,242,0.0666667) |  |
| `palette.radix.darkAlpha.blue.2` | rgba(17,102,251,0.0941176) |  |
| `palette.radix.darkAlpha.blue.3` | rgba(0,119,255,0.227451) |  |
| `palette.radix.darkAlpha.blue.4` | rgba(0,117,255,0.341176) |  |
| `palette.radix.darkAlpha.blue.5` | rgba(0,129,253,0.419608) |  |
| `palette.radix.darkAlpha.blue.6` | rgba(15,137,253,0.498039) |  |
| `palette.radix.darkAlpha.blue.7` | rgba(42,145,254,0.596078) |  |
| `palette.radix.darkAlpha.blue.8` | rgba(48,148,254,0.72549) |  |
| `palette.radix.darkAlpha.blue.9` | #0090ff |  |
| `palette.radix.darkAlpha.blue.10` | #3b9eff |  |
| `palette.radix.darkAlpha.blue.11` | #70b8ff |  |
| `palette.radix.darkAlpha.blue.12` | #c2e6ff |  |
| `palette.radix.darkAlpha.violet.1` | rgba(68,34,255,0.0588235) |  |
| `palette.radix.darkAlpha.violet.2` | rgba(133,63,249,0.0862745) |  |
| `palette.radix.darkAlpha.violet.3` | rgba(131,84,254,0.211765) |  |
| `palette.radix.darkAlpha.violet.4` | rgba(125,81,253,0.313725) |  |
| `palette.radix.darkAlpha.violet.5` | rgba(132,95,253,0.372549) |  |
| `palette.radix.darkAlpha.violet.6` | rgba(143,108,253,0.427451) |  |
| `palette.radix.darkAlpha.violet.7` | rgba(152,121,255,0.513725) |  |
| `palette.radix.darkAlpha.violet.8` | rgba(151,125,254,0.658824) |  |
| `palette.radix.darkAlpha.violet.9` | rgba(134,104,255,0.8) |  |
| `palette.radix.darkAlpha.violet.10` | rgba(145,118,254,0.843137) |  |
| `palette.radix.darkAlpha.violet.11` | #baa7ff |  |
| `palette.radix.darkAlpha.violet.12` | rgba(227,222,255,0.996078) |  |
| `palette.radix.darkAlpha.pink.1` | rgba(244,18,188,0.0352941) |  |
| `palette.radix.darkAlpha.pink.2` | rgba(244,32,187,0.0705882) |  |
| `palette.radix.darkAlpha.pink.3` | rgba(254,55,204,0.160784) |  |
| `palette.radix.darkAlpha.pink.4` | rgba(252,30,196,0.247059) |  |
| `palette.radix.darkAlpha.pink.5` | rgba(253,53,194,0.305882) |  |
| `palette.radix.darkAlpha.pink.6` | rgba(253,81,199,0.372549) |  |
| `palette.radix.darkAlpha.pink.7` | rgba(253,98,200,0.482353) |  |
| `palette.radix.darkAlpha.pink.8` | rgba(255,104,200,0.635294) |  |
| `palette.radix.darkAlpha.pink.9` | rgba(254,73,188,0.831373) |  |
| `palette.radix.darkAlpha.pink.10` | rgba(255,92,192,0.862745) |  |
| `palette.radix.darkAlpha.pink.11` | #ff8dcc |  |
| `palette.radix.darkAlpha.pink.12` | rgba(255,211,236,0.992157) |  |
| `palette.radix.darkAlpha.red.1` | rgba(244,18,18,0.0352941) |  |
| `palette.radix.darkAlpha.red.2` | rgba(242,47,62,0.0666667) |  |
| `palette.radix.darkAlpha.red.3` | rgba(255,23,63,0.176471) |  |
| `palette.radix.darkAlpha.red.4` | rgba(254,10,59,0.266667) |  |
| `palette.radix.darkAlpha.red.5` | rgba(255,32,71,0.337255) |  |
| `palette.radix.darkAlpha.red.6` | rgba(255,62,86,0.407843) |  |
| `palette.radix.darkAlpha.red.7` | rgba(255,83,97,0.517647) |  |
| `palette.radix.darkAlpha.red.8` | rgba(255,93,97,0.690196) |  |
| `palette.radix.darkAlpha.red.9` | rgba(254,78,84,0.894118) |  |
| `palette.radix.darkAlpha.red.10` | rgba(255,100,101,0.921569) |  |
| `palette.radix.darkAlpha.red.11` | #ff9592 |  |
| `palette.radix.darkAlpha.red.12` | #ffd1d9 |  |
| `palette.radix.darkAlpha.green.1` | rgba(0,222,69,0.0196078) |  |
| `palette.radix.darkAlpha.green.2` | rgba(41,249,157,0.0431373) |  |
| `palette.radix.darkAlpha.green.3` | rgba(34,255,153,0.117647) |  |
| `palette.radix.darkAlpha.green.4` | rgba(17,255,153,0.176471) |  |
| `palette.radix.darkAlpha.green.5` | rgba(43,255,162,0.235294) |  |
| `palette.radix.darkAlpha.green.6` | rgba(68,255,170,0.294118) |  |
| `palette.radix.darkAlpha.green.7` | rgba(80,253,172,0.368627) |  |
| `palette.radix.darkAlpha.green.8` | rgba(84,255,173,0.45098) |  |
| `palette.radix.darkAlpha.green.9` | rgba(68,255,164,0.619608) |  |
| `palette.radix.darkAlpha.green.10` | rgba(67,254,164,0.670588) |  |
| `palette.radix.darkAlpha.green.11` | rgba(70,254,165,0.831373) |  |
| `palette.radix.darkAlpha.green.12` | rgba(187,255,215,0.941176) |  |
| `palette.radix.darkAlpha.amber.1` | rgba(230,60,0,0.0235294) |  |
| `palette.radix.darkAlpha.amber.2` | rgba(253,155,0,0.0509804) |  |
| `palette.radix.darkAlpha.amber.3` | rgba(250,130,0,0.133333) |  |
| `palette.radix.darkAlpha.amber.4` | rgba(252,130,0,0.196078) |  |
| `palette.radix.darkAlpha.amber.5` | rgba(253,139,0,0.254902) |  |
| `palette.radix.darkAlpha.amber.6` | rgba(253,155,0,0.317647) |  |
| `palette.radix.darkAlpha.amber.7` | rgba(255,171,37,0.403922) |  |
| `palette.radix.darkAlpha.amber.8` | rgba(255,174,53,0.529412) |  |
| `palette.radix.darkAlpha.amber.9` | #ffc53d |  |
| `palette.radix.darkAlpha.amber.10` | #ffd60a |  |
| `palette.radix.darkAlpha.amber.11` | #ffca16 |  |
| `palette.radix.darkAlpha.amber.12` | #ffe7b3 |  |
| `palette.radix.darkAlpha.orange.1` | rgba(236,54,0,0.027451) |  |
| `palette.radix.darkAlpha.orange.2` | rgba(254,109,0,0.054902) |  |
| `palette.radix.darkAlpha.orange.3` | rgba(251,106,0,0.145098) |  |
| `palette.radix.darkAlpha.orange.4` | rgba(255,89,0,0.223529) |  |
| `palette.radix.darkAlpha.orange.5` | rgba(255,97,0,0.290196) |  |
| `palette.radix.darkAlpha.orange.6` | rgba(253,117,4,0.360784) |  |
| `palette.radix.darkAlpha.orange.7` | rgba(255,131,44,0.458824) |  |
| `palette.radix.darkAlpha.orange.8` | rgba(254,132,56,0.615686) |  |
| `palette.radix.darkAlpha.orange.9` | rgba(254,109,21,0.968627) |  |
| `palette.radix.darkAlpha.orange.10` | #ff801f |  |
| `palette.radix.darkAlpha.orange.11` | #ffa057 |  |
| `palette.radix.darkAlpha.orange.12` | #ffe0c2 |  |
| `palette.radix.darkAlpha.yellow.1` | rgba(209,81,0,0.0156863) |  |
| `palette.radix.darkAlpha.yellow.2` | rgba(249,180,0,0.0431373) |  |
| `palette.radix.darkAlpha.yellow.3` | rgba(255,170,0,0.117647) |  |
| `palette.radix.darkAlpha.yellow.4` | rgba(253,183,0,0.156863) |  |
| `palette.radix.darkAlpha.yellow.5` | rgba(254,187,0,0.211765) |  |
| `palette.radix.darkAlpha.yellow.6` | rgba(254,196,0,0.27451) |  |
| `palette.radix.darkAlpha.yellow.7` | rgba(253,203,34,0.360784) |  |
| `palette.radix.darkAlpha.yellow.8` | rgba(253,202,50,0.482353) |  |
| `palette.radix.darkAlpha.yellow.9` | #ffe629 |  |
| `palette.radix.darkAlpha.yellow.10` | #ffff57 |  |
| `palette.radix.darkAlpha.yellow.11` | rgba(254,233,73,0.960784) |  |
| `palette.radix.darkAlpha.yellow.12` | rgba(254,246,186,0.964706) |  |

### palette.neutral
| token | Value | Notes |
|---|---|---|
| `palette.neutral.white` | #ffffff |  |
| `palette.neutral.black` | #000000 |  |

### palette.brand
| token | Value | Notes |
|---|---|---|
| `palette.brand.blue` | #0090ff |  |

### palette.traffic
| token | Value | Notes |
|---|---|---|
| `palette.traffic.red` | #ff5f57 |  |
| `palette.traffic.yellow` | #febc2e |  |
| `palette.traffic.green` | #28c840 |  |

### palette.black
| token | Value | Notes |
|---|---|---|
| `palette.black.a035` | rgba(0,0,0,0.035) |  |
| `palette.black.a04` | rgba(0,0,0,0.04) |  |
| `palette.black.a05` | rgba(0,0,0,0.05) |  |
| `palette.black.a06` | rgba(0,0,0,0.06) |  |
| `palette.black.a07` | rgba(0,0,0,0.07) |  |
| `palette.black.a08` | rgba(0,0,0,0.08) |  |
| `palette.black.a09` | rgba(0,0,0,0.09) |  |
| `palette.black.a10` | rgba(0,0,0,0.1) |  |
| `palette.black.a12` | rgba(0,0,0,0.12) |  |
| `palette.black.a14` | rgba(0,0,0,0.14) |  |
| `palette.black.a15` | rgba(0,0,0,0.15) |  |
| `palette.black.a16` | rgba(0,0,0,0.16) |  |
| `palette.black.a18` | rgba(0,0,0,0.18) |  |
| `palette.black.a20` | rgba(0,0,0,0.2) |  |

### palette.white
| token | Value | Notes |
|---|---|---|
| `palette.white.a30` | rgba(255,255,255,0.3) |  |
| `palette.white.a42` | rgba(255,255,255,0.42) |  |
| `palette.white.a60` | rgba(255,255,255,0.6) |  |
| `palette.white.a70` | rgba(255,255,255,0.7) |  |
| `palette.white.a85` | rgba(255,255,255,0.85) |  |
| `palette.white.a90` | rgba(255,255,255,0.9) |  |
| `palette.white.a75` | rgba(255,255,255,0.75) | **derived** Existing white opacity specified by the design |

### palette.whiteA
| token | Value | Notes |
|---|---|---|
| `palette.whiteA.a06` | rgba(255,255,255,0.06) | **derived** Dark theme |
| `palette.whiteA.a08` | rgba(255,255,255,0.08) | **derived** Dark theme |
| `palette.whiteA.a10` | rgba(255,255,255,0.1) | **derived** Dark theme |
| `palette.whiteA.a12` | rgba(255,255,255,0.12) | **derived** Dark theme |
| `palette.whiteA.a14` | rgba(255,255,255,0.14) | **derived** Dark theme |
| `palette.whiteA.a16` | rgba(255,255,255,0.16) | **derived** Dark theme |
| `palette.whiteA.a20` | rgba(255,255,255,0.2) | **derived** Dark theme |

### palette.blackA
| token | Value | Notes |
|---|---|---|
| `palette.blackA.a25` | rgba(0,0,0,0.25) | **derived** Dark theme |
| `palette.blackA.a30` | rgba(0,0,0,0.3) | **derived** Dark theme |
| `palette.blackA.a35` | rgba(0,0,0,0.35) | **derived** Dark theme |
| `palette.blackA.a40` | rgba(0,0,0,0.4) | **derived** Dark theme |
| `palette.blackA.a45` | rgba(0,0,0,0.45) | **derived** Dark theme |
| `palette.blackA.a50` | rgba(0,0,0,0.5) | **derived** Dark theme |

### palette.blueOverlay
| token | Value | Notes |
|---|---|---|
| `palette.blueOverlay.a035` | rgba(0,144,255,0.0352941) |  |
| `palette.blueOverlay.a06` | rgba(0,144,255,0.0588235) |  |
| `palette.blueOverlay.a08` | rgba(0,144,255,0.0784314) |  |
| `palette.blueOverlay.a10` | rgba(0,144,255,0.101961) |  |
| `palette.blueOverlay.a13` | rgba(0,144,255,0.129412) |  |
| `palette.blueOverlay.a15` | rgba(0,144,255,0.14902) |  |
| `palette.blueOverlay.a16` | rgba(0,144,255,0.160784) |  |
| `palette.blueOverlay.a18` | rgba(0,144,255,0.180392) |  |
| `palette.blueOverlay.a24` | rgba(0,144,255,0.239216) |  |
| `palette.blueOverlay.a28` | rgba(0,144,255,0.278431) |  |
| `palette.blueOverlay.a35` | rgba(0,144,255,0.34902) |  |
| `palette.blueOverlay.a50` | rgba(0,144,255,0.501961) |  |

### palette.material
| token | Value | Notes |
|---|---|---|
| `palette.material.tooltipLight` | rgba(32,32,32,0.921569) |  |
| `palette.material.tooltipDark` | rgba(49,49,49,0.94902) |  |
| `palette.material.scrollbarLight` | rgba(32,32,32,0.321569) |  |
| `palette.material.scrollbarDark` | rgba(238,238,238,0.34902) |  |
| `palette.material.popupLight` | rgba(255,255,255,0.91) |  |
| `palette.material.popupDark` | rgba(42,42,42,0.901961) |  |

### palette.space
| token | Value | Notes |
|---|---|---|
| `palette.space.0` | 0px |  |
| `palette.space.1` | 1px |  |
| `palette.space.2` | 2px |  |
| `palette.space.3` | 3px |  |
| `palette.space.4` | 4px |  |
| `palette.space.5` | 5px |  |
| `palette.space.6` | 6px |  |
| `palette.space.7` | 7px |  |
| `palette.space.8` | 8px |  |
| `palette.space.9` | 9px |  |
| `palette.space.10` | 10px |  |
| `palette.space.12` | 12px |  |
| `palette.space.14` | 14px |  |
| `palette.space.15` | 15px |  |
| `palette.space.16` | 16px |  |
| `palette.space.18` | 18px |  |
| `palette.space.22` | 22px |  |
| `palette.space.24` | 24px |  |
| `palette.space.20` | 20px |  |

### palette.radius
| token | Value | Notes |
|---|---|---|
| `palette.radius.1` | 1px |  |
| `palette.radius.2` | 2px |  |
| `palette.radius.3` | 3px |  |
| `palette.radius.4` | 4px |  |
| `palette.radius.5` | 5px |  |
| `palette.radius.6` | 6px |  |
| `palette.radius.7` | 7px |  |
| `palette.radius.8` | 8px |  |
| `palette.radius.9` | 9px |  |
| `palette.radius.10` | 10px |  |
| `palette.radius.12` | 12px |  |
| `palette.radius.20` | 20px |  |

### palette.size
| token | Value | Notes |
|---|---|---|
| `palette.size.0_5` | 0.5px |  |
| `palette.size.1` | 1px |  |
| `palette.size.1_5` | 1.5px |  |
| `palette.size.1_75` | 1.75px |  |
| `palette.size.2` | 2px |  |
| `palette.size.3` | 3px |  |
| `palette.size.4` | 4px |  |
| `palette.size.5` | 5px |  |
| `palette.size.6` | 6px |  |
| `palette.size.7` | 7px |  |
| `palette.size.12` | 12px |  |
| `palette.size.14` | 14px |  |
| `palette.size.15` | 15px |  |
| `palette.size.16` | 16px |  |
| `palette.size.18` | 18px |  |
| `palette.size.22` | 22px |  |
| `palette.size.24` | 24px |  |
| `palette.size.26` | 26px |  |
| `palette.size.28` | 28px |  |
| `palette.size.30` | 30px |  |
| `palette.size.32` | 32px |  |
| `palette.size.34` | 34px |  |
| `palette.size.36` | 36px |  |
| `palette.size.40` | 40px |  |
| `palette.size.44` | 44px |  |
| `palette.size.48` | 48px |  |
| `palette.size.52` | 52px |  |
| `palette.size.56` | 56px |  |
| `palette.size.204` | 204px |  |
| `palette.size.236` | 236px |  |
| `palette.size.296` | 296px |  |
| `palette.size.10` | 10px |  |
| `palette.size.42` | 42px |  |
| `palette.size.50` | 50px |  |
| `palette.size.80` | 80px |  |
| `palette.size.90` | 90px |  |
| `palette.size.100` | 100px |  |
| `palette.size.120` | 120px |  |
| `palette.size.140` | 140px |  |
| `palette.size.160` | 160px |  |
| `palette.size.180` | 180px |  |
| `palette.size.240` | 240px |  |
| `palette.size.300` | 300px |  |
| `palette.size.320` | 320px |  |
| `palette.size.384` | 384px |  |
| `palette.size.420` | 420px |  |
| `palette.size.720` | 720px |  |

### palette.fontSize
| token | Value | Notes |
|---|---|---|
| `palette.fontSize.10_5` | 10.5px |  |
| `palette.fontSize.11` | 11px |  |
| `palette.fontSize.11_5` | 11.5px |  |
| `palette.fontSize.12` | 12px |  |
| `palette.fontSize.12_5` | 12.5px |  |
| `palette.fontSize.13` | 13px |  |
| `palette.fontSize.15` | 15px |  |

### palette.lineHeight
| token | Value | Notes |
|---|---|---|
| `palette.lineHeight.14` | 14px |  |
| `palette.lineHeight.15` | 15px |  |
| `palette.lineHeight.16` | 16px |  |
| `palette.lineHeight.17` | 17px |  |
| `palette.lineHeight.18` | 18px |  |

### palette.fontWeight
| token | Value | Notes |
|---|---|---|
| `palette.fontWeight.400` | 400 |  |
| `palette.fontWeight.500` | 500 |  |
| `palette.fontWeight.600` | 600 |  |

### palette.fontFamily
| token | Value | Notes |
|---|---|---|
| `palette.fontFamily.system` | -apple-system, SF Pro Text, PingFang SC, Inter, Noto Sans CJK SC, system-ui, sans-serif |  |
| `palette.fontFamily.mono` | JetBrains Mono, Menlo, monospace | UI hostnames/paths only, not terminal content |

### palette.letterSpacing
| token | Value | Notes |
|---|---|---|
| `palette.letterSpacing.neg0_2` | -0.2px |  |
| `palette.letterSpacing.zero` | 0px |  |
| `palette.letterSpacing.pos0_3` | 0.3px |  |

### palette.blur
| token | Value | Notes |
|---|---|---|
| `palette.blur.1` | 1px |  |
| `palette.blur.1_5` | 1.5px |  |
| `palette.blur.3` | 3px |  |
| `palette.blur.4` | 4px |  |
| `palette.blur.5` | 5px |  |
| `palette.blur.6` | 6px |  |
| `palette.blur.9` | 9px |  |
| `palette.blur.16` | 16px |  |
| `palette.blur.8` | 8px |  |

### palette.ratio
| token | Value | Notes |
|---|---|---|
| `palette.ratio.0` | 0 |  |
| `palette.ratio.0_09` | 0.09 |  |
| `palette.ratio.0_15` | 0.15 |  |
| `palette.ratio.0_18` | 0.18 |  |
| `palette.ratio.0_3` | 0.3 |  |
| `palette.ratio.0_35` | 0.35 |  |
| `palette.ratio.0_4` | 0.4 |  |
| `palette.ratio.0_45` | 0.45 |  |
| `palette.ratio.0_5` | 0.5 |  |
| `palette.ratio.0_55` | 0.55 |  |
| `palette.ratio.0_6` | 0.6 |  |
| `palette.ratio.0_7` | 0.7 |  |
| `palette.ratio.0_78` | 0.78 |  |
| `palette.ratio.0_8` | 0.8 |  |
| `palette.ratio.0_92` | 0.92 |  |
| `palette.ratio.1` | 1 |  |
| `palette.ratio.1_03` | 1.03 |  |
| `palette.ratio.1_5` | 1.5 |  |
| `palette.ratio.1_8` | 1.8 |  |
| `palette.ratio.0_9` | 0.9 |  |
| `palette.ratio.0_96` | 0.96 |  |

### palette.duration
| token | Value | Notes |
|---|---|---|
| `palette.duration.0` | 0ms |  |
| `palette.duration.120` | 120ms |  |
| `palette.duration.150` | 150ms |  |
| `palette.duration.160` | 160ms |  |
| `palette.duration.180` | 180ms |  |
| `palette.duration.220` | 220ms |  |
| `palette.duration.300` | 300ms |  |
| `palette.duration.320` | 320ms |  |
| `palette.duration.500` | 500ms |  |
| `palette.duration.600` | 600ms |  |
| `palette.duration.800` | 800ms |  |
| `palette.duration.3000` | 3000ms |  |

### palette.speed
| token | Value | Notes |
|---|---|---|
| `palette.speed.autoScroll` | 900 | px/s |
| `palette.speed.demoTransfer` | 1.30023e+07 | **derived** Demo transfer bytes/second, 12.4 MiB/s |

### palette.spring
| token | Value | Notes |
|---|---|---|
| `palette.spring.snappy` | stiffness 420 · damping 34 |  |
| `palette.spring.drop` | duration 320ms · bounce 0.15 |  |
| `palette.spring.smooth` | duration 300ms · bounce 0 |  |
| `palette.spring.content` | duration 350ms · bounce 0 |  |

### palette.easing
| token | Value | Notes |
|---|---|---|
| `palette.easing.easeOut` | cubic-bezier(0,0,0.58,1) |  |
| `palette.easing.standard` | cubic-bezier(0.25,0.1,0.25,1) | **derived** CSS ease |
| `palette.easing.inOut` | cubic-bezier(0.42,0,0.58,1) |  |

### palette.shadow
| token | Value | Notes |
|---|---|---|
| `palette.shadow.popover` | 0px 0px 0px 0.5px rgba(0,0,0,0.1), 0px 10px 28px 0px rgba(0,0,0,0.12), 0px 2px 6px 0px rgba(0,0,0,0.06), inset 0px 0.5px 0px 0px rgba(255,255,255,0.9) | Transfer overlay |
| `palette.shadow.popoverDark` | 0px 0px 0px 0.5px rgba(255,255,255,0.14), 0px 10px 28px 0px rgba(0,0,0,0.45), 0px 2px 6px 0px rgba(0,0,0,0.25) | **derived** Dark transfer overlay |

### Accent presets

Solid, hover, subtle and selected roles follow Radix steps 9, 10, 3 and 4 of each appearance (Dark Graphite uses steps 4 and 5 for subtle and selected over card surfaces).

| Preset | Scale | Solid | Hover | Pressed | Text on solid |
|---|---|---|---|---|---|
| `radix:blue` (Light) | blue | `palette.radix.light.blue.9` #0090ff | `palette.radix.light.blue.10` #0588f0 | `palette.radix.light.blue.11` #0d74ce | `palette.neutral.white` #ffffff |
| `radix:blue` (Dark) | blue | `palette.radix.dark.blue.9` #0090ff | `palette.radix.dark.blue.10` #3b9eff | `palette.radix.light.blue.11` #0d74ce | `palette.neutral.white` #ffffff |
| `radix:purple` (Light) | violet | `palette.radix.light.violet.9` #6e56cf | `palette.radix.light.violet.10` #654dc4 | `palette.radix.light.violet.11` #6550b9 | `palette.neutral.white` #ffffff |
| `radix:purple` (Dark) | violet | `palette.radix.dark.violet.9` #6e56cf | `palette.radix.dark.violet.10` #7d66d9 | `palette.radix.light.violet.11` #6550b9 | `palette.neutral.white` #ffffff |
| `radix:pink` (Light) | pink | `palette.radix.light.pink.9` #d6409f | `palette.radix.light.pink.10` #cf3897 | `palette.radix.light.pink.11` #c2298a | `palette.neutral.white` #ffffff |
| `radix:pink` (Dark) | pink | `palette.radix.dark.pink.9` #d6409f | `palette.radix.dark.pink.10` #de51a8 | `palette.radix.light.pink.11` #c2298a | `palette.neutral.white` #ffffff |
| `radix:red` (Light) | red | `palette.radix.light.red.9` #e5484d | `palette.radix.light.red.10` #dc3e42 | `palette.radix.light.red.11` #ce2c31 | `palette.neutral.white` #ffffff |
| `radix:red` (Dark) | red | `palette.radix.dark.red.9` #e5484d | `palette.radix.dark.red.10` #ec5d5e | `palette.radix.light.red.11` #ce2c31 | `palette.neutral.white` #ffffff |
| `radix:orange` (Light) | orange | `palette.radix.light.orange.9` #f76b15 | `palette.radix.light.orange.10` #ef5f00 | `palette.radix.light.orange.11` #cc4e00 | `palette.neutral.white` #ffffff |
| `radix:orange` (Dark) | orange | `palette.radix.dark.orange.9` #f76b15 | `palette.radix.dark.orange.10` #ff801f | `palette.radix.light.orange.11` #cc4e00 | `palette.neutral.white` #ffffff |
| `radix:yellow` (Light) | yellow | `palette.radix.light.yellow.9` #ffe629 | `palette.radix.light.yellow.10` #ffdc00 | `palette.radix.light.yellow.8` #d5ae39 | `palette.radix.light.gray.12` #202020 |
| `radix:yellow` (Dark) | yellow | `palette.radix.dark.yellow.9` #ffe629 | `palette.radix.dark.yellow.10` #ffff57 | `palette.radix.light.yellow.8` #d5ae39 | `palette.radix.light.gray.12` #202020 |
| `radix:green` (Light) | green | `palette.radix.light.green.9` #30a46c | `palette.radix.light.green.10` #2b9a66 | `palette.radix.light.green.11` #218358 | `palette.neutral.white` #ffffff |
| `radix:green` (Dark) | green | `palette.radix.dark.green.9` #30a46c | `palette.radix.dark.green.10` #33b074 | `palette.radix.light.green.11` #218358 | `palette.neutral.white` #ffffff |
| `radix:graphite` (Light) | gray | `palette.radix.light.gray.9` #8d8d8d | `palette.radix.light.gray.10` #838383 | `palette.radix.light.gray.11` #646464 | `palette.neutral.white` #ffffff |
| `radix:graphite` (Dark) | gray | `palette.radix.dark.gray.9` #6e6e6e | `palette.radix.dark.gray.10` #7b7b7b | `palette.radix.dark.gray.8` #606060 | `palette.neutral.white` #ffffff |

## 7. Semantic (Light / Dark)

### color
| token | Light | Dark (derived) | Purpose |
|---|---|---|---|
| `color.bg.window` | #e8e8e8 | #111111 | Window background: title bar, rail, gaps between cards |
| `color.surface.card` | #ffffff | #222222 | Content cards, sidebar, FTP panes |
| `color.surface.terminal` | #fcfcfc | #191919 | Terminal card container background, excluding terminal text colors |
| `color.surface.raised` | #ffffff | #2a2a2a | Raised surfaces: menus, dragged cards, and previews |
| `color.surface.sunken` | #f0f0f0 | #191919 | Background for search boxes and inset panels |
| `color.surface.input` | #ffffff | #191919 | Background for form inputs and selection controls |
| `color.surface.field` | #f9f9f9 | #2a2a2a | Breadcrumb path field |
| `color.surface.zebra` | #f9f9f9 | #2a2a2a | Alternating list rows |
| `color.surface.settingsGroup` | #f9f9f9 | #2a2a2a | Settings group background |
| `color.surface.control` | #f0f0f0 | #2a2a2a | Neutral control background: icon buttons, badges, and queue icons |
| `color.surface.controlStrong` | #e8e8e8 | #313131 | Inline sidebar More button |
| `color.surface.segmentTrack` | #f0f0f0 | #191919 | Segmented control track |
| `color.surface.segmentSelected` | #ffffff | #3a3a3a | Selected segment background |
| `color.surface.keycap` | #ffffff | #2a2a2a | Keycap background |
| `color.surface.liftStack` | #f9f9f9 | #313131 |  |
| `color.state.hover` | #f9f9f9 | #2a2a2a | Row hover |
| `color.state.selected` | #f0f0f0 | #313131 | Selected sidebar row |
| `color.state.rowHover` | #f0f0f0 | #2a2a2a | Hovered list row |
| `color.state.rowSelected` | #e8e8e8 | #313131 | Selected row in an unfocused pane |
| `color.state.pressed` | #e8e8e8 | #3a3a3a | **derived** Pressed state, absent from design |
| `color.state.onWindow` | #d9d9d9 | #2a2a2a | Active title bar toggles on the window background |
| `color.state.railSelected` | rgba(0,0,0,0.121569) | rgba(255,255,255,0.133333) | Selected main navigation background |
| `color.state.selectedAccent` | #d5efff | #003362 | Selected row in the focused pane and focused catalog item |
| `color.state.tabHover` | rgba(255,255,255,0.42) | rgba(255,255,255,0.1) |  |
| `color.state.railHover` | rgba(0,0,0,0.0588235) | rgba(255,255,255,0.0705882) |  |
| `color.state.railPressed` | rgba(0,0,0,0.121569) | rgba(255,255,255,0.133333) |  |
| `color.border.card` | rgba(0,0,0,0.0588235) | rgba(255,255,255,0.0705882) | 0.5px outer card border |
| `color.border.terminal` | rgba(0,0,0,0.0901961) | rgba(255,255,255,0.105882) | 0.5px inner terminal/pane border |
| `color.border.subtle` | #f0f0f0 | #313131 | Inner dividers: sidebar footer, status bars, progress tracks |
| `color.border.divider` | #f0f0f0 | #2a2a2a | Header and table-header bottom lines |
| `color.border.tab` | #e8e8e8 | #313131 | Legacy tab line / FTP pane border |
| `color.border.control` | #e0e0e0 | #3a3a3a | Button borders and vertical status separators |
| `color.border.field` | #d9d9d9 | #3a3a3a | Input and dropdown outline |
| `color.border.fieldHover` | #cecece | #484848 | Input and dropdown outline on hover |
| `color.border.settingsRow` | #f0f0f0 | #313131 | Divider within a settings group |
| `color.border.check` | #8d8d8d | #606060 | Unchecked control outline |
| `color.border.keycap` | #e0e0e0 | #3a3a3a | Keycap border |
| `color.border.separatorWindow` | #cecece | #3a3a3a | Title-bar button-group divider |
| `color.border.onGlass` | rgba(0,0,0,0.0901961) | rgba(255,255,255,0.105882) | Vertical glass-bar divider |
| `color.border.raised` | rgba(0,0,0,0.0901961) | rgba(255,255,255,0.105882) | 0.5px raised-surface border |
| `color.border.hairlineStrong` | rgba(0,0,0,0.121569) | rgba(255,255,255,0.133333) | Dragged-card border |
| `color.border.controlHover` | #cecece | #484848 | Secondary control outline on hover |
| `color.text.primary` | #202020 | #eeeeee |  |
| `color.text.secondary` | #646464 | #b4b4b4 | Secondary text, host subtitles, status bars |
| `color.text.tertiary` | #646464 | #b4b4b4 | Close ×, keycaps, captions |
| `color.text.quaternary` | #838383 | #7b7b7b | Group counter |
| `color.text.muted` | #646464 | #b4b4b4 | Unselected tabs, rail icons, button icons |
| `color.text.strong` | #202020 | #eeeeee | Secondary button text |
| `color.text.action` | #202020 | #eeeeee | Title-bar action button |
| `color.text.neutralBadge` | #646464 | #b4b4b4 | Neutral badge text |
| `color.text.disabled` | #bbbbbb | #606060 | Unfocused pane host |
| `color.text.placeholder` | #8d8d8d | #6e6e6e | Breadcrumb separator |
| `color.text.onAccent` | #ffffff | ＝ |  |
| `color.text.accent` | #0d74ce | #70b8ff | Blue text: badges, notices, highlighted groups |
| `color.text.accentStrong` | #0d74ce | #70b8ff | Strong accent text |
| `color.text.selectedAccent` | #0d74ce | #70b8ff | Selected row text in the focused pane |
| `color.icon.default` | #646464 | #b4b4b4 |  |
| `color.icon.subtle` | #838383 | #7b7b7b |  |
| `color.icon.faint` | #8d8d8d | #6e6e6e |  |
| `color.icon.folder` | #0090ff | #70b8ff |  |
| `color.icon.folderFill` | #d5efff | #003362 |  |
| `color.focus.ring` | #0588f0 | #0090ff | Keyboard and pane focus outline |
| `color.accent.default` | #0090ff | ＝ | Radix Blue step 9, the unmodified accent |
| `color.accent.solid` | #0090ff | ＝ | Solid accent background for controls |
| `color.accent.hover` | #0588f0 | #3b9eff |  |
| `color.accent.pressed` | #0d74ce | ＝ |  |
| `color.accent.indicator` | #0090ff | ＝ | Accent icons and control marks |
| `color.accent.onIndicator` | #ffffff | ＝ |  |
| `color.accent.subtle` | #e6f4fe | #0d2847 | Light blue background: upload, running, notices |
| `color.accent.tint035` | rgba(0,144,255,0.0352941) | ＝ | Drop-area background |
| `color.accent.tint06` | rgba(0,144,255,0.0588235) | ＝ | Accepting drop placeholder background |
| `color.accent.tint08` | rgba(0,144,255,0.0784314) | ＝ | Group drop highlight |
| `color.accent.tint10` | rgba(0,144,255,0.101961) | rgba(0,144,255,0.180392) | New-output badge / flash |
| `color.accent.tint13` | rgba(0,144,255,0.129412) | ＝ | Auto-scroll zone gradient |
| `color.accent.tint15` | rgba(0,144,255,0.14902) | ＝ | Progress track during auto-expansion |
| `color.accent.tint16` | rgba(0,144,255,0.160784) | rgba(0,144,255,0.239216) | Focus glow |
| `color.accent.tint18` | rgba(0,144,255,0.180392) | ＝ | Flash inner border |
| `color.accent.tint28` | rgba(0,144,255,0.278431) | ＝ | Placeholder inner border |
| `color.accent.tint35` | rgba(0,144,255,0.34902) | ＝ | Annotation border |
| `color.accent.tint50` | rgba(0,144,255,0.501961) | ＝ | Auto-scroll zone edge |
| `color.success.default` | #30a46c | ＝ | Online dots and completed progress |
| `color.success.text` | #218358 | #3dd68c |  |
| `color.success.subtle` | #e6f6eb | #132d21 |  |
| `color.success.halo` | rgba(0,168,56,0.160784) | rgba(17,255,153,0.176471) | 3px online-dot halo |
| `color.success.onGlass` | rgba(0,168,56,0.160784) | rgba(17,255,153,0.176471) |  |
| `color.warning.default` | #ffc53d | ＝ | Connecting |
| `color.warning.text` | #ab6400 | #ffca16 | Connecting text / bell |
| `color.warning.textStrong` | #ab6400 | #ffca16 |  |
| `color.warning.subtle` | #fff7c2 | #302008 |  |
| `color.warning.tint14` | rgba(255,222,0,0.239216) | rgba(252,130,0,0.196078) | Bell badge background |
| `color.warning.halo` | rgba(255,222,0,0.239216) | rgba(252,130,0,0.196078) |  |
| `color.status.offline` | #bbbbbb | #606060 | Offline dot |
| `color.status.paused` | #bbbbbb | #606060 | Paused progress |
| `color.status.scrollbar` | rgba(32,32,32,0.321569) | rgba(238,238,238,0.34902) |  |
| `color.status.dividerHandle` | #bbbbbb | #606060 |  |
| `color.status.danger` | #ce2c31 | #ff9592 |  |
| `color.fill.quiet` | rgba(0,0,0,0.0588235) | rgba(255,255,255,0.0705882) | ⌘N chip and badges on glass |
| `color.fill.quieter` | rgba(0,0,0,0.0235294) | rgba(255,255,255,0.0352941) | Breadcrumbs on glass |
| `color.fill.placeholder` | rgba(0,0,0,0.0235294) | rgba(255,255,255,0.0352941) | Drag placeholder |
| `color.fill.placeholderEdge` | rgba(0,0,0,0.0588235) | rgba(255,255,255,0.0705882) |  |
| `color.fill.strong` | #202020 | #eeeeee | Neutral progress fill |
| `color.fill.shimmer` | #f9f9f9 | #2a2a2a | Skeleton shimmer highlight |
| `color.fill.quietHover` | rgba(0,0,0,0.0901961) | rgba(255,255,255,0.105882) | Transfer capsule hover |
| `color.fill.skeleton` | #e8e8e8 | #484848 |  |
| `color.traffic.close` | #ff5f57 | ＝ |  |
| `color.traffic.minimize` | #febc2e | ＝ |  |
| `color.traffic.zoom` | #28c840 | ＝ |  |
| `color.traffic.edge` | rgba(0,0,0,0.15) | rgba(0,0,0,0.25) |  |
| `color.tooltip.bg` | rgba(32,32,32,0.921569) | rgba(49,49,49,0.94902) |  |
| `color.tooltip.text` | #ffffff | ＝ |  |
| `color.tooltip.kbd` | rgba(255,255,255,0.7) | ＝ |  |
| `color.glass.titleTab` | rgba(255,255,255,0.85) | rgba(255,255,255,0.12) | Selected title-bar tab |
| `color.glass.float` | rgba(255,255,255,0.7) | rgba(255,255,255,0.1) | Floating scroll-to-bottom capsule |
| `color.glass.bar` | rgba(255,255,255,0.42) | rgba(255,255,255,0.08) | v4 glass bar without fade |
| `color.glass.highlight` | rgba(255,255,255,0.9) | rgba(255,255,255,0.1) | Glass top inner highlight |
| `color.glass.searchBg` | rgba(0,0,0,0.0588235) | rgba(255,255,255,0.0705882) | Sunken search-field background on native glass |
| `color.glass.rowHover` | rgba(0,0,0,0.0588235) | rgba(255,255,255,0.0705882) | Hovered row background on native glass |
| `color.glass.rowActive` | rgba(0,0,0,0.0901961) | rgba(255,255,255,0.133333) | Focused catalog-row background on native glass |
| `color.glass.inset` | rgba(0,0,0,0.035) | rgba(255,255,255,0.0352941) | Nested group and inset-panel background inside frosted cards |
| `color.glass.zebra` | rgba(0,0,0,0.0235294) | rgba(255,255,255,0.0352941) | Alternating list-row tint inside frosted cards |
| `color.glass.selectedTile` | rgba(255,255,255,0.75) | rgba(255,255,255,0.12) | Icon-tile fill inside a selected row on native glass |
| `color.glass.sidebarBackdrop` | #e8e8e8 | #191919 | Nominal backdrop color for contrast checks on transparent sidebars |
| `color.glass.popupBg` | rgba(255,255,255,0.91) | rgba(42,42,42,0.901961) | Frosted glass background for menus and popovers |
| `color.glass.dangerHover` | rgba(255,0,8,0.141176) | rgba(255,23,63,0.176471) | Danger item hover background on frosted glass menus |
| `color.glass.dangerText` | #641723 | #ff9592 | Danger item text color on frosted glass popups |
| `color.danger.default` | #e5484d | ＝ | Failure dots and icons |
| `color.danger.text` | #ce2c31 | #ff9592 | Failure text |
| `color.danger.onTitleTab` | #ce2c31 | #ffd1d9 | Error label on a selected title bar tab |
| `color.danger.subtle` | #feebec | #3b1219 | Failure icon and badge backgrounds |
| `color.danger.solid` | #e5484d | ＝ |  |
| `color.danger.hover` | #dc3e42 | #ec5d5e |  |
| `color.danger.pressed` | #ce2c31 | ＝ |  |
| `color.danger.onSolid` | #ffffff | ＝ |  |
| `color.danger.tint14` | rgba(255,0,8,0.141176) | rgba(254,10,59,0.266667) | Input-error outer glow |
| `color.protocol.sftpBg` | #e6f4fe | #0d2847 | SFTP icon tile background |
| `color.protocol.sftpGlyph` | #0d74ce | #70b8ff | SFTP glyph |
| `color.protocol.ftpBg` | #f0f0f0 | #2a2a2a | FTP icon tile background |
| `color.protocol.ftpGlyph` | #646464 | #b4b4b4 | FTP glyph |
| `color.overlay.backdrop` | rgba(0,0,0,0.4) | ＝ | Dialog backdrop |
| `color.accentChoices.blue` | #0090ff | ＝ |  |
| `color.accentChoices.purple` | #6e56cf | ＝ |  |
| `color.accentChoices.pink` | #d6409f | ＝ |  |
| `color.accentChoices.red` | #e5484d | ＝ |  |
| `color.accentChoices.orange` | #f76b15 | ＝ |  |
| `color.accentChoices.yellow` | #ffe629 | ＝ |  |
| `color.accentChoices.green` | #30a46c | ＝ |  |
| `color.accentChoices.graphite` | #8d8d8d | ＝ |  |
| `color.scrim` | rgba(0,0,0,0.18) | rgba(0,0,0,0.45) | Session dialog backdrop, including title bar |
| `color.switch.knobOff` | #ffffff | ＝ |  |
| `color.keycap.inkBg` | rgba(255,255,255,0.16) | ＝ |  |
| `color.keycap.inkText` | rgba(255,255,255,0.75) | rgba(255,255,255,0.85) |  |
| `color.keycap.accentBg` | rgba(0,0,0,0.2) | ＝ |  |
| `color.keycap.dangerBg` | rgba(0,0,0,0.2) | ＝ |  |
| `color.toast.action` | #70b8ff | #c2e6ff |  |
| `color.toast.ok` | #3dd68c | ＝ |  |
| `color.toast.error` | #ff9592 | ＝ |  |
| `color.toast.warning` | #ffca16 | ＝ |  |

### radius
| token | Light | Dark (derived) | Purpose |
|---|---|---|---|
| `radius.window` | 12px | ＝ |  |
| `radius.card` | 10px | ＝ |  |
| `radius.pane` | 10px | ＝ |  |
| `radius.lift` | 9px | ＝ |  |
| `radius.railButton` | 8px | ＝ |  |
| `radius.dropZone` | 8px | ＝ |  |
| `radius.control` | 7px | ＝ |  |
| `radius.controlSm` | 6px | ＝ |  |
| `radius.chip` | 5px | ＝ |  |
| `radius.keycap` | 4px | ＝ |  |
| `radius.bar` | 3px | ＝ |  |
| `radius.pill` | 20px | ＝ |  |
| `radius.badge` | 9px | ＝ |  |
| `radius.hair` | 2px | ＝ |  |
| `radius.tabTop` | 8px | ＝ |  |
| `radius.popover` | 12px | ＝ |  |

### space
| token | Light | Dark (derived) | Purpose |
|---|---|---|---|
| `space.0` | 0px | ＝ |  |
| `space.1` | 1px | ＝ |  |
| `space.2` | 2px | ＝ |  |
| `space.3` | 3px | ＝ |  |
| `space.4` | 4px | ＝ |  |
| `space.5` | 5px | ＝ |  |
| `space.6` | 6px | ＝ |  |
| `space.7` | 7px | ＝ |  |
| `space.8` | 8px | ＝ |  |
| `space.9` | 9px | ＝ |  |
| `space.10` | 10px | ＝ |  |
| `space.12` | 12px | ＝ |  |
| `space.14` | 14px | ＝ |  |
| `space.15` | 15px | ＝ |  |
| `space.16` | 16px | ＝ |  |
| `space.18` | 18px | ＝ |  |
| `space.22` | 22px | ＝ |  |
| `space.24` | 24px | ＝ |  |
| `space.20` | 20px | ＝ |  |

### size
| token | Light | Dark (derived) | Purpose |
|---|---|---|---|
| `size.hairline` | 0.5px | ＝ | 0.5px border |
| `size.divider` | 1px | ＝ |  |
| `size.focusRing` | 1.5px | ＝ | Focus-ring / dashed drop-frame width |
| `size.focusHalo` | 5px | ＝ | Focus glow spread |
| `size.dot` | 7px | ＝ |  |
| `size.dotSm` | 6px | ＝ |  |
| `size.dotHalo` | 3px | ＝ |  |
| `size.trafficLight` | 12px | ＝ |  |
| `size.icon` | 16px | ＝ |  |
| `size.iconMd` | 15px | ＝ |  |
| `size.iconSm` | 14px | ＝ |  |
| `size.iconStroke` | 1.75px | ＝ | Lucide-style stroke width |
| `size.controlXs` | 22px | ＝ |  |
| `size.controlSm` | 24px | ＝ |  |
| `size.controlMd` | 26px | ＝ |  |
| `size.control` | 28px | ＝ |  |
| `size.controlLg` | 30px | ＝ |  |
| `size.railButton` | 34px | ＝ |  |
| `size.titlebar` | 44px | ＝ |  |
| `size.rail` | 52px | ＝ |  |
| `size.sider` | 236px | ＝ |  |
| `size.titleLeft` | 296px | ＝ | Left title area: traffic lights/sidebar toggle, aligned to rail/sidebar |
| `size.paneHeader` | 36px | ＝ |  |
| `size.statusBar` | 34px | ＝ |  |
| `size.paneStatusBar` | 32px | ＝ |  |
| `size.listRow` | 30px | ＝ |  |
| `size.fileHeader` | 40px | ＝ |  |
| `size.queueRow` | 56px | ＝ |  |
| `size.groupRow` | 30px | ＝ |  |
| `size.osLogo` | 26px | ＝ |  |
| `size.osGlyph` | 15px | ＝ |  |
| `size.progress` | 5px | ＝ |  |
| `size.progressThin` | 2px | ＝ |  |
| `size.dropLine` | 2px | ＝ | **derived** Insertion line (ListState.Reorder) |
| `size.fadeExtent` | 24px | ＝ | Glass-bar fade extending into content |
| `size.fadeExtentPane` | 22px | ＝ | Fade length inside split panes |
| `size.statsPanel` | 204px | ＝ | Monitoring sidebar in split view |
| `size.autoScrollZone` | 48px | ＝ |  |
| `size.separatorShort` | 12px | ＝ |  |
| `size.separatorTall` | 16px | ＝ |  |
| `size.separatorStatus` | 18px | ＝ |  |
| `size.windowWidth` | 1180px | ＝ |  |
| `size.windowHeight` | 780px | ＝ |  |
| `size.windowMinWidth` | 1000px | ＝ |  |
| `size.windowMinHeight` | 640px | ＝ |  |
| `size.trafficLightY` | 17px | ＝ |  |
| `size.siderMinWidth` | 236px | ＝ |  |
| `size.siderMaxWidth` | 320px | ＝ |  |
| `size.paneMinWidth` | 280px | ＝ |  |
| `size.paneMinHeight` | 160px | ＝ |  |
| `size.dragPreviewWidth` | 220px | ＝ |  |
| `size.dragPreviewHeight` | 140px | ＝ |  |
| `size.tabDetachDistance` | 8px | ＝ |  |
| `size.dragGrabX` | 30px | ＝ |  |
| `size.dragGrabY` | 18px | ＝ |  |
| `size.paneEnterOffset` | 12px | ＝ |  |
| `size.dividerHandleWidth` | 3px | ＝ |  |
| `size.dividerHandleHeight` | 28px | ＝ |  |
| `size.dividerKeyboardStep` | 8px | ＝ |  |
| `size.previewInset` | 4px | ＝ |  |
| `size.paneActionRevealPadding` | 40px | ＝ |  |
| `size.hostDialogWidth` | 340px | ＝ |  |
| `size.groupDialogWidth` | 320px | ＝ |  |
| `size.portFieldWidth` | 90px | ＝ |  |
| `size.dialogTitleSize` | 18px | ＝ |  |
| `size.tabContentHeight` | 20px | ＝ |  |
| `size.tabStripHeight` | 36px | ＝ |  |
| `size.tabDragHandleInset` | 30px | ＝ |  |
| `size.tabTitleOffset` | -1.5px | ＝ |  |
| `size.tabCountOffset` | -0.5px | ＝ |  |
| `size.scrollbarMinThumb` | 24px | ＝ |  |
| `size.scrollbarRevealZone` | 24px | ＝ |  |
| `size.terminalContentBottom` | 50px | ＝ |  |
| `size.emptyPaneTitleSize` | 15px | ＝ |  |
| `size.statsHeaderHeight` | 44px | ＝ |  |
| `size.statsChartHeight` | 44px | ＝ | CPU trend chart |
| `size.statsChartStroke` | 1.3px | ＝ |  |
| `size.statsSectionGap` | 18px | ＝ |  |
| `size.paneMetricsMinWidth` | 380px | ＝ | Minimum pane width for CPU and memory in the pane footer |
| `size.paneMetricsNetMinWidth` | 560px | ＝ | Minimum pane width for network rates in the pane footer |
| `size.agentRing` | 2px | ＝ | Gradient outline width of an AI session pane |
| `size.statsNetChartHeight` | 20px | ＝ | Upload/download mini trends |
| `size.statsValueLarge` | 28px | ＝ | Main CPU value |
| `size.statsSkeletonLine` | 10px | ＝ | Top-process skeleton bars |
| `size.emptyPaneIcon` | 32px | ＝ |  |
| `size.bellIcon` | 13px | ＝ |  |
| `size.catalogRowHeight` | 40px | ＝ |  |
| `size.paneMinLocal` | 320px | ＝ |  |
| `size.paneMinRemote` | 420px | ＝ |  |
| `size.popover` | 384px | ＝ |  |
| `size.trayPanel` | 300px | ＝ | **derived** Menu bar panel width |
| `size.traySessionListMaxHeight` | 180px | ＝ | **derived** Maximum height of each session list in the menu bar panel |
| `size.capsuleBarWidth` | 32px | ＝ |  |
| `size.capsuleBarHeight` | 3px | ＝ |  |
| `size.dockHeader` | 42px | ＝ |  |
| `size.dockRow` | 50px | ＝ |  |
| `size.tabSpinner` | 10px | ＝ |  |
| `size.fileToolbar` | 44px | ＝ |  |
| `size.fileCompactWidth` | 720px | ＝ |  |
| `size.fileSearchWidth` | 160px | ＝ |  |
| `size.fileSizeWidth` | 80px | ＝ |  |
| `size.fileDateWidth` | 140px | ＝ |  |
| `size.filePermissionsWidth` | 100px | ＝ |  |
| `size.fileOwnerWidth` | 90px | ＝ |  |
| `size.fileGridCellWidth` | 120px | ＝ |  |
| `size.fileGridCellHeight` | 100px | ＝ |  |
| `size.transferProgressWidth` | 180px | ＝ |  |
| `size.transferSpeedWidth` | 120px | ＝ |  |
| `size.transferNameMinWidth` | 120px | ＝ |  |
| `size.transferStatusWidth` | 80px | ＝ | **derived** Fixed transfer-status column width |
| `size.splitGripHeight` | 32px | ＝ |  |
| `size.transferPopoverHeader` | 32px | ＝ |  |
| `size.fileNameMinWidth` | 100px | ＝ |  |
| `size.fileGridIconSize` | 32px | ＝ |  |
| `size.transferDockMaxRows` | 5 | ＝ |  |
| `size.transferPopoverMaxRows` | 6 | ＝ |  |
| `size.transferConcurrency` | 3 | ＝ |  |
| `size.tooltipMaxWidth` | 320px | ＝ | Maximum tooltip width |
| `size.previewLineHeight` | 6px | ＝ |  |
| `size.previewLineLong` | 0.78 | ＝ |  |
| `size.previewLineMedium` | 0.6 | ＝ |  |
| `size.previewLineShort` | 0.45 | ＝ |  |
| `size.modal` | 560px | ＝ |  |
| `size.formLabel` | 72px | ＝ |  |
| `size.settingsContent` | 720px | ＝ |  |
| `size.modalTopRatio` | 0.12 | ＝ |  |
| `size.modalTopMin` | 72px | ＝ |  |
| `size.modalIconTile` | 32px | ＝ |  |
| `size.inputMonoSize` | 12px | ＝ |  |
| `size.formErrorIcon` | 12px | ＝ |  |
| `size.testSpinner` | 13px | ＝ |  |
| `size.collapseChevron` | 12px | ＝ |  |
| `size.collapseChevronStroke` | 2.25px | ＝ |  |
| `size.collapseChevronRotate` | 90px | ＝ |  |
| `size.switchWidth` | 32px | ＝ |  |
| `size.switchHeight` | 19px | ＝ |  |
| `size.switchKnob` | 15px | ＝ |  |
| `size.settingsHeaderPaddingX` | 32px | ＝ |  |
| `size.settingsRowHeight` | 48px | ＝ |  |
| `size.settingsFadeHeight` | 40px | ＝ |  |
| `size.schemePreviewHeight` | 66px | ＝ |  |
| `size.schemePreviewFont` | 10px | ＝ |  |
| `size.schemePreviewLineHeight` | 16px | ＝ |  |
| `size.schemeBadgeIcon` | 10px | ＝ |  |
| `size.themeAspect` | 1.6 | ＝ |  |
| `size.themeRadio` | 14px | ＝ |  |
| `size.themeRadioRing` | 4.5px | ＝ |  |
| `size.accentSwatch` | 20px | ＝ |  |
| `size.accentRing` | 1.5px | ＝ |  |
| `size.accentRingGap` | 2px | ＝ |  |
| `size.credentialModal` | 420px | ＝ |  |
| `size.settingsSelect` | 220px | ＝ |  |
| `size.settingsNumber` | 64px | ＝ |  |
| `size.settingsShortcut` | 176px | ＝ |  |
| `size.keycap` | 18px | ＝ |  |
| `size.buttonLarge` | 32px | ＝ |  |
| `size.badgeSmall` | 18px | ＝ |  |
| `size.badgeMedium` | 20px | ＝ |  |
| `size.check` | 14px | ＝ |  |
| `size.radioDot` | 4.5px | ＝ |  |
| `size.panelHeader` | 46px | ＝ |  |
| `size.toast` | 340px | ＝ |  |
| `size.emptyMaxWidth` | 220px | ＝ |  |
| `size.keyValueRow` | 22px | ＝ |  |
| `size.sparklineHeight` | 34px | ＝ |  |
| `size.sparklineStroke` | 1.5px | ＝ |  |
| `size.meterHeight` | 4px | ＝ |  |
| `size.iconXs` | 12px | ＝ |  |
| `size.segmentedItem` | 24px | ＝ |  |
| `size.latencyWarn` | 150 | ＝ |  |
| `size.latencyBad` | 400 | ＝ |  |
| `size.tableNameMinWidth` | 160px | ＝ |  |
| `size.sparklineDotRadius` | 2.5px | ＝ | Trend endpoint |
| `size.sparklineHaloRadius` | 5px | ＝ | Trend endpoint halo |
| `size.meterWarnRatio` | 0.7 | ＝ |  |
| `size.meterCriticalRatio` | 0.9 | ＝ |  |
| `size.mcpTableMinWidth` | 1024px | ＝ |  |
| `size.mcpNameColumn` | 210px | ＝ |  |
| `size.mcpBadgeColumn` | 86px | ＝ |  |
| `size.mcpScopeColumn` | 130px | ＝ |  |
| `size.mcpTimeColumn` | 150px | ＝ |  |
| `size.mcpKeysColumn` | 115px | ＝ |  |
| `size.mcpAuditTimeColumn` | 72px | ＝ |  |
| `size.mcpAuditKeyColumn` | 148px | ＝ |  |
| `size.mcpAuditConnectionColumn` | 120px | ＝ |  |
| `size.mcpAuditActionColumn` | 96px | ＝ |  |
| `size.mcpAuditStatusColumn` | 104px | ＝ |  |
| `size.mcpAuditDurationColumn` | 56px | ＝ |  |
| `size.mcpPolicyModal` | 720px | ＝ |  |
| `size.mcpKeyModal` | 680px | ＝ |  |
| `size.mcpDialog` | 440px | ＝ |  |
| `size.mcpDrawerMinWidth` | 340px | ＝ |  |
| `size.mcpDrawerWidth` | 500px | ＝ |  |
| `size.mcpMainMinWidth` | 360px | ＝ |  |
| `size.mcpRuleModeWidth` | 120px | ＝ | Command-rule match-mode selector |
| `size.mcpPermissionColumn` | 76px | ＝ | Connection-grant capability column |

### font
| token | Light | Dark (derived) | Purpose |
|---|---|---|---|
| `font.family.ui` | -apple-system, SF Pro Text, PingFang SC, Inter, Noto Sans CJK SC, system-ui, sans-serif | ＝ |  |
| `font.family.mono` | JetBrains Mono, Menlo, monospace | ＝ |  |
| `font.size.caption2` | 10.5px | ＝ | ⌘N chip and count capsules |
| `font.size.caption` | 11px | ＝ | Keycaps, status badges, counters |
| `font.size.footnote` | 11.5px | ＝ | Group headers, subtitles, status bars |
| `font.size.small` | 12px | ＝ | Sidebar footer and secondary host information |
| `font.size.body` | 12.5px | ＝ | Tabs, buttons, lists |
| `font.size.bodyLg` | 13px | ＝ | Hostnames and headings |
| `font.size.title` | 15px | ＝ | Large heading from the sidebar-drag design |
| `font.weight.regular` | 400 | ＝ |  |
| `font.weight.medium` | 500 | ＝ |  |
| `font.weight.semibold` | 600 | ＝ |  |
| `font.weight.emptyPaneTitle` | 550 | ＝ |  |
| `font.lineHeight.tight` | 14px | ＝ |  |
| `font.lineHeight.sub` | 15px | ＝ |  |
| `font.lineHeight.body` | 16px | ＝ |  |
| `font.lineHeight.name` | 17px | ＝ |  |
| `font.lineHeight.keycap` | 12px | ＝ |  |
| `font.lineHeight.input` | 18px | ＝ | Align empty-input and Chinese-placeholder line heights across font fallback |
| `font.tracking.mono` | -0.2px | ＝ |  |
| `font.tracking.normal` | 0px | ＝ |  |
| `font.tracking.caps` | 0.3px | ＝ |  |
| `font.tracking.inputMono` | -0.1px | ＝ |  |

### shadow
| token | Light | Dark (derived) | Purpose |
|---|---|---|---|
| `shadow.window` | 0px 0px 0px 0.5px rgba(0,0,0,0.18), 0px 24px 60px 0px rgba(0,0,0,0.18), 0px 4px 14px 0px rgba(0,0,0,0.08) | 0px 0px 0px 0.5px rgba(255,255,255,0.14), 0px 24px 60px 0px rgba(0,0,0,0.5), 0px 4px 14px 0px rgba(0,0,0,0.3) |  |
| `shadow.card` | 0px 0px 0px 0.5px rgba(0,0,0,0.06) | 0px 0px 0px 0.5px rgba(255,255,255,0.08) | Outer card border |
| `shadow.paneOutline` | inset 0px 0px 0px 0.5px rgba(0,0,0,0.08) | inset 0px 0px 0px 0.5px rgba(255,255,255,0.1) | Pane inner border drawn after clipping |
| `shadow.titleTab` | 0px 0px 0px 0.5px rgba(0,0,0,0.07), 0px 1px 2px 0px rgba(0,0,0,0.05) | 0px 0px 0px 0.5px rgba(255,255,255,0.1), 0px 1px 2px 0px rgba(0,0,0,0.3) |  |
| `shadow.segment` | 0px 1px 2px 0px rgba(0,0,0,0.08) | ＝ |  |
| `shadow.float` | 0px 0px 0px 0.5px rgba(0,0,0,0.1), 0px 4px 12px 0px rgba(0,0,0,0.08) | 0px 0px 0px 0.5px rgba(255,255,255,0.14), 0px 4px 12px 0px rgba(0,0,0,0.3) | Floating capsule |
| `shadow.tooltip` | 0px 4px 12px 0px rgba(0,0,0,0.18) | 0px 4px 12px 0px rgba(0,0,0,0.4) |  |
| `shadow.ghost` | 0px 8px 24px 0px rgba(0,0,0,0.12), 0px 0px 0px 0.5px rgba(0,0,0,0.08) | 0px 8px 24px 0px rgba(0,0,0,0.45), 0px 0px 0px 0.5px rgba(255,255,255,0.12) | FTP drag ghost |
| `shadow.floatButton` | 0px 2px 8px 0px rgba(0,0,0,0.1), 0px 0px 0px 0.5px rgba(0,0,0,0.08) | ＝ | FTP transfer button between panes |
| `shadow.lift` | 0px 0px 0px 0.5px rgba(0,0,0,0.1), 0px 10px 28px 0px rgba(0,0,0,0.16), 0px 2px 6px 0px rgba(0,0,0,0.08) | 0px 0px 0px 0.5px rgba(255,255,255,0.14), 0px 10px 28px 0px rgba(0,0,0,0.45), 0px 2px 6px 0px rgba(0,0,0,0.25) | Dragged card |
| `shadow.liftStack` | 0px 0px 0px 0.5px rgba(0,0,0,0.08), 0px 4px 10px 0px rgba(0,0,0,0.06) | ＝ | Stacked multiselection cards |
| `shadow.focusRing` | 0px 0px 0px 1.5px #0588f0 | 0px 0px 0px 1.5px #0090ff | Focused pane: 1.5px blue border only |
| `shadow.hoverRing` | 0px 0px 0px 1px rgba(0,0,0,0.14) | 0px 0px 0px 1px rgba(255,255,255,0.2) | Unfocused pane hover |
| `shadow.flash` | inset 0px 0px 0px 1px rgba(0,144,255,0.180392) | ＝ | Drop-flash inner border |
| `shadow.placeholder` | inset 0px 0px 0px 1px rgba(0,0,0,0.05) | inset 0px 0px 0px 1px rgba(255,255,255,0.08) |  |
| `shadow.placeholderAccent` | inset 0px 0px 0px 1px rgba(0,144,255,0.278431) | ＝ |  |
| `shadow.osSelected` | 0px 0px 0px 0.5px rgba(0,0,0,0.08) | 0px 0px 0px 0.5px rgba(255,255,255,0.12) | [deprecated: sidebar no longer shows connection/selection state] |
| `shadow.glassHighlight` | inset 0px 0.5px 0px 0px rgba(255,255,255,0.9) | inset 0px 0.5px 0px 0px rgba(255,255,255,0.1) |  |
| `shadow.dotOnline` | 0px 0px 0px 3px rgba(0,168,56,0.160784) | ＝ | [deprecated: sidebar no longer shows connection/selection state] |
| `shadow.dotConnecting` | 0px 0px 0px 3px rgba(255,222,0,0.239216) | ＝ | [deprecated: sidebar no longer shows connection/selection state] |
| `shadow.popover` | 0px 0px 0px 0.5px rgba(0,0,0,0.1), 0px 10px 28px 0px rgba(0,0,0,0.12), 0px 2px 6px 0px rgba(0,0,0,0.06), inset 0px 0.5px 0px 0px rgba(255,255,255,0.9) | 0px 0px 0px 0.5px rgba(255,255,255,0.14), 0px 10px 28px 0px rgba(0,0,0,0.45), 0px 2px 6px 0px rgba(0,0,0,0.25) | Transfer overlay |
| `shadow.dialog` | 0px 10px 30px 0px rgba(0,0,0,0.3) | 0px 10px 30px 0px rgba(0,0,0,0.5) | Dialog shadow |
| `shadow.modal` | 0px 0px 0px 0.5px rgba(0,0,0,0.12), 0px 24px 64px 0px rgba(0,0,0,0.22), 0px 4px 16px 0px rgba(0,0,0,0.08) | 0px 0px 0px 0.5px rgba(255,255,255,0.12), 0px 24px 64px 0px rgba(0,0,0,0.55), 0px 4px 16px 0px rgba(0,0,0,0.3) | Session dialog |
| `shadow.inputFocus` | inset 0px 0px 0px 1px #0588f0, 0px 0px 0px 2px rgba(0,144,255,0.101961) | inset 0px 0px 0px 1px #0090ff, 0px 0px 0px 2px rgba(0,144,255,0.160784) | Focused input: inner ring and outer glow |
| `shadow.inputError` | inset 0px 0px 0px 1.5px #e5484d, 0px 0px 0px 3px rgba(255,0,8,0.141176) | inset 0px 0px 0px 1.5px #e5484d, 0px 0px 0px 3px rgba(254,10,59,0.266667) | Input error, taking priority over focus |
| `shadow.switchKnob` | 0px 1px 2px 0px rgba(0,0,0,0.2) | ＝ | Switch thumb |
| `shadow.themeSelected` | 0px 0px 0px 3px rgba(0,144,255,0.160784) | 0px 0px 0px 3px rgba(0,144,255,0.239216) | Selected appearance-card glow |
| `shadow.controlFocus` | 0px 0px 0px 1.5px #0588f0, 0px 0px 0px 5.5px rgba(0,144,255,0.160784) | 0px 0px 0px 1.5px #0090ff, 0px 0px 0px 5.5px rgba(0,144,255,0.239216) |  |
| `shadow.cardInset` | inset 0px 0px 0px 0.5px rgba(0,0,0,0.06) | inset 0px 0px 0px 0.5px rgba(255,255,255,0.08) | UIKit inner card border without changing outer geometry |
| `shadow.cardTranslucent` | inset 0px 0px 0px 0.5px rgba(255,255,255,0.75), 0px 1px 3px 0px rgba(0,0,0,0.06), 0px 0px 0px 0.5px rgba(0,0,0,0.07) | inset 0px 0px 0px 0.5px rgba(255,255,255,0.12), 0px 1px 4px 0px rgba(0,0,0,0.25), 0px 0px 0px 0.5px rgba(0,0,0,0.25) | Frosted card specular inner rim and soft elevation shadow |
| `shadow.popupGlass` | inset 0px 0px 0px 0.5px rgba(255,255,255,0.85), 0px 0px 0px 0.5px rgba(0,0,0,0.1), 0px 10px 28px 0px rgba(0,0,0,0.14), 0px 2px 6px 0px rgba(0,0,0,0.07) | inset 0px 0px 0px 0.5px rgba(255,255,255,0.16), 0px 0px 0px 0.5px rgba(0,0,0,0.4), 0px 10px 28px 0px rgba(0,0,0,0.45), 0px 2px 6px 0px rgba(0,0,0,0.25) | Specular inner rim and elevation shadow for frosted menus and popovers |

### glass
| token | Light | Dark (derived) | Purpose |
|---|---|---|---|
| `glass.fade.blur1` | 1px | ＝ |  |
| `glass.fade.blur2` | 3px | ＝ |  |
| `glass.fade.blur3` | 5px | ＝ |  |
| `glass.fade.mask1Solid` | 0.45 | ＝ | Layer 1 opaque through 45%, transparent at 100% |
| `glass.fade.mask1End` | 1 | ＝ |  |
| `glass.fade.mask2Solid` | 0.4 | ＝ |  |
| `glass.fade.mask2End` | 0.78 | ＝ |  |
| `glass.fade.mask3Solid` | 0.3 | ＝ |  |
| `glass.fade.mask3End` | 0.6 | ＝ |  |
| `glass.fade.tintStart` | 0.92 | ＝ | Tint-gradient starting alpha using the containing card color |
| `glass.fade.tintMid` | 0.78 | ＝ |  |
| `glass.fade.tintMidStop` | 0.45 | ＝ |  |
| `glass.fade.tintEnd` | 0 | ＝ |  |
| `glass.fade.textBandOpacity` | 0.95 | ＝ | Opacity of the surface behind terminal bar text |
| `glass.fade.textBandExtent` | 0.83 | ＝ | Fraction of the terminal bar with a uniform text background |
| `glass.float.blur` | 16px | ＝ |  |
| `glass.float.saturate` | 1.5 | ＝ |  |
| `glass.bar.blur` | 3px | ＝ |  |
| `glass.bar.saturate` | 1.8 | ＝ |  |
| `glass.paneActionBlur` | 4px | ＝ |  |
| `glass.paneRevealBlur` | 8px | ＝ |  |
| `glass.popupBlur` | 24px | ＝ | In-window backdrop blur radius for popups and menus |

### opacity
| token | Light | Dark (derived) | Purpose |
|---|---|---|---|
| `opacity.windowTint` | 0.18 | ＝ | **derived** Uniform tint strength over native macOS window material |
| `opacity.titlebarTint` | 0.92 | ＝ | **derived** Window tint strength over other platforms' native title material |
| `opacity.agentRingUnfocused` | 0.55 | ＝ |  |
| `opacity.agentRingHover` | 0.78 | ＝ |  |
| `opacity.inactivePaneTint` | 0.04 | 0.14 | Maximum tint strength for an unfocused terminal pane |
| `opacity.dragSource` | 0.4 | ＝ | Source row after dragging away while collapsed |
| `opacity.liftStackBack` | 0.8 | ＝ |  |
| `opacity.hidden` | 0 | ＝ |  |
| `opacity.osTint` | 0.09 | 0.18 | OS logo background: 9% brand color mixed into card |
| `opacity.liveBeatScale` | 1.35 | ＝ | Initial scale of the live status pulse |
| `opacity.dragRotation` | -1 | ＝ |  |
| `opacity.dragPreview` | 0.9 | ＝ |  |
| `opacity.previewHeader` | 0.96 | ＝ |  |
| `opacity.paneCloseScale` | 0.97 | ＝ |  |
| `opacity.dropEdgeRatio` | 0.3 | ＝ |  |
| `opacity.paneActionTint` | 0.9 | ＝ |  |
| `opacity.revealFrom` | 0.6 | ＝ | Initial opacity when expanding the local pane |
| `opacity.capsuleEnterScale` | 0.9 | ＝ |  |
| `opacity.popoverEnterScale` | 0.96 | ＝ |  |
| `opacity.splitDefaultRatio` | 0.5 | ＝ |  |
| `opacity.disabled` | 0.4 | ＝ |  |
| `opacity.modalEnterScale` | 0.96 | ＝ |  |
| `opacity.modalExitScale` | 0.98 | ＝ |  |
| `opacity.collapseContentFadeFactor` | 1.6 | ＝ |  |
| `opacity.sparklineFill` | 0.2 | ＝ | Top opacity of trend gradient fill |
| `opacity.sparklineHalo` | 0.18 | ＝ |  |
| `opacity.cardFrosted` | 0.88 | 0.8 | Frosted card fill opacity over translucent window material |
| `opacity.sidebarFrosted` | 0.76 | 0.68 | Frosted sidebar card fill opacity over translucent window material |

### motion
| token | Light | Dark (derived) | Purpose |
|---|---|---|---|
| `motion.duration.instant` | 0ms | ＝ |  |
| `motion.duration.lift` | 120ms | ＝ | Pick up |
| `motion.duration.hold` | 150ms | ＝ | Pick up after long press |
| `motion.duration.focus` | 160ms | ＝ | Focus/hover transition |
| `motion.duration.collapse` | 180ms | ＝ | Collapse all groups while dragging a group |
| `motion.duration.restore` | 220ms | ＝ | Restore expansion |
| `motion.duration.cancel` | 300ms | ＝ | Return animation on cancel |
| `motion.duration.drop` | 320ms | ＝ | Drop |
| `motion.duration.autoExpand` | 500ms | ＝ | Expand automatically on hover |
| `motion.duration.flash` | 600ms | ＝ | Drop flash |
| `motion.duration.shimmer` | 1400ms | ＝ | One skeleton shimmer cycle |
| `motion.duration.liveBeat` | 900ms | ＝ | Live status pulse per sample |
| `motion.duration.agentRing` | 6000ms | ＝ | One turn of the AI session outline gradient |
| `motion.duration.frameInterval` | 16ms | ＝ |  |
| `motion.duration.zoom` | 240ms | ＝ |  |
| `motion.duration.paneEnter` | 220ms | ＝ |  |
| `motion.duration.paneClose` | 160ms | ＝ |  |
| `motion.duration.dividerFade` | 120ms | ＝ |  |
| `motion.duration.sidebar` | 220ms | ＝ |  |
| `motion.duration.scrollbarHold` | 700ms | ＝ |  |
| `motion.duration.scrollbarFade` | 180ms | ＝ |  |
| `motion.duration.instantNonzero` | 1e-06ms | ＝ | 1 ns: MyGo zero Animation selects a default spring |
| `motion.duration.exit` | 120ms | ＝ | Overlay exit and capsule fade |
| `motion.duration.spin` | 800ms | ＝ | One connecting-spinner revolution |
| `motion.duration.paneReveal` | 220ms | ＝ |  |
| `motion.duration.connectionStage` | 300ms | ＝ | Duration of each demo SSH connection phase |
| `motion.duration.test` | 10000ms | ＝ |  |
| `motion.duration.settingsSwitchOut` | 80ms | ＝ |  |
| `motion.duration.fast` | 120ms | ＝ |  |
| `motion.duration.base` | 160ms | ＝ |  |
| `motion.duration.autoHide` | 3000ms | ＝ |  |
| `motion.duration.scrollGesture` | 300ms | ＝ | Maximum gap between events in one scroll gesture |
| `motion.easing.out` | cubic-bezier(0,0,0.58,1) | ＝ |  |
| `motion.easing.pane` | cubic-bezier(0.2,0.8,0.2,1) | ＝ |  |
| `motion.easing.search` | cubic-bezier(0.42,0,0.58,1) | ＝ |  |
| `motion.easing.in` | cubic-bezier(0.42,0,1,1) | ＝ |  |
| `motion.spring.displace` | stiffness 420 · damping 34 | ＝ | Displacement (approximately Snappy, 220ms) |
| `motion.spring.drop` | duration 320ms · bounce 0.15 | ＝ | Drop |
| `motion.spring.smooth` | duration 300ms · bounce 0 | ＝ | Cancel / smooth (ui.Smooth) |
| `motion.spring.zoom` | duration 240ms · bounce 0 | ＝ |  |
| `motion.spring.content` | duration 350ms · bounce 0 | ＝ | Numeric content change |
| `motion.drag.threshold` | 4px | ＝ | Movement threshold in px |
| `motion.drag.liftScale` | 1.03 | ＝ |  |
| `motion.drag.autoScrollMax` | 900 | ＝ | px/s, t² curve |
| `motion.drag.autoScrollZone` | 48px | ＝ |  |
| `motion.drag.standardScale` | 1.02 | ＝ |  |
| `motion.drag.standardRotation` | -0.6 | ＝ |  |
| `motion.demoTransferSpeed` | 1.30023e+07 | ＝ | **derived** Demo transfer throughput |

## 8. Component

References and resolved Light values; Dark follows the corresponding semantic values.

### window
| token | Reference | Light value | Description |
|---|---|---|---|
| `window.bg` | `{color.bg.window}` | #e8e8e8 | Window background: title bar, rail, gaps between cards |
| `window.tintOpacity` | `{opacity.windowTint}` | 0.18 | Uniform tint strength over native macOS window material |
| `window.radius` | `{radius.window}` | 12px |  |
| `window.shadow` | `{shadow.window}` | 0px 0px 0px 0.5px rgba(0,0,0,0.18), 0px 24px 60px 0px rgba(0,0,0,0.18), 0px 4px 14px 0px rgba(0,0,0,0.08) |  |
| `window.bodyPaddingRight` | `{space.8}` | 8px |  |
| `window.bodyPaddingBottom` | `{space.8}` | 8px |  |
| `window.gutter` | `{space.8}` | 8px |  |

### titlebar
| token | Reference | Light value | Description |
|---|---|---|---|
| `titlebar.height` | `{size.titlebar}` | 44px |  |
| `titlebar.tintOpacity` | `{opacity.titlebarTint}` | 0.92 | Window tint strength over other platforms' native title material |
| `titlebar.leftWidth` | `{size.titleLeft}` | 296px | Left title area: traffic lights/sidebar toggle, aligned to rail/sidebar |
| `titlebar.leftPaddingX` | `{space.16}` | 16px |  |
| `titlebar.leftGap` | `{space.8}` | 8px |  |
| `titlebar.trafficSize` | `{size.trafficLight}` | 12px |  |
| `titlebar.trafficClose` | `{color.traffic.close}` | #ff5f57 |  |
| `titlebar.trafficMinimize` | `{color.traffic.minimize}` | #febc2e |  |
| `titlebar.trafficZoom` | `{color.traffic.zoom}` | #28c840 |  |
| `titlebar.trafficEdge` | `{color.traffic.edge}` | rgba(0,0,0,0.15) |  |
| `titlebar.toggleIcon` | `{color.text.muted}` | #646464 | Unselected tabs, rail icons, button icons |
| `titlebar.tabsGap` | `{space.2}` | 2px |  |
| `titlebar.actionsGap` | `{space.3}` | 3px |  |
| `titlebar.actionsPaddingRight` | `{space.10}` | 10px |  |

### tab
| token | Reference | Light value | Description |
|---|---|---|---|
| `tab.height` | `{size.control}` | 28px |  |
| `tab.radius` | `{radius.control}` | 7px |  |
| `tab.paddingLeft` | `{space.10}` | 10px |  |
| `tab.paddingRight` | `{space.8}` | 8px |  |
| `tab.gap` | `{space.7}` | 7px |  |
| `tab.fontSize` | `{font.size.body}` | 12.5px | Tabs, buttons, lists |
| `tab.text` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `tab.textSelected` | `{color.text.primary}` | #202020 |  |
| `tab.weightSelected` | `{font.weight.medium}` | 500 |  |
| `tab.bgSelected` | `{color.glass.titleTab}` | rgba(255,255,255,0.85) | Selected title-bar tab |
| `tab.shadowSelected` | `{shadow.titleTab}` | 0px 0px 0px 0.5px rgba(0,0,0,0.07), 0px 1px 2px 0px rgba(0,0,0,0.05) |  |
| `tab.close` | `{color.text.tertiary}` | #646464 | Close ×, keycaps, captions |
| `tab.dotSize` | `{size.dotSm}` | 6px |  |
| `tab.addIcon` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `tab.contentHeight` | `{size.tabContentHeight}` | 20px |  |
| `tab.stripHeight` | `{size.tabStripHeight}` | 36px |  |
| `tab.dragHandleInset` | `{size.tabDragHandleInset}` | 30px |  |
| `tab.titleOffset` | `{size.tabTitleOffset}` | -1.5px |  |
| `tab.countOffset` | `{size.tabCountOffset}` | -0.5px |  |
| `tab.bgHover` | `{color.state.tabHover}` | rgba(255,255,255,0.42) |  |
| `tab.dotConnected` | `{color.success.default}` | #30a46c | Online dots and completed progress |
| `tab.dotError` | `{color.danger.default}` | #e5484d | Failure dots and icons |
| `tab.ringDisconnected` | `{color.text.tertiary}` | #646464 | Close ×, keycaps, captions |
| `tab.ringWidth` | `{size.focusRing}` | 1.5px | Focus-ring / dashed drop-frame width |
| `tab.spinner` | `{color.warning.default}` | #ffc53d | Connecting |
| `tab.spinnerTrack` | `{color.warning.halo}` | rgba(255,222,0,0.239216) |  |
| `tab.spinnerSize` | `{size.tabSpinner}` | 10px |  |
| `tab.spinnerStroke` | `{size.iconStroke}` | 1.75px | Lucide-style stroke width |
| `tab.spinnerPeriod` | `{motion.duration.spin}` | 800ms | One connecting-spinner revolution |
| `tab.textDisconnected` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `tab.textErrorSelected` | `{color.danger.onTitleTab}` | #ce2c31 | Error label on a selected title bar tab |
| `tab.stateTransition` | `{motion.duration.focus}` | 160ms | Focus/hover transition |

### titleAction
| token | Reference | Light value | Description |
|---|---|---|---|
| `titleAction.size` | `{size.control}` | 28px |  |
| `titleAction.radius` | `{radius.control}` | 7px |  |
| `titleAction.icon` | `{color.text.action}` | #202020 | Title-bar action button |
| `titleAction.iconSize` | `{size.iconMd}` | 15px |  |
| `titleAction.bgOn` | `{color.state.onWindow}` | #d9d9d9 | Active title bar toggles on the window background |
| `titleAction.iconOn` | `{color.text.primary}` | #202020 |  |
| `titleAction.bgPrimary` | `{color.accent.solid}` | #0090ff | Solid accent background for controls |
| `titleAction.iconPrimary` | `{color.text.onAccent}` | #ffffff |  |
| `titleAction.separator` | `{color.border.separatorWindow}` | #cecece | Title-bar button-group divider |
| `titleAction.separatorHeight` | `{size.separatorTall}` | 16px |  |
| `titleAction.separatorMarginX` | `{space.6}` | 6px |  |

### rail
| token | Reference | Light value | Description |
|---|---|---|---|
| `rail.width` | `{size.rail}` | 52px |  |
| `rail.gap` | `{space.6}` | 6px |  |
| `rail.paddingTop` | `{space.4}` | 4px |  |
| `rail.paddingBottom` | `{space.10}` | 10px |  |
| `rail.buttonSize` | `{size.railButton}` | 34px |  |
| `rail.buttonRadius` | `{radius.railButton}` | 8px |  |
| `rail.icon` | `{color.text.muted}` | #646464 | Unselected tabs, rail icons, button icons |
| `rail.bgOn` | `{color.state.railSelected}` | rgba(0,0,0,0.121569) | Selected main navigation background |
| `rail.iconOn` | `{color.text.primary}` | #202020 |  |
| `rail.transition` | `{motion.duration.focus}` | 160ms | Focus/hover transition |

### sider
| token | Reference | Light value | Description |
|---|---|---|---|
| `sider.width` | `{size.sider}` | 236px |  |
| `sider.bg` | `{color.surface.card}` | #ffffff | Content cards, sidebar, FTP panes |
| `sider.radius` | `{radius.card}` | 10px |  |
| `sider.shadow` | `{shadow.card}` | 0px 0px 0px 0.5px rgba(0,0,0,0.06) | Outer card border |
| `sider.marginRight` | `{space.8}` | 8px |  |
| `sider.headerPaddingTop` | `{space.16}` | 16px |  |
| `sider.headerPaddingRight` | `{space.12}` | 12px |  |
| `sider.headerPaddingBottom` | `{space.10}` | 10px |  |
| `sider.headerPaddingLeft` | `{space.16}` | 16px |  |
| `sider.titleSize` | `{font.size.bodyLg}` | 13px | Hostnames and headings |
| `sider.titleWeight` | `{font.weight.semibold}` | 600 |  |
| `sider.addButtonSize` | `{size.controlMd}` | 26px |  |
| `sider.addButtonRadius` | `{radius.controlSm}` | 6px |  |
| `sider.addButtonBg` | `{color.surface.control}` | #f0f0f0 | Neutral control background: icon buttons, badges, and queue icons |
| `sider.addButtonIcon` | `{color.text.muted}` | #646464 | Unselected tabs, rail icons, button icons |
| `sider.listPaddingX` | `{space.8}` | 8px |  |
| `sider.listPaddingY` | `{space.2}` | 2px |  |
| `sider.footerBorder` | `{color.border.subtle}` | #f0f0f0 | Inner dividers: sidebar footer, status bars, progress tracks |
| `sider.footerPaddingX` | `{space.16}` | 16px |  |
| `sider.footerPaddingY` | `{space.10}` | 10px |  |
| `sider.footerText` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `sider.footerSize` | `{font.size.small}` | 12px | Sidebar footer and secondary host information |

### search
| token | Reference | Light value | Description |
|---|---|---|---|
| `search.height` | `{size.controlLg}` | 30px |  |
| `search.radius` | `{radius.control}` | 7px |  |
| `search.bg` | `{color.surface.sunken}` | #f0f0f0 | Background for search boxes and inset panels |
| `search.paddingX` | `{space.9}` | 9px |  |
| `search.gap` | `{space.6}` | 6px |  |
| `search.marginX` | `{space.12}` | 12px |  |
| `search.marginBottom` | `{space.8}` | 8px |  |
| `search.text` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `search.fontSize` | `{font.size.body}` | 12.5px | Tabs, buttons, lists |
| `search.kbdSize` | `{font.size.caption}` | 11px | Keycaps, status badges, counters |
| `search.kbdText` | `{color.text.tertiary}` | #646464 | Close ×, keycaps, captions |
| `search.kbdBorder` | `{color.border.keycap}` | #e0e0e0 | Keycap border |
| `search.kbdBg` | `{color.surface.keycap}` | #ffffff | Keycap background |
| `search.kbdRadius` | `{radius.keycap}` | 4px |  |
| `search.transition` | `{motion.duration.focus}` | 160ms | Focus/hover transition |
| `search.easing` | `{motion.easing.search}` | cubic-bezier(0.42,0,0.58,1) |  |
| `search.lineHeight` | `{font.lineHeight.input}` | 18px | Align empty-input and Chinese-placeholder line heights across font fallback |
| `search.bgOnGlass` | `{color.glass.searchBg}` | rgba(0,0,0,0.0588235) | Sunken search-field background on native glass |

### groupHeader
| token | Reference | Light value | Description |
|---|---|---|---|
| `groupHeader.height` | `{size.groupRow}` | 30px |  |
| `groupHeader.radius` | `{radius.control}` | 7px |  |
| `groupHeader.paddingX` | `{space.8}` | 8px |  |
| `groupHeader.paddingTop` | `{space.12}` | 12px |  |
| `groupHeader.paddingBottom` | `{space.5}` | 5px |  |
| `groupHeader.gap` | `{space.4}` | 4px |  |
| `groupHeader.fontSize` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `groupHeader.weight` | `{font.weight.medium}` | 500 |  |
| `groupHeader.text` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `groupHeader.count` | `{color.text.quaternary}` | #838383 | Group counter |
| `groupHeader.countSize` | `{font.size.caption}` | 11px | Keycaps, status badges, counters |
| `groupHeader.dropBg` | `{color.accent.tint08}` | rgba(0,144,255,0.0784314) | Group drop highlight |
| `groupHeader.dropText` | `{color.text.accentStrong}` | #0d74ce | Strong accent text |
| `groupHeader.dropCount` | `{color.accent.indicator}` | #0090ff | Accent icons and control marks |
| `groupHeader.expandTrack` | `{color.accent.tint15}` | rgba(0,144,255,0.14902) | Progress track during auto-expansion |
| `groupHeader.expandFill` | `{color.accent.indicator}` | #0090ff | Accent icons and control marks |
| `groupHeader.expandHeight` | `{size.progressThin}` | 2px |  |
| `groupHeader.expandDelay` | `{motion.duration.autoExpand}` | 500ms | Expand automatically on hover |
| `groupHeader.transition` | `{motion.duration.focus}` | 160ms | Focus/hover transition |
| `groupHeader.countMotion` | `{motion.spring.content}` | duration 350ms · bounce 0 | Numeric content change |

### siderItem
| token | Reference | Light value | Description |
|---|---|---|---|
| `siderItem.paddingTop` | `{space.6}` | 6px |  |
| `siderItem.paddingRight` | `{space.6}` | 6px |  |
| `siderItem.paddingBottom` | `{space.6}` | 6px |  |
| `siderItem.paddingLeft` | `{space.8}` | 8px |  |
| `siderItem.gap` | `{space.9}` | 9px |  |
| `siderItem.radius` | `{radius.control}` | 7px |  |
| `siderItem.spacing` | `{space.1}` | 1px |  |
| `siderItem.bgHover` | `{color.state.rowHover}` | #f0f0f0 | Hovered list row |
| `siderItem.bgActive` | `{color.state.selectedAccent}` | #d5efff | **derived** Added catalog focus background, independent of open sessions |
| `siderItem.bgSelected` | `{color.state.selected}` | #f0f0f0 | **deprecated** Sidebar no longer shows connection/selection state |
| `siderItem.nameSize` | `{font.size.bodyLg}` | 13px | Hostnames and headings |
| `siderItem.nameWeight` | `{font.weight.medium}` | 500 |  |
| `siderItem.nameLineHeight` | `{font.lineHeight.name}` | 17px |  |
| `siderItem.nameColor` | `{color.text.primary}` | #202020 |  |
| `siderItem.subSize` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `siderItem.subFamily` | `{font.family.mono}` | JetBrains Mono, Menlo, monospace |  |
| `siderItem.subLineHeight` | `{font.lineHeight.sub}` | 15px |  |
| `siderItem.subTracking` | `{font.tracking.mono}` | -0.2px |  |
| `siderItem.subColor` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `siderItem.dotSize` | `{size.dot}` | 7px | **deprecated** Sidebar no longer shows connection/selection state |
| `siderItem.dotHalo` | `{size.dotHalo}` | 3px | **deprecated** Sidebar no longer shows connection/selection state |
| `siderItem.dotOnline` | `{color.success.default}` | #30a46c | **deprecated** Sidebar no longer shows connection/selection state |
| `siderItem.dotOnlineHalo` | `{color.success.halo}` | rgba(0,168,56,0.160784) | **deprecated** Sidebar no longer shows connection/selection state |
| `siderItem.dotOffline` | `{color.status.offline}` | #bbbbbb | **deprecated** Sidebar no longer shows connection/selection state |
| `siderItem.dotConnecting` | `{color.warning.default}` | #ffc53d | **deprecated** Sidebar no longer shows connection/selection state |
| `siderItem.dotConnectingHalo` | `{color.warning.halo}` | rgba(255,222,0,0.239216) | **deprecated** Sidebar no longer shows connection/selection state |
| `siderItem.connectingText` | `{color.warning.text}` | #ab6400 | **deprecated** Sidebar no longer shows connection/selection state |
| `siderItem.moreSize` | `{size.controlSm}` | 24px |  |
| `siderItem.moreRadius` | `{radius.controlSm}` | 6px |  |
| `siderItem.moreBg` | `{color.surface.controlStrong}` | #e8e8e8 | Inline sidebar More button |
| `siderItem.moreIcon` | `{color.text.muted}` | #646464 | Unselected tabs, rail icons, button icons |
| `siderItem.transition` | `{motion.duration.focus}` | 160ms | Focus/hover transition |
| `siderItem.bgHoverOnGlass` | `{color.glass.rowHover}` | rgba(0,0,0,0.0588235) | Hovered row background on native glass |
| `siderItem.bgActiveOnGlass` | `{color.glass.rowActive}` | rgba(0,0,0,0.0901961) | Focused catalog-row background on native glass |
| `siderItem.bgSelectedOnGlass` | `{color.accent.tint16}` | rgba(0,144,255,0.160784) | Focus glow |

### osLogo
| token | Reference | Light value | Description |
|---|---|---|---|
| `osLogo.size` | `{size.osLogo}` | 26px |  |
| `osLogo.radius` | `{radius.control}` | 7px |  |
| `osLogo.glyphSize` | `{size.osGlyph}` | 15px |  |
| `osLogo.tintMix` | `{opacity.osTint}` | 0.09 | OS logo background: 9% brand color mixed into card |
| `osLogo.bgBase` | `{color.surface.card}` | #ffffff | Content cards, sidebar, FTP panes |
| `osLogo.bgSelected` | `{color.surface.card}` | #ffffff | **deprecated** Sidebar no longer shows connection/selection state |
| `osLogo.shadowSelected` | `{shadow.osSelected}` | 0px 0px 0px 0.5px rgba(0,0,0,0.08) | **deprecated** Sidebar no longer shows connection/selection state |

### card
| token | Reference | Light value | Description |
|---|---|---|---|
| `card.bg` | `{color.surface.card}` | #ffffff | Content cards, sidebar, FTP panes |
| `card.radius` | `{radius.card}` | 10px |  |
| `card.shadow` | `{shadow.cardInset}` | inset 0px 0px 0px 0.5px rgba(0,0,0,0.06) | UIKit inner card border without changing outer geometry |
| `card.frostedOpacity` | `{opacity.cardFrosted}` | 0.88 | Frosted card fill opacity over translucent window material |
| `card.sidebarFrostedOpacity` | `{opacity.sidebarFrosted}` | 0.76 | Frosted sidebar card fill opacity over translucent window material |
| `card.translucentShadow` | `{shadow.cardTranslucent}` | inset 0px 0px 0px 0.5px rgba(255,255,255,0.75), 0px 1px 3px 0px rgba(0,0,0,0.06), 0px 0px 0px 0.5px rgba(0,0,0,0.07) | Frosted card specular inner rim and soft elevation shadow |

### pane
| token | Reference | Light value | Description |
|---|---|---|---|
| `pane.bg` | `{color.surface.terminal}` | #fcfcfc | Terminal card container background, excluding terminal text colors |
| `pane.radius` | `{radius.pane}` | 10px |  |
| `pane.outline` | `{shadow.paneOutline}` | inset 0px 0px 0px 0.5px rgba(0,0,0,0.08) | Pane inner border drawn after clipping |
| `pane.gap` | `{space.8}` | 8px |  |
| `pane.headerHeight` | `{size.paneHeader}` | 36px |  |
| `pane.headerPaddingLeft` | `{space.14}` | 14px |  |
| `pane.headerPaddingRight` | `{space.8}` | 8px |  |
| `pane.headerGap` | `{space.7}` | 7px |  |
| `pane.headerFontSize` | `{font.size.body}` | 12.5px | Tabs, buttons, lists |
| `pane.name` | `{color.text.primary}` | #202020 |  |
| `pane.nameWeight` | `{font.weight.semibold}` | 600 |  |
| `pane.host` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `pane.hostSize` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `pane.hostFamily` | `{font.family.mono}` | JetBrains Mono, Menlo, monospace |  |
| `pane.buttonSize` | `{size.controlSm}` | 24px |  |
| `pane.buttonIcon` | `{color.icon.subtle}` | #838383 |  |
| `pane.iconSize` | `{size.iconSm}` | 14px |  |
| `pane.frameInterval` | `{motion.duration.frameInterval}` | 16ms |  |
| `pane.emptyIconSize` | `{size.emptyPaneIcon}` | 32px |  |
| `pane.emptyTitleSize` | `{size.emptyPaneTitleSize}` | 15px |  |
| `pane.emptyTitleWeight` | `{font.weight.emptyPaneTitle}` | 550 |  |
| `pane.contentTop` | `{space.10}` | 10px |  |
| `pane.contentSide` | `{space.8}` | 8px |  |
| `pane.contentBottom` | `{size.terminalContentBottom}` | 50px |  |
| `pane.actionTop` | `{space.6}` | 6px |  |
| `pane.actionRight` | `{space.8}` | 8px |  |
| `pane.actionWidth` | `{size.controlXs}` | 22px |  |
| `pane.actionHeight` | `{size.controlSm}` | 24px |  |
| `pane.actionGap` | `{space.2}` | 2px |  |
| `pane.actionRevealPadding` | `{size.paneActionRevealPadding}` | 40px |  |
| `pane.actionRadius` | `{radius.control}` | 7px |  |
| `pane.actionBlur` | `{glass.paneActionBlur}` | 4px |  |
| `pane.actionTint` | `{opacity.paneActionTint}` | 0.9 |  |

### paneFocus
| token | Reference | Light value | Description |
|---|---|---|---|
| `paneFocus.ringFocused` | `{shadow.focusRing}` | 0px 0px 0px 1.5px #0588f0 | Focused pane: 1.5px blue border only |
| `paneFocus.ringHover` | `{shadow.hoverRing}` | 0px 0px 0px 1px rgba(0,0,0,0.14) | Unfocused pane hover |
| `paneFocus.inactiveTint` | `{opacity.inactivePaneTint}` | 0.04 | Maximum tint strength for an unfocused terminal pane |
| `paneFocus.nameFocused` | `{color.text.primary}` | #202020 |  |
| `paneFocus.nameWeightFocused` | `{font.weight.semibold}` | 600 |  |
| `paneFocus.nameUnfocused` | `{color.text.muted}` | #646464 | Unselected tabs, rail icons, button icons |
| `paneFocus.nameWeightUnfocused` | `{font.weight.medium}` | 500 |  |
| `paneFocus.hostUnfocused` | `{color.text.disabled}` | #bbbbbb | Unfocused pane host |
| `paneFocus.buttonsOpacityUnfocused` | `{opacity.hidden}` | 0 |  |
| `paneFocus.cursorRingUnfocused` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `paneFocus.transition` | `{motion.duration.focus}` | 160ms | Focus/hover transition |
| `paneFocus.kbdSize` | `{font.size.caption2}` | 10.5px | ⌘N chip and count capsules |
| `paneFocus.kbdWeight` | `{font.weight.medium}` | 500 |  |
| `paneFocus.kbdRadius` | `{radius.chip}` | 5px |  |
| `paneFocus.kbdPaddingX` | `{space.5}` | 5px |  |
| `paneFocus.kbdPaddingY` | `{space.3}` | 3px |  |
| `paneFocus.kbdBg` | `{color.fill.quiet}` | rgba(0,0,0,0.0588235) | ⌘N chip and badges on glass |
| `paneFocus.kbdText` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `paneFocus.kbdBgFocused` | `{color.accent.solid}` | #0090ff | Solid accent background for controls |
| `paneFocus.kbdTextFocused` | `{color.text.onAccent}` | #ffffff |  |
| `paneFocus.kbdLineHeight` | `{font.lineHeight.keycap}` | 12px |  |

### activityBadge
| token | Reference | Light value | Description |
|---|---|---|---|
| `activityBadge.fontSize` | `{font.size.caption}` | 11px | Keycaps, status badges, counters |
| `activityBadge.radius` | `{radius.badge}` | 9px |  |
| `activityBadge.paddingLeft` | `{space.6}` | 6px |  |
| `activityBadge.paddingRight` | `{space.7}` | 7px |  |
| `activityBadge.paddingY` | `{space.2}` | 2px |  |
| `activityBadge.gap` | `{space.4}` | 4px |  |
| `activityBadge.dotSize` | `{size.dotSm}` | 6px |  |
| `activityBadge.outputText` | `{color.text.accent}` | #0d74ce | Blue text: badges, notices, highlighted groups |
| `activityBadge.outputBg` | `{color.accent.tint10}` | rgba(0,144,255,0.101961) | New-output badge / flash |
| `activityBadge.outputDot` | `{color.accent.indicator}` | #0090ff | Accent icons and control marks |
| `activityBadge.bellText` | `{color.warning.text}` | #ab6400 | Connecting text / bell |
| `activityBadge.bellBg` | `{color.warning.tint14}` | rgba(255,222,0,0.239216) | Bell badge background |
| `activityBadge.bellIconSize` | `{size.bellIcon}` | 13px |  |

### fadeBar
| token | Reference | Light value | Description |
|---|---|---|---|
| `fadeBar.tint` | `{color.surface.terminal}` | #fcfcfc | Terminal card container background, excluding terminal text colors |
| `fadeBar.extent` | `{size.fadeExtent}` | 24px | Glass-bar fade extending into content |
| `fadeBar.extentPane` | `{size.fadeExtentPane}` | 22px | Fade length inside split panes |
| `fadeBar.textBandOpacity` | `{glass.fade.textBandOpacity}` | 0.95 | Opacity of the surface behind terminal bar text |
| `fadeBar.textBandExtent` | `{glass.fade.textBandExtent}` | 0.83 | Fraction of the terminal bar with a uniform text background |
| `fadeBar.blur1` | `{glass.fade.blur1}` | 1px |  |
| `fadeBar.blur2` | `{glass.fade.blur2}` | 3px |  |
| `fadeBar.blur3` | `{glass.fade.blur3}` | 5px |  |
| `fadeBar.mask1Solid` | `{glass.fade.mask1Solid}` | 0.45 | Layer 1 opaque through 45%, transparent at 100% |
| `fadeBar.mask1End` | `{glass.fade.mask1End}` | 1 |  |
| `fadeBar.mask2Solid` | `{glass.fade.mask2Solid}` | 0.4 |  |
| `fadeBar.mask2End` | `{glass.fade.mask2End}` | 0.78 |  |
| `fadeBar.mask3Solid` | `{glass.fade.mask3Solid}` | 0.3 |  |
| `fadeBar.mask3End` | `{glass.fade.mask3End}` | 0.6 |  |
| `fadeBar.tintStart` | `{glass.fade.tintStart}` | 0.92 | Tint-gradient starting alpha using the containing card color |
| `fadeBar.tintMid` | `{glass.fade.tintMid}` | 0.78 |  |
| `fadeBar.tintMidStop` | `{glass.fade.tintMidStop}` | 0.45 |  |
| `fadeBar.tintEnd` | `{glass.fade.tintEnd}` | 0 |  |

### statusBar
| token | Reference | Light value | Description |
|---|---|---|---|
| `statusBar.height` | `{size.statusBar}` | 34px |  |
| `statusBar.heightPane` | `{size.paneStatusBar}` | 32px |  |
| `statusBar.paddingX` | `{space.14}` | 14px |  |
| `statusBar.gap` | `{space.14}` | 14px |  |
| `statusBar.gapPane` | `{space.10}` | 10px |  |
| `statusBar.fontSize` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `statusBar.text` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `statusBar.hostFamily` | `{font.family.mono}` | JetBrains Mono, Menlo, monospace |  |
| `statusBar.hostColor` | `{color.text.primary}` | #202020 |  |
| `statusBar.hostWeight` | `{font.weight.semibold}` | 600 |  |
| `statusBar.divider` | `{color.border.control}` | #e0e0e0 | Button borders and vertical status separators |
| `statusBar.dividerOnGlass` | `{color.border.onGlass}` | rgba(0,0,0,0.0901961) | Vertical glass-bar divider |
| `statusBar.dividerHeight` | `{size.separatorShort}` | 12px |  |

### badge
| token | Reference | Light value | Description |
|---|---|---|---|
| `badge.fontSize` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `badge.fontSizeCompact` | `{font.size.caption}` | 11px | Keycaps, status badges, counters |
| `badge.paddingX` | `{space.8}` | 8px |  |
| `badge.paddingXCompact` | `{space.7}` | 7px |  |
| `badge.paddingY` | `{space.2}` | 2px |  |
| `badge.paddingYCompact` | `{space.1}` | 1px |  |
| `badge.radius` | `{radius.pill}` | 20px |  |
| `badge.gap` | `{space.5}` | 5px |  |
| `badge.neutralBg` | `{color.surface.control}` | #f0f0f0 | Neutral control background: icon buttons, badges, and queue icons |
| `badge.neutralText` | `{color.text.neutralBadge}` | #646464 | Neutral badge text |
| `badge.neutralBgOnGlass` | `{color.fill.quiet}` | rgba(0,0,0,0.0588235) | ⌘N chip and badges on glass |
| `badge.okBg` | `{color.success.subtle}` | #e6f6eb |  |
| `badge.okText` | `{color.success.text}` | #218358 |  |
| `badge.okDot` | `{color.success.default}` | #30a46c | Online dots and completed progress |
| `badge.okBgOnGlass` | `{color.success.onGlass}` | rgba(0,168,56,0.160784) |  |
| `badge.runBg` | `{color.accent.subtle}` | #e6f4fe | Light blue background: upload, running, notices |
| `badge.runText` | `{color.text.accentStrong}` | #0d74ce | Strong accent text |
| `badge.heightSm` | `{size.badgeSmall}` | 18px |  |
| `badge.heightMd` | `{size.badgeMedium}` | 20px |  |
| `badge.warnBg` | `{color.warning.subtle}` | #fff7c2 |  |
| `badge.warnText` | `{color.warning.textStrong}` | #ab6400 |  |
| `badge.warnDot` | `{color.warning.default}` | #ffc53d | Connecting |
| `badge.errBg` | `{color.danger.subtle}` | #feebec | Failure icon and badge backgrounds |
| `badge.errText` | `{color.danger.text}` | #ce2c31 | Failure text |
| `badge.errDot` | `{color.danger.default}` | #e5484d | Failure dots and icons |
| `badge.runDot` | `{color.accent.indicator}` | #0090ff | Accent icons and control marks |
| `badge.neutralDot` | `{color.status.offline}` | #bbbbbb | Offline dot |
| `badge.mutedBg` | `{color.surface.field}` | #f9f9f9 | Breadcrumb path field |
| `badge.mutedText` | `{color.text.tertiary}` | #646464 | Close ×, keycaps, captions |

### button
| token | Reference | Light value | Description |
|---|---|---|---|
| `button.height` | `{size.control}` | 28px |  |
| `button.radius` | `{radius.control}` | 7px |  |
| `button.paddingX` | `{space.9}` | 9px |  |
| `button.gap` | `{space.6}` | 6px |  |
| `button.fontSize` | `{font.size.body}` | 12.5px | Tabs, buttons, lists |
| `button.text` | `{color.text.strong}` | #202020 | Secondary button text |
| `button.border` | `{color.border.control}` | #e0e0e0 | Button borders and vertical status separators |
| `button.borderWidth` | `{size.divider}` | 1px |  |
| `button.primaryBg` | `{color.accent.solid}` | #0090ff | Solid accent background for controls |
| `button.primaryText` | `{color.text.onAccent}` | #ffffff |  |
| `button.bgHover` | `{color.state.hover}` | #f9f9f9 | **derived** Not specified in design |
| `button.bgPressed` | `{color.state.pressed}` | #e8e8e8 | **derived** Not specified in design |
| `button.bg` | `{color.surface.control}` | #f0f0f0 | Neutral control background: icon buttons, badges, and queue icons |
| `button.transition` | `{motion.duration.focus}` | 160ms | Focus/hover transition |
| `button.heightSm` | `{size.controlSm}` | 24px |  |
| `button.heightLg` | `{size.buttonLarge}` | 32px |  |
| `button.paddingXSm` | `{space.9}` | 9px |  |
| `button.paddingXLg` | `{space.14}` | 14px |  |
| `button.secondaryBg` | `{color.surface.control}` | #f0f0f0 | Neutral control background: icon buttons, badges, and queue icons |
| `button.secondaryBgHover` | `{color.surface.controlStrong}` | #e8e8e8 | Inline sidebar More button |
| `button.plainBgHover` | `{color.state.hover}` | #f9f9f9 | Row hover |
| `button.primaryBgHover` | `{color.accent.hover}` | #0588f0 |  |
| `button.primaryBgPressed` | `{color.accent.pressed}` | #0d74ce |  |
| `button.dangerBg` | `{color.danger.solid}` | #e5484d |  |
| `button.dangerBgHover` | `{color.danger.hover}` | #dc3e42 |  |
| `button.dangerBgPressed` | `{color.danger.pressed}` | #ce2c31 |  |
| `button.dangerText` | `{color.danger.onSolid}` | #ffffff |  |
| `button.dangerPlainText` | `{color.danger.text}` | #ce2c31 | Failure text |
| `button.dangerPlainBgHover` | `{color.danger.subtle}` | #feebec | Failure icon and badge backgrounds |
| `button.kbdGap` | `{space.6}` | 6px |  |
| `button.focusShadow` | `{shadow.controlFocus}` | 0px 0px 0px 1.5px #0588f0, 0px 0px 0px 5.5px rgba(0,144,255,0.160784) |  |

### iconButton
| token | Reference | Light value | Description |
|---|---|---|---|
| `iconButton.size` | `{size.controlMd}` | 26px |  |
| `iconButton.sizeSm` | `{size.controlSm}` | 24px |  |
| `iconButton.sizeXs` | `{size.controlXs}` | 22px |  |
| `iconButton.radius` | `{radius.controlSm}` | 6px |  |
| `iconButton.icon` | `{color.icon.default}` | #646464 |  |
| `iconButton.iconSubtle` | `{color.icon.subtle}` | #838383 |  |
| `iconButton.iconFaint` | `{color.icon.faint}` | #8d8d8d |  |
| `iconButton.bg` | `{color.surface.control}` | #f0f0f0 | Neutral control background: icon buttons, badges, and queue icons |
| `iconButton.bgHover` | `{color.state.hover}` | #f9f9f9 | **derived** Not specified in design |
| `iconButton.iconSize` | `{size.icon}` | 16px |  |
| `iconButton.stroke` | `{size.iconStroke}` | 1.75px | Lucide-style stroke width |
| `iconButton.bgPressed` | `{color.state.pressed}` | #e8e8e8 | Pressed state, absent from design |
| `iconButton.transition` | `{motion.duration.focus}` | 160ms | Focus/hover transition |
| `iconButton.bgOn` | `{color.state.pressed}` | #e8e8e8 | Pressed state, absent from design |
| `iconButton.iconOn` | `{color.text.primary}` | #202020 |  |
| `iconButton.bgFilled` | `{color.surface.control}` | #f0f0f0 | Neutral control background: icon buttons, badges, and queue icons |
| `iconButton.iconHover` | `{color.text.primary}` | #202020 |  |
| `iconButton.iconSizeSm` | `{size.iconSm}` | 14px |  |
| `iconButton.iconSizeXs` | `{size.iconXs}` | 12px |  |
| `iconButton.focusShadow` | `{shadow.controlFocus}` | 0px 0px 0px 1.5px #0588f0, 0px 0px 0px 5.5px rgba(0,144,255,0.160784) |  |

### floatButton
| token | Reference | Light value | Description |
|---|---|---|---|
| `floatButton.size` | `{size.controlLg}` | 30px |  |
| `floatButton.bg` | `{color.surface.card}` | #ffffff | Content cards, sidebar, FTP panes |
| `floatButton.shadow` | `{shadow.floatButton}` | 0px 2px 8px 0px rgba(0,0,0,0.1), 0px 0px 0px 0.5px rgba(0,0,0,0.08) | FTP transfer button between panes |
| `floatButton.icon` | `{color.text.strong}` | #202020 | Secondary button text |
| `floatButton.primaryBg` | `{color.accent.solid}` | #0090ff | Solid accent background for controls |
| `floatButton.primaryIcon` | `{color.text.onAccent}` | #ffffff |  |

### segmented
| token | Reference | Light value | Description |
|---|---|---|---|
| `segmented.bg` | `{color.surface.segmentTrack}` | #f0f0f0 | Segmented control track |
| `segmented.radius` | `{radius.control}` | 7px |  |
| `segmented.padding` | `{space.2}` | 2px |  |
| `segmented.fontSize` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `segmented.itemPaddingX` | `{space.9}` | 9px |  |
| `segmented.itemPaddingY` | `{space.2}` | 2px |  |
| `segmented.itemRadius` | `{radius.chip}` | 5px |  |
| `segmented.text` | `{color.text.muted}` | #646464 | Unselected tabs, rail icons, button icons |
| `segmented.bgOn` | `{color.surface.segmentSelected}` | #ffffff | Selected segment background |
| `segmented.textOn` | `{color.text.primary}` | #202020 |  |
| `segmented.shadowOn` | `{shadow.segment}` | 0px 1px 2px 0px rgba(0,0,0,0.08) |  |
| `segmented.transition` | `{motion.duration.focus}` | 160ms | Focus/hover transition |
| `segmented.bgHover` | `{color.state.hover}` | #f9f9f9 | Row hover |
| `segmented.countText` | `{color.text.tertiary}` | #646464 | Close ×, keycaps, captions |
| `segmented.countTextOn` | `{color.text.muted}` | #646464 | Unselected tabs, rail icons, button icons |
| `segmented.itemHeightMd` | `{size.segmentedItem}` | 24px |  |
| `segmented.heightSm` | `{size.controlSm}` | 24px |  |

### breadcrumb
| token | Reference | Light value | Description |
|---|---|---|---|
| `breadcrumb.height` | `{size.controlMd}` | 26px |  |
| `breadcrumb.radius` | `{radius.controlSm}` | 6px |  |
| `breadcrumb.bg` | `{color.surface.field}` | #f9f9f9 | Breadcrumb path field |
| `breadcrumb.bgOnGlass` | `{color.fill.quieter}` | rgba(0,0,0,0.0235294) | Breadcrumbs on glass |
| `breadcrumb.paddingX` | `{space.8}` | 8px |  |
| `breadcrumb.gap` | `{space.3}` | 3px |  |
| `breadcrumb.text` | `{color.text.muted}` | #646464 | Unselected tabs, rail icons, button icons |
| `breadcrumb.current` | `{color.text.primary}` | #202020 |  |
| `breadcrumb.separator` | `{color.text.placeholder}` | #8d8d8d | Breadcrumb separator |
| `breadcrumb.iconSize` | `{size.iconXs}` | 12px |  |

### fileList
| token | Reference | Light value | Description |
|---|---|---|---|
| `fileList.headerHeight` | `{size.listRow}` | 30px |  |
| `fileList.headerText` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `fileList.headerSize` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `fileList.headerBorder` | `{color.border.divider}` | #f0f0f0 | Header and table-header bottom lines |
| `fileList.rowHeight` | `{size.listRow}` | 30px |  |
| `fileList.rowRadius` | `{radius.controlSm}` | 6px |  |
| `fileList.rowPaddingX` | `{space.8}` | 8px |  |
| `fileList.rowGap` | `{space.2}` | 2px |  |
| `fileList.fontSize` | `{font.size.body}` | 12.5px | Tabs, buttons, lists |
| `fileList.zebra` | `{color.surface.zebra}` | #f9f9f9 | Alternating list rows |
| `fileList.bgSelected` | `{color.state.selectedAccent}` | #d5efff | Selected row in the focused pane and focused catalog item |
| `fileList.textSelected` | `{color.text.selectedAccent}` | #0d74ce | Selected row text in the focused pane |
| `fileList.meta` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `fileList.fileIcon` | `{color.icon.subtle}` | #838383 |  |
| `fileList.folderIcon` | `{color.icon.folder}` | #0090ff |  |
| `fileList.folderFill` | `{color.icon.folderFill}` | #d5efff |  |
| `fileList.paneHeaderHeight` | `{size.fileHeader}` | 40px |  |
| `fileList.headerBg` | `{color.surface.card}` | #ffffff | Content cards, sidebar, FTP panes |
| `fileList.columnGap` | `{space.16}` | 16px |  |
| `fileList.nameMinWidth` | `{size.tableNameMinWidth}` | 160px |  |
| `fileList.zebraOnGlass` | `{color.glass.zebra}` | rgba(0,0,0,0.0235294) | Alternating list-row tint inside frosted cards |

### progress
| token | Reference | Light value | Description |
|---|---|---|---|
| `progress.height` | `{size.progress}` | 5px |  |
| `progress.radius` | `{radius.bar}` | 3px |  |
| `progress.track` | `{color.border.subtle}` | #f0f0f0 | Inner dividers: sidebar footer, status bars, progress tracks |
| `progress.fill` | `{color.accent.default}` | #0090ff | Radix Blue step 9, the unmodified accent |
| `progress.fillNeutral` | `{color.fill.strong}` | #202020 | Neutral progress fill |
| `progress.fillPaused` | `{color.status.paused}` | #bbbbbb | Paused progress |
| `progress.fillDone` | `{color.success.default}` | #30a46c | Online dots and completed progress |
| `progress.heightMeter` | `{size.meterHeight}` | 4px |  |
| `progress.meterFill` | `{color.accent.default}` | #0090ff | Radix Blue step 9, the unmodified accent |
| `progress.meterWarnAt` | `{size.meterWarnRatio}` | 0.7 |  |
| `progress.meterCritAt` | `{size.meterCriticalRatio}` | 0.9 |  |
| `progress.fillError` | `{color.danger.default}` | #e5484d | Failure dots and icons |

### tooltip
| token | Reference | Light value | Description |
|---|---|---|---|
| `tooltip.bg` | `{color.tooltip.bg}` | rgba(32,32,32,0.921569) |  |
| `tooltip.text` | `{color.tooltip.text}` | #ffffff |  |
| `tooltip.kbd` | `{color.tooltip.kbd}` | rgba(255,255,255,0.7) |  |
| `tooltip.fontSize` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `tooltip.paddingX` | `{space.8}` | 8px |  |
| `tooltip.paddingY` | `{space.4}` | 4px |  |
| `tooltip.radius` | `{radius.controlSm}` | 6px |  |
| `tooltip.shadow` | `{shadow.tooltip}` | 0px 4px 12px 0px rgba(0,0,0,0.18) |  |
| `tooltip.arrow` | `{space.4}` | 4px |  |
| `tooltip.maxWidth` | `{size.tooltipMaxWidth}` | 320px | Maximum tooltip width |
| `tooltip.offset` | `{space.6}` | 6px |  |
| `tooltip.railOffset` | `{space.8}` | 8px |  |

### menu
| token | Reference | Light value | Description |
|---|---|---|---|
| `menu.bg` | `{color.surface.raised}` | #ffffff | **derived** Menu derived from raised/dragged surfaces, absent from design |
| `menu.radius` | `{radius.lift}` | 9px | **derived** Menu derived from raised/dragged surfaces, absent from design |
| `menu.shadow` | `{shadow.lift}` | 0px 0px 0px 0.5px rgba(0,0,0,0.1), 0px 10px 28px 0px rgba(0,0,0,0.16), 0px 2px 6px 0px rgba(0,0,0,0.08) | **derived** Menu derived from raised/dragged surfaces, absent from design |
| `menu.itemHeight` | `{size.control}` | 28px | **derived** Menu derived from raised/dragged surfaces, absent from design |
| `menu.itemRadius` | `{radius.controlSm}` | 6px | **derived** Menu derived from raised/dragged surfaces, absent from design |
| `menu.itemPaddingX` | `{space.8}` | 8px | **derived** Menu derived from raised/dragged surfaces, absent from design |
| `menu.itemHover` | `{color.state.hover}` | #f9f9f9 | **derived** Menu derived from raised/dragged surfaces, absent from design |
| `menu.itemHoverText` | `{color.text.primary}` | #202020 | **derived** Menu derived from raised/dragged surfaces, absent from design |
| `menu.fontSize` | `{font.size.body}` | 12.5px | **derived** Menu derived from raised/dragged surfaces, absent from design |
| `menu.separator` | `{color.border.subtle}` | #f0f0f0 | **derived** Menu derived from raised/dragged surfaces, absent from design |
| `menu.bgOnGlass` | `{color.glass.popupBg}` | rgba(255,255,255,0.91) | **derived** Menu derived from raised/dragged surfaces, absent from design |
| `menu.blur` | `{glass.popupBlur}` | 24px | **derived** Menu derived from raised/dragged surfaces, absent from design |
| `menu.shadowOnGlass` | `{shadow.popupGlass}` | inset 0px 0px 0px 0.5px rgba(255,255,255,0.85), 0px 0px 0px 0.5px rgba(0,0,0,0.1), 0px 10px 28px 0px rgba(0,0,0,0.14), 0px 2px 6px 0px rgba(0,0,0,0.07) | **derived** Menu derived from raised/dragged surfaces, absent from design |
| `menu.itemHoverOnGlass` | `{color.glass.rowHover}` | rgba(0,0,0,0.0588235) | **derived** Menu derived from raised/dragged surfaces, absent from design |
| `menu.dangerHoverOnGlass` | `{color.glass.dangerHover}` | rgba(255,0,8,0.141176) | **derived** Menu derived from raised/dragged surfaces, absent from design |
| `menu.dangerTextOnGlass` | `{color.glass.dangerText}` | #641723 | **derived** Menu derived from raised/dragged surfaces, absent from design |

### floatPill
| token | Reference | Light value | Description |
|---|---|---|---|
| `floatPill.bg` | `{color.glass.float}` | rgba(255,255,255,0.7) | Floating scroll-to-bottom capsule |
| `floatPill.blur` | `{glass.float.blur}` | 16px |  |
| `floatPill.saturate` | `{glass.float.saturate}` | 1.5 |  |
| `floatPill.shadow` | `{shadow.float}` | 0px 0px 0px 0.5px rgba(0,0,0,0.1), 0px 4px 12px 0px rgba(0,0,0,0.08) | Floating capsule |
| `floatPill.radius` | `{radius.pill}` | 20px |  |
| `floatPill.text` | `{color.text.strong}` | #202020 | Secondary button text |
| `floatPill.fontSize` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `floatPill.paddingLeft` | `{space.8}` | 8px |  |
| `floatPill.paddingRight` | `{space.10}` | 10px |  |
| `floatPill.paddingY` | `{space.4}` | 4px |  |

### dragLift
| token | Reference | Light value | Description |
|---|---|---|---|
| `dragLift.threshold` | `{motion.drag.threshold}` | 4px | Movement threshold in px |
| `dragLift.holdDelay` | `{motion.duration.hold}` | 150ms | Pick up after long press |
| `dragLift.scale` | `{motion.drag.liftScale}` | 1.03 |  |
| `dragLift.bg` | `{color.surface.raised}` | #ffffff | Raised surfaces: menus, dragged cards, and previews |
| `dragLift.radius` | `{radius.lift}` | 9px |  |
| `dragLift.shadow` | `{shadow.lift}` | 0px 0px 0px 0.5px rgba(0,0,0,0.1), 0px 10px 28px 0px rgba(0,0,0,0.16), 0px 2px 6px 0px rgba(0,0,0,0.08) | Dragged card |
| `dragLift.stackShadow` | `{shadow.liftStack}` | 0px 0px 0px 0.5px rgba(0,0,0,0.08), 0px 4px 10px 0px rgba(0,0,0,0.06) | Stacked multiselection cards |
| `dragLift.stackOffset` | `{space.5}` | 5px |  |
| `dragLift.stackInset` | `{space.6}` | 6px |  |
| `dragLift.stackBackOpacity` | `{opacity.liftStackBack}` | 0.8 |  |
| `dragLift.liftDuration` | `{motion.duration.lift}` | 120ms | Pick up |
| `dragLift.sourceOpacity` | `{opacity.dragSource}` | 0.4 | Source row after dragging away while collapsed |
| `dragLift.stackBg` | `{color.surface.liftStack}` | #f9f9f9 |  |
| `dragLift.standardScale` | `{motion.drag.standardScale}` | 1.02 |  |
| `dragLift.standardRotation` | `{motion.drag.standardRotation}` | -0.6 |  |

### dropIndicator
| token | Reference | Light value | Description |
|---|---|---|---|
| `dropIndicator.placeholderBg` | `{color.fill.placeholder}` | rgba(0,0,0,0.0235294) | Drag placeholder |
| `dropIndicator.placeholderShadow` | `{shadow.placeholder}` | inset 0px 0px 0px 1px rgba(0,0,0,0.05) |  |
| `dropIndicator.placeholderAccentBg` | `{color.accent.tint06}` | rgba(0,144,255,0.0588235) | Accepting drop placeholder background |
| `dropIndicator.placeholderAccentShadow` | `{shadow.placeholderAccent}` | inset 0px 0px 0px 1px rgba(0,144,255,0.278431) |  |
| `dropIndicator.lineColor` | `{color.accent.indicator}` | #0090ff | **derived** MyGo ListState.Reorder insertion line |
| `dropIndicator.lineHeight` | `{size.dropLine}` | 2px | **derived** Same as above |
| `dropIndicator.zoneBorder` | `{color.accent.indicator}` | #0090ff | Accent icons and control marks |
| `dropIndicator.zoneBorderWidth` | `{size.focusRing}` | 1.5px | Focus-ring / dashed drop-frame width |
| `dropIndicator.zoneBg` | `{color.accent.tint035}` | rgba(0,144,255,0.0352941) | Drop-area background |
| `dropIndicator.zoneRadius` | `{radius.dropZone}` | 8px |  |
| `dropIndicator.hintBg` | `{color.accent.subtle}` | #e6f4fe | Light blue background: upload, running, notices |
| `dropIndicator.hintText` | `{color.text.accentStrong}` | #0d74ce | Strong accent text |
| `dropIndicator.flashBg` | `{color.accent.tint10}` | rgba(0,144,255,0.101961) | New-output badge / flash |
| `dropIndicator.flashShadow` | `{shadow.flash}` | inset 0px 0px 0px 1px rgba(0,144,255,0.180392) | Drop-flash inner border |
| `dropIndicator.flashDuration` | `{motion.duration.flash}` | 600ms | Drop flash |
| `dropIndicator.flashEasing` | `{motion.easing.out}` | cubic-bezier(0,0,0.58,1) |  |
| `dropIndicator.autoScrollZone` | `{motion.drag.autoScrollZone}` | 48px |  |
| `dropIndicator.autoScrollMax` | `{motion.drag.autoScrollMax}` | 900 | px/s, t² curve |
| `dropIndicator.autoScrollTint` | `{color.accent.tint13}` | rgba(0,144,255,0.129412) | Auto-scroll zone gradient |
| `dropIndicator.autoScrollEdge` | `{color.accent.tint50}` | rgba(0,144,255,0.501961) | Auto-scroll zone edge |

### dragGhost
| token | Reference | Light value | Description |
|---|---|---|---|
| `dragGhost.bg` | `{color.surface.raised}` | #ffffff | Raised surfaces: menus, dragged cards, and previews |
| `dragGhost.radius` | `{radius.dropZone}` | 8px |  |
| `dragGhost.shadow` | `{shadow.ghost}` | 0px 8px 24px 0px rgba(0,0,0,0.12), 0px 0px 0px 0.5px rgba(0,0,0,0.08) | FTP drag ghost |
| `dragGhost.paddingLeft` | `{space.10}` | 10px |  |
| `dragGhost.paddingRight` | `{space.12}` | 12px |  |
| `dragGhost.paddingY` | `{space.7}` | 7px |  |
| `dragGhost.fontSize` | `{font.size.body}` | 12.5px | Tabs, buttons, lists |
| `dragGhost.countBg` | `{color.accent.solid}` | #0090ff | Solid accent background for controls |
| `dragGhost.countText` | `{color.text.onAccent}` | #ffffff |  |
| `dragGhost.countSize` | `{font.size.caption2}` | 10.5px | ⌘N chip and count capsules |
| `dragGhost.width` | `{size.dragPreviewWidth}` | 220px |  |
| `dragGhost.height` | `{size.dragPreviewHeight}` | 140px |  |
| `dragGhost.headerHeight` | `{size.control}` | 28px |  |
| `dragGhost.lineHeight` | `{size.previewLineHeight}` | 6px |  |
| `dragGhost.lineRadius` | `{radius.bar}` | 3px |  |
| `dragGhost.lineColor` | `{color.fill.skeleton}` | #e8e8e8 |  |
| `dragGhost.lineLong` | `{size.previewLineLong}` | 0.78 |  |
| `dragGhost.lineMedium` | `{size.previewLineMedium}` | 0.6 |  |
| `dragGhost.lineShort` | `{size.previewLineShort}` | 0.45 |  |

### reorderMotion
| token | Reference | Light value | Description |
|---|---|---|---|
| `reorderMotion.displace` | `{motion.spring.displace}` | stiffness 420 · damping 34 | Displacement (approximately Snappy, 220ms) |
| `reorderMotion.drop` | `{motion.spring.drop}` | duration 320ms · bounce 0.15 | Drop |
| `reorderMotion.cancel` | `{motion.spring.smooth}` | duration 300ms · bounce 0 | Cancel / smooth (ui.Smooth) |
| `reorderMotion.groupCollapse` | `{motion.duration.collapse}` | 180ms | Collapse all groups while dragging a group |
| `reorderMotion.groupRestore` | `{motion.duration.restore}` | 220ms | Restore expansion |
| `reorderMotion.tabDisplace` | `{motion.spring.displace}` | stiffness 420 · damping 34 | **derived** Tab/pane drag reuses sidebar parameters where not separately designed |
| `reorderMotion.paneDisplace` | `{motion.spring.displace}` | stiffness 420 · damping 34 | **derived** Same as above |
| `reorderMotion.paneDrop` | `{motion.spring.drop}` | duration 320ms · bounce 0.15 | **derived** Same as above |

### desktop
| token | Reference | Light value | Description |
|---|---|---|---|
| `desktop.windowWidth` | `{size.windowWidth}` | 1180px |  |
| `desktop.windowHeight` | `{size.windowHeight}` | 780px |  |
| `desktop.windowMinWidth` | `{size.windowMinWidth}` | 1000px |  |
| `desktop.windowMinHeight` | `{size.windowMinHeight}` | 640px |  |
| `desktop.trafficLightY` | `{size.trafficLightY}` | 17px |  |
| `desktop.siderMinWidth` | `{size.siderMinWidth}` | 236px |  |
| `desktop.siderMaxWidth` | `{size.siderMaxWidth}` | 320px |  |
| `desktop.paneMinWidth` | `{size.paneMinWidth}` | 280px |  |
| `desktop.paneMinHeight` | `{size.paneMinHeight}` | 160px |  |
| `desktop.dragPreviewWidth` | `{size.dragPreviewWidth}` | 220px |  |
| `desktop.dragPreviewHeight` | `{size.dragPreviewHeight}` | 140px |  |
| `desktop.tabDetachDistance` | `{size.tabDetachDistance}` | 8px |  |
| `desktop.dragGrabX` | `{size.dragGrabX}` | 30px |  |
| `desktop.dragGrabY` | `{size.dragGrabY}` | 18px |  |
| `desktop.paneEnterOffset` | `{size.paneEnterOffset}` | 12px |  |
| `desktop.dividerHandleWidth` | `{size.dividerHandleWidth}` | 3px |  |
| `desktop.dividerHandleHeight` | `{size.dividerHandleHeight}` | 28px |  |
| `desktop.dividerKeyboardStep` | `{size.dividerKeyboardStep}` | 8px |  |
| `desktop.previewInset` | `{size.previewInset}` | 4px |  |
| `desktop.dragRotation` | `{opacity.dragRotation}` | -1 |  |
| `desktop.dragOpacity` | `{opacity.dragPreview}` | 0.9 |  |
| `desktop.previewHeaderOpacity` | `{opacity.previewHeader}` | 0.96 |  |
| `desktop.paneCloseScale` | `{opacity.paneCloseScale}` | 0.97 |  |
| `desktop.dropEdgeRatio` | `{opacity.dropEdgeRatio}` | 0.3 |  |
| `desktop.frameInterval` | `{motion.duration.frameInterval}` | 16ms |  |
| `desktop.zoomDuration` | `{motion.duration.zoom}` | 240ms |  |
| `desktop.paneEnterDuration` | `{motion.duration.paneEnter}` | 220ms |  |
| `desktop.paneCloseDuration` | `{motion.duration.paneClose}` | 160ms |  |
| `desktop.dividerFadeDuration` | `{motion.duration.dividerFade}` | 120ms |  |
| `desktop.sidebarDuration` | `{motion.duration.sidebar}` | 220ms |  |
| `desktop.instantDuration` | `{motion.duration.instantNonzero}` | 1e-06ms | 1 ns: MyGo zero Animation selects a default spring |
| `desktop.zoomSpring` | `{motion.spring.zoom}` | duration 240ms · bounce 0 |  |
| `desktop.motionEasing` | `{motion.easing.pane}` | cubic-bezier(0.2,0.8,0.2,1) |  |
| `desktop.dividerHandleColor` | `{color.status.dividerHandle}` | #bbbbbb |  |
| `desktop.dividerHandleRadius` | `{size.focusRing}` | 1.5px | Focus-ring / dashed drop-frame width |
| `desktop.trafficLightX` | `{space.12}` | 12px |  |
| `desktop.siderKeyboardStep` | `{space.10}` | 10px |  |
| `desktop.railHover` | `{color.state.railHover}` | rgba(0,0,0,0.0588235) |  |
| `desktop.railPressed` | `{color.state.railPressed}` | rgba(0,0,0,0.121569) |  |
| `desktop.danger` | `{color.status.danger}` | #ce2c31 |  |

### scrollbar
| token | Reference | Light value | Description |
|---|---|---|---|
| `scrollbar.holdDuration` | `{motion.duration.scrollbarHold}` | 700ms |  |
| `scrollbar.fadeDuration` | `{motion.duration.scrollbarFade}` | 180ms |  |
| `scrollbar.minThumb` | `{size.scrollbarMinThumb}` | 24px |  |
| `scrollbar.trackWidth` | `{space.12}` | 12px |  |
| `scrollbar.thumbWidth` | `{space.6}` | 6px |  |
| `scrollbar.thumbInset` | `{space.3}` | 3px |  |
| `scrollbar.endInset` | `{space.2}` | 2px |  |
| `scrollbar.revealZone` | `{size.scrollbarRevealZone}` | 24px |  |
| `scrollbar.color` | `{color.status.scrollbar}` | rgba(32,32,32,0.321569) |  |
| `scrollbar.gestureGap` | `{motion.duration.scrollGesture}` | 300ms | Maximum gap between events in one scroll gesture |

### dialog
| token | Reference | Light value | Description |
|---|---|---|---|
| `dialog.hostWidth` | `{size.hostDialogWidth}` | 340px |  |
| `dialog.groupWidth` | `{size.groupDialogWidth}` | 320px |  |
| `dialog.portWidth` | `{size.portFieldWidth}` | 90px |  |
| `dialog.titleSize` | `{size.dialogTitleSize}` | 18px |  |
| `dialog.bg` | `{color.surface.raised}` | #ffffff | Raised surfaces: menus, dragged cards, and previews |
| `dialog.backdrop` | `{color.overlay.backdrop}` | rgba(0,0,0,0.4) | Dialog backdrop |
| `dialog.shadow` | `{shadow.dialog}` | 0px 10px 30px 0px rgba(0,0,0,0.3) | Dialog shadow |
| `dialog.radius` | `{radius.card}` | 10px |  |
| `dialog.padding` | `{space.20}` | 20px |  |
| `dialog.gap` | `{space.12}` | 12px |  |
| `dialog.viewportInset` | `{space.20}` | 20px |  |

### stats
| token | Reference | Light value | Description |
|---|---|---|---|
| `stats.headerHeight` | `{size.statsHeaderHeight}` | 44px |  |
| `stats.chartHeight` | `{size.statsChartHeight}` | 44px | CPU trend chart |
| `stats.chartStroke` | `{size.statsChartStroke}` | 1.3px |  |
| `stats.sectionGap` | `{size.statsSectionGap}` | 18px |  |
| `stats.netChartHeight` | `{size.statsNetChartHeight}` | 20px | Upload/download mini trends |
| `stats.valueLarge` | `{size.statsValueLarge}` | 28px | Main CPU value |
| `stats.processBar` | `{color.accent.tint10}` | rgba(0,144,255,0.101961) | New-output badge / flash |
| `stats.processRadius` | `{radius.controlSm}` | 6px |  |
| `stats.skeleton` | `{color.border.subtle}` | #f0f0f0 | Inner dividers: sidebar footer, status bars, progress tracks |
| `stats.shimmer` | `{color.fill.shimmer}` | #f9f9f9 | Skeleton shimmer highlight |
| `stats.shimmerPeriod` | `{motion.duration.shimmer}` | 1400ms | One skeleton shimmer cycle |
| `stats.skeletonLine` | `{size.statsSkeletonLine}` | 10px | Top-process skeleton bars |
| `stats.beatDuration` | `{motion.duration.liveBeat}` | 900ms | Live status pulse per sample |
| `stats.beatScale` | `{opacity.liveBeatScale}` | 1.35 | Initial scale of the live status pulse |
| `stats.beatEasing` | `{motion.easing.out}` | cubic-bezier(0,0,0.58,1) |  |

### catalog
| token | Reference | Light value | Description |
|---|---|---|---|
| `catalog.rowHeight` | `{size.catalogRowHeight}` | 40px |  |
| `catalog.listPaddingX` | `{space.8}` | 8px |  |
| `catalog.listPaddingY` | `{space.2}` | 2px |  |
| `catalog.rowGap` | `{space.2}` | 2px |  |
| `catalog.groupGap` | `{space.10}` | 10px |  |

### protocolIcon
| token | Reference | Light value | Description |
|---|---|---|---|
| `protocolIcon.size` | `{size.osLogo}` | 26px |  |
| `protocolIcon.radius` | `{radius.control}` | 7px |  |
| `protocolIcon.glyph` | `{size.osGlyph}` | 15px |  |
| `protocolIcon.sftpBg` | `{color.protocol.sftpBg}` | #e6f4fe | SFTP icon tile background |
| `protocolIcon.sftpGlyph` | `{color.protocol.sftpGlyph}` | #0d74ce | SFTP glyph |
| `protocolIcon.ftpBg` | `{color.protocol.ftpBg}` | #f0f0f0 | FTP icon tile background |
| `protocolIcon.ftpGlyph` | `{color.protocol.ftpGlyph}` | #646464 | FTP glyph |

### connectionIndicator
| token | Reference | Light value | Description |
|---|---|---|---|
| `connectionIndicator.offline` | `{color.status.offline}` | #bbbbbb | Offline dot |
| `connectionIndicator.connected` | `{color.success.default}` | #30a46c | Online dots and completed progress |
| `connectionIndicator.connectedHalo` | `{color.success.halo}` | rgba(0,168,56,0.160784) | 3px online-dot halo |
| `connectionIndicator.connecting` | `{color.warning.default}` | #ffc53d | Connecting |
| `connectionIndicator.connectingHalo` | `{color.warning.halo}` | rgba(255,222,0,0.239216) |  |
| `connectionIndicator.halo` | `{size.dotHalo}` | 3px |  |
| `connectionIndicator.stageDuration` | `{motion.duration.connectionStage}` | 300ms | Duration of each demo SSH connection phase |

### paneToggle
| token | Reference | Light value | Description |
|---|---|---|---|
| `paneToggle.size` | `{size.controlMd}` | 26px |  |
| `paneToggle.radius` | `{radius.controlSm}` | 6px |  |
| `paneToggle.icon` | `{color.text.muted}` | #646464 | Unselected tabs, rail icons, button icons |
| `paneToggle.bgHover` | `{color.state.hover}` | #f9f9f9 | Row hover |
| `paneToggle.bgOn` | `{color.state.pressed}` | #e8e8e8 | Pressed state, absent from design |
| `paneToggle.iconOn` | `{color.text.primary}` | #202020 |  |
| `paneToggle.transition` | `{motion.duration.focus}` | 160ms | Focus/hover transition |

### filePaneFocus
| token | Reference | Light value | Description |
|---|---|---|---|
| `filePaneFocus.labelBgActive` | `{color.accent.subtle}` | #e6f4fe | Light blue background: upload, running, notices |
| `filePaneFocus.labelTextActive` | `{color.text.accentStrong}` | #0d74ce | Strong accent text |
| `filePaneFocus.labelWeightActive` | `{font.weight.semibold}` | 600 |  |
| `filePaneFocus.labelTextInactive` | `{color.text.muted}` | #646464 | Unselected tabs, rail icons, button icons |
| `filePaneFocus.labelWeightInactive` | `{font.weight.medium}` | 500 |  |
| `filePaneFocus.labelPaddingX` | `{space.8}` | 8px |  |
| `filePaneFocus.labelRadius` | `{radius.controlSm}` | 6px |  |
| `filePaneFocus.selBgActive` | `{color.state.selectedAccent}` | #d5efff | Selected row in the focused pane and focused catalog item |
| `filePaneFocus.selTextActive` | `{color.text.selectedAccent}` | #0d74ce | Selected row text in the focused pane |
| `filePaneFocus.selBgInactive` | `{color.state.rowSelected}` | #e8e8e8 | Selected row in an unfocused pane |
| `filePaneFocus.selTextInactive` | `{color.text.primary}` | #202020 |  |
| `filePaneFocus.transition` | `{motion.duration.focus}` | 160ms | Focus/hover transition |
| `filePaneFocus.borderFocused` | `{color.focus.ring}` | #0588f0 | Keyboard and pane focus outline |
| `filePaneFocus.borderWidthFocused` | `{size.focusRing}` | 1.5px | Focus-ring / dashed drop-frame width |

### FTPSplit
| token | Reference | Light value | Description |
|---|---|---|---|
| `FTPSplit.gutter` | `{space.8}` | 8px |  |
| `FTPSplit.expand` | `{motion.spring.displace}` | stiffness 420 · damping 34 | Displacement (approximately Snappy, 220ms) |
| `FTPSplit.revealOpacityFrom` | `{opacity.revealFrom}` | 0.6 | Initial opacity when expanding the local pane |
| `FTPSplit.crossfade` | `{motion.duration.focus}` | 160ms | Focus/hover transition |
| `FTPSplit.minLocal` | `{size.paneMinLocal}` | 320px |  |
| `FTPSplit.minRemote` | `{size.paneMinRemote}` | 420px |  |
| `FTPSplit.defaultRatio` | `{opacity.splitDefaultRatio}` | 0.5 |  |
| `FTPSplit.gripW` | `{space.4}` | 4px |  |
| `FTPSplit.gripH` | `{size.splitGripHeight}` | 32px |  |
| `FTPSplit.grip` | `{color.text.placeholder}` | #8d8d8d | Breadcrumb separator |
| `FTPSplit.gripActive` | `{color.accent.indicator}` | #0090ff | Accent icons and control marks |

### transferCapsule
| token | Reference | Light value | Description |
|---|---|---|---|
| `transferCapsule.height` | `{size.controlXs}` | 22px |  |
| `transferCapsule.radius` | `{radius.pill}` | 20px |  |
| `transferCapsule.bg` | `{color.fill.quiet}` | rgba(0,0,0,0.0588235) | ⌘N chip and badges on glass |
| `transferCapsule.bgHover` | `{color.fill.quietHover}` | rgba(0,0,0,0.0901961) | Transfer capsule hover |
| `transferCapsule.bgOpen` | `{color.accent.subtle}` | #e6f4fe | Light blue background: upload, running, notices |
| `transferCapsule.textOpen` | `{color.text.accentStrong}` | #0d74ce | Strong accent text |
| `transferCapsule.text` | `{color.text.muted}` | #646464 | Unselected tabs, rail icons, button icons |
| `transferCapsule.arrow` | `{color.accent.indicator}` | #0090ff | Accent icons and control marks |
| `transferCapsule.barWidth` | `{size.capsuleBarWidth}` | 32px |  |
| `transferCapsule.barHeight` | `{size.capsuleBarHeight}` | 3px |  |
| `transferCapsule.barTrack` | `{color.accent.tint15}` | rgba(0,144,255,0.14902) | Progress track during auto-expansion |
| `transferCapsule.barFill` | `{color.accent.indicator}` | #0090ff | Accent icons and control marks |
| `transferCapsule.doneArrow` | `{color.success.default}` | #30a46c | Online dots and completed progress |
| `transferCapsule.doneFill` | `{color.success.default}` | #30a46c | Online dots and completed progress |
| `transferCapsule.error` | `{color.danger.text}` | #ce2c31 | Failure text |
| `transferCapsule.enter` | `{motion.spring.smooth}` | duration 300ms · bounce 0 | Cancel / smooth (ui.Smooth) |
| `transferCapsule.exit` | `{motion.duration.exit}` | 120ms | Overlay exit and capsule fade |
| `transferCapsule.enterScale` | `{opacity.capsuleEnterScale}` | 0.9 |  |
| `transferCapsule.paddingLeft` | `{space.7}` | 7px |  |
| `transferCapsule.paddingRight` | `{space.9}` | 9px |  |
| `transferCapsule.gap` | `{space.6}` | 6px |  |
| `transferCapsule.paddingX` | `{space.8}` | 8px |  |
| `transferCapsule.paddingY` | `{space.2}` | 2px |  |
| `transferCapsule.fontSize` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `transferCapsule.weight` | `{font.weight.medium}` | 500 |  |
| `transferCapsule.speedInterval` | `{motion.duration.autoExpand}` | 500ms | Expand automatically on hover |

### transferPopover
| token | Reference | Light value | Description |
|---|---|---|---|
| `transferPopover.width` | `{size.popover}` | 384px |  |
| `transferPopover.radius` | `{radius.popover}` | 12px |  |
| `transferPopover.bg` | `{color.glass.float}` | rgba(255,255,255,0.7) | Floating scroll-to-bottom capsule |
| `transferPopover.blur` | `{glass.float.blur}` | 16px |  |
| `transferPopover.saturate` | `{glass.float.saturate}` | 1.5 |  |
| `transferPopover.shadow` | `{shadow.popover}` | 0px 0px 0px 0.5px rgba(0,0,0,0.1), 0px 10px 28px 0px rgba(0,0,0,0.12), 0px 2px 6px 0px rgba(0,0,0,0.06), inset 0px 0.5px 0px 0px rgba(255,255,255,0.9) | Transfer overlay |
| `transferPopover.offset` | `{space.8}` | 8px |  |
| `transferPopover.enter` | `{motion.spring.smooth}` | duration 300ms · bounce 0 | Cancel / smooth (ui.Smooth) |
| `transferPopover.exit` | `{motion.duration.exit}` | 120ms | Overlay exit and capsule fade |
| `transferPopover.enterScale` | `{opacity.popoverEnterScale}` | 0.96 |  |
| `transferPopover.enterY` | `{space.6}` | 6px |  |
| `transferPopover.padding` | `{space.6}` | 6px |  |
| `transferPopover.headerHeight` | `{size.transferPopoverHeader}` | 32px |  |
| `transferPopover.maxRows` | `{size.transferPopoverMaxRows}` | 6 |  |
| `transferPopover.dismissY` | `{space.24}` | 24px |  |
| `transferPopover.rowHeight` | `{size.queueRow}` | 56px |  |
| `transferPopover.exitY` | `{space.24}` | 24px |  |

### transferDock
| token | Reference | Light value | Description |
|---|---|---|---|
| `transferDock.bg` | `{color.surface.card}` | #ffffff | Content cards, sidebar, FTP panes |
| `transferDock.radius` | `{radius.card}` | 10px |  |
| `transferDock.headerHeight` | `{size.dockHeader}` | 42px |  |
| `transferDock.rowHeight` | `{size.dockRow}` | 50px |  |
| `transferDock.maxRows` | `{size.transferDockMaxRows}` | 5 |  |
| `transferDock.grow` | `{motion.spring.smooth}` | duration 300ms · bounce 0 | Cancel / smooth (ui.Smooth) |
| `transferDock.collapse` | `{motion.spring.smooth}` | duration 300ms · bounce 0 | Cancel / smooth (ui.Smooth) |
| `transferDock.concurrency` | `{size.transferConcurrency}` | 3 |  |
| `transferDock.progressWidth` | `{size.transferProgressWidth}` | 180px |  |
| `transferDock.compactBreakpoint` | `{size.fileCompactWidth}` | 720px |  |

### transferRow
| token | Reference | Light value | Description |
|---|---|---|---|
| `transferRow.upBg` | `{color.accent.subtle}` | #e6f4fe | Light blue background: upload, running, notices |
| `transferRow.upIcon` | `{color.accent.indicator}` | #0090ff | Accent icons and control marks |
| `transferRow.downBg` | `{color.surface.control}` | #f0f0f0 | Neutral control background: icon buttons, badges, and queue icons |
| `transferRow.downIcon` | `{color.text.muted}` | #646464 | Unselected tabs, rail icons, button icons |
| `transferRow.doneBg` | `{color.success.subtle}` | #e6f6eb |  |
| `transferRow.doneIcon` | `{color.success.text}` | #218358 |  |
| `transferRow.errBg` | `{color.danger.subtle}` | #feebec | Failure icon and badge backgrounds |
| `transferRow.errIcon` | `{color.danger.text}` | #ce2c31 | Failure text |
| `transferRow.speedText` | `{color.text.accent}` | #0d74ce | Blue text: badges, notices, highlighted groups |
| `transferRow.errorText` | `{color.danger.text}` | #ce2c31 | Failure text |
| `transferRow.runBg` | `{color.accent.subtle}` | #e6f4fe | Light blue background: upload, running, notices |
| `transferRow.runText` | `{color.text.accentStrong}` | #0d74ce | Strong accent text |
| `transferRow.runDot` | `{color.accent.indicator}` | #0090ff | Accent icons and control marks |
| `transferRow.pausedBg` | `{color.surface.control}` | #f0f0f0 | Neutral control background: icon buttons, badges, and queue icons |
| `transferRow.pausedText` | `{color.text.muted}` | #646464 | Unselected tabs, rail icons, button icons |
| `transferRow.pausedDot` | `{color.status.paused}` | #bbbbbb | Paused progress |
| `transferRow.doneBadgeBg` | `{color.success.subtle}` | #e6f6eb |  |
| `transferRow.doneBadgeText` | `{color.success.text}` | #218358 |  |
| `transferRow.doneDot` | `{color.success.default}` | #30a46c | Online dots and completed progress |
| `transferRow.errBadgeBg` | `{color.danger.subtle}` | #feebec | Failure icon and badge backgrounds |
| `transferRow.errBadgeText` | `{color.danger.text}` | #ce2c31 | Failure text |
| `transferRow.errDot` | `{color.danger.default}` | #e5484d | Failure dots and icons |
| `transferRow.progressWidth` | `{size.transferProgressWidth}` | 180px | **derived** FTP v3 docked transfer-progress width |
| `transferRow.speedWidth` | `{size.transferSpeedWidth}` | 120px | **derived** FTP v3 docked transfer-speed width |
| `transferRow.statusWidth` | `{size.transferStatusWidth}` | 80px | **derived** FTP v3 fixed docked transfer-status width |
| `transferRow.nameMinWidth` | `{size.transferNameMinWidth}` | 120px | **derived** FTP v3 minimum transfer-name width |
| `transferRow.nameSize` | `{font.size.body}` | 12.5px | Tabs, buttons, lists |
| `transferRow.pathSize` | `{font.size.caption}` | 11px | Keycaps, status badges, counters |
| `transferRow.rowHeight` | `{size.queueRow}` | 56px |  |
| `transferRow.detailSize` | `{font.size.caption}` | 11px | Keycaps, status badges, counters |
| `transferRow.progressHeight` | `{size.progress}` | 5px |  |
| `transferRow.gap` | `{space.8}` | 8px |  |
| `transferRow.paddingX` | `{space.12}` | 12px |  |
| `transferRow.demoBytesPerSecond` | `{motion.demoTransferSpeed}` | 1.30023e+07 | Demo transfer throughput |
| `transferRow.speedInterval` | `{motion.duration.autoExpand}` | 500ms | Expand automatically on hover |
| `transferRow.transition` | `{motion.duration.focus}` | 160ms | Focus/hover transition |

### filePane
| token | Reference | Light value | Description |
|---|---|---|---|
| `filePane.headerHeight` | `{size.fileToolbar}` | 44px | **derived** Additional FTP v3 native file-pane layout |
| `filePane.statusHeight` | `{size.statusBar}` | 34px | **derived** Additional FTP v3 native file-pane layout |
| `filePane.compactWidth` | `{size.fileCompactWidth}` | 720px | **derived** Additional FTP v3 native file-pane layout |
| `filePane.searchWidth` | `{size.fileSearchWidth}` | 160px | **derived** Additional FTP v3 native file-pane layout |
| `filePane.sizeWidth` | `{size.fileSizeWidth}` | 80px | **derived** Additional FTP v3 native file-pane layout |
| `filePane.dateWidth` | `{size.fileDateWidth}` | 140px | **derived** Additional FTP v3 native file-pane layout |
| `filePane.permissionsWidth` | `{size.filePermissionsWidth}` | 100px | **derived** Additional FTP v3 native file-pane layout |
| `filePane.ownerWidth` | `{size.fileOwnerWidth}` | 90px | **derived** Additional FTP v3 native file-pane layout |
| `filePane.gridCellWidth` | `{size.fileGridCellWidth}` | 120px | **derived** Additional FTP v3 native file-pane layout |
| `filePane.gridCellHeight` | `{size.fileGridCellHeight}` | 100px | **derived** Additional FTP v3 native file-pane layout |
| `filePane.rowInset` | `{space.8}` | 8px | **derived** Additional FTP v3 native file-pane layout |
| `filePane.toolGap` | `{space.4}` | 4px | **derived** Additional FTP v3 native file-pane layout |
| `filePane.contentPadding` | `{space.8}` | 8px | **derived** Additional FTP v3 native file-pane layout |
| `filePane.nameMinWidth` | `{size.fileNameMinWidth}` | 100px | **derived** Additional FTP v3 native file-pane layout |
| `filePane.gridIconSize` | `{size.fileGridIconSize}` | 32px | **derived** Additional FTP v3 native file-pane layout |

### input
| token | Reference | Light value | Description |
|---|---|---|---|
| `input.height` | `{size.control}` | 28px |  |
| `input.paddingX` | `{space.9}` | 9px |  |
| `input.radius` | `{radius.control}` | 7px |  |
| `input.bg` | `{color.surface.input}` | #ffffff | Background for form inputs and selection controls |
| `input.text` | `{color.text.primary}` | #202020 |  |
| `input.fontSize` | `{font.size.body}` | 12.5px | Tabs, buttons, lists |
| `input.border` | `{color.border.field}` | #d9d9d9 | Input and dropdown outline |
| `input.borderHover` | `{color.border.fieldHover}` | #cecece | Input and dropdown outline on hover |
| `input.borderFocus` | `{color.focus.ring}` | #0588f0 | Keyboard and pane focus outline |
| `input.borderWidth` | `{size.divider}` | 1px |  |
| `input.transition` | `{motion.duration.focus}` | 160ms | Focus/hover transition |
| `input.gap` | `{space.7}` | 7px |  |
| `input.focusShadow` | `{shadow.inputFocus}` | inset 0px 0px 0px 1px #0588f0, 0px 0px 0px 2px rgba(0,144,255,0.101961) | Focused input: inner ring and outer glow |
| `input.errorShadow` | `{shadow.inputError}` | inset 0px 0px 0px 1.5px #e5484d, 0px 0px 0px 3px rgba(255,0,8,0.141176) | Input error, taking priority over focus |
| `input.placeholder` | `{color.text.placeholder}` | #8d8d8d | Breadcrumb separator |
| `input.icon` | `{color.text.tertiary}` | #646464 | Close ×, keycaps, captions |
| `input.monoFont` | `{font.family.mono}` | JetBrains Mono, Menlo, monospace |  |
| `input.monoSize` | `{size.inputMonoSize}` | 12px |  |
| `input.monoTracking` | `{font.tracking.inputMono}` | -0.1px |  |
| `input.disabledBg` | `{color.surface.field}` | #f9f9f9 | Breadcrumb path field |
| `input.disabledText` | `{color.text.disabled}` | #bbbbbb | Unfocused pane host |
| `input.disabledBorder` | `{color.border.subtle}` | #f0f0f0 | Inner dividers: sidebar footer, status bars, progress tracks |
| `input.caret` | `{color.accent.indicator}` | #0090ff | Accent icons and control marks |
| `input.chipHeight` | `{size.controlXs}` | 22px |  |
| `input.chipRadius` | `{radius.chip}` | 5px |  |
| `input.chipBg` | `{color.surface.controlStrong}` | #e8e8e8 | Inline sidebar More button |
| `input.chipFontSize` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `input.selectWidth` | `{size.transferProgressWidth}` | 180px |  |
| `input.portWidth` | `{size.formLabel}` | 72px |  |
| `input.numberWidth` | `{size.formLabel}` | 72px |  |
| `input.lineHeight` | `{font.lineHeight.input}` | 18px | Align empty-input and Chinese-placeholder line heights across font fallback |

### paneReveal
| token | Reference | Light value | Description |
|---|---|---|---|
| `paneReveal.blur` | `{glass.paneRevealBlur}` | 8px |  |
| `paneReveal.duration` | `{motion.duration.paneReveal}` | 220ms |  |
| `paneReveal.easing` | `{motion.easing.out}` | cubic-bezier(0,0,0.58,1) |  |

### modal
| token | Reference | Light value | Description |
|---|---|---|---|
| `modal.width` | `{size.modal}` | 560px |  |
| `modal.radius` | `{radius.window}` | 12px |  |
| `modal.bg` | `{color.surface.card}` | #ffffff | Content cards, sidebar, FTP panes |
| `modal.shadow` | `{shadow.modal}` | 0px 0px 0px 0.5px rgba(0,0,0,0.12), 0px 24px 64px 0px rgba(0,0,0,0.22), 0px 4px 16px 0px rgba(0,0,0,0.08) | Session dialog |
| `modal.scrim` | `{color.scrim}` | rgba(0,0,0,0.18) | Session dialog backdrop, including title bar |
| `modal.topRatio` | `{size.modalTopRatio}` | 0.12 |  |
| `modal.topMin` | `{size.modalTopMin}` | 72px |  |
| `modal.bottomMargin` | `{space.24}` | 24px |  |
| `modal.headerPaddingTop` | `{space.18}` | 18px |  |
| `modal.headerPaddingRight` | `{space.16}` | 16px |  |
| `modal.headerPaddingBottom` | `{space.14}` | 14px |  |
| `modal.headerPaddingLeft` | `{space.24}` | 24px |  |
| `modal.headerGap` | `{space.12}` | 12px |  |
| `modal.iconTile` | `{size.modalIconTile}` | 32px |  |
| `modal.titleSize` | `{font.size.title}` | 15px | Large heading from the sidebar-drag design |
| `modal.titleWeight` | `{font.weight.semibold}` | 600 |  |
| `modal.subtitleSize` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `modal.subtitle` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `modal.bodyPaddingX` | `{space.24}` | 24px |  |
| `modal.divider` | `{color.border.divider}` | #f0f0f0 | Header and table-header bottom lines |
| `modal.footerPaddingTop` | `{space.14}` | 14px |  |
| `modal.footerPaddingRight` | `{space.16}` | 16px |  |
| `modal.footerPaddingBottom` | `{space.16}` | 16px |  |
| `modal.footerPaddingLeft` | `{space.24}` | 24px |  |
| `modal.footerGap` | `{space.8}` | 8px |  |
| `modal.buttonPaddingX` | `{space.12}` | 12px |  |
| `modal.enterScale` | `{opacity.modalEnterScale}` | 0.96 |  |
| `modal.exitScale` | `{opacity.modalExitScale}` | 0.98 |  |
| `modal.enter` | `{motion.spring.smooth}` | duration 300ms · bounce 0 | Cancel / smooth (ui.Smooth) |
| `modal.fade` | `{motion.duration.focus}` | 160ms | Focus/hover transition |
| `modal.exit` | `{motion.duration.exit}` | 120ms | Overlay exit and capsule fade |
| `modal.reduceFade` | `{motion.duration.focus}` | 160ms | Focus/hover transition |
| `modal.generateWidth` | `{size.credentialModal}` | 420px |  |
| `modal.protocolRadius` | `{radius.lift}` | 9px |  |
| `modal.protocolPadding` | `{space.3}` | 3px |  |
| `modal.protocolIcon` | `{size.controlXs}` | 22px |  |

### formRow
| token | Reference | Light value | Description |
|---|---|---|---|
| `formRow.labelWidth` | `{size.formLabel}` | 72px |  |
| `formRow.labelGap` | `{space.12}` | 12px |  |
| `formRow.rowGap` | `{space.12}` | 12px |  |
| `formRow.label` | `{color.text.muted}` | #646464 | Unselected tabs, rail icons, button icons |
| `formRow.labelSize` | `{font.size.body}` | 12.5px | Tabs, buttons, lists |
| `formRow.labelHeight` | `{size.control}` | 28px |  |
| `formRow.error` | `{color.danger.text}` | #ce2c31 | Failure text |
| `formRow.errorSize` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `formRow.errorIcon` | `{size.formErrorIcon}` | 12px |  |
| `formRow.errorGap` | `{space.5}` | 5px |  |
| `formRow.description` | `{color.text.tertiary}` | #646464 | Close ×, keycaps, captions |
| `formRow.descriptionSize` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `formRow.descGap` | `{space.4}` | 4px |  |

### testResult
| token | Reference | Light value | Description |
|---|---|---|---|
| `testResult.gap` | `{space.6}` | 6px |  |
| `testResult.fontSize` | `{font.size.small}` | 12px | Sidebar footer and secondary host information |
| `testResult.icon` | `{size.iconSm}` | 14px |  |
| `testResult.spinnerSize` | `{size.testSpinner}` | 13px |  |
| `testResult.testing` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `testResult.success` | `{color.success.text}` | #218358 |  |
| `testResult.successIcon` | `{color.success.default}` | #30a46c | Online dots and completed progress |
| `testResult.fail` | `{color.danger.text}` | #ce2c31 | Failure text |
| `testResult.failIcon` | `{color.danger.default}` | #e5484d | Failure dots and icons |
| `testResult.info` | `{color.text.tertiary}` | #646464 | Close ×, keycaps, captions |
| `testResult.infoSize` | `{size.formErrorIcon}` | 12px |  |
| `testResult.crossfade` | `{motion.duration.focus}` | 160ms | Focus/hover transition |

### collapse
| token | Reference | Light value | Description |
|---|---|---|---|
| `collapse.headerHeight` | `{size.titlebar}` | 44px |  |
| `collapse.chevron` | `{size.collapseChevron}` | 12px |  |
| `collapse.chevronStroke` | `{size.collapseChevronStroke}` | 2.25px |  |
| `collapse.chevronColor` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `collapse.title` | `{color.text.primary}` | #202020 |  |
| `collapse.titleSize` | `{font.size.bodyLg}` | 13px | Hostnames and headings |
| `collapse.titleWeight` | `{font.weight.semibold}` | 600 |  |
| `collapse.summary` | `{color.text.tertiary}` | #646464 | Close ×, keycaps, captions |
| `collapse.summarySize` | `{font.size.small}` | 12px | Sidebar footer and secondary host information |
| `collapse.duration` | `{motion.duration.collapse}` | 180ms | Collapse all groups while dragging a group |
| `collapse.chevronRotate` | `{size.collapseChevronRotate}` | 90px |  |
| `collapse.contentFadeFactor` | `{opacity.collapseContentFadeFactor}` | 1.6 |  |

### switch
| token | Reference | Light value | Description |
|---|---|---|---|
| `switch.w` | `{size.switchWidth}` | 32px |  |
| `switch.h` | `{size.switchHeight}` | 19px |  |
| `switch.knobSize` | `{size.switchKnob}` | 15px |  |
| `switch.inset` | `{space.2}` | 2px |  |
| `switch.off` | `{color.border.controlHover}` | #cecece | Secondary control outline on hover |
| `switch.on` | `{color.accent.solid}` | #0090ff | Solid accent background for controls |
| `switch.knob` | `{color.switch.knobOff}` | #ffffff |  |
| `switch.knobOn` | `{color.text.onAccent}` | #ffffff |  |
| `switch.knobShadow` | `{shadow.switchKnob}` | 0px 1px 2px 0px rgba(0,0,0,0.2) | Switch thumb |
| `switch.animation` | `{motion.spring.smooth}` | duration 300ms · bounce 0 | Cancel / smooth (ui.Smooth) |

### settings
| token | Reference | Light value | Description |
|---|---|---|---|
| `settings.navWidth` | `{size.sider}` | 236px |  |
| `settings.navItemHeight` | `{size.modalIconTile}` | 32px |  |
| `settings.navItemRadius` | `{radius.control}` | 7px |  |
| `settings.navItemOn` | `{color.accent.subtle}` | #e6f4fe | Light blue background: upload, running, notices |
| `settings.navTextOn` | `{color.text.accentStrong}` | #0d74ce | Strong accent text |
| `settings.navIconOn` | `{color.accent.indicator}` | #0090ff | Accent icons and control marks |
| `settings.navIconTile` | `{size.controlXs}` | 22px |  |
| `settings.headerPaddingTop` | `{space.16}` | 16px |  |
| `settings.headerPaddingRight` | `{space.14}` | 14px |  |
| `settings.headerPaddingBottom` | `{space.14}` | 14px |  |
| `settings.headerPaddingLeft` | `{size.settingsHeaderPaddingX}` | 32px |  |
| `settings.titleSize` | `{font.size.title}` | 15px | Large heading from the sidebar-drag design |
| `settings.titleWeight` | `{font.weight.semibold}` | 600 |  |
| `settings.subtitleSize` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `settings.subtitle` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `settings.close` | `{size.control}` | 28px |  |
| `settings.contentMax` | `{size.settingsContent}` | 720px |  |
| `settings.contentPaddingY` | `{space.20}` | 20px |  |
| `settings.contentPaddingX` | `{size.settingsHeaderPaddingX}` | 32px |  |
| `settings.groupTitleSize` | `{font.size.small}` | 12px | Sidebar footer and secondary host information |
| `settings.groupTitleWeight` | `{font.weight.semibold}` | 600 |  |
| `settings.groupTitle` | `{color.text.muted}` | #646464 | Unselected tabs, rail icons, button icons |
| `settings.groupTitleGap` | `{space.8}` | 8px |  |
| `settings.groupGap` | `{space.22}` | 22px |  |
| `settings.groupBg` | `{color.surface.settingsGroup}` | #f9f9f9 | Settings group background |
| `settings.groupRadius` | `{radius.card}` | 10px |  |
| `settings.groupBorder` | `{color.border.raised}` | rgba(0,0,0,0.0901961) | 0.5px raised-surface border |
| `settings.groupBorderWidth` | `{size.hairline}` | 0.5px | 0.5px border |
| `settings.rowMinHeight` | `{size.settingsRowHeight}` | 48px |  |
| `settings.rowPaddingY` | `{space.9}` | 9px |  |
| `settings.rowPaddingX` | `{space.14}` | 14px |  |
| `settings.rowDivider` | `{color.border.settingsRow}` | #f0f0f0 | Divider within a settings group |
| `settings.rowDividerInset` | `{space.14}` | 14px |  |
| `settings.rowLabelSize` | `{font.size.bodyLg}` | 13px | Hostnames and headings |
| `settings.rowLabel` | `{color.text.primary}` | #202020 |  |
| `settings.rowDescSize` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `settings.rowDesc` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `settings.fadeHeight` | `{size.settingsFadeHeight}` | 40px |  |
| `settings.enterY` | `{space.8}` | 8px |  |
| `settings.exitY` | `{space.4}` | 4px |  |
| `settings.enter` | `{motion.spring.smooth}` | duration 300ms · bounce 0 | Cancel / smooth (ui.Smooth) |
| `settings.fade` | `{motion.duration.focus}` | 160ms | Focus/hover transition |
| `settings.exit` | `{motion.duration.exit}` | 120ms | Overlay exit and capsule fade |
| `settings.switchY` | `{space.4}` | 4px |  |
| `settings.switchFadeOut` | `{motion.duration.settingsSwitchOut}` | 80ms |  |
| `settings.switchFadeIn` | `{motion.duration.exit}` | 120ms | Overlay exit and capsule fade |
| `settings.selectWidth` | `{size.settingsSelect}` | 220px |  |
| `settings.numberWidth` | `{size.settingsNumber}` | 64px |  |
| `settings.rowGap` | `{space.16}` | 16px |  |
| `settings.groupBgOnGlass` | `{color.glass.inset}` | rgba(0,0,0,0.035) | Nested group and inset-panel background inside frosted cards |
| `settings.navItemOnGlass` | `{color.accent.tint16}` | rgba(0,144,255,0.160784) | Focus glow |
| `settings.navHoverOnGlass` | `{color.glass.rowHover}` | rgba(0,0,0,0.0588235) | Hovered row background on native glass |

### schemeCard
| token | Reference | Light value | Description |
|---|---|---|---|
| `schemeCard.radius` | `{radius.lift}` | 9px |  |
| `schemeCard.padding` | `{space.5}` | 5px |  |
| `schemeCard.border` | `{color.surface.controlStrong}` | #e8e8e8 | Inline sidebar More button |
| `schemeCard.borderWidth` | `{size.divider}` | 1px |  |
| `schemeCard.selected` | `{color.accent.indicator}` | #0090ff | Accent icons and control marks |
| `schemeCard.selectedWidth` | `{size.progressThin}` | 2px |  |
| `schemeCard.previewHeight` | `{size.schemePreviewHeight}` | 66px |  |
| `schemeCard.previewRadius` | `{radius.controlSm}` | 6px |  |
| `schemeCard.previewFontSize` | `{size.schemePreviewFont}` | 10px |  |
| `schemeCard.previewLineHeight` | `{size.schemePreviewLineHeight}` | 16px |  |
| `schemeCard.stripeHeight` | `{size.progress}` | 5px |  |
| `schemeCard.stripeRadius` | `{radius.hair}` | 2px |  |
| `schemeCard.stripeGap` | `{space.2}` | 2px |  |
| `schemeCard.nameSize` | `{font.size.small}` | 12px | Sidebar footer and secondary host information |
| `schemeCard.nameWeight` | `{font.weight.medium}` | 500 |  |
| `schemeCard.badgeSize` | `{font.size.caption2}` | 10.5px | ⌘N chip and count capsules |
| `schemeCard.badgeWeight` | `{font.weight.semibold}` | 600 |  |
| `schemeCard.badgeBg` | `{color.accent.subtle}` | #e6f4fe | Light blue background: upload, running, notices |
| `schemeCard.badgeText` | `{color.text.accentStrong}` | #0d74ce | Strong accent text |
| `schemeCard.badgeIcon` | `{size.schemeBadgeIcon}` | 10px |  |

### themeCard
| token | Reference | Light value | Description |
|---|---|---|---|
| `themeCard.aspect` | `{size.themeAspect}` | 1.6 |  |
| `themeCard.radius` | `{radius.lift}` | 9px |  |
| `themeCard.border` | `{color.surface.controlStrong}` | #e8e8e8 | Inline sidebar More button |
| `themeCard.borderWidth` | `{size.divider}` | 1px |  |
| `themeCard.selected` | `{color.accent.indicator}` | #0090ff | Accent icons and control marks |
| `themeCard.selectedWidth` | `{size.progressThin}` | 2px |  |
| `themeCard.selectedShadow` | `{shadow.themeSelected}` | 0px 0px 0px 3px rgba(0,144,255,0.160784) | Selected appearance-card glow |
| `themeCard.radio` | `{size.themeRadio}` | 14px |  |
| `themeCard.radioRing` | `{size.themeRadioRing}` | 4.5px |  |

### accentSwatch
| token | Reference | Light value | Description |
|---|---|---|---|
| `accentSwatch.size` | `{size.accentSwatch}` | 20px |  |
| `accentSwatch.gap` | `{space.10}` | 10px |  |
| `accentSwatch.ringGap` | `{size.accentRingGap}` | 2px |  |
| `accentSwatch.ringWidth` | `{size.accentRing}` | 1.5px |  |
| `accentSwatch.ringInset` | `{color.surface.card}` | #ffffff | Content cards, sidebar, FTP panes |

### shortcutField
| token | Reference | Light value | Description |
|---|---|---|---|
| `shortcutField.width` | `{size.settingsShortcut}` | 176px |  |
| `shortcutField.keyGap` | `{space.4}` | 4px |  |
| `shortcutField.keyText` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `shortcutField.prompt` | `{color.text.accent}` | #0d74ce | Blue text: badges, notices, highlighted groups |
| `shortcutField.controlGap` | `{space.8}` | 8px |  |

### helpTip
| token | Reference | Light value | Description |
|---|---|---|---|
| `helpTip.size` | `{size.iconSm}` | 14px |  |
| `helpTip.gap` | `{space.4}` | 4px |  |
| `helpTip.icon` | `{color.text.tertiary}` | #646464 | Close ×, keycaps, captions |
| `helpTip.iconHover` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |

### kbd
| token | Reference | Light value | Description |
|---|---|---|---|
| `kbd.height` | `{size.keycap}` | 18px |  |
| `kbd.minWidth` | `{size.keycap}` | 18px |  |
| `kbd.paddingX` | `{space.5}` | 5px |  |
| `kbd.radius` | `{radius.keycap}` | 4px |  |
| `kbd.fontSize` | `{font.size.caption}` | 11px | Keycaps, status badges, counters |
| `kbd.bg` | `{color.surface.keycap}` | #ffffff | Keycap background |
| `kbd.border` | `{color.border.keycap}` | #e0e0e0 | Keycap border |
| `kbd.text` | `{color.text.tertiary}` | #646464 | Close ×, keycaps, captions |
| `kbd.inkBg` | `{color.keycap.inkBg}` | rgba(255,255,255,0.16) |  |
| `kbd.inkText` | `{color.keycap.inkText}` | rgba(255,255,255,0.75) |  |
| `kbd.accentBg` | `{color.keycap.accentBg}` | rgba(0,0,0,0.2) |  |
| `kbd.accentText` | `{color.text.onAccent}` | #ffffff |  |
| `kbd.dangerBg` | `{color.keycap.dangerBg}` | rgba(0,0,0,0.2) |  |
| `kbd.dangerText` | `{color.danger.onSolid}` | #ffffff |  |

### divider
| token | Reference | Light value | Description |
|---|---|---|---|
| `divider.color` | `{color.border.divider}` | #f0f0f0 | Header and table-header bottom lines |
| `divider.width` | `{size.divider}` | 1px |  |
| `divider.verticalHeight` | `{size.separatorShort}` | 12px |  |

### spinner
| token | Reference | Light value | Description |
|---|---|---|---|
| `spinner.sizeXs` | `{size.iconXs}` | 12px |  |
| `spinner.sizeSm` | `{size.iconSm}` | 14px |  |
| `spinner.sizeMd` | `{size.icon}` | 16px |  |
| `spinner.color` | `{color.icon.default}` | #646464 |  |
| `spinner.period` | `{motion.duration.spin}` | 800ms | One connecting-spinner revolution |

### check
| token | Reference | Light value | Description |
|---|---|---|---|
| `check.size` | `{size.check}` | 14px |  |
| `check.radius` | `{radius.keycap}` | 4px |  |
| `check.border` | `{color.border.check}` | #8d8d8d | Unchecked control outline |
| `check.on` | `{color.accent.indicator}` | #0090ff | Accent icons and control marks |
| `check.mark` | `{color.accent.onIndicator}` | #ffffff |  |
| `check.radioDot` | `{size.radioDot}` | 4.5px |  |

### banner
| token | Reference | Light value | Description |
|---|---|---|---|
| `banner.paddingX` | `{space.12}` | 12px |  |
| `banner.paddingY` | `{space.9}` | 9px |  |
| `banner.radius` | `{radius.railButton}` | 8px |  |
| `banner.gap` | `{space.8}` | 8px |  |
| `banner.icon` | `{size.iconSm}` | 14px |  |
| `banner.neutralBg` | `{color.surface.control}` | #f0f0f0 | Neutral control background: icon buttons, badges, and queue icons |
| `banner.neutralText` | `{color.text.strong}` | #202020 | Secondary button text |
| `banner.neutralIcon` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `banner.infoBg` | `{color.accent.subtle}` | #e6f4fe | Light blue background: upload, running, notices |
| `banner.infoText` | `{color.text.accentStrong}` | #0d74ce | Strong accent text |
| `banner.infoIcon` | `{color.accent.indicator}` | #0090ff | Accent icons and control marks |
| `banner.warnBg` | `{color.warning.subtle}` | #fff7c2 |  |
| `banner.warnText` | `{color.warning.textStrong}` | #ab6400 |  |
| `banner.warnIcon` | `{color.warning.default}` | #ffc53d | Connecting |
| `banner.dangerBg` | `{color.danger.subtle}` | #feebec | Failure icon and badge backgrounds |
| `banner.dangerText` | `{color.danger.text}` | #ce2c31 | Failure text |
| `banner.dangerIcon` | `{color.danger.default}` | #e5484d | Failure dots and icons |

### panel
| token | Reference | Light value | Description |
|---|---|---|---|
| `panel.width` | `{size.statsPanel}` | 204px | Monitoring sidebar in split view |
| `panel.headerHeight` | `{size.panelHeader}` | 46px |  |
| `panel.paddingX` | `{space.14}` | 14px |  |
| `panel.sectionGap` | `{space.8}` | 8px |  |
| `panel.divider` | `{color.border.divider}` | #f0f0f0 | Header and table-header bottom lines |
| `panel.statLabel` | `{color.text.primary}` | #202020 |  |
| `panel.statValue` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `panel.caption` | `{color.text.tertiary}` | #646464 | Close ×, keycaps, captions |

### sparkline
| token | Reference | Light value | Description |
|---|---|---|---|
| `sparkline.height` | `{size.sparklineHeight}` | 34px |  |
| `sparkline.stroke` | `{size.sparklineStroke}` | 1.5px |  |
| `sparkline.line` | `{color.accent.default}` | #0090ff | Radix Blue step 9, the unmodified accent |
| `sparkline.fillAlpha` | `{opacity.sparklineFill}` | 0.2 | Top opacity of trend gradient fill |
| `sparkline.grid` | `{color.border.divider}` | #f0f0f0 | Header and table-header bottom lines |
| `sparkline.dotRadius` | `{size.sparklineDotRadius}` | 2.5px | Trend endpoint |
| `sparkline.haloRadius` | `{size.sparklineHaloRadius}` | 5px | Trend endpoint halo |
| `sparkline.haloAlpha` | `{opacity.sparklineHalo}` | 0.18 |  |

### keyValue
| token | Reference | Light value | Description |
|---|---|---|---|
| `keyValue.rowHeight` | `{size.keyValueRow}` | 22px |  |
| `keyValue.key` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `keyValue.value` | `{color.text.primary}` | #202020 |  |
| `keyValue.valueDim` | `{color.text.tertiary}` | #646464 | Close ×, keycaps, captions |
| `keyValue.font` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |

### emptyState
| token | Reference | Light value | Description |
|---|---|---|---|
| `emptyState.iconTile` | `{size.titlebar}` | 44px |  |
| `emptyState.iconRadius` | `{radius.window}` | 12px |  |
| `emptyState.iconBg` | `{color.surface.control}` | #f0f0f0 | Neutral control background: icon buttons, badges, and queue icons |
| `emptyState.icon` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `emptyState.title` | `{font.size.bodyLg}` | 13px | Hostnames and headings |
| `emptyState.detail` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `emptyState.maxWidth` | `{size.emptyMaxWidth}` | 220px |  |

### toast
| token | Reference | Light value | Description |
|---|---|---|---|
| `toast.width` | `{size.toast}` | 340px |  |
| `toast.radius` | `{radius.card}` | 10px |  |
| `toast.bg` | `{color.tooltip.bg}` | rgba(32,32,32,0.921569) |  |
| `toast.text` | `{color.tooltip.text}` | #ffffff |  |
| `toast.detail` | `{color.tooltip.kbd}` | rgba(255,255,255,0.7) |  |
| `toast.action` | `{color.toast.action}` | #70b8ff |  |
| `toast.okIcon` | `{color.toast.ok}` | #3dd68c |  |
| `toast.errIcon` | `{color.toast.error}` | #ff9592 |  |
| `toast.warnIcon` | `{color.toast.warning}` | #ffca16 |  |
| `toast.shadow` | `{shadow.lift}` | 0px 0px 0px 0.5px rgba(0,0,0,0.1), 0px 10px 28px 0px rgba(0,0,0,0.16), 0px 2px 6px 0px rgba(0,0,0,0.08) | Dragged card |
| `toast.paddingX` | `{space.14}` | 14px |  |
| `toast.paddingY` | `{space.10}` | 10px |  |
| `toast.gap` | `{space.8}` | 8px |  |
| `toast.timeout` | `{motion.duration.autoHide}` | 3000ms |  |

### popover
| token | Reference | Light value | Description |
|---|---|---|---|
| `popover.radius` | `{radius.window}` | 12px |  |
| `popover.padding` | `{space.12}` | 12px |  |
| `popover.bg` | `{color.surface.raised}` | #ffffff | Raised surfaces: menus, dragged cards, and previews |
| `popover.shadow` | `{shadow.lift}` | 0px 0px 0px 0.5px rgba(0,0,0,0.1), 0px 10px 28px 0px rgba(0,0,0,0.16), 0px 2px 6px 0px rgba(0,0,0,0.08) | Dragged card |
| `popover.bgOnGlass` | `{color.glass.popupBg}` | rgba(255,255,255,0.91) | Frosted glass background for menus and popovers |
| `popover.blur` | `{glass.popupBlur}` | 24px | In-window backdrop blur radius for popups and menus |
| `popover.shadowOnGlass` | `{shadow.popupGlass}` | inset 0px 0px 0px 0.5px rgba(255,255,255,0.85), 0px 0px 0px 0.5px rgba(0,0,0,0.1), 0px 10px 28px 0px rgba(0,0,0,0.14), 0px 2px 6px 0px rgba(0,0,0,0.07) | Specular inner rim and elevation shadow for frosted menus and popovers |

### trayPanel
| token | Reference | Light value | Description |
|---|---|---|---|
| `trayPanel.width` | `{size.trayPanel}` | 300px | Menu bar panel width |
| `trayPanel.sessionListMaxHeight` | `{size.traySessionListMaxHeight}` | 180px | Maximum height of each session list in the menu bar panel |

### latency
| token | Reference | Light value | Description |
|---|---|---|---|
| `latency.warnMs` | `{size.latencyWarn}` | 150 |  |
| `latency.badMs` | `{size.latencyBad}` | 400 |  |
| `latency.normal` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `latency.warn` | `{color.warning.text}` | #ab6400 | Connecting text / bell |
| `latency.bad` | `{color.danger.text}` | #ce2c31 | Failure text |

### listRow
| token | Reference | Light value | Description |
|---|---|---|---|
| `listRow.height` | `{size.listRow}` | 30px |  |
| `listRow.radius` | `{radius.controlSm}` | 6px |  |
| `listRow.paddingX` | `{space.8}` | 8px |  |
| `listRow.gap` | `{space.9}` | 9px |  |
| `listRow.meta` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `listRow.bgHover` | `{color.state.rowHover}` | #f0f0f0 | Hovered list row |
| `listRow.bgHoverOnGlass` | `{color.glass.rowHover}` | rgba(0,0,0,0.0588235) | Hovered row background on native glass |
| `listRow.bgSelectedOnGlass` | `{color.accent.tint16}` | rgba(0,144,255,0.160784) | Focus glow |

### paneHeader
| token | Reference | Light value | Description |
|---|---|---|---|
| `paneHeader.heightCompact` | `{size.paneHeader}` | 36px |  |
| `paneHeader.heightToolbar` | `{size.fileHeader}` | 40px |  |
| `paneHeader.heightTitle` | `{size.panelHeader}` | 46px |  |
| `paneHeader.titleFont` | `{font.size.bodyLg}` | 13px | Hostnames and headings |
| `paneHeader.titleWeight` | `{font.weight.semibold}` | 600 |  |
| `paneHeader.paddingLeft` | `{space.14}` | 14px |  |
| `paneHeader.paddingRight` | `{space.8}` | 8px |  |
| `paneHeader.gap` | `{space.7}` | 7px |  |

### agentPane
| token | Reference | Light value | Description |
|---|---|---|---|
| `agentPane.ringWidth` | `{size.agentRing}` | 2px | Gradient outline width of an AI session pane |
| `agentPane.ringPeriod` | `{motion.duration.agentRing}` | 6000ms | One turn of the AI session outline gradient |
| `agentPane.ringStart` | `{color.accentChoices.purple}` | #6e56cf |  |
| `agentPane.ringMiddle` | `{color.accentChoices.pink}` | #d6409f |  |
| `agentPane.ringEnd` | `{color.accentChoices.blue}` | #0090ff |  |
| `agentPane.ringUnfocusedOpacity` | `{opacity.agentRingUnfocused}` | 0.55 |  |
| `agentPane.ringHoverOpacity` | `{opacity.agentRingHover}` | 0.78 |  |
| `agentPane.chipInset` | `{space.10}` | 10px |  |
| `agentPane.chipGap` | `{space.6}` | 6px |  |

### paneFooter
| token | Reference | Light value | Description |
|---|---|---|---|
| `paneFooter.height` | `{size.paneStatusBar}` | 32px |  |
| `paneFooter.paddingX` | `{space.14}` | 14px |  |
| `paneFooter.gap` | `{space.10}` | 10px |  |
| `paneFooter.metricGap` | `{space.12}` | 12px |  |
| `paneFooter.metricIconGap` | `{space.4}` | 4px |  |
| `paneFooter.metricsMinWidth` | `{size.paneMetricsMinWidth}` | 380px | Minimum pane width for CPU and memory in the pane footer |
| `paneFooter.metricsNetMinWidth` | `{size.paneMetricsNetMinWidth}` | 560px | Minimum pane width for network rates in the pane footer |
| `paneFooter.text` | `{color.text.secondary}` | #646464 | Secondary text, host subtitles, status bars |
| `paneFooter.font` | `{font.size.footnote}` | 11.5px | Group headers, subtitles, status bars |
| `paneFooter.divider` | `{color.border.divider}` | #f0f0f0 | Header and table-header bottom lines |

### mcp
| token | Reference | Light value | Description |
|---|---|---|---|
| `mcp.tableMinWidth` | `{size.mcpTableMinWidth}` | 1024px |  |
| `mcp.keyName` | `{size.mcpNameColumn}` | 210px |  |
| `mcp.keyState` | `{size.mcpBadgeColumn}` | 86px |  |
| `mcp.keyDirs` | `{size.mcpNameColumn}` | 210px |  |
| `mcp.keyUsed` | `{size.mcpTimeColumn}` | 150px |  |
| `mcp.policyName` | `{size.mcpNameColumn}` | 210px |  |
| `mcp.policyCategory` | `{size.mcpBadgeColumn}` | 86px |  |
| `mcp.policyConnections` | `{size.mcpScopeColumn}` | 130px |  |
| `mcp.policyKeys` | `{size.mcpKeysColumn}` | 115px |  |
| `mcp.policyState` | `{size.mcpScopeColumn}` | 130px |  |
| `mcp.auditTime` | `{size.mcpAuditTimeColumn}` | 72px |  |
| `mcp.auditKey` | `{size.mcpAuditKeyColumn}` | 148px |  |
| `mcp.auditConnection` | `{size.mcpAuditConnectionColumn}` | 120px |  |
| `mcp.auditAction` | `{size.mcpAuditActionColumn}` | 96px |  |
| `mcp.auditStatus` | `{size.mcpAuditStatusColumn}` | 104px |  |
| `mcp.auditDuration` | `{size.mcpAuditDurationColumn}` | 56px |  |
| `mcp.policyModalWidth` | `{size.mcpPolicyModal}` | 720px |  |
| `mcp.keyModalWidth` | `{size.mcpKeyModal}` | 680px |  |
| `mcp.dialogWidth` | `{size.mcpDialog}` | 440px |  |
| `mcp.drawerMinWidth` | `{size.mcpDrawerMinWidth}` | 340px |  |
| `mcp.drawerWidth` | `{size.mcpDrawerWidth}` | 500px |  |
| `mcp.mainMinWidth` | `{size.mcpMainMinWidth}` | 360px |  |
| `mcp.ruleModeWidth` | `{size.mcpRuleModeWidth}` | 120px | Command-rule match-mode selector |
| `mcp.permissionColumn` | `{size.mcpPermissionColumn}` | 76px | Connection-grant capability column |

### inset
| token | Reference | Light value | Description |
|---|---|---|---|
| `inset.padding` | `{space.10}` | 10px |  |
| `inset.radius` | `{radius.control}` | 7px |  |
| `inset.borderWidth` | `{size.hairline}` | 0.5px | 0.5px border |
| `inset.compactPaddingX` | `{space.8}` | 8px |  |
| `inset.compactPaddingY` | `{space.6}` | 6px |  |
| `inset.compactRadius` | `{radius.controlSm}` | 6px |  |
| `inset.bg` | `{color.surface.sunken}` | #f0f0f0 | Background for search boxes and inset panels |
| `inset.border` | `{color.border.subtle}` | #f0f0f0 | Inner dividers: sidebar footer, status bars, progress tracks |
| `inset.raisedBg` | `{color.surface.card}` | #ffffff | Content cards, sidebar, FTP panes |
| `inset.warningBg` | `{color.warning.subtle}` | #fff7c2 |  |
| `inset.warningBorder` | `{color.warning.default}` | #ffc53d | Connecting |
| `inset.dangerBg` | `{color.danger.subtle}` | #feebec | Failure icon and badge backgrounds |
| `inset.dangerBorder` | `{color.danger.default}` | #e5484d | Failure dots and icons |

### iconTile
| token | Reference | Light value | Description |
|---|---|---|---|
| `iconTile.sizeSm` | `{size.controlSm}` | 24px |  |
| `iconTile.radiusSm` | `{radius.controlSm}` | 6px |  |
| `iconTile.size` | `{size.control}` | 28px |  |
| `iconTile.radius` | `{radius.control}` | 7px |  |
| `iconTile.sizeLg` | `{size.modalIconTile}` | 32px |  |
| `iconTile.radiusLg` | `{radius.railButton}` | 8px |  |
| `iconTile.bg` | `{color.surface.control}` | #f0f0f0 | Neutral control background: icon buttons, badges, and queue icons |
