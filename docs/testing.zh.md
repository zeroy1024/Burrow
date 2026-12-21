# Burrow 测试指南

[English](testing.md) · [简体中文](testing.zh.md)

Burrow 采用**四层跨平台验收体系**：

1. **CI 多架构真机矩阵**（[check.yml](../.github/workflows/check.yml)、[package.yml](../.github/workflows/package.yml)）：PR 跑主力 3 平台（`ubuntu-24.04`、`macos-15`、`windows-latest`）及剩余 3 个目标（`darwin/amd64`、`windows/arm64`、`linux/arm64`）的 Go 交叉编译；`main`、`v*` 标签与手动触发扩展至全部 6 个原生架构 runner（增跑 `ubuntu-24.04-arm`、`macos-15-intel`、`windows-11-arm`），执行实库 `TestOpenSSL` 校验与 Linux 无头 Xvfb 启动冒烟（`tools/check/linux_smoke.py`）。原生运行库、OpenSSL 静态库与 Go 缓存按精确输入指纹跨次复用。
2. **本机 Mac + Kiri/Docker + VM 冒烟**：macOS 本机跑 `mise run check` / `mise run gate`；Linux `arm64`/`amd64` 可通过 `mise run linux-docker` 在本机完成 3 个 `.so` 编译、单测、`.deb`/`.rpm` 打包、Xvfb 启动冒烟以及可选 `--vnc` 交互预览；真实 Windows 与 Linux 桌面体验则在发版前按下方手工清单过一遍。
3. **可选内网 Self-hosted Runner**：针对局域网多版本 Windows RDP 实机回归或原生动画测量等重环境验收，可将自建 Runner **仅绑定 `main`、发版标签或手动 `workflow_dispatch`**，严禁在公开仓库接收外部陌生 PR 自动执行。
4. **Pre-release 灰度预发布通道**：重要改动先发 Preview 预览版在主力设备跑通覆盖更新与长尾系统兼容，再转为正式版。

在仓库根目录运行 `mise run gate -- --plan` 查看本地门禁测试计划。默认只运行后台测试；前台测试会使用当前 Mac 的键盘、鼠标和窗口，请在桌面空闲时运行。

[远程会话方案](remote-sessions.zh.md)的单元与离屏测试随后台门禁运行。[P0 原型](../test/remote_p0/README.zh.md)、[桌面和 JumpServer 联测](remote-sessions-validation.zh.md)另行启动。已构建测试版 libzt 的环境可以用 `mise run gate -- --zt-loopback .cache/mesh/zt-test/lib/libzt.dylib` 将两类互斥的组网测试分开执行。

## 选择测试

| 目的 | 命令 | 环境 |
| --- | --- | --- |
| 核心业务和 MyGo 离屏交互 | `mise run gate core mygo` | Go、MyGo 原生库 |
| 网络协议和终端输入 | `mise run gate protocol mygo-integration` | Docker、Go、MyGo 原生库 |
| 全部后台测试 | `mise run gate` | 同上 |
| 查看提交涉及的后台检查 | `mise run gate -- --base origin/main --plan` | Git |
| 运行已提交改动的后台检查 | `mise run gate -- --base origin/main` | 干净的 HEAD 和 Docker |
| 桌面操作与 MCP 审批 | `mise run gate foreground native mcp` | macOS 前台、辅助功能权限和 Docker |
| 动画上屏 | `mise run gate foreground perf` | macOS 前台和 Docker |
| 本地 Linux arm64/amd64 编译、测试、打包与 Xvfb 冒烟 | `mise run linux-docker -- --arch arm64`（可选 `amd64` / `all`、`--mesh`、`--vnc`） | Docker / Kiri |
| 发布前完整验收 | `mise run gate -- all --tag vX.Y.Z` | 将版本替换为实际版本，包含所有前后台测试 |

不带提交范围的命令测试当前工作区。指定提交范围后，测试前后都会核对 HEAD 和工作区。只改文档时仍检查仓库规则。用 `--plan` 预览不会启动容器或打开窗口。

## 验收清单

| 模块 | 需要保证的行为 | 用例入口 |
| --- | --- | --- |
| 核心边界 | 共享业务及测试不依赖 MyGo，应用层不引入 MCP 传输实现 | `TestHeadlessCoreZeroMygo`、`TestAppDoesNotDependOnMCPTransport` |
| 主机和网关 | 重命名后保留有效的主机信息，切换目标后丢弃旧信息，空用户名不能改变原有认证设置 | `TestSiteFactsFollowTheTestedTargetOnly`、`TestAuthenticatedSOCKSRequiresUsernameBeforeChangingCredentials` |
| 编辑表单 | 切换私钥后丢弃上一把私钥未保存的修改 | `TestSwitchingDraftKeyDiscardsPendingPassphraseEdit` |
| 终端布局 | 拖动时保持网格，按松手位置调整分屏，反向关闭监控后两侧行列数正确 | `TestDividerReleaseAndMonitorReversalRestoreBothPanes` |
| 文件管理 | 旧预览不抢占新标签或编辑框，第二次关闭不会改变待确认的标签 | `TestLateLinkPreviewRespectsCurrentTabAndDialog`、`TestCloseTabPreservesExistingConfirmationAndRename` |
| 文件定位与多选 | 隐藏文件只在定位期间出现，找不到目标时清空旧选择。取消单项选择后仍能用 Shift 连选 | `TestHiddenFilesPersistAndRevealOnlyTheSelectedTarget`、`TestFileTableKeyboardAndRangeAfterCommandDeselect` |
| 文件名绘制 | 拖动时列表和背景显示相同的文件名，保留组合字符和表情 | `TestTableNameKeepsGraphemesAndReusesBackdrop` |
| 终端输入 | 确认候选词不触发重连，切走或最小化后释放按键和绘制数据，保留后台输出 | `TestUnmountReleasesInputAndRetainsHiddenOutput` |
| 会话与弹窗 | 旧连接的退出回调不能改动新连接，旧弹窗的退场不能关闭新表单 | `TestExitDuringReconnectDoesNotTouchReplacement`、`TestModalReplacementSurvivesPreviousExit` |
| 最大化与还原 | 其他分屏完全遮住后不因输出重绘，还原后可见后台内容并能重新取得焦点 | `TestMaximizedPaneSuspendsSiblingPaintUntilRestore` |
| 监控 | 底栏不复制历史。趋势随时间过期，释放内存或断开后不再读取旧快照 | `TestDisplaySnapshotTracksTimeRevisionAndDetach`、`BenchmarkMonitorDisplay` |
| 更新和退出 | 变更更新源后不安装旧包，保存失败后保留可用窗口 | `TestManagerConfigChangedCancelsDownloadAfterViewingProgress`、`TestQuitAttemptKeepsWindowUsableOnSaveFailure` |
| MCP | 区分审批等待与执行耗时，核对审计详情和文件事件 | `TestAuditTimingsSeparateMultipleApprovals`、`TestAuditPayloadAndFileSummaries` |
| 协议与输入 | 使用临时服务验证 SSH、文件传输、网关及中文组合输入 | `protocol`、`TestSSHPaneComposition` |

## 结果与复测

每次运行会打印 `.cache/gate/` 下的报告路径。`result.json` 记录版本、工作区状态、测试数量、耗时、失败与暂缓项目。集成测试未发现用例或存在跳过项时，该层失败。`coverage.json` 按测试层统计 Go 生产代码语句覆盖率，剔除测试驱动和生成文件。各层包含的包不同，百分比不能直接相加。

协议测试为每轮分配独立的本地 Docker 服务和临时目录，退出时按运行编号回收。用 `mise run fixtures -- --help` 查看单独运行测试环境的方法。请勿把临时目录中的测试数据打包进报告。

离屏测试能验证布局与状态。系统输入法候选窗、真实鼠标命中、跨屏缩放和实际呈现时间仍需前台验证。优化动画前，先在相同机器、刷新率、窗口和负载下重复测量同一版本，再交替测试两个版本。结合首次呈现延迟、帧间隔 P95、最长间隔和最终位置判断，波动范围内的帧率差异不算提速。

## 发版前手工桌面冒烟清单（Windows / Linux / Intel Mac）

在把草稿或预览版转为正式发布前，直接下载 CI 产出的安装包，在真实桌面环境（Win11 ARM64 VM、局域网 Win11 x64、Ubuntu Desktop VM 与 macOS）各花约 5 分钟核对以下 8 项：

1. **安装与首次启动**：`.dmg` / NSIS `.exe` / `.deb` / `.rpm` 正常安装，无缺库报错、无意外崩溃。
2. **显示与 GPU**：150%/200% 高分屏清晰无模糊，窗口缩放/最大化正常，Direct3D/OpenGL/Wayland/X11 无花屏。
3. **输入法与快捷键**：中文 IME 候选框在终端和表单里提交正常，复制粘贴与平台快捷键（`Cmd`/`Ctrl`）符合直觉。
4. **SSH 与文件传输**：密码/私钥登录、分屏终端、SFTP 上传下载及暂停/恢复/取消均正常，无权限或残留文件锁错误。
5. **RDP 与 VNC**：远程桌面正常出图、窗口调整大小与剪贴板同步正常，断开后无残留异常。
6. **拓展功能启停**：在「设置 → 拓展功能」开启任一拓展（WireGuard/Tailscale/EasyTier/ZeroTier/JumpServer）可按需加载；关闭后活跃会话立即断开且绝不静默回退直连。
7. **托盘与退出生命周期**：后台驻留/托盘恢复与正常退出后无孤儿进程，重启能正常解锁 Vault 与恢复工作区。
8. **原地覆盖更新**：检查更新能命中对应目标清单（Universal macOS 命中 `update-darwin-universal.json`），覆盖升级后原有数据与配置完整保留。
