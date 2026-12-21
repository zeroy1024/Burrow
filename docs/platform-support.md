# Platform support and acceptance

[English](platform-support.md) | [简体中文](platform-support.zh.md)

SSH, transfer queues, sessions, and persistence share implementations. Platform files and MyGo native interfaces isolate OS differences. Successful builds, startup, and functional acceptance are recorded separately.

## Current targets

| System / architecture | Builds and outputs | Native validation status |
|---|---|---|
| macOS arm64 | APP, DMG, ZIP, `update-darwin-arm64.json`; macOS 13 baseline | Full local unit/race, native library OpenSSL/mesh tests, and signed DMG packaging; tag CI runs on `macos-15` |
| macOS amd64 (Intel) | APP, DMG, ZIP, `update-darwin-amd64.json` | Cross-buildable from Apple Silicon; native runtime checks configured on `macos-15-intel` CI (remote execution recorded per release) |
| macOS universal | Fat Mach-O APP, `burrow-{v}-universal.dmg`, `update-darwin-universal.json` | Combines `darwin-arm64` + `darwin-amd64` slices via `lipo` and self-updates against `update-darwin-universal.json` |
| Windows amd64 / arm64 | Tag CI builds native DLLs on `windows-2022` and `windows-11-arm` (with native OpenSSL load tests) and packages NSIS installers on `ubuntu-24.04` | Native desktop GUI, installer/upgrade, and antivirus behavior still require manual release-checklist verification on real Windows hosts/VMs |
| Linux amd64 / arm64 | `.deb`, `.rpm`, `.tar.gz`, `install.sh`, `update-linux-{arch}.json` (GTK 3 only, `webview: false`) | Built and verified in Docker/Kiri and CI (`ubuntu-24.04` / `ubuntu-24.04-arm`) with shared-library checks and headless Xvfb GUI startup smoke; real GPU/Wayland/tray/keyring behavior requires a desktop Linux VM |

See [mise.toml](../mise.toml), [tools/build/build.py](../tools/build/build.py), and [tools/build/linux-docker.py](../tools/build/linux-docker.py) for build commands and local Docker workflows. GitHub release workflows build and test all 6 native runtime architectures in parallel, keep macOS signing secrets isolated to the single `macos` packaging job, and upload all 7 platform update manifests. Workflow configuration alone is not evidence of remote execution or desktop GUI acceptance; record real test results per release. See [Testing Burrow](testing.md).

## Integrated platform differences

- Local metadata isolates Unix uid/gid/mode and Windows ACLs without referencing nonexistent `syscall.Stat_t` fields.
- Windows private files are created with a protected DACL for the current account and SYSTEM. Existing staging files have access restricted before writing. Download overwrite copies and verifies the destination DACL first.
- Opens and renames use retained directory/file handles rather than check-then-rename for no-overwrite commits. Filename components are validated for the destination system.
- Agent authentication and detection use the same platform entry point: Unix socket or local Windows named pipe, preserving timeout, closure, and cancellation behavior.
- SQLite uses a pure Go driver. Windows data resides in `%LOCALAPPDATA%`, separate from caches. Development/release data and credential services are isolated.
- System credential access uses MyGo. Shortcuts, native window-button insets, and ordinary window closing are handled per platform.

Windows named pipes use pinned `go-winio v0.6.4`; its license appears in About. The main MyGo and Ghostty versions were not upgraded.

## Interface language validation

The current i18n change passed existing tests, race, English-environment tests, vet, local builds, and Windows amd64/arm64 cross-builds and vet. Catalog checks cover English/Chinese keys, arguments, and missed source text. This does not establish acceptance of native language switching, English layouts, system dialogs, or accessibility.

## Built-in mesh extension validation

Mesh gateways (`wireguard`, `easytier`, `zerotier`, `tailscale`) are built-in lazy-loaded [extensions](plugins.md). macOS arm64 runs loopback-isolated EasyTier, Tailscale, and ZeroTier checks via `test/e2e/mesh/run.py`, and Linux containers can run the same suite with `test/e2e/mesh/run.py --docker` or `mise run linux-docker -- --mesh`. External SaaS controllers and cross-host Windows/Linux desktop acceptance remain tracked per release. See [Mesh gateways](mesh-gateways.md) for build and test instructions.

## WireGuard validation

The user-space WireGuard change passed local Go builds/vet and Linux amd64 plus Windows amd64/arm64 cross-builds/vet. A loopback-only `-race` probe verified real PSK handshakes, IPv4/IPv6 TCP data, tunnel DNS, Allowed IPs, close/reopen, encrypted Vault storage, shared terminal/MCP/test leases, conflicting-identity rejection, and final-release cleanup. No native GUI or Windows/Linux runtime acceptance was performed. The implementation creates no OS TUN and does not configure OS routes, DNS, or firewall rules. See [WireGuard gateways](wireguard.md).

## Windows native acceptance

The following still require an actual Windows session; cross-compilation cannot replace them:

- Start the EXE or portable package; check DLL loading, scaling, window buttons, minimizing, and taskbar restoration.
- SSH password, plain/encrypted private key, agent, first trust, and changed-host-key rejection.
- Terminal input, IME, copy/paste, split focus, resize, and isolated pane closure.
- SFTP/FTP upload/download, new destination commit, overwrite and Keep both, permission/file-sharing errors, pause/resume/cancel, and recovery after quitting.
- Private key/staging ACLs, destination ACLs after overwrite, path replacement, reserved names, and unsupported filename errors.
- Credential Manager access, SQLite locks/WAL/private ACLs, normal shutdown, and offline restoration after restart.
- Installation, shortcuts, upgrade, uninstallation, and retained data using the generated installer.

Existing native E2E launchers use macOS `.app` bundles and an automation overlay; they have not been ported to Windows. Record the actual commit, OS version, architecture, and uncovered cases. See [interpreting validation](limitations.md#interpreting-validation).
