# EasyTier, ZeroTier and Tailscale gateways

[English](mesh-gateways.md) | [简体中文](mesh-gateways.zh.md)

Burrow runs each node in an on-demand plugin process. No system VPN client is required. Only connections that select the gateway use it. System routes, DNS and other applications keep their existing network settings.

## First connection

1. Install the desired provider under [Settings → Plugins](plugins.md) and add a gateway in **Gateways**.
2. Save and test the gateway. Leave the test running during login or approval. The details show the assigned addresses once ready. Leaving the page or cancelling releases the test connection.
3. Select the gateway for an SSH host or file site, or set it as the app default. Test the host or site separately to check its port and credentials. The gateway test checks node readiness only.

| Type | Settings and authorization | Host or site address |
|---|---|---|
| EasyTier | Supply the network name, its secret and one or more comma-separated peers such as `tcp://node.example.com:11010` or `udp://node.example.com:11010`. Leave Virtual IPv4 blank for automatic assignment or enter an unused address such as `10.144.0.3/24`. | The remote virtual IPv4, for example `10.144.0.2`. The peer TCP or UDP port is used to join the network. |
| ZeroTier | Enter the 16-digit hexadecimal network ID. The first test creates a device identity. On private networks, match the displayed node ID and approve it in the management console. | An assigned virtual IPv4 or IPv6 address. |
| Tailscale | Choose a device name (default `burrow`). Leave the control server blank for the default service, or enter the HTTPS origin of your Headscale instance. Enter an auth key or leave it blank and click **Sign in with browser** during the test. Approve the device in the console if required. | A known peer IP, short or full MagicDNS name, or an address on an advertised primary subnet. Arbitrary public names and default exit routes are unsupported. |

## Sharing and disconnecting

As with [WireGuard](wireguard.md), the gateway must be the first hop. It can precede SSH and SOCKS5. Terminals, transfers, tests and MCP share a node until the last user disconnects. The saved identity is retained. FTP and FTPS require passive mode through a gateway.

- libzt supports one active ZeroTier node per process. Close the sessions, transfers and tests using that gateway before switching to a different ZeroTier gateway.
- Changing the protocol, replacing a key, changing the ZeroTier network ID or switching Tailscale control servers starts a fresh identity. Renaming a gateway preserves its credentials. Select **Reset node identity** to authorize again or **Remove saved secret** to clear an EasyTier secret.
- Keys and login state are stored in the encrypted Vault. Resetting or deleting a local record leaves server-side approvals intact. Revoke access in the management console if needed. Tailscale uses a separate login. The worker does not inherit Tailscale login parameters from the host environment.

## Building from source

Use the project's pinned Go and uv versions. Install Rust stable (1.95 or newer), a C/C++ toolchain, protoc, curl and tar. Use Xcode Command Line Tools on macOS or MSVC and the corresponding Rust target on Windows. Building OpenSSL requires Perl and make (native Perl and MSVC nmake on Windows). uv provides CMake. Packaged applications need none of these build tools.

On Linux amd64 and arm64, the pinned EasyTier sources select the `mold` linker. The compiler also needs the standard Protobuf definitions, including `google/protobuf/descriptor.proto`. On Debian, install `mold`, `protobuf-compiler` and `libprotobuf-dev` alongside the C/C++ toolchain.

```sh
mise install
mise run dev:plugins
mise run plugins:dev -- --only tailscale
```

The [plugin builder](../tools/build/plugins.py) packages EasyTier, ZeroTier and [IronRDP](remote-sessions-validation.md#development-and-packaging) separately. The [mesh builder](../tools/build/mesh.py) verifies source digests, builds EasyTier with the pinned [Cargo.lock](../native/mesh/Cargo.lock) and compiles libzt separately. The standard app and updater exclude native staging files under `resources/<os>-<arch>`. Only the Tailscale plugin links tsnet. Build native files on the target platform before cross-OS packaging. Each plugin includes [third-party notices](../THIRD_PARTY_NOTICES.md).

On macOS run these tests from the repository root. The first build downloads fixture dependencies. Test processes only communicate over loopback, with temporary credentials and empty databases. The independent EasyTier Go peer is a test fixture only.

```sh
mise exec -- python3 -B tools/build/mesh.py
mise exec -- python3 -B test/e2e/mesh/run.py
```

Use `--resources resources/darwin-arm64` to exercise staged libraries. Tests cover EasyTier and Tailscale two-node connections, SSH terminals, SFTP writes and reads, simulated login, and identity recovery, sharing and shutdown across all three gateways. ZeroTier uses an ad hoc network. This does not verify private-network approval or cross-device connectivity. Optionally pass `--zt-loopback` with a separate libzt built with `LWIP_NETIF_LOOPBACK=1` to test TCP on one virtual interface.
