# 平台支持与验收状态

[English](platform-support.md) | [简体中文](platform-support.zh.md)

共用 SSH、传输队列、会话和持久化逻辑，系统差异通过平台文件及 MyGo 的原生接口实现。构建成功、能够启动和功能验收分别记录。

## 当前目标

| 系统 / 架构 | 构建与产物 | 原生验证状态 |
|---|---|---|
| macOS arm64 | APP、DMG、ZIP；系统基线为 macOS 13；发布标签 CI 上传 DMG | 已有测试/race、静态检查及标准打包；GitHub 托管构建需配置签名 Secret 并远端验证 |
| macOS amd64 | 同一构建入口保留该目标 | 本次未在 Intel 机器运行 |
| Windows amd64 / arm64 | 发布标签 CI 生成 NSIS 安装程序，包含对应的 `ghostty-vt.dll`、`libeasytier_core.dll`、`libzt.dll` 和 `burrow_rdp.dll`。本地入口保留便携 ZIP | 尚无 Windows 原生运行结果；最低系统版本、应用内更新及杀软情况待原生验证确认 |
| Linux amd64 | 已有目标编译检查；构建入口复用 MyGo | 未验证发行版依赖、X11/Wayland、系统凭据及桌面交互 |
| Linux arm64 | 本地已构建 DEB、RPM 和 tar.gz | 三个包均核对了 IronRDP 资源。解包后的 DEB 和 tar.gz 在容器内通过动态加载、X.224 和 TLS 证书校验。尚未验证系统安装和图形会话 |

构建方式与产物位置见 [mise.toml](../mise.toml) 与 [tools/build/build.py](../tools/build/build.py)。本机构建由 MyGo 准备 NSIS，交叉构建安装程序需主机提供 `makensis`。GitHub 标签工作流用 `windows-2022` 编译原生网关和 RDP DLL，`ubuntu-24.04` 打包 Windows 安装程序，Apple Silicon `macos-15` 构建 macOS 应用。macOS 签名身份通过仓库 Secret 导入临时钥匙串。工作流配置存在不表示标签触发、附件上传或原生运行已经通过，远端结果需分别记录。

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

## 组网插件验证

本轮[插件验证](plugins.zh.md)覆盖 macOS arm64 独立安装和进程启动。此前在 macOS arm64 上使用独立标识和临时签名打包，检查内置库加载和签名，并在本机隔离网络中验证 EasyTier 与 Tailscale 的双节点 SSH 和 SFTP。ZeroTier 使用临时自组网验证节点身份恢复，额外的 TCP 回环验证使用单独的测试库。尚未验证外部账号、真实控制台审批、跨设备 ZeroTier 通信或其他平台的原生库。构建和测试方法见[组网网关](mesh-gateways.zh.md)。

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
