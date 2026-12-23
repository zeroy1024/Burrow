# First steps

[English](getting-started.md) | [简体中文](getting-started.zh.md)

SSH, RDP, VNC and file transfers are ready to use. On a fresh install, enable JumpServer and any of the four private network gateways you need under **Settings → [Extensions](extensions.md)**.

## Run the app

Download the installer for macOS 13+, Windows or Linux from [Releases](https://github.com/zeroy1024/Burrow/releases). See [platform support](platform-support.md) for architectures, signing and testing status.

Burrow starts with no saved hosts or file sites. Connections and background transfers continue as you switch between Remote sessions, File transfer, Gateways, MCP and Settings.

Choose English, Simplified Chinese, or System in **Settings → General → Language**. Changes apply immediately without resetting connections, transfers, or form state. Raw system and remote diagnostics, user input, and historical free text retain their original content.

## Create your first SSH session

1. Click **+** in **Remote sessions** and create an SSH session. Use `⌘N` on macOS or `Ctrl+Shift+N` on Windows and Linux.
2. Enter a name, host address, port, and username. Choose password, private key, or SSH agent authentication. You can create a group in the form.
3. Optionally choose **Test connection** to check authentication and reachability, then **Save Only** or **Save and Connect**. Testing contacts the server and follows the same host trust rules as a normal connection.
4. For an unknown host key, verify the fingerprint before trusting it. Changed or revoked host keys are rejected.
5. Once connected, enter commands in the terminal. Double-click a saved sidebar entry to open it later.

A single sidebar click focuses an entry; a double-click opens an independent session. An entry can have several independent sessions. See [sessions and settings](session-settings.md) for authentication, advanced options, and credentials.

## Use splits and tabs

- Select a connected regular SSH pane. Use the split button, `⌘D` on macOS or `Ctrl+Shift+D` on Windows and Linux to start another shell on that connection.
- Drag a tab to a dashed drop target to combine up to four panes. Mix [SSH, RDP, VNC and JumpServer sessions](remote-sessions.md) without reconnecting.
- Use maximize to show one pane, or close to end that pane's session.
- `⌘1`–`⌘4` on macOS or `Alt+1`–`Alt+4` on Windows and Linux select panes first. `Ctrl+Tab` and `Ctrl+Shift+Tab` always cycle tabs.

Closing one Shell does not close other Shells on its connection. More bindings are listed under [default shortcuts](session-settings.md#default-shortcuts).

## Open a file site

1. Open File Transfer and create an FTP/SFTP session.
2. Choose SFTP or FTP. SFTP uses SSH authentication. For FTP, configure TLS, active/passive mode, and filename encoding as required by the server.
3. Set initial local and remote directories, then save and connect.
4. Drag files or directories between the panes to upload or download. Manage the current tab's tasks in the transfer panel below.

Remote sessions and file sites have separate catalogs. Matching names or addresses do not synchronize edits or deletion. See [file management and transfers](file-transfer.md) for pausing, conflicts, and recovery after quitting.

## Close and restore

By default, closing the main window quits the app: it saves the workspace and preferences, stops MCP, pauses and saves transfers, and closes all session connections. macOS, Windows, and Linux use the same behavior. The last-tab action is configured separately in Settings.

Choose **Settings → General → Background running** to hide the window on close. MCP, connections and transfers stay active and credentials remain unlocked. Background mode requires the menu bar or tray icon. Launch Burrow again to show its window.

- **macOS and Windows** offer a popover to toggle MCP, copy its endpoint, review pending requests and check transfers. The summaries open Remote sessions or AI sessions. Hover over the 24-hour chart for hourly calls and issues. Click it to open the audit log. Right-click the icon for the system menu.
- **Linux** provides a tray menu only. It needs `libayatana-appindicator3` and an AppIndicator-compatible panel. The window stays accessible if the icon cannot be created.

macOS has two independent options, both off by default. **Hide Dock icon** hides Burrow from the Dock when the main window runs in the background and restores it when the window reopens. **⌘Q only closes the window** makes Cmd+Q hide the main window while Burrow stays in the menu bar and enabled MCP, connections, and transfers keep running. The latter option requires the menu bar icon regardless of the window-close setting; the app menu shows **Run in background** with the Cmd+Q shortcut. Neither option appears on Windows or Linux.

Quit in the app menu, tray panel, and tray menu always exits completely through the same shutdown and save process, including while the window is hidden; Cmd+Q follows that process by default. With **Restore sessions on startup** enabled, the next launch restores the workspace and associated tasks offline. Connect or resume transfers manually.

For connection, resume, or monitoring failures, inspect the actual error and [known limitations](limitations.md).
