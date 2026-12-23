# MCP setup and approvals

[English](mcp.md) | [简体中文](mcp.zh.md)

Burrow can share saved SSH hosts and file sites with MCP clients on the same computer. Give each client a separate access key. You choose which connections it can see, grant specific actions, and follow its work from the desktop.

> Manual approvals, the pending queue, and policy testing require Burrow v0.1.18 or later. The screenshot shows the macOS UI with sample data.

## Connect your first client

1. [Save a connection](getting-started.md) in Burrow and verify that you can use it. Open **MCP** and enable the **MCP service**. The server listens on a loopback address only.
2. Choose **Access keys → New Key** and name the key after the client. A new key has no permissions by default. For a first test, grant file read access to a single test site.
3. Save the key somewhere secure. **Burrow shows the secret only once.** Choose **Copy client configuration** on the MCP page and replace `<YOUR_SECRET_KEY>` with the secret. Only share the configuration with a trusted client.
4. For manual setup, choose **Streamable HTTP**, use the full endpoint from Burrow (default `http://127.0.0.1:7801/mcp`), and set the header `Authorization: Bearer <YOUR_SECRET_KEY>`.
5. Ask the client to call `connections_list`. Check that the connections and available actions match your grants. The tool never returns server credentials. Review the grants again if a connection's identity changes.

## Command, file, and directory permissions

| Task | Required access |
| --- | --- |
| Run commands | Only SSH hosts support command execution. Commands run with the remote account's privileges. |
| List directories, read files, or write text | Grant file read or write access on the connection. SSH hosts can provide file tools over SFTP. |
| Upload from this computer | Grant remote write access and choose local source directories under **Directory grants**. |
| Download to this computer | Grant remote read access and choose local destination directories under **Directory grants**. |

Local directory grants include subdirectories. Without a directory for a given direction, Burrow refuses transfers in that direction. **File policies apply only to MCP file tools.** For a client that only needs to inspect files, grant file read access alone. Authorized SSH commands can read and write remote files independently. Command rules do not inspect code inside scripts or interpreters.

## Access policies and approvals

Under **MCP → Access policies**, scope rules to keys and connections for commands or file operations. Burrow checks key permissions and applicable directory grants first. Rules cannot extend those grants. When several rules match, **Deny** wins over **Ask for approval**, which wins over **Allow**. Unmatched actions use the key's permissions. Earlier blocking rules become deny rules.

Use **Test policies** to check saved rules and grants without running a command or transferring files. Check the source and destination separately. A remote path check is an offline estimate. Resolving the actual path or a symbolic link can change the decision.

For example, a release assistant wants to restart a worker on `atlas-api`. A rule requires approval. Review the target, original command, and matched policy in the prompt.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="screenshots/readme/en/approval.png">
  <source media="(prefers-color-scheme: light)" srcset="screenshots/readme/en/approval-light.png">
  <img src="screenshots/readme/en/approval-light.png" alt="Burrow asks for approval to restart a worker on atlas-api, showing the command, matching policy, and time remaining">
</picture>

- **Allow once** covers only the current action. Uploads and downloads check both ends. A directory transfer may prompt several times for different paths and actions.
- Denying, closing the dialog, pressing Esc, or timing out stops the current request. Each approval waits up to two minutes. The client call may time out sooner. Open **Pending** to see queued requests.

## Review activity and revoke access

The **AI sessions** view shows commands and live output in a read-only viewer. Open **Audit log** to inspect a past operation, or choose **View matching audit records** on a policy. Command arguments and output may contain sensitive data. Redact them before sharing.

Disable a client's key to reject subsequent requests. Stopping the MCP server pauses and saves MCP background transfers. Restarting the server leaves those transfers paused until you resume them. See [Data and credentials](storage.md) for details on stored credentials and audit data.
