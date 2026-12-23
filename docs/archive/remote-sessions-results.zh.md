# 归档 · 远程会话验收与性能记录

[English](remote-sessions-results.md) · [简体中文](remote-sessions-results.zh.md)

> 以下记录来自 2026 年 12 月的阶段性构建，结果仅适用于文中列出的版本和环境。另见[原始计划](remote-sessions-plan.zh.md)与[当前复验步骤](../remote-sessions-validation.zh.md)。

## 本机结果

2026-12-17，macOS arm64，Go 1.27.4。以下均使用临时会话或离屏界面。各阶段的发布条件仍按[设计文档](remote-sessions-plan.zh.md)判定。

四层后台门禁通过 799 项，其中核心 448、MyGo 300、协议 50、终端联测 1。按需启动的桌面套件和 JumpServer 套件另计。仓库完整检查、Go 竞态、英文环境、带全部远程测试标签的 `go vet` 及 Windows amd64/arm64、Linux amd64 交叉构建通过。未安装 Gitleaks，本地检查跳过该项可选扫描。

| 路径 | 验证到的行为 |
| --- | --- |
| P0、P1 | 四项[早期探针](../../test/remote_p0/README.zh.md)连续 30 轮。离屏覆盖分屏、缩放、焦点、协议切换、只读、取消、失焦释放和迟到事件。真实 SSH 终端输入和 RDP/VNC 同屏，另有一个未登录的受管占位。重启后恢复 V3，另测写入失败回滚 |
| P2、P5 | [Core 与 Koko 5.2.1 CE](../../test/e2e/jumpserver-integration/compose.yml)验证了密码登录、登录 OTP、组织与授权目录、节点、收藏、资产审批拒绝/取消/通过和资产 OTP。实际 Koko SSH 收发，Lion RDP/VNC 变色、指针、按键、双向文本剪贴板。三条路径均验证管理员锁定、恢复、强制终止和撤权后阻止重连。[服务端校验](../../test/e2e/jumpserver-integration/audit.py)读取 SSH 命令与压缩录像标记，并检查图形录像分片中的 `size` 和 `sync` |
| P3 | [TigerVNC 和 x11vnc](../../core/internal/infra/vnc/integration_test.go)覆盖 Raw、Hextile、ZRLE、Tight 和自动选择，校验首帧、增量、颜色、鼠标和键盘。TigerVNC 另测 VeNCrypt 两种 X509 方式与 UTF-8 剪贴板，x11vnc 使用传统剪贴板。另有 [guacd 代理联测](../../core/internal/infra/lion/) |
| P4 | [独立的 CredSSP 测试](../../native/rdp/src/desktop.rs)与内存服务端完成 HYBRID 和 HYBRID_EX 交互，拒绝错误公钥或密码。[xrdp 联测](../../core/internal/infra/rdp/integration_test.go)在 TLS 1.3 和仅支持 TLS 1.0 的环境验证证书、首帧、键鼠、动态尺寸和中文剪贴板。默认拒绝 TLS 1.0，开启兼容后仍拒绝错误指纹和 NLA 自动降级。xrdp 的能力声明参见[上游实现](https://github.com/neutrinolabs/xrdp/blob/v0.9.24/libxrdp/libxrdp.c#L1145) |
| P6 | [SSH 网关联测](../../core/app/desktop_integration_test.go)验证私网 RDP 和加密 VNC 共享一条 SSH 传输，租约从 2 退到 0。[桌面压力测试](../../desktop/internal/views/ssh/desktop_integration_test.go)对 TigerVNC 和 xrdp 各重连 100 次。四窗格含两路 xrdp、TigerVNC 和 x11vnc，循环切换焦点及显隐，检查四块画面的实际像素，并到当前焦点窗格的 X 服务器核对指针坐标 |

[完整窗口联测](../../desktop/internal/shell/jumpserver_integration_test.go)用 MyGo 离屏驱动操作实际表单和侧栏。通过密码登录、选择托管账户、填写审批理由，检查终端输入在 SSH 资产上产生的随机标记。将两个图形标签拖入终端分屏，在缩放后的桌面上点击 X11 窗口，确认两边都从绿色变为蓝色。切换 RDP 为动态分辨率，校验服务端报告尺寸与窗格像素尺寸一致。保留一张额外的待审批工单再退出。确认三路连接断开，身份和资产标签消失，布局仍保留可重新解析的引用。检查 Core 数据库确认[工单已关闭](../../test/e2e/jumpserver-integration/review.py)。退出后再次打开已保存的站点，勾选保存密码并使用动态验证码重新登录。再次退出后验证从 Vault 读取密码，仍需输入新的动态验证码才能加载授权列表。另在独立测试进程中检查 Core 记录和撤权结果。

2026-12-17，macOS arm64 通过正式 ABI 2 动态库直连 Windows 测试机，逐台验证固定证书、NLA、会话激活和 1280×720 桌面首帧。Windows 11 使用默认设置，Windows 7、Server 2008 和 Server 2012 仅对对应连接开启旧版兼容。测试未操作远端桌面。macOS 和 Linux arm64 客户端均用实际动态库通过了 TLS 1.0–1.3 协商、SNI、取消、指纹拒绝和握手重置测试。四台实机使用错误指纹时均在读取凭据前被拒绝。Windows 客户端仍需原生验收。以下打包记录来自切换 OpenSSL 前的版本。

macOS arm64 上，`mise run dev` 启动了独立数据目录的开发应用。临时签名的 APP、DMG 和 ZIP 已核对。隔离构建另用一次性测试密钥签署更新归档，校验了签名、大小和归档内的三项 RDP 资源。从开发包和只读 DMG 加载的库均通过 TLS 1.3 和 TLS 1.0 xrdp 联测。

Linux arm64 的原生库在容器中编译，随后在 macOS 上执行 `mise run build -- --platform linux/arm64`，逐字节核对了 DEB、RPM 和 tar.gz 中的 IronRDP 库、依赖清单和许可文本。容器内从解包后的 DEB 和 tar.gz 加载了组件。macOS 和 Linux 的 Go 加载器均验证了 X.224、NLA 选择和证书固定。这些结果不覆盖正式发布签名、线上更新、Linux 系统安装及图形会话、Windows 原生安装或真实 Windows 账号登录。

四个解码测试 `FuzzTile`、`FuzzReadFrame`、`FuzzDecode`、`FuzzEnvelope` 覆盖畸形图块、分帧、Unicode 和长度边界。Windows amd64、arm64 的缺库预览包均已生成并核对 PE 架构。macOS 上另用未附带组件的进程确认直连 RDP 在拨号前返回缺库错误，随后在同一进程内成功获取 VNC 首帧。

**8 小时稳定性验收已暂缓。** 两次四窗格长测在约 2 小时 30 分钟和 10 分钟时主动停止。停止测试容器后，测试进程记录了连接断开和清理错误，均不计为通过。8 个临时容器已回收。上述四窗格短测、每种协议 100 次重连和性能采样已独立完成。若后续单独执行长测，在桌面脚本前添加 `BURROW_DESKTOP_DURATION=8h`。

## 桌面网络指标

RDP 和 VNC 底栏复用 SSH 的延迟图标和速率格式。直连时每 5 秒读取一次系统 TCP 往返时延，不发送探测包。空闲时可能保留上次传输的估计值。经网关、JumpServer 或系统无法提供目标延迟时显示「—」。

上下行箭头显示当前会话每秒接收和发送的字节数，约每秒更新一次。套接字计数包含已启用的 TLS 开销，JumpServer 按 Guacamole 消息载荷统计，不包含远端主机的其他网络流量。窄窗格优先隐藏速率。通过 `TestFourDesktopPanes` 检查四个会话的独立读数，通过 `TestDesktopSSHGateway` 验证网关隔离。

## RDP 刷新验证（ABI 3）

2026-12-17 在 macOS arm64 上以 1280 × 720 交叉测试，新旧版每台各连接两轮，预热 7 秒后每隔 1.2 秒切换一次开始菜单，每轮 10 次。Win7 首次连续全宽重绘从 24–25 次显示缓冲提交降为 1 次。Server 2008 完成的轮次从 5 次降为 1 次，新旧版均遇到过重新激活错误。修正后，确认激活期间收到的可识别会话消息与 Fast-Path 数据共用按序回放队列，上限 256 个包、8 MiB。

Win11 与 Server 2012 使用 RDPGFX，每 10 次切换平均接收量分别由 2764 降至 124 KiB、166 降至 71 KiB。未观察到 AVC 流量。合成帧覆盖 VideoToolbox 的 AVC420、AVC444、AVC444v2 和 EndFrame。Windows 客户端的 Media Foundation 仍需实测。网络样本未计 GPU 显示。Win7 变化区达到 90% 最终画面的中位时间由 116 增至 157 毫秒。单独测试 4K 离屏整帧绘制，中位数由 18.44 增至 19.26 毫秒。不能据此推断 CPU 或延迟普遍下降。

Server 2008 在重新激活完成前发送了 SaveSessionInfo 和虚拟通道数据。适配层将两者按顺序交给 ActiveStage，先完成消息回放再检查画面。上述交叉对照在这项兼容修复前完成。传统路径遇到长间隔仍可能分段显示。

Server 2008 R2 实测中，确认登录的消息和虚拟通道数据偶尔早于 Font Map 到达。异常轮次在重新激活后已处理这两条消息，随后 6 秒内没有再收到图形数据。立即重绘和延后重绘都未能稳定恢复。该顺序与卡顿相关，服务端停发原因仍未确定。

### Windows Server 2008 R2 单屏协商

项目锁定的 [IronRDP 连接器](https://github.com/Devolutions/IronRDP/blob/e174c2749df6abe00ff75e0b88e5e8f4a8ce3207/crates/ironrdp-connector/src/connection.rs#L2451-L2470) 在服务器支持扩展客户端数据时声明显示器布局通知能力。[官方客户端](https://github.com/Devolutions/IronRDP/blob/a38cb0a16ffcef2327a8a3168359b574b5b776d3/crates/ironrdp-client/src/rdp.rs#L6953-L6978) 确认登录后立即请求重绘，逐帧写入。FreeRDP [默认关闭这项可选通知](https://github.com/FreeRDP/FreeRDP/blob/c61651914e7b7644c34a34dc423c17f7924f5e5a/libfreerdp/core/settings.c#L1133)，[在等待确认时继续处理其他消息](https://github.com/FreeRDP/FreeRDP/blob/c61651914e7b7644c34a34dc423c17f7924f5e5a/libfreerdp/core/rdp.c#L1934-L2008)。在 Burrow 中分别试验分包重绘和提前应答虚拟通道，都仍能复现卡顿。

单屏连接在 GCC 能力协商时仅去掉 SUPPORT_MONITOR_LAYOUT_PDU，保留动态分辨率通道、RDPGFX、认证和消息回放。显式配置显示器拓扑时跳过此调整。升级连接器时应复核这段适配。

macOS arm64 客户端以 1280 × 720 测试一台 Windows Server 2008 R2。关闭通知后，诊断版连续 12 次收到登录后的图形更新。恢复该标志后，对照组第 2 次再次卡住。正式动态库随后连续通过 12 次，检查任务栏区域颜色变化且客户端已退出等待桌面状态。测试未发送键鼠事件。结果指向该主机的兼容性触发条件，尚不能确定 Windows 内部原因或推算其他服务器的故障率。

直连 RDP 在对端支持重绘时，于激活后 2 秒检查全黑画布。首次收到登录完成通知后重新计时，若 2 秒内未收到新的图形更新，即使旧画面有内容也请求一次重绘。也可以从桌面菜单选择「刷新远程画面」。若登录后 6 秒仍未收到图形更新，提示可继续等待或选择「重新连接」。新画面到达时提示自动消失。已收到桌面后的静止画面不触发提示，不自动重试密码。

## 性能样本

[测量程序](../../desktop/internal/views/ssh/desktop_measure_test.go)使用 P0 release 组件，每组预热 4 次后计 40 次。点击位于容器中的 X11 窗口，以 Go 收到正确变色像素为终点，未包含 GPU 提交、垂直同步或公网延迟。输入测试的内存为同一协议进程依次运行三档分辨率时的累计峰值，未计入 Docker 容器。

| 分辨率 | TigerVNC P50 / P95（毫秒） | xrdp P50 / P95（毫秒） | TigerVNC / xrdp 峰值 RSS（MiB） |
| --- | --- | --- | --- |
| 1920 × 1080 | 15.89 / 19.93 | 42.70 / 47.54 | 69.5 / 73.1 |
| 2560 × 1440 | 15.64 / 19.20 | 42.86 / 49.25 | 98.0 / 115.7 |
| 3840 × 2160 | 15.47 / 20.03 | 44.40 / 50.01 | 161.4 / 210.8 |

表中为最后一轮复测。前一轮同样的三档点击回显中位数为 TigerVNC 15.55–16.49 毫秒、xrdp 43.11–46.45 毫秒。仅按 RGBA 画面计算，三档整帧分别为 7.91、14.06、31.64 MiB。当时的 P0 显示层交替复用两块缓冲并向 MyGo 提交整张位图。ABI 3 版本已改用 512 × 512 分块，真实 GPU 传输量仍需前台测量。

离屏基线为 1180 × 780 逻辑点、2 倍缩放。每次 SSH 增加一行不同的文本，桌面提交一次 128 × 128 或全屏变化。下表包含软件绘制，CPU 按单核 100% 计。该负载用于同机比较，无法据此判断原生窗口上屏帧率。

| 输入 | 小区域 P50（毫秒） | 整帧 P50 / P95（毫秒） | CPU（整帧） | 峰值 RSS（MiB） |
| --- | --- | --- | --- | --- |
| SSH 文本 | — | 16.97 / 17.70 | 260.8% | 135.8 |
| 1080p | 16.01 | 16.27 / 16.57 | 554.3% | 125.2 |
| 1440p | 16.06 | 16.70 / 17.03 | 541.3% | 146.7 |
| 4K | 16.26 | 17.90 / 18.24 | 514.9% | 204.8 |
