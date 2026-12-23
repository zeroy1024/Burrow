# 远程会话开发与验收

[English](remote-sessions-validation.md) · [简体中文](remote-sessions-validation.zh.md)

连接步骤见[远程会话](remote-sessions.zh.md)。[原始实施计划](archive/remote-sessions-plan.zh.md)和[历次验收与性能数据](archive/remote-sessions-results.zh.md)已归档。

## 开发和打包

准备[源码构建工具链](mesh-gateways.zh.md#从源码构建)，在仓库根目录运行以下命令。

```sh
mise exec -- python3 -B tools/build/native.py
mise run dev
```

[原生运行库构建脚本](../tools/build/native.py)将原生库暂存到 `desktop/resources/<系统>-<架构>/`。[IronRDP 构建脚本](../tools/build/rdp.py)按 [Cargo.lock](../native/rdp/Cargo.lock) 编译当前目标，在 `.cache/rdp/` 缓存依赖和编译产物，向 `desktop/resources/<系统>-<架构>/` 写入动态库、`rdp-dependencies.json` 和 `rdp-licenses.txt`。源码、锁文件、构建脚本和三项输出的摘要均匹配时，直接复用已校验的组件。修改 Rust 后可运行 `mise exec -- python3 -B tools/build/native.py --rdp-only` 刷新资源。

[OpenSSL 构建脚本](../native/rdp/openssl.py)校验 OpenSSL 4.1.1 源码包 SHA-256，在 `.cache/rdp/openssl` 下为目标平台编译静态库。需要 Perl 和 make（Windows 使用原生 Perl 和 MSVC nmake）。安装包无需额外的 OpenSSL 动态库。升级时同步更新版本、源码摘要和 [许可文件](../desktop/licenses/openssl.txt)。

开发构建和安装包都从应用资源目录加载原生库。跨系统打包时先在目标平台准备对应架构的库，详见[平台支持](platform-support.zh.md)。

## 可选的隔离预览

需要全新测试数据时，可在 macOS 上运行以下命令。预览版复用同一份正式 RDP 运行库。

```sh
python3 -B test/remote_p0/preview.py
```

[构建脚本](../test/remote_p0/preview.py)在 `.cache/remote-p0/preview-*/` 输出应用和对应数据目录。打开最后一行列出的 `Burrow Remote P0.app`。每次构建使用独立的目录、预览专用标识 `dev.burrow.remote-p0` 和本地临时签名，不注册更新源。应用内包含本次预览的绝对数据路径，仅供本机验证。请用测试数据，清理缓存会一并清掉预览数据。

Windows 本机预览将数据放在可执行文件旁的 `preview-data`。`python3 -B test/remote_p0/preview.py --check-windows` 构建 amd64 和 arm64 预览，检查 Ghostty DLL 是否存在及 EXE 和随包 DLL 的 PE 架构。它跳过安装程序，不补建缺失的原生库，也不验证真实连接。

## 数据和回退

[本地来源配置](../core/app/jumpserver.go)写入 `jumpserver.sources`。普通 SSH 工作区继续写 V2。包含桌面或受管窗格时写 V3。从 V2 切换的事务把先前的布局与端点副本保存在 `workspace.preRemote.v2`。新布局校验或写入失败时，旧数据保持不变。该设置仅保留旧布局信息，无法代替整个数据库和保险库的降级备份。旧版客户端不识别 V3。

受管叶子只包含来源、身份、组织、资产、协议和托管账户引用。重启后新窗格离线显示，用户发起连接时重新授权。令牌、一次性验证码、审批内容和画面不进工作区。受管窗格和本地桌面都不能通过现有 MCP 的 SSH 或文件工具访问。

## 复验命令

从仓库根目录执行。首次联测需要 Docker、Compose、可拉取的公开镜像和包源。桌面脚本另需 Rust。各脚本将构建产物放入 `.cache/remote-p0/` 或 `.cache/remote-rollout/`，Docker 保留本地镜像缓存。每次启动独立服务，使用合成凭据。JumpServer 联测只在隔离 Docker 网络运行，通过测试进程的环回 TLS 代理访问，结束时回收该次 Compose 项目及卷。脚本不扫描本机配置，也不读生产账户。

```sh
# 本地协议契约
P0_COUNT=30 sh test/remote_p0/run.sh
# 直连、图形协议、网关和混合工作区
sh test/e2e/desktop-integration/run.sh
# 使用优化构建复测，每种协议各重连 100 次
BURROW_DESKTOP_RELEASE=1 BURROW_DESKTOP_RECONNECTS=100 sh test/e2e/desktop-integration/run.sh
# Core、Koko 与 Lion
python3 -B test/e2e/jumpserver-integration/run.py
# 无竞态插桩的性能记录
sh test/e2e/desktop-integration/measure.sh
```

后台回归和需要前台权限的验证分开运行，见[测试指南](testing.zh.md)。Go 竞态检测不覆盖 Rust。Rust 适配层另跑 `cargo test --locked --features desktop` 和 `cargo clippy --locked --all-features --all-targets -- -D warnings`，工作目录为 `native/rdp`，环境变量沿用[桌面脚本](../test/e2e/desktop-integration/run.sh)。

## 发布前仍需实机确认

- Windows 11 和 Windows Server 的 [CredSSP](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-cssp/385a7489-d46b-464c-b224-f7340e308a5c) 登录、域策略、中文输入法、动态分辨率和断开重连。Kerberos、RD Gateway、UDP 及多屏不在当前实现内。
- macOS 屏幕共享实机。当前按标准 VNC 协商，不覆盖 Apple 专有身份验证。验证真实窗口的跨屏缩放、全屏、输入法候选框、GPU 上传和前后台功耗。
- 企业站点的外部 MFA、独立节点与网关可达性。容器测试未调用短信或邮件服务，未逐帧播放录像。
- 各平台发布签名、安装及升级回退。Windows amd64 和 arm64 还需用对应的安装包实测原生 DLL。Go 交叉构建无法覆盖原生组件。

四窗格 8 小时稳定性验收仍待完成。单独运行时使用 `BURROW_DESKTOP_DURATION=8h sh test/e2e/desktop-integration/run.sh`。
