<p align="center">
  <img src="desktop/assets/icon.png" width="80" alt="Burrow app icon">
</p>

<h1 align="center">Burrow</h1>

<p align="center"><strong>English</strong> · <a href="README.zh.md">简体中文</a></p>

<p align="center">
  <strong>SSH terminals and RDP or VNC desktops, side by side.</strong><br>
  Connect directly or through JumpServer. Transfer files, monitor hosts and give AI clients access to selected connections.
</p>

<p align="center">
  <strong><a href="https://github.com/zeroy1024/Burrow/releases">Download preview for macOS, Windows, and Linux</a></strong><br>
  <a href="https://zeroy1024.github.io/Burrow/?lang=en">Website</a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="#architecture">Architecture</a> ·
  <a href="#guides">Guides</a> ·
  <a href="#run-from-source">Build</a>
</p>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/readme/en/mixed-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="docs/screenshots/readme/en/mixed-light.png">
  <img src="docs/screenshots/readme/en/mixed-light.png" width="1440" alt="SSH logs on the left and a service dashboard over RDP on the right">
</picture>

<p align="center"><sub>Follow API logs while checking service health on a Windows desktop. Screenshots use sample data and a simulated remote display.</sub></p>

- **Mix sessions.** Drag tabs together to view up to four panes. Organize hosts and file sites in up to three levels of groups.
- **Reach private networks.** Chain SSH jump hosts and SOCKS5 proxies, or connect through WireGuard, EasyTier, ZeroTier or Tailscale. Gateways route only Burrow traffic.
- **Work on servers.** Transfer files between two panes over SFTP, FTP or FTPS. Regular SSH sessions also support port forwarding and live Linux metrics.
- **Manage AI access.** Local MCP is off by default. Grant command and file access per client, require approval for selected actions and review the audit log.

## Download

Burrow is a **0.x developer preview**. Open **Assets** on [GitHub Releases](https://github.com/zeroy1024/Burrow/releases) and pick the installer for your processor. The `*` stands for the version number.

| Platform | Installer / Package |
| --- | --- |
| macOS 13+ · Apple Silicon | `burrow-*-arm64.dmg` |
| macOS 13+ · Intel x64 | `burrow-*-amd64.dmg` |
| macOS 13+ · Universal | `burrow-*-universal.dmg` |
| Windows · x64 | `burrow-setup-*-amd64.exe` |
| Windows · ARM64 | `burrow-setup-*-arm64.exe` |
| Linux · x64 | `burrow_*_amd64.deb` · `burrow-*-1.x86_64.rpm` · `burrow-*-linux-amd64.tar.gz` |
| Linux · ARM64 | `burrow_*_arm64.deb` · `burrow-*-1.aarch64.rpm` · `burrow-*-linux-arm64.tar.gz` |

Linux requires GTK 3 and works without WebKitGTK. macOS previews are self-signed and have no Apple notarization. Windows installers are unsigned. See [platform support](docs/platform-support.md) and the [changelog](CHANGELOG.md).

## Quick start

1. Click **+** in **Remote sessions**, choose SSH, RDP or VNC, then enter the address and credentials.
2. Choose **Save and Connect**. Verify any new host or certificate fingerprint through a trusted channel.
3. Drag another tab into the workspace to split it. Enable JumpServer and any private network gateways you need in **Settings → [Extensions](docs/extensions.md)** first.

<details>
<summary>See file transfers, gateways, AI sessions and the tray</summary>

| Dual-pane file transfers | Multi-hop gateways |
| --- | --- |
| <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/readme/en/files-dark.png"><source media="(prefers-color-scheme: light)" srcset="docs/screenshots/readme/en/files.png"><img src="docs/screenshots/readme/en/files.png" alt="Transfer queue"></picture> | <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/readme/en/gateway-dark.png"><source media="(prefers-color-scheme: light)" srcset="docs/screenshots/readme/en/gateway.png"><img src="docs/screenshots/readme/en/gateway.png" alt="Gateway route"></picture> |
| **Read-only AI sessions** | **MCP calls over the last 24 hours** |
| <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/readme/en/mcp.png"><source media="(prefers-color-scheme: light)" srcset="docs/screenshots/readme/en/mcp-light.png"><img src="docs/screenshots/readme/en/mcp-light.png" alt="AI sessions"></picture> | <picture><source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/readme/en/tray.png"><source media="(prefers-color-scheme: light)" srcset="docs/screenshots/readme/en/tray-light.png"><img src="docs/screenshots/readme/en/tray-light.png" width="320" alt="Tray activity chart and session summary"></picture> |

</details>

**Before granting access**, remember that the AI session viewer is read-only, but authorized SSH commands can change the remote system. File policies only cover MCP file tools. They cannot restrict file access inside commands.

## Local data and recovery

- **Credentials** such as passwords, managed private keys, and saved passphrases are encrypted by the Vault before storage in SQLite. By default, a private key file on this computer unlocks the Vault. You can set an app password instead.
- **Connection addresses, paths, and audit metadata** are outside the Vault's encryption. Commands and output may contain secrets. Redact sensitive data before sharing screenshots, logs, or databases.
- **Restored workspaces and transfers** start offline. Reconnect or resume manually. A forced exit or power loss can lose recent progress. Deleting a saved host or site closes associated sessions and leaves remote files in place.

## Guides

| Task | Documentation |
| --- | --- |
| Install and connect | [Getting started](docs/getting-started.md) · [Platform support](docs/platform-support.md) · [Known limitations](docs/limitations.md) |
| Remote desktops and managed assets | [SSH, RDP, VNC and JumpServer](docs/remote-sessions.md) · [Extensions](docs/extensions.md) |
| Reach servers and private networks | [Sessions, gateways, and settings](docs/session-settings.md) · [WireGuard](docs/wireguard.md) · [EasyTier / ZeroTier / Tailscale](docs/mesh-gateways.md) |
| Work on a remote host | [Files and transfers](docs/file-transfer.md) · [Terminal themes](docs/terminal-themes.md) · [Server monitoring](docs/monitoring.md) |
| Manage access and local data | [MCP setup and approvals](docs/mcp.md) · [Data and credentials](docs/storage.md) |

## Architecture

The [desktop app](desktop/) uses MyGo and Ghostty VT. It shares a [Go application layer](core/app/) and [agent tools](core/app/agenttools/) with the [local MCP server](desktop/internal/mcp/). This layer coordinates connections, transfers, monitoring, desktops and JumpServer. Protocols share gateway routing through [conn](core/internal/service/conn/). The mobile directories are placeholders.

![Desktop and MCP entry points, the app layer, six services, protocols and storage](docs/architecture.svg)

## Run from source

Install [mise](https://mise.jdx.dev/) and the [native build tools](docs/mesh-gateways.md#building-from-source). Run these commands from the repository root on first use or after native components change.

```sh
mise install
mise exec -- python3 -B tools/build/native.py
mise run dev
```

Development builds use a separate data directory. For later runs, use `mise run dev`. Run background checks with `mise run gate core mygo` and package with `mise run build`. macOS packaging requires [signing setup](docs/platform-support.md#local-packaging). See [testing](docs/testing.md) and [build tasks](mise.toml).

## Feedback and license

Use [Issues](https://github.com/zeroy1024/Burrow/issues) for bugs and suggestions. Report vulnerabilities privately through the [security policy](SECURITY.md).

Burrow's own code is available under the [MIT license](LICENSE). Third-party code, native libraries, fonts, icons, and themes retain their respective licenses. See the [third-party notices](THIRD_PARTY_NOTICES.md) bundled with the app.
