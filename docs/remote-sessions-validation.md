# Remote session development and verification

[English](remote-sessions-validation.md) · [简体中文](remote-sessions-validation.zh.md)

See [Remote sessions](remote-sessions.md) for connection instructions. The [initial plan](archive/remote-sessions-plan.md) and [previous results and benchmarks](archive/remote-sessions-results.md) are archived.

## Development and packaging

Install the [source build prerequisites](mesh-gateways.md#building-from-source), then run these commands from the repository root.

```sh
mise exec -- python3 -B tools/build/native.py
mise run dev
```

The [native runtime builder](../tools/build/native.py) stages the native libraries under `desktop/resources/<os>-<arch>/`. The [RDP builder](../tools/build/rdp.py) compiles the target with the pinned [Cargo.lock](../native/rdp/Cargo.lock), caches Cargo packages and outputs under `.cache/rdp/`, and writes the library, `rdp-dependencies.json` and `rdp-licenses.txt` to `desktop/resources/<os>-<arch>/`. It reuses a verified build when the digests of the sources, lockfile, build script and all three outputs match. After editing Rust, run `mise exec -- python3 -B tools/build/native.py --rdp-only` to refresh resources.

The [OpenSSL builder](../native/rdp/openssl.py) verifies the SHA-256 of OpenSSL 4.1.1 and builds target-specific static libraries under `.cache/rdp/openssl`. It requires Perl and make (native Perl and MSVC nmake on Windows). No separate OpenSSL runtime is needed. Update the version, checksum and [license](../desktop/licenses/openssl.txt) together.

Development and release builds load native libraries from app resources. Prepare the target libraries before cross-platform packaging. See [Platform support](platform-support.md).

## Optional isolated preview

For a fresh test profile on macOS, use the following command. The preview uses the same RDP runtime.

```sh
python3 -B test/remote_p0/preview.py
```

The [builder](../test/remote_p0/preview.py) prints the path to `Burrow Remote P0.app` and its matching data directory under `.cache/remote-p0/preview-*/`. Each build uses a fresh folder, the separate bundle ID `dev.burrow.remote-p0`, ad hoc signing and no updater. The bundle contains an absolute path to its local data. Use test data only. Clearing the preview cache also clears its data.

Windows previews keep data in `preview-data` beside the executable. Run `python3 -B test/remote_p0/preview.py --check-windows` to build amd64 and arm64 previews, check for the Ghostty DLL and verify the PE architecture of the EXE and bundled DLLs. This skips the installer, does not build missing native libraries and does not test connections.

## Storage and downgrade

[Source settings](../core/app/jumpserver.go) use `jumpserver.sources`. Ordinary SSH workspaces continue to use V2. Layouts with desktop or managed panes use V3. A V2 to V3 transaction saves the previous layout and endpoint values in `workspace.preRemote.v2`. Failed validation or writes leave the old state intact. The backup holds layout information only. Retain a full database and vault backup for downgrade. Older clients cannot read V3.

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

## Outstanding release checks

- Test [CredSSP](https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-cssp/385a7489-d46b-464c-b224-f7340e308a5c) sign-in, domain policies, Chinese IME, resize and reconnect on Windows 11 and Windows Server. Kerberos, RD Gateway, UDP and multiple monitors are outside this implementation.
- Test macOS Screen Sharing with standard VNC. Apple-specific authentication is outside scope. Check native full screen, screen changes, IME candidates, GPU uploads and foreground/background power.
- Verify external MFA, separate connectors and gateway reachability on the intended enterprise deployment. The Docker tests did not call external SMS or email providers or play entire recordings.
- Verify release signatures, installation and upgrade rollback on each supported platform. Test both Windows DLLs in their native installers. Go cross-builds alone do not cover the Windows native libraries.

The eight-hour four-pane soak remains open. Run it separately with `BURROW_DESKTOP_DURATION=8h sh test/e2e/desktop-integration/run.sh`.
