# Development and builds

[English](development.md) | [简体中文](development.zh.md)

## Environment and running

Install mise and run from the repository root. See [platform support](platform-support.md) for actual runtime acceptance by system:

```sh
mise install
mise exec -- go run .
```

[mise.toml](../mise.toml) pins the toolchain. Dependencies are pinned in [go.mod](../go.mod). The first run or build downloads the pinned native Ghostty VT libraries and caches them. `go run` uses the separate Burrow Dev data and credential namespace described under [data and credentials](storage.md).

## UI icons

Shared icon sources, licenses, and the UI API are documented with the [Lucide assets](../internal/uikit/icons/lucide/README.md).

The macOS menu bar uses [tray-template.svg](../assets/tray-template.svg), a monochrome Burrow mark with transparent terminal details. AppKit tints its black-and-transparent template for the menu bar appearance and selection. The embedded PNG is 72×72 pixels, displayed at 18×18 points; Windows and Linux use the app icon. After editing the SVG, regenerate the PNG with `mise exec -- uv run --script scripts/render-tray-icon.py`; uv supplies the pinned resvg renderer for this development command.

## Packaging

```sh
mise run build
```

This calls [scripts/build.py](../scripts/build.py), targeting the host OS/architecture by default. Multiple targets are supported:

```sh
mise run build -- --platform windows/amd64
mise run build -- --platform windows/amd64,windows/arm64
```

Targets are `darwin`, `windows`, and `linux` on `amd64` / `arm64`. Full macOS packaging must run on macOS using [scripts/build-macos.py](../scripts/build-macos.py): MyGo builds the app, pinned `dmgbuild==1.6.7` creates the DMG, and system `ditto` creates ZIPs. uv prepares compatible Python (3.10+) and script dependencies on first use.

Name, slug, version, and output directory come from [mygo.json](../mygo.json). For Apple Silicon the output includes:

```text
build/darwin-arm64/Burrow.app
build/darwin-arm64/burrow-<version>-arm64.zip
build/darwin-arm64/burrow-<version>-arm64.dmg
```

Windows builds produce a portable ZIP containing the executable, `ghostty-vt.dll`, and their runtime resources and licenses. ZIP compression applies to the archive. The executable and DLL are packaged as built.

```text
build/windows-amd64/Burrow.exe
build/windows-amd64/ghostty-vt.dll
build/windows-amd64/burrow-<version>-windows-amd64.zip
```

On Windows, MyGo prepares NSIS. Cross-building installers from macOS or Linux requires `makensis` on the host. Without it, the build reports the missing installer and still produces the executable and portable ZIP. The installer is named `burrow-setup-<version>-<arch>.exe`. MyGo also produces [signed update files](#in-app-updates) when given the update signing key.

macOS release packages use the fixed self-signed identity in [mygo.json](../mygo.json). The public certificate is [assets/signing/burrow-local.pem](../assets/signing/burrow-local.pem); the private key is managed by the default user Keychain. First use of a new key may require personal codesign authorization. Full packaging checks the identity first and fails if the original private key is missing, without generating another identity or falling back to temporary signing. Other build machines must import the same identity. See [macOS signing and unlock](macos-signing.md).

Build only the app bundle:

```sh
mise exec -- go tool mygo build -skip-dmg
```

`mygo.json` installs root `LICENSE` and complete `THIRD_PARTY_NOTICES.md` into app resources: `.app/Contents/Resources/` on macOS, beside the executable on Windows/Linux. After dependency license changes, run `python3 scripts/licenses.py` before building. GitHub CI checks the notice summary and packaged resources.

DMGs include an Applications shortcut for drag-to-install. macOS ZIPs retain the app bundle structure and resources. The app reports the version from its package metadata, or `dev` when run directly with Go.

## Existing checks

After changing UI copy, run `mise run i18n` and commit catalogs/generated output together. See [interface languages](i18n.md).

From the repository root:

```sh
mise exec -- go test ./...
MYGO_LOCALE=en mise exec -- go test ./...
mise exec -- go test -race ./...
mise exec -- go vet ./...
mise exec -- go build ./...
git diff --check
```

Use `gofmt -l` for a read-only check of changed Go files. Do not format unrelated work across the repository. After staging, run `git diff --cached --check` to include added files.

If a restricted environment cannot write the default Go build cache, use a task-specific directory, for example:

```sh
GOCACHE=/private/tmp/burrow-go-build mise exec -- go test ./...
```

Passing checks establish only the scope actually run. See [interpreting validation](limitations.md#interpreting-validation) for protocol, native window, and visual distinctions.

## GitHub CI

[Commit checks](../.github/workflows/check.yml) run on branch pushes and pull requests. [Packaging](../.github/workflows/package.yml) runs on a `v*` tag push or on a manual dispatch for an existing tag. The tag must match the version in `mygo.json`. A maintainer publishes the draft after reviewing the artifacts and the [release notes](#before-publication-and-release).

Configure the following repository Secrets under **Settings → Secrets and variables → Actions** for packaging:

| Secret | Contents |
|---|---|
| `MYGO_UPDATER_PRIVATE_KEY` | Contents of `mygo-update.key` from `mygo keygen`, which signs in-app updates |
| `MACOS_CERTIFICATE_BASE64` | Base64 of the encrypted PKCS#12 (`.p12`) export containing the fixed certificate and private key |
| `MACOS_CERTIFICATE_PASSWORD` | Export password for that `.p12` |

Export the original identity from the local Keychain instead of creating a certificate. See [signing and unlock](macos-signing.md) for export/storage requirements. Set the Base64 and password separately in Secrets, never code/logs. Configuring them entrusts the encrypted private key to GitHub and its build jobs and must be an explicit maintainer action. Ordinary branch/PR checks do not need them.

Restrict creation of `v*` tags on GitHub. The [packaging workflow](../.github/workflows/package.yml) imports the signing identity into a temporary Keychain.

### Before publication and release

GitHub Release notes must include a complete English section first, followed by the equivalent Simplified Chinese section. Keep changes, downloads, validation, and limitations consistent between both sections. Apply this order to every release.

- Update `mygo.json` and the corresponding [Changelog section](../CHANGELOG.md) in the same commit. [Repository checks](../scripts/repo_rules.py) validate the release version and notes. Run the [release gate](#protocol-and-native-e2e) before pushing the tag.
- Check the refs and files you intend to publish using the [secret-scanning workflow](../scripts/check-secrets.sh) as a reference. Review local stashes and internal refs and keep redacted scan results outside the repository.
- Manually review screenshots, binary assets, author emails, historical messages, and diagnostic publication scope. Regex scanning cannot prove they are nonsensitive. Do not publish SQLite databases, private keys, Keychain contents, or raw MCP audits as issue attachments.
- Enable private vulnerability reporting, Secret scanning / Push protection, and required main-branch checks in GitHub. Local files do not configure these repository settings automatically.
- Initially push only selected branches and required tags; avoid `--mirror` exposing internal refs. After checking GitHub results/artifacts, complete the English and Chinese notes in the draft Release the workflow created, with actual platform acceptance and signing status, then publish it manually.

### In-app updates

MyGo's updater reads signed archives, deltas, and manifests from GitHub Releases. Installed apps verify downloads with the Ed25519 public key shipped in `mygo.json`. [Repository checks](../scripts/repo_rules.py) verify public key continuity. Keep the update signing private key only in the maintainer's secret storage and the repository's `MYGO_UPDATER_PRIVATE_KEY` Secret.

- [The release job](../.github/workflows/package.yml) prepares or updates a draft with version-specific notes from [CHANGELOG.md](../CHANGELOG.md). It verifies the artifact set, uploads update manifests last, and rejects tags with an already-published Release.
- Publishing the draft decides the channel: keeping Pre-release offers it only to users on the Preview channel, and unticking it makes it a stable release offered to everyone.
- The Stable channel reads the manifest of the latest stable Release. The Preview channel reads the newest Release through the GitHub API, within its anonymous limit of 60 requests an hour per address. Deltas start from the latest stable release; previews download the whole archive.
- The GitHub mirror URL in Settings is only prefixed to `https://github.com/` download URLs and does not proxy the GitHub API. Downloads are still verified with the built-in public key.

A successful workflow is not acceptance of a cross-version upgrade. Replacement, relaunch, and data state after an upgrade need two consecutive versions run on each platform.

## CI job details

See the [commit workflow](../.github/workflows/check.yml) for its checks and the [package workflow](../.github/workflows/package.yml) for artifact checks and upload paths. The draft receives Windows NSIS installers, the macOS ARM64 DMG, and signed update files. ZIPs are local build outputs.

Cross-build/static checks from macOS/Linux include:

```sh
GOOS=windows GOARCH=amd64 mise exec -- go build ./...
GOOS=windows GOARCH=amd64 mise exec -- go vet ./...
```

Run the [Windows native acceptance checklist](platform-support.md#windows-native-acceptance) on Windows. Use separate [protocol and native E2E](#protocol-and-native-e2e) for Docker and macOS window acceptance.

## Protocol and native E2E

Run the gate against the clean commit you plan to push. Use the destination branch's current commit as the base. For example:

```sh
mise run gate -- --base origin/main
mise run gate -- --base origin/main --plan
```

Add `--tag` with the intended `v*` tag for release verification and all layers. `--plan` previews the required layers for the committed range. The [local gate](../scripts/gate.py) runs those layers in order. Native layers take keyboard focus and require an unlocked macOS session. GitHub CI runs its own [commit checks](../.github/workflows/check.yml). Use the local gate to verify the protocol, native window, and MCP layers required for the push.

For targeted runs, see the [protocol and native runbook](../dev/ssh-integration/README.md) or the [MCP runbook](../dev/mcp-integration/README.md) for fixtures, commands and coverage.

## Animation performance

Run `mise run animation-perf` on an Apple Silicon Mac with an unlocked graphical session. The task builds an isolated app, starts the Docker fixtures, and drives the native window for three repetitions by default. It uses keyboard focus while running. Pass `--scenario terminal-layout` to measure only the terminal layout group, or `--output` to choose an empty report directory. The [scenario list](../scripts/animation_perf_scenarios.py) also has a separate startup measurement in the runner.

`report.md` and `report.json` show actual presentation intervals, the longest gaps, and estimated missed refresh opportunities. The report counts submitted frames that did not appear and unchanged render attempts separately. Scrolling replays a series of wheel events. Terminal output sliding, scrollbar fading, monitoring shimmer and heartbeat, and transfer progress are measured during active animation. Shimmer and output sliding use their own cadence targets. A file drop measures the time until the file's queue row first appears in a presented frame. The isolated benchmark runs with system Reduce Motion disabled inside its test bundle. The optional `reduced-motion-toast` scenario turns on Reduce Motion in the test app. Use a fixed refresh mode to build and compare baselines on the same Mac and display mode. Pass `--baseline` to compare with a previous report. When the report detects missed opportunities, a separate MyGo frame-timing pass writes `slow-frame-breakdown.json`. Missing scenes or insufficient frame samples invalidate the measurement.

The [animation workflow](../.github/workflows/animation-perf.yml) runs automatically on updates to `main` and looks up the previous successful report for comparison. To enable it, provision Docker and GitHub CLI on a dedicated Mac with an interactive graphical session, register an ARM64 runner with the `burrow-animation` label, then set the repository variable `BURROW_ANIMATION_RUNNER=true`.

## Where to make changes

See [architecture and lifecycle](architecture.md) for ownership. Use the [theme generation workflow](theme-integration.md#edit-and-generate) for theme changes and regenerate the derived files. Documents describe current behavior. Record actual commits, environments, and scope with validation results. See [interpreting validation](limitations.md#interpreting-validation).
