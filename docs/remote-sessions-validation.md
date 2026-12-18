# Remote session setup and verification

[English](remote-sessions-validation.md) · [简体中文](remote-sessions-validation.zh.md)

Direct RDP, VNC, SSH and JumpServer share the remote workspace. Install direct RDP, direct VNC and JumpServer independently in **Settings → [Plugins](plugins.md)**. JumpServer uses Lion for both protocols and requires neither direct plugin. See the [architecture and rollout](remote-sessions.md) for the release criteria.

## Development and packaging

Install the [source build prerequisites](mesh-gateways.md#building-from-source), then run these commands from the repository root.

```sh
mise run dev:plugins
mise run plugins:dev -- --only rdp vnc jumpserver
```

The [plugin builder](../tools/build/plugins.py) stages each selected protocol separately. The [RDP builder](../tools/build/rdp.py) compiles the target with the pinned [Cargo.lock](../native/rdp/Cargo.lock), caches Cargo packages and outputs under `.cache/rdp/`, and writes the library, `rdp-dependencies.json` and `rdp-licenses.txt` to `resources/<os>-<arch>/`. It reuses a verified build when the digests of the sources, lockfile, build script and all three outputs match. After editing Rust, restart `mise run dev:plugins` or run `python3 -B tools/build/native.py --rdp-only` separately to refresh resources.

The [OpenSSL builder](../native/rdp/openssl.py) verifies the SHA-256 of OpenSSL 4.1.1 and builds target-specific static libraries under `.cache/rdp/openssl`. It requires Perl and make (native Perl and MSVC nmake on Windows). No separate OpenSSL runtime is needed. Update the version, checksum and [license](../internal/desktop/licenses/openssl.txt) together.

For cross-OS packaging, build native resources from the same source on the target OS first. Windows release jobs transfer both architecture directories to Linux for packaging and check the DLL architecture, source and file digests. End users do not need Rust. Plain `go run .` skips native preparation and staging. Use `mise run dev:plugins` for direct RDP. Both commands use Burrow Dev data.

## Optional isolated preview

For a fresh test profile on macOS, use the following command. The preview uses the same RDP runtime.

```sh
python3 -B test/remote_p0/preview.py
```

The [builder](../test/remote_p0/preview.py) prints the path to `Burrow Remote P0.app` and its matching data directory under `.cache/remote-p0/preview-*/`. Each build uses a fresh folder, the separate bundle ID `dev.burrow.remote-p0`, ad hoc signing and no updater. The bundle contains an absolute path to its local data. Use test data only. Clearing the preview cache also clears its data.

On Windows, the same script has a native build path for hosts with Go and Rust installed. It places data in `preview-data` beside the executable. That path has yet to run on Windows. For a packaging-only check, `python3 -B test/remote_p0/preview.py --check-windows` builds amd64 and arm64 executables, verifies the PE architecture of each EXE and Ghostty DLL, and checks that the RDP DLL is absent. It skips installers and does not build missing mesh libraries.

| Connection | How to open it | Behavior |
| --- | --- | --- |
| Local SSH | Select local connections and create an SSH session or open a saved host | Port 22. Existing terminal, monitoring, files and forwarding remain available |
| Local VNC | Choose VNC in the new session or quick connect dialog, then enter the host and TCP port | Port 5900. Classic VNC passwords have an eight-byte limit and the desktop is unencrypted. Prefer a trusted tunnel. No authentication requires an explicit choice. VeNCrypt supports X509Vnc and X509Plain with username |
| Local RDP | Select RDP in a new session or Quick Connect and enter the host, username, password and optional domain | Port 3389 and NLA by default. A username can include `DOMAIN\user`. Select TLS only for a server explicitly configured for it. No automatic downgrade or password retries |
| JumpServer | Add a source, sign in with a username and password, choose organization, asset, protocol and managed account | The client contacts Core and the authorized connector. SSH uses Koko and desktops use Lion. The client never dials the asset |

Switching protocol on a new connection clears incompatible credentials and preserves a manually entered port. Create a new entry to change a saved desktop protocol. A connection test signs in to the server and disconnects immediately.

Direct RDP uses built-in OpenSSL with TLS 1.2 and 1.3 by default. Both testing and connecting show a dialog for unsupported TLS versions or signatures. **Go to Settings** reveals **Advanced → Legacy TLS** without changing it. The accent outline around the label, switch and help text pulses twice or appears briefly without animation when motion is reduced. A reset immediately after ClientHello can have other causes. Check the network and server policy first.

Legacy TLS is off for new and copied hosts. It still negotiates the highest common version but allows TLS 1.0, 1.1 and older handshake signatures including RSA-SHA1 on TLS 1.2. It reduces TLS 1.0 CBC record protection. NLA and certificate checks remain in place. Passwords are never retried automatically. [Older protocols are deprecated](https://www.rfc-editor.org/rfc/rfc8996.html). Upgrade the server when possible.

RDP and encrypted VNC verify TLS before requesting the password. System trust and hostname verification are the default. Verify unexpected certificates independently. For a saved host, choose Trust Once or Trust and Save. The latter pins the certificate immediately. During a connection test the pin is added to the form and takes effect when you save the host. Quick connections allow one-time trust only. Edit or clear a pin in advanced options. Advanced options accept an SHA-256 leaf certificate fingerprint as 64 hex digits or colon-separated bytes. An invalid validity period or changed pin terminates the connection. See [certificate checks](../internal/infra/desktoptls/) and [Go TLS](https://pkg.go.dev/crypto/tls).

The [native RDP adapter](../internal/infra/rdp/) checks the component and ABI 3 before dialing. It looks for `burrow_rdp.dylib`, `burrow_rdp.dll` or `burrow_rdp.so` beside the verified worker. Other connections remain available if the library is missing. The [Rust adapter](../native/rdp/) exports five application entry points (ABI 3) by default. Only the isolated probes enable the `probe` feature.

## Display and input

Drag tabs and panes to mix up to four sessions. Focus a desktop and use its title bar menu for scaling, full screen or Ctrl + Alt + Delete. Fit preserves the aspect ratio. At actual size, hold ⌘ or Win and drag to pan. Dynamic resolution sends a request roughly 300 ms after the pane stops moving. Local scaling remains available if the server declines. Configure a fixed size on the saved local connection. View-only mode blocks input, paste to the remote system and dynamic resize.

RDP normally sends text committed by the local input method. Physical keyboard mode uses hardware scan codes and the remote keyboard layout and input method. This mode is automatic when the server does not advertise Unicode input. Losing focus releases held keys and buttons. Closing an RDP pane disconnects the transport without requesting Windows logoff.

Text clipboard access defaults to off. Local profiles can allow either direction or both. For managed panes, enable the clipboard for the current session and observe the server's direction and length restrictions. Use the menu to transfer text explicitly, up to 1 MiB per operation. After sending text to the remote clipboard, paste it in the remote application. Classic RFB uses Latin-1. Peers supporting the [extended clipboard](https://github.com/rfbproto/rfbproto/blob/master/rfbproto.rst#extended-clipboard-pseudo-encoding) can transfer UTF-8. RDP uses [CLIPRDR](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-rdpeclip/9e97ce45-0597-43dd-b116-9f62a5b34d54) text. File, drive, audio and device redirection are outside this implementation.

## Configure JumpServer

Tested with [JumpServer 5.2.1 CE](https://github.com/jumpserver/jumpserver/releases/tag/v5.2.1). Choose **Add JumpServer** from the remote sidebar and enter the HTTPS site root including any deployment prefix. The name defaults to the host.

Enter your username and password. Select Save and sign in, then complete any verification and approval steps. No callback is required. Save password defaults to off. Opting in encrypts the password in the Burrow vault for the next sign-in. MFA still applies. Leave the password blank when editing to keep it for the same username. Uncheck and save, remove the source or clear all saved session passwords in credential settings to forget it.

Existing OAuth registrations remain editable. Burrow does not restore their credentials or refresh tokens. Edit the site and save a username before signing in with a password. Saving changes or removing the site clears the old local grant. Revoke any server-side authorization in JumpServer if needed.

Advanced options include the gateway for HTTP and WSS and an optional connector. Only specify an administrator-approved HTTPS connector. It receives the access token for ticket exchange. Passwords and login cookies go only to the site.

Complete sign-in within four minutes. Filter by organization, nodes, favorites or recent assets and double-click an asset to choose the protocol and account. Signing out, editing or removing a source cancels pending approvals and disconnects managed sessions, retaining offline panes. Verification codes and password login tokens stay in memory. Signing out preserves opted-in passwords. Add a new source to change the site URL. Splits and reconnects revalidate the identity, organization, asset, protocol, account and grant. User-supplied dynamic accounts, face verification, managed file transfers and bastion administration are outside scope. Administrator locks and expired grants block input and invalidate queued operations. See [Koko permission fields](https://github.com/jumpserver-dev/sdk-go/blob/66a99154ed18/model/permission.go).

## Storage and downgrade

[Source settings](../internal/app/jumpserver.go) use `jumpserver.sources`. Ordinary SSH workspaces continue to use V2. Layouts with desktop or managed panes use V3. A V2 to V3 transaction saves the previous layout and endpoint values in `workspace.preRemote.v2`. Failed validation or writes leave the old state intact. The backup holds layout information only. Retain a full database and vault backup for downgrade. Older clients cannot read V3.

A managed leaf stores source, identity, organization, asset, protocol and account references only. Restored panes start disconnected and require fresh authorization. Tokens, verification codes, approval contents and screen pixels stay out of the workspace. Existing MCP shell and file tools cannot access managed or desktop sessions.

## Reproduce

Run from the repository root. The first integration run requires Docker, Compose and access to the public images and package sources. The desktop scripts also require Rust. Build outputs live under `.cache/rdp/`, `.cache/remote-p0/` and `.cache/remote-rollout/`. Docker keeps its local image cache. Each run starts its own services with synthetic credentials. The JumpServer suite uses a private Docker network, a loopback TLS proxy in the test process and automatic teardown of its Compose project and volumes. The fixtures do not read real profiles or production accounts.

```sh
# Initial protocol probes
P0_COUNT=30 sh test/remote_p0/run.sh
# Direct desktops, proxy, gateway and mixed workspace
sh test/e2e/desktop-integration/run.sh
# Optimized build with 100 reconnects per protocol
BURROW_DESKTOP_RELEASE=1 BURROW_DESKTOP_RECONNECTS=100 sh test/e2e/desktop-integration/run.sh
# Core, Koko and Lion
python3 -B test/e2e/jumpserver-integration/run.py
# Timings without race instrumentation
sh test/e2e/desktop-integration/measure.sh
```

See the [testing guide](testing.md) for separate background and foreground gates. Go's race detector does not cover Rust. From `native/rdp`, use the Cargo environment in the [desktop runner](../test/e2e/desktop-integration/run.sh) and run `cargo test --locked --features desktop` and `cargo clippy --locked --all-features --all-targets -- -D warnings`.

### Local results

The results below predate the plugin split. See [plugin verification](plugins.md) for current packaging and subprocess tests.

2026-12-17, macOS arm64, Go 1.27.4. These checks use disposable sessions or offscreen UI. [Release criteria](remote-sessions.md) remain separate.

All 799 background cases passed across core (448), MyGo (300), protocols (50) and terminal integration (1). The opt-in desktop and JumpServer suites run separately. The full repository check, race detection, English locale tests, `go vet` with all remote integration tags and cross-builds for Windows amd64/arm64 and Linux amd64 passed. Gitleaks was unavailable, so the local check skipped that optional scan.

| Path | Verified behavior |
| --- | --- |
| P0, P1 | Thirty consecutive runs of the four [early probes](../test/remote_p0/README.md). Offscreen checks cover split, scaling, focus, protocol changes, read-only input, cancellation, key release and stale events. A live SSH terminal and RDP/VNC shared a layout with a signed-out managed placeholder. Verified V3 recovery after restart and rollback on a failed write |
| P2, P5 | [Core and Koko 5.2.1 CE](../test/e2e/jumpserver-integration/compose.yml) covered password and OTP sign-in, organization, granted assets, nodes, favorites, rejection, cancellation, approval and OTP. Live Koko SSH I/O, Lion RDP/VNC colors, pointer, key events and bidirectional text. All three covered administrator lock, unlock, termination and denial on reconnect after revocation. [Server checks](../test/e2e/jumpserver-integration/audit.py) examined SSH commands, a marker in the compressed recording, and `size` and `sync` in graphical replay chunks |
| P3 | [TigerVNC and x11vnc](../internal/infra/vnc/integration_test.go) with Raw, Hextile, ZRLE, Tight and automatic negotiation. First frame, incremental colors, pointer and keyboard. Both X509 methods and UTF-8 clipboard on TigerVNC, classic clipboard on x11vnc. Separate [guacd proxy integration](../internal/infra/lion/) |
| P4 | [In-memory CredSSP tests](../native/rdp/src/desktop.rs) completed HYBRID and HYBRID_EX and rejected the wrong public key or password. The [xrdp suite](../internal/infra/rdp/integration_test.go) covered certificate checks, first frame, input, resize and Chinese clipboard with TLS 1.3 and a TLS 1.0-only server. TLS 1.0 was rejected by default. With compatibility enabled, incorrect pins and NLA fallback remained blocked. See the [upstream xrdp implementation](https://github.com/neutrinolabs/xrdp/blob/v0.9.24/libxrdp/libxrdp.c#L1145) |
| P6 | [Private network test](../internal/app/desktop_integration_test.go) verified encrypted VNC and RDP over one SSH transport, with leases falling from two to zero. [Stress tests](../internal/desktop/views/ssh/desktop_integration_test.go) reconnected to TigerVNC and xrdp 100 times each. The four-pane test cycles focus and visibility and checks pixels from two xrdp sessions, TigerVNC and x11vnc, plus pointer positions on the focused X server |

The [full-window integration test](../internal/desktop/shell/jumpserver_integration_test.go) drives the application forms and sidebar through MyGo's offscreen tester. It signs in with a password, chooses a managed account, enters the approval reason and checks a random terminal marker on the SSH asset. It drags both desktop tabs into the terminal split, clicks a scaled X11 window on each desktop and verifies the change from green to blue. It switches RDP to dynamic resolution and compares the server's reported geometry with the pane's pixel dimensions. The test leaves an additional approval pending when signing out. It verifies disconnection, removal of identity and asset labels, and preservation of scoped references. Database checks confirm that [the ticket is closed](../test/e2e/jumpserver-integration/review.py). The test then reopens the saved source, opts into password storage and signs in with an OTP. After another sign-out, the vault supplies the password and a fresh OTP is still required to list assets. A separate process checks server records and asset grant revocation.

On 2026-12-17 the macOS arm64 client library (ABI 2) verified pinned certificates, NLA, activation and a 1280×720 first frame on four Windows hosts. Windows 11 used defaults. Windows 7, Server 2008 and Server 2012 used per-connection Legacy TLS. No desktop input was sent. The macOS and Linux arm64 libraries passed TLS 1.0–1.3 negotiation, SNI, cancellation, pin rejection and reset checks. All four Windows hosts also passed negative pin tests before credential access. Windows client acceptance remains open. The packaging results below predate the OpenSSL migration.

On macOS arm64, `mise run dev` launched a development app with separate data. An ad hoc signed app, DMG and ZIP passed local packaging checks. A separate build used a one-time test key to sign an update archive. The signature, size and all three RDP resources passed verification. Libraries loaded from the development bundle and the read-only DMG passed xrdp tests over TLS 1.3 and 1.0.

A Linux arm64 container built the native libraries. On macOS, `mise run build -- --platform linux/arm64` produced a DEB, RPM and tar.gz. The IronRDP library, dependency inventory and license notices in all three matched the build outputs byte for byte. The container loaded the library from the extracted DEB and tar.gz. Go loader checks on both systems covered X.224, NLA selection and certificate pinning. These checks exclude release signing, live updates, Linux installation and graphical sessions, native Windows installation and sign-in with a real Windows account.

Four fuzz targets cover malformed tiles, framing, Unicode and length boundaries with `FuzzTile`, `FuzzReadFrame`, `FuzzDecode` and `FuzzEnvelope`. Both Windows packages without the RDP DLL passed PE architecture checks. A separate macOS process without the component reported a missing library before dialing RDP and then received a VNC frame in the same process.

**Eight-hour stability acceptance is deferred.** Both four-pane runs were stopped intentionally after about 2 hours 30 minutes and 10 minutes respectively. Stopping the fixtures produced disconnect and cleanup errors. Neither run counts as a pass. All eight containers were removed. The four-pane smoke test, 100 reconnects per protocol and performance samples completed independently. The optional soak requires `BURROW_DESKTOP_DURATION=8h` on the desktop runner.

### Desktop network readings

The RDP and VNC footer uses the SSH latency indicator and rate formatter. Direct connections sample the kernel TCP RTT every five seconds without sending probes. On idle links the estimate may reflect earlier traffic. A dash indicates an unavailable measurement, including gateway and JumpServer paths.

The arrows show received and sent bytes per second for the current session, sampled about once a second. Socket counts include TLS when enabled. JumpServer counts Guacamole message payloads. These rates exclude unrelated host traffic. Narrow panes hide rates first. Test four simultaneous sessions with `TestFourDesktopPanes` and check gateway isolation with `TestDesktopSSHGateway`.

### RDP frame delivery (ABI 3)

On 2026-12-17 a macOS arm64 client ran a 1280 × 720 crossover test with two connections per build and host. After seven seconds of warm-up it toggled Start ten times per connection at 1.2-second intervals. The initial full-width Windows 7 repaint went from 24–25 display-buffer writes to one. Server 2008 grouped five strips into one write on the completed run. Both builds also encountered a reactivation error on that host. The updated adapter queues recognized session messages during finalization alongside Fast-Path packets, bounded by 256 packets and 8 MiB.

Windows 11 and Server 2012 used RDPGFX. Average received data per ten transitions fell from 2764 to 124 KiB and from 166 to 71 KiB respectively. No AVC traffic was observed. Synthetic AVC420, AVC444 and AVC444v2 frames exercised VideoToolbox and EndFrame. Media Foundation still needs a Windows client run. The network sample excludes GPU presentation. Windows 7 median time to 90% visual completion increased from 116 to 157 ms. A separate offscreen 4K full repaint took 18.44 vs 19.26 ms at the median. These tests do not establish a general CPU or latency improvement.

During reactivation, Server 2008 sent SaveSessionInfo and virtual channel traffic before finalization completed. The adapter now replays both through ActiveStage before checking for missing graphics. The crossover numbers above predate this compatibility fix. A long inter-strip delay can still cause multiple commits on classic servers.

On Server 2008 R2, a completed logon notification and a virtual channel packet occasionally arrived before Font Map. The client processed both after activation, but in a stalled run received no subsequent graphics for six seconds. Neither an immediate nor a delayed full redraw reliably recovered that sequence. The test establishes a timing correlation, not the cause of the server silence.

#### Single-screen negotiation on Windows Server 2008 R2

The pinned [IronRDP connector](https://github.com/Devolutions/IronRDP/blob/e174c2749df6abe00ff75e0b88e5e8f4a8ce3207/crates/ironrdp-connector/src/connection.rs#L2451-L2470) advertises Monitor Layout when extended client data is supported. The [official client](https://github.com/Devolutions/IronRDP/blob/a38cb0a16ffcef2327a8a3168359b574b5b776d3/crates/ironrdp-client/src/rdp.rs#L6953-L6978) requests a redraw after logon and writes each frame separately. FreeRDP [disables this optional notification by default](https://github.com/FreeRDP/FreeRDP/blob/c61651914e7b7644c34a34dc423c17f7924f5e5a/libfreerdp/core/settings.c#L1133) and [processes unrelated PDUs during finalization](https://github.com/FreeRDP/FreeRDP/blob/c61651914e7b7644c34a34dc423c17f7924f5e5a/libfreerdp/core/rdp.c#L1934-L2008). Separate redraw writes and early channel responses each still reproduced the stall in Burrow.

For a single screen Burrow now omits only SUPPORT_MONITOR_LAYOUT_PDU from the outgoing GCC capabilities. This retains Display Control, RDPGFX, authentication and the deferred message queue. Revisit the adapter when upgrading the connector. An explicit monitor topology bypasses this change.

One macOS arm64 client tested one Windows Server 2008 R2 host at 1280 × 720. With the flag cleared, 12 diagnostic connections received post-logon graphics. Restoring the flag reproduced the stall on the second control connection. The final release library then passed 12 more connections, checking for a varied taskbar region and no pending desktop wait. No keyboard or pointer events were sent. This isolates a compatibility trigger on that host. It does not establish the internal Windows cause or a failure rate across servers.

Direct RDP checks for an entirely black canvas two seconds after activation when the server supports repaint. The first confirmed logon restarts that deadline. If no graphics have arrived since logon, the client requests a repaint even when the previous screen is non-black. The desktop menu also offers **Refresh Remote Display**. After six seconds without a post-logon update, a notice offers **Reconnect**. A new graphic clears the notice. Idle sessions with an established desktop do not trigger the notice. Credentials are never retried automatically.

### Performance samples

The [measurement harness](../internal/desktop/views/ssh/desktop_measure_test.go) uses a release-mode P0 library, four warm-ups and 40 timed iterations per case. Clicks change the color of an X11 window in Docker. Timing ends when Go receives the expected pixels, before GPU presentation or display synchronization. These are local measurements. RSS is the process high-water mark across successive resolutions for each protocol, excluding the containers.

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

### Outstanding release checks

- Test [CredSSP](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-cssp/385a7489-d46b-464c-b224-f7340e308a5c) sign-in, domain policies, Chinese IME, resize and reconnect on Windows 11 and Windows Server. Kerberos, RD Gateway, UDP and multiple monitors are outside this implementation.
- Test macOS Screen Sharing with standard VNC. Apple-specific authentication is outside scope. Check native full screen, screen changes, IME candidates, GPU uploads and foreground/background power.
- Verify external MFA, separate connectors and gateway reachability on the intended enterprise deployment. The Docker tests did not call external SMS or email providers or play entire recordings.
- Verify release signatures, installation and upgrade rollback on each supported platform. Test both Windows DLLs in their native installers. Go cross-builds alone do not cover the Windows native libraries.
