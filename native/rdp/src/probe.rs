//! Test-only entry points for the isolated handshake and pixel probe.
use super::config;
use ironrdp_connector::{ClientConnector, Sequence};
use ironrdp_core::{WriteBuf, decode};
use ironrdp_graphics::image_processing::PixelFormat;
use ironrdp_pdu::bitmap::BitmapUpdateData;
use ironrdp_session::{fast_path::ProcessorBuilder, image::DecodedImage};
use std::{
    panic::{AssertUnwindSafe, catch_unwind},
    ptr, slice,
};

fn connector() -> ClientConnector {
    ClientConnector::new(config(), ([127, 0, 0, 1], 0).into())
}

#[unsafe(no_mangle)]
extern "C" fn probe_new() -> *mut ClientConnector {
    catch_unwind(|| Box::into_raw(Box::new(connector()))).unwrap_or(ptr::null_mut())
}

#[unsafe(no_mangle)]
unsafe extern "C" fn probe_free(handle: *mut ClientConnector) {
    if !handle.is_null() {
        drop(unsafe { Box::from_raw(handle) });
    }
}

// 0 = emit request, 1 = consume confirm and require TLS, 2 = verified TLS done,
// 3 = decode a two-pixel bitmap. Negative results invalidate the probe.
#[unsafe(no_mangle)]
unsafe extern "C" fn probe_step(
    handle: *mut ClientConnector,
    op: u32,
    input: *const u8,
    len: usize,
    output: *mut u8,
    capacity: usize,
) -> i32 {
    if handle.is_null() || output.is_null() || len > 65535 || (len > 0 && input.is_null()) {
        return -1;
    }
    catch_unwind(AssertUnwindSafe(|| {
        let client = unsafe { &mut *handle };
        let bytes = if len == 0 {
            &[]
        } else {
            unsafe { slice::from_raw_parts(input, len) }
        };
        let mut buf = WriteBuf::new();
        let image;
        let data = match op {
            0 | 1 => {
                if client.step(bytes, None, &mut buf).is_err() {
                    return -2;
                }
                if op == 1 && !client.should_perform_security_upgrade() {
                    return -3;
                }
                buf.filled()
            }
            2 if client.should_perform_security_upgrade() => {
                client.mark_security_upgrade_as_done();
                return if client.should_perform_credssp() {
                    0
                } else {
                    -4
                };
            }
            3 => {
                let Ok(update) = decode::<BitmapUpdateData>(bytes) else {
                    return -5;
                };
                let mut processor = ProcessorBuilder {
                    io_channel_id: 1003,
                    user_channel_id: 1001,
                    share_id: 1,
                    enable_server_pointer: true,
                    pointer_software_rendering: false,
                }
                .build();
                let mut frame = DecodedImage::new(PixelFormat::RgbA32, 2, 1);
                if processor.process_bitmap_update(&mut frame, update).is_err() {
                    return -6;
                }
                image = frame;
                image.data()
            }
            _ => return -7,
        };
        if data.len() > capacity {
            return -8;
        }
        unsafe {
            ptr::copy_nonoverlapping(data.as_ptr(), output, data.len());
        }
        data.len() as i32
    }))
    .unwrap_or(-9)
}
