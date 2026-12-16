//! Burrow supplies physical sockets to the portable EasyTier core. Target TCP connections use only its overlay data plane.
use crate::{
    config::toml::TomlConfig,
    connectivity::{
        direct::DirectConnectorHost,
        manual::{ManualConnectorHost, ManualInterfaceAddrs},
    },
    gateway::dhcp::{DhcpAddresses, DhcpApplyOutcome, DhcpHost},
    host::dns::{DnsQuery, DnsRecordResolver, DnsResolver, DnsSrvRecord},
    instance::{
        CoreHostAdapters, CoreInstance, CoreInstanceState, CorePacketPlane, InstanceRuntimeHost,
    },
    process_runtime::CoreProcessRuntime,
    proto::peer_rpc::GetIpListResponse,
    socket::{
        SocketContext,
        tcp::{
            TcpConnectOptions, TcpListenOptions, VirtualTcpListener, VirtualTcpListenerFactory,
            VirtualTcpSocket, VirtualTcpSocketFactory,
        },
        udp::{PreferredIpv6Source, UdpBindOptions, VirtualUdpSocket, VirtualUdpSocketFactory},
    },
};
use anyhow::Result;
use async_trait::async_trait;
use std::{
    ffi::{CStr, c_char},
    io,
    net::{IpAddr, Ipv4Addr, Ipv6Addr, SocketAddr},
    sync::Arc,
    time::Duration,
};
use tokio::{
    net::{TcpListener, TcpStream, UdpSocket},
    runtime::Runtime,
};

struct Host {
    v4: Vec<Ipv4Addr>,
    v6: Vec<Ipv6Addr>,
}
// All addresses belong to the in-process stack. No host interface needs
// reconfiguration when EasyTier picks a free address from a peer's subnet.
struct VirtualInterface;

#[async_trait]
impl DhcpHost for VirtualInterface {
    fn take_interface_closed(&self) -> bool {
        false
    }

    async fn apply_dhcp(&self, assigned: DhcpAddresses) -> DhcpApplyOutcome {
        DhcpApplyOutcome::applied(assigned)
    }
}

#[async_trait]
impl InstanceRuntimeHost for VirtualInterface {
    async fn prepare(&self, _: Arc<CorePacketPlane>) -> Result<Option<Arc<dyn DhcpHost>>> {
        Ok(Some(Arc::new(VirtualInterface)))
    }

    async fn shutdown(&self) {}
}

impl VirtualTcpSocket for TcpStream {
    fn local_addr(&self) -> io::Result<SocketAddr> {
        TcpStream::local_addr(self)
    }
    fn peer_addr(&self) -> io::Result<SocketAddr> {
        TcpStream::peer_addr(self)
    }
}
#[async_trait]
impl VirtualTcpListener for TcpListener {
    type Socket = TcpStream;
    fn local_addr(&self) -> io::Result<SocketAddr> {
        TcpListener::local_addr(self)
    }
    async fn accept(&self) -> io::Result<(TcpStream, SocketAddr)> {
        TcpListener::accept(self).await
    }
}
#[async_trait]
impl VirtualUdpSocket for UdpSocket {
    fn local_addr(&self) -> io::Result<SocketAddr> {
        UdpSocket::local_addr(self)
    }
    async fn send_to(&self, data: &[u8], addr: SocketAddr) -> io::Result<usize> {
        UdpSocket::send_to(self, data, addr).await
    }
    async fn recv_from(&self, buf: &mut [u8]) -> io::Result<(usize, SocketAddr)> {
        UdpSocket::recv_from(self, buf).await
    }
}
fn local_bind(addr: Option<SocketAddr>) -> SocketAddr {
    addr.unwrap_or_else(|| (Ipv4Addr::UNSPECIFIED, 0).into())
}
#[async_trait]
impl VirtualTcpSocketFactory for Host {
    type Socket = TcpStream;
    async fn connect_tcp(&self, o: TcpConnectOptions) -> Result<TcpStream> {
        let sock = if o.remote_addr.is_ipv4() {
            tokio::net::TcpSocket::new_v4()?
        } else {
            tokio::net::TcpSocket::new_v6()?
        };
        if let Some(addr) = o.bind.local_addr {
            sock.bind(addr)?;
        }
        let s = sock.connect(o.remote_addr).await?;
        s.set_nodelay(true)?;
        Ok(s)
    }
}
#[async_trait]
impl VirtualTcpListenerFactory for Host {
    type Listener = TcpListener;
    async fn bind_tcp(&self, o: TcpListenOptions) -> Result<Arc<TcpListener>> {
        Ok(Arc::new(
            TcpListener::bind(local_bind(o.bind.local_addr)).await?,
        ))
    }
}
#[async_trait]
impl VirtualUdpSocketFactory for Host {
    type Socket = UdpSocket;
    async fn bind_udp(&self, o: UdpBindOptions) -> Result<Arc<UdpSocket>> {
        Ok(Arc::new(UdpSocket::bind(local_bind(o.local_addr)).await?))
    }
}
#[async_trait]
impl DnsResolver for Host {
    async fn resolve(&self, q: DnsQuery) -> Result<Vec<IpAddr>> {
        Ok(tokio::net::lookup_host((q.host.as_str(), 0))
            .await?
            .map(|s| s.ip())
            .collect())
    }
}
#[async_trait]
impl DnsRecordResolver for Host {
    async fn resolve_txt(&self, _: DnsQuery) -> Result<String> {
        anyhow::bail!("DNS TXT discovery is unavailable")
    }
    async fn resolve_srv(&self, _: DnsQuery) -> Result<Vec<DnsSrvRecord>> {
        anyhow::bail!("DNS SRV discovery is unavailable")
    }
}
#[async_trait]
impl ManualConnectorHost for Host {
    async fn local_addr_for_remote(&self, r: SocketAddr, _: SocketContext) -> Result<SocketAddr> {
        let addr: IpAddr = if r.is_ipv4() {
            Ipv4Addr::UNSPECIFIED.into()
        } else {
            Ipv6Addr::UNSPECIFIED.into()
        };
        let sock = UdpSocket::bind((addr, 0)).await?;
        sock.connect(r).await?;
        Ok(sock.local_addr()?)
    }
    async fn interface_addrs(&self) -> Result<ManualInterfaceAddrs> {
        Ok(ManualInterfaceAddrs {
            interface_ipv4s: self.v4.clone(),
            interface_ipv6s: self.v6.clone(),
            public_ipv6: None,
        })
    }
}
#[async_trait]
impl DirectConnectorHost for Host {
    async fn collect_ip_addrs(&self, _: &SocketContext) -> GetIpListResponse {
        GetIpListResponse::default()
    }
    fn mapped_listeners(&self) -> Vec<url::Url> {
        vec![]
    }
    fn is_local_ip(&self, ip: &IpAddr) -> bool {
        ip.is_loopback()
            || match ip {
                IpAddr::V4(ip) => self.v4.contains(ip),
                IpAddr::V6(ip) => self.v6.contains(ip),
            }
    }
    async fn preferred_ipv6_source(
        &self,
        _: Ipv6Addr,
        _: SocketContext,
    ) -> Option<PreferredIpv6Source> {
        None
    }
}
use crate::gateway::DataPlaneTcpStream;
use tokio::io::{AsyncReadExt, AsyncWriteExt, ReadHalf, WriteHalf};
use tokio::sync::Mutex;
use tokio_util::sync::CancellationToken;

struct Node {
    instance: Arc<CoreInstance<Host>>,
    rt: Runtime,
    shutdown: CancellationToken,
}
struct Stream {
    rx: Mutex<ReadHalf<DataPlaneTcpStream>>,
    tx: Mutex<WriteHalf<DataPlaneTcpStream>>,
    runtime: tokio::runtime::Handle,
    cancel: CancellationToken,
}

fn open(config: &str, ips: &str) -> Result<Node> {
    let rt = tokio::runtime::Builder::new_multi_thread()
        .worker_threads(2)
        .enable_all()
        .build()?;
    let mut host = Host {
        v4: vec![],
        v6: vec![],
    };
    for addr in ips.split_whitespace() {
        match addr.parse()? {
            IpAddr::V4(ip) => host.v4.push(ip),
            IpAddr::V6(ip) => host.v6.push(ip),
        }
    }
    let instance = rt.block_on(async {
        let (tx, mut rx) = tokio::sync::mpsc::channel::<Vec<u8>>(32);
        // No OS TUN is installed. Only flows opened by Burrow belong to the user-space stack.
        tokio::spawn(async move { while rx.recv().await.is_some() {} });
        let host = Arc::new(host);
        let mut adapters =
            CoreHostAdapters::new(host.clone(), host, Arc::new(tx), CoreProcessRuntime::new());
        adapters.config.set_smoltcp_stack(true);
        adapters.instance_runtime = Arc::new(VirtualInterface);
        let node = CoreInstance::from_toml(TomlConfig::new_from_str(config)?, adapters)?;
        node.start().await?;
        Ok::<_, anyhow::Error>(node)
    })?;
    Ok(Node {
        instance,
        rt,
        shutdown: CancellationToken::new(),
    })
}

// Go keeps each node and stream alive until all outstanding ABI calls finish.
// No borrowed C arguments survive a call.
#[unsafe(no_mangle)]
unsafe extern "C" fn burrow_et_open(config: *const c_char, ips: *const c_char) -> *mut Node {
    let Ok(s) = unsafe { CStr::from_ptr(config) }.to_str() else {
        return std::ptr::null_mut();
    };
    let Ok(ips) = unsafe { CStr::from_ptr(ips) }.to_str() else {
        return std::ptr::null_mut();
    };
    match open(s, ips) {
        Ok(n) => Box::into_raw(Box::new(n)),
        Err(_) => std::ptr::null_mut(),
    }
}

#[unsafe(no_mangle)]
extern "C" fn burrow_et_status(node: &Node) -> i64 {
    if node.instance.state() != CoreInstanceState::Running {
        return -1;
    }
    node.rt.block_on(async {
        let Some(ip) = node.instance.node_snapshot().await.ipv4_addr else {
            return 0;
        };
        if node.instance.route_snapshots().await.is_empty() {
            return 0;
        }
        i64::from(u32::from(ip.address()))
    })
}

#[unsafe(no_mangle)]
extern "C" fn burrow_et_dial_token(node: &Node) -> *mut CancellationToken {
    Box::into_raw(Box::new(node.shutdown.child_token()))
}

#[unsafe(no_mangle)]
extern "C" fn burrow_et_cancel_dial(token: &CancellationToken) {
    token.cancel()
}

#[unsafe(no_mangle)]
unsafe extern "C" fn burrow_et_drop_dial(token: *mut CancellationToken) {
    drop(unsafe { Box::from_raw(token) })
}

#[unsafe(no_mangle)]
unsafe extern "C" fn burrow_et_connect(
    node: &Node,
    token: &CancellationToken,
    target: *const c_char,
    wait_ms: u32,
    out: &mut usize,
) -> i32 {
    let Some(dst) = unsafe { CStr::from_ptr(target) }
        .to_str()
        .ok()
        .and_then(|s| s.parse().ok())
    else {
        return -1;
    };
    let result = node.rt.block_on(async {
        tokio::select! {
            _ = token.cancelled() => None,
            result = node.instance.data_plane_tcp_connect(dst, Duration::from_millis(wait_ms.into())) => Some(result),
        }
    });
    let stream = match result {
        Some(Ok(s)) => s,
        Some(Err(e)) => return e.kind() as i32,
        None => return 1,
    };
    let (rx, tx) = tokio::io::split(stream);
    let stream = Stream {
        rx: Mutex::new(rx),
        tx: Mutex::new(tx),
        runtime: node.rt.handle().clone(),
        cancel: node.shutdown.child_token(),
    };
    *out = Box::into_raw(Box::new(stream)) as usize;
    0
}

#[unsafe(no_mangle)]
unsafe extern "C" fn burrow_et_io(
    s: &Stream,
    write: i32,
    buf: *mut u8,
    len: usize,
    wait_ms: u32,
) -> i32 {
    let io = async {
        if write != 0 {
            let b = unsafe { std::slice::from_raw_parts(buf, len) };
            s.tx.lock().await.write(b).await
        } else {
            let b = unsafe { std::slice::from_raw_parts_mut(buf, len) };
            s.rx.lock().await.read(b).await
        }
    };
    s.runtime.block_on(async {
        tokio::select! {
            _ = s.cancel.cancelled() => -1,
            result = tokio::time::timeout(Duration::from_millis(wait_ms.into()), io) => match result {
                Ok(Ok(n)) => n as i32,
                Ok(Err(_)) => -1,
                Err(_) => -2,
            }
        }
    })
}

#[unsafe(no_mangle)]
extern "C" fn burrow_et_cancel_stream(s: &Stream) {
    s.cancel.cancel();
}

#[unsafe(no_mangle)]
unsafe extern "C" fn burrow_et_drop_stream(s: *mut Stream) {
    let stream = unsafe { Box::from_raw(s) };
    let h = stream.runtime.clone();
    let _enter = h.enter();
    drop(stream)
}

#[unsafe(no_mangle)]
extern "C" fn burrow_et_cancel(n: &Node) {
    n.shutdown.cancel()
}

#[unsafe(no_mangle)]
unsafe extern "C" fn burrow_et_close(n: *mut Node) {
    let node = unsafe { Box::from_raw(n) };
    node.shutdown.cancel();
    node.rt.block_on(node.instance.stop());
    drop(node.instance);
    drop(node.rt);
}
