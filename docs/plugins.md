# Official plugin architecture and delivery plan

[English](plugins.md) · [简体中文](plugins.zh.md)

Baseline `00626d5`. The design and delivery gates are followed by local measurements and outstanding release checks.

All seven official providers use the [V2 SDK](../sdk/README.md#official-providers). Existing installations and legacy packages remain supported. Only install packages from trusted sources. Burrow does not authenticate plugin publishers.

## Installation consent and activity

Settings → Plugins uses the same review for downloads, offline imports and local development packages. Review the manifest digest, version, permissions and scan results. Consent binds to the plugin ID and manifest including file digests. Changed content requires new consent even when the requested access is identical. Enabling or rolling back to a previously approved revision can reuse its own grant if access and scan findings have not expanded. Reinstallation after uninstall requires fresh consent.

A first install downloads the package once. Burrow stages verified files for up to five minutes while awaiting consent, then rechecks the manifest and file digests. Canceling, locking the vault or timing out clears the staging directory. Restart installation if the staged files or the corresponding catalog entry change.

Stable and preview channels track catalog timestamps independently. Switching channels preserves each plugin’s downgrade protection. If the local development catalog expires or becomes unreadable, installed plugins remain manageable. Rebuild the catalog and select Check for updates to retry.

Open Plugin permissions from the plugin menu to see declared access and the most recent host-observed use and rejection times. Activity is aggregated by plugin, saved on normal worker exit and cleared on uninstall. No input, passwords or clipboard data are logged. JumpServer SSH input is recorded after a successful write. A separate Burrow process reads imports from a read-only file handle, with a three-second timeout per file and a Go memory budget. If scanning fails the result is unknown. Imported symbols do not prove execution. Host-mediated calls and session events cannot reveal all native system calls.

Unauthorized RPC calls fail without a permission prompt. Connection credentials, certificate and MFA prompts still apply. Burrow runs plugins in separate processes without an OS sandbox. Native code can access files, networks and other resources available to the user. Permission checks and audit records cover only host interfaces and observable events.

## Product boundary

Keep SSH, SFTP/FTP, SSH and SOCKS5 hops, Vault, MCP and the native UI in the standard installation. Settings manages official extensions. Creation menus only expose enabled capabilities. Keep access to discovery, existing records and recovery. A missing capability blocks the requested route. Workspace restoration, background work and MCP may never silently install code or switch to a direct connection.

| Plugin | Capability | Process lifetime |
| --- | --- | --- |
| WireGuard | gateway.wireguard | Gateway lease |
| EasyTier | gateway.easytier | Gateway lease, private native library |
| ZeroTier | gateway.zerotier | Gateway lease, private libzt |
| Tailscale | gateway.tailscale | Gateway lease, private tsnet |
| JumpServer | asset.jumpserver | One site login, including KoKo and Lion |
| RDP | desktop.rdp | Local desktop session, private IronRDP library |
| VNC | desktop.vnc | Local desktop session, RFB and VeNCrypt |

No plugin requires installation of another plugin. Each carries its own runtime, never searches sibling installs and can be installed, upgraded, disabled and removed independently. A route can require multiple capabilities. A managed Windows asset behind Tailscale requires Tailscale and JumpServer only. Local RDP through WireGuard needs RDP and WireGuard. An overlay remains the first hop, optionally followed by SSH and SOCKS5.

## Ownership and transport

The domain defines identifiers and wire values. Infrastructure handles processes, streams and files. Services manage installation and leases. App injects capabilities, credentials, prompt handlers and constrained dialers into the existing services. The UI stays in the host. Keep configuration schemas, credential revisions, frozen routes and connection-pool sharing. Bind a process to a gateway identity, site login or desktop. Exit after final release. Delayed eviction needs evidence of benefit and must not interfere with key rotation.

The host owns Vault, certificates and prompts. Only send session-specific secrets after a successful plugin ID and protocol handshake. Never put them in arguments, environment, diagnostics or install records. Restrict identity writes to the source revision. Reject stale login callbacks and revoke leases on lock and shutdown. Keep experimental OAuth off. JumpServer can request connections only to the configured site and connector through the host. No direct asset dialing.

Use bounded length-prefixed JSON over inherited standard pipes for bidirectional control, cancellation and request IDs. Use separate authenticated local binary streams over private Unix sockets or user-restricted Windows named pipes. Preserve deadlines, flow control and cancellation. A control disconnect ends the instance and drains its streams. Bound stop times and prevent restart loops. Keep incremental desktop updates out of JSON. Preserve access epochs, input restrictions, clipboard grants, refresh, scan codes and metering.

## Installation and updates

Process isolation limits crashes. A manifest digest identifies content without establishing its provenance. Verify target, ID, protocol, version, size, digest and file names. Reject traversal, duplicate entries, symlinks and oversized extraction. Do not run scripts or arbitrary downloads. Publish validated immutable versions under the app data directory and switch the active record atomically. Prevent remote downgrade, revalidate before launch and retain the previous compatible verified version for explicit rollback. Keep settings and secrets on uninstall. Do not replace a live process in place.

Detect existing gateways, desktop profiles and managed sites on upgrade. Preserve records and expose missing requirements. Offer the same signed packages for offline use. Development and test catalog overrides must never be available in a production build through environment overrides. Check application dependencies and distributions for stale native resources. Check platform trust, update archives and license notices before release.

## Delivery gates

| Phase | Scope and checks |
| --- | --- |
| P0 | Tailscale process and gateway adapter. Exercise real process handshake, cancellation, failures, state persistence, reuse and cleanup. Benchmark size and IPC. |
| P1 | Package manager and settings. Test empty startup, corrupt or incompatible packages, rollback, lifecycle and active leases. |
| P2 | Migrate WireGuard, EasyTier and ZeroTier. Preserve DNS, credentials, node exclusivity, forwarding, chains and file transfers. |
| P3 | Migrate JumpServer authentication, MFA, authorization, tree, SSH and desktops. Test logout, invalidation, host routing and operation without either direct desktop plugin. |
| P4 | Existing configuration recovery, development builds, platform releases and offline distribution. Verify standard and optional artifacts separately. |
| P5 | Local RDP. Exercise certificate pinning, legacy TLS, NLA, reactivation, clipboard, input, refresh, metrics and shutdown. Test independent VNC installation, VeNCrypt, input, clipboard and resize. |

P0 targets at least 7 MiB saved by removing tsnet, under 1 ms additional local p95 latency and at most 5% file throughput loss. Measure the host and workers separately and together. Loopback does not qualify as a real network or cross-platform test. The initial isolation experiment reduced the executable from 44.04 to 35.65 MiB by removing tsnet alone. The measurements below use matched flags for the completed split.

## Installation, updates and migration

- **Settings → Plugins** offers All, Installed and Updates. Update checks and installs fetch the catalog directly from GitHub for the selected channel, respecting the system proxy setting. Only ZIP downloads use the configured mirror. Burrow checks each download against the size and SHA-256 in the GitHub catalog. Viewing local state and starting Burrow require no catalog request.
- Upgrading preserves profiles, gateways, JumpServer sites, credentials and workspaces. The first launch flags missing providers. The updater and plugin page also show affected capabilities. A failed connection reports missing or disabled plugins. After installation, retry the saved route manually. Existing authorization checks still apply.
- Disable keeps local files. Uninstall removes both installed versions and retains configuration, credentials and the downgrade guard. Use the relevant account or gateway controls to remove secrets or revoke a device. Active leases block updates, disabling, rollback and removal.
- Migration excludes executables. Obtain a signed package for the target platform or extract `burrow-offline-plugins-<version>-<target>.zip`. In **Import package**, select a single plugin ZIP. Each package stands alone.
- The application data directory contains `plugins/state.json` with version records, random slot names, sizes, enablement and anti-downgrade data. Validate all files in a private staging directory, then switch the activation record atomically. Check the file set and sizes at startup, recompute digests before launch, and revalidate rollback candidates. After validating the registry, startup removes interrupted downloads, partial extractions and unreferenced version directories. It preserves the current and rollback versions, symlinks and unrecognized files. No API accepts an arbitrary executable path.

## Implementation and builds

| Location | Responsibility |
| --- | --- |
| [Contract](../internal/domain/plugin/) | Closed IDs, capabilities, target names, packaging key, manifests and failure codes |
| [Transport](../internal/infra/pluginrpc/) | Handshake, constrained reverse dial, cancellation, terminal and desktop streams |
| [Manager](../internal/service/plugins/) | Validation, activation, rollback, live leases and crash recovery |
| [Application](../internal/app/plugins.go) and [settings](../internal/desktop/views/settings/plugins.go) | Admission checks, migration guidance, usage counts and localized controls |
| [Executables](../cmd/), [packaging](../tools/build/plugins.py) and [release workflow](../.github/workflows/package.yml) | Independent builds, platform signatures, signed packages, catalog and offline set |

Protocol 1 limits JSON control frames to 8 MiB and concurrent requests to 128 in each direction. The handshake timeout is 5 seconds. Closing the control pipe gives the process up to 3 seconds to exit. Sign-out invalidates a JumpServer login locally and preserves its route for up to 4 seconds to withdraw pending approvals. The host limits reverse dials to the site and connector origins. SSH transfers binary data. Desktop frames carry packed RGBA damage rectangles. Both ends check authorization generations and clipboard restrictions.

The host accepts plain JSON or the old envelope and ignores the signature. Packaging still emits signed envelopes for older hosts. App update signature verification is unchanged. Catalogs include issuance, expiry, archive names, sizes, SHA-256, platform, version and capability. Renew a catalog within six months. Installed compatible versions and signed individual offline packages remain usable after catalog expiry. The archive and total uncompressed data per plugin are each limited to 128 MiB.

```sh
mise run plugins:dev
mise run dev
mise run dev:plugins
mise run plugins:preview
mise run plugins:dev -- --only jumpserver tailscale
mise run build
mise run plugins:release -- --platform darwin --arch arm64
```

`mise run plugins:dev` writes seven signed packages to `.cache/plugins/dev`. `mise run dev` builds only the host and reads the local signed catalog on startup. Under Settings → Plugins, Install reads the local archive and Check for updates reloads the catalog. A changed archive digest at the same version also offers an update for manual installation. Uninstalling leaves the package available for reinstallation.

`mise run dev:plugins` combines the full build and launch. A build with `--only` lists just the selected packages in the catalog. If the directory does not exist yet, the app starts with the standard source. Restart after the first build. Plain `go run .` uses the standard source.

On macOS or Windows, `mise run plugins:preview` creates an isolated Burrow Plugins Preview. It starts with no plugins installed. Open Settings → Plugins to install any of the seven packages from its signed local catalog. Keep the app and companion data in their preview directory. The preview has its own application identifier, data directory and signing key. A standalone EasyTier or ZeroTier build prepares only the requested native library.

Regular development builds reuse `.cache/plugins/signing/workspace.seed`. Keep this seed private. The development public key only identifies the existing installation directory. If absent, the catalog path determines the namespace. Each existing development identity uses its own `plugins-dev/<public-key>/` registry. Partial rebuilds preserve other installations and their enabled state. The first switch to this layout or a new seed leaves old installations on disk without loading them. Previews and `--integration` packages still use ephemeral keys. Production builds ignore development overrides.

 Release packaging requires the existing update signing key and any required platform identity. The standard app and update archives exclude native staging files in `resources/<target>/`. Plugin artifacts go to `build/plugins/<target>/`. Publish packages before catalogs, then publish app update manifests. The release workflow targets macOS arm64 and Windows amd64 and arm64.

## Local verification

On 2026-12-18, macOS arm64 builds used the same MyGo version, Xcode, layered and legacy icons, and ad hoc signing. Bundle size sums the files in the app. Standalone executables used `-trimpath -ldflags="-s -w"`. Each empty `App.Boot` probe ran nine times in alternating order, sampling RSS about 200 ms after readiness. This excludes the GUI, sessions and worker processes.

| Metric | Before | Current |
| --- | ---: | ---: |
| macOS application | 64.20 MiB | 36.35 MiB |
| Standalone executable | 43.95 MiB | 32.44 MiB |
| Median empty core RSS | 21.77 MiB | 15.25 MiB |
| Local 64 B echo p95, two runs | 19–32 µs | 32–33 µs |
| Loopback bulk transfer, 1 MiB | 10.7–11.0 GB/s | 7.9 GB/s |
| Private Tailscale SFTP, medians from two runs | 13.64 / 13.57 MiB/s | 13.59 / 13.57 MiB/s |

Each SFTP run interleaved two batches per mode, with one warm-up and five measured uploads and downloads of 8 MiB each, checking content. Second-run startup was 285–304 ms in process and 311–312 ms with a worker. Peak local throughput still reflects extra copying. Two starts per node yielded the following RSS samples. Shared pages can count twice, and the test host retains allocations across cases. These numbers do not predict GUI peak memory.

| Node | Test host | Worker | Sum |
| --- | ---: | ---: | ---: |
| EasyTier | 18.61–24.16 MiB | 14.42–14.50 MiB | 33.11–38.58 MiB |
| Tailscale | 24.45–25.75 MiB | 28.55–29.16 MiB | 53.00–54.91 MiB |
| ZeroTier | 25.81 MiB | 15.23–17.09 MiB | 41.05–42.91 MiB |

The following macOS arm64 preview sizes, measured before the VNC split, are in MiB. Installed sizes sum all extracted files, including each runtime, manifest and notices.

| Plugin | Download | Installed |
| --- | ---: | ---: |
| WireGuard | 2.98 | 7.47 |
| EasyTier | 3.81 | 7.72 |
| ZeroTier | 2.43 | 5.63 |
| Tailscale | 7.99 | 19.99 |
| JumpServer | 3.07 | 7.29 |
| RDP | 7.02 | 16.32 |
| Total | 27.29 | 64.42 |

In that preview, with just JumpServer installed, the host and plugin total about 43.64 MiB. Installing every plugin brings the total to about 100.77 MiB before any rollback copies. Installing only the capabilities you use yields the largest savings.

The separate macOS arm64 VNC development package (0.1.20) measures 2.45 MiB compressed and 5.84 MiB extracted. Direct VNC uses the same host dialer and desktop stream as RDP. The host verifies VeNCrypt certificates before releasing credentials. Managed VNC uses Lion inside the JumpServer plugin.

- [Signed package tests](../test/e2e/plugins/run.py) install, start, restart and remove each real worker independently. They cover crashes, exclusivity, UI confirmation and reinstallation. Add `--wireguard` for Docker SSH and SFTP, migration, reuse and cleanup on lock.
- [Loopback tests](../test/e2e/mesh/run.py) support `--benchmark` for RSS, startup and SFTP. ZeroTier virtual TCP uses a separate loopback-enabled library. The background protocol gate passed 50 cases.
- [JumpServer](../test/e2e/jumpserver-integration/run.py) used a disposable Docker site with only JumpServer installed. Workspace tests covered groups, SSH, RDP and VNC input, resize, sign-out with a pending approval, Vault and fresh OTP. The lower-level suite also exercised clipboard, pause, termination, revocation and auditing.
- [Desktop tests](../test/e2e/desktop-integration/run.sh) used xrdp, VNC and SSH gateways. They verified missing-plugin behavior before dialing, four panes, mixed workspaces, pointer input and three reconnects per protocol. Additional cases exercised TLS alerts, resets, orderly EOF and legacy settings. Native decoding and authentication tests passed.
- In an offline Linux arm64 container we built IronRDP and used a signed catalog limited to WireGuard, Tailscale, JumpServer and RDP. Tests covered individual installation, start, stop, crash cleanup, removal and the settings UI. A real worker and native library verified four RDP TLS outcomes with a loopback fixture.
- Cross-builds covered Windows and Linux amd64 and arm64. Both Windows core previews passed architecture checks. Both architectures also produced individual WireGuard, Tailscale and JumpServer packages and an offline bundle. Native installation, trust and updates on target platforms and post-split reactivation on actual Windows servers still need verification. The eight-hour soak remains paused. No production signing or publishing took place.
