# Burrow 官方插件 SDK

[English](README.md)

## 桌面协议 SDK

[直连 VNC](../cmd/plugin-vnc/main.go) 使用 [sdk.ServeDesktop](session.go)。一个进程对应一个窗格。官方插件清单的 `sdk` 字段包含 V2 清单。宿主核对版本、入口和可执行文件摘要，在拨号前比对进程声明。旧安装包仍可通过原来的桌面接口启动。

1. 宿主提供一次性认证的两条流。第一条连接宿主选定的直连或网关路由。第二条传输画面及输入。插件不能指定新目标。
2. `Open` 只负责协商，返回后协商上下文立即失效。VeNCrypt 使用 `desktop.UpgradeTLS` 将证书链交给宿主核对，通过后才能请求一次密码。明文 VNC 密码认证没有证书。禁用认证时不能请求密码。
3. 实现 [DesktopDriver](desktop/stream.go) 的 Receive、Send 和 Close。通过 Display 发布脏矩形、光标和剪贴板，使用传入的会话上下文管理读取循环。Close 要能解除阻塞。
4. JumpServer 的 VNC 仍由 Lion 独立提供。

### 共享桌面帧

在 macOS 和 Linux 上，宿主可以给每个 V2 直连 RDP 或 VNC 插件进程传入独立的共享内存描述符。仅当映射成功时，插件才在打开会话的回复中设置 `Shared`。每个映射按最大帧尺寸预留 64 MiB 地址空间，内存页按需使用。宿主以只读方式映射。

插件通过显示流发送帧序号、尺寸和脏矩形。宿主按整帧行跨度复制变化区域，完成后返回对应序号的 `Ack`。等待确认时，插件使用可复用的备用缓冲区合并后续更新。键鼠、剪贴板、光标和控制消息仍走原有流。旧版宿主或插件、不支持的平台以及映射失败时继续通过显示流传输像素。JumpServer 会话的传输方式不变。

## 官方插件迁移

七个官方插件使用同一份 [V2 入口声明](contract/official.go)。宿主先验证包版本和文件摘要，再核对进程返回的插件 ID、类型和 API 版本。握手通过后才启用宿主回调。旧包必须使用旧握手，声明 V2 的包不能退回旧握手。

| 入口 | 插件 | 生命周期 |
| --- | --- | --- |
| [gateway.Serve](gateway/gateway.go) | WireGuard | 建立隧道、探测、并发拨号，最后一个租约释放后关闭 |
| [gateway.ServeMesh](gateway/mesh.go) | EasyTier、ZeroTier、Tailscale | 节点启动、登录状态、虚拟地址、身份回写与停止 |
| [site.Serve](site/worker.go) | JumpServer | 一个站点登录可复用多条终端和桌面流，登出撤销会话 |
| [sdk.ServeDesktop](session.go) | RDP、VNC | 每个窗格独立进程，宿主提供传输、证书确认和一次性密码回调 |

[双向 RPC](rpc/peer.go) 处理请求取消、并发上限和通道关闭。组网身份只经过当前节点的保存回调，持久化由宿主 Vault 处理。JumpServer 的反向拨号、MFA 和审批按站点和请求绑定。RDP 在宿主拨号前检查原生库，协商期间可查询 TCP 重置状态。

使用 `mise run plugins:dev` 生成官方插件开发包，运行 `mise run dev` 后在设置中安装或更新。
