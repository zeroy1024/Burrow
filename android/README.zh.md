# Burrow Android（预留）

本目录为未来原生 Android 客户端（Kotlin / Jetpack Compose）预留。

## 规划中的架构边界

- **业务逻辑与传输层**：未来通过独立 `bridge/` Go 模块编译为 `burrow-core.aar`，仅调用 `core/app` 与 `core/domain`。
- **终端渲染**：由原生 JNI 终端渲染器直接消费 `core` 输出的原始 PTY 字节流与尺寸变更事件。
- **远程桌面（RDP / VNC）**：由 `core` 解码脏矩形 RGBA 帧，Android 直接将像素写入硬件表面。
- **原生库打包**：按 ABI（如 `arm64-v8a`）打包为 JNI `.so` 库随应用分发。
- **用户态网关**：WireGuard、Tailscale、EasyTier、ZeroTier 均在应用进程内以用户态拨号运行，无需依赖 Android `VpnService`。
