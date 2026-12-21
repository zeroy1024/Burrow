# Remote session architecture and implementation plan

[English](remote-sessions.md) · [简体中文](remote-sessions.zh.md)

The design starts from the Go/MyGo tree at `fb36f59`. The exit criteria below remain the release targets. Local RDP, VNC and JumpServer SSH/RDP/VNC share the workspace. Local IronRDP, VNC and JumpServer are independent [optional plugins](plugins.md). See [setup and verification](remote-sessions-validation.md) for coverage and outstanding checks.

## Scope and routing

Extend the SSH workspace to support local and JumpServer SSH, RDP and VNC sessions. Preserve four-pane layouts, dragging, focus, maximization, SSH reuse, monitoring and file workflows. Keep Files, Gateways, MCP and Settings separate. Exclude bastion administration, databases, Kubernetes, Web apps, playback, device redirection, desktop automation and generic plugins.

A source controls discovery and authorization. A protocol describes the target service. A connector implements the wire format used by Burrow. A route determines how to reach the entry point. A surface receives terminal bytes or desktop frames.

| Source | Target | Connector and transport | Surface |
| --- | --- | --- | --- |
| Local | SSH | Existing SSH over TCP | Ghostty VT |
| Local | RDP | IronRDP plugin over TCP and TLS | Desktop |
| Local | VNC | Go RFB over TCP or TLS | Desktop |
| JumpServer | SSH | Koko over WSS | Ghostty VT |
| JumpServer | RDP or VNC | Lion extensions and Guacamole over WSS | Desktop |
| Future PVE console | VNC | Ticket and RFB over WebSocket, to verify | Desktop |

For a managed Windows connection, Burrow contacts authorized Core and Lion endpoints only. No direct connection to port 3389 or local IronRDP runtime is needed. The JumpServer site itself can use a WireGuard route.

## Dependencies and ownership

Keep [core](../core/arch_test.go) and [desktop](../desktop/arch_test.go) layer checks intact. Add packages as needed and register each one. L2 services cannot import each other. L3 App obtains network leases and passes constrained dialers into services.

| Layer | Responsibilities |
| --- | --- |
| L0 Domain | asset references, remote state, policy, input and display values, local profiles and the generic workspace tree |
| L1 Infra | sshclient, rdp, vnc, jumpserver HTTP, koko, guacamole, lion. Keep JMS extensions outside the Guacamole parser |
| L2 Service | catalog for local edits, conn for SSH and gateways, jumpserver for identity and authorization, remotedesktop for runtime and frame ownership |
| L3 App | aggregate sources, resolve targets, coordinate approvals, network leases, cancellation, recovery and active handles |
| L4 Desktop | extract panes and terminal rendering incrementally from views/ssh, add desktop and source-specific views |

Local sessions keep the existing profile ID or temporary Endpoint. Preserve empty protocol as SSH. Make SSH, RDP, VNC and file settings mutually consistent in [defaults](../core/domain/profile/endpoint.go), [forms](../core/app/sites.go), [catalog](../core/internal/service/catalog/service.go), import/export and MCP filters. Managed references carry source, identity, organization and asset IDs plus protocol and the selected managed account ID. Names are display-only.

Expose paged node listing, search and asset resolution. Keep managed assets read-only and cache them in memory by identity and organization. Discard stale results on account switches. Read favorites from Core and scope recent assets to the current login. Revalidate before connecting.

## Opening and closing a pane

1. Resolve the asset and freeze its route. Select an allowed account, complete login and approval where required, and build a single-attempt plan. The UI supplies initial size and preferences. It never receives ticket-bearing URLs or native pointers.
2. Acquire a dialer and release function through [AcquireGatewayDialer](../core/internal/service/conn/gateway.go#L508). Handle direct routes explicitly. Isolate API pools by site, identity, route and trust configuration. Never silently fall back to direct dialing.
3. Local SSH keeps TerminalGroup with one shell per split. Desktop connections and managed WebSockets are independent per pane. Each managed split and reconnect needs fresh authorization.
4. Keep PaneID stable across reconnects. Issue a new SessionID per attempt and track remote identifiers separately. Report resolving, authentication, approval, connecting, active, paused, closing, disconnected and failed states as applicable. Ignore stale callbacks while still releasing their resources.
5. Deny further input, cancel pending work, bound graceful shutdown, close transports to unblock I/O, join workers, reclaim frame leases, destroy native handles and release gateway references. Disconnecting RDP should preserve the Windows login. Extend CloseInteractiveSessions to cover independent runtimes.

Terminal adapters implement [ShellStream](../core/app/terminal.go) with byte I/O, columns, rows, wait and close. Keep SSH-only services optional. Desktop adapters expose input, display and clipboard operations. The decoder merges damage into RGBA staging storage. The UI swaps buffers in `Display.Present` and retains the front image until replacement. Keep reliable control events separate from coalesced display notifications.

## JumpServer

Reference [Luna 26afc7c](https://github.com/jumpserver/luna/tree/26afc7c96535a826ee75ed4f21d3b4d75466236f). Record the actual server version before choosing an adapter.

- Use HTTPS password sign-in with optional encrypted password storage. Isolate cookies per attempt for MFA and login approval. Verify expiry, identity and organization membership before publishing a login. Tokens stay in memory. Normal builds disable OAuth registration, authorization, callbacks, recovery and renewal. Existing registrations require explicit conversion.
- Resolve identity, organization, assets, accounts and methods. Complete MFA and [connection checks](https://github.com/jumpserver/luna/blob/26afc7c96535a826ee75ed4f21d3b4d75466236f/ui/composables/useConnectTokenExchange.ts). Require active grants. Do not replay failed credentials.
- Respect [endpoint selection](https://github.com/jumpserver/luna/blob/26afc7c96535a826ee75ed4f21d3b4d75466236f/packages/connectors-core/src/useConnectorEndpoint.ts). Validate TLS per endpoint, restrict tickets to trusted destinations and redact headers and query strings.
- [Koko](https://github.com/jumpserver/luna/blob/26afc7c96535a826ee75ed4f21d3b4d75466236f/ui/koko/composables/terminal/useTerminalSocket.ts) handles setup, resize, heartbeat, terminal data and close. Disable SSH monitoring, SFTP and forwarding for managed sessions.
- [Lion](https://github.com/jumpserver/luna/blob/26afc7c96535a826ee75ed4f21d3b4d75466236f/ui/lion/hooks/useGuacamoleClient.ts) separates jms_event from [Guacamole](https://guacamole.apache.org/doc/gug/guacamole-protocol.html) layers, copies, image streams, cursor, input, clipboard and sync.
- Enforce the intersection of protocol support, remote grants, local preferences and live state at the data boundary. Default managed clipboard off. Check direction, length and focus, discard queued input on pause or expiry, and process policy changes in background tabs. Verify audit and recordings on the server. Keep managed and desktop sessions out of MCP.

## Native desktop and rendering

The [native adapter](../native/rdp/) of [IronRDP](https://github.com/Devolutions/IronRDP) uses a Rust cdylib, a narrow C ABI and purego. Go owns network I/O, certificate checks and cancellation. Statically linked [OpenSSL](../native/rdp/src/transport.c) handles direct RDP TLS over memory BIOs. Rust owns negotiation, CredSSP, codecs and channels. Preserve buffered bytes across upgrades and bind the verified public key. Default to NLA and avoid automatic downgrades and credential retries. Start with NTLMv2. Evaluate Kerberos and RD Gateway separately. Consider FreeRDP if compatibility or performance falls short.

The [RFB](https://www.rfc-editor.org/rfc/rfc6143.html) client supports versions 3.3/3.7/3.8, Raw, CopyRect, Hextile, ZRLE, Tight, cursor and desktop size updates, plus VeNCrypt X509Vnc and X509Plain. Prefer secure tunnels for traditional VNC authentication. Require explicit opt-in for unauthenticated endpoints. Verify Mac screen sharing separately.

Decode incremental updates in order. Bound image sizes, layers and decompression. Merge damage in a persistent buffer and submit the latest complete frame. Reuse MyGo Bitmap.Update on the UI thread, retaining pixels until replacement. Update only intersecting 512 × 512 tiles. Keep pointer changes independent of frame submission. One 4K RGBA frame uses about 31.6 MiB. Four triple-buffered panes need about 380 MiB before GPU and codec allocations.

Direct RDP uses ABI 3. IronRDP composites RDPGFX at EndFrame. Advertise AVC420 and AVC444 only with a ready decoder (VideoToolbox on macOS, Media Foundation on Windows). Linux uses non-AVC codecs. Preserve lossless classic bitmap and drawing orders. Honor explicit frame boundaries with a 150 ms watchdog. For unmarked updates, wait 2–10 ms for a burst, bounded at 35 ms. Contiguous full-width top-down strips can wait up to 80 ms between strips and 400 ms total, with a 2 ms delay after the final row. Longer gaps can still expose partial repaints. A resize or disconnect cancels pending work.

Scale locally during drags. Request a remote resize after roughly 300 ms of stability when supported. Preserve aspect ratio on rejection. Support fit, actual pixels and fixed resolution. Map Retina coordinates and letterboxing explicitly. Separate local text input from scancodes, release keys on blur and reserve a local escape shortcut. Adapt to update cost and window cadence with a 120 Hz ceiling in focus, throttle inactive panes to 15 Hz and suppress uploads in hidden tabs while maintaining protocol progress. Compare frame times, CPU, peak memory, uploads and input latency with the SSH baseline.

## Persistence and delivery

Keep local data in Store and permitted long-lived secrets in Vault. Never persist tickets, transient credentials, approval context or frames. Upgrade [workspace V2](../core/domain/workspace/workspace.go) to V3 by preserving section values, ordering, split ratios, focus, maximization and SSH groups. Keep writing V2 for SSH-only layouts. [Save the prior V2 layout and endpoints](../core/internal/infra/store/catalog.go) in the same transaction that writes V3. Older clients cannot open V3. Keep a full data backup for downgrade. Update both snapshot producers and [endpoint deduplication](../core/app/persist_codec.go). Local leaves keep endpoint references. Managed leaves store only scoped references and cannot own SSH groups. Preserve SSH restore behavior. Restore desktop and managed layouts disconnected and show missing assets or revoked access explicitly.

| Phase | Exit criteria |
| --- | --- |
| P0 | Separate local contracts, native-library tests and real deployments in the [probe record](../test/remote_p0/README.md) |
| P1 | Decouple the workspace without SSH, file, MCP, animation or reconnect regressions |
| P2 | Multiple sources, V3 recovery and managed SSH pass identity, approval, revocation and audit tests |
| P3 | Shared desktop, VNC, mixed panes, TigerVNC, x11vnc and macOS screen sharing |
| P4 | Direct RDP on Windows 11 and Server with NLA, trust, tunnels, resize, IME and clipboard. Keep xrdp for regression |
| P5 | Real Lion RDP and VNC display, input, policy changes, termination and recording |
| P6 | macOS arm64 and Windows amd64/arm64 packaging, missing-library isolation, four panes, 100 reconnects and eight hours of stability |

Follow the [testing guide](testing.md). Run decoder fuzz tests and opt in to the [desktop](../test/e2e/desktop-integration/run.sh) and [JumpServer](../test/e2e/jumpserver-integration/run.py) Docker suites. The default gates need no external accounts. Development and distribution builds use the same locked Rust sources. Only the P0 probes enable the `probe` feature.
