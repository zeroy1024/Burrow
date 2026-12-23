# Remote sessions

[English](remote-sessions.md) · [简体中文](remote-sessions.zh.md)

Open **Remote sessions** and click **+**. Direct SSH, RDP and VNC are built in. For managed assets, first enable JumpServer in **Settings → [Extensions](extensions.md)**.

| Connection | How to open it | Behavior |
| --- | --- | --- |
| Local SSH | Select local connections and create an SSH session or open a saved host | Port 22. Existing terminal, monitoring, files and forwarding remain available |
| Local VNC | Choose VNC in the new session or quick connect dialog, then enter the host and TCP port | Port 5900. Classic VNC passwords have an eight-byte limit and the desktop is unencrypted. Prefer a trusted tunnel. No authentication requires an explicit choice. VeNCrypt supports X509Vnc and X509Plain with username |
| Local RDP | Select RDP in a new session or Quick Connect and enter the host, username, password and optional domain | Port 3389 and NLA by default. A username can include `DOMAIN\user`. Select TLS only for a server explicitly configured for it. No automatic downgrade or password retries |
| JumpServer | Add a source, sign in with a username and password, choose organization, asset, protocol and managed account | The client contacts Core and the authorized connector. SSH uses Koko and desktops use Lion. The client never dials the asset |

Drag a tab into another pane to combine up to four sessions. Monitoring and port forwarding appear only when a regular SSH pane has focus. MCP command and file tools cannot access desktops or JumpServer assets.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="screenshots/readme/en/mixed-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="screenshots/readme/en/mixed-light.png">
  <img src="screenshots/readme/en/mixed-light.png" alt="SSH logs and an RDP desktop side by side with sample data">
</picture>

## Configure JumpServer

1. Enable the extension, then choose **Remote sessions → + → Add JumpServer**. Enter the HTTPS site root, including any deployment prefix.
2. Enter your username and password and select **Save and sign in**. Complete any verification or approval within four minutes. **Save password** is off by default. Enabling it encrypts the password in Vault. Multi-factor checks still apply.
3. Choose an organization, double-click an authorized asset, then select a protocol and managed account. Splits and reconnects require fresh authorization. Signing out disconnects the site’s sessions and keeps the offline panes and any saved password.

Set a gateway or connector under **Advanced**. Use only an administrator-approved HTTPS connector. It receives a token to exchange for a connection ticket. Passwords and login cookies go only to the site.

<details>
<summary>Older sites and supported features</summary>

For an older OAuth site, edit the username and sign in with a password. When changing the username, enter the password again or disable password saving. A different site URL requires a new source. Removing a site clears local credentials. Revoke server-side access in JumpServer.

Integration tests used [JumpServer 5.2.1 CE](https://github.com/jumpserver/jumpserver/releases/tag/v5.2.1). Dynamic accounts, face verification, managed file transfers and bastion administration are unavailable. Administrator locks and expired grants stop input and invalidate queued actions.

</details>

## Direct connections and certificates

- **Test connection** signs in and disconnects. Switching protocols during setup clears incompatible credentials. Create a new entry to change the protocol of a saved desktop.
- **RDP and encrypted VNC** check the certificate chain and hostname by default. Verify unknown fingerprints through a trusted channel. Quick Connect allows trust for one connection only. Saved hosts can pin a fingerprint. During testing, a pin takes effect when the form is saved. Expired, premature or mismatched certificates stop the connection.
- **Legacy TLS** is off by default. Direct RDP uses TLS 1.2 or 1.3. Upgrade older servers where possible. If needed, enable **Advanced → Legacy TLS** for a specific host to allow TLS 1.0, TLS 1.1 and older signatures. Certificate checks still apply. See [TLS deprecation](https://www.rfc-editor.org/rfc/rfc8996.html).

## Using a desktop

- **Display.** Focus a desktop and open the top-right menu for full screen, fit or actual size. Hold `⌘` or `Win` and drag to pan at actual size. If the server cannot resize, the view scales proportionally.
- **Input.** RDP prefers text from your local input method. Select Physical keyboard for a remote layout or IME. Send `Ctrl+Alt+Delete` from the menu. Closing an RDP pane leaves the Windows user signed in.
- **Clipboard.** Off by default. Enable it to transfer text manually from the menu, up to 1 MiB at a time. Managed sessions also enforce server limits. View-only mode blocks input, remote paste and dynamic resizing. File, drive, audio and device redirection are unavailable.
- **Network.** The footer shows session transfer rates. Target latency displays as `—` over a gateway or JumpServer.
- **Black screen.** If no graphics arrive after sign-in, direct RDP asks compatible servers to repaint. You can also choose Refresh Remote Display or Reconnect.

## Restoring a workspace

Restored panes start offline. Reconnecting through JumpServer checks the asset and account permissions again. [Back up your data and credentials](storage.md) before downgrading. Older versions may not recognize desktop layouts.
