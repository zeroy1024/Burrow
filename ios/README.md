# Burrow iOS (Reserved)

This directory is reserved for the future native iOS client (Swift / SwiftUI / Metal).

## Planned Architecture Boundary

- **Business logic & transport**: Consumed via the future `bridge/` Go module compiled as `BurrowCore.xcframework` against `core/app` and `core/domain`.
- **Terminal rendering**: Native `GhosttyKit.xcframework` + Metal consuming raw PTY byte streams and resize events from `core`.
- **Remote desktop (RDP / VNC)**: `core` decodes dirty-rect RGBA frames; iOS uploads textures directly to Metal.
- **Native libraries**: Static linking into `.xcframework` (no runtime `dlopen` of third-party dylibs on iOS).
- **Userspace gateways**: WireGuard, Tailscale, EasyTier, and ZeroTier run in userspace inside the app process without requiring a system VPN extension.
