# 远程会话 P0 验证记录

[English](README.md) · [简体中文](README.zh.md)

2026-12-17，macOS arm64，Go 1.27.4，Cargo 1.100.1。对应[原始实施计划](../../docs/archive/remote-sessions-plan.zh.md)。**四条本地验证均通过。** 本页保留最初四个探针的证据边界。后续 Docker 联测见[历史结果](../../docs/archive/remote-sessions-results.zh.md)，现行步骤见[开发与验收](../../docs/remote-sessions-validation.zh.md)。

## 复验

在仓库根目录执行。需要现有 Go 环境、Rust 工具链和系统链接器。首次构建需获取 [Cargo.lock](../../native/rdp/Cargo.lock) 中的依赖。

```sh
sh test/remote_p0/run.sh -v
P0_COUNT=30 sh test/remote_p0/run.sh
```

[脚本](run.sh) 启用 remote_p0 标签，使用只读 Go 模块，单独构建 [IronRDP 工程](../../native/rdp/) 的 `probe` 特性。探针导出不随开发版或安装包分发。缓存及动态库在 `.cache/remote-p0/`。脚本面向 macOS 和 Linux，仅在 macOS 实测。缺少动态库时失败。测试使用环回 HTTPS、WSS 和内存连接，不读取生产凭据，也不访问实际资产。

## 已有证据

| 验证 | 实际运行 | 尚未证明 |
| --- | --- | --- |
| [IronRDP](../../core/test/remote_p0/iron_test.go) | purego 加载 [Rust cdylib](../../native/rdp/src/probe.rs)。真实 Burrow 网关池和 SOCKS5 客户端通过 net.Pipe 连接模拟对端。IronRDP 生成 X.224 请求、处理 HYBRID 响应，Go 校验 TLS，状态机到达 CredSSP 入口。拒绝错误主机名、传统 RDP 和仅 TLS，释放路由引用 | 没有执行 CredSSP 凭据交换、Windows 登录或真实跳板连接 |
| [密码登录](../../core/test/remote_p0/login_test.go) | 使用正式客户端向本地 HTTPS 站点认证并读取身份和组织。拒绝重定向与无权访问 | 实际 Core、MFA 和审批由 Docker 联测覆盖 |
| [Koko](../../core/test/remote_p0/koko_test.go) | 本地 WSS 协商 JMS-KOKO，模拟 CONNECT、创建终端、按键输入和中文输出。验证 [Luna 二进制封装](https://github.com/jumpserver/luna/blob/26afc7c96535a826ee75ed4f21d3b4d75466236f/ui/koko/composables/terminal/envelope.ts) 的长度、消息类型和终端 ID | 未验证真实入口、令牌、VT 接入、尺寸变化、心跳和审计 |
| [Lion](../../core/test/remote_p0/lion_test.go) | 本地 WSS 发送完整指令批次，验证 Unicode 长度、带分隔符的 JSON、旧式 png 指令、sync 回应，以及暂停、恢复、过期、恢复授权对粘贴判定的影响 | 未实现完整指令流、跨帧重组、图层、输入发送或真实 Lion 录像验证 |

IronRDP 位图和 Lion PNG 是独立构造的 2×1 红绿样本，均经 MyGo Bitmap.Update 和离屏渲染校验像素。该结果只验证像素格式和显示接口。未测真实首帧、GPU 上传、吞吐或延迟。模拟服务使用固定协议子集，不能推导部署兼容性。

Go 竞态检测连续 30 轮通过，覆盖上述四项。Rust Clippy 开启警告即失败并通过。仓库包分层、核心无 MyGo、App 无 MCP 传输依赖三项检查通过。未运行完整发布门禁。Go 竞态检测不覆盖 Rust 内部。

## 初始探针交给后续阶段的验收项

1. 用获准的 Windows 测试机验证直连和 SSH 跳板，检查证书信任、NLA、首帧、键鼠、尺寸变化和断开。记录 1080p、2K、4K 的帧时间、CPU 和内存。xrdp 只作补充。
2. 在获准的 JumpServer 实例验证账号密码、身份、组织、资产、MFA 和审批。不在记录中写入凭据、票据和带查询串的地址。
3. 使用同一测试站点分别验证 Koko SSH 和 Lion RDP/VNC，核对实际消息格式、输入和剪贴板策略、管理员暂停、撤权、终止、服务端审计和录像。未验证前不接入正式应用。
