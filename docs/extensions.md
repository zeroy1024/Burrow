# Built-in Extensions

[English](extensions.md) · [简体中文](extensions.zh.md)

Turn on the features you need in **Settings → Extensions**. All protocols ship with Burrow.

## When to enable an extension

| Task | Setting |
| --- | --- |
| Direct SSH, RDP or VNC sessions and SFTP, FTP or FTPS transfers | Ready to use |
| SSH jump hosts and SOCKS5 proxies | Ready to use |
| Private networks over WireGuard, EasyTier, ZeroTier or Tailscale | Enable that protocol |
| Managed bastion assets | Enable JumpServer |

All five extensions are disabled on fresh installs. Once enabled, they load on first use. Turning one off immediately disconnects affected sessions and keeps settings and credentials. Connections that require it, including routes through the default gateway, fail explicitly without switching to a direct connection.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="screenshots/readme/en/extensions-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="screenshots/readme/en/extensions.png">
  <img src="screenshots/readme/en/extensions.png" alt="Example Extensions settings">
</picture>

See [WireGuard](wireguard.md), [mesh gateways](mesh-gateways.md) and [JumpServer](remote-sessions.md#configure-jumpserver) for setup.

## Upgrading

Migration runs once. If a legacy `plugins/state.json` exists, Burrow keeps only installed and enabled extensions on and cleans up known official plugin directories. Otherwise, it enables the extensions required by existing gateways and JumpServer sites.
