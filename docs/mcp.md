# MCP setup and confirmations

[English](mcp.md) | [简体中文](mcp.zh.md)

Burrow can share saved SSH hosts and file sites with MCP clients on the same computer. Give each client a separate access key, grant only the connections and capabilities it needs, choose when desktop confirmation is required, and follow running commands from the audit log.

## Connect your first client

1. [Save a connection](getting-started.md) in Burrow and verify that you can use it. Open **MCP** and enable the **MCP service**. The server listens on a loopback address only (`127.0.0.1`, `::1`, or `localhost`).
2. Choose **Access keys → New Key** and name the key after the client. A new key has no permissions by default. For a first test, grant file read access to a single test site.
3. Save the key somewhere secure. **Burrow shows the secret only once.** Choose **Copy client configuration** on the MCP page and replace `<YOUR_SECRET_KEY>` with the secret. Only share the configuration with a trusted client.
4. For manual setup, choose **Streamable HTTP**, use the full endpoint from Burrow (default `http://127.0.0.1:7801/mcp`), and set the header `Authorization: Bearer <YOUR_SECRET_KEY>`.
5. Ask the client to call `connections_list` (optionally filtered by `query`). Check that the connections and available actions match your grants. The tool never returns server credentials. Review the grants again if a connection's identity changes.

## Tools and permissions

Burrow exposes up to 8 focused MCP tools, dynamically filtered to the capabilities granted to the caller's key:

| Tool | Required access |
| --- | --- |
| `connections_list` | Always visible for any active key; lists only granted connections (with optional `query` filter). |
| `ssh_exec` | Grant **Command execution** on an SSH host. Runs without a PTY and never executes saved terminal init commands. |
| `files_list`, `files_stat`, `files_read` | Grant **File read** on an SSH/SFTP/FTP/FTPS connection. |
| `files_write` | Grant **File write** on the connection. Writes UTF-8 text atomically via a temporary sibling file without traversing symlinks. |
| `files_upload` | Grant **File write** and add at least one allowed local source directory under **Directory grants**. |
| `files_download` | Grant **File read** and add at least one allowed local destination directory under **Directory grants**. |

`files_upload` and `files_download` are synchronous single-file transfers (capped at 100 MiB and 5 minutes) bound to the HTTP request lifetime. Local directory grants cover subdirectories while rejecting symbolic link traversal. For a client that only needs to inspect files, grant file read access alone — authorized SSH commands can read and write remote files independently with the remote account's privileges.

## Confirmation modes

Each access key has a default **Confirmation mode** (default: **Confirm writes & commands**), which can also be overridden per connection:

- **Confirm writes & commands**: Read-only tools run immediately; `files_write`, `files_upload`, `files_download`, and `ssh_exec` prompt for desktop confirmation.
- **Confirm all operations**: Every tool call on the connection prompts for desktop confirmation.
- **Auto-allow all**: Granted operations run without prompting.

When confirmation is required, Burrow brings the window forward and shows the calling key, target endpoint (highlighting `root` accounts), command or paths, conflict mode, and remaining time.

- **Allow once** approves only that single request.
- Denying, closing the dialog, pressing Esc, or letting the 2-minute timer expire cancels the call. When multiple requests arrive together, cycle through them with the pager buttons in the modal footer.

## Review activity and revoke access

Open **MCP → Audit log** to inspect both active and historical tool calls. Running commands appear at the top; select any running or recent command to preview its trailing plain-text output (up to 64 KiB / 500 lines in memory, with ANSI escape sequences stripped) inside the detail drawer. Command arguments and output may contain sensitive data — redact them before sharing.

Disable or revoke a client's key to immediately reject subsequent requests and close active MCP connections for that key. Stopping the MCP server cancels in-flight requests cleanly. See [Data and credentials](storage.md) for details on stored credentials and audit retention.
