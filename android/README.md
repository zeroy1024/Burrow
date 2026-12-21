# Burrow Android (Reserved)

This directory is reserved for the future native Android client (Kotlin / Jetpack Compose).

## Planned Architecture Boundary

- **Business logic & transport**: Consumed via the future `bridge/` Go module compiled as `burrow-core.aar` against `core/app` and `core/domain`.
- **Terminal rendering**: Native JNI terminal renderer consuming raw PTY byte streams and resize events from `core`.
- **Remote desktop (RDP / VNC)**: `core` decodes dirty-rect RGBA frames; Android uploads frames to a hardware-backed surface.
- **Native libraries**: Packaged as ABI-specific `.so` libraries under JNI (`arm64-v8a`, etc.).
- **Userspace gateways**: WireGuard, Tailscale, EasyTier, and ZeroTier run in userspace inside the app process without requiring Android `VpnService`.
