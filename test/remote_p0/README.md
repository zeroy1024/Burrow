# Remote session P0 probes

[English](README.md) · [简体中文](README.zh.md)

2026-12-17, macOS arm64, Go 1.27.4, Cargo 1.100.1. See the [architecture and rollout](../../docs/archive/remote-sessions-plan.md). **All four local probes passed.** This page records the scope of the initial probes. See [archived Docker results](../../docs/archive/remote-sessions-results.md) and [current verification steps](../../docs/remote-sessions-validation.md).

## Reproduce

Run from the repository root with Go, Rust and a system linker. Initial compilation fetches the dependencies pinned in [Cargo.lock](../../native/rdp/Cargo.lock).

```sh
sh test/remote_p0/run.sh -v
P0_COUNT=30 sh test/remote_p0/run.sh
```

The [runner](run.sh) uses the remote_p0 build tag, read-only Go module resolution and a separate build of the [RDP crate](../../native/rdp/) with the `probe` feature. The development and distribution builds omit the probe exports. Build caches and the library live in `.cache/remote-p0/`. The script supports Darwin and Linux paths, tested only on macOS. A missing native library fails the probe. Fixtures use loopback HTTPS/WSS and in-memory connections without production credentials.

## Evidence and limits

| Probe | Observed | Still open |
| --- | --- | --- |
| [IronRDP](../../core/test/remote_p0/iron_test.go) | purego loads the [Rust cdylib](../../native/rdp/src/probe.rs). Burrow's gateway pool and SOCKS5 client use a net.Pipe peer. IronRDP emits X.224, accepts HYBRID, and reaches CredSSP after Go verifies TLS. Wrong hostname, standard RDP and TLS-only fail. Route release checked | CredSSP exchange, Windows login and real jump hosts |
| [Password login](../../core/test/remote_p0/login_test.go) | Production client against a loopback HTTPS site, identity and organization checks, redirect and denial handling | Live Core, MFA and approvals are covered by the Docker suite |
| [Koko](../../core/test/remote_p0/koko_test.go) | JMS-KOKO over WSS, simulated CONNECT, terminal creation, input and Chinese output. Check [Luna envelope](https://github.com/jumpserver/luna/blob/26afc7c96535a826ee75ed4f21d3b4d75466236f/ui/koko/composables/terminal/envelope.ts) length, kind and terminal ID | Endpoint discovery, real tokens, VT, resize, heartbeat and audit |
| [Lion](../../core/test/remote_p0/lion_test.go) | WSS instruction batch with Unicode lengths, JSON delimiters, legacy png, sync and paste policy transitions on pause, resume, expiry and renewal | Streaming, fragmentation, layers, actual input delivery and recordings |

Independent 2×1 red/green RDP and PNG samples passed MyGo Bitmap.Update and offscreen pixel assertions. No live first frame, GPU upload, throughput or latency measurements. Fixtures cover only a fixed subset of the protocols.

Thirty consecutive Go race runs passed. Clippy with warnings as errors and three architecture tests for layer boundaries, headless MyGo isolation and MCP transport isolation passed. The full release gate was not run. The Go race detector does not instrument Rust internals.

## Checks handed to later phases

1. Verify direct and SSH-routed Windows sessions, trust, NLA, first frame, keyboard, pointer, resize and disconnect. Measure frame times, CPU and memory at 1080p, 2K and 4K. Use xrdp for supplemental regression only.
2. Check password login, identity, organizations, assets, MFA and approval on an authorized site. Keep credentials, tickets and query strings out of reports.
3. Verify SSH through Koko and both RDP and VNC through Lion. Check actual messages, input, clipboard, pause, revocation, termination, audit and recordings before shipping.
