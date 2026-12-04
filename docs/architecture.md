# Architecture and lifecycle

[English](architecture.md) | [简体中文](architecture.zh.md)

## Code entry points

[main.go](../main.go) starts the app. [Desktop](../internal/desktop/) coordinates the interface and calls the session, transfer, persistence, and MCP layers described below.

The app composes UI and business behavior. UIKit consumes themes, display data, and callbacks; the app and protocol layers own network, file, credential, and background task lifecycles.

## Saved entries, running sessions, and connections

Saved entries describe future connections; SSH and file catalogs are separate. A running session retains its endpoint and authentication snapshot. Catalog edits do not silently change an active connection's identity.

SSH transports and business channels are separate. Splits open independent Shell channels on the same connection. Moving panes, regrouping, and dragging them back into tabs preserves terminal objects. Closing one channel leaves sibling channels alive; the last consumer releases the shared connection.

Shells on one connection share monitoring and forwarding listeners. Both stop when the final shell exits. Open SFTP channels can continue transferring files. The caller supplies the dial function and dispatches callbacks in order. The desktop uses its window thread for this.

Entry points: [group.go](../internal/session/group.go), [shell.go](../internal/session/shell.go), [ssh_sessions.go](../internal/desktop/ssh_sessions.go), [ssh_terminal.go](../internal/desktop/ssh_terminal.go), [file_connections.go](../internal/desktop/file_connections.go), and [pane_drag.go](../internal/desktop/pane_drag.go).

WireGuard transports are shared by client/peer identity across terminal, transfer, MCP, and test scopes. Matching settings share one UDP device; incompatible settings for an active identity produce an error until its consumers close. Each consumer owns a lease, and the final release closes the device and in-memory stack. This differs from scoped SSH transports because independent WireGuard devices with the same identity can compete for the peer endpoint. See [WireGuard gateways](wireguard.md).

## Startup and unlock

The process takes an exclusive lock, opens the database, and loads the unlock view's theme and language. A new vault creates local automatic unlock material by default. Password-protected vaults wait for a password; legacy vaults wait for one-time migration. Business initialization runs once after unlock, then restores the workspace, loads tasks, and starts MCP if enabled.

While locked, only startup UI is built; business ticks do not run. Menus, connections, MCP HTTP admission, and task admission are gated by app state. Exiting before initialization releases resources without overwriting saved catalogs, preferences, or workspaces with empty defaults.

Protection changes and password changes use the existing persistence worker. They rotate the data key, re-encrypt all records, and commit atomically. New business admissions are refused during transition, while authenticated connections, running tasks, and checkpoints continue. An uncertain commit or failed business initialization prevents further use, avoiding restoration or saving of duplicate workspaces from partial state.

## Pages, windows, and tasks

SSH, File Transfer, MCP, and Settings build the current page exclusively; mounting a page does not own business tasks. Switching preserves connections, directory history, terminal scrollback, and transfers. Closing Settings clears temporary UI while reusing stable window-lifetime handles. Workspace state can restore SSH, file, or MCP page selection; Settings remains temporary.

The workspace records split direction, proportions, and focus. The desktop computes pixel bounds and handles keyboard focus, dragging, and animation. Restoration validates the saved tree and its connection references before creating a view for each leaf.

Closing the main window and quitting share one process on every platform: save the workspace and settings, stop MCP, pause and save transfers, close session connections, then exit. Last-tab behavior is a separate preference.

Transfers use independent contexts and protocol clients/subsystems. Tasks are grouped by file-tab identity. Closing a browsing view or editing a site does not redirect them. The desktop supplies authentication, conflict choices, and progress notifications. The shared queue limits concurrent work, verifies resume offsets, commits destination files, and cleans up staging files. [Queue](../internal/transfer/queue.go) · [Worker](../internal/transfer/worker.go) · [Snapshot codecs](../internal/persistence/snapshots.go).

## File consistency and persistence

- Writes use task-owned `.part` files and complete only after close and final commit succeed. Resume checks source baselines, partial-content digests, and completed directory items.
- Destination conflicts use real metadata. The app coordinates identical/overlapping targets; local targets conservatively account for case and Unicode normalization equivalence.
- Local upload sources, download destinations, and cleanup resolve beneath retained directory handles. Recursion does not follow symbolic links. SFTP private staging permissions are specified in the creation request, before content is sent.
- Structured data lives in SQLite. Catalog/workspace changes use transactions; settings/layout saves are debounced. Transfer workers commit manifests, digests, and rename intent at safe points. Read failures block overwrite rather than rebuilding the database.
- Vault commits ciphertext and configuration together. Endpoint snapshots retain credential versions. See [data and credentials](storage.md) for key storage, migration, and backups.

See [file management and transfers](file-transfer.md) for user-visible recovery/failure semantics and [known limitations](limitations.md) for missing protocol capabilities.

## Interface languages

Display copy stays separate from permissions, protocol identifiers, and persisted values. See [interface languages](i18n.md).

## Terminal and local dependencies

Each SSH session owns one Ghostty grid. [Terminal rendering](../internal/terminalpane/) uses that grid for drawing and input. See [terminal and color schemes](terminal-themes.md) for layout, and [file management and transfers](file-transfer.md) for SFTP staging.

Upstream licenses, resource manifests, and source attribution are retained. See [theme integration](theme-integration.md) and [UIKit](uikit.md) for component conventions.
