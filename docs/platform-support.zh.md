# 平台支持与验收状态

[English](platform-support.md) | [简体中文](platform-support.zh.md)

共用 SSH、传输队列、会话和持久化逻辑，系统差异通过平台文件及 MyGo 的原生接口实现。构建成功、能够启动和功能验收分别记录。

## 下载与验收

[预览版](https://github.com/zeroy1024/Burrow/releases)提供七个更新目标。应用内更新会选择对应平台和架构的清单，包括 macOS Universal。

| 系统 | 安装包 | 验收范围 |
|---|---|---|
| macOS 13+ | Apple Silicon、Intel、Universal 的 DMG | 自签名，未经 Apple 公证。Intel 有独立 CI，仍需实机检查界面与升级 |
| Windows | x64、ARM64 的 EXE 安装程序 | 未签名。两种架构分别构建和测试原生库，安装、交互和升级需在 Windows 上验证 |
| Linux | x64、ARM64 的 DEB、RPM、tar.gz | 使用 GTK 3，无需 WebKitGTK。发版流程在 Xvfb 中检查启动，GPU、Wayland 和托盘需桌面实测 |

Linux 托盘还需要 `libayatana-appindicator3` 和支持 AppIndicator 的面板。macOS 和 Windows 的托盘弹窗功能见[首次使用](getting-started.zh.md)。

[提交检查](../.github/workflows/check.yml)覆盖六个原生架构。[打包工作流](../.github/workflows/package.yml)默认在自托管的 Apple Silicon 节点构建、合并和签名三个 macOS 版本，可通过 `BURROW_MACOS_RUNNER` 或手动发版参数选择其他节点。Windows 的两个原生节点分别构建 DLL，再由 Linux 打包。具体检查见[测试指南](testing.zh.md)。

## 本地打包

在仓库根目录[构建原生库](mesh-gateways.zh.md#从源码构建)后，运行 `mise run build` 打包当前平台。macOS 默认校验项目签名身份。仅在本机验证时，可用 `mise exec -- uv run --script tools/build/build-macos.py --sign -` 临时签名。Windows 本地构建会额外生成便携 ZIP，公开下载请选 EXE 安装程序。

## 平台差异

- Windows 使用 ACL 管理文件权限，Unix 使用 uid、gid 和 mode。文件覆盖和命名限制见[文件传输](file-transfer.zh.md)。
- SSH agent 在 macOS 和 Linux 上使用 Unix socket，Windows 使用本机命名管道。
- 各平台的 Vault 默认使用私有本地密钥文件自动解锁，开发版和正式版数据隔离。换机前请阅读[备份说明](storage.zh.md)。
- 窗口按钮、托盘和[快捷键](session-settings.zh.md#默认快捷键)随平台变化。Linux 窗口保持不透明。

## 组网网关验证

[组网拓展](extensions.zh.md)的隔离测试在 macOS 上运行 `python3 -B test/e2e/mesh/run.py`，在 Linux 容器中运行 `mise run linux-docker -- --mesh`。[组网网关](mesh-gateways.zh.md)和 [WireGuard](wireguard.zh.md) 分别说明前置条件和已测范围。仍需单独验证外部控制台审批和跨设备通信。

## Windows 原生验收

下列项目仍需在实际 Windows 会话中完成，不能由交叉编译替代：

- 启动 EXE/解压便携包，检查 DLL 加载、显示缩放、窗口按钮、最小化与任务栏恢复。
- SSH 密码、普通/加密私钥、agent、首次信任与主机密钥变更拒绝。
- 终端输入、IME、复制粘贴、分屏焦点、窗口 resize 及关闭单窗格隔离。
- SFTP/FTP 上传下载，新目标提交、覆盖与保留两者，权限/文件占用错误，以及暂停、继续、取消和退出恢复。
- 私钥和暂存文件 ACL、覆盖后目标 ACL，路径替换、保留名称及不支持文件名的错误行为。
- Vault 自动解锁与旧版 Credential Manager 迁移，SQLite 文件锁、WAL 与私有 ACL，正常退出及重启后离线恢复。
- 使用生成的 EXE 安装程序验证安装、快捷方式、升级、卸载及数据保留。

现有原生 E2E 启动器使用 macOS `.app` 和自动化 overlay，尚未迁移为 Windows 驱动。验证结果应记录实际提交、系统版本、架构和未覆盖项，规则见[验证范围](limitations.zh.md#验证如何解读)。
