# Server monitoring

[English](monitoring.md) | [简体中文](monitoring.zh.md)

Burrow collects server information over each SSH connection that has a connected terminal. Sampling starts once the terminal is connected and continues whether or not the panel is open, so opening the panel shows the trend already collected. Samples are discarded when that connection ends; monitoring requests never close Shells or transfers.

The monitoring button appears only when a regular SSH pane has focus. JumpServer sessions and remote desktops do not offer this panel.

## Remote platforms

Platform-specific collectors provide a shared host-information and metrics model. Linux, macOS, and Windows provide basic host information; only Linux currently provides monitoring metrics. Other platforms show that monitoring is unsupported without running Linux scripts or repeatedly reporting errors.

- Automatic detection: an SSH server ID containing `OpenSSH_for_Windows` selects Windows. Otherwise, `uname -snr` identifies `Linux` and `Darwin`; `MINGW` / `MSYS` / `CYGWIN` select Windows, and other results select Other. If `uname` cannot run, the app tries Windows collection. If both fail, connection tests and monitoring suggest selecting a platform manually.
- Manual selection: **Session → Advanced → Remote system** offers Auto, Linux, macOS, and Windows. A selection bypasses detection, useful when a Windows default shell is WSL/Cygwin or the server rewrites its identification.
- The platform is stored with host facts. Earlier records came from Linux collection and are read as Linux. First monitoring of a host waits for detection, then reuses its saved platform.
- MCP `connections_list` includes SSH `os` (`linux` / `darwin` / `windows` / `other`), the latest same-platform `os_name` and `arch`, and `shell` for Windows. Undetected facts are omitted.

## Metrics

| Metric | Meaning and scope |
|---|---|
| CPU | Aggregate utilization between valid samples, excluding duplicated guest accounting; idle includes iowait |
| Load | System load over 1, 5, and 15 minutes |
| Memory | `MemTotal - MemAvailable`; cache is not all counted as used |
| Network | Receive/transmit rate on the selected default-route interface, not a sum across interfaces |
| Top 10 processes | Up to ten readable processes ranked by interval CPU usage. One full core is 100%, and multithreaded processes may exceed it. |
| Process count | Processes visible to the SSH account, independent of the Top collection budget |
| System information | Hostname, kernel, and distribution come from shared host facts; uptime is live |
| Root disk | Root device, filesystem and capacity. Like `df`, the displayed percentage excludes reserved blocks from the denominator and rounds up. |

CPU, network, and process rates need two valid samples. Interface changes, counters moving backward, or changed process identities rebuild the corresponding baseline. Processes use PID plus start time to avoid mixing samples after PID reuse.

## Basic host information

A successful SSH connection test detects the platform and reads hostname, OS name/version, kernel, and CPU architecture:

| Platform | Collection | Notes |
|---|---|---|
| Linux | `/bin/sh` reads `/proc/sys/kernel/hostname`, `osrelease`, `/etc/os-release`; `uname -m` supplies architecture | OS name uses `PRETTY_NAME` |
| macOS | `/bin/sh` runs `sw_vers -productName / -productVersion` and `uname -n / -r / -m` | OS name such as `macOS 27.2`; kernel uses Darwin version |
| Windows | `powershell.exe -NoProfile -NonInteractive -EncodedCommand`, using WMI `Win32_OperatingSystem`, registry `CurrentVersion`, and `OpenSSH\DefaultShell` | OS name and `DisplayVersion` follow system language; kernel is `Version.UBR`; architecture uses `PROCESSOR_ARCHITECTURE`; unset shell defaults to `cmd` |
| Other | Retain `uname` output | OS name, hostname, and kernel |

The Windows script supports Windows PowerShell 2.0+ without `Get-CimInstance`, `[ordered]`, or `ConvertTo-Json`. It captures errors in the script and returns them with the result. Fields use base64 UTF-8 to avoid console code-page issues. The encoded command is about 2.6 KB, below cmd.exe's command-line limit. Starting PowerShell adds roughly one second. Results remain in the edit draft until the session is saved to SQLite; cancelling leaves saved facts unchanged. Each new SSH connection refreshes facts in the background after its first terminal is ready. Terminals on the same connection share them regardless of panel visibility.

Session icons, system descriptions, and monitoring share these facts. Monochrome official OS logos use Simple Icons 16.35.0 (CC0), with the Windows four-pane logo drawn directly. Matching uses platform and `/etc/os-release` `ID`: Ubuntu, Debian, CentOS, Alpine, Fedora, Arch, Red Hat (`rhel`), Rocky Linux (`rocky`), AlmaLinux, openSUSE (`opensuse-*`), Kali, Linux Mint (`linuxmint`), Raspberry Pi OS (`raspbian`), deepin, macOS, Windows, and FreeBSD. Other Linux distributions and unknown hosts use Tux. On session cards, the icon tile blends the brand color into the card background. Glyphs retain official colors unless adjusted toward black/white to meet contrast thresholds (light 3:1, dark 4.5:1). Last successful facts remain visible offline. Collection time is used internally for freshness, not displayed. Uptime, process counts, and utilization are not cached as host facts.

Facts are bound to session ID, address, port, user, and the complete jump route. Changing a target does not reuse old-target facts; connected terminals still describe their actual target. Separate `hostFacts` database records do not change connection configuration revision timestamps. Older collections cannot overwrite newer records.

A collection has a five-second timeout. Failure does not affect SSH or clear previous successful facts for the same target. Tests and monitoring display failure reasons; database errors use existing error reporting.

## Unavailable data and permissions

`—` means no valid data yet or an unavailable server capability. One failed metric does not clear other valid metrics. After a whole collection fails, old values are not presented as current.

Network selection prefers a valid IPv4 default route, otherwise IPv6. Missing default interfaces or ambiguity among lowest-metric routes do not trigger a substitute sum of bridges, VLANs, or virtual interfaces.

Process visibility depends on account permissions, hidepid, and kernel configuration. If compact process records exceed their budget, the ranking becomes unavailable and the process count remains visible.

Root capacity requires SFTP statvfs and confirmation that SFTP and Shell see the same root mount. Missing SFTP, missing extensions, chroot isolation, or permissions do not prevent other metrics.

## Latency and sampling intervals

Shell status-bar latency reads the kernel's TCP RTT estimate for an existing direct connection every five seconds, shared by terminals on the same connection group. It sends no SSH requests and never closes a connection. Read failures or no successful read for ten seconds display as unknown (`—`). Idle connections may retain an estimate from earlier traffic; this is network RTT, not SSH command response time or ICMP ping. macOS uses TCP_CONNECTION_INFO, Linux TCP_INFO, and Windows SIO_TCP_INFO.

SOCKS proxies, SSH jump hosts, and the built-in WireGuard network stack display unknown target RTT: their connections are supplied by custom dialers, and Burrow does not label a proxy or first-hop socket's RTT as the final server's. Optional SSH health checks still address the SSH endpoint through its configured route.

**Session → Advanced → TCP keepalive** sets the available TCP socket's idle time and probe spacing, with three failed probes; the default is 30 seconds and zero disables it. Direct SSH and SOCKS connections configure their OS TCP socket. SSH tunnels retain the outer connection's own policy; the built-in WireGuard stack has no OS TCP socket to configure here, and its persistent keepalive remains a separate gateway setting. Existing `keepAlive` values now configure TCP only and do not enable SSH requests.

**SSH health check** is separately opt-in: zero (the default, including old profiles) sends no requests. A positive interval enables an OpenSSH-style global request only after receive inactivity. Incoming SSH traffic resets the failure count; three observed idle check intervals without data end the transport. At most one request remains pending, even if the server ignores it. Enable this only for compatible servers; an unsupported request can itself cause some servers to disconnect. There are no vendor-specific exceptions.

Panes that share a connection use the highest demand among them. Returning to a visible terminal or opening the panel requests an immediate sample and keeps the history. Process rankings need two detail readings, usually about two seconds apart on first open.

| View | CPU, memory, network and load | Processes and root mount | Root capacity |
|---|---|---|---|
| Terminal followed by the panel | 2 s | 10 s | 30 s |
| Other visible terminals | 2 s | Paused | Paused |
| Background tab or covered by a maximized pane | 10 s | Paused | Paused |
| Another page | 15 s | Paused | Paused |
| Hidden or minimized window | 30 s | Paused | Paused |

Intervals are approximate and include scheduling delays. Base readings have a five-second deadline and appear first. A separate detail command has a two-second deadline. Consecutive failures delay retries by 10, 20, 40 and then 60 seconds. Disk probes have a three-second timeout. By default capacity disappears after 35 seconds without a successful probe. Monitoring yields to terminal and SFTP opens. Skipped base readings leave gaps in the charts. Sampling ends with the last terminal, the connection or the app.

## Panel presentation

The header tooltip explains that the panel follows the focused terminal. The operating system icon appears on the left of the header, and the status dot and label appear on the right. The label distinguishes live, last collected, collecting, failed collection, connecting, failed connection, disconnected, and unmonitored states. The live dot pulses with each sample when reduced motion is off. Details about failed or unavailable readings appear below the header. Offline sessions show basic host information and an Enter-to-reconnect hint when applicable. Metrics without values shimmer while waiting for the first sample or for a second sample to calculate a rate. The placeholders stay still after a failure, when a metric is unavailable, or when reduced motion is on.

- CPU shows 1/5/15-minute load beside utilization; one-minute load above core count uses a warning color. The trend axis chooses 5, 10, 25, 50, or 100% from the peak; scale and peak appear below.
- Memory/disk use percentages and themed bars, warning at 70% and danger at 90%. Identical disk device/filesystem names display once.
- Upload/download each have a small trend with a shared vertical scale.
- Top-process row backgrounds reflect one-core utilization; rows rounding to 0.0% use secondary text.
- **Operating system** shows the system name and version, hostname, kernel, and architecture, with uptime in the heading.

CPU and network trends plot readings from the last two minutes at their sample times. Sleep and failed collection leave gaps. CPU, network, and process rates resume after two fresh readings. The panel labels stale values “Last collected,” and pane footers display `—` until a fresh reading arrives.

A connected terminal's pane footer shows latency, then the latest CPU and memory percentages and download/upload rates, each as an icon followed by its value. They appear together as soon as the terminal connects, with `—` until a value is available, and are hidden while it is not connected; hosts without monitoring support show latency only. Panes narrower than 560 px omit the network rates, and panes narrower than 380 px omit all four metrics.

## Development notes

The base command reads the CPU total and core count from `/proc/stat`, total and available memory from `meminfo`, interface counters, routes, uptime and load. A separate command samples CPU counters, root mounts and processes. It batches processes with the server's existing `awk` when available and uses `/bin/sh` built-ins otherwise. Only the PID, user and system CPU times, start time and name cross the wire for each process. Fixed scripts treat file contents as data.

Compact process records have a 512 KiB budget within the 1 MiB stdout limit per command. A short-lived SFTP channel handles root capacity independently of file browsing and transfers.

Platform implementations live in `core/internal/infra/hostinfo`. `Collector` provides facts and creates a `Sampler`; `Sampler` retains differential baselines and outputs `Metrics`. Files end in `_host.go` so Go does not interpret them as local-target build constraints.

Entry points: [hostinfo.go](../core/internal/infra/hostinfo/hostinfo.go), [linux_host.go](../core/internal/infra/hostinfo/linux_host.go), [darwin_host.go](../core/internal/infra/hostinfo/darwin_host.go), [windows_host.go](../core/internal/infra/hostinfo/windows_host.go), [ssh_sessions.go](../desktop/internal/views/ssh/ssh_sessions.go), and [status.go](../desktop/internal/views/ssh/status.go). See [known limitations](limitations.md) for validation boundaries.
