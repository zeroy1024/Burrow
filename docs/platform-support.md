# Platform support and acceptance

[English](platform-support.md) | [简体中文](platform-support.zh.md)

SSH, transfer queues, sessions, and persistence share implementations. Platform files and MyGo native interfaces isolate OS differences. Successful builds, startup, and functional acceptance are recorded separately.

## Downloads and verification

[Preview releases](https://github.com/zeroy1024/Burrow/releases) cover seven update targets. The updater selects the manifest for your platform and architecture, including Universal macOS builds.

| System | Packages | Verification scope |
|---|---|---|
| macOS 13+ | Apple Silicon, Intel and Universal DMGs | Self-signed without Apple notarization. Intel has a dedicated CI job. Check the UI and upgrades on hardware |
| Windows | x64 and ARM64 EXE installers | Unsigned. Native libraries are built and tested on each architecture. Verify installation, interaction and upgrades on Windows |
| Linux | x64 and ARM64 DEB, RPM and tar.gz | GTK 3 without WebKitGTK. Release builds check startup under Xvfb. Verify GPU, Wayland and tray behavior on a desktop |

Linux tray support also requires `libayatana-appindicator3` and an AppIndicator-compatible panel. See [First steps](getting-started.md) for the macOS and Windows popover.

[Commit checks](../.github/workflows/check.yml) cover six native architectures. The [package workflow](../.github/workflows/package.yml) defaults to a self-hosted Apple Silicon runner for building both slices, merging Universal and signing all three macOS builds. Override it with `BURROW_MACOS_RUNNER` or the manual release input. Windows DLLs are built natively on each architecture and packaged on Linux. See [Testing](testing.md).

## Local packaging

[Build the native libraries](mesh-gateways.md#building-from-source) from the repository root, then run `mise run build` for the current platform. macOS packaging checks the project signing identity by default. For local verification only, use `mise exec -- uv run --script tools/build/build-macos.py --sign -` for ad hoc signing. Local Windows builds also produce a portable ZIP. Use the EXE installer from public releases.

## Platform differences

- Windows uses ACLs for file permissions. Unix uses uid, gid and mode. See [file transfers](file-transfer.md) for overwrite and filename restrictions.
- SSH agent access uses a Unix socket on macOS and Linux and a local named pipe on Windows.
- Vault uses a private local key file for automatic unlock on each platform. Development and release data are separate. Read the [backup instructions](storage.md) before moving devices.
- Window controls, tray behavior and [shortcuts](session-settings.md#default-shortcuts) vary by platform. Linux windows stay opaque.

## Gateway verification

For isolated [extension](extensions.md) tests, run `python3 -B test/e2e/mesh/run.py` on macOS or use `mise run linux-docker -- --mesh` for Linux containers. See [mesh gateways](mesh-gateways.md) and [WireGuard](wireguard.md) for prerequisites and coverage. Verify external approvals and cross-device communication separately.

## Windows native acceptance

The following still require an actual Windows session; cross-compilation cannot replace them:

- Start the EXE or portable package; check DLL loading, scaling, window buttons, minimizing, and taskbar restoration.
- SSH password, plain/encrypted private key, agent, first trust, and changed-host-key rejection.
- Terminal input, IME, copy/paste, split focus, resize, and isolated pane closure.
- SFTP/FTP upload/download, new destination commit, overwrite and Keep both, permission/file-sharing errors, pause/resume/cancel, and recovery after quitting.
- Private key/staging ACLs, destination ACLs after overwrite, path replacement, reserved names, and unsupported filename errors.
- Vault auto-unlock and migration from Credential Manager, SQLite locks/WAL/private ACLs, normal shutdown, and offline restoration after restart.
- Installation, shortcuts, upgrade, uninstallation, and retained data using the generated installer.

Existing native E2E launchers use macOS `.app` bundles and an automation overlay; they have not been ported to Windows. Record the actual commit, OS version, architecture, and uncovered cases. See [interpreting validation](limitations.md#interpreting-validation).
