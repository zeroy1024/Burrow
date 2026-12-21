# Built-in Extensions

[English](plugins.md) · [简体中文](plugins.zh.md)

Burrow ships all official protocols in-process with no separate plugin downloads, package signatures, or helper worker processes.

## Built-in Core vs. Optional Extensions

- **Always-on core capabilities**: SSH, SFTP/FTP, RDP, VNC, Direct transport, SSH jump hosts, and SOCKS5 proxies.
- **Optional extensions (Settings → Extensions, disabled by default on fresh installs)**:
  - **Tunnels & Networks**: WireGuard, EasyTier, ZeroTier, Tailscale
  - **Bastion & Managed Assets**: JumpServer

Optional extensions initialize lazily on first actual connection. When an extension is disabled:

- Active tunnels or JumpServer logins backed by that extension are disconnected immediately.
- Saved gateways, hosts, JumpServer sites, and Vault credentials are preserved.
- Routes requiring a disabled extension fail explicitly and **never silently fall back to a direct connection**, including when the global default gateway uses that extension.

## One-Time Upgrade Migration

When upgrading from earlier Burrow builds, Burrow performs a single versioned migration into `Preferences.EnabledExtensions`:

- If a legacy `plugins/state.json` exists: only extensions that were installed and enabled stay enabled; disabled or uninstalled plugins remain off while keeping saved configs. Official legacy slot directories under `plugins/` are cleaned up silently after migration.
- If upgrading from a pre-plugin database without `plugins/state.json`: extensions with existing gateways or JumpServer sources are enabled automatically.
- Fresh installs keep all optional extensions disabled by default.

## Unified Transport Layer

All business protocols (SSH, SFTP/FTP, RDP, VNC, JumpServer) acquire network connections through Burrow's unified `conn` transport layer, which shares a peer driver registry (`direct`, `wireguard`, `easytier`, `zerotier`, `tailscale`, `ssh`, `socks5`) on top of the scoped ref-counted connection pool. Application self-updates always connect directly and are not routed through user gateways.
