# Archive · Remote session verification and performance

[English](remote-sessions-results.md) · [简体中文](remote-sessions-results.zh.md)

> These results apply only to the December 2026 builds and environments described below. See the [initial plan](remote-sessions-plan.md) and [current test instructions](../remote-sessions-validation.md).

## Local results

2026-12-17, macOS arm64, Go 1.27.4. These checks use disposable sessions or offscreen UI. [Release criteria](remote-sessions-plan.md) remain separate.

All 799 background cases passed across core (448), MyGo (300), protocols (50) and terminal integration (1). The opt-in desktop and JumpServer suites run separately. The full repository check, race detection, English locale tests, `go vet` with all remote integration tags and cross-builds for Windows amd64/arm64 and Linux amd64 passed. Gitleaks was unavailable, so the local check skipped that optional scan.

| Path | Verified behavior |
| --- | --- |
| P0, P1 | Thirty consecutive runs of the four [early probes](../../test/remote_p0/README.md). Offscreen checks cover split, scaling, focus, protocol changes, read-only input, cancellation, key release and stale events. A live SSH terminal and RDP/VNC shared a layout with a signed-out managed placeholder. Verified V3 recovery after restart and rollback on a failed write |
| P2, P5 | [Core and Koko 5.2.1 CE](../../test/e2e/jumpserver-integration/compose.yml) covered password and OTP sign-in, organization, granted assets, nodes, favorites, rejection, cancellation, approval and OTP. Live Koko SSH I/O, Lion RDP/VNC colors, pointer, key events and bidirectional text. All three covered administrator lock, unlock, termination and denial on reconnect after revocation. [Server checks](../../test/e2e/jumpserver-integration/audit.py) examined SSH commands, a marker in the compressed recording, and `size` and `sync` in graphical replay chunks |
| P3 | [TigerVNC and x11vnc](../../core/internal/infra/vnc/integration_test.go) with Raw, Hextile, ZRLE, Tight and automatic negotiation. First frame, incremental colors, pointer and keyboard. Both X509 methods and UTF-8 clipboard on TigerVNC, classic clipboard on x11vnc. Separate [guacd proxy integration](../../core/internal/infra/lion/) |
| P4 | [In-memory CredSSP tests](../../native/rdp/src/desktop.rs) completed HYBRID and HYBRID_EX and rejected the wrong public key or password. The [xrdp suite](../../core/internal/infra/rdp/integration_test.go) covered certificate checks, first frame, input, resize and Chinese clipboard with TLS 1.3 and a TLS 1.0-only server. TLS 1.0 was rejected by default. With compatibility enabled, incorrect pins and NLA fallback remained blocked. See the [upstream xrdp implementation](https://github.com/neutrinolabs/xrdp/blob/v0.9.24/libxrdp/libxrdp.c#L1145) |
| P6 | [Private network test](../../core/app/desktop_integration_test.go) verified encrypted VNC and RDP over one SSH transport, with leases falling from two to zero. [Stress tests](../../desktop/internal/views/ssh/desktop_integration_test.go) reconnected to TigerVNC and xrdp 100 times each. The four-pane test cycles focus and visibility and checks pixels from two xrdp sessions, TigerVNC and x11vnc, plus pointer positions on the focused X server |

The [full-window integration test](../../desktop/internal/shell/jumpserver_integration_test.go) drives the application forms and sidebar through MyGo's offscreen tester. It signs in with a password, chooses a managed account, enters the approval reason and checks a random terminal marker on the SSH asset. It drags both desktop tabs into the terminal split, clicks a scaled X11 window on each desktop and verifies the change from green to blue. It switches RDP to dynamic resolution and compares the server's reported geometry with the pane's pixel dimensions. The test leaves an additional approval pending when signing out. It verifies disconnection, removal of identity and asset labels, and preservation of scoped references. Database checks confirm that [the ticket is closed](../../test/e2e/jumpserver-integration/review.py). The test then reopens the saved source, opts into password storage and signs in with an OTP. After another sign-out, the vault supplies the password and a fresh OTP is still required to list assets. A separate process checks server records and asset grant revocation.

On 2026-12-17 the macOS arm64 client library (ABI 2) verified pinned certificates, NLA, activation and a 1280×720 first frame on four Windows hosts. Windows 11 used defaults. Windows 7, Server 2008 and Server 2012 used per-connection Legacy TLS. No desktop input was sent. The macOS and Linux arm64 libraries passed TLS 1.0–1.3 negotiation, SNI, cancellation, pin rejection and reset checks. All four Windows hosts also passed negative pin tests before credential access. Windows client acceptance remains open. The packaging results below predate the OpenSSL migration.

On macOS arm64, `mise run dev` launched a development app with separate data. An ad hoc signed app, DMG and ZIP passed local packaging checks. A separate build used a one-time test key to sign an update archive. The signature, size and all three RDP resources passed verification. Libraries loaded from the development bundle and the read-only DMG passed xrdp tests over TLS 1.3 and 1.0.

A Linux arm64 container built the native libraries. On macOS, `mise run build -- --platform linux/arm64` produced a DEB, RPM and tar.gz. The IronRDP library, dependency inventory and license notices in all three matched the build outputs byte for byte. The container loaded the library from the extracted DEB and tar.gz. Go loader checks on both systems covered X.224, NLA selection and certificate pinning. These checks exclude release signing, live updates, Linux installation and graphical sessions, native Windows installation and sign-in with a real Windows account.

Four fuzz targets cover malformed tiles, framing, Unicode and length boundaries with `FuzzTile`, `FuzzReadFrame`, `FuzzDecode` and `FuzzEnvelope`. Both Windows packages without the RDP DLL passed PE architecture checks. A separate macOS process without the component reported a missing library before dialing RDP and then received a VNC frame in the same process.

**Eight-hour stability acceptance is deferred.** Both four-pane runs were stopped intentionally after about 2 hours 30 minutes and 10 minutes respectively. Stopping the fixtures produced disconnect and cleanup errors. Neither run counts as a pass. All eight containers were removed. The four-pane smoke test, 100 reconnects per protocol and performance samples completed independently. The optional soak requires `BURROW_DESKTOP_DURATION=8h` on the desktop runner.

## Desktop network readings

The RDP and VNC footer uses the SSH latency indicator and rate formatter. Direct connections sample the kernel TCP RTT every five seconds without sending probes. On idle links the estimate may reflect earlier traffic. A dash indicates an unavailable measurement, including gateway and JumpServer paths.

The arrows show received and sent bytes per second for the current session, sampled about once a second. Socket counts include TLS when enabled. JumpServer counts Guacamole message payloads. These rates exclude unrelated host traffic. Narrow panes hide rates first. Test four simultaneous sessions with `TestFourDesktopPanes` and check gateway isolation with `TestDesktopSSHGateway`.

## RDP frame delivery (ABI 3)

On 2026-12-17 a macOS arm64 client ran a 1280 × 720 crossover test with two connections per build and host. After seven seconds of warm-up it toggled Start ten times per connection at 1.2-second intervals. The initial full-width Windows 7 repaint went from 24–25 display-buffer writes to one. Server 2008 grouped five strips into one write on the completed run. Both builds also encountered a reactivation error on that host. The updated adapter queues recognized session messages during finalization alongside Fast-Path packets, bounded by 256 packets and 8 MiB.

Windows 11 and Server 2012 used RDPGFX. Average received data per ten transitions fell from 2764 to 124 KiB and from 166 to 71 KiB respectively. No AVC traffic was observed. Synthetic AVC420, AVC444 and AVC444v2 frames exercised VideoToolbox and EndFrame. Media Foundation still needs a Windows client run. The network sample excludes GPU presentation. Windows 7 median time to 90% visual completion increased from 116 to 157 ms. A separate offscreen 4K full repaint took 18.44 vs 19.26 ms at the median. These tests do not establish a general CPU or latency improvement.

During reactivation, Server 2008 sent SaveSessionInfo and virtual channel traffic before finalization completed. The adapter now replays both through ActiveStage before checking for missing graphics. The crossover numbers above predate this compatibility fix. A long inter-strip delay can still cause multiple commits on classic servers.

On Server 2008 R2, a completed logon notification and a virtual channel packet occasionally arrived before Font Map. The client processed both after activation, but in a stalled run received no subsequent graphics for six seconds. Neither an immediate nor a delayed full redraw reliably recovered that sequence. The test establishes a timing correlation, not the cause of the server silence.

### Single-screen negotiation on Windows Server 2008 R2

The pinned [IronRDP connector](https://github.com/Devolutions/IronRDP/blob/e174c2749df6abe00ff75e0b88e5e8f4a8ce3207/crates/ironrdp-connector/src/connection.rs#L2451-L2470) advertises Monitor Layout when extended client data is supported. The [official client](https://github.com/Devolutions/IronRDP/blob/a38cb0a16ffcef2327a8a3168359b574b5b776d3/crates/ironrdp-client/src/rdp.rs#L6953-L6978) requests a redraw after logon and writes each frame separately. FreeRDP [disables this optional notification by default](https://github.com/FreeRDP/FreeRDP/blob/c61651914e7b7644c34a34dc423c17f7924f5e5a/libfreerdp/core/settings.c#L1133) and [processes unrelated PDUs during finalization](https://github.com/FreeRDP/FreeRDP/blob/c61651914e7b7644c34a34dc423c17f7924f5e5a/libfreerdp/core/rdp.c#L1934-L2008). Separate redraw writes and early channel responses each still reproduced the stall in Burrow.

For a single screen Burrow now omits only SUPPORT_MONITOR_LAYOUT_PDU from the outgoing GCC capabilities. This retains Display Control, RDPGFX, authentication and the deferred message queue. Revisit the adapter when upgrading the connector. An explicit monitor topology bypasses this change.

One macOS arm64 client tested one Windows Server 2008 R2 host at 1280 × 720. With the flag cleared, 12 diagnostic connections received post-logon graphics. Restoring the flag reproduced the stall on the second control connection. The final release library then passed 12 more connections, checking for a varied taskbar region and no pending desktop wait. No keyboard or pointer events were sent. This isolates a compatibility trigger on that host. It does not establish the internal Windows cause or a failure rate across servers.

Direct RDP checks for an entirely black canvas two seconds after activation when the server supports repaint. The first confirmed logon restarts that deadline. If no graphics have arrived since logon, the client requests a repaint even when the previous screen is non-black. The desktop menu also offers **Refresh Remote Display**. After six seconds without a post-logon update, a notice offers **Reconnect**. A new graphic clears the notice. Idle sessions with an established desktop do not trigger the notice. Credentials are never retried automatically.

## Performance samples

The [measurement harness](../../desktop/internal/views/ssh/desktop_measure_test.go) uses a release-mode P0 library, four warm-ups and 40 timed iterations per case. Clicks change the color of an X11 window in Docker. Timing ends when Go receives the expected pixels, before GPU presentation or display synchronization. These are local measurements. RSS is the process high-water mark across successive resolutions for each protocol, excluding the containers.

| Size | TigerVNC P50 / P95 (ms) | xrdp P50 / P95 (ms) | TigerVNC / xrdp peak RSS (MiB) |
| --- | --- | --- | --- |
| 1920 × 1080 | 15.89 / 19.93 | 42.70 / 47.54 | 69.5 / 73.1 |
| 2560 × 1440 | 15.64 / 19.20 | 42.86 / 49.25 | 98.0 / 115.7 |
| 3840 × 2160 | 15.47 / 20.03 | 44.40 / 50.01 | 161.4 / 210.8 |

The table shows the final run. In the previous run, median click times across the three sizes ranged from 15.55 to 16.49 ms for TigerVNC and 43.11 to 46.45 ms for xrdp. One full RGBA image at each resolution holds 7.91, 14.06 or 31.64 MiB respectively. That P0 build alternated two buffers and submitted a full bitmap to MyGo. ABI 3 uses 512 × 512 tiles for desktop presentation. Actual GPU transfers still require a foreground measurement.

The offscreen workload uses a 1180 × 780 logical canvas at 2×. Each iteration adds a unique SSH line or submits 128 × 128 damage or a full desktop frame. These software painting measurements support same-machine comparisons only. CPU is 100% per core. Native window frame rates require separate measurement.

| Input | Small update P50 (ms) | Full P50 / P95 (ms) | Full CPU | Peak RSS (MiB) |
| --- | --- | --- | --- | --- |
| SSH line | — | 16.97 / 17.70 | 260.8% | 135.8 |
| 1080p | 16.01 | 16.27 / 16.57 | 554.3% | 125.2 |
| 1440p | 16.06 | 16.70 / 17.03 | 541.3% | 146.7 |
| 4K | 16.26 | 17.90 / 18.24 | 514.9% | 204.8 |
