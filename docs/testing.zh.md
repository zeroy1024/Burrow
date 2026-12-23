# Burrow 测试指南

[English](testing.md) · [简体中文](testing.zh.md)

- [提交检查](../.github/workflows/check.yml)按变更范围运行。常规 PR 使用 `ubuntu-24.04`、`macos-26` 和 `windows-latest`，并交叉编译其余架构。主线和手动全检另有 Linux ARM64、Intel Mac 和 Windows ARM64 节点。纯文档改动跳过编译矩阵。
- 只改官网、展示截图或官网专用构建与测试时，PR 和主线推送只运行[官网工作流](../.github/workflows/pages.yml)。它会检查静态资源，并在浏览器中验证[交互演示](../test/e2e/website.html)。PR 不部署。涉及客户端代码或共用图标时，仍会运行提交检查。
- [发版流程](../.github/workflows/package.yml)生成七个目标的更新清单。macOS 默认使用自托管节点，不在该节点上执行外部 PR。Linux 对 DEB 执行 Xvfb 启动测试，对 tar.gz 检查运行库。
- 本地可用 `mise run linux-docker` 复验 Linux 包。发布前还需按文末清单在真实桌面验证安装、交互和升级。

在仓库根目录运行 `mise run gate -- --plan` 查看本地门禁测试计划。默认只运行后台测试；前台测试会使用当前 Mac 的键盘、鼠标和窗口，请在桌面空闲时运行。

[远程会话](remote-sessions.zh.md)的单元与离屏测试随后台门禁运行。[P0 原型](../test/remote_p0/README.zh.md)、[桌面与 JumpServer 联测](remote-sessions-validation.zh.md)另行启动。已构建测试版 libzt 的环境可以用 `mise run gate -- --zt-loopback .cache/mesh/zt-test/lib/libzt.dylib` 将两类互斥的组网测试分开执行。

修改桌面语言资源后，运行 `mise run i18n` 重新生成本地化代码并检查中英文完整性。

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
3. **输入法与快捷键**：中文 IME 候选框在终端和表单里提交正常，复制粘贴与平台快捷键（`⌘N` / `Ctrl+Shift+N`）符合直觉。
4. **SSH 与文件传输**：密码/私钥登录、分屏终端、SFTP 上传下载及暂停/恢复/取消均正常，无权限或残留文件锁错误。
5. **RDP 与 VNC**：远程桌面正常出图、窗口调整大小与剪贴板同步正常，断开后无残留异常。
6. **拓展功能启停**：在「设置 → 拓展功能」开启任一拓展（WireGuard/Tailscale/EasyTier/ZeroTier/JumpServer）可按需加载；关闭后活跃会话立即断开且绝不静默回退直连。
7. **托盘与退出生命周期**：后台驻留/托盘恢复与正常退出后无孤儿进程，重启能正常解锁 Vault 与恢复工作区。
8. **原地覆盖更新**：检查更新能命中对应目标清单（Universal macOS 命中 `update-darwin-universal.json`），覆盖升级后原有数据与配置完整保留。
