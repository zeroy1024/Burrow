# Testing Burrow

[English](testing.md) · [简体中文](testing.zh.md)

- [Commit checks](../.github/workflows/check.yml) depend on what changed. Regular PRs use `ubuntu-24.04`, `macos-26` and `windows-latest`, with cross-builds for the remaining architectures. Full checks on main and manual runs add Linux ARM64, Intel Mac and Windows ARM64. Documentation-only changes skip the build matrix.
- PRs and pushes to main that only touch the website, screenshots, or site-specific builds and tests run just the [Pages workflow](../.github/workflows/pages.yml). It checks the static assets and runs the [interactive demo tests](../test/e2e/website.html) in a browser. PRs never deploy. Changes to app code or shared icons still trigger commit checks.
- The [package workflow](../.github/workflows/package.yml) prepares seven update manifests. macOS packaging defaults to a self-hosted runner. Keep external PRs off this runner. Linux jobs launch the DEB build under Xvfb and check the tar.gz runtime libraries.
- Use `mise run linux-docker` to verify Linux packages locally. Before release, check installation, interaction and upgrades on real desktops using the checklist below.

Run `mise run gate -- --plan` in the repository root to preview the local gate plan. The default runs background tests only. Foreground tests use the current Mac's keyboard, pointer and windows.

Unit and offscreen tests for [remote sessions](remote-sessions.md) run in the background gates. Run the [P0 probes](../test/remote_p0/README.md) and [desktop and JumpServer suites](remote-sessions-validation.md) separately. With a local libzt test build, use `mise run gate -- --zt-loopback .cache/mesh/zt-test/lib/libzt.dylib` to isolate the two mutually exclusive mesh test modes.

After editing desktop language resources, run `mise run i18n` to regenerate localization code and check both languages.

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
