# Burrow iOS（预留）

本目录为未来原生 iOS 客户端（Swift / SwiftUI / Metal）预留。

## 规划中的架构边界

- **业务逻辑与传输层**：未来通过独立 `bridge/` Go 模块编译为 `BurrowCore.xcframework`，仅调用 `core/app` 与 `core/domain`。
- **终端渲染**：原生集成 `GhosttyKit.xcframework` + Metal，消费 `core` 输出的原始 PTY 字节流与尺寸变更事件。
- **远程桌面（RDP / VNC）**：由 `core` 解码脏矩形 RGBA 帧，iOS 直接将像素上传至 Metal 纹理。
- **原生库链接**：静态链接打入 `.xcframework`（遵循 iOS 禁止运行时动态加载第三方 `dylib` 的限制）。
- **用户态网关**：WireGuard、Tailscale、EasyTier、ZeroTier 均在应用进程内以用户态拨号运行，无需申请系统 VPN 扩展。
