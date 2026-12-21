# 远程会话架构与实施计划

[English](remote-sessions.md) · [简体中文](remote-sessions.zh.md)

设计基线为 Go / MyGo 主线 `fb36f59`。下文保留各阶段的验收标准。工作区已接入本地 RDP、VNC 和 JumpServer SSH/RDP/VNC。本地 IronRDP、VNC 与 JumpServer 现为独立的[按需插件](plugins.zh.md)。使用方法、已验证范围和剩余发布条件见[远程会话配置与验收](remote-sessions-validation.zh.md)。

## 目标与边界

把 SSH 工作区扩展为远程会话工作区。保留标签拖动、四窗格分屏、焦点、最大化、现有 SSH 连接复用、监控和文件工作流。第一批来源为本地和 JumpServer，目标协议限 SSH、RDP、VNC。一个标签允许混合不同来源和协议。文件、网关、MCP、设置仍是独立入口。

首版不做堡垒机管理、数据库、Kubernetes、Web 应用、录制回放、设备重定向、桌面 AI 操作或通用插件系统。PVE 控制台仅作为以后验证抽象是否合适的例子。现有 SSH 和文件 MCP 授权不扩展到受管资产或桌面。

## 连接选择

资产来源决定能看到什么和怎样取得授权。目标协议表达用户想访问的服务。连接器负责实际的线上协议。网络路径只解决如何到达入口。展示层只消费终端流或桌面帧。

| 来源 | 目标 | 连接器和入口 | 展示 |
| --- | --- | --- | --- |
| 本地 | SSH | 现有 SSH，经 TCP | Ghostty VT |
| 本地 | RDP | IronRDP 插件，经 TCP 和 TLS | Desktop Surface |
| 本地 | VNC | Go RFB，经 TCP 或 TLS | Desktop Surface |
| JumpServer | SSH | Koko，经 WSS | Ghostty VT |
| JumpServer | RDP、VNC | Lion 扩展和 Guacamole，经 WSS | Desktop Surface |
| PVE（后续） | 控制台 | 票据和 WebSocket 上的 RFB，待验证 | Desktop Surface |

例如从企业 JumpServer 打开 Windows 时，用户选择 RDP，Burrow 只连接获准的 Core 和 Lion 入口。客户端不直拨资产的 3389，也不依赖本机 IronRDP。直连同一台 Windows 时则走本地配置和 IronRDP。JumpServer 可以经 WireGuard 访问，它本身不加入网关链。

```mermaid
flowchart TD
    UI[资产侧栏与远程工作区] --> App[Go App 解析引用、协调授权、打开会话]
    App --> Catalog[本地 Catalog]
    App --> JMS[JumpServer 服务]
    App --> Conn[连接与网关池]
    App --> RD[桌面会话服务]
    Conn --> SSH[SSH / PTY]
    JMS --> API[Core HTTP]
    JMS --> Koko[Koko WebSocket]
    JMS --> Lion[Lion / Guacamole]
    RD --> Native[IronRDP / RFB]
    SSH --> VT[终端流]
    Koko --> VT
    Native --> Frame[桌面帧]
    Lion --> Frame
    VT --> UI
    Frame --> UI
```

图中箭头表示调用或数据流。网关拨号能力由 App 注入。Go 包依赖继续遵循[核心](../core/arch_test.go)与[桌面](../desktop/arch_test.go)架构测试，L2 服务之间没有直接导入。

## 模块和契约

| 层 | 责任与建议位置 |
| --- | --- |
| L0 Domain | `asset` 存来源和引用，`remote` 存状态、能力、输入与显示值，`profile` 扩展本地配置，`workspace` 保留泛型布局树 |
| L1 Infra | 现有 sshclient 加上 rdp、vnc、jumpserver、koko、guacamole、lion。分别负责字节编解码、外部 API 和原生库调用。Guacamole 核心不认识 JMS 业务事件 |
| L2 Service | catalog 维护本地主机，conn 持有网关与 SSH 池，jumpserver 管理身份、组织和授权，remotedesktop 持有桌面运行时及画面资源 |
| L3 App | 聚合目录，解析目标，申请网络租约，驱动登录及审批，注册运行中会话，管理取消和恢复。只向 UI 返回领域值和应用句柄 |
| L4 Desktop | 从 views/ssh 逐步抽出工作区、终端和桌面视图。登录及审批属于来源交互，文件页保持原语义 |

新包按实际需要加入分层表。P1 先在原目录解耦，避免一次性移动 SSH 文件。首个实现用显式分支选择连接器，待出现重复需求再抽接口。

### 资产及打开请求

- 本地沿用 profile ID、临时 Endpoint 和已有凭据引用。保留空协议值表示 SSH。RDP/VNC 各自有显示、认证、按键及剪贴板配置，校验互斥。同步检查 [默认值](../core/domain/profile/endpoint.go)、[表单](../core/app/sites.go)、[目录校验](../core/internal/service/catalog/service.go)、导入导出和 MCP 白名单。
- 受管引用为来源 ID、身份 ID、组织 ID、资产 ID、目标协议和选定的托管账户 ID。名称仅用于展示。来源保存站点、用户名、连接节点和网关。可选密码单独加密存入 Vault。密码登录的令牌仅留在内存。
- 统一读操作为分页列节点、按组织搜索资产、解析资产详情。写操作仍属于本地 Catalog。缓存按来源、身份和组织隔离，登出清空。切换身份时取消旧查询，拒绝迟到结果。收藏从 Core 读取，最近访问仅限本次登录，打开前重新解析。
- Open 请求只描述目标、账户选择、初始终端或桌面尺寸和用户偏好。App 验证组合，生成一次性连接计划。UI 不接触网关密码、临时票据、原生指针或带凭据的地址。

### 运行时契约

| 对象 | 约定 |
| --- | --- |
| Pane | 跨重连保持 PaneID，绑定一个当前 SessionID。移动或最大化窗格不重连 |
| Session | 每次尝试生成本地 ID，另存可选服务端 ID。拥有 Context、状态、权限快照、终端或桌面句柄、幂等 Close |
| Terminal | 沿用 [app.ShellStream](../core/app/terminal.go) 的 Read、Write、Resize、Size、Wait、Close。终端尺寸为列和行，Koko 控制消息不写入 VT |
| Desktop | 输入事件、显示请求、剪贴板、获取最新帧及释放帧。坐标为远端像素，解码端合并变化区域，UI 通过 `Display.Present` 替换 RGBA 前缓冲。下次替换前，像素内容保持不变 |
| Control | 可靠传递状态、暂停、终止、权限和错误，和可合并的画面通知分开。新策略先在会话内生效，再通知 UI |

### 生命周期与复用

1. 解析目标并冻结本次路由。需要时先登录、选择账户、完成 MFA 和审批。直连协议在建立传输后完成目标认证。
2. 由 App 使用 [AcquireGatewayDialer](../core/internal/service/conn/gateway.go#L508) 获取拨号函数与 release。网关不可达时停止，禁止回退直连。HTTP、WebSocket 和独立 TCP 都要能取消。API 池按站点、身份、路由及信任配置隔离。
3. 直连 SSH 保留 TerminalGroup。分屏各开 Shell，重连继续按原规则选择是否复用。RDP、VNC 每窗格独立。每个受管窗格独立申请授权和 WebSocket。仅共享符合条件的底层网关和 API 连接。
4. 等待连接时可取消。活动会话允许暂停和恢复。断开、拒绝、过期和失败保留可读原因。迟到回调按 PaneID 与 SessionID 双重校验。旧尝试即使无法再投递也须自行释放资源。
5. 关闭时禁止输入，取消审批和网络操作，限时正常断开，再关闭底层连接解除阻塞，等待任务退出和帧归还，释放原生对象、授权及网关。关闭 RDP 默认断开，不注销 Windows 用户。扩展 CloseInteractiveSessions 覆盖独立句柄，避免只清理 SSH 池。

## JumpServer

以 [Luna 26afc7c](https://github.com/jumpserver/luna/tree/26afc7c96535a826ee75ed4f21d3b4d75466236f) 为行为参考。接口随版本变化，适配前记录目标 Core 版本和站点能力。

1. 通过 HTTPS 向 Core 的 `/api/v1/authentication/auth/` 提交账号密码。仅在本次验证期间使用独立 Cookie，处理 MFA 和登录审批，校验令牌有效期及身份后加载组织。密码登录令牌仅驻留内存。正常构建禁用 OAuth 的注册、授权、回调、恢复和续期。旧站点须显式编辑为密码登录。
2. 核对身份和组织，分页读取授权资产、账户和连接方式。按 [令牌检查](https://github.com/jumpserver/luna/blob/26afc7c96535a826ee75ed4f21d3b4d75466236f/ui/composables/useConnectTokenExchange.ts) 处理审批、取消和失效。未激活不得开会话。重连重新授权，失败不自动重放登录。
3. 按 [入口解析](https://github.com/jumpserver/luna/blob/26afc7c96535a826ee75ed4f21d3b4d75466236f/packages/connectors-core/src/useConnectorEndpoint.ts) 处理站点及不同连接节点。每个入口独立验证 TLS。只向已确认的目标传递相应票据，跨站跳转不得带出身份，日志去除查询串及认证头。
4. [Koko](https://github.com/jumpserver/luna/blob/26afc7c96535a826ee75ed4f21d3b4d75466236f/ui/koko/composables/terminal/useTerminalSocket.ts) 分离控制帧和终端数据，处理初始化、尺寸、心跳、二进制输出及关闭。不隐式启动监控、SFTP 或端口转发。
5. [Lion](https://github.com/jumpserver/luna/blob/26afc7c96535a826ee75ed4f21d3b4d75466236f/ui/lion/hooks/useGuacamoleClient.ts) 分开处理 jms_event 与 [Guacamole 指令](https://guacamole.apache.org/doc/gug/guacamole-protocol.html)。逐步覆盖图层、区域复制、图像流、鼠标、输入、剪贴板、同步确认。后台仍需处理协议同步及策略变化。
6. 有效权限取协议能力、服务端授权、本地偏好和会话状态的交集。受管剪贴板默认禁用，复制和粘贴独立检查方向、长度及焦点。暂停或过期后丢弃排队输入，恢复时重新检查策略。强制终止及时退出。审计、录像和审批须在真实服务端核对。

## 原生桌面与性能

- [IronRDP](https://github.com/Devolutions/IronRDP) 的 [原生适配层](../native/rdp/)使用 Rust cdylib、窄 C ABI、purego。Go 管网络、证书信任和取消。静态链接的 [OpenSSL](../native/rdp/src/transport.c) 通过内存 BIO 处理直连 RDP 的 TLS。Rust 管协商、CredSSP、解码和通道。保留协议切换时未消费字节，绑定经过验证的目标公钥。默认 NLA，不降级，不重复提交错误密码。先验证 NTLMv2，Kerberos 和 RD Gateway 后续评估。若关键兼容性不达标再评估 FreeRDP。
- [VNC](https://www.rfc-editor.org/rfc/rfc6143.html) 采用 Go RFB。实现 3.3/3.7/3.8、Raw、CopyRect、Hextile、ZRLE、Tight、指针和尺寸通知。VeNCrypt 支持 X509Vnc 和 X509Plain。传统 VNC 认证缺少传输保密性，优先走安全隧道，无认证需明确允许。Mac 屏幕共享单独验收。
- 网络线程按序解码增量更新，限制尺寸、图层和解压内存。持久帧缓冲合并变化区域，仅合并显示提交。主线程用 MyGo Bitmap.Update 更新与变化区域相交的 512 × 512 分块，下一次替换前保留像素。指针独立更新。单份 4K RGBA 约 31.6 MiB，四窗格三份缓存约 380 MiB，另计 GPU 和解码器。
- 拖动期间本地缩放，稳定约 300 ms 后按能力请求新尺寸，拒绝时保持等比显示。支持适应、原始像素、固定分辨率。按实际显示区域换算 Retina 和黑边坐标。区分本地输入法提交与远程扫描码。失焦释放按键，保留本地退出捕获方式。
- 直连 RDP 使用 ABI 3。IronRDP 在 EndFrame 合成 RDPGFX 画面。macOS 使用 VideoToolbox，Windows 使用 Media Foundation，解码器就绪后才声明支持 AVC420 和 AVC444。Linux 使用非 AVC 编码。传统路径保留无损位图和绘图指令。有帧标记时等待结束，最长 150 毫秒。无标记时等待 2–10 毫秒合并突发更新，总计最多 35 毫秒。从顶部连续向下的全宽条带允许间隔 80 毫秒，总计最多 400 毫秒，到达底部后仅等 2 毫秒。更慢的更新仍可能分段显示。调整分辨率或断开连接时取消待提交画面。
- 前台按更新耗时和窗口节奏调整，上限 120 Hz，非焦点上限 15 Hz，后台停止纹理上传，静止时不主动刷新。恢复显示最新完整画面。记录帧耗时、CPU、峰值内存、上传字节及输入延迟，和相同设备上的 SSH 基线比较。

## 存储迁移

沿用 Store 和 Vault。密码保存由用户选择。受管目录默认内存缓存，令牌、审批上下文、远端密码及画面不进入快照或日志。

[工作区 V2](../core/domain/workspace/workspace.go) 升至 V3，读取旧版时保留原 Section 数值、标签顺序、焦点、分屏比例、最大化和 SSH 连接组。写入前先完整校验并原子提交，失败保留 V2。普通 SSH 工作区继续写 V2。写入 V3 替换 V2 时，在同一事务中保留旧布局和端点，详见[存储实现](../core/internal/infra/store/catalog.go)。旧程序无法读取 V3，降级前需保留完整数据备份。同步调整 [端点去重](../core/app/persist_codec.go) 和两处快照生产者，禁止混用引用。

- 本地叶子继续使用 profileId、endpointRef，只有原有 SSH 语义允许连接组。已有文件页和传输快照保持独立。
- 受管叶子仅保存来源、身份、组织、资产、协议和已选账户引用，不编码空 Endpoint，不允许 SSH 连接组。
- 旧 SSH 恢复行为不变。新桌面和受管会话默认只恢复布局。重新连接时重新认证和授权。资产消失或无权访问保留占位，不能转为直连。

## 实施与验收

| 阶段 | 交付 | 通过条件 |
| --- | --- | --- |
| P0 | 四条隔离原型 | 见 [验证记录](../test/remote_p0/README.zh.md)。本地契约、实际库和真实环境分别报告 |
| P1 | 工作区解除 SSH 绑定 | 现有 SSH、监控、转发、文件、MCP、快照和动画无回归。关闭、快速重连及网关共享通过竞态测试 |
| P2 | 多来源和 JumpServer SSH | 登录、组织和授权资产、审批、Koko 终端、重连、撤权、审计通过。启用受管叶子前完成 V3 迁移 |
| P3 | 公共桌面与 VNC | TigerVNC 和 x11vnc 测试颜色、增量、输入、缩放和断线。验证 Mac 屏幕共享与混合分屏 |
| P4 | 直连 RDP | Windows 11 和 Server 验证 NLA、证书、网关、动态分辨率、中文输入、剪贴板。xrdp 只用于回归 |
| P5 | JumpServer 图形会话 | Lion 的 RDP 和 VNC 均在真实实例验证首帧、输入、暂停、权限改变、终止和录像 |
| P6 | 发布前验收 | macOS arm64、Windows amd64/arm64 构建及原生库缺失降级。四窗格、100 次重连和 8 小时稳定性，按 [测试指南](testing.zh.md) 运行相关门禁 |

协议解析做畸形输入及资源上限测试。[桌面联测](../test/e2e/desktop-integration/run.sh)和 [JumpServer 联测](../test/e2e/jumpserver-integration/run.py)单独启动 Docker 服务，默认门禁无需外部账号。开发和发布使用同一份锁定的 Rust 源码。仅在运行 P0 探针时启用 `probe` 特性。
