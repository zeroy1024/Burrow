<p align="center">
  <img src="assets/icon.png" width="88" alt="Burrow app icon">
</p>

<h1 align="center">Burrow</h1>

<p align="center"><a href="README.md">English</a> · <a href="README.zh.md">简体中文</a></p>

<p align="center"><strong>A native workspace for SSH terminals, port forwarding, file transfers, and server monitoring.</strong></p>
<p align="center">An SSH / SFTP / FTP / FTPS desktop app for everyday remote development and operations.</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-0A84FF" alt="MIT license"></a>
  <img src="https://img.shields.io/badge/status-developer_preview-64748B" alt="Developer preview">
  <img src="https://img.shields.io/badge/macOS-13%2B-64748B" alt="macOS 13 and later">
</p>

<p align="center">
  <a href="#features">Features</a> ·
  <a href="#screenshots">Screenshots</a> ·
  <a href="#get-started">Get started</a> ·
  <a href="#documentation">Documentation</a> ·
  <a href="SECURITY.md">Security</a>
</p>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/readme/ssh-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="docs/screenshots/readme/ssh-light.png">
  <img src="docs/screenshots/readme/ssh-light.png" alt="Burrow SSH workspace with a host catalog, two terminal panes, and server status" width="1424">
</picture>

<p align="center"><sub>Organize connections, work in terminals side by side, and inspect the current host.</sub></p>

## Features

- **SSH workspace**: tabs, grouped splits, movable and maximizable panes. Splits in one session share an SSH connection while each Shell runs independently. Supports passwords, plain and encrypted private keys, and SSH agent.
- **[SSH port forwarding](docs/session-settings.md#ssh-port-forwarding)**: set up local TCP forwards and SOCKS5 proxies with configurable listening addresses. Manage rules from the SSH title bar, with active rules tied to their SSH connection.
- **Connection gateways**: manage SSH / SOCKS5 / [WireGuard](docs/wireguard.md) exits and multihop routes for terminals, file transfers, and MCP. Set an app default or choose a gateway per connection.
- **Two-pane file management**: browse and transfer between local and remote directories over SFTP, FTP, and explicit or implicit FTPS. Search, create, rename, delete, and resolve name conflicts.
- **Transfer queue**: upload and download files or directories with concurrency, pause, resume, cancellation, and retry. Tasks are isolated by file tab and can be restored offline after quitting.
- **Server monitoring**: inspect Linux CPU, memory, network, processes, and host information. Root disk capacity is available when the server provides the required SFTP capabilities. Sampling continues in the background while the SSH connection is active, and trend charts mark sampling gaps.
- **Local MCP service**: expose authorized SSH and file operations to trusted clients over Streamable HTTP, with access keys, connection and capability grants, access policies, manual approval, operation auditing, and a live read-only view of each agent's commands and output.
- **English and Chinese UI**: choose English, Simplified Chinese, or the system language. App-owned menus, dialogs, queued notifications, and accessibility labels follow language changes; dates and times use the app language and system regional formats. User content and remote output retain their original text.
- **Personal settings**: light and dark appearance, terminal colors, fonts, cursor, and shortcuts. Vault encrypts passwords, managed private keys, and saved key passphrases.

Built in Go with [MyGo](https://github.com/egoist/mygo), with a terminal powered by [Ghostty VT](https://github.com/ghostty-org/ghostty).

## Screenshots

These screenshots use the app's native UI with fictional hosts, files, metrics, and tasks. They demonstrate the interface only. The SSH image follows the GitHub page theme. Current images show the Chinese UI; they do not establish English layout acceptance.

### File management and transfers

Browse local and remote directories side by side, with transfer progress and status in one queue.

![Burrow file transfer view with local and remote panes and sample running, paused, and completed tasks](docs/screenshots/readme/files.png)

### MCP authorization and auditing

Under **MCP → Access policies**, choose whether to allow, require approval for, or deny SSH commands and file operations by key and connection. Key grants and local directory limits always apply. Deny takes priority over approval, and approval over allow. Unmatched requests follow the key's grants. Existing blocking policies still deny matches.

The desktop app shows the command or file operation for one-time approval. Uploads and downloads check both ends, so a directory transfer can prompt for multiple paths and actions. Closing the dialog, denying the request, or timing out stops the operation. Each prompt waits up to two minutes or until the call expires, whichever comes first. Use **View matching audit records** to review outcomes. File policies cover MCP file tools only. Review SSH commands separately for file access.

![Burrow MCP view showing local service status, access keys, access policies, and audit records](docs/screenshots/readme/mcp.png)

## Get started

Burrow is a **0.x developer preview**. Packages and release notes are available on [GitHub Releases](https://github.com/zeroy1024/Burrow/releases). You can also run it from source.

| Platform | Current status |
|---|---|
| macOS Apple Silicon | Primary development platform; macOS 13+; APP / DMG / ZIP build entry points |
| Windows x64 / ARM64 | Cross-compilation and installer builds are integrated; native startup, installation, upgrades, and uninstallation await acceptance |
| macOS Intel / Linux | Build targets are retained; runtime and desktop integration are not fully verified |

See [platform support](docs/platform-support.md) for the validation scope. Current macOS releases use self-signing and are not notarized by Apple; Windows binaries and installers are unsigned.

### Run from source

Install [mise](https://mise.jdx.dev/), then run from the repository root:

```sh
mise install
mise exec -- go run .
```

The first run may download native terminal libraries. Development builds use a separate data directory. Create an SSH session, choose **Save and Connect**, and verify the host fingerprint on the first connection. See [first steps](docs/getting-started.md).

### Development and packaging

Run `mise run build` to package for the current platform, `mise run i18n` after locale updates, and `mise run gate -- --base origin/main` before pushing (tasks are defined in [mise.toml](mise.toml) and [.github/workflows/check.yml](.github/workflows/check.yml)). A version tag triggers [.github/workflows/package.yml](.github/workflows/package.yml) to prepare a draft GitHub Release for a maintainer to publish.

## Data and connections

- Passwords, managed private keys, and saved passphrases are encrypted in SQLite. Automatic unlock uses a private local key file on every platform; optional app password unlock is available. Connection addresses, paths, audit records, and other database metadata are not encrypted as a whole.
- Deleting a saved host or site closes its associated saved sessions. Remote file operations are performed separately on the file page.
- Workspace and transfer restoration stays offline. It does not log in or resume transfers automatically. Forced termination or power loss may lose the latest progress.
- MCP can execute remote commands and read or write files within its grants. Give keys only to trusted clients. Commands and output may contain sensitive data; redact diagnostic material before sharing it.

See [data and credentials](docs/storage.md) and [known limitations](docs/limitations.md). Report vulnerabilities privately using [SECURITY.md](SECURITY.md).

## Documentation

| Topic | Document |
|---|---|
| First steps | [docs/getting-started.md](docs/getting-started.md) |
| Platform support | [docs/platform-support.md](docs/platform-support.md) |
| Sessions, gateways, and settings | [docs/session-settings.md](docs/session-settings.md) |
| WireGuard gateways | [docs/wireguard.md](docs/wireguard.md) |
| File management and transfers | [docs/file-transfer.md](docs/file-transfer.md) |
| Terminal and color schemes | [docs/terminal-themes.md](docs/terminal-themes.md) |
| Server monitoring | [docs/monitoring.md](docs/monitoring.md) |
| Data and credentials | [docs/storage.md](docs/storage.md) |
| Known limitations | [docs/limitations.md](docs/limitations.md) |

Use [Issues](https://github.com/zeroy1024/Burrow/issues) to report problems or discuss suggestions.

## License

Burrow's own code is licensed under [MIT](LICENSE). Third-party code, native libraries, fonts, icons, and color schemes retain their own licenses. Full texts are in [third-party notices](THIRD_PARTY_NOTICES.md) and ship with the native app.
