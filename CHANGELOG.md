# Changelog

Every released version has a `## <version> - <date>` section, English first, then Simplified Chinese. The release build reads the section of the version in `mygo.json` as the notes shown in the app's update window, and fails when it is missing.

## Unreleased

**简体中文**

## 0.1.23 - 2026-12-25

- Streamlined the local MCP architecture by splitting shared `core/app/agenttools` from the desktop MCP adapter, condensing the MCP page into **Access Keys** and **Audit Log** tabs, merging live command output into the audit drawer with tail-following preview, and redesigning the key editor with three confirmation modes (`Writes & Commands`, `Auto Allow`, `Confirm All`) plus per-connection overrides.
- Standardized the desktop design system around a 4px spacing grid with a 2px half-step micro-inset for compact controls (`Segmented`, `ChipInput`, `MultiSelect`, `SearchField`, and directory allowlist rows), concentric nested corners, unified icon tile radii and bar heights, aligned modal/sidebar/drawer/toast/tray insets, and cross-platform continuous corners including drag shadows and focus outlines.
- Preserved original terminal palette colors and layout preferences across theme changes and pane splits, marking focused splits via borders and titlebars, and fixed long log wrapping/copying, constrained-size write-back, settings/file search, dialog and tab interactions, and Server Monitoring load truncation under wider system fonts.
- Refined the tray popover grouping, 24-hour MCP chart layout, and action spacing, and rebuilt the interactive website showcase and bilingual documentation with design tokens generated directly from the desktop theme.

**简体中文**

- 精简本机 MCP 架构，拆分为共享的 `core/app/agenttools` 与桌面端适配层；将 MCP 管理页收拢为「授权密钥」和「审计记录」双标签页，实时输出并入审计详情抽屉并支持流式自动跟随底部；重做密钥编辑弹窗，提供三档默认确认策略（写与命令 / 自动放行 / 全部确认）及按连接覆盖。
- 统一桌面端设计规范：建立 4px 间距网格与面向紧凑小控件的 2px 半步微内缩体系（覆盖分段器、标签输入框、多选框、搜索清除区及目录白名单行），统一同心内缩圆角、同类图标瓷砖圆角与面板栏高，对齐弹窗、侧栏、抽屉、Toast 与托盘边距，并补齐非 macOS 下拖拽阴影和焦点环的连续圆角渲染。
- 保留终端原色与用户布局偏好，分屏仅以边框和标题栏标识焦点；修复长日志排版与复制、受限尺寸回写、设置与文件搜索、弹窗与标签交互，以及宽字体下服务器监控负载读数被截断的问题。
- 优化托盘面板分组、24 小时 MCP 图表布局与操作间距，并重做官网在线交互演示与双语文档，使官网样式变量直接由桌面端主题生成并同步。

## 0.1.22 - 2026-12-23

- Redesigned the menu bar / tray popover with spring emerge and retract animations anchored to the tray icon, a borderless aligned layout, clickable session and AI summary rows, and an interactive 24-hour hourly MCP activity bar chart with hover readouts and amber issue markers.
- Unified drag-and-drop across sidebars, tabs, split panes, and file transfers with a compact translucent pointer-following pill and dashed drop-slot placeholders, fixing group collapse micro-jitter, overflowing tab-strip slot clipping, and drag row accessibility.
- Improved rendering and runtime efficiency across terminal VT hot paths, remote desktop frame buffering, completed directory transfer manifests, lazy MCP syncing, pixel-aware progress scheduling, Settings/Monitoring first frames, and side-panel collapse animations.
- Refined Windows and Linux desktop ergonomics: switched non-macOS default shortcuts to `Ctrl+Shift` and `Alt` chords so terminal `Ctrl` sequences stay intact; added a Windows "This Computer" logical-drive browser in the local file pane (while blocking downloads to the virtual root); reserved window-button clearance in the Files titlebar; kept Linux window edges opaque for CSD shadows and resizing; and stopped hidden menu bars from intercepting `F10`/`Alt` outside macOS.
- Show Server Monitoring and Port Forwarding titlebar buttons only when an ordinary SSH session is focused, prevented other mouse presses during actual-size desktop panning from sticking remote buttons, and hardened VT native calls against Go stack relocation.
- Split the codebase into independent `core/` and `desktop/` Go modules while preserving shared architecture guards and cross-platform CI verification.

**简体中文**

- 重构菜单栏 / 托盘弹出面板：新增锚定托盘图标的弹性展开与收回动画、无边框对齐布局、可点击的会话与 AI 摘要行，以及支持悬停查看逐小时调用与异常标记的「近 24 小时 MCP 调用」柱图。
- 统一侧栏、标签栏、分屏与文件传输的拖拽交互，改用不遮挡落点的半透明跟随胶囊与虚线实体占位槽，并修复分组折叠防抖、溢出标签栏虚线槽裁剪及列表行无障碍命中问题。
- 优化多项运行时与渲染性能：降低终端 VT 热路径分配、优化远程桌面帧缓冲、压缩已完成目录传输清单、改为按需懒同步 MCP 状态、引入进度条像素感知调度，并优化设置页/监控首帧与面板收起动画。
- 改进 Windows 与 Linux 端体验：将默认快捷键调整为 `Ctrl+Shift` 与 `Alt` 组合键以避免抢占终端 `Ctrl` 控制序列；Windows 本地文件面板新增「此电脑」盘符视图与面包屑入口（同时拦截向虚拟根路径下载）；保留文件页标题栏右侧系统窗口按钮留白；保持 Linux 窗口不透明以保留阴影与边缘缩放热区；非 macOS 下不再挂载隐藏菜单栏以防拦截 `F10`/`Alt`。
- 仅在聚焦普通 SSH 会话时显示服务器监控与端口转发标题栏按钮，修复远程桌面原始像素平移期间误按其他鼠标键导致远端按键卡住的问题，并加固 VT 原生调用避免栈地址失效。
- 将项目拆分为独立的 `core/` 与 `desktop/` 多模块工作区，保留架构守卫与全平台编译校验。

## 0.1.21 - 2026-12-21

- Built all core protocols into the app and replaced external plugin subprocesses with lazy-loaded **Extensions** (`Settings → Extensions`, off by default for WireGuard, EasyTier, ZeroTier, Tailscale, and JumpServer; RDP and VNC stay built in). Disabling an extension immediately closes its active sessions without silently falling back to direct connections.
- Added Intel macOS (`amd64`), Universal macOS (`universal`, with automatic `update-darwin-universal.json` self-update detection), and Linux (`amd64` / `arm64`, GTK 3 only without WebKitGTK) release targets.
- Shrunk the bundled IronRDP runtime while keeping full TLS 1.0–1.3 compatibility, and reduced remote desktop memory usage by dropping duplicate frame caches and releasing hidden-tab tile textures.
- Unified error and async loading feedback across JumpServer sign-in and asset browsing, Settings, MCP modals, group management, file panes, and port forwarding.
- Organize remote sessions and file sites in up to three group levels. Existing groups keep their order, collapsed state and sessions at the top level.
- Fixed an intermittent stall at the Windows Server 2008 R2 welcome screen during single-screen RDP sign-in.
- Direct RDP requests a repaint when the canvas stays black or no graphics arrive after sign-in. If the desktop is still missing, reconnect from the pane.
- RDP and VNC footers show direct TCP latency and per-session transfer rates. Protocol and display mode sit beside the resolution.
- Trust an RDP or X.509 VNC certificate once or save its fingerprint for that host.
- Direct RDP now presents completed graphics frames and groups older bitmap strips to reduce visible top-to-bottom refreshes. Remote desktops update only changed tiles.
- JumpServer supports username and password sign-in with optional encrypted password storage and OTP verification.
- Open VNC desktops and JumpServer SSH, RDP and VNC sessions alongside local SSH in a shared workspace. Managed panes require fresh authorization on reconnect. Development builds and installers include IronRDP for direct connections. TLS compatibility dialogs link directly to the highlighted Legacy TLS switch for that host. It stays off by default. Direct RDP uses built-in OpenSSL. Legacy TLS also supports older handshake signatures.
- Connect through EasyTier, ZeroTier or Tailscale without installing a system VPN client. Share the gateway across terminals and file transfers, and authorize new devices from the gateway details.
- Both file panes remember whether to show hidden items. Revealing a hidden file shows it until the selection changes. Resizing panes with long names takes less work.
- Maximizing a terminal suspends drawing in covered panes. Switching away from a terminal releases held keys and mouse buttons while keeping its output. Confirming an input method candidate no longer triggers reconnect.
- Reopening a form while the previous one closes keeps the new draft open. The connection indicator and indeterminate progress bar follow the display refresh rate.
- Editing an SSH host now discards test results from a previous target. Switching private keys also clears pending passphrase edits, including requests to clear the old key's passphrase.
- SOCKS5 gateways with authentication enabled now reject blank usernames without changing saved settings.
- A delayed symbolic link preview can no longer open over another file tab, a rename dialog, or a close confirmation.
- Closing another file tab while a dialog is open now preserves the current draft and the tab awaiting confirmation.

**简体中文**

- 彻底去除外置插件子进程体系，所有协议收口为内置能力：RDP 与 VNC 默认内置，WireGuard、EasyTier、ZeroTier、Tailscale 与 JumpServer 改为「设置 → 拓展功能」按需启用（默认关闭）；关闭拓展时立即断开活跃会话且不静默回退直连。
- 新增 Intel macOS（`amd64`）、Universal macOS（`universal`，在线更新自动识别 `update-darwin-universal.json`）及 Linux（`amd64` / `arm64`，仅依赖 GTK 3，不需要 WebKitGTK）发布目标。
- 在完整保留 TLS 1.0–1.3 兼容性的前提下大幅缩减内置 IronRDP 运行库体积，并移除远程桌面重复帧缓存、释放隐藏标签分块纹理以降低内存占用。
- 统一 JumpServer 登录与资产列表、设置页、MCP 弹窗、分组管理、文件面板与端口转发的异步加载和错误提示交互。
- 远程会话和文件站点支持最多三级分组，可拖动调整层级。已有分组保留在顶层，顺序、折叠状态和会话归属不变。
- 修复单屏 RDP 登录 Windows Server 2008 R2 时偶发停在欢迎画面的问题。
- 直连 RDP 激活后全黑或登录完成后迟迟未收到画面时，向支持重绘的服务器请求一次刷新。若登录后仍无画面更新，可在当前窗格重连。
- RDP 和 VNC 底栏显示直连延迟与当前会话收发速率，协议和模式与分辨率一起显示在右侧。
- RDP 和使用 X.509 的 VNC 可选择仅本次信任证书，或为该主机保存证书指纹。
- 直连 RDP 按帧显示画面，合并旧系统分条发送的位图，减少从上到下逐行刷新的现象。远程桌面只更新有变化的分块。
- JumpServer 使用账号密码登录，支持动态验证码，可按站点选择加密保存密码。
- 远程会话支持直连 VNC，以及通过 JumpServer 打开 SSH、RDP 和 VNC。可与本地 SSH 混合分屏，受管会话重连时重新授权。开发版和安装包内置 IronRDP，可直接连接 RDP。测试或连接时遇到 TLS 版本不兼容，可从弹窗跳转并高亮该主机默认关闭的「旧版 TLS」开关。直连 RDP 使用内置 OpenSSL，旧版兼容模式也支持旧签名算法。
- 新增 EasyTier、ZeroTier 和 Tailscale 网关，无需安装系统 VPN 客户端。终端和文件传输可共用同一网关，首次连接可在网关详情中查看授权提示。
- 文件面板会记住是否显示隐藏文件。定位隐藏文件时会临时显示目标，取消选择后重新隐藏。减少了长文件名在拖动分栏时的重复排版。
- 最大化终端时暂停绘制被遮住的分屏。切走终端时释放按住的键和鼠标按钮，保留后台输出。输入法确认候选词时不再触发重连。
- 弹窗关闭过程中重新打开表单，新草稿会保持打开。连接圆环和不定进度条跟随屏幕刷新率播放。
- 编辑 SSH 主机时，修改连接目标会清除旧的测试结果。切换私钥时，上一把私钥尚未保存的口令修改或清空操作也会取消。
- 启用身份认证的 SOCKS5 网关不再接受空白用户名，校验失败时保留原有设置。
- 修复符号链接预览返回较晚时，弹窗可能出现在其他文件标签或覆盖重命名、关闭确认的问题。
- 文件弹窗打开期间，重复关闭标签不会再改变待确认的标签或打断当前编辑。

## 0.1.20 - 2026-12-13

- Modal backdrops now apply a light background blur when window translucency is enabled, falling back cleanly on software rendering or Reduced Transparency.
- Form validation now keeps layouts steady with borderless floating error bubbles and trailing alert indicators, auto-focusing and revealing invalid fields even inside collapsed sections, while hiding bubbles when scrolled out of view. Port-forwarding dialog errors now use the same alert banner style as other modals.
- Unified desktop corner radii onto a concentric scale across modals, cards, popups, segmented controls, chips, and gateway panels, removed the dark shadow under active dark-mode titlebar tabs, and aligned control surfaces across translucent and opaque modes.
- Serialized local port-forwarding listener shutdown to prevent port-rebinding races, and downscaled the default About page icon to reduce resident memory usage.

**简体中文**

- 弹窗遮罩在开启窗口半透明时新增轻度背景模糊，在软件渲染或系统减少透明度模式下自动平滑降级为纯色遮罩。
- 表单字段校验改为零抖动的无边框悬浮错误气泡与右侧提示图标，提交失败时自动聚焦并展开/滚回出错字段，滚出视口时自动隐藏气泡；端口转发弹窗的表单级错误同步统一为警告横幅样式。
- 统一桌面端弹窗、卡片、下拉弹层、分段器、标签框与网关面板的同心圆角层级，移除暗色模式下顶部选中标签的底部阴影，并统一半透明与不透明模式下的分组与控件配色。
- 串行化本地端口转发监听关闭以消除端口重绑竞态，并按显示尺寸缩放关于页默认图标以降低常驻内存占用。

## 0.1.19 - 2026-12-13

- Form fields and sidebar search boxes now share a borderless design. The background changes on hover, and a colored outline shows which field has focus.
- Buttons, popovers, and tray controls now show more distinct hover and pressed states in light and dark themes. The daily MCP call count is easier to read on translucent backgrounds.
- MCP tables now show long page numbers in full. In narrow windows, the footer switches to a compact view showing the current page and total page count.

**简体中文**

- 表单输入框和侧栏搜索框统一采用无边框设计。鼠标悬停时底色变化，聚焦时用彩色描边标出当前输入框。
- 浅色和深色主题下，按钮、弹出面板和托盘控件的悬停与按下反馈更清晰。托盘里的 MCP「今日调用」在半透明背景上也更易读。
- 修复 MCP 表格中多位页码显示不全的问题。窗口较窄时，分页栏自动切换为「当前页 / 总页数」。

## 0.1.18 - 2026-12-12

- Require one-time approval for selected MCP commands and file operations. Review pending requests, inspect the matching rules, and compare proposed text changes when the client also has permission to read the original file.
- Test saved policies without running commands or transferring files. The audit log now shows all records by default and includes the rules that matched and the approval outcome.
- Recheck file access after approval and keep transfers isolated by owner. Fix timing issues when pausing transfers, stopping MCP, or quitting during an update.
- Reduce unnecessary redraws in SSH terminals by painting cursor and scrollbar animations separately from terminal text.

**简体中文**

- 可为指定的 MCP 命令和文件操作设置单次审批。在待审批队列中查看请求和命中的规则，客户端另有原文件读取权限时，还能对比文本修改前后的差异。
- 支持策略试运行，无需实际执行命令或传输文件。审计页默认显示全部记录，并列出命中的规则和审批结果。
- 文件操作获批后会重新核对权限，传输任务按归属隔离。修复暂停传输、停止 MCP 服务和更新期间退出时的时序问题。
- SSH 终端将光标和滚动条动画与文字分开绘制，减少不必要的重绘。

## 0.1.17 - 2026-12-11

- Replace the external updater popup with Burrow's built-in update modal and Settings status controls, showing localized release notes and preserving relaunch intent across asynchronous quit saving while keeping normal quits unaffected after choosing Later or background downloads.
- Harden in-app update state transitions across channel switching, delta-to-full-archive fallback cancellation, concurrent background installs, and quit protection while local installation is in progress.
- Prevent occasional MCP service stop timeouts during quit and updates by canceling server-scoped request contexts, disabling stateless tool list-change subscriptions, closing MCP transports before draining, and bounding in-flight request drain when stopping or reconfiguring MCP.

**简体中文**

- 用 Burrow 内置更新弹窗与设置页状态联动替代外置更新窗口，按当前界面语言展示更新日志，并在退出前异步保存期间完整保留“立即重新启动”意图，同时确保点击“稍后”或后台下载后的普通退出不会误重启。
- 加固应用内更新在切换更新渠道、差分更新回退完整包下载取消、并发后台安装接管以及本地安装期间退出保护等边界场景下的状态一致性。
- 修复退出或更新重启时偶发“停止 MCP 服务失败: context deadline exceeded”的问题：为 MCP HTTP 服务绑定可取消请求上下文、关闭无状态服务的工具变更订阅、在排空前提前关闭 MCP 传输连接，并给停机与配置变更时的在途请求排空加上超时上限。

## 0.1.16 - 2026-12-10

- Simplify workspace card styling and smooth pane resize, zoom, and startup animations. Align terminal rows before and after connecting and while dragging disconnected splits. Keep inactive file pane outlines visible with Increase Contrast.
- Match MCP AI session cards and terminal output to the Shell theme.
- Send local port forwarding directly through SSH channels and correct its traffic totals. Improve SSH and WireGuard connection handling and preserve resumable overwrite progress on Windows.
- Reuse SFTP directory metadata when available. Reduce Linux monitoring overhead, refresh detailed samples less often, and prioritize terminals and SFTP when they share an SSH connection.
- Keep MCP transfer audit records when stopping the service and limit captured audit response bodies to 4 MiB. Improve recovery after interruptions during startup, shutdown, and transfer persistence.
- Use a private local key file for automatic Vault unlock on all platforms. Existing macOS Keychain-backed Vaults migrate on upgrade and may prompt once for access to the old key.

**简体中文**

- 简化工作区卡片样式，改善调整分屏、缩放和启动时的动画。终端连接前后与拖动未连接分屏时，正文位置保持对齐。开启增强对比度后，失焦文件窗格的描边仍完整可见。
- MCP 的 AI 会话卡片和终端输出跟随 Shell 主题。
- 本地端口转发直接使用 SSH 通道，并修正流量统计。改善 SSH 和 WireGuard 连接处理，Windows 覆盖传输中断后可保留续传进度。
- 复用可用的 SFTP 目录信息，降低 Linux 监控开销并减少详细采样频率。共用 SSH 连接时，优先保障终端和 SFTP。
- 停止 MCP 服务后仍保留传输审计记录，审计响应正文的采集上限调整为 4 MiB。改善启动、退出和传输保存中断后的恢复。
- 各平台的凭据库自动解锁均使用私有本地密钥文件。旧版 macOS 钥匙串凭据库会在升级时迁移，可能需要一次性授权读取旧密钥。

## 0.1.15 - 2026-12-08

- Fix high idle CPU usage caused by repeated MCP refreshes. Keep live AI activity responsive, load audit data when the MCP page is visible, and load per-file records when you open an audit detail.
- Keep AI session output, unread markers, and transfer status in sync. Background transfers preserve the file browser's current navigation and refresh the resolved destination directory.
- Preserve SSH command results when a connection closes, let long commands share a transport with other requests, and report the underlying SFTP setup error. Closing a host cancels pending FTP connections, and active FTP and FTPS clients count toward gateway references.
- Save the final MCP transfer status together with its removal from the recovery queue. Restart also clears stale queue entries for completed transfers left by earlier versions.
- Keep the app open when saving fails during quit, retry failed workspace and preference autosaves, and validate transfer ownership before importing a migration backup. Publish the pending migration while the data-directory lock is still held.

**简体中文**

- 修复 MCP 反复刷新导致的空闲高 CPU 占用。AI 会话仍实时更新，MCP 页面可见时才加载审计数据，打开审计详情时才读取逐文件记录。
- 修复 AI 会话输出、未读标记和传输状态不同步的问题。后台传输完成后保留文件面板的当前导航，并刷新解析后的实际目标目录。
- 修复连接关闭时 SSH 命令结果丢失的问题，长命令可与其他请求共用 SSH 连接，SFTP 初始化失败会显示具体原因。关闭主机会取消正在建立的 FTP 连接，活动中的 FTP 和 FTPS 客户端也会计入网关引用。
- 将 MCP 传输的最终状态与恢复队列移除一并提交。重启时会清理旧版本遗留的已完成传输队列记录。
- 退出前保存失败时保留窗口，工作区与偏好自动保存失败后会重试。迁移会先检查备份中的传输归属，并在仍持有数据目录锁时登记待导入的数据。

## 0.1.14 - 2026-12-08

- Separate core state, connection pooling, catalog and vault storage, file transfer scheduling, server monitoring, and the local MCP server into headless services decoupled from the desktop UI, laying the foundation for future tablet and mobile clients.
- Optimize 120Hz animations and high-frequency list rendering with paint-phase animations for progress bars, meters, switches, sliders, and scrollbars, cached directory sorting and row formatting in the Files view, and two-level virtual scrolling with collapsed previews and batched streaming updates for live MCP AI sessions.
- Harden MCP command analysis, approval gating, and file access policies: close shell redirection, expansion, and interpreter option bypasses, enforce file policies before remote probes with per-connection path capability metadata, and keep default desktop sessions free from unsolicited approval popups.
- Strengthen file transfers, local storage, and credential vault reliability: isolate transfer staging by protocol, harden SFTP overwrite and interrupted-write recovery, fix FTP timestamp, symlink, and filename encoding edge cases, scope unsaved FTP passwords per file tab, and tighten SQLite transaction handling and startup orphan credential cleanup.
- Fix edge cases and regressions across SSH split panes, port forwarding, WireGuard tunnels, server monitoring, and desktop lifecycle, including split-pane close races, empty-state and terminal vertical layout sizing, deduplicated managed credential usage counts, application lock protection changes, and bounded Kitty graphics memory and terminal parser limits.

**简体中文**

- 将核心应用状态、连接池、目录与凭据库管理、文件传输调度、服务器监控与本机 MCP 服务解耦为独立无头内核，统一桌面端数据流，并为后续适配平板与移动端打下架构基础。
- 全面优化 120Hz 动效与高频列表渲染性能：进度条、仪表条、开关、滑块与滚动条改用绘制阶段零重建动画；文件页新增目录排序、行格式化与路径栏缓存；MCP AI 实时会话引入卡片级与行级两级虚拟滚动、默认折叠预览与流式输出合批节流。
- 全面加固 MCP 命令分析、审批闸门与文件访问策略：封堵解释器选项、重定向与展开绕过路径，按连接协议补充路径能力元数据并在远端探测前执行策略校验，同时避免默认桌面连接被非预期审批弹窗阻塞。
- 增强文件传输、本地存储与凭据保险库可靠性：按协议隔离传输暂存后端并加固 SFTP 覆写与异常中断恢复，修复 FTP 时间解析、软链接与非 UTF-8 文件名编码边界，将未保存的 FTP 密码按文件标签隔离，并收紧 SQLite 事务写入与启动孤儿凭据清理。
- 修复 SSH 分屏终端、端口转发、WireGuard 隧道、服务器监控与桌面生命周期的多项边界问题与回归，包括分屏关闭竞态、终端与空态纵向布局、托管密钥引用计数去重、应用锁保护切换、迁移状态恢复，以及 Kitty 图形纹理配额与终端解析器边界限制。

## 0.1.13 - 2026-12-07

- Move live AI sessions into a dedicated view under MCP and simplify the workspace top bar.
- Refine translucent window material layers and frosted floating cards, and add Gaussian blur glass surfaces to menus, dropdowns, and overlays.
- Keep the Server Status system information section expanded by default, refine multi-pane Shell drag-and-drop transitions while disabling tab-group dragging, and fix unintended horizontal text truncation in transfer footers and labels.
- Harden MCP authorization and audit handling, SSH/WireGuard/monitoring connection lifecycles, SFTP/FTP transfer and persistence edge cases, and terminal/workspace/UI safety checks.
- Resuming a transfer checks the source prefix before reusing partial data. Transfer recovery keeps consistent records after interrupted cleanup and works more efficiently with large folders. Downloads detect destination names that refer to the same file, and transfers reject paths that cannot be saved and restored accurately.
- Active FTP handles cancelled and timed-out data connections. FTP downloads can resolve missing file sizes and preserve the requested filename when the server recognizes an equivalent spelling.
- Recovered MCP transfers apply current file policies and audit each item. Cancelled requests no longer stop the whole service, and a failed listener change or interrupted app quit preserves the previous listener. MCP text reads support large byte offsets and report when the next character does not fit.
- WireGuard tries the other addresses of a configured hostname if the first address cannot establish a handshake.
- SSH panes keep colors readable during reverse video and focus changes. Scrollback mouse input stays local, input methods follow the cursor after resizing, reduced motion disables live-output sliding, and a failed reattach keeps the previous terminal history.
- Server Status shows connection names and known operating systems. Settings search finds the Radix Colors license, navigation icons remain readable during appearance changes, and AI records preserve split UTF-8 characters and return to their retention limit.
- Light workspaces have white content cards on a cooler gray surface. Dark cards and groups are lighter. Switching pages crossfades the gray highlight between the two navigation icons in place. Status badges, charts and transfer progress use more distinct accent colors.
- Form fields use a quieter border at rest. Clicking into a text field or opening a selector highlights the active control, and Increase Contrast keeps stronger outlines.
- Light and dark themes now use Radix color scales throughout the interface. Destructive confirmations such as **Clean up records** use white text on red and have distinct hover and pressed states. Neutral controls, selection highlights, status indicators and focus rings follow the same palette.
- When an SSH pane loses focus, its header, body and status bar darken together. Pane labels stay readable over scrolling output and transparent terminal schemes. Window tabs, charts, progress, notifications and selected MCP records have clearer contrast. Reduce Transparency also gives notifications and tooltips a solid background.
- Solid blue buttons, pane numbers and badges use white lettering. Button text and fill switch together when changing accent colors.
- Buttons, focus rings, form hints and warnings are easier to read across accent colors and respond to system Increase Contrast. Inactive SSH panes, terminal scrollbars, AI session results and selections, and revoked MCP key records remain readable.
- Reduce the work needed to open Settings and the SSH session form, and to scroll SSH terminals back toward live output.
- Reduce skipped frames while the startup animation opens into the workspace on macOS and avoid redundant redraws after the fade.
- Smooth live SSH scrolling and dialog transitions, reduce the delay when first opening Settings, and make animated progress bars and monitor meters lighter to draw.
- The Server Status header shows the host’s operating system icon and collection status. **Operating system** shows the system name and version.
- The SSH pane scrollbar fades out after scrolling or dragging stops and the pointer leaves the right edge.
- SSH drag previews preserve the first and last terminal rows. Growing a pane after clearing can bring newer scrollback into view and keep the prompt at the bottom.
- SSH panes fill from 2 pt below the header at the configured line height. On overflow, the newest row fits just above the status bar and a partial history row remains visible at the top.
- Clearing an SSH pane keeps scrollback available without leaving text beneath its header. Trackpad scrolling stops at the live prompt while new output continues to slide beneath the frosted bars.
- Restricted SFTP overwrites verify ownership against the SSH login before writing into a private directory. Interrupted uploads can resume or cancel, including uploads with a legacy write-only staging file.
- Live SSH output and scrollback now pass continuously beneath frosted pane headers and status bars. The input row stays clear of the status bar.
- SSH terminals now use 10 MiB of scrollback per session. Cursor blinking follows terminal settings and remote programs even when Reduce motion is on.
- Text and controls stay sharper when scaled.
- When you first install Burrow on Windows and choose a nonempty folder named something other than Burrow, the installer creates a Burrow subfolder.
- Play a skippable Burrow rabbit animation on cold starts with automatic unlock. Reduced motion shows a brief still image and fade.
- Reduce cold-start stutter as the burrow expands and the sidebar, tabs, and Shell panes rotate and scale into place.

**简体中文**

- 将 AI 实时会话迁入 MCP 独立视图，并精简工作区顶栏。
- 优化半透明窗口材质层次与磨砂悬浮卡片体系，为菜单、下拉框与浮层接入高斯毛玻璃材质。
- 服务器监控的系统信息区块改为默认常驻展开；优化多 Shell 窗格拖动与落位动画并禁止拖动标签组；修复文件传输底栏等横向省略标签的误截断问题。
- 全面加固 MCP 权限与审计、SSH/WireGuard/监控连接生命周期、SFTP/FTP 传输与持久化边界，以及终端、工作区与界面的细节稳定性。
- 续传复用暂存数据前校验源文件前缀。暂存清理中断后保留一致的任务记录，大目录传输也减少了反复写入。下载会识别实际指向同一文件的目标名称，无法准确保存和恢复的路径会在传输前报错。
- 主动 FTP 能处理数据连接取消和超时。FTP 下载可补查缺失的文件大小，服务器接受等价拼写时仍保留请求中的文件名。
- 重启恢复的 MCP 传输会执行当前文件策略并逐项留存审计。取消单个请求不会停掉整个服务，修改监听失败或退出中断时会保留原监听。MCP 文本读取支持较大的字节偏移，下一个字符放不进长度限制时会明确报错。
- WireGuard 主机名解析到多个地址时，首地址握手失败会尝试其他地址。
- SSH 窗格反色或切换焦点时保持文字清晰。回看历史时鼠标操作留在本地，缩放后输入法跟随光标，「减少动态效果」关闭实时输出滑动，重新连接失败会保留原终端历史。
- 服务器状态显示连接名称及已知的系统名称。设置搜索能找到 Radix Colors 许可证，切换明暗主题时导航图标保持可读，AI 会话保留跨分块的 UTF-8 字符并恢复到记录上限。
- 浅色工作区改为灰底白卡，深色卡片和分组更明亮。切换主导航时，旧图标的灰色选中底原位淡出，新图标的选中底同时淡入。状态徽章、趋势线和传输进度使用更易区分的强调色。
- 表单输入框和下拉框的常态边框更轻。点击输入或展开选项时会突出当前控件，系统「增强对比度」仍提供清晰的边界。
- 明暗主题统一采用 Radix 色阶。「清理记录」等危险操作使用红底白字，悬停与按下各有反馈。普通控件、选中项、状态提示和焦点环也统一使用相应的语义配色。
- SSH 窗格失焦时，标题栏、正文和状态栏的底色同步变暗，日志保留原色。终端内容滚动或使用半透明配色时，标题和状态仍清晰可读。改善窗口标签、图表、进度条、通知及选中 MCP 记录的对比度，降低透明度后通知和提示气泡使用实底。
- 实心蓝色按钮、窗格编号和徽章使用白字。切换强调色时，按钮底色和文字同步更新。
- 改善不同强调色下按钮、焦点、表单提示和告警的辨识度，支持系统增强对比度。分屏查看 SSH 输出、拖动终端滚动条、选读 AI 会话结果和查看已撤销 MCP 密钥时，内容更清楚。
- 减少打开设置、打开 SSH 会话表单以及从历史滚回实时输出时的开销。
- 减少 macOS 开屏过渡到工作区时的掉帧，以及淡出后的重复绘制。
- 改善 SSH 实时输出滚动和弹窗进退场的流畅度，缩短首次打开设置的等待，并减少进度条与监控仪表动效的绘制开销。
- 「服务器状态」标题栏显示主机的系统图标和采集状态，「系统」区域直接显示系统名称和版本。
- SSH 窗格停止滚动或拖动且指针离开右侧边缘后，滚动条会自动淡出。
- SSH 窗格拖动预览完整显示首末行。清屏后拉高窗格时，若清屏后的历史足够补满新增行，原本贴底的输入行可继续贴底。
- SSH 窗格从标题栏下方 2 pt 开始，按设定行高排满整行。输出溢出后，末行完整贴住状态栏，正文顶部可见上一行历史的一部分。
- SSH 窗格清屏后顶部干净，原有历史仍可回看。触控板滑到底部后停在输入行，新输出仍连续滚过毛玻璃栏。
- SFTP 覆盖受限文件前会核验属主与 SSH 登录身份，并在私有目录内暂存。暂存初始化中断后可重试或取消，旧版仅写文件也可恢复上传。
- SSH 实时输出和历史文字现在连续滚过毛玻璃标题栏和状态栏，输入行完整停在状态栏上方。
- 每个 SSH 会话的历史容量改为 10 MiB。开启「减少动态效果」时，光标仍按终端设置和远端程序的要求闪烁。
- 缩放时文字和控件更清晰。
- 在 Windows 上首次安装时，若选择已有内容且名称并非 Burrow 的目录，应用会安装到其中的 Burrow 子目录。
- 自动解锁的冷启动会播放可跳过的 Burrow 兔子出洞动画。开启减少动态效果时，短暂显示静态画面后淡出。
- 减少冷启动时地洞扩大，以及侧栏、标签栏和 Shell 窗格旋转、缩放入场时的卡顿。

## 0.1.12 - 2026-11-24

- Keep collecting SSH server metrics while the app is in the background, and show gaps when sampling is interrupted.
- Open the SSH port forwarding dock from the title bar to manage local TCP forwards and SOCKS5 proxies with configurable listen addresses alongside server monitoring.
- Show a confirmation after copying an address from the SSH port forwarding dock.
- Drag the top edge of the SSH port forwarding dock to resize it, or double-click the handle to reset its height.
- Match the SSH forwarding rule editor to the session and gateway dialogs.
- Smooth the rounded edges around Shell panes with and without translucency, and remove their decorative inner outline.
- Keep the header, terminal background, and status bar the same color when a split Shell pane loses focus.
- Draw the Shell focus ring inside the pane so split resize handles have equal space on both sides.
- Expand and restore split Shell panes from their current visible position with the same smooth transition as sidebars and bottom docks.
- Retract the original Shell pane before the new pane fades in and receives focus. Expand the remaining panes after a closed pane fades out.
- Keep the far edge of the original Shell pane anchored when another pane is dragged to its side within a tab.
- Make active Shell toolbar toggles stand out and respond to hover while selected.

**简体中文**

- 应用退到后台时继续采集 SSH 服务器指标，并在趋势图上显示断采缺口。
- 从 SSH 标题栏打开端口转发底栏，管理监听地址可设置的本地 TCP 转发和 SOCKS5 代理，同时查看服务器状态。
- 在 SSH 端口转发底栏复制地址后显示成功提示。
- 拖动 SSH 端口转发底栏的上沿可调整高度，双击拖拽柄可恢复默认高度。
- 将 SSH 转发规则的新建和编辑弹窗统一为会话与网关弹窗的样式。
- 改善 Shell 面板在开启和关闭半透明时的圆角锯齿感，并移除装饰性内描边。
- 分屏中的 Shell 失去焦点时，标题栏、正文和状态栏的默认底色保持一致。
- 将 Shell 焦点边框移到窗格内侧，让分屏拖拽柄两侧的间距保持一致。
- 分屏 Shell 从窗格当前显示的位置展开和还原，动效与侧栏和底栏折叠一致。
- 分栏时原有 Shell 窗格先平滑收回，新窗格随后淡入并获得焦点。关闭的窗格淡出后，其余窗格平滑展开填满空位。
- 在同一标签内把 Shell 拖到另一窗格边缘时，原窗格固定远边并平滑收回让位。
- 突出 Shell 标题栏开关的选中状态，并在选中后继续提供悬停反馈。

## 0.1.11 - 2026-11-17

- Export an encrypted migration package and import it on another device running the same Burrow version to restore saved data, credentials, and settings.
- Keep MCP controls and quick actions visible in the tray panel by letting long AI and active session lists scroll independently.

**简体中文**

- 支持导出加密迁移包，并在运行相同 Burrow 版本的新设备上恢复已保存的数据、凭据和设置。
- 托盘面板中的 AI 会话和活动会话列表过长时可独立滚动，顶部 MCP 控制和底部快捷操作保持可见。

## 0.1.10 - 2026-11-14

- Add the GitHub repository address to **Settings → About**, with buttons to open it in the default browser and copy the address.
- Show a confirmation after copying the project address or app version in **Settings → About**.
- Refine interface animations with smoother spring motion for dialogs, sidebars, drawers, segmented tabs, and switches, plus smooth transitions when switching main sections, settings categories, dropdowns, menus, and server monitor meters.
- Honor the app's **Reduce motion** setting for navigation, settings transitions, segmented controls, menus, and dropdowns while retaining fades and color transitions.
- Stop SSH panes, the server monitor, and the MCP audit drawer from accepting input as soon as they start closing. Restore input to the window when a dialog finishes fading out.
- Honor **Reduce motion** for pane reveals, drag returns, monitoring bars, and MCP dialogs and controls. In this mode, the SSH cursor stays steady even when a remote program requests blinking.
- Reduce redraw work while a catalog drag is held still and keep long transfer lists responsive while progress updates.
- Improve secondary text, list hover and selection, and segmented controls in light and dark themes.
- Match the fill of inputs and dropdowns to the sidebar search field, with subtle outlines that become more visible on hover.
- Use the accent color for the selected icon in the gateway type and file site protocol pickers, and the same gray for all unselected icons.
- Keep the sliding selection visible over hover and press highlights in segmented controls, the main navigation, and the settings sidebar.
- Keep the selected item in the light theme's main navigation visible over the translucent window background on macOS.
- Close connections made through a WireGuard gateway on the server as well when their tab closes or the app quits, instead of sometimes leaving the server's side open.

**简体中文**

- 在**设置 → 关于**中新增 GitHub 项目地址，支持在默认浏览器中打开和复制地址。
- 在**设置 → 关于**中复制项目地址或应用版本后显示成功提示。
- 优化全局界面动效：弹窗、侧边栏、抽屉、分段切换条与开关采用更顺滑的弹簧过渡，并在主导航切换、设置分类切换、菜单与下拉框展开以及监控进度条变化时提供平滑过渡。
- 修复导航、设置页切换、分段切换条、菜单和下拉框未遵循应用内**减少动态效果**设置的问题，同时保留透明度和颜色过渡。
- SSH 窗格、服务器监控面板和 MCP 审计抽屉开始关闭时立即停止接收输入。弹窗淡出结束时同步恢复底层窗口的交互。
- 窗格显现、拖拽回弹、监控条以及 MCP 弹窗和控件现在遵循**减少动态效果**设置。启用时，即使远端程序要求闪烁，SSH 光标也会保持静止。
- 减少目录拖拽停住时的界面重绘，改善长传输列表在进度更新时的响应速度。
- 优化浅色和深色主题，让次要文字、列表悬停与选中状态和分段切换条更容易分辨。
- 输入框和下拉框沿用侧栏搜索框的底色，默认描边更淡，悬停时更明显。
- 统一网关类型和文件站点协议选择器的图标配色，选中项使用强调色，未选中项使用同一种灰色。
- 修复分段控件、主导航和设置侧栏切换时，悬停或按下底色遮挡滑动选中块的问题。
- 修复 macOS 浅色主题下，主导航选中底色容易与半透明窗口背景融为一体的问题。
- 经 WireGuard 网关建立的连接在关闭标签或退出应用时，服务器端也会同步关闭，不再偶尔残留。

## 0.1.9 - 2026-11-13

- Add in-app updates: Burrow checks GitHub Releases in the background, shows the release notes, and installs signed updates. **Settings → About → Software update** has a manual check, the automatic-check switch, the update channel (Stable or Preview), a system-proxy switch, and an optional GitHub mirror URL.
- Windows executables are no longer compressed with UPX.

**简体中文**

- 新增应用内更新：Burrow 在后台检查 GitHub Release，展示更新说明并安装带签名的更新。**设置 → 关于 → 软件更新**提供手动检查、自动检查开关、更新渠道（正式版或预览版）、系统代理开关和可选的 GitHub 镜像地址。
- Windows 可执行文件不再使用 UPX 压缩。

## 0.1.8 - 2026-11-12

- Fix the light, dark, and fixed terminal color-scheme dropdowns in Settings, which could not open.
- Show latency from passive TCP RTT statistics on macOS, Linux, and Windows instead of automatic SSH requests. This removes the RouterOS-specific workaround and the request that caused immediate disconnects.
- Show target RTT as unknown (`—`) through SOCKS proxies, SSH jump hosts, and the built-in WireGuard stack.
- Use the keepalive interval for TCP keepalive, 30 seconds by default, and add a separate **SSH health check** setting that is off by default.
- Keep per-hop keepalive and health-check settings in SSH gateway snapshots and connection reuse decisions.

**简体中文**

- 修复设置页的浅色、深色和固定终端配色下拉框无法展开的问题。
- macOS、Linux 和 Windows 的延迟展示改用被动 TCP RTT 统计，不再自动发送 SSH 请求；移除 RouterOS 特例及导致连接立即断开的请求。
- 经 SOCKS 代理、SSH 跳板和内置 WireGuard 网络栈时，目标 RTT 显示为未知（`—`）。
- 原有保活间隔用于 TCP 保活，默认 30 秒；新增独立的 **SSH 健康检测**设置，默认关闭。
- SSH 网关快照与连接复用判断保留各跳的保活和健康检测设置。

## 0.1.7 - 2026-11-12

- Add read-only AI session tabs that show each access key's commands, streamed output, file operations, and results. Closed tabs can be reopened from the audit details or the tray panel.
- Keep collecting monitoring samples for connected SSH terminals while the status panel is closed. Pane footers show latency, CPU, memory, and network rates where supported.
- Fix AI session cards that kept the old state after a failed transfer was retried.
- Raise the default MCP `ssh_exec` timeout to 300 seconds, with a maximum of 1800 seconds.

**简体中文**

- 新增只读 AI 会话选项卡，展示各访问密钥执行的命令、实时输出、文件操作和结果；关闭后可从审计详情或托盘面板重新打开。
- 已连接终端的 SSH 连接在状态面板关闭后继续采集监控，窗格页脚按服务端支持情况显示延迟、CPU、内存和网络速率。
- 修复传输失败后重试时 AI 会话卡片停留在旧状态的问题。
- MCP `ssh_exec` 默认超时提高到 300 秒，最高 1800 秒。

## 0.1.6 - 2026-11-11

- Fix a crash when choosing **Quick add to SFTP…** from an SSH host or **Quick add to SSH…** from an SFTP site.
- Allow saved hosts and sites to be deleted after cancelling their related transfers. Transferred files and MCP audit history are kept.
- Move automatic vault unlock to private local key files on all platforms. Existing macOS Keychain-backed vaults migrate once with their original key.

**简体中文**

- 修复 SSH 主机的**快捷添加到 SFTP…**和 SFTP 站点的**快捷添加到 SSH…**点击闪退的问题。
- 支持取消关联传输后删除已保存的主机或站点；已传输文件及 MCP 审计历史保留。
- 所有平台的凭据库自动解锁统一使用私有本地密钥文件；原 macOS 钥匙串凭据库通过原密钥一次性迁移。

## 0.1.5 - 2026-11-10

- Add background running: closing the main window can quit or only hide it, keeping enabled MCP, connections, and transfers. Quitting on close stays the default.
- Add a tray panel on macOS and Windows for MCP status and address, today's calls, SSH sessions and latency, and running transfers. Linux keeps the native tray menu.
- Add **Hide Dock icon** and **⌘Q only closes the window** options on macOS, both off by default.
- Launching Burrow again brings the existing window forward; background authentication requests show the main window.

**简体中文**

- 新增后台运行设置：关闭主窗口时可选择退出或仅隐藏窗口，后台保留已启用的 MCP、连接和传输；默认仍为关闭即退出。
- macOS 和 Windows 新增托盘面板，可查看及启停 MCP、复制接入地址、查看今日调用次数、SSH 会话与延迟以及进行中的传输；Linux 继续使用原生托盘菜单。
- macOS 新增「隐藏程序坞图标」和「⌘Q 仅关闭窗口」选项，默认关闭。
- 再次启动 Burrow 会唤醒已有窗口；后台认证请求会显示主窗口。

## 0.1.4 - 2026-11-09

- Add a userspace WireGuard gateway for terminals, SFTP, passive FTP/FTPS, connection tests, and MCP remote operations. It can be the first hop of an SSH / SOCKS5 path and needs no system TUN driver.
- Add Simplified Chinese, English, and follow-system interface languages.
- Authorize MCP file reading, file writing, and command execution separately per connection. Equivalent SSH / SFTP profiles are shown together.
- Redesign the MCP access key dialog and fix member matching of merged connections in block policies and audit filters.

**简体中文**

- 新增纯用户态 WireGuard 网关，为终端、SFTP、被动模式 FTP/FTPS、连接测试及 MCP 远端操作提供应用内隧道；可作为 SSH / SOCKS5 多级路径的第一跳，无需系统 TUN 驱动。
- 界面支持简体中文、English 和跟随系统。
- MCP 连接授权支持独立配置文件读取、文件写入和命令执行权限；等价 SSH / SFTP 配置合并展示。
- 重新设计 MCP 授权密钥弹窗，修复合并连接在拦截策略和审计筛选中的成员匹配。

## 0.1.3 - 2026-11-06

- Add a gateways page with SSH / SOCKS5 gateways, multi-hop paths, an app-wide default route, and per-connection gateways for SSH, file transfers, and MCP.
- Add path display, reference management, and per-hop connectivity tests for gateways.
- Add quick profile copies between SSH hosts and SFTP sites.
- Fix multi-line command audit summaries that showed only an ellipsis and some command policy mismatches.
- Upgrade the database to schema v5 on first launch, with an automatic backup. Existing SSH jump hosts become gateways.

**简体中文**

- 新增独立网关页面，支持 SSH / SOCKS5、多级路径、应用默认出口及按连接选择网关，覆盖 SSH、文件传输和 MCP。
- 网关页面提供连接路径、引用管理和逐跳连通性测试。
- SSH 主机与 SFTP 站点可互相快捷添加配置。
- 修复多行命令审计摘要仅显示省略号及部分命令策略误匹配的问题。
- 首次启动将数据库升级至 schema v5 并自动备份；原有 SSH 跳板配置转换为网关。

## 0.1.2 - 2026-11-05

- First developer preview on GitHub.
- SSH tabs and split panes with password, private key, SSH agent, and jump host authentication.
- Dual-pane SFTP / FTP / FTPS file management with a transfer queue that can pause, resume, and recover offline.
- Linux server status, terminal color schemes, keyboard shortcuts, and encrypted credential storage.
- Local MCP service with connection and capability authorization, block policies, and an audit log.

**简体中文**

- 首个 GitHub 开发预览发行版。
- SSH 多标签与组合分屏，支持密码、私钥、SSH agent 和跳板连接。
- SFTP / FTP / FTPS 双面板文件管理与传输队列，支持暂停、继续和离线恢复。
- Linux 服务器状态、终端配色、快捷键及加密凭据存储。
- 本机 MCP 服务、连接与能力授权、拦截策略及操作审计。
