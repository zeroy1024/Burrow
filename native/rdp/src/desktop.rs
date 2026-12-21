//! RDP session ABI. Go owns TCP and the policy boundary. All returned
//! buffers are borrowed from this handle until the next call on the same handle.
//! No pointers into a Go allocation are stored by the connector.
mod clip;
mod graphics;
#[cfg(target_os = "macos")]
mod video;
use clip::TextChannel;
use ironrdp_connector::{
    BitmapConfig, ClientConnector, ClientConnectorState, Credentials, DesktopSize, Sequence,
    ServerName,
    connection_activation::{
        ConnectionActivationFactory, ConnectionActivationSequence, ConnectionActivationState,
    },
    credssp::{CredsspAuth, CredsspSequence},
};
use ironrdp_core::WriteBuf;
use ironrdp_displaycontrol::client::DisplayControlClient;
use ironrdp_dvc::DrdynvcClient;
use ironrdp_graphics::{image_processing::PixelFormat, pointer::DecodedPointer};
use ironrdp_pdu::{
    PduHint, RDP_HINT,
    input::{
        fast_path::{FastPathInputEvent as Event, KeyboardFlags},
        mouse::{MousePdu, PointerFlags},
    },
    nego::SecurityProtocol,
    rdp::capability_sets::InputFlags,
};
use ironrdp_session::{
    ActiveStage, ActiveStageBuilder, ActiveStageOutput as Output, DrawingOrdersConfig,
    encode_fastpath_input, image::DecodedImage,
};
use std::{
    panic::{AssertUnwindSafe, catch_unwind},
    ptr, slice,
    sync::Arc,
};

const INVALID: i32 = -1;
const SECURITY: i32 = -2;
const LOGIN: i32 = -3;
const PROTOCOL: i32 = -4;
const SIZE: i32 = -5;
const INPUT: i32 = -6;
const REDIRECT: i32 = -7;

type Result<T> = std::result::Result<T, i32>;

#[repr(C)]
#[derive(Default)]
struct Reply {
    wire: *const u8,
    len: usize,
    pixels: *const u8,
    cursor: *const u8,
    clipboard: *const u8,
    clip_len: usize,
    state: u32,
    need: u32,
    width: u32,
    height: u32,
    left: u32,
    top: u32,
    right: u32,
    bottom: u32,
    pointer: u32,
    cw: u32,
    ch: u32,
    hx: u32,
    hy: u32,
    capabilities: u32,
    graphics: u32,
}

struct Active {
    stage: ActiveStage,
    image: DecodedImage,
    activation: ConnectionActivationFactory,
    reactivating: Option<ConnectionActivationSequence>,
    flags: InputFlags,
    refresh_rect: bool,
    suppress_output: bool,
    dropped: u64,
    recovering: bool,
}

impl Active {
    fn redraw(&self, wire: &mut Vec<u8>) -> Result<()> {
        for packet in self
            .stage
            .request_full_redraw(
                self.image.width(),
                self.image.height(),
                self.refresh_rect,
                self.suppress_output,
            )
            .map_err(|_| PROTOCOL)?
        {
            wire.extend_from_slice(&packet);
        }
        Ok(())
    }
}

// Both an untouched canvas (zero alpha) and opaque black are blank.
// Check only on the one-shot activation deadline, never per update.
fn blank_canvas(rgba: &[u8]) -> bool {
    rgba.as_chunks::<4>()
        .0
        .iter()
        .all(|p| p[0] | p[1] | p[2] == 0)
}

struct Session {
    graphics: graphics::Graphics,
    connector: ClientConnector,
    nla: Option<CredsspSequence>,
    active: Option<Active>,
    wire: Vec<u8>,
    cursor: Option<Arc<DecodedPointer>>,
    host: String,
    tls_only: bool,
    secure: bool,
    dpi: u32,
    pending_resize: Option<(u32, u32)>,
    closed: bool,
    clipboard: Option<String>,
}

fn valid_size(w: u16, h: u16) -> bool {
    w > 0 && h > 0 && w <= 8192 && h <= 8192 && u32::from(w) * u32::from(h) <= 16 << 20
}
fn canvas(size: DesktopSize) -> Result<DecodedImage> {
    if !valid_size(size.width, size.height) {
        return Err(SIZE);
    }
    Ok(DecodedImage::new(
        PixelFormat::RgbA32,
        size.width,
        size.height,
    ))
}

fn release_native_heap() {
    #[cfg(target_os = "macos")]
    {
        unsafe extern "C" {
            fn malloc_zone_pressure_relief(zone: *mut std::ffi::c_void, goal: usize) -> usize;
        }
        unsafe {
            malloc_zone_pressure_relief(ptr::null_mut(), 0);
        }
    }
    #[cfg(all(target_os = "linux", target_env = "gnu"))]
    {
        unsafe extern "C" {
            fn malloc_trim(pad: usize) -> i32;
        }
        unsafe {
            malloc_trim(0);
        }
    }
}

// ironrdp-session's ResetGraphics path clears and resizes DecodedImage's Vec
// without shrinking capacity, stranding peak 4K buffers after downsizing.
fn compact_downsized_image(
    stage: &mut ActiveStage,
    image: &mut DecodedImage,
    prev_pixels: u32,
    painted: bool,
) -> Result<()> {
    let (w, h) = (image.width(), image.height());
    if u32::from(w) * u32::from(h) >= prev_pixels {
        return Ok(());
    }
    let mut compact = canvas(DesktopSize {
        width: w,
        height: h,
    })?;
    if painted {
        let pixels = image.data().to_vec();
        let full = ironrdp_pdu::geometry::ExclusiveRectangle {
            left: 0,
            top: 0,
            right: w,
            bottom: h,
        };
        stage
            .composite_rgba32(&mut compact, [(full, pixels)])
            .map_err(|_| PROTOCOL)?;
        let _ = stage.take_damage_regions();
    }
    *image = compact;
    release_native_heap();
    Ok(())
}

fn u16_at(data: &[u8], at: usize) -> Result<u16> {
    let b = data.get(at..at + 2).ok_or(INVALID)?;
    Ok(u16::from_le_bytes([b[0], b[1]]))
}

fn field<'a>(data: &mut &'a [u8]) -> Result<&'a str> {
    let len = usize::from(u16_at(data, 0)?);
    let s = std::str::from_utf8(data.get(2..2 + len).ok_or(INVALID)?).map_err(|_| INVALID)?;
    if s.contains(['\0', '\n', '\r']) {
        return Err(INVALID);
    }
    *data = &data[2 + len..];
    Ok(s)
}

// IronRDP 0.13 advertises Monitor Layout whenever the peer supports extended
// GCC data, even for one desktop. Some Server 2008 R2 sessions then report
// logon before Font Map but stop sending graphics. Match FreeRDP's default
// for single-screen clients. Keep the connector's state and X.224 output
// in sync. Display Control (dynamic resize) is a separate virtual channel.
fn single_screen_initial(
    initial: &mut ironrdp_pdu::mcs::ConnectInitial,
    out: &mut WriteBuf,
) -> Result<()> {
    use ironrdp_pdu::gcc::ClientEarlyCapabilityFlags as Flags;

    let blocks = initial.conference_create_request.gcc_blocks();
    if blocks.monitor.is_some() || blocks.monitor_extended.is_some() {
        return Ok(());
    }
    let Some(mut flags) = blocks.core.optional_data.early_capability_flags else {
        return Ok(());
    };
    if !flags.contains(Flags::SUPPORT_MONITOR_LAYOUT_PDU) {
        return Ok(());
    }
    flags.remove(Flags::SUPPORT_MONITOR_LAYOUT_PDU);
    let mut blocks = blocks.clone();
    blocks.core.optional_data.early_capability_flags = Some(flags);
    initial.conference_create_request =
        ironrdp_pdu::gcc::ConferenceCreateRequest::new(blocks).map_err(|_| PROTOCOL)?;
    out.clear();
    ironrdp_connector::encode_x224_packet(initial, out).map_err(|_| PROTOCOL)?;
    Ok(())
}

impl Session {
    fn new(data: &[u8]) -> Result<Self> {
        let (width, height) = (u16_at(data, 0)?, u16_at(data, 2)?);
        let dpi = u32::from(u16_at(data, 4)?);
        let options = u16_at(data, 6)?;
        let tls_only = options & 1 != 0;
        let mut tail = &data[8..];
        let host = field(&mut tail)?.to_owned();
        if host.is_empty()
            || !tail.is_empty()
            || !valid_size(width, height)
            || !(100..=200).contains(&dpi)
        {
            return Err(INVALID);
        }
        let mut cfg = super::config();
        cfg.desktop_size = DesktopSize { width, height };
        cfg.desktop_scale_factor = dpi;
        cfg.support_dyn_vc_gfx_protocol = true;
        cfg.enable_credssp = !tls_only;
        cfg.enable_tls = tls_only;
        cfg.autologon = tls_only;
        cfg.bitmap = Some(BitmapConfig {
            lossy_compression: false,
            color_depth: 32,
            // Preserve exact Bitmap/Orders colors on classic servers. The
            // separate graphics DVC negotiates its own modern codecs.
            codecs: Default::default(),
            drawing_orders: true,
        });
        let graphics = graphics::Graphics::default();
        let handler = graphics.clone();
        let dvc = DrdynvcClient::new()
            .with_max_transport_message_size(16 << 20)
            .with_dynamic_channel_factory(ironrdp_egfx::CHANNEL_NAME, move || handler.channel())
            .with_dynamic_channel(DisplayControlClient::new(|_| Ok(Vec::new())));
        let mut connector =
            ClientConnector::new(cfg, ([127, 0, 0, 1], 0).into()).with_static_channel(dvc);
        if options & 6 != 0 {
            connector.attach_static_channel(TextChannel::new(options & 2 != 0, options & 4 != 0));
        }
        Ok(Self {
            connector,
            graphics,
            host,
            tls_only,
            dpi,
            active: None,
            nla: None,
            wire: Vec::new(),
            cursor: None,
            pending_resize: None,
            secure: false,
            closed: false,
            clipboard: None,
        })
    }

    fn hint(&self) -> Option<&dyn PduHint> {
        if let Some(a) = self.active.as_ref() {
            if let Some(seq) = a.reactivating.as_ref() {
                return seq.next_pdu_hint();
            }
            return Some(&RDP_HINT);
        }
        if let Some(seq) = self.nla.as_ref() {
            return seq.next_pdu_hint();
        }
        self.connector.next_pdu_hint()
    }

    fn negotiation(&self) -> Result<()> {
        let ClientConnectorState::EnhancedSecurityUpgrade { selected_protocol } =
            self.connector.state
        else {
            return Err(SECURITY);
        };
        if (self.tls_only && selected_protocol == SecurityProtocol::SSL)
            || (!self.tls_only
                && (selected_protocol == SecurityProtocol::HYBRID
                    || selected_protocol == SecurityProtocol::HYBRID_EX))
        {
            Ok(())
        } else {
            Err(SECURITY)
        }
    }

    fn tls_ready(&mut self, mut data: &[u8], out: &mut WriteBuf) -> Result<()> {
        self.negotiation()?;
        let username = field(&mut data)?.to_owned();
        let domain = field(&mut data)?;
        let password = field(&mut data)?.to_owned();
        if self.secure || data.is_empty() || username.is_empty() {
            return Err(SECURITY);
        }
        self.connector.config.domain = (!domain.is_empty()).then(|| domain.to_owned());
        self.connector.config.credentials = Credentials::UsernamePassword { username, password };
        self.connector.mark_security_upgrade_as_done();
        self.secure = true;
        if !self.tls_only {
            let (mut sequence, request) = CredsspSequence::init_for_connector(
                &self.connector,
                ServerName::new(&self.host),
                data.to_vec(),
                CredsspAuth::Ntlm,
            )
            .map_err(|_| LOGIN)?;
            let result = sequence
                .process_ts_request(request)
                .resolve_to_result()
                .map_err(|_| LOGIN)?;
            sequence
                .handle_process_result(result, out)
                .map_err(|_| LOGIN)?;
            self.nla = Some(sequence);
        }
        Ok(())
    }

    // The activation factory clones Config for every later resize. Once
    // Client Info is encoded it must not retain the password in those clones.
    fn discard_password(&mut self) {
        if let Credentials::UsernamePassword { password, .. } =
            &mut self.connector.config.credentials
        {
            let mut secret = std::mem::take(password).into_bytes();
            secret.fill(0);
            std::hint::black_box(&secret);
        }
    }

    fn connect(&mut self, data: &[u8], out: &mut WriteBuf) -> Result<()> {
        if let Some(mut seq) = self.nla.take() {
            if let Some(request) = seq.decode_server_message(data).map_err(|_| LOGIN)? {
                // With NTLM selected there must never be a KDC network request.
                let result = seq
                    .process_ts_request(request)
                    .resolve_to_result()
                    .map_err(|_| LOGIN)?;
                seq.handle_process_result(result, out).map_err(|_| LOGIN)?;
            }
            if seq.next_pdu_hint().is_some() {
                self.nla = Some(seq)
            } else {
                self.connector.complete_credssp(seq).map_err(|_| LOGIN)?
            }
            return Ok(());
        }
        if self.connector.should_perform_security_upgrade() {
            return Err(SECURITY);
        }
        self.connector
            .step(data, None, out)
            .map_err(|_| if self.secure { PROTOCOL } else { SECURITY })?;
        if matches!(
            self.connector.state,
            ClientConnectorState::ConnectTimeAutoDetection { .. }
        ) {
            self.discard_password();
        }
        if !self.secure
            && !matches!(
                self.connector.state,
                ClientConnectorState::ConnectionInitiationWaitConfirm { .. }
                    | ClientConnectorState::EnhancedSecurityUpgrade { .. }
            )
        {
            return Err(SECURITY);
        }
        if let ClientConnectorState::BasicSettingsExchangeWaitResponse { connect_initial } =
            &mut self.connector.state
        {
            single_screen_initial(connect_initial, out)?;
        }
        if let Some(outcome) = self.connector.state.take_outcome() {
            let r = outcome.into_connected().map_err(|_| REDIRECT)?;
            if !self.secure {
                return Err(SECURITY);
            }
            let image = canvas(r.desktop_size)?;
            let mut stage = ActiveStageBuilder {
                static_channels: r.static_channels,
                user_channel_id: r.user_channel_id,
                io_channel_id: r.io_channel_id,
                message_channel_id: r.message_channel_id,
                share_id: r.share_id,
                compression_type: r.compression_type,
                enable_server_pointer: r.enable_server_pointer,
                pointer_software_rendering: r.pointer_software_rendering,
            }
            .build();
            stage.set_drawing_orders(
                r.drawing_orders_color_depth
                    .map(|color_depth| DrawingOrdersConfig { color_depth }),
            );
            self.active = Some(Active {
                stage,
                image,
                activation: r.activation_factory,
                reactivating: None,
                flags: r.input_flags,
                refresh_rect: r.refresh_rect_support,
                suppress_output: r.suppress_output_support,
                dropped: 0,
                recovering: false,
            });
        }
        Ok(())
    }

    fn frame(&mut self, data: &[u8], reply: &mut Reply, out: &mut WriteBuf) -> Result<()> {
        let a = self.active.as_mut().ok_or(INVALID)?;
        if let Some(seq) = a.reactivating.as_mut() {
            // Server 2008 can interleave active-session notifications with
            // the finalization handshake. Replay those on the active stage
            // in wire order alongside deferred Fast-Path updates. Leave
            // control, error and unrecognized PDUs to the strict handshake.
            use ironrdp_pdu::rdp::headers::{ShareDataPdu, decode_share_data};
            if !data.is_empty()
                && let Ok(ctx) = ironrdp_pdu::mcs::decode_send_data_indication(data)
            {
                // The activation sequence only owns the global I/O channel.
                // ActiveStage validates and routes all other channel IDs.
                let defer = ctx.channel_id != seq.io_channel_id()
                    || (matches!(
                        seq.connection_activation_state(),
                        ConnectionActivationState::ConnectionFinalization { .. }
                    ) && decode_share_data(ctx).is_ok_and(|share| {
                        matches!(
                            share.pdu,
                            ShareDataPdu::Update(_)
                                | ShareDataPdu::Pointer(_)
                                | ShareDataPdu::SaveSessionInfo(_)
                                | ShareDataPdu::StatusInfoPdu(_)
                                | ShareDataPdu::PlaySound(_)
                                | ShareDataPdu::SetKeyboardIndicators(_)
                                | ShareDataPdu::SetKeyboardImeStatus(_)
                        )
                    }));
                if defer {
                    reply.graphics = graphics::DEFER;
                    return Ok(());
                }
            }
            seq.step(data, None, out).map_err(|_| PROTOCOL)?;
            if let ConnectionActivationState::Finalized {
                desktop_size,
                share_id,
                input_flags,
                static_channel_chunk_size,
                enable_server_pointer,
                pointer_software_rendering,
                drawing_orders_color_depth,
                refresh_rect_support,
                suppress_output_support,
                ..
            } = seq.connection_activation_state()
            {
                if !a.stage.reactivate(
                    seq.io_channel_id(),
                    seq.user_channel_id(),
                    share_id,
                    enable_server_pointer,
                    pointer_software_rendering,
                    static_channel_chunk_size,
                ) {
                    return Err(PROTOCOL);
                }
                a.stage.set_drawing_orders(
                    drawing_orders_color_depth
                        .map(|color_depth| DrawingOrdersConfig { color_depth }),
                );
                let prev_size = (a.image.width(), a.image.height());
                a.image = canvas(desktop_size)?;
                if prev_size != (desktop_size.width, desktop_size.height) {
                    release_native_heap();
                }
                a.flags = input_flags;
                a.refresh_rect = refresh_rect_support;
                a.suppress_output = suppress_output_support;
                a.recovering = false;
                a.reactivating = None;
                // Replay pending control/channel messages before recovery.
                // Toggling Suppress Output here can precede the channel ACK.
                reply.pointer = 1;
            }
            return Ok(());
        }
        let info = ironrdp_pdu::find_size(data)
            .map_err(|_| PROTOCOL)?
            .ok_or(PROTOCOL)?;
        if info.length != data.len() {
            return Err(PROTOCOL);
        }
        let prev_pixels = u32::from(a.image.width()) * u32::from(a.image.height());
        let updates = a
            .stage
            .process(&mut a.image, info.action, data, None)
            .map_err(|_| PROTOCOL)?;
        if !valid_size(a.image.width(), a.image.height()) {
            return Err(SIZE);
        }
        let painted = updates
            .iter()
            .any(|u| matches!(u, Output::GraphicsUpdate(_)));
        compact_downsized_image(&mut a.stage, &mut a.image, prev_pixels, painted)?;
        reply.graphics = self.graphics.flags();
        if info.action == ironrdp_pdu::Action::FastPath {
            reply.graphics |= graphics::marker(data).unwrap_or_default();
        }
        for event in updates {
            match event {
                Output::ResponseFrame(bytes) => self.wire.extend_from_slice(&bytes),
                Output::GraphicsUpdate(r) => {
                    if reply.right == 0 {
                        reply.left = u32::from(r.left);
                        reply.top = u32::from(r.top)
                    }
                    reply.left = reply.left.min(u32::from(r.left));
                    reply.top = reply.top.min(u32::from(r.top));
                    reply.right = reply.right.max(u32::from(r.right) + 1);
                    reply.bottom = reply.bottom.max(u32::from(r.bottom) + 1);
                }
                Output::PointerDefault => reply.pointer = 1,
                Output::PointerHidden => reply.pointer = 2,
                Output::PointerBitmap(cursor) => {
                    if cursor.width > 512
                        || cursor.height > 512
                        || cursor.bitmap_data.len()
                            != usize::from(cursor.width) * usize::from(cursor.height) * 4
                    {
                        return Err(SIZE);
                    }
                    reply.pointer = 3;
                    reply.cw = u32::from(cursor.width);
                    reply.ch = u32::from(cursor.height);
                    reply.hx = u32::from(cursor.hotspot_x);
                    reply.hy = u32::from(cursor.hotspot_y);
                    reply.cursor = cursor.bitmap_data.as_ptr();
                    self.cursor = Some(cursor);
                }
                // Forward only the completion bit, never the session ID,
                // identity or auto-reconnect cookie.
                Output::SaveSessionInfo {
                    logon_complete: true,
                } => {
                    reply.graphics |= graphics::LOGON_COMPLETE;
                }
                Output::Terminate(_) => self.closed = true,
                Output::DeactivateAll => a.reactivating = Some(a.activation.create()),
                Output::ServerRedirection(_) => return Err(REDIRECT),
                Output::AutoReconnectFailed => return Err(LOGIN),
                _ => {}
            }
        }
        // Never request a second login on codec failure. Ask for a new
        // screen through the negotiated channel, at most once per loss.
        let dropped = a
            .stage
            .get_dvc::<ironrdp_egfx::client::GraphicsPipelineClient>()
            .map_or(0, |c| c.processor().dropped_updates());
        let loss = a.stage.take_bitmap_recovery_request() || dropped > a.dropped;
        a.dropped = dropped;
        if loss && !a.recovering && a.reactivating.is_none() {
            a.recovering = true;
            a.redraw(&mut self.wire)?;
        } else if !loss && reply.right != 0 {
            a.recovering = false;
        }
        Ok(())
    }

    fn input(&mut self, data: &[u8]) -> Result<()> {
        let active = self.active.as_mut().ok_or(INVALID)?;
        if active.reactivating.is_some() {
            return Ok(());
        }
        let mut events = Vec::new();
        for e in data.chunks(8) {
            if e.len() != 8 {
                return Err(INVALID);
            }
            let (x, y, flags) = (u16_at(e, 2)?, u16_at(e, 4)?, u16_at(e, 6)?);
            match e[0] {
                1 | 2 => {
                    let mut f = if e[1] != 0 {
                        KeyboardFlags::empty()
                    } else {
                        KeyboardFlags::RELEASE
                    };
                    if e[0] == 1 {
                        if x >> 8 == 0xe0 {
                            f |= KeyboardFlags::EXTENDED
                        }
                        events.push(Event::KeyboardEvent(f, x as u8));
                    } else {
                        if !active.flags.contains(InputFlags::UNICODE) {
                            return Err(INPUT);
                        }
                        events.push(Event::UnicodeKeyboardEvent(f, x));
                    }
                }
                3 => events.push(Event::MouseEvent(MousePdu {
                    flags: PointerFlags::from_bits_retain(flags),
                    x_position: x,
                    y_position: y,
                    number_of_wheel_rotation_units: i16::from(e[1] as i8),
                })),
                _ => return Err(INVALID),
            }
        }
        if !active
            .flags
            .intersects(InputFlags::FASTPATH_INPUT | InputFlags::FASTPATH_INPUT_2)
        {
            return Err(INPUT);
        }
        for frame in encode_fastpath_input(&events).map_err(|_| INPUT)? {
            self.wire.extend_from_slice(&frame)
        }
        Ok(())
    }

    fn step(&mut self, op: u32, data: &[u8], reply: &mut Reply) -> Result<()> {
        self.wire.fill(0);
        self.wire.clear();
        if self.wire.capacity() > 256 * 1024 {
            self.wire = Vec::new();
        }
        let mut buf = WriteBuf::new();
        match op {
            0 if self.active.is_some() => self.frame(data, reply, &mut buf)?,
            0 => self.connect(data, &mut buf)?,
            1 => self.tls_ready(data, &mut buf)?,
            2 => {
                let hint = self.hint().ok_or(INVALID)?;
                reply.need = match hint.find_size(data).map_err(|_| PROTOCOL)? {
                    Some((true, size)) if size > 0 && size <= 1 << 20 => size as u32,
                    None if data.len() < 32 => data.len() as u32 + 1,
                    _ => return Err(PROTOCOL),
                };
            }
            6 if self.active.is_some() => {} // borrow current canvas without advancing the session
            7 | 8 => {
                let a = self.active.as_ref().ok_or(INVALID)?;
                if a.reactivating.is_none() && (op == 8 || blank_canvas(a.image.data())) {
                    a.redraw(&mut self.wire)?;
                }
            }
            3 => self.input(data)?,
            4 => {
                let (width, height) = (u16_at(data, 0)?, u16_at(data, 2)?);
                if !valid_size(width, height) {
                    return Err(SIZE);
                }
                self.pending_resize = Some((u32::from(width), u32::from(height)));
            }
            5 => {
                let a = self.active.as_mut().ok_or(INVALID)?;
                let text = std::str::from_utf8(data).map_err(|_| INVALID)?;
                if let Some(offer) = a
                    .stage
                    .get_svc_processor_mut::<TextChannel>()
                    .and_then(|clip| clip.offer(text))
                {
                    let packet = a
                        .stage
                        .process_svc_processor_messages::<TextChannel>(vec![offer].into())
                        .map_err(|_| PROTOCOL)?;
                    self.wire.extend_from_slice(&packet);
                }
            }
            _ => return Err(INVALID),
        }
        self.wire.extend_from_slice(buf.filled());
        if let Some(a) = self.active.as_mut() {
            if op == 0 {
                self.clipboard = a
                    .stage
                    .get_svc_processor_mut::<TextChannel>()
                    .and_then(TextChannel::take);
                if let Some(text) = self.clipboard.as_ref() {
                    reply.clipboard = text.as_ptr();
                    reply.clip_len = text.len();
                }
            }
            reply.width = u32::from(a.image.width());
            reply.height = u32::from(a.image.height());
            reply.pixels = a.image.data().as_ptr();
            reply.capabilities = u32::from(a.flags.contains(InputFlags::UNICODE));
            if a.refresh_rect || a.suppress_output {
                reply.capabilities |= 4 | 8; // blank check (7) and explicit repaint (8)
            }
            if !matches!(op, 2 | 6 | 7 | 8)
                && a.reactivating.is_none()
                && a.stage.display_control_ready() == Some(true)
            {
                reply.capabilities |= 2;
                if let Some((w, h)) = self.pending_resize.take()
                    && (w, h) != (reply.width, reply.height)
                    && let Some(Ok(packet)) = a.stage.encode_resize(w, h, Some(self.dpi), None)
                {
                    self.wire.extend_from_slice(&packet)
                }
            }
        }
        reply.wire = self.wire.as_ptr();
        reply.len = self.wire.len();
        reply.state = if self.closed {
            4
        } else if self
            .active
            .as_ref()
            .is_some_and(|a| a.reactivating.is_none())
        {
            3
        } else if self.connector.should_perform_security_upgrade() {
            self.negotiation()?;
            2
        } else if self.hint().is_some() {
            1
        } else {
            0
        };
        Ok(())
    }
}

impl Drop for Session {
    fn drop(&mut self) {
        self.discard_password();
        self.wire.fill(0);
        let had_active = self.active.take().is_some();
        self.cursor = None;
        self.clipboard = None;
        self.wire = Vec::new();
        if had_active {
            release_native_heap();
        }
    }
}

#[unsafe(no_mangle)]
extern "C" fn burrow_rdp_abi() -> u32 {
    3
}

#[unsafe(no_mangle)]
unsafe extern "C" fn burrow_rdp_create(bytes: *const u8, len: usize) -> *mut Session {
    if bytes.is_null() || len > 8192 {
        return ptr::null_mut();
    }
    catch_unwind(|| {
        Session::new(unsafe { slice::from_raw_parts(bytes, len) })
            .ok()
            .map(|s| Box::into_raw(Box::new(s)))
    })
    .ok()
    .flatten()
    .unwrap_or(ptr::null_mut())
}

#[unsafe(no_mangle)]
unsafe extern "C" fn burrow_rdp_call(
    session: *mut Session,
    op: u32,
    bytes: *const u8,
    len: usize,
    out: *mut Reply,
) -> i32 {
    if session.is_null() || out.is_null() || len > 1 << 21 || (len > 0 && bytes.is_null()) {
        return INVALID;
    }
    catch_unwind(AssertUnwindSafe(|| {
        let data = if len == 0 {
            &[]
        } else {
            unsafe { slice::from_raw_parts(bytes, len) }
        };
        let mut reply = Reply::default();
        match unsafe { &mut *session }.step(op, data, &mut reply) {
            Ok(()) => {
                unsafe { out.write(reply) };
                0
            }
            Err(e) => e,
        }
    }))
    .unwrap_or(PROTOCOL)
}

#[unsafe(no_mangle)]
unsafe extern "C" fn burrow_rdp_free(s: *mut Session) {
    if !s.is_null() {
        let _ = catch_unwind(AssertUnwindSafe(|| drop(unsafe { Box::from_raw(s) })));
    }
}

#[cfg(test)]
mod nla {
    use super::*;
    use ironrdp_connector::sspi::{
        AuthIdentity, Username,
        credssp::{CredSspServer, CredentialsProxy, ServerMode, ServerState, TsRequest},
        ntlm::NtlmConfig,
    };

    struct Fixture;
    impl CredentialsProxy for Fixture {
        type AuthenticationData = AuthIdentity;
        fn auth_data(&mut self) -> std::io::Result<Vec<AuthIdentity>> {
            Ok(vec![self.auth_data_by_user(
                &Username::parse("localfixture").unwrap(),
            )?])
        }

        fn auth_data_by_user(&mut self, username: &Username) -> std::io::Result<AuthIdentity> {
            if username != &Username::parse("localfixture").unwrap() {
                return Err(std::io::ErrorKind::NotFound.into());
            }
            Ok(AuthIdentity {
                username: username.clone(),
                password: "example-only".into(),
            })
        }
    }

    fn push_field(b: &mut Vec<u8>, value: &str) {
        b.extend((value.len() as u16).to_le_bytes());
        b.extend(value.as_bytes());
    }

    fn exchange(password: &str, key: &[u8], protocol: u8) -> Result<()> {
        let mut config = vec![0, 4, 0, 3, 100, 0, 0, 0];
        push_field(&mut config, "fixture.invalid");
        let mut client = Session::new(&config)?;
        let mut reply = Reply::default();
        client.step(0, &[], &mut reply)?;
        assert_eq!(reply.state, 1);
        let confirm = [
            3,
            0,
            0,
            19,
            14,
            0xd0,
            0,
            0,
            0,
            0,
            0,
            2,
            u8::from(protocol == 8),
            8,
            0,
            protocol,
            0,
            0,
            0,
        ];
        client.step(0, &confirm, &mut reply)?;
        assert_eq!(reply.state, 2);
        let mut credentials = Vec::new();
        push_field(&mut credentials, "localfixture");
        push_field(&mut credentials, "");
        push_field(&mut credentials, password);
        credentials.extend(key);
        client.step(1, &credentials, &mut reply)?;
        let mut server = CredSspServer::new(
            b"fixture transport key".to_vec(),
            Fixture,
            ServerMode::Ntlm(NtlmConfig {
                client_computer_name: Some("fixture.invalid".into()),
            }),
        )
        .unwrap();
        for _ in 0..6 {
            let request = TsRequest::from_buffer(&client.wire).map_err(|_| PROTOCOL)?;
            match server
                .process(request)
                .resolve_to_result()
                .map_err(|_| LOGIN)?
            {
                ServerState::ReplyNeeded(next) => {
                    let mut data = Vec::new();
                    next.encode_ts_request(&mut data).unwrap();
                    assert_eq!(
                        client.hint().unwrap().find_size(&data).unwrap(),
                        Some((true, data.len()))
                    );
                    client.step(0, &data, &mut reply)?;
                }
                ServerState::Finished(identity) => {
                    assert_eq!(identity.username, Username::parse("localfixture").unwrap());
                    if protocol == 8 {
                        assert_eq!(reply.state, 1);
                        client.step(0, &[0; 4], &mut reply)?;
                    }
                    assert!(client.nla.is_none() && !client.connector.should_perform_credssp());
                    assert_eq!(reply.state, 0);
                    client.step(0, &[], &mut reply)?;
                    use ironrdp_pdu::gcc::ClientEarlyCapabilityFlags as Flags;
                    let ClientConnectorState::BasicSettingsExchangeWaitResponse { connect_initial } =
                        &client.connector.state
                    else {
                        return Err(PROTOCOL);
                    };
                    let gcc = connect_initial.conference_create_request.gcc_blocks();
                    let flags = gcc.core.optional_data.early_capability_flags.unwrap();
                    assert!(!flags.contains(Flags::SUPPORT_MONITOR_LAYOUT_PDU));
                    assert!(
                        flags.contains(
                            Flags::SUPPORT_DYN_VC_GFX_PROTOCOL | Flags::WANT_32_BPP_SESSION
                        )
                    );
                    assert_eq!(gcc.message_channel.is_some(), protocol == 8);
                    let mut encoded = WriteBuf::new();
                    ironrdp_connector::encode_x224_packet(connect_initial, &mut encoded).unwrap();
                    assert_eq!(client.wire, encoded.filled());
                    return Ok(());
                }
            }
        }
        Err(PROTOCOL)
    }

    #[test]
    fn hybrid_and_extended() {
        for protocol in [2, 8] {
            assert_eq!(
                exchange("example-only", b"fixture transport key", protocol),
                Ok(())
            );
        }
    }

    #[test]
    fn reject_unbound_or_incorrect_fixture_credentials() {
        assert_eq!(
            exchange("incorrect", b"fixture transport key", 2),
            Err(LOGIN)
        );
        assert_eq!(
            exchange("example-only", b"a different transport key", 2),
            Err(LOGIN)
        );
    }
}

unsafe extern "C" {
    fn ossl_step(engine: usize, op: i32, buf: *mut u8, n: i32) -> isize;
}

// Operations are serialized by the Go transport. No borrowed buffer survives a call.
#[unsafe(no_mangle)]
unsafe extern "C" fn burrow_rdp_tls(engine: usize, op: i32, buf: *mut u8, n: i32) -> isize {
    if n < 0 || (op != 0 && n > 0 && buf.is_null()) {
        return -1;
    }
    unsafe { ossl_step(engine, op, buf, n) }
}

#[test]
fn black_canvas_ignores_alpha_but_preserves_any_visible_content() {
    assert!(blank_canvas(&[0, 0, 0, 0, 0, 0, 0, 255]));
    for channel in 0..3 {
        let mut pixels = [0; 32];
        pixels[28 + channel] = 1;
        assert!(!blank_canvas(&pixels));
    }
}

#[test]
fn compact_downsized_image_reallocates_and_preserves_painted_pixels() {
    use ironrdp_pdu::geometry::ExclusiveRectangle;

    let mut stage = ActiveStageBuilder {
        static_channels: Default::default(),
        user_channel_id: 1,
        io_channel_id: 2,
        message_channel_id: None,
        share_id: 1,
        compression_type: None,
        enable_server_pointer: false,
        pointer_software_rendering: false,
    }
    .build();
    let mut img = canvas(DesktopSize {
        width: 8,
        height: 8,
    })
    .unwrap();
    let mut sample = vec![0u8; 8 * 8 * 4];
    for px in sample.as_chunks_mut::<4>().0 {
        px.copy_from_slice(&[12, 34, 56, 255]);
    }
    stage
        .composite_rgba32(
            &mut img,
            [(
                ExclusiveRectangle {
                    left: 0,
                    top: 0,
                    right: 8,
                    bottom: 8,
                },
                sample.clone(),
            )],
        )
        .unwrap();
    let _ = stage.take_damage_regions();

    // Same or grown size keeps the existing buffer untouched.
    let before = img.data().as_ptr();
    compact_downsized_image(&mut stage, &mut img, 8 * 8, true).unwrap();
    assert_eq!(img.data().as_ptr(), before);

    // Downsize with painted pixels reallocates and preserves every pixel.
    compact_downsized_image(&mut stage, &mut img, 64 * 64, true).unwrap();
    assert_eq!(img.data(), sample.as_slice());
    assert!(stage.take_damage_regions().is_empty());

    // Downsize without painted pixels drops prior buffer cleanly.
    compact_downsized_image(&mut stage, &mut img, 64 * 64, false).unwrap();
    assert!(blank_canvas(img.data()));
}
