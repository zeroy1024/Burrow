use ironrdp_egfx::{
    annex_b::{NalUnits, SequenceParameterSet, nal_unit_type},
    decode::{DecodedFrame, DecoderError, DecoderResult, H264Decoder, Yuv420Frame},
    pdu::{avc_to_annex_b, is_avc_format},
};
use std::ffi::c_void;
use std::ptr::NonNull;

unsafe extern "C" {
    fn burrow_video_new(
        sps: *const u8,
        ns: usize,
        pps: *const u8,
        np: usize,
        width: usize,
        height: usize,
    ) -> *mut c_void;
    fn burrow_video_free(v: *mut c_void);
    fn burrow_video_decode(
        v: *mut c_void,
        bytes: *const u8,
        n: usize,
        y: *mut u8,
        u: *mut u8,
        chroma_v: *mut u8,
    ) -> i32;
}

struct Session(NonNull<c_void>);
// A session is not thread-affine. Only its owning decoder calls it, synchronously.
unsafe impl Send for Session {}
impl Drop for Session {
    fn drop(&mut self) {
        unsafe { burrow_video_free(self.0.as_ptr()) }
    }
}

#[derive(Default)]
pub(super) struct Video {
    session: Option<Session>,
    sps: Vec<u8>,
    pps: Vec<u8>,
    sample: Vec<u8>,
    size: (u16, u16),
}

impl Video {
    fn prepare(&mut self, data: &[u8]) -> DecoderResult<()> {
        let annex;
        let input = if is_avc_format(data) {
            annex = avc_to_annex_b(data);
            &annex[..]
        } else {
            data
        };
        self.sample.clear();
        for unit in NalUnits::new(input) {
            match nal_unit_type(unit) {
                Some(kind @ (7 | 8)) => {
                    if unit.len() > 4096 {
                        return Err(DecoderError::msg("oversized AVC parameter set"));
                    }
                    let set = if kind == 7 {
                        &mut self.sps
                    } else {
                        &mut self.pps
                    };
                    if set != unit {
                        self.session = None;
                        set.clear();
                        set.extend_from_slice(unit)
                    }
                }
                Some(1 | 5) => {
                    let len = u32::try_from(unit.len())
                        .map_err(|_| DecoderError::msg("oversized AVC slice"))?;
                    self.sample.extend_from_slice(&len.to_be_bytes());
                    self.sample.extend_from_slice(unit);
                }
                _ => {}
            }
        }
        if self.sample.is_empty() || self.pps.is_empty() {
            return Err(DecoderError::msg("incomplete AVC picture"));
        }
        if self.session.is_none() {
            let s = SequenceParameterSet::parse(&self.sps)
                .ok_or_else(|| DecoderError::msg("invalid AVC SPS"))?;
            let (Ok(w), Ok(h)) = (u16::try_from(s.width), u16::try_from(s.height)) else {
                return Err(DecoderError::msg("invalid AVC dimensions"));
            };
            if !super::valid_size(w, h) {
                return Err(DecoderError::msg("unsupported AVC dimensions"));
            }
            let raw = unsafe {
                burrow_video_new(
                    self.sps.as_ptr(),
                    self.sps.len(),
                    self.pps.as_ptr(),
                    self.pps.len(),
                    usize::from(w),
                    usize::from(h),
                )
            };
            self.session =
                Some(Session(NonNull::new(raw).ok_or_else(|| {
                    DecoderError::msg("VideoToolbox initialization failed")
                })?));
            self.size = (w, h);
        }
        Ok(())
    }
}
impl H264Decoder for Video {
    fn wait_until_ready(&mut self) -> bool {
        // VideoToolbox can be unavailable in a sandbox or a VM. Probe a
        // real picture before the server selects a codec, then drop its state.
        let ok = self.decode_yuv420(super::graphics::IDR).is_ok();
        self.reset();
        ok
    }
    fn supports_yuv420(&self) -> bool {
        true
    }
    fn decode(&mut self, data: &[u8]) -> DecoderResult<DecodedFrame> {
        Ok(self.decode_yuv420(data)?.to_rgba())
    }
    fn decode_yuv420(&mut self, data: &[u8]) -> DecoderResult<Yuv420Frame> {
        self.prepare(data)?;
        let (w, h) = self.size;
        let stride = usize::from(w.div_ceil(2));
        let chroma = stride * usize::from(h.div_ceil(2));
        let mut y = vec![0; usize::from(w) * usize::from(h)];
        let mut u = vec![0; chroma];
        let mut v = vec![0; chroma];
        let session = self
            .session
            .as_ref()
            .ok_or_else(|| DecoderError::msg("missing decoder"))?;
        let ok = unsafe {
            burrow_video_decode(
                session.0.as_ptr(),
                self.sample.as_ptr(),
                self.sample.len(),
                y.as_mut_ptr(),
                u.as_mut_ptr(),
                v.as_mut_ptr(),
            )
        };
        if ok != 1 {
            return Err(DecoderError::msg("VideoToolbox decode failed"));
        }
        Yuv420Frame::new(w, h, y, usize::from(w), u, v, stride)
    }
    fn reset(&mut self) {
        *self = Self::default()
    }
}
