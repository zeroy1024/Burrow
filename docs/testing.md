# Testing Burrow

[English](testing.md) · [简体中文](testing.zh.md)

Burrow uses a **four-layer cross-platform verification model**:

1. **CI multi-architecture matrix** ([check.yml](../.github/workflows/check.yml), [package.yml](../.github/workflows/package.yml)): PRs check the 3 primary runners (`ubuntu-24.04`, `macos-15`, `windows-latest`) plus Go cross-compilation for the remaining 3 targets (`darwin/amd64`, `windows/arm64`, `linux/arm64`); `main`, `v*` tags, and manual runs expand to all 6 native CPU runners (`+ ubuntu-24.04-arm`, `macos-15-intel`, `windows-11-arm`) with real-library `TestOpenSSL` checks and headless Linux Xvfb startup smoke (`tools/check/linux_smoke.py`). Native libraries, OpenSSL static libraries, and Go caches are reused across runs by exact input fingerprints.
2. **Local Mac + Docker/Kiri + VM smoke**: Use `mise run check` / `mise run gate` on macOS, `mise run linux-docker` for local Linux `arm64`/`amd64` native library builds, tests, `.deb`/`.rpm` packaging, Xvfb smoke, and optional `--vnc` desktop preview, plus the manual release checklist below on real Windows and Linux desktop VMs/hosts.
3. **Optional private self-hosted runners**: For heavy real-device regressions (such as local Windows 7/11/Server 2008/2012 RDP labs or animation measurements), attach self-hosted runners only to `main`, release tags, or manual `workflow_dispatch` — **never** run untrusted public PRs on private self-hosted runners.
4. **Pre-release preview channel**: Publish draft/pre-release previews first and dogfood in-place updates before promoting to stable.

Run `mise run gate -- --plan` in the repository root to preview the local gate plan. The default runs background tests only. Foreground tests use the current Mac's keyboard, pointer and windows.

Unit and offscreen tests for [remote sessions](remote-sessions.md) run in the background gates. Run the [P0 probes](../test/remote_p0/README.md) and [desktop and JumpServer suites](remote-sessions-validation.md) separately. With a local libzt test build, use `mise run gate -- --zt-loopback .cache/mesh/zt-test/lib/libzt.dylib` to isolate the two mutually exclusive mesh test modes.

## Select tests

| Purpose | Command | Requirements |
| --- | --- | --- |
| Core and offscreen desktop interactions | `mise run gate core mygo` | Go and MyGo native libraries |
| Network protocols and terminal input | `mise run gate protocol mygo-integration` | Docker, Go and MyGo native libraries |
| All background tests | `mise run gate` | Same as above |
| Preview background checks for a commit range | `mise run gate -- --base origin/main --plan` | Git |
| Check committed changes in the background | `mise run gate -- --base origin/main` | Clean HEAD and Docker |
| Desktop interactions and MCP approvals | `mise run gate foreground native mcp` | macOS desktop, Accessibility permission and Docker |
| Animation presentation | `mise run gate foreground perf` | macOS desktop and Docker |
| Local Linux arm64/amd64 build, test, package & Xvfb smoke | `mise run linux-docker -- --arch arm64` (or `amd64` / `all`, add `--mesh` or `--vnc`) | Docker / Kiri |
| Full release validation | `mise run gate -- all --tag vX.Y.Z` | Substitute the release version. Includes all background and foreground suites. |

Without a commit range, commands test the working tree. Range checks verify the checkout and HEAD before and after execution. Documentation-only changes still go through repository checks. Previewing the plan requires neither containers nor a desktop session.

## Acceptance checklist

| Area | Expected behavior | Test entry points |
| --- | --- | --- |
| Core boundaries | Shared code and tests stay independent of MyGo. The application layer stays independent of the MCP transport. | `TestHeadlessCoreZeroMygo`, `TestAppDoesNotDependOnMCPTransport` |
| Hosts and gateways | Renaming retains valid facts, changing targets discards stale facts, and blank usernames leave previous authentication settings intact. | `TestSiteFactsFollowTheTestedTargetOnly`, `TestAuthenticatedSOCKSRequiresUsernameBeforeChangingCredentials` |
| Editing | Selecting another private key clears pending edits for the previous one. | `TestSwitchingDraftKeyDiscardsPendingPassphraseEdit` |
| Terminal layout | Grids stay stable during drags, reflect the release position and recover after reversing a monitor transition. | `TestDividerReleaseAndMonitorReversalRestoreBothPanes` |
| Files | Late previews respect the active tab and editor. A second close preserves the tab awaiting confirmation. | `TestLateLinkPreviewRespectsCurrentTabAndDialog`, `TestCloseTabPreservesExistingConfirmationAndRename` |
| File reveal and selection | Only the requested hidden file appears. A missing target clears the selection. Shift retains the last Command-click anchor. | `TestHiddenFilesPersistAndRevealOnlyTheSelectedTarget`, `TestFileTableKeyboardAndRangeAfterCommandDeselect` |
| File names | Rows and backdrops preserve combining marks and joined emoji while resizing. | `TestTableNameKeepsGraphemesAndReusesBackdrop` |
| Terminal input | Confirming marked text leaves reconnect alone. Hiding or minimizing releases held inputs and drawing state while output continues. | `TestUnmountReleasesInputAndRetainsHiddenOutput` |
| Sessions and dialogs | An old exit leaves a new connection or replacement draft intact. | `TestExitDuringReconnectDoesNotTouchReplacement`, `TestModalReplacementSurvivesPreviousExit` |
| Zoom and restore | Fully covered panes keep receiving output without requesting redraws. Restoring them recovers output and keyboard focus. | `TestMaximizedPaneSuspendsSiblingPaintUntilRestore` |
| Monitoring | Footers skip history copies. The panel respects expiry, memory trims and detach. | `TestDisplaySnapshotTracksTimeRevisionAndDetach`, `BenchmarkMonitorDisplay` |
| Updates and quit | Changing the update source invalidates the previous download. Failed saves leave a usable window. | `TestManagerConfigChangedCancelsDownloadAfterViewingProgress`, `TestQuitAttemptKeepsWindowUsableOnSaveFailure` |
| MCP | Distinguish approval wait from processing time, recover stored details and summarize file events. | `TestAuditTimingsSeparateMultipleApprovals`, `TestAuditPayloadAndFileSummaries` |
| Protocols and input | Disposable services exercise SSH, transfers, gateways and Chinese composition. | `protocol`, `TestSSHPaneComposition` |

## Reports and comparisons

Each run prints a report path under `.cache/gate/`. The `result.json` file records the revision, working tree state, test counts, durations, failures and deferred suites. Empty or skipped integration runs fail the gate. The `coverage.json` file reports Go statement coverage per suite, excluding test drivers and generated files. Each suite measures a different set of packages, so keep those percentages separate.

Each integration run uses local Docker services and a temporary directory. Cleanup selects the run by ID. See `mise run fixtures -- --help` for running the fixtures independently. Keep temporary fixture data out of reports.

Offscreen checks cover state and layout. Verify system input methods, pointer hit testing, display scaling and presentation timing in the foreground. Before comparing animations, repeat the same build under matching machine, refresh rate, window and load conditions. Alternate builds and compare first presentation delay, P95 and worst frame intervals, and final positions. Treat differences within normal variation as inconclusive.

## Pre-release manual desktop checklist (Windows, Linux, Intel Mac)

Before promoting a release from draft/preview to stable, run the published installer on a real desktop session (Windows ARM64 VM, Windows x64 host, Ubuntu Desktop VM, and macOS) and verify:

1. **Install & launch**: Installer/package installs cleanly (`.dmg` / NSIS `.exe` / `.deb` / `.rpm`), app launches without missing libraries or SmartScreen/Gatekeeper surprises beyond documented self-signing.
2. **Display & GPU**: Main window renders crisply under 150%/200% HiDPI scaling, window resize/maximize works cleanly, and Wayland/X11 or Direct3D shows no artifacts.
3. **Input & shortcuts**: Chinese IME composition commits cleanly in terminals and forms; copy/paste and platform shortcuts (`Cmd`/`Ctrl`) work as expected.
4. **SSH & SFTP**: Password/key login, split terminal pane, SFTP upload/download and resume/cancel complete without leftover lock or permission errors.
5. **RDP & VNC**: Remote desktop connects, renders first frame, handles resize and clipboard, and disconnects cleanly.
6. **Extensions**: Enabling an optional extension (e.g. WireGuard/Tailscale/EasyTier/ZeroTier/JumpServer) lazy-loads cleanly; disabling disconnects active sessions without falling back to `direct`.
7. **Tray & lifecycle**: Closing to tray/background (when enabled), reopening, and quitting leave no orphan processes and cleanly reopen the Vault on next launch.
8. **In-place update**: Checking for updates resolves the matching platform manifest (including `update-darwin-universal.json` for Universal macOS builds) and preserves existing data across upgrades.
