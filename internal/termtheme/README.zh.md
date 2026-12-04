# Burrow 终端配色包（termtheme）

[English](README.md) | [简体中文](README.zh.md)

本包管理终端配色数据与偏好。[应用主题](../../docs/theme-integration.zh.md#应用主题与终端配色)管理窗格外观，包括窗格失焦时的样式。

## 包含的文件

| 文件 | 说明 |
|---|---|
| [scheme.go](scheme.go) | 解析器、格式化和色板 |
| [state.go](state.go) | 内置配色、配色注册、明暗模式和偏好 |
| [LICENSES.md](LICENSES.md) | 内嵌在关于页的许可全文 |

## 内置配色

[内置配色文件](schemes/)记录各配色的上游提交、许可与本地改动。[state.go](state.go)选择明暗默认配色。新增内置配色前请核验分发权限，并在 [LICENSES.md](LICENSES.md) 保留许可全文。

## 终端背景（用户选项）

`Prefs.Background` 将背景选项存为 `"scheme"` 或 `"card"`。`TerminalBackground` 会返回配色的背景色或应用传入的卡片色。可见行为见[配色与背景](../../docs/terminal-themes.zh.md#配色与背景)。

## 导入更多配色

[Ghostty 格式解析器](scheme.go)读取 `key = value` 与 `#` 注释，忽略未知键。十六进制颜色可写成 `rgb`、`rrggbb` 或 `rrggbbaa`，均可加 `#` 前缀。八位写法包含透明度。`link-color` 是 Burrow 扩展。

Go 代码通过 `termtheme.Import(path)` 导入，并通过 `termtheme.Write(path, s)` 写出该格式。名称来自 `# name:` 注释或文件名。界面导入、存储与原生 ANSI 色板的覆盖范围见[终端设置](../../docs/terminal-themes.zh.md#配色与背景)。

## 和字体 / 光标设置的关系

[state.go](state.go) 定义 `Prefs` 和 `DefaultPrefs()`。切换配色后仍沿用这些偏好。设置与默认值见[字体与光标](../../docs/terminal-themes.zh.md#字体与光标)。
