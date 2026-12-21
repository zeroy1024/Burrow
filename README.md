<p align="center">
  <img src="assets/icon.png" width="80" alt="Burrow app icon">
</p>

<h1 align="center">Burrow</h1>

<p align="center"><strong>English</strong> · <a href="README.zh.md">简体中文</a></p>

<p align="center">
  <strong>A native SSH client with split terminals, file transfers, port forwarding, and live monitoring.</strong><br>
  Share selected connections with AI clients over local MCP and watch their commands run.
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
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/readme/en/ssh-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="docs/screenshots/readme/en/ssh-light.png">
  <img src="docs/screenshots/readme/en/ssh-light.png" width="1440" alt="Split SSH workspace with service logs on atlas-api, a database shell on atlas-db, and live metrics for the active host">
</picture>

<p align="center"><sub>Check API logs alongside database connections while tracking load on the active host. <a href="docs/screenshots/readme/en/ssh-light.png">Light</a> · <a href="docs/screenshots/readme/en/ssh-dark.png">Dark</a></sub></p>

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

Linux packages only require GTK 3 (no WebKitGTK). macOS is the primary development platform and is self-signed without Apple notarization. Windows installers are unsigned, and native runtime acceptance on Intel Mac, Windows, and desktop Linux is tracked separately in [platform support](docs/platform-support.md). See also the [changelog](CHANGELOG.md).

## Quick start

1. In the **SSH** sidebar, click **+**. Enter the host, port, and username. Choose a password, private key, or SSH agent for authentication.
2. Select **Save and Connect**. On the first connection, verify the host fingerprint through a trusted channel before accepting it.
3. Split a connected pane to open an independent shell over the same SSH connection. You can also drag a tab from another host into the workspace to view both side by side.

On Linux hosts, Burrow collects CPU, memory, network, and process metrics over the existing SSH connection. Sampling continues with the panel closed, so the charts already have history when you open it. Disconnecting clears the samples. Other systems show basic host information. See [server monitoring](docs/monitoring.md).

## Working in Burrow

The screenshots show the native macOS app built from this source tree. Hosts, command output, files, and metrics are sample data.

### Transfer files between local and remote directories

Right-click an SSH host and choose **Quick add to SFTP…** to reuse its address, authentication settings, and gateway. You can edit the new site independently. Burrow also supports FTP and both explicit and implicit FTPS.

Drag files or directories between panes to upload or download them. Each tab has its own list of transfers. Pause, resume, cancel, or retry individual jobs. Transfers continue while you work in the terminal.

![Local and remote file panes above a queue with an active upload, a paused transfer, and a completed download](docs/screenshots/readme/en/files.png)

### Follow an AI client's work on a server

Enable the [local MCP server](docs/mcp.md) and issue a separate key to each trusted client. Choose which connections it can use and whether it can run commands, read files, or write files. Watch commands and output in **AI sessions** and review past calls in the **Audit log**.

**The session viewer is read-only.** A client with SSH command access can change the remote system. MCP file policies govern the file tools and cannot restrict file access inside a command.

![The Release checks AI session inspecting containers, checking service health, and streaming logs on atlas-api](docs/screenshots/readme/en/mcp.png)

> Starting with v0.1.18, you can require confirmation for selected commands and file operations. Use [policy testing](docs/mcp.md#access-policies-and-approvals) to see which rules apply before a client acts.

### Reach a private network or forward a port

- **Gateways** control how Burrow reaches a host. Chain SSH jump hosts and SOCKS5 proxies out of the box. Enable the corresponding [extension](docs/plugins.md) to start a route with [WireGuard](docs/wireguard.md) or [EasyTier, ZeroTier, or Tailscale](docs/mesh-gateways.md) without installing a system VPN client. Terminals, transfers, and MCP use the same routing settings. Set a default or override it per connection. These gateways route only Burrow traffic.
- **[SSH port forwarding](docs/session-settings.md#ssh-port-forwarding)** lets a local app reach a service through an open SSH connection. For example, point a database client at `127.0.0.1:15432` to reach `atlas-db:5432` through `atlas-api`. You can also run a local SOCKS5 proxy. Forwarding stops when SSH disconnects.

<details>
<summary>View the gateway route and port forwarding screenshots</summary>

| Reach a host through SSH and SOCKS5 | Manage forwards in the SSH workspace |
| --- | --- |
| ![Route from this computer through West bastion and Atlas LAN to the target host](docs/screenshots/readme/en/gateway.png) | ![API, PostgreSQL, and SOCKS5 listeners and their status below the terminals](docs/screenshots/readme/en/forward.png) |

</details>

### Work in the background and customize the terminal

Closing the main window quits Burrow by default. Enable **Background running** in **Settings → General** to keep connections, transfers, and the enabled MCP server running. Unlocked credentials stay unlocked. From the macOS menu bar or Windows tray, you can jump to SSH and AI sessions, check transfers, or stop MCP.

Choose English, Simplified Chinese, or the system language. Customize terminal colors, fonts, cursor style, and keyboard shortcuts.

<details>
<summary>View terminal themes and the menu bar panel</summary>

<p align="center">
  <img src="docs/screenshots/readme/en/themes.png" width="74%" alt="Terminal settings with color schemes, fonts, and a preview">
  <img src="docs/screenshots/readme/en/tray.png" width="23%" alt="Menu bar panel showing MCP status, AI sessions, SSH latency, and transfer progress">
</p>

</details>

## Local data and recovery

- **Credentials** such as passwords, managed private keys, and saved passphrases are encrypted by the Vault before storage in SQLite. By default, a private key file on this computer unlocks the Vault. You can set an app password instead.
- **Connection addresses, paths, and audit metadata** are outside the Vault's encryption. Commands and output may contain secrets. Redact sensitive data before sharing screenshots, logs, or databases.
- **Restored workspaces and transfers** start offline. Reconnect or resume manually. A forced exit or power loss can lose recent progress. Deleting a saved host or site closes associated sessions and leaves remote files in place.

## Architecture

Burrow is written in Go as a multi-module workspace (`core/` + `desktop/`, with reserved `ios/` and `android/` shells). [The desktop entry point](desktop/main.go) brings the [desktop UI](desktop/internal) and optional [local MCP server](core/mcp) together in one process. [MyGo](https://github.com/egoist/mygo) powers the desktop UI and [Ghostty VT](https://github.com/ghostty-org/ghostty) handles terminal emulation. MCP clients send requests over Streamable HTTP. Both paths meet in the [application layer](core/app).

![Burrow architecture. The desktop UI and MCP server share an application layer, four services for hosts, connections, transfers, and monitoring, and network and storage adapters](docs/architecture.svg)

Consider a **file upload**. Dragging a file into a remote pane creates a [desktop job](core/app/transfers.go). An [MCP upload](core/app/mcp/backend.go) also checks the client's grants, directory scope, and policies. Both paths use the same [transfer queue](core/internal/service/transfer). Each job has an owner. An MCP client can only inspect or cancel jobs created with its key.

- The [MCP application module](core/app/mcp) handles authorization, approval, and auditing. The desktop uses its [management interface](core/app/mcpadmin) to manage keys and review requests.
- The [services](core/internal/service) manage the catalog, connections, transfers, monitoring, and remote desktops. The application layer coordinates them without cross-service imports.
- [Infrastructure](core/internal/infra) implements network protocols, local file access, SQLite storage, the Vault, and data migration. [Domain models](core/domain) describe connection profiles and workspace state. [Design packages](core/design) define UI and terminal themes.
- [Core](core/arch_test.go) and [desktop](desktop/arch_test.go) architecture tests enforce these boundaries. `core/` compiles with zero MyGo dependency, and the application layer has no dependency on the MCP HTTP adapter or SDK.

## Guides

| Task | Documentation |
| --- | --- |
| Install and connect | [Getting started](docs/getting-started.md) · [Platform support](docs/platform-support.md) · [Known limitations](docs/limitations.md) |
| Reach servers and private networks | [Sessions, gateways, and settings](docs/session-settings.md) · [WireGuard](docs/wireguard.md) · [EasyTier / ZeroTier / Tailscale](docs/mesh-gateways.md) |
| Work on a remote host | [Files and transfers](docs/file-transfer.md) · [Terminal themes](docs/terminal-themes.md) · [Server monitoring](docs/monitoring.md) |
| Manage access and local data | [MCP setup and approvals](docs/mcp.md) · [Data and credentials](docs/storage.md) |

Direct SSH, SFTP/FTP, RDP, and VNC are built in and always available. Enable optional built-in extensions (WireGuard, EasyTier, ZeroTier, Tailscale, and JumpServer) on demand under **Settings → Extensions**. See [Extensions](docs/plugins.md) and [Remote session setup](docs/remote-sessions-validation.md).

## Run from source

Install [mise](https://mise.jdx.dev/) and run these commands from the repository root.

```sh
mise install
mise run dev
```

Development builds use a separate data directory. Run `mise run plugins:dev` once to build all seven packages, then `mise run dev` to start the app. Install local packages under Settings → Plugins. Subsequent launches reuse the packages. Use `mise run dev:plugins` to rebuild and launch in one step. See [native prerequisites](docs/mesh-gateways.md#building-from-source).

- `mise run build` packages the app for the current platform. macOS builds bundle the precompiled layered icon [Assets.car](desktop/assets/Assets.car) (regenerate it from [AppIcon.icon](desktop/assets/AppIcon.icon) with Xcode 26+ `actool` when editing the layered icon) alongside a legacy `.icns` fallback for macOS 13+.
- `mise run i18n` regenerates and checks localization resources after edits.
- `mise run gate core mygo` runs the core and desktop tests without Docker or a foreground window.
- `mise run gate -- --base origin/main` runs the background checks for the committed changes. See the [testing guide](docs/testing.md) for integration and desktop checks.

See [mise.toml](mise.toml) and the [CI checks](.github/workflows/check.yml) for task definitions. Pushing a version tag triggers the [packaging workflow](.github/workflows/package.yml) to prepare a draft GitHub Release for maintainer review.

## Feedback and license

Use [Issues](https://github.com/zeroy1024/Burrow/issues) for bugs and suggestions. Report vulnerabilities privately through the [security policy](SECURITY.md).

Burrow's own code is available under the [MIT license](LICENSE). Third-party code, native libraries, fonts, icons, and themes retain their respective licenses. See the [third-party notices](THIRD_PARTY_NOTICES.md) bundled with the app.
