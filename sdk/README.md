# Burrow official plugin SDK

[简体中文](README.zh.md)

## desktop SDK

[Direct VNC](../cmd/plugin-vnc/main.go) uses [sdk.ServeDesktop](session.go), one process per pane. The official package embeds a V2 manifest in its `sdk` field. Burrow verifies the version, provider and executable digest and checks the handshake before dialing. Existing installations can still use the legacy desktop interface.

1. The host supplies two authenticated streams. One carries the host-selected direct or gateway transport. The other carries frames and input. The provider cannot select another destination through the host.
2. The setup context expires when Open returns. With VeNCrypt, `desktop.UpgradeTLS` forwards the peer chain to the host before a single password request. Classic password authentication has no certificate exchange. Unauthenticated sessions cannot request a password.
3. Implement Receive, Send and Close on [DesktopDriver](desktop/stream.go). Publish damage, cursor and clipboard through Display. Use the receive context for the session loop and unblock pending operations on Close.
4. JumpServer still serves managed VNC via Lion independently.

### Shared desktop frames

On macOS and Linux, the host can pass a private, fixed-size shared memory descriptor to each V2 RDP or VNC worker. Only a successful mapping sets `Shared` in the open reply. The mapping reserves 64 MiB of address space for the maximum supported frame. Pages are touched as needed. The host maps it read-only.

The worker publishes the frame sequence, size and damage rectangle on the display stream. The host copies the damaged rows using the full frame stride and sends `Ack` for that sequence. Until then, the worker coalesces newer updates in a reusable buffer. Input, clipboard, cursor and control messages stay on the stream. Older peers, unsupported platforms and mapping failures use inline pixel packets. JumpServer sessions keep their existing transport.

## official providers

All seven packages use the same [V2 declaration](contract/official.go). The host verifies the package version and file digests and matches the worker ID, provider type and API before enabling callbacks. A legacy package must use its original handshake. A V2 package cannot downgrade to it.

| Entry point | Plugins | Lifetime |
| --- | --- | --- |
| [gateway.Serve](gateway/gateway.go) | WireGuard | Probe and dial concurrently until the last lease ends |
| [gateway.ServeMesh](gateway/mesh.go) | EasyTier, ZeroTier, Tailscale | Node startup, status, virtual IPs, identity updates and shutdown |
| [site.Serve](site/worker.go) | JumpServer | Multiple terminals and desktops per login, revoked on logout |
| [sdk.ServeDesktop](session.go) | RDP, VNC | One process per pane with host transport, certificate and one-use password callbacks |

[Bidirectional RPC](rpc/peer.go) handles cancellation, concurrency limits and shutdown. The host persists identity through a node-scoped Vault callback. JumpServer reverse dialing, MFA and approvals are scoped to the site and request. RDP checks native availability before dialing and can query TCP resets during setup.

Run `mise run plugins:dev` to build local packages, then `mise run dev` to install or update them in Settings.
