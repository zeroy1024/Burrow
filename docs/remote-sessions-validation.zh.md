# 远程会话配置与验收

[English](remote-sessions-validation.md) · [简体中文](remote-sessions-validation.zh.md)

直连 RDP、VNC、SSH 和 JumpServer 共用远程会话工作区。直连 RDP、直连 VNC 与 JumpServer 需要分别在「设置 → [插件](plugins.zh.md)」安装。通过 JumpServer 连接 RDP 或 VNC 时由 Lion 处理图形协议，无需安装对应的直连插件。设计和各阶段目标见[架构与实施计划](remote-sessions.zh.md)。

## 开发和打包

准备[源码构建工具链](mesh-gateways.zh.md#从源码构建)，在仓库根目录运行以下命令。

```sh
mise run dev:plugins
mise run plugins:dev -- --only rdp vnc jumpserver
```

[原生运行库构建脚本](../tools/build/native.py)将原生库暂存到 `resources/<系统>-<架构>/`。[IronRDP 构建脚本](../tools/build/rdp.py)按 [Cargo.lock](../native/rdp/Cargo.lock) 编译当前目标，在 `.cache/rdp/` 缓存依赖和编译产物，向 `resources/<系统>-<架构>/` 写入动态库、`rdp-dependencies.json` 和 `rdp-licenses.txt`。源码、锁文件、构建脚本和三项输出的摘要均匹配时，直接复用已校验的组件。修改 Rust 后可运行 `python3 -B tools/build/native.py --rdp-only` 刷新资源。

[OpenSSL 构建脚本](../native/rdp/openssl.py)校验 OpenSSL 4.1.1 源码包 SHA-256，在 `.cache/rdp/openssl` 下为目标平台编译静态库。需要 Perl 和 make（Windows 使用原生 Perl 和 MSVC nmake）。安装包无需额外的 OpenSSL 动态库。升级时同步更新版本、源码摘要和 [许可文件](../desktop/licenses/openssl.txt)。

打包其他操作系统时，先在目标系统用相同源码构建对应架构的原生组件。Windows 发布流程把两个目标目录交给 Linux 打包，检查 DLL 架构、源码和文件摘要。安装包用户无需安装 Rust。直接执行 `go run .` 不会准备或复制原生库，请用 `mise run dev:plugins` 测试直连 RDP。两种启动方式共用 Burrow Dev 数据。

## 可选的隔离预览

需要全新测试数据时，可在 macOS 上运行以下命令。预览版复用同一份正式 RDP 运行库。

```sh
python3 -B test/remote_p0/preview.py
```

[构建脚本](../test/remote_p0/preview.py)在 `.cache/remote-p0/preview-*/` 输出应用和对应数据目录。打开最后一行列出的 `Burrow Remote P0.app`。每次构建使用独立的目录、预览专用标识 `dev.burrow.remote-p0` 和本地临时签名，不注册更新源。应用内包含本次预览的绝对数据路径，仅供本机验证。请用测试数据，清理缓存会一并清掉预览数据。

在 Windows 原生 Rust 与 Go 工具链就绪时，同一个脚本提供生成本机预览版的路径，将数据放到可执行文件旁的 `preview-data`。该原生路径尚未在 Windows 上运行。仅检查跨平台打包时使用 `python3 -B test/remote_p0/preview.py --check-windows`。该命令构建 amd64 和 arm64 的 MyGo 程序，检查 EXE 和 Ghostty DLL 的 PE 架构，并确认包内未带 RDP DLL。它跳过安装器，也不会构建缺失的组网库。

| 连接 | 如何建立 | 注意事项 |
| --- | --- | --- |
| 本地 SSH | 选择本地连接，新建 SSH 或打开已有主机 | 默认 22，保留原有终端、监控、文件和转发 |
| 本地 VNC | 新建远程会话或快速连接，选 VNC，填写主机和 TCP 端口 | 默认 5900。传统 VNC 密码最多 8 字节，画面未加密，宜通过可信隧道。无认证要显式选择。VeNCrypt 可选 X509Vnc 或带用户名的 X509Plain |
| 本地 RDP | 新建 RDP 或通过快速连接选择 RDP，填写主机、用户、密码和可选的域 | 默认 3389、NLA。用户可用 `DOMAIN\user`。仅为明确支持 TLS 登录的环境手动选择「仅 TLS」。不自动降级或重试密码 |
| JumpServer | 添加资产来源，通过账号密码登录后选组织、资产、协议和托管账户 | 仅需客户端能访问 Core 和连接节点。SSH 走 Koko，图形会话走 Lion，客户端不直拨资产 |

- 新建时切换协议会清除不兼容的凭据。手填端口保留，默认端口随协议改变。已有桌面配置要更换协议时新建连接。连接测试会发起真实登录，然后断开。
- 直连 RDP 使用内置 OpenSSL，默认仅允许 TLS 1.2 和 1.3。测试连接和正式连接遇到不支持的 TLS 版本或签名时均弹窗提示。点击「前往设置」定位到「高级 → 旧版 TLS」，包围标签、开关和说明文字的主题色圆角边框闪烁两次，不自动开启。减少动态效果时短暂显示静态描边。若服务器收到 ClientHello 后立即重置连接，先检查网络和服务器策略，不能仅凭重置判定版本不兼容。
- 「旧版 TLS」按主机配置，新建和复制时默认关闭。开启后仍优先协商较新版本，允许 TLS 1.0、1.1 和旧握手签名（包括 TLS 1.2 的 RSA-SHA1），降低 TLS 1.0 CBC 记录保护。保留 NLA 和证书校验，不自动重试密码。[旧协议已弃用](https://www.rfc-editor.org/rfc/rfc8996.html)，建议优先升级服务器。
- RDP 和加密 VNC 在提交密码前验证 TLS。默认用系统证书链和主机名。对于未受信任的证书，先通过独立渠道核对指纹。已保存的主机可选择「仅本次信任」或「信任并保存」。后者立即固定该主机的指纹。测试连接时，指纹只填入当前表单，保存主机后才生效。快速连接只能单次信任。可在高级选项查看、清除或修改叶证书 SHA-256，格式为 64 位十六进制或按字节用冒号分隔。过期、尚未生效或与固定指纹不符会终止连接。见[校验实现](../core/internal/infra/desktoptls/)和 [Go TLS](https://pkg.go.dev/crypto/tls)。
- 直连 RDP 的 [Go 适配层](../core/internal/infra/rdp/)在拨号前校验组件及 ABI 3。只从已校验的插件版本目录加载 `burrow_rdp.dylib`、`burrow_rdp.dll` 或 `burrow_rdp.so`。组件缺失时其余会话仍可用。[Rust 适配层](../native/rdp/)默认导出五个正式接口（ABI 3），只有独立探针启用 `probe` 特性。

## 显示和输入

拖动标签或窗格可混合分屏，最多四个窗格。聚焦桌面后，标题栏右上角的菜单可以切换显示方式、全屏及发送 Ctrl + Alt + Delete。适应窗格保持纵横比。原始像素模式下按住 ⌘ 或 Win 拖动画面。选择随窗格调整分辨率后，拖动结束约 300 毫秒才发送尺寸请求。远端不接受时保留本地缩放。固定分辨率在本地配置中选择。仅查看模式禁用输入、远端粘贴和动态尺寸请求。

RDP 默认优先发送本地输入法提交的文字。勾选「物理键盘」或服务端未声明 Unicode 输入能力时，按物理键位发送扫描码，使用远端布局和输入法。切换焦点释放按住的键和鼠标。关闭 RDP 窗格断开网络连接，不发送 Windows 注销请求。

文本剪贴板默认关闭。本地配置可指定远程到本地、本地到远程或双向。受管会话还需在当前窗格启用剪贴板，方向和长度受服务端限制。通过菜单手动传送文本，单次上限为 1 MiB。只改写远程剪贴板时，仍需在远端应用内执行粘贴。传统 RFB 使用 Latin-1，支持[扩展剪贴板](https://github.com/rfbproto/rfbproto/blob/master/rfbproto.rst#extended-clipboard-pseudo-encoding)的对端可传 UTF-8 文本。RDP 使用 [CLIPRDR](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-rdpeclip/9e97ce45-0597-43dd-b116-9f62a5b34d54) 文本格式。不转发文件、磁盘、音频和设备。

## 配置 JumpServer

以 [JumpServer 5.2.1 CE](https://github.com/jumpserver/jumpserver/releases/tag/v5.2.1) 为验证样本。在远程会话侧栏选择「+ → 添加 JumpServer」，填写 HTTPS 站点根地址（含部署前缀）。名称留空时使用站点主机名。

填写账号密码后点「保存并登录」，无需配置回调。按服务端要求完成动态验证码、短信或邮件验证和登录审批。「保存密码」默认关闭。勾选后密码加密存入 Burrow 的 Vault，下一次点击「登录」时直接读取，仍需完成服务端要求的验证。编辑时密码留空保留原密码，切换用户名需重新输入密码或取消保存。取消勾选并保存、删除站点或在凭据设置中清除全部会话密码，都会移除对应密码。

旧版 OAuth 来源只保留配置，不会自动登录、读取令牌或续期。选择该站点后点「编辑 JumpServer」，填写用户名并保存，再使用密码登录。保存修改或移除站点会清除本地旧授权。服务端授权如需撤销，请在 JumpServer 上处理。

「高级」中可指定网关和连接节点。网关用于 HTTP 和 WSS。仅填写管理员指定的 HTTPS 节点，该节点会收到用于换取连接票据的访问令牌。密码和登录 Cookie 仅发给原站点。

登录限时四分钟。登录后可按组织、节点、收藏或最近访问筛选资产，双击资产选择协议和托管账户。退出、编辑或移除站点时，Burrow 取消待审批操作、断开受管会话并清除本地登录态，保留离线窗格。验证码和密码登录的令牌仅留在内存。退出不会删除已选保存的密码。切换站点地址需新建来源。分屏和重连都会重新检查身份、组织、资产、协议、账户和授权。未实现动态输入账户、人脸核验、托管文件传输或堡垒机管理。管理员暂停与授权过期会阻止新输入，已排队操作失效。权限事件参考 [Koko 授权字段](https://github.com/jumpserver-dev/sdk-go/blob/66a99154ed18/model/permission.go)。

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

### 本机结果

以下为拆分插件前的历史验收。插件版打包、进程边界和短测结果见[插件验证记录](plugins.zh.md)。

2026-12-17，macOS arm64，Go 1.27.4。以下均使用临时会话或离屏界面。各阶段的发布条件仍按[设计文档](remote-sessions.zh.md)判定。

四层后台门禁通过 799 项，其中核心 448、MyGo 300、协议 50、终端联测 1。按需启动的桌面套件和 JumpServer 套件另计。仓库完整检查、Go 竞态、英文环境、带全部远程测试标签的 `go vet` 及 Windows amd64/arm64、Linux amd64 交叉构建通过。未安装 Gitleaks，本地检查跳过该项可选扫描。

| 路径 | 验证到的行为 |
| --- | --- |
| P0、P1 | 四项[早期探针](../test/remote_p0/README.zh.md)连续 30 轮。离屏覆盖分屏、缩放、焦点、协议切换、只读、取消、失焦释放和迟到事件。真实 SSH 终端输入和 RDP/VNC 同屏，另有一个未登录的受管占位。重启后恢复 V3，另测写入失败回滚 |
| P2、P5 | [Core 与 Koko 5.2.1 CE](../test/e2e/jumpserver-integration/compose.yml)验证了密码登录、登录 OTP、组织与授权目录、节点、收藏、资产审批拒绝/取消/通过和资产 OTP。实际 Koko SSH 收发，Lion RDP/VNC 变色、指针、按键、双向文本剪贴板。三条路径均验证管理员锁定、恢复、强制终止和撤权后阻止重连。[服务端校验](../test/e2e/jumpserver-integration/audit.py)读取 SSH 命令与压缩录像标记，并检查图形录像分片中的 `size` 和 `sync` |
| P3 | [TigerVNC 和 x11vnc](../core/internal/infra/vnc/integration_test.go)覆盖 Raw、Hextile、ZRLE、Tight 和自动选择，校验首帧、增量、颜色、鼠标和键盘。TigerVNC 另测 VeNCrypt 两种 X509 方式与 UTF-8 剪贴板，x11vnc 使用传统剪贴板。另有 [guacd 代理联测](../core/internal/infra/lion/) |
| P4 | [独立的 CredSSP 测试](../native/rdp/src/desktop.rs)与内存服务端完成 HYBRID 和 HYBRID_EX 交互，拒绝错误公钥或密码。[xrdp 联测](../core/internal/infra/rdp/integration_test.go)在 TLS 1.3 和仅支持 TLS 1.0 的环境验证证书、首帧、键鼠、动态尺寸和中文剪贴板。默认拒绝 TLS 1.0，开启兼容后仍拒绝错误指纹和 NLA 自动降级。xrdp 的能力声明参见[上游实现](https://github.com/neutrinolabs/xrdp/blob/v0.9.24/libxrdp/libxrdp.c#L1145) |
| P6 | [SSH 网关联测](../core/app/desktop_integration_test.go)验证私网 RDP 和加密 VNC 共享一条 SSH 传输，租约从 2 退到 0。[桌面压力测试](../desktop/internal/views/ssh/desktop_integration_test.go)对 TigerVNC 和 xrdp 各重连 100 次。四窗格含两路 xrdp、TigerVNC 和 x11vnc，循环切换焦点及显隐，检查四块画面的实际像素，并到当前焦点窗格的 X 服务器核对指针坐标 |

[完整窗口联测](../desktop/internal/shell/jumpserver_integration_test.go)用 MyGo 离屏驱动操作实际表单和侧栏。通过密码登录、选择托管账户、填写审批理由，检查终端输入在 SSH 资产上产生的随机标记。将两个图形标签拖入终端分屏，在缩放后的桌面上点击 X11 窗口，确认两边都从绿色变为蓝色。切换 RDP 为动态分辨率，校验服务端报告尺寸与窗格像素尺寸一致。保留一张额外的待审批工单再退出。确认三路连接断开，身份和资产标签消失，布局仍保留可重新解析的引用。检查 Core 数据库确认[工单已关闭](../test/e2e/jumpserver-integration/review.py)。退出后再次打开已保存的站点，勾选保存密码并使用动态验证码重新登录。再次退出后验证从 Vault 读取密码，仍需输入新的动态验证码才能加载授权列表。另在独立测试进程中检查 Core 记录和撤权结果。

2026-12-17，macOS arm64 通过正式 ABI 2 动态库直连 Windows 测试机，逐台验证固定证书、NLA、会话激活和 1280×720 桌面首帧。Windows 11 使用默认设置，Windows 7、Server 2008 和 Server 2012 仅对对应连接开启旧版兼容。测试未操作远端桌面。macOS 和 Linux arm64 客户端均用实际动态库通过了 TLS 1.0–1.3 协商、SNI、取消、指纹拒绝和握手重置测试。四台实机使用错误指纹时均在读取凭据前被拒绝。Windows 客户端仍需原生验收。以下打包记录来自切换 OpenSSL 前的版本。

macOS arm64 上，`mise run dev` 启动了独立数据目录的开发应用。临时签名的 APP、DMG 和 ZIP 已核对。隔离构建另用一次性测试密钥签署更新归档，校验了签名、大小和归档内的三项 RDP 资源。从开发包和只读 DMG 加载的库均通过 TLS 1.3 和 TLS 1.0 xrdp 联测。

Linux arm64 的原生库在容器中编译，随后在 macOS 上执行 `mise run build -- --platform linux/arm64`，逐字节核对了 DEB、RPM 和 tar.gz 中的 IronRDP 库、依赖清单和许可文本。容器内从解包后的 DEB 和 tar.gz 加载了组件。macOS 和 Linux 的 Go 加载器均验证了 X.224、NLA 选择和证书固定。这些结果不覆盖正式发布签名、线上更新、Linux 系统安装及图形会话、Windows 原生安装或真实 Windows 账号登录。

四个解码测试 `FuzzTile`、`FuzzReadFrame`、`FuzzDecode`、`FuzzEnvelope` 覆盖畸形图块、分帧、Unicode 和长度边界。Windows amd64、arm64 的缺库预览包均已生成并核对 PE 架构。macOS 上另用未附带组件的进程确认直连 RDP 在拨号前返回缺库错误，随后在同一进程内成功获取 VNC 首帧。

**8 小时稳定性验收已暂缓。** 两次四窗格长测在约 2 小时 30 分钟和 10 分钟时主动停止。停止测试容器后，测试进程记录了连接断开和清理错误，均不计为通过。8 个临时容器已回收。上述四窗格短测、每种协议 100 次重连和性能采样已独立完成。若后续单独执行长测，在桌面脚本前添加 `BURROW_DESKTOP_DURATION=8h`。

### 桌面网络指标

RDP 和 VNC 底栏复用 SSH 的延迟图标和速率格式。直连时每 5 秒读取一次系统 TCP 往返时延，不发送探测包。空闲时可能保留上次传输的估计值。经网关、JumpServer 或系统无法提供目标延迟时显示「—」。

上下行箭头显示当前会话每秒接收和发送的字节数，约每秒更新一次。套接字计数包含已启用的 TLS 开销，JumpServer 按 Guacamole 消息载荷统计，不包含远端主机的其他网络流量。窄窗格优先隐藏速率。通过 `TestFourDesktopPanes` 检查四个会话的独立读数，通过 `TestDesktopSSHGateway` 验证网关隔离。

### RDP 刷新验证（ABI 3）

2026-12-17 在 macOS arm64 上以 1280 × 720 交叉测试，新旧版每台各连接两轮，预热 7 秒后每隔 1.2 秒切换一次开始菜单，每轮 10 次。Win7 首次连续全宽重绘从 24–25 次显示缓冲提交降为 1 次。Server 2008 完成的轮次从 5 次降为 1 次，新旧版均遇到过重新激活错误。修正后，确认激活期间收到的可识别会话消息与 Fast-Path 数据共用按序回放队列，上限 256 个包、8 MiB。

Win11 与 Server 2012 使用 RDPGFX，每 10 次切换平均接收量分别由 2764 降至 124 KiB、166 降至 71 KiB。未观察到 AVC 流量。合成帧覆盖 VideoToolbox 的 AVC420、AVC444、AVC444v2 和 EndFrame。Windows 客户端的 Media Foundation 仍需实测。网络样本未计 GPU 显示。Win7 变化区达到 90% 最终画面的中位时间由 116 增至 157 毫秒。单独测试 4K 离屏整帧绘制，中位数由 18.44 增至 19.26 毫秒。不能据此推断 CPU 或延迟普遍下降。

Server 2008 在重新激活完成前发送了 SaveSessionInfo 和虚拟通道数据。适配层将两者按顺序交给 ActiveStage，先完成消息回放再检查画面。上述交叉对照在这项兼容修复前完成。传统路径遇到长间隔仍可能分段显示。

Server 2008 R2 实测中，确认登录的消息和虚拟通道数据偶尔早于 Font Map 到达。异常轮次在重新激活后已处理这两条消息，随后 6 秒内没有再收到图形数据。立即重绘和延后重绘都未能稳定恢复。该顺序与卡顿相关，服务端停发原因仍未确定。

#### Windows Server 2008 R2 单屏协商

项目锁定的 [IronRDP 连接器](https://github.com/Devolutions/IronRDP/blob/e174c2749df6abe00ff75e0b88e5e8f4a8ce3207/crates/ironrdp-connector/src/connection.rs#L2451-L2470) 在服务器支持扩展客户端数据时声明显示器布局通知能力。[官方客户端](https://github.com/Devolutions/IronRDP/blob/a38cb0a16ffcef2327a8a3168359b574b5b776d3/crates/ironrdp-client/src/rdp.rs#L6953-L6978) 确认登录后立即请求重绘，逐帧写入。FreeRDP [默认关闭这项可选通知](https://github.com/FreeRDP/FreeRDP/blob/c61651914e7b7644c34a34dc423c17f7924f5e5a/libfreerdp/core/settings.c#L1133)，[在等待确认时继续处理其他消息](https://github.com/FreeRDP/FreeRDP/blob/c61651914e7b7644c34a34dc423c17f7924f5e5a/libfreerdp/core/rdp.c#L1934-L2008)。在 Burrow 中分别试验分包重绘和提前应答虚拟通道，都仍能复现卡顿。

单屏连接在 GCC 能力协商时仅去掉 SUPPORT_MONITOR_LAYOUT_PDU，保留动态分辨率通道、RDPGFX、认证和消息回放。显式配置显示器拓扑时跳过此调整。升级连接器时应复核这段适配。

macOS arm64 客户端以 1280 × 720 测试一台 Windows Server 2008 R2。关闭通知后，诊断版连续 12 次收到登录后的图形更新。恢复该标志后，对照组第 2 次再次卡住。正式动态库随后连续通过 12 次，检查任务栏区域颜色变化且客户端已退出等待桌面状态。测试未发送键鼠事件。结果指向该主机的兼容性触发条件，尚不能确定 Windows 内部原因或推算其他服务器的故障率。

直连 RDP 在对端支持重绘时，于激活后 2 秒检查全黑画布。首次收到登录完成通知后重新计时，若 2 秒内未收到新的图形更新，即使旧画面有内容也请求一次重绘。也可以从桌面菜单选择「刷新远程画面」。若登录后 6 秒仍未收到图形更新，提示可继续等待或选择「重新连接」。新画面到达时提示自动消失。已收到桌面后的静止画面不触发提示，不自动重试密码。

### 性能样本

[测量程序](../desktop/internal/views/ssh/desktop_measure_test.go)使用 P0 release 组件，每组预热 4 次后计 40 次。点击位于容器中的 X11 窗口，以 Go 收到正确变色像素为终点，未包含 GPU 提交、垂直同步或公网延迟。输入测试的内存为同一协议进程依次运行三档分辨率时的累计峰值，未计入 Docker 容器。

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

### 发布前仍需实机确认

- Windows 11 和 Windows Server 的 [CredSSP](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-cssp/385a7489-d46b-464c-b224-f7340e308a5c) 登录、域策略、中文输入法、动态分辨率和断开重连。Kerberos、RD Gateway、UDP 及多屏不在当前实现内。
- macOS 屏幕共享实机。当前按标准 VNC 协商，不覆盖 Apple 专有身份验证。验证真实窗口的跨屏缩放、全屏、输入法候选框、GPU 上传和前后台功耗。
- 企业站点的外部 MFA、独立节点与网关可达性。容器测试未调用短信或邮件服务，未逐帧播放录像。
- 各平台发布签名、安装及升级回退。Windows amd64 和 arm64 还需用对应的安装包实测原生 DLL。Go 交叉构建无法覆盖原生组件。
