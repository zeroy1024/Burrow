# EasyTier、ZeroTier 和 Tailscale 网关

[English](mesh-gateways.md) | [简体中文](mesh-gateways.zh.md)

Burrow 通过独立插件按需运行组网节点，无需安装系统 VPN 客户端。只有选择此网关的连接才使用它。系统的默认路由、DNS 和其他应用的网络保持原样。

## 首次连接

1. 先在[设置 → 插件](plugins.zh.md)安装所需的组网插件，再到「网关」新增配置。
2. 保存后在详情中测试连接。首次登录或审批时请保持测试运行，完成后可看到虚拟地址。离开网关页或取消测试会释放这次测试占用的连接。
3. 为 SSH 主机或文件站点选择这个网关，也可将它设为应用默认出口。再测试主机或站点，确认目标端口和账号可用。网关测试只检查节点是否就绪。

| 类型 | 网关参数与授权 | 主机或站点的地址 |
|---|---|---|
| EasyTier | 填写网络名称、对应的网络密钥及至少一个对等节点。节点格式如 `tcp://node.example.com:11010` 或 `udp://node.example.com:11010`，多个用逗号隔开。虚拟 IPv4 留空自动分配，或指定未占用的地址，如 `10.144.0.3/24`。 | 对方的虚拟 IPv4，例如 `10.144.0.2`。节点的 TCP / UDP 端口只用于加入网络。 |
| ZeroTier | 填写 16 位十六进制网络 ID。首次测试会生成节点身份。私有网络需要在管理端核对详情中的节点 ID 并批准。 | 网络分配的虚拟 IPv4 或 IPv6。 |
| Tailscale | 可指定设备名称，默认为 `burrow`。控制服务器留空使用默认服务，使用 Headscale 时填写 HTTPS 地址。可以输入授权密钥，也可以留空，在测试时点击「在浏览器中登录」。如有设备审批要求，还需要在管理端批准。 | 网络中已知节点的虚拟 IP、MagicDNS 短名或完整名称，以及已下发的子网地址。任意公网域名和默认出口路由不在支持范围内。 |

## 共享与断开

和 [WireGuard](wireguard.zh.md) 一样，组网网关只能放在第一跳，后面可以继续串联 SSH 或 SOCKS5。终端、文件传输、连接测试和 MCP 可以共享同一网关。关闭最后一个使用者后节点退出，之前保存的身份保留。FTP / FTPS 经网关时使用被动模式。

- 同一进程的 libzt 同时只支持一个 ZeroTier 节点。切换到另一条 ZeroTier 网关前，请先关闭占用当前网关的会话、传输和测试。
- 保存新的密钥、切换协议、更换 ZeroTier 网络 ID 或 Tailscale 控制服务器时，旧身份不会用于新配置。只改名称可保留原凭据。重新授权可在编辑时选择「重置节点身份」。EasyTier 支持「移除已保存的密钥」。
- 密钥和登录状态保存在加密保险库，重置或删除本地记录不会撤销服务端设备授权。需要吊销时请在管理端操作。Tailscale 不使用外部客户端的登录状态。插件进程不继承主程序环境中的 Tailscale 登录参数。

## 从源码构建

使用项目固定的 Go 和 uv，另需 Rust stable（至少 1.95）、C/C++ 工具链、protoc、curl 和 tar。macOS 使用 Xcode 命令行工具，Windows 使用对应架构的 MSVC 和 Rust 目标。构建内置 OpenSSL 还需要 Perl 和 make，Windows 请用原生 Perl 和 MSVC nmake。CMake 由 uv 准备。安装包用户无需这些工具。

Linux amd64 和 arm64 上，当前锁定的 EasyTier 源码使用 `mold` 链接器，编译时还需要 `google/protobuf/descriptor.proto` 等标准定义。Debian 除 C/C++ 工具链外，请安装 `mold`、`protobuf-compiler` 和 `libprotobuf-dev`。

```sh
mise install
mise run dev:plugins
mise run plugins:dev -- --only tailscale
```

[插件构建入口](../tools/build/plugins.py)将 EasyTier、ZeroTier 和 [IronRDP](remote-sessions-validation.zh.md#开发和打包) 的原生文件放入各自的签名包。[组网构建脚本](../tools/build/mesh.py)校验源码摘要，按 [Cargo.lock](../native/mesh/Cargo.lock) 编译 EasyTier，并独立编译 libzt。`resources/<系统>-<架构>` 只用于暂存，标准包和更新包排除这些文件。tsnet 只链接进 Tailscale 插件。跨系统打包时需先在目标平台准备原生文件。各包均附带[第三方许可声明](../THIRD_PARTY_NOTICES.md)。

macOS 上可在仓库根目录运行以下测试。首次编译测试对端需要下载依赖。测试节点只允许本机回环通信，使用临时凭据和空数据库。独立的 EasyTier Go 参考对端仅用于测试，不随应用分发。

```sh
mise exec -- python3 -B tools/build/mesh.py
mise exec -- python3 -B test/e2e/mesh/run.py
```

可用 `--resources resources/darwin-arm64` 测试暂存的库。脚本覆盖 EasyTier 和 Tailscale 的双节点通信、SSH 终端和 SFTP 读写、模拟登录、三种网关的身份恢复、共享和断开。ZeroTier 使用临时自组网，不能据此确认私有网络审批或跨设备通信。可用 `--zt-loopback` 指向单独以 `LWIP_NETIF_LOOPBACK=1` 编译的测试版 libzt，额外检查同一虚拟接口上的 TCP 收发。
