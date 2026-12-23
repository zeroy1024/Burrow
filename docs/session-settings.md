# Sessions and settings

[English](session-settings.md) | [简体中文](session-settings.zh.md)

## Saved catalogs and running sessions

Remote sessions and File transfer each keep their own entries, groups, order and collapsed state. Drag to reorder or nest groups up to three levels deep. See [Remote sessions](remote-sessions.md) for desktops and managed assets.

**Quick add to SFTP…** on an SSH host and **Quick add to SSH…** on an SFTP site open a new-session form for the other protocol. They prefill the name, address, original port, username, authentication, private key, and connection gateway. Protocol-specific fields use new-session defaults. Saving creates an independent ID and password credential; a managed private key continues to reference the same key. FTP / FTPS does not offer this action.

**Save Only** updates the catalog; **Save and Connect** also opens a new session. A single sidebar click focuses an entry, and a double-click opens an independent session. Editing an address or authentication settings does not redirect an active connection. Background transfers keep the endpoint and credential version captured when queued.

When deleting a saved host or site, the confirmation lists related transfers with their source (manual or MCP), filename, state, and errors, and offers **View tasks**. For unfinished tasks, **Cancel tasks and delete** waits for workers to stop, temporary files to be cleaned up, and the queue to be saved before deleting the entry and its credential. Failure keeps the entry and shows the reason so the user can retry. Completed records do not block deletion; transferred files and MCP audit history remain. New transfers for that entry are refused during deletion. Association uses stable session IDs, so removing another entry or changing list positions cannot match the wrong session. Successful deletion closes associated saved sessions and removes their closed-tab recovery entries. References still prevent deletion of dependencies such as SSH hosts used by gateways or managed keys in use. Other saved entries with the same name or address remain independent.

## SSH port forwarding

Focus a regular SSH pane to show Port forwarding and Server monitoring in the title bar. Both can be open at once. Panes on the same SSH connection share forwarding rules.

Local forwarding connects one local port to a fixed destination. The SOCKS5 proxy accepts TCP destinations chosen by the application and passes hostnames to the SSH side. Both let you set a local IPv4 or IPv6 listen address and a port from 1024 to 65535. New rules prefill `127.0.0.1`, and existing rules with no address use that default. `0.0.0.0` binds all IPv4 interfaces, and `::` binds all IPv6 interfaces. For wildcard listeners, clients connect to a reachable address of the local machine. The SOCKS5 proxy uses no client authentication. The destination test checks whether the current SSH connection can open a TCP channel to the target.

Hiding the dock, changing pages, or moving Burrow to the tray keeps forwarding active while SSH stays connected. Stopping a rule closes its listener and active streams. A disconnect, closure of the last terminal on the connection, or quitting Burrow also stops forwarding. Select **Save to this host** to start the rule manually after reconnecting. Temporary rules expire with their connection.

## Connection gateways

SSH jump hosts and SOCKS5 proxies are always available. Enable additional tunnel and network protocols in **Settings → [Extensions](extensions.md)**.

Open **Gateways** below File Transfer in the app rail. Click **+** in the sidebar and choose a protocol under **Jump hosts and proxies** (SSH, SOCKS5) or **Tunnels and networks** (WireGuard, EasyTier, ZeroTier, Tailscale). When adding or editing a gateway, use the **Protocol** menu to switch types. Switching back restores the draft while the dialog stays open. The sidebar groups gateways by type and supports search, resizing and collapse. Select a gateway to see its route, settings and references on the right. After adding a gateway, use the top of the right pane to set the app default and view its resolved route.

In Gateways, press `⌘N` to add a gateway and `⌘F` to search. On Windows and Linux, use `Ctrl+Shift+N` and `Ctrl+Shift+F`. New gateways default to SSH.

Hosts and file sites can follow the app default, connect directly, or use a specific gateway. The initial app default is direct. Edits affect later connections; running sessions and transfers retain their captured routes and credential versions. Terminals, file browsing, background transfers, connection tests, and MCP share the same routing rules. Gateway failure is reported; it does not silently switch to a direct connection.

An SSH gateway references a saved SSH host's address, authentication, and Keepalive settings without running its initial command. Its upstream route comes from that host's own **Connection gateway** setting, so reaching the host as a gateway follows the same route as connecting to it directly. This is consistent with recursive `ProxyJump` host configuration in OpenSSH. Changing the source host's gateway also changes gateways based on it. A SOCKS5 gateway can choose its own upstream gateway and supports no authentication or username/password authentication. Saved passwords enter the encrypted Vault. Both gateway types can be combined.

A host following the app default connects directly if it is itself on that default route, for example when it is the source host of the default SSH gateway. Explicit routes through the host itself, or mutually upstream gateways, form loops. They are disabled in selection and rejected on save.

Several targets can share an SSH gateway connection. Closing one terminal or file session releases only its own channels. SOCKS5 establishes a separate connection for each target. The selected exit handles target hostnames; the first gateway address is reached over the local network.

WireGuard uses an app-local user-space IP stack and ordinary UDP sockets. It does not create a system TUN or modify system routes, DNS, or firewall rules. A WireGuard gateway is the first hop and can precede SSH or SOCKS5. It supports one peer, manual entry, and strict `.conf` import; private keys and optional preshared keys are encrypted in Vault. See [WireGuard gateways](wireguard.md) for configuration, DNS, sharing, and test boundaries.

Like WireGuard, EasyTier, ZeroTier and Tailscale can start a route. Save the gateway and run its test to authorize it. Sessions using the same gateway share a node until the last user disconnects. See [Mesh gateways](mesh-gateways.md) for destination formats and authorization.

FTP / FTPS through a gateway requires passive mode. Its control and data connections follow the same route. Active mode remains available for direct connections.

A gateway test connects to the gateway itself: SSH checks the handshake, host trust, and authentication; SOCKS5 checks negotiation and the configured authentication method. Upstream gateways are used when configured. No target host is required. The route marks proven, connecting, and failed hops, and errors identify the failed hop. Results last for the current run and are cleared when any gateway is saved. Cancelling or leaving the page stops the test. Use the host/site's **Test connection** action to check target reachability.

A gateway cannot be deleted while referenced by defaults, catalog entries, downstream gateways, running or recoverable sessions, or transfers.

Database upgrades convert legacy SSH jump configurations into SSH gateways once, preserving multihop paths. Existing transfers migrate their captured jump snapshots. MCP connection identity includes the complete gateway route. Equivalent legacy SSH routes preserve identity checks; actual routing or authentication changes require authorization to be confirmed again.

## Authentication and advanced options

| Protocol | Authentication and configuration |
|---|---|
| SSH | Password, managed or encrypted private key, SSH agent; gateway, environment variables, initial command, Keepalive, and session terminal colors |
| SFTP | SSH authentication and gateway; initial local/remote directories and filename encoding |
| FTP / FTPS | Username/password or anonymous; no TLS, explicit TLS, or implicit TLS; active/passive mode, initial directories, and filename encoding |

**Test connection** uses the real protocol. SSH/SFTP share normal host trust and authentication rules; SFTP also checks the subsystem and target directory. Unknown hosts require confirmation. Editing the form or closing the dialog cancels the test. FTP TLS verifies certificates and provides no option to ignore certificate errors.

**Keys & Credentials** supports private key import, Ed25519 / RSA (4096-bit) generation, fingerprints, and public key copying. Imported private keys are encrypted in the app database and can be retrieved with **Export Private Key…**. Referenced keys cannot be deleted directly. See [data and credentials](storage.md).

On macOS/Linux, agent access uses the `SSH_AUTH_SOCK` Unix socket. Windows defaults to the local `\\.\pipe\openssh-ssh-agent` pipe. If `SSH_AUTH_SOCK` is set on Windows, it must name a local named pipe. Authentication and the agent check in Settings use the same entry point. They do not connect to remote pipes or start/configure the system agent service.

## App settings

Settings apply immediately and save after a short debounce. Save failures are reported.

| Category | Main settings |
|---|---|
| General | Language, startup restoration, last-tab behavior, and active-connection close confirmation |
| Appearance | Light/dark/system, accent, reduced motion, and window translucency |
| Terminal | [Fonts, colors, and cursor](terminal-themes.md) |
| File Transfer | Default local directory, concurrency, and name conflict policy |
| Keyboard Shortcuts | Record bindings by group; Esc or clicking elsewhere cancels, Delete clears; replace conflicts or reset individual/all bindings |
| [Extensions](extensions.md) | Network gateway and JumpServer switches |
| Keys & Credentials | Startup unlock, password changes, managed keys, and saved credentials |
| About | Version and open source licenses |

**General → Language** offers English, Simplified Chinese, and System. It applies immediately and saves in existing preferences. Menus, business messages, and accessibility labels use the current language. System and remote diagnostics, user-assigned names, and historical free text retain their original content. Some native system dialog text may follow the app language only after restarting.

New configurations enable startup restoration and active-connection confirmation, and keep the window when the last tab closes. Transfer concurrency defaults to 3, conflicts to Ask, and the local directory to the user's home. Existing configurations retain saved values.

System reduced transparency disables app translucency. Settings supports search. Leaving Settings does not disconnect terminals or cancel transfers.

## Default shortcuts

| Action | macOS | Windows / Linux |
|---|---|---|
| New session on the current page | `⌘N` | `Ctrl+Shift+N` |
| Close the current pane or tab | `⌘W` | `Ctrl+Shift+W` |
| Reopen a closed tab | `⌘⇧T` | `Ctrl+Shift+T` |
| Select pane or tab 1–4 | `⌘1`–`⌘4` | `Alt+1–Alt+4` |
| Previous / next pane or tab | `⌘[` / `⌘]` | `Ctrl+Shift+[` / `Ctrl+Shift+]` |
| Always select previous / next tab | `Ctrl+Shift+Tab` / `Ctrl+Tab` | `Ctrl+Shift+Tab` / `Ctrl+Tab` |
| Toggle sidebar | `⌘\` | `Ctrl+Shift+\` |
| Remote sessions / File transfer | `⌘⌥1` / `⌘⌥2` | `Ctrl+Alt+1` / `Ctrl+Alt+2` |
| Split SSH pane | `⌘D` | `Ctrl+Shift+D` |
| Search current page | `⌘F` | `Ctrl+Shift+F` |
| Open Settings | `⌘,` | `Ctrl+Shift+,` |
| Reconnect | `⌘⇧R` | `Ctrl+Shift+R` |

Number and previous/next shortcuts select panes first in a split tab. Customize the [default bindings](../core/app/shortcuts.go) under **Settings → Keyboard Shortcuts**.

## App unlock

**Require unlocking when opening the app** is off by default. Enabling it sets an app unlock password and requires it on subsequent launches. **Change Password…** then appears on the same page. Changing or disabling it requires the current password; cancellation or failure preserves the previous setting. This password is separate from remote login passwords and private key passphrases, and does not modify server authentication.

The app unlocks once per process run; switching windows or waking the system does not prompt again. Credentials remain encrypted when startup unlock is off and are unlocked by a local key. See [data and credentials](storage.md) for backup and recovery requirements.
