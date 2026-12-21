<p align="center">
  <img src="assets/icon.png" width="80" alt="Burrow 应用图标">
</p>

<h1 align="center">Burrow</h1>

<p align="center"><a href="README.md">English</a> · <strong>简体中文</strong></p>

<p align="center">
  <strong>一款集成分屏终端、文件传输、端口转发和主机监控的原生 SSH 客户端。</strong><br>
  开启本机 MCP 服务后，可以为 AI 客户端指定可用的连接，实时查看它执行的命令。
</p>

<p align="center">
  <strong><a href="https://github.com/zeroy1024/Burrow/releases">下载 macOS、Windows 和 Linux 预览版</a></strong><br>
  <a href="https://zeroy1024.github.io/Burrow/?lang=zh">官网</a> ·
  <a href="#快速上手">快速上手</a> ·
  <a href="#项目架构">项目架构</a> ·
  <a href="#使用文档">使用文档</a> ·
  <a href="#从源码运行">从源码运行</a>
</p>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/readme/ssh-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="docs/screenshots/readme/ssh-light.png">
  <img src="docs/screenshots/readme/ssh-light.png" width="1440" alt="SSH 工作区并排显示 atlas-api 的服务日志和 atlas-db 的数据库会话，右侧是当前主机的实时状态">
</picture>

<p align="center"><sub>左边查 API 日志，右边看数据库连接，侧栏显示当前主机的负载。<a href="docs/screenshots/readme/ssh-light.png">浅色</a> · <a href="docs/screenshots/readme/ssh-dark.png">深色</a></sub></p>

## 下载安装

Burrow 目前处于 **0.x 开发预览阶段**。在 [GitHub Releases](https://github.com/zeroy1024/Burrow/releases) 的 **Assets** 中按系统和处理器选择安装包。文件名中的 `*` 代表版本号。

| 平台 | 安装包 / 分发包 |
| --- | --- |
| macOS 13+ · Apple Silicon | `burrow-*-arm64.dmg` |
| macOS 13+ · Intel x64 | `burrow-*-amd64.dmg` |
| macOS 13+ · Universal 通用版 | `burrow-*-universal.dmg` |
| Windows · x64 | `burrow-setup-*-amd64.exe` |
| Windows · ARM64 | `burrow-setup-*-arm64.exe` |
| Linux · x64 | `burrow_*_amd64.deb` · `burrow-*-1.x86_64.rpm` · `burrow-*-linux-amd64.tar.gz` |
| Linux · ARM64 | `burrow_*_arm64.deb` · `burrow-*-1.aarch64.rpm` · `burrow-*-linux-arm64.tar.gz` |

Linux 包仅依赖 GTK 3（不需要 WebKitGTK）。macOS 是主要开发平台，应用使用自签名，未经过 Apple 公证；Windows 安装包未签名；Intel Mac、Windows 与 Linux 真机桌面验收状态单独记录在[平台支持](docs/platform-support.zh.md)中。详见[更新日志](CHANGELOG.md)。

## 快速上手

1. 在 **SSH** 侧栏点 **＋**，填写主机地址、端口和用户名，选择密码、私钥或 SSH agent 认证。
2. 选择 **保存并连接**。首次连接时，先通过可信渠道核对主机指纹，再确认信任。
3. 在已连接的窗格上点分屏按钮，打开另一个独立的 Shell。两个窗格复用同一条 SSH 连接，也可以把其他主机的标签拖进来并排查看。

连接 Linux 主机后，Burrow 会通过已有的 SSH 连接采集 CPU、内存、网络和进程数据。收起面板后采样仍会继续，重新打开就能看到这段时间的趋势。连接断开后样本会清除。其他系统主要显示主机基本信息。详见[服务器监控](docs/monitoring.zh.md)。

## 日常使用

以下截图来自当前源码构建的 macOS 原生界面。主机、命令输出、文件和指标均为演示数据。

### 在本地和远程目录之间传文件

右键点击 SSH 主机，选择 **快捷添加到 SFTP…**，即可沿用地址、认证方式和网关。保存后可以单独编辑文件站点。Burrow 也支持 FTP、显式 FTPS 和隐式 FTPS。

在两个面板之间拖动文件或目录即可上传或下载。每个标签都有自己的任务列表，可以暂停、继续、取消或重试。切回终端后，传输仍在后台运行。

![文件传输界面左侧是本地目录，右侧是远程目录，底部队列中有正在上传、已暂停和已完成的任务](docs/screenshots/readme/files.png)

### 查看 AI 在服务器上做了什么

开启本机 [MCP 服务](docs/mcp.zh.md)后，给可信客户端分配独立密钥，按连接授予执行命令、读文件或写文件的权限。在 **AI 会话** 中实时查看命令和输出，在 **审计记录** 中回查每次调用的结果。

**AI 会话视图是只读的，但获准执行 SSH 命令的客户端可以修改远程系统。** MCP 文件策略只约束文件工具，无法限制命令内部的文件访问。

![AI 会话中，发布检查助手正在 atlas-api 上查看容器状态、检查服务健康状况并跟踪日志](docs/screenshots/readme/mcp.png)

> 从 v0.1.18 起，你可以要求客户端在执行指定命令或文件操作前征得你的同意。通过[策略试运行](docs/mcp.zh.md#访问策略与人工审批)可以提前查看哪些规则会生效。

### 通过网关连接内网，或把端口转到本机

- **连接网关** 决定如何到达目标主机。开箱支持串联 SSH 跳板和 SOCKS5 代理；在「设置 → 拓展功能」启用对应[拓展](docs/plugins.zh.md)后，第一跳支持 [WireGuard](docs/wireguard.zh.md)、[EasyTier、ZeroTier 和 Tailscale](docs/mesh-gateways.zh.md)，无需安装系统 VPN 客户端。终端、文件传输和 MCP 共用路由设置，支持应用默认值和单独指定。组网仅影响 Burrow 的流量。
- **[SSH 端口转发](docs/session-settings.zh.md#ssh-端口转发)** 让本机应用通过已有的 SSH 连接访问远端服务。例如，让数据库客户端连接 `127.0.0.1:15432`，由 `atlas-api` 转到 `atlas-db:5432`。也可以启动本地 SOCKS5 代理。SSH 断开时，转发随之停止。

<details>
<summary>查看多跳网关和端口转发截图</summary>

| 经 SSH 跳板和 SOCKS5 代理连接目标 | 在 SSH 工作区管理转发规则 |
| --- | --- |
| ![从本机依次经过 West bastion 和 Atlas LAN 到达目标主机](docs/screenshots/readme/gateway.png) | ![终端下方列出 API、PostgreSQL 和 SOCKS5 的监听地址及运行状态](docs/screenshots/readme/forward.png) |

</details>

### 在后台运行和调整外观

默认关闭主窗口会退出应用。在 **设置 → 通用** 中启用后台运行后，已有连接、传输和已启用的 MCP 服务会保持活动，已解锁的凭据也会保持解锁。通过 macOS 菜单栏或 Windows 托盘可以跳转到 SSH 和 AI 会话、查看传输进度或停止 MCP。

界面可切换简体中文、English 或跟随系统。终端支持单独设置配色、字体和光标，常用操作可以自定义快捷键。

<details>
<summary>查看终端配色和菜单栏面板</summary>

<p align="center">
  <img src="docs/screenshots/readme/themes.png" width="74%" alt="终端设置中的配色方案、字体和预览">
  <img src="docs/screenshots/readme/tray.png" width="23%" alt="菜单栏面板中的 MCP 状态、AI 会话、SSH 延迟和传输进度">
</p>

</details>

## 本地数据与恢复

- **凭据**由 Vault 加密后存入 SQLite，包括密码、托管私钥和保存的私钥口令。默认使用本机私有密钥文件自动解锁，也可以设置应用密码。
- **连接地址、文件路径和审计记录**等元数据没有整体加密。命令和输出可能含敏感内容，分享截图、日志或数据库前请先脱敏。
- **重新启动后**，恢复的工作区和传输任务保持离线，需要手动连接或继续传输。强制结束或断电可能丢失最近的进度。删除保存的主机或站点会关闭关联会话，远端文件仍保留。

## 项目架构

Burrow 用 Go 编写，采用多模块工作区结构（`core/` + `desktop/`，并预留 `ios/` 与 `android/` 壳层目录）。[桌面启动入口](desktop/main.go)在同一个进程中组装[桌面界面](desktop/internal)和可选的[本机 MCP 服务](core/mcp)。桌面界面基于 [MyGo](https://github.com/egoist/mygo) 构建，终端由 [Ghostty VT](https://github.com/ghostty-org/ghostty) 驱动。MCP 客户端通过 Streamable HTTP 提交请求。两个入口共用同一个[应用层](core/app)。

![Burrow 架构图。桌面与 MCP 两个入口通过应用层调用主机目录、连接、传输和监控四项服务，底层负责协议和存储](docs/architecture.zh.svg)

以**上传一个文件**为例，拖放文件会创建[桌面任务](core/app/transfers.go)。[MCP 上传请求](core/app/mcp/backend.go)还需要检查密钥权限、目录范围和访问策略。两者共用[传输队列](core/internal/service/transfer)，每个任务都记录来源。MCP 客户端只能查询和取消自己密钥下的任务。

- [MCP 应用模块](core/app/mcp)负责授权、审批和审计。桌面界面通过[管理接口](core/app/mcpadmin)配置密钥、处理审批请求。
- [业务服务](core/internal/service)分别管理目录、连接、传输、监控和远程桌面。服务之间互不导入，应用层协调跨服务工作。
- [基础设施](core/internal/infra)实现网络协议、本地文件访问、SQLite 存储、Vault 和数据迁移。[领域模型](core/domain)定义连接配置和工作区状态，[主题](core/design)独立管理界面与终端配色。
- [核心](core/arch_test.go)与[桌面](desktop/arch_test.go)架构测试检查依赖方向，确保 `core/` 零 MyGo 依赖独立编译运行，应用层无需依赖 MCP 的 HTTP 实现或 SDK。

## 使用文档

| 我想了解 | 指南 |
| --- | --- |
| 安装和首次连接 | [首次使用](docs/getting-started.zh.md) · [平台支持](docs/platform-support.zh.md) · [已知限制](docs/limitations.zh.md) |
| 连接服务器和内网 | [会话、网关与设置](docs/session-settings.zh.md) · [WireGuard](docs/wireguard.zh.md) · [EasyTier / ZeroTier / Tailscale](docs/mesh-gateways.zh.md) |
| 操作远程主机 | [文件管理与传输](docs/file-transfer.zh.md) · [终端与配色](docs/terminal-themes.zh.md) · [服务器监控](docs/monitoring.zh.md) |
| 授权和本地数据 | [MCP 接入与审批](docs/mcp.zh.md) · [数据与凭据](docs/storage.zh.md) |

直连 SSH、SFTP/FTP、RDP 与 VNC 均为核心内置能力，开箱可用；WireGuard、EasyTier、ZeroTier、Tailscale 与 JumpServer 可在 **设置 → 拓展功能** 按需启用。详见[拓展功能说明](docs/plugins.zh.md)和[远程会话配置与验收](docs/remote-sessions-validation.zh.md)。

## 从源码运行

安装 [mise](https://mise.jdx.dev/) 后，在仓库根目录运行以下命令。

```sh
mise install
mise run dev
```

开发版使用独立的数据目录。运行 `mise run plugins:dev` 预打包七个插件，再用 `mise run dev` 启动应用，在「设置 → 插件」按需安装本地包。以后启动无需重新打包。也可用 `mise run dev:plugins` 一次完成打包和启动。原生插件的工具链要求见[组网网关构建说明](docs/mesh-gateways.zh.md#从源码构建)。

- `mise run build` 打包当前平台的应用。macOS 打包直接使用预编译的分层图标 [Assets.car](desktop/assets/Assets.car)（修改 [AppIcon.icon](desktop/assets/AppIcon.icon) 后再使用 Xcode 26+ `actool` 重新生成），同时附带旧版 `.icns` 兼容 macOS 13 及以上系统。
- `mise run i18n` 在修改语言资源后重新生成本地化代码并检查中英文完整性。
- `mise run gate core mygo` 运行核心和桌面测试，无需 Docker，也不会占用前台窗口。
- `mise run gate -- --base origin/main` 按已提交的改动运行后台检查。集成测试和桌面操作见[测试指南](docs/testing.zh.md)。

任务定义见 [mise.toml](mise.toml) 和 [CI 检查](.github/workflows/check.yml)。推送版本标签后，[打包工作流](.github/workflows/package.yml)会准备 GitHub Release 草稿，由维护者审核发布。

## 反馈与许可

问题和建议请提交到 [Issues](https://github.com/zeroy1024/Burrow/issues)。安全漏洞请按[安全政策](SECURITY.zh.md)私密报告。

Burrow 自有代码采用 [MIT 许可证](LICENSE)。第三方代码、原生库、字体、图标和配色保留各自许可，详见随应用分发的[第三方声明](THIRD_PARTY_NOTICES.md)。
