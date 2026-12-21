# 平台支持与验收状态

[English](platform-support.md) | [简体中文](platform-support.zh.md)

共用 SSH、传输队列、会话和持久化逻辑，系统差异通过平台文件及 MyGo 的原生接口实现。构建成功、能够启动和功能验收分别记录。

## 当前目标

| 系统 / 架构 | 构建与产物 | 原生验证状态 |
|---|---|---|
| macOS arm64 | APP、DMG、ZIP、`update-darwin-arm64.json`；系统基线 macOS 13 | 已有本地单测/race、原生库 OpenSSL/组网测试与签名打包；发布流运行在 `macos-15` |
| macOS amd64（Intel） | APP、DMG、ZIP、`update-darwin-amd64.json` | 可在 Apple Silicon 上直接交叉编译；真机实库测试配置在 `macos-15-intel` CI（远端结果按版本记录） |
| macOS universal | Fat Mach-O APP、`burrow-{v}-universal.dmg`、`update-darwin-universal.json` | 通过 `lipo` 合并 `darwin-arm64` 与 `darwin-amd64` 切片，在线更新自动识别并拉取 `update-darwin-universal.json` |
| Windows amd64 / arm64 | 发布流在 `windows-2022` 与 `windows-11-arm` 并行编译原生 DLL 并跑实库 OpenSSL 测试，由 `ubuntu-24.04` 打包 NSIS 安装程序 | 真实桌面 GUI、安装卸载、自更新与杀软行为仍需按发版清单在实体 Windows 主机/VM 验收 |
| Linux amd64 / arm64 | `.deb`、`.rpm`、`.tar.gz`、`install.sh`、`update-linux-{arch}.json`（仅依赖 GTK 3，`webview: false`） | 可通过本地 Kiri/Docker 与 CI（`ubuntu-24.04` / `ubuntu-24.04-arm`）完成编译、共享库加载及 Xvfb 无头窗口启动冒烟；真 GPU/Wayland/托盘/密钥环需在桌面 Linux VM 验收 |

构建入口与本地容器流程见 [mise.toml](../mise.toml)、[tools/build/build.py](../tools/build/build.py) 与 [tools/build/linux-docker.py](../tools/build/linux-docker.py)。GitHub 发布工作流在 6 个真机架构上并行编译与实库校验，将 macOS 签名 Secret 隔离在单个 `macos` 打包作业中，并汇总 7 份平台更新清单。工作流配置本身不等于远端已执行或桌面已验收，具体结果按发布版本单独记录，详见[测试指南](testing.zh.md)。

## 已接入的平台差异

- 本地文件元数据隔离：Unix 使用 uid/gid 和 mode，Windows 显示 ACL，避免引用不存在的 `syscall.Stat_t`。
- Windows 私有文件在创建时设置当前账号与 SYSTEM 的受保护 DACL；已有暂存文件写入前收紧访问规则，下载覆盖前复制并验证目标 DACL。
- 文件打开和重命名基于已持有的目录/文件句柄，不通过「先检查不存在再重命名」实现禁止覆盖；文件名按目标系统组件规则校验。
- agent 认证和检测共用平台连接入口：Unix socket 或 Windows 本机命名管道，保留原超时、关闭及取消机制。
- SQLite 使用纯 Go 驱动，Windows 数据位于 `%LOCALAPPDATA%`，与缓存分目录；开发/正式目录和凭据服务隔离。
- 凭据存储使用 MyGo 接口；快捷键、系统窗口按钮预留区和普通关窗行为按平台处理。

Windows 命名管道使用固定 `go-winio v0.6.4`，其许可证随应用「关于」展示；没有升级主 MyGo 或 Ghostty。

## 界面语言验证

当前 i18n 改动已通过现有测试、race、英文环境测试、vet、本机构建及 Windows amd64/arm64 交叉编译与 vet，语言资源检查覆盖中英文键、参数和源代码遗漏文案。这些结果不代表原生语言切换、英文布局、系统弹窗或读屏已验收。

## 内置组网拓展验证

组网网关（`wireguard`、`easytier`、`zerotier`、`tailscale`）已收口为按需启用的内置[拓展功能](plugins.zh.md)。macOS arm64 通过 `test/e2e/mesh/run.py` 跑本机隔离的 EasyTier、Tailscale 与 ZeroTier 验证；Linux 容器可直接通过 `test/e2e/mesh/run.py --docker` 或 `mise run linux-docker -- --mesh` 运行同套测试。外部控制台账号审批与跨平台桌面交互按发版周期补充验收。构建与测试方法见[组网网关](mesh-gateways.zh.md)。

## WireGuard 验证

用户态 WireGuard 变更已通过本机 Go 构建/vet，以及 Linux amd64、Windows amd64/arm64 交叉构建/vet。本机回环 `-race` 探针已验证真实 PSK 握手、IPv4/IPv6 TCP 数据、隧道 DNS、Allowed IPs、关闭后重建、Vault 加密存储、终端/MCP/测试共享引用、冲突身份拒绝及最后引用释放后的清理。未执行原生 GUI 或 Windows/Linux 运行验收。实现不创建系统 TUN，不配置系统路由、DNS 或防火墙规则。见 [WireGuard 网关](wireguard.zh.md)。

## Windows 原生验收

下列项目仍需在实际 Windows 会话中完成，不能由交叉编译替代：

- 启动 EXE/解压便携包，检查 DLL 加载、显示缩放、窗口按钮、最小化与任务栏恢复。
- SSH 密码、普通/加密私钥、agent、首次信任与主机密钥变更拒绝。
- 终端输入、IME、复制粘贴、分屏焦点、窗口 resize 及关闭单窗格隔离。
- SFTP/FTP 上传下载，新目标提交、覆盖与保留两者，权限/文件占用错误，以及暂停、继续、取消和退出恢复。
- 私钥和暂存文件 ACL、覆盖后目标 ACL，路径替换、保留名称及不支持文件名的错误行为。
- Credential Manager 保存/读取，SQLite 文件锁、WAL 与私有 ACL，正常退出及重启后离线恢复。
- 使用生成的 EXE 安装程序验证安装、快捷方式、升级、卸载及数据保留。

现有原生 E2E 启动器使用 macOS `.app` 和自动化 overlay，尚未迁移为 Windows 驱动。验证结果应记录实际提交、系统版本、架构和未覆盖项，规则见[验证范围](limitations.zh.md#验证如何解读)。
