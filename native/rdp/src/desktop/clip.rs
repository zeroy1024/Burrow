//! MS-RDPECLIP, Unicode plain text only. No local clipboard API, paths,
//! delayed file transfers or remote access to arbitrary desktop contents.
use ironrdp_core::impl_as_any;
use ironrdp_pdu::{
    PduResult,
    gcc::{ChannelName, ChannelOptions},
    pdu_other_err,
};
use ironrdp_svc::{ChannelFlags, SvcClientProcessor, SvcMessage, SvcProcessor};

const MONITOR_READY: u16 = 1;
const FORMATS: u16 = 2;
const FORMATS_ACK: u16 = 3;
const REQUEST: u16 = 4;
const RESPONSE: u16 = 5;
const CAPS: u16 = 7;
const OK: u16 = 1;
const FAIL: u16 = 2;
const UNICODE: u32 = 13;
const LIMIT: usize = 1 << 20;
const MAX_PACKET: usize = 4 * LIMIT + 32;

#[derive(Default)]
pub(super) struct TextChannel {
    copy: bool,
    paste: bool,
    ready: bool,
    long_names: bool,
    requested: bool,
    pending: Option<String>,
    published: Option<Vec<u8>>,
    received: Option<String>,
}

impl std::fmt::Debug for TextChannel {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("TextChannel")
            .field("ready", &self.ready)
            .finish_non_exhaustive()
    }
}

fn message(kind: u16, flags: u16, body: &[u8]) -> SvcMessage {
    let mut b = Vec::with_capacity(8 + body.len());
    b.extend(kind.to_le_bytes());
    b.extend(flags.to_le_bytes());
    b.extend((body.len() as u32).to_le_bytes());
    b.extend(body);
    SvcMessage::from(b).with_flags(ChannelFlags::SHOW_PROTOCOL)
}

fn has_unicode(mut formats: &[u8], long: bool) -> bool {
    for _ in 0..1024 {
        if formats.len() < 4 {
            return false;
        }
        if formats[..4] == UNICODE.to_le_bytes() {
            return true;
        }
        let len = if long {
            let Some(n) = formats[4..]
                .as_chunks::<2>()
                .0
                .iter()
                .position(|c| *c == [0, 0])
            else {
                return false;
            };
            4 + 2 * (n + 1)
        } else {
            36
        };
        let Some(rest) = formats.get(len..) else {
            return false;
        };
        formats = rest;
    }
    false
}

impl TextChannel {
    pub(super) fn new(copy: bool, paste: bool) -> Self {
        Self {
            copy,
            paste,
            ..Default::default()
        }
    }
    pub(super) fn take(&mut self) -> Option<String> {
        self.received.take()
    }
    pub(super) fn offer(&mut self, text: &str) -> Option<SvcMessage> {
        if !self.paste || text.len() > LIMIT || text.contains('\0') {
            return None;
        }
        if !self.ready {
            self.pending = Some(text.to_owned());
            return None;
        }
        let normalized = text.replace("\r\n", "\n").replace('\n', "\r\n");
        let data = normalized
            .encode_utf16()
            .chain([0])
            .flat_map(u16::to_le_bytes)
            .collect::<Vec<_>>();
        self.published = Some(data);
        let mut body = UNICODE.to_le_bytes().to_vec();
        body.resize(if self.long_names { 6 } else { 36 }, 0);
        Some(message(FORMATS, 0, &body))
    }
    fn capabilities(&mut self, body: &[u8]) {
        if body.len() < 4 {
            return;
        }
        let mut rest = &body[4..];
        for _ in 0..u16::from_le_bytes([body[0], body[1]]).min(256) {
            if rest.len() < 4 {
                return;
            }
            let size = usize::from(u16::from_le_bytes([rest[2], rest[3]]));
            if size < 4 || size > rest.len() {
                return;
            }
            if rest[..2] == [1, 0] && size >= 12 {
                self.long_names = rest[8] & 2 != 0;
                return;
            }
            rest = &rest[size..];
        }
    }
}
impl_as_any!(TextChannel);
impl SvcClientProcessor for TextChannel {}
impl SvcProcessor for TextChannel {
    fn channel_name(&self) -> ChannelName {
        ChannelName::from_static(b"cliprdr\0")
    }
    fn channel_options(&self) -> ChannelOptions {
        ChannelOptions::INITIALIZED | ChannelOptions::SHOW_PROTOCOL
    }
    fn max_message_size(&self) -> Option<usize> {
        Some(MAX_PACKET)
    }
    fn process(&mut self, payload: &[u8]) -> PduResult<Vec<SvcMessage>> {
        if payload.len() < 8 || payload.len() > MAX_PACKET {
            return Err(pdu_other_err!("invalid clipboard size"));
        }
        let kind = u16::from_le_bytes([payload[0], payload[1]]);
        let flags = u16::from_le_bytes([payload[2], payload[3]]);
        let size = u32::from_le_bytes([payload[4], payload[5], payload[6], payload[7]]) as usize;
        let Some(body) = payload.get(8..8 + size) else {
            return Err(pdu_other_err!("truncated clipboard body"));
        };
        let mut reply = Vec::new();
        match kind {
            CAPS => self.capabilities(body),
            MONITOR_READY => {
                self.ready = true;
                let names = if self.long_names { 2 } else { 0 };
                reply.push(message(
                    CAPS,
                    0,
                    &[1, 0, 0, 0, 1, 0, 12, 0, 2, 0, 0, 0, names, 0, 0, 0],
                ));
                let initial = self.pending.take().and_then(|s| self.offer(&s));
                reply.push(initial.unwrap_or_else(|| message(FORMATS, 0, &[])));
            }
            FORMATS => {
                self.published = None;
                self.requested = self.ready && self.copy && has_unicode(body, self.long_names);
                self.received = Some(String::new());
                reply.push(message(FORMATS_ACK, OK, &[]));
                if self.requested {
                    reply.push(message(REQUEST, 0, &UNICODE.to_le_bytes()))
                }
            }
            FORMATS_ACK if flags & FAIL != 0 => self.published = None,
            REQUEST => {
                if self.paste
                    && body == UNICODE.to_le_bytes()
                    && let Some(data) = &self.published
                {
                    reply.push(message(RESPONSE, OK, data))
                } else {
                    reply.push(message(RESPONSE, FAIL, &[]))
                }
            }
            RESPONSE if self.requested => {
                self.requested = false;
                if flags & OK != 0 && body.len().is_multiple_of(2) && body.len() <= 2 * LIMIT + 2 {
                    let units = body
                        .as_chunks::<2>()
                        .0
                        .iter()
                        .map(|c| u16::from_le_bytes([c[0], c[1]]))
                        .take_while(|v| *v != 0);
                    let text =
                        char::decode_utf16(units).collect::<std::result::Result<String, _>>();
                    if let Ok(s) = text
                        && s.len() <= LIMIT
                    {
                        self.received = Some(s.replace("\r\n", "\n"))
                    }
                }
            }
            _ => {}
        }
        Ok(reply)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    fn feed(c: &mut TextChannel, kind: u16, flags: u16, body: &[u8]) -> Vec<SvcMessage> {
        c.process(&message(kind, flags, body).encode_unframed_pdu().unwrap())
            .unwrap()
    }
    #[test]
    fn only_text_and_only_in_granted_directions() {
        let mut c = TextChannel::new(true, false);
        feed(&mut c, MONITOR_READY, 0, &[]);
        assert!(c.offer("secret").is_none());
        let data = feed(&mut c, REQUEST, 0, &UNICODE.to_le_bytes());
        assert_eq!(data[0].encode_unframed_pdu().unwrap()[2], 2);
        let mut formats = [0; 36];
        formats[0] = 13;
        assert_eq!(feed(&mut c, FORMATS, 0, &formats).len(), 2);
        feed(&mut c, RESPONSE, OK, &[0x2d, 0x4e, 0, 0]);
        assert_eq!(c.take().as_deref(), Some("\u{4e2d}"));
        assert_eq!(feed(&mut c, FORMATS, 0, &[15, 0, 0, 0, 0, 0]).len(), 1);
        let mut c = TextChannel::new(false, true);
        feed(&mut c, MONITOR_READY, 0, &[]);
        assert_eq!(feed(&mut c, FORMATS, 0, &formats).len(), 1);
        assert!(c.offer("line\n").is_some());
        let data = feed(&mut c, REQUEST, 0, &UNICODE.to_le_bytes());
        assert_eq!(
            &data[0].encode_unframed_pdu().unwrap()[8..],
            b"l\0i\0n\0e\0\r\0\n\0\0\0"
        );
        assert!(c.process(&[1; 7]).is_err());
    }
}
