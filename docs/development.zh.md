# 开发与构建

[English](development.md) | [简体中文](development.zh.md)

## 环境与运行

准备 mise，从仓库根目录运行；各系统的实际运行验收状态见[平台支持](platform-support.zh.md)：

```sh
mise install
mise exec -- go run .
```

[mise.toml](../mise.toml) 固定工具链，[go.mod](../go.mod) 固定项目依赖。首次运行或构建会下载固定版本的原生 Ghostty VT 库，后续使用缓存。`go run` 使用独立的 Burrow Dev 数据与凭据命名空间，详见[数据与凭据](storage.zh.md)。

## 界面图标

通用图标的来源、许可和界面调用方式见 [Lucide 素材说明](../internal/uikit/icons/lucide/README.zh.md)。

macOS 菜单栏使用 [tray-template.svg](../assets/tray-template.svg) 中的 Burrow 单色标识，终端细节为透明镂空。AppKit 根据菜单栏外观及选中状态为黑色透明模板着色。内嵌 PNG 为 72×72 像素，显示为 18×18 点；Windows 和 Linux 使用应用图标。修改 SVG 后，通过 `mise exec -- uv run --script scripts/render-tray-icon.py` 重新生成 PNG；uv 会为这条开发命令准备固定版本的 resvg 渲染器。

## 打包

```sh
mise run build
```

任务调用 [scripts/build.py](../scripts/build.py)，默认构建当前主机的系统和架构，也可指定多个目标：

```sh
mise run build -- --platform windows/amd64
mise run build -- --platform windows/amd64,windows/arm64
```

支持的构建目标为 `darwin`、`windows`、`linux` 的 `amd64` / `arm64`。macOS 完整打包必须在 macOS 上运行，沿用 [scripts/build-macos.py](../scripts/build-macos.py)：MyGo 生成应用，固定 `dmgbuild==1.6.7` 生成 DMG，系统 `ditto` 生成 ZIP。uv 在首次执行时准备兼容的 Python（3.10+）及脚本依赖。

名称、slug、版本和输出目录来自 [mygo.json](../mygo.json)。Apple Silicon 构建产物包括：

```text
build/darwin-arm64/Burrow.app
build/darwin-arm64/burrow-<版本>-arm64.zip
build/darwin-arm64/burrow-<版本>-arm64.dmg
```

Windows 构建会生成便携 ZIP，包含可执行文件、`ghostty-vt.dll`、运行资源和许可。压缩只发生在 ZIP 归档层，EXE 和 DLL 按构建原样打包。

```text
build/windows-amd64/Burrow.exe
build/windows-amd64/ghostty-vt.dll
build/windows-amd64/burrow-<版本>-windows-amd64.zip
```

Windows 本机构建时，MyGo 会准备 NSIS。从 macOS 或 Linux 交叉打包安装程序需要主机提供 `makensis`。缺少所需工具时，构建会报告未生成安装程序，并继续生成 EXE 和便携 ZIP。安装程序名称为 `burrow-setup-<版本>-<架构>.exe`。提供更新签名私钥后，MyGo 还会输出[签名更新文件](#应用内更新)。

macOS 正式包使用 [mygo.json](../mygo.json) 中固定的自签名身份，公有证书位于 [assets/signing/burrow-local.pem](../assets/signing/burrow-local.pem)，私钥由用户默认钥匙串管理。首次使用新私钥时，macOS 可能要求本人授权系统 codesign。完整打包会先执行身份检查；缺少原私钥时明确失败，不自动生成另一张证书或退回临时签名。其他构建机需导入同一签名身份。操作步骤见[macOS 签名与解锁](macos-signing.zh.md)。

仅构建应用包：

```sh
mise exec -- go tool mygo build -skip-dmg
```

`mygo.json` 的资源列表将根目录 `LICENSE` 与完整 `THIRD_PARTY_NOTICES.md` 一并安装到应用资源目录：macOS 为 `.app/Contents/Resources/`，Windows/Linux 为可执行文件所在目录。新增或更新依赖许可后先运行 `python3 scripts/licenses.py`，再构建；GitHub CI 会校验汇总内容以及打包资源。

DMG 提供 Applications 快捷方式，支持拖拽安装。macOS ZIP 保留应用包结构与资源。应用显示包元数据中的版本，直接使用 Go 运行时显示为 `dev`。

## 已有检查

修改界面文案后运行 `mise run i18n`，同步提交语言资源和生成文件；资源规则见[界面语言](i18n.zh.md)。

在仓库根目录运行：

```sh
mise exec -- go test ./...
MYGO_LOCALE=en mise exec -- go test ./...
mise exec -- go test -race ./...
mise exec -- go vet ./...
mise exec -- go build ./...
git diff --check
```

只读格式检查可使用 `gofmt -l` 配合本次修改的 Go 文件；不要通过全仓格式化覆盖无关改动。暂存后执行 `git diff --cached --check`，以包含新增文件。

若受限环境无法写入默认 Go 构建缓存，可为相应命令指定任务缓存目录，例如：

```sh
GOCACHE=/private/tmp/burrow-go-build mise exec -- go test ./...
```

检查通过只说明本次实际运行的范围。协议、原生窗口和视觉验证的区别见[验证范围](limitations.zh.md#验证如何解读)。

## GitHub CI

[提交检查](../.github/workflows/check.yml)随分支推送和 PR 运行。[编译打包](../.github/workflows/package.yml)可由 `v*` 标签推送触发，也可为已有标签手动运行。标签须与 `mygo.json` 的版本一致。维护者检查产物和[版本说明](#公开与发布前检查)后发布草稿。

打包需在仓库的 **Settings → Secrets and variables → Actions** 配置以下 Secret：

| Secret | 内容 |
|---|---|
| `MYGO_UPDATER_PRIVATE_KEY` | `mygo keygen` 生成的 `mygo-update.key` 内容，用于签名应用内更新 |
| `MACOS_CERTIFICATE_BASE64` | 当前固定签名证书及其私钥导出的加密 PKCS#12（`.p12`）文件，转为 Base64 |
| `MACOS_CERTIFICATE_PASSWORD` | 该 `.p12` 文件的导出口令 |

从本机钥匙串导出原签名身份，不重新生成证书；导出与保管要求见[macOS 签名与解锁](macos-signing.zh.md)。将 Base64 内容和口令分别填入 Secret，不提交到代码或日志。提供这两项 Secret 会将加密私钥交给 GitHub 及其构建任务，应由维护者明确配置；普通分支与 PR 检查不需要它们。

在 GitHub 限制 `v*` 标签的创建权限。[打包工作流](../.github/workflows/package.yml)将签名身份导入临时钥匙串。

### 公开与发布前检查

GitHub Release 说明统一先放完整英文内容，再放对应的简体中文内容。两个部分的更新内容、下载、验证和限制保持一致；后续每次发布都沿用这个顺序。

- 在同一提交更新 `mygo.json` 和对应的 [CHANGELOG 小节](../CHANGELOG.md)。[仓库检查](../scripts/repo_rules.py)核验发布版本和说明。推送标签前运行[版本门禁](#协议与原生-e2e)。
- 参照[敏感字段检查脚本](../scripts/check-secrets.sh)扫描计划公开的引用和文件。另查本地 stash 和内部引用，将脱敏结果留在仓库外。
- 人工确认截图、二进制素材、提交作者邮箱、历史提交消息和诊断材料的公开范围。正则扫描不能证明这些内容无敏感信息；SQLite、私钥、钥匙串内容和原始 MCP 审计不得作为问题附件公开。
- 在 GitHub 启用私密漏洞报告、Secret scanning / Push protection，并为主分支配置所需检查；这些是仓库设置，不由本地文件自动启用。
- 首次只推选定分支及必要标签，避免 `--mirror` 把内部 refs 一并公开。确认 GitHub 检查及产物校验通过后，在工作流生成的 Release 草稿中补全中英文版本说明，注明实际平台验收及签名状态，再人工发布。

### 应用内更新

MyGo 更新器从 GitHub Release 读取签名归档、增量包和清单。已安装的应用使用随 `mygo.json` 分发的 Ed25519 公钥验证下载内容。[仓库检查](../scripts/repo_rules.py)核验公钥是否保持一致。更新签名私钥只保存在维护者的密钥库和仓库的 `MYGO_UPDATER_PRIVATE_KEY` Secret 中。

- [发布任务](../.github/workflows/package.yml)使用 [CHANGELOG.md](../CHANGELOG.md) 的对应版本说明创建或更新草稿，核验产物后最后上传更新清单。标签已有公开 Release 时，任务会失败。
- 发布草稿时决定渠道：保留 Pre-release 只推送给选择预览版的用户，取消勾选则成为正式版并推送给所有用户。
- 正式版渠道读取最新正式 Release 的清单；预览版渠道通过 GitHub API 读取最新一个 Release，匿名请求受每地址每小时 60 次的限制。增量包从最新正式版生成，预览版之间下载完整归档。
- 设置中的 GitHub 镜像地址只作为前缀加在 `https://github.com/` 下载地址之前，不代理 GitHub API；下载内容仍按内置公钥校验。

工作流成功不代表跨版本升级已经验收；替换、重启和升级后的数据状态需要在各平台用两个连续版本实际验证。

## CI 任务细节

检查范围见[提交工作流](../.github/workflows/check.yml)，产物校验和上传路径见[打包工作流](../.github/workflows/package.yml)。草稿接收 Windows NSIS 安装程序、macOS ARM64 DMG 与签名更新文件。ZIP 由本地构建提供。

可在 macOS/Linux 上进行目标编译与静态检查，例如：

```sh
GOOS=windows GOARCH=amd64 mise exec -- go build ./...
GOOS=windows GOARCH=amd64 mise exec -- go vet ./...
```

在 Windows 上执行[原生验收清单](platform-support.zh.md#windows-原生验收)。Docker 协议与 macOS 窗口需另跑[协议与原生 E2E](#协议与原生-e2e)。

## 协议与原生 E2E

在准备推送的干净提交上运行门禁，以目标远程分支的当前提交作为基线。例如：

```sh
mise run gate -- --base origin/main
mise run gate -- --base origin/main --plan
```

发布时追加 `--tag` 和拟推送的 `v*` 标签，可核验版本并运行全部验证层。`--plan` 预览已提交差异所需的验证层。[本地门禁](../scripts/gate.py)依次运行各层，原生层需要解锁的 macOS 图形会话，并会占用键盘焦点。GitHub CI 执行自己的[提交检查](../.github/workflows/check.yml)。推送所需的协议、原生窗口和 MCP 验证由本地门禁执行。

单独验证时，按[协议与原生联调](../dev/ssh-integration/README.zh.md)或 [MCP 联调](../dev/mcp-integration/README.zh.md)中的夹具、命令和覆盖范围操作。

## 动画性能

在已登录、未锁屏的 Apple Silicon Mac 上运行 `mise run animation-perf`。脚本自动构建隔离包、启动 Docker 夹具、操作真实窗口，默认重复三轮。运行时会使用键盘焦点。可用 `--scenario terminal-layout` 复测分屏一类动作，或用 `--output` 指定空的报告目录。完整清单以 [场景脚本](../scripts/animation_perf_scenarios.py) 为准，开屏在采集器内单独测量。

`report.md` 和 `report.json` 按动作报告实际帧间隔、最长间隔、估算漏过的刷新次数。提交后未显示的帧和因画面没有变化而跳过的绘制单独计数。连续滚动由脚本发送一系列滚轮事件。终端输出滑动、滚动条淡出、监控扫光、监控心跳和传输进度仅在实际运动时统计，其中扫光和输出滑动分别使用各自的帧率目标。拖入文件时，记录该文件的队列条目首次上屏的延迟。测试包在隔离环境中关闭系统级「减少动态效果」，可选的 `reduced-motion-toast` 场景会在测试应用内打开该选项。使用固定刷新模式做基线，在同一台 Mac 和同一显示模式下比较。`--baseline` 可传入上一份报告。发现漏过刷新时另跑 MyGo 分阶段计时，写入 `slow-frame-breakdown.json`。场景未触发或有效帧不足时报告无效，暂以报告观察性能变化。

[动画性能工作流](../.github/workflows/animation-perf.yml) 在 `main` 更新时自动运行，并尝试下载上一轮成功的报告作为基线。首次启用时，在能持续提供图形会话的专用 Mac 上配置 Docker、GitHub CLI 和带 `burrow-animation` 标签的自托管 runner，再设置仓库变量 `BURROW_ANIMATION_RUNNER=true`。此后每轮由工作流启动和收尾。

## 修改入口

代码职责见[架构与生命周期](architecture.zh.md)。主题修改使用[生成流程](theme-integration.zh.md#修改与生成)，派生文件由该流程更新。文档描述当前行为，验证结果应注明实际运行的提交、环境和范围，规则见[验证范围](limitations.zh.md#验证如何解读)。
