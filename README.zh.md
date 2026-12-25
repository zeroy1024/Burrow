<p align="center">
  <img src="desktop/assets/icon.png" width="80" alt="Burrow 应用图标">
</p>

<h1 align="center">Burrow</h1>

<p align="center"><a href="README.md">English</a> · <strong>简体中文</strong></p>

<p align="center">
  <strong>把 SSH 终端和 RDP、VNC 远程桌面放进同一个窗口。</strong><br>
  直连主机或访问 JumpServer 资产。传文件、看监控，也能按需授权 AI 协助排查。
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
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/readme/mixed-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="docs/screenshots/readme/mixed-light.png">
  <img src="docs/screenshots/readme/mixed-light.png" width="1440" alt="左侧 SSH 查看 API 日志，右侧 RDP 桌面显示服务状态">
</picture>

<p align="center"><sub>左边查 API 日志，右边在 Windows 桌面核对服务状态。截图使用演示数据和模拟远程画面。</sub></p>

- **混合分屏**支持同时查看四个会话，把标签拖到一起即可。主机和文件站点支持三级分组。
- **访问内网**时，可以串联 SSH 跳板和 SOCKS5，或用 WireGuard、EasyTier、ZeroTier、Tailscale。网关只影响 Burrow 的流量。
- **双栏文件传输**支持 SFTP、FTP 和 FTPS。普通 SSH 会话还支持端口转发和 Linux 实时监控。
- **本机 MCP** 默认关闭。开启后可按客户端授权命令和文件操作，为指定操作设置单次审批，并回查审计记录。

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

Linux 需要 GTK 3，无需 WebKitGTK。macOS 预览版使用自签名，未经 Apple 公证。Windows 安装包未签名。详见[平台支持](docs/platform-support.zh.md)与[更新日志](CHANGELOG.md)。

## 快速上手

1. 在 **远程会话** 侧栏点 **＋**，选择 SSH、RDP 或 VNC，填写地址与认证信息。
2. 选择 **保存并连接**。首次连接时，通过可信渠道核对主机或证书指纹。
3. 拖入另一个标签分屏。要使用 JumpServer 或组网网关，先在 **设置 → [拓展功能](docs/extensions.zh.md)** 打开对应开关。

<details>
<summary>查看文件传输、网关、AI 会话和托盘截图</summary>

| 双栏文件传输 | 多跳网关 |
| --- | --- |
| <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/readme/files-dark.png"><source media="(prefers-color-scheme: light)" srcset="docs/screenshots/readme/files.png"><img src="docs/screenshots/readme/files.png" alt="传输队列"></picture> | <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/readme/gateway-dark.png"><source media="(prefers-color-scheme: light)" srcset="docs/screenshots/readme/gateway.png"><img src="docs/screenshots/readme/gateway.png" alt="网关路径"></picture> |
| **只读 AI 会话** | **托盘里的近 24 小时 MCP 调用** |
| <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/readme/mcp.png"><source media="(prefers-color-scheme: light)" srcset="docs/screenshots/readme/mcp-light.png"><img src="docs/screenshots/readme/mcp-light.png" alt="AI 会话"></picture> | <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/readme/tray.png"><source media="(prefers-color-scheme: light)" srcset="docs/screenshots/readme/tray-light.png"><img src="docs/screenshots/readme/tray-light.png" width="320" alt="托盘调用趋势与会话摘要"></picture> |

</details>

**授权前请注意**，AI 会话视图只读，但获准执行 SSH 命令的客户端可以修改远端系统。文件策略只约束 MCP 文件工具，无法限制命令内部的文件访问。

## 本地数据与恢复

- **凭据**由 Vault 加密后存入 SQLite，包括密码、托管私钥和保存的私钥口令。默认使用本机私有密钥文件自动解锁，也可以设置应用密码。
- **连接地址、文件路径和审计记录**等元数据没有整体加密。命令和输出可能含敏感内容，分享截图、日志或数据库前请先脱敏。
- **重新启动后**，恢复的工作区和传输任务保持离线，需要手动连接或继续传输。强制结束或断电可能丢失最近的进度。删除保存的主机或站点会关闭关联会话，远端文件仍保留。

## 使用文档

| 我想了解 | 指南 |
| --- | --- |
| 安装和首次连接 | [首次使用](docs/getting-started.zh.md) · [平台支持](docs/platform-support.zh.md) · [已知限制](docs/limitations.zh.md) |
| 远程桌面和堡垒机 | [SSH / RDP / VNC 与 JumpServer](docs/remote-sessions.zh.md) · [拓展功能](docs/extensions.zh.md) |
| 连接服务器和内网 | [会话、网关与设置](docs/session-settings.zh.md) · [WireGuard](docs/wireguard.zh.md) · [EasyTier / ZeroTier / Tailscale](docs/mesh-gateways.zh.md) |
| 操作远程主机 | [文件管理与传输](docs/file-transfer.zh.md) · [终端与配色](docs/terminal-themes.zh.md) · [服务器监控](docs/monitoring.zh.md) |
| 授权和本地数据 | [MCP 接入与审批](docs/mcp.zh.md) · [数据与凭据](docs/storage.zh.md) |

## 项目架构

[桌面端](desktop/)使用 MyGo 和 Ghostty VT。[本机 MCP 服务](desktop/internal/mcp/)与桌面端共享 [Go 应用层](core/app/)及 [Agent 工具层](core/app/agenttools/)，由它协调连接、传输、监控、远程桌面和 JumpServer。各协议通过 [conn](core/internal/service/conn/) 使用统一的网关路由。移动端目录仅为预留。

![桌面与 MCP 入口、共享应用层、六项服务及底层协议和存储](docs/architecture.zh.svg)

## 从源码运行

安装 [mise](https://mise.jdx.dev/) 并准备[原生构建工具链](docs/mesh-gateways.zh.md#从源码构建)。首次运行或更新原生组件后，在仓库根目录执行以下命令。

```sh
mise install
mise exec -- python3 -B tools/build/native.py
mise run dev
```

开发版使用独立的数据目录。日常启动只需 `mise run dev`。用 `mise run gate core mygo` 运行后台测试，`mise run build` 打包。macOS 打包需要[签名配置](docs/platform-support.zh.md#本地打包)。详见[测试指南](docs/testing.zh.md)和[构建任务](mise.toml)。

## 反馈与许可

问题和建议请提交到 [Issues](https://github.com/zeroy1024/Burrow/issues)。安全漏洞请按[安全政策](SECURITY.zh.md)私密报告。

Burrow 自有代码采用 [MIT 许可证](LICENSE)。第三方代码、原生库、字体、图标和配色保留各自许可，详见随应用分发的[第三方声明](THIRD_PARTY_NOTICES.md)。
