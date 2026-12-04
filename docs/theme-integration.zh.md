# 主题与设计令牌

[English](theme-integration.md) | [简体中文](theme-integration.zh.md)

## 来源与生成产物

应用使用 Radix Colors 3.0.0 的 sRGB 明暗色阶。仓库固定保存用到的上游色值，生成和运行时均可离线使用。[上游版本](https://www.radix-ui.com/colors/docs/overview/releases) · [色阶数据](../internal/theme/radix_scales.py)

| 文件 | 用途 |
|---|---|
| `radix_scales.py` | 固定版本的官方原始色阶及来源校验值 |
| `tokens_src.py` | 设计令牌、明暗主题语义和组件映射 |
| `gen.py` | 生成 `theme.go` 与 `tokens.json` |
| `mdgen.py` | 生成英文 [tokens.md](../internal/theme/tokens.md) 与中文 [tokens.zh.md](../internal/theme/tokens.zh.md) |
| `theme.go` | 应用使用的 Go 类型、浅/深主题及组件映射 |
| `accent.go` | 强调色适配 |

三层关系为 `palette → semantic → component`。界面优先读取组件令牌，缺少时使用语义令牌，不直接读取原始色板。

| Radix 阶位 | Burrow 中的典型用途 |
|---|---|
| 1–2 | 内容底色、浅色分组和深色窗底 |
| 3–5 | 控件、悬停、按下与选中底色 |
| 6–8 | 分隔、边框和交互提示 |
| 9–10 | 实心强调色、状态标记 |
| 11–12 | 次要文字、正文和高强调文字 |

阶位提供视觉层次，前景和底色作为一对验收。主按钮与危险按钮分别使用蓝系（或所选强调色）和红系。小字按钮用同一色阶中可以承载对应前景的档位，相邻交互状态也逐一检查。在系统材质、半透明叠层及用户自选色上，以合成后的实际背景校验。成功、警告和危险保持独立语义。[Radix 色阶说明](https://www.radix-ui.com/colors/docs/palette-composition/understanding-the-scale) · [调色板组合](https://www.radix-ui.com/colors/docs/palette-composition/composing-a-palette)

浅色工作区采用 Slate 4 窗底、白色卡片和 Slate 2 分组，深色采用 Slate 2 窗底、Slate 3 卡片和 Slate 5 分组。普通文字、淡色徽章文字和选中行文字各自匹配所在背景。图线、端点和进度填色按实际绘制的面积底色、光晕或轨道调整。

例如，「清理记录」的常态使用 Red 11（浅色色阶），悬停和按下使用 Red 8、Red 7（深色色阶）。三个状态共用白字。浅色与深色窗口共用这组按钮颜色，周围的卡片、文字和边界分别取对应外观的色阶。

## 修改与生成

先编辑 `tokens_src.py`，然后从仓库根目录执行：

```sh
(
  cd internal/theme
  python3 -B gen.py
  python3 -B mdgen.py
  gofmt -w theme.go
)
```

文档英文说明保存在 `tokens_docs.en.json`；新增或修改中文令牌说明时同步维护，缺失翻译会使文档生成失败。

检查来源和派生产物的差异，再运行[相应检查](development.zh.md#已有检查)。不要只改 `theme.go`、`tokens.json`、`tokens.md`，否则下次生成会覆盖变更。

## 外观与组件适配

每次根视图构建通过 [uikit.Install](../internal/uikit/theme.go) 将当前语义颜色映射到 MyGo 主题。浅色、深色、跟随系统及强调色由应用设置控制；组件在构建时读取 `theme.Current()`。

设置保留 v1 的存储格式。八个原有选项的十六进制值仍标识对应的内置选项，运行时分别选择相应的 Radix 色阶。系统强调色和其他自定义 RGB/RGBA 按实际值派生。全透明的输入沿用默认蓝回退。

系统开启增强对比度后，Burrow 会加深浅色界面、提亮深色界面中的次要文字、输入框边界、键盘焦点和滚动条。手选强调色、终端方案与窗口明暗不一致时，这项设置也会生效。

普通表单用 Slate 7 描边，悬停时用 Slate 8。输入文字、用键盘聚焦选择框或展开选项时，蓝色焦点边框替换灰边；校验错误优先显示红边。增强对比度模式会加深或提亮常态边框，并加宽焦点环。

macOS 窗口在系统材质上叠加 18% 的中性底色。会话标签单独设置文字色，内容卡片使用实底。关闭应用半透明或开启系统「降低透明度」时，通知和提示气泡也会改用实底。高对比模式会加强菜单、浮层和弹窗的轮廓。

颜色转换、多层阴影、动效和原生主题适配集中在 UIKit；阴影按令牌层序反向追加，保留首层在上的语义。减少动态效果由应用与系统偏好共同参与，布局位移和展示透明度分别处理。

新增颜色、尺寸或动效时，在来源中定义语义，再建立组件映射；同一交互的渲染、命中区域、行数计算和拖动预览使用一致的几何来源。

## 应用主题与终端配色

应用主题负责导航、控件、窗格及布局；[internal/termtheme](../internal/termtheme/) 负责终端前景、背景、ANSI 色、光标与选区。二者独立，切换应用明暗不会重置字体或固定终端配色。

`TerminalBackground` 选择方案底色或卡片底色，实时终端和历史记录共用窗格铺底。使用透明配色时，标题栏和状态栏按终端底色与窗口底色的合成结果选择稳定衬底和文字色，栏内缘渐隐到滚动内容。

终端布局间距由 `C.Pane.ContentSide` 提供。上/下模糊只覆盖各自栏的高度；历史文字补画范围按实际网格边界确定，不能把栏边缘直接当作文字裁剪边界。

组件职责见[共享 UI 组件](uikit.zh.md)。
