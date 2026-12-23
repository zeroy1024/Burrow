# 内置拓展功能

[English](extensions.md) · [简体中文](extensions.zh.md)

在 **设置 → 拓展功能** 打开需要的开关。所有协议随 Burrow 一起提供，无需另装插件。

## 哪些功能需要开启

| 使用场景 | 设置 |
| --- | --- |
| 直连 SSH、RDP、VNC，或用 SFTP、FTP、FTPS 传文件 | 直接使用 |
| SSH 跳板、SOCKS5 代理 | 直接使用 |
| 通过 WireGuard、EasyTier、ZeroTier 或 Tailscale 访问内网 | 开启对应协议 |
| 连接堡垒机授权资产 | 开启 JumpServer |

全新安装时五项拓展都关闭，开启后在实际连接时加载。关闭拓展会立即断开相关连接，保留配置和凭据。仍依赖该拓展的连接会报错，包括使用它作为默认网关的连接，不会自动改为直连。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="screenshots/readme/extensions-dark.png">
  <source media="(prefers-color-scheme: light)" srcset="screenshots/readme/extensions.png">
  <img src="screenshots/readme/extensions.png" alt="拓展功能设置示例">
</picture>

配置指南见 [WireGuard](wireguard.zh.md)、[组网网关](mesh-gateways.zh.md) 和 [JumpServer](remote-sessions.zh.md#配置-jumpserver)。

## 从旧版本升级

升级时只迁移一次。若存在旧版 `plugins/state.json`，仅延续已安装且启用的拓展，并清理已知的旧版官方插件目录。没有该文件时，根据已有网关和 JumpServer 站点开启所需拓展。
