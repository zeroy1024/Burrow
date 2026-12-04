# 主题与设计令牌

[English](theme-integration.md) | [简体中文](theme-integration.zh.md)

## 来源与生成产物

应用使用 Radix Colors 3.0.0 的 sRGB 明暗色阶。仓库固定保存用到的上游色值，生成和运行时均可离线使用。[上游版本](https://www.radix-ui.com/colors/docs/overview/releases) · [色阶数据](../internal/theme/radix_scales.py)

在 [tokens_src.py](../internal/theme/tokens_src.py) 编辑色板、语义与组件映射。[gen.py](../internal/theme/gen.py) 生成 Go 与 JSON 产物。[mdgen.py](../internal/theme/mdgen.py) 生成[中文](../internal/theme/tokens.zh.md)和[英文](../internal/theme/tokens.md)参考表，记录解析后的值与分层规则。界面组件优先读取组件令牌，再按需读取语义令牌。

阶位提供视觉层次，前景和底色作为一对验收。主按钮与危险按钮分别使用蓝系（或所选强调色）和红系。小字按钮用同一色阶中可以承载对应前景的档位，相邻交互状态也逐一检查。在系统材质、半透明叠层及用户自选色上，以合成后的实际背景校验。成功、警告和危险保持独立语义。[Radix 色阶说明](https://www.radix-ui.com/colors/docs/palette-composition/understanding-the-scale) · [调色板组合](https://www.radix-ui.com/colors/docs/palette-composition/composing-a-palette)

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

一并检查源文件与重新生成的产物，再运行[相应检查](development.zh.md#已有检查)。

## 外观与组件适配

[外观偏好](../internal/desktop/settings_config.go)解析窗口与终端配色。v1 保存的八个十六进制值仍标识原有强调色预设。[强调色适配](../internal/theme/accent.go)为其他 RGB/RGBA 值派生配色。[界面偏好](../internal/theme/contrast_preferences.go)应用系统对比度和透明度设置，再由 [uikit.Install](../internal/uikit/theme.go) 映射到 MyGo。

新增颜色、尺寸或动效时，在来源中定义语义，再建立组件映射；同一交互的渲染、命中区域、行数计算和拖动预览使用一致的几何来源。

## 应用主题与终端配色

应用主题管理窗格外观与几何布局，[终端配色包](../internal/termtheme/README.zh.md)管理配色数据。背景选择、半透明和磨砂栏行为见[终端与配色](terminal-themes.zh.md)，组件职责见[共享 UI 组件](uikit.zh.md)。
