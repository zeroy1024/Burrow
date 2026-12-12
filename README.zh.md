<p align="center">
  <img src="assets/icon.png" width="88" alt="Burrow 应用图标">
</p>

<h1 align="center">Burrow</h1>

<p align="center"><a href="README.md">English</a> · <a href="README.zh.md">简体中文</a></p>

<p align="center"><strong>一个原生远程工作区，集成 SSH 终端、端口转发、文件传输和服务器监控。</strong></p>
<p align="center">面向日常远程开发与运维的 SSH / SFTP / FTP / FTPS 桌面应用。</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-0A84FF" alt="MIT 许可证"></a>
  <img src="https://img.shields.io/badge/status-developer_preview-64748B" alt="开发预览阶段">
  <img src="https://img.shields.io/badge/macOS-13%2B-64748B" alt="macOS 13 及以上">
</p>

<p align="center">
  <a href="#主要功能">主要功能</a> ·
  <a href="#界面预览">界面预览</a> ·
  <a href="#获取与运行">获取与运行</a> ·
  <a href="#使用文档">使用文档</a> ·
  <a href="SECURITY.zh.md">安全政策</a>
</p>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/readme/ssh-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="docs/screenshots/readme/ssh-light.png">
  <img src="docs/screenshots/readme/ssh-light.png" alt="Burrow 的 SSH 分屏工作区：主机目录、两个终端窗格和服务器状态面板" width="1424">
</picture>

<p align="center"><sub>同一工作区内整理连接、并排操作终端，并查看当前主机的状态。</sub></p>

## 主要功能

- **SSH 工作区**：多标签、组合分屏、窗格移动与放大；同一会话分屏复用 SSH 连接，每个 Shell 独立运行。支持密码、普通与加密私钥和 SSH agent。
- **[SSH 端口转发](docs/session-settings.zh.md#ssh-端口转发)**：从 SSH 标题栏管理本地 TCP 转发和 SOCKS5 代理，支持自定义监听地址。运行中的规则随对应的 SSH 连接保持活动。
- **连接网关**：独立管理 SSH / SOCKS5 / [WireGuard](docs/wireguard.zh.md) 出口与多级路径，供终端、文件传输和 MCP 使用，支持应用默认及按连接指定网关。
- **双面板文件管理**：在本地与远程目录之间浏览和传输，支持 SFTP、FTP、显式与隐式 FTPS，以及搜索、新建、重命名、删除和重名处理。
- **可控的传输队列**：文件与目录上传下载、并发任务、暂停、继续、取消和重试；任务按文件标签隔离，并支持退出后的离线恢复。
- **服务器监控**：查看 Linux 主机的 CPU、内存、网络、进程和基础信息。SSH 连接保持期间继续后台采样，并在趋势图上标出采样中断。服务器具备相应 SFTP 能力时显示根盘容量。
- **本机 MCP 服务**：通过 Streamable HTTP 向可信客户端开放授权范围内的 SSH 和文件操作，提供密钥、连接与能力授权、访问策略、人工审批、操作审计，以及实时只读展示 agent 命令与输出的 AI 会话视图。
- **中英文界面**：支持简体中文、English 和跟随系统，应用自身的菜单、弹窗、队列通知和辅助功能标签随语言切换；日期与时间按应用语言和系统区域格式显示，用户内容及远端输出保留原文。
- **按习惯调整**：明暗外观、终端配色、字体、光标和快捷键；密码、托管私钥与已保存私钥口令由 Vault 加密保存。

界面使用 Go 与 [MyGo](https://github.com/egoist/mygo) 构建，终端由 [Ghostty VT](https://github.com/ghostty-org/ghostty) 内核驱动。

## 界面预览

截图来自当前应用的原生 UI，使用虚构主机、文件、指标和任务数据，仅用于界面展示。现有展示图使用中文界面，不代表英文布局已验收。明暗 SSH 主图随 GitHub 页面主题切换。

### 文件管理与传输

本地与远程目录并排显示，传输队列集中呈现进度和状态。

![Burrow 文件传输：本地与远程双面板，以及运行中、已暂停和已完成的示例任务](docs/screenshots/readme/files.png)

### MCP 授权与审计

在 **MCP → 访问策略** 中，按密钥和连接为 SSH 命令或文件操作选择「允许」「人工审批」或「拒绝」。先检查密钥授权和本机目录范围。多条规则命中时，拒绝优先，其次是人工审批，最后是允许。未命中时沿用密钥权限，旧版拦截策略继续按拒绝处理。

桌面端会弹窗显示命令或文件操作，批准仅对本次请求生效。上传和下载会分别检查来源和目标，目录传输可能需要按路径及操作多次确认。关闭弹窗、拒绝或超时都会停止当前操作。每次审批最多等待两分钟，调用本身可能更早超时。可从策略的「命中审计」查看结果。文件策略只约束 MCP 文件工具，无法限制 SSH 命令内部的文件访问。

![Burrow MCP 页面：本机服务状态、授权密钥、访问策略和操作审计](docs/screenshots/readme/mcp.png)

## 获取与运行

Burrow 当前处于 **0.x 开发预览阶段**。安装包与版本说明见 [GitHub Releases](https://github.com/zeroy1024/Burrow/releases)，也可按下面的步骤从源码运行。

| 平台 | 当前状态 |
|---|---|
| macOS Apple Silicon | 主要开发平台，系统要求 macOS 13+；提供 APP / DMG / ZIP 构建入口 |
| Windows x64 / ARM64 | 已接入跨平台编译与安装包构建；原生启动、安装、升级和卸载仍待验收 |
| macOS Intel / Linux | 保留构建目标，运行与桌面集成尚未完整验证 |

完整验证范围见[平台支持](docs/platform-support.zh.md)。当前 macOS 发布签名为自签名，不提供 Apple 公证；Windows 可执行文件与安装包未做代码签名。

### 从源码运行

先安装 [mise](https://mise.jdx.dev/)，再在仓库根目录运行：

```sh
mise install
mise exec -- go run .
```

首次运行可能下载终端所需的原生库。开发版使用独立的数据目录；新建 SSH 会话后选择「保存并连接」，首次连接时核对主机指纹。具体操作见[首次使用](docs/getting-started.zh.md)。

### 开发与打包

使用 `mise run build` 打包当前平台产物，修改语言资源后运行 `mise run i18n`，推送前运行 `mise run gate -- --base origin/main`（任务定义见 [mise.toml](mise.toml) 与 [.github/workflows/check.yml](.github/workflows/check.yml)）。推送版本标签会触发 [.github/workflows/package.yml](.github/workflows/package.yml) 准备 GitHub Release 草稿，由维护者审核发布。

## 数据与连接

- 密码、托管私钥和已保存私钥口令加密存入 SQLite；各平台的自动解锁均使用本机私有密钥文件，也可开启应用密码解锁。数据库中的连接地址、路径和审计等元数据没有整体加密。
- 删除保存的主机或站点会关闭该条目关联的已保存会话；远端文件操作在文件页面单独执行。
- 恢复工作区和传输任务时保持离线，不会自动登录服务器或继续传输。强制结束或断电仍不保证恢复最后进度。
- MCP 可在授权范围内执行远程命令和读写文件，仅向可信客户端提供密钥。命令与输出可能含敏感内容，分享诊断材料前需脱敏。

详细边界见[数据与凭据](docs/storage.zh.md)及[已知限制](docs/limitations.zh.md)。漏洞请按 [SECURITY.zh.md](SECURITY.zh.md) 私密报告。

## 使用文档

| 主题 | 文档 |
|---|---|
| 首次使用 | [docs/getting-started.zh.md](docs/getting-started.zh.md) |
| 平台支持 | [docs/platform-support.zh.md](docs/platform-support.zh.md) |
| 会话、网关与设置 | [docs/session-settings.zh.md](docs/session-settings.zh.md) |
| WireGuard 网关 | [docs/wireguard.zh.md](docs/wireguard.zh.md) |
| 文件管理与传输 | [docs/file-transfer.zh.md](docs/file-transfer.zh.md) |
| 终端与配色 | [docs/terminal-themes.zh.md](docs/terminal-themes.zh.md) |
| 服务器监控 | [docs/monitoring.zh.md](docs/monitoring.zh.md) |
| 数据与凭据 | [docs/storage.zh.md](docs/storage.zh.md) |
| 已知限制 | [docs/limitations.zh.md](docs/limitations.zh.md) |

欢迎通过 [Issue](https://github.com/zeroy1024/Burrow/issues) 报告问题或提出建议。

## 许可

Burrow 自有代码采用 [MIT 许可证](LICENSE)。第三方代码、原生库、字体、图标和配色保留各自许可，完整文本见[第三方声明](THIRD_PARTY_NOTICES.md)，并随原生应用分发。
