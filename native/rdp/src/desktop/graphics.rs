// IronRDP composites graphics pipeline surfaces and acknowledges EndFrame.
// The host only needs to know when it can publish damage and which codec
// actually produced pixels, not the entire list of negotiated capabilities.
use ironrdp_core::{ReadCursor, decode_cursor};
use ironrdp_egfx::{
    client::{BitmapUpdate, GraphicsPipelineClient, GraphicsPipelineHandler},
    decode::H264Decoder,
    pdu::Codec1Type,
};
use ironrdp_pdu::{
    fast_path::{FastPathHeader, FastPathUpdate, FastPathUpdatePdu, Fragmentation, UpdateCode},
    surface_commands::{FrameAction, SurfaceCommand},
};
use std::sync::{
    Arc,
    atomic::{AtomicU32, Ordering},
};

#[cfg(any(target_os = "macos", all(test, windows)))]
// Single 64x64 gray IDR, generated with libx264, baseline, no SEI.
pub(super) const IDR: &[u8] = &[
    0, 0, 0, 1, 103, 66, 192, 10, 220, 66, 108, 4, 64, 0, 0, 3, 0, 64, 0, 0, 3, 0, 163, 196, 137,
    224, 0, 0, 0, 1, 104, 206, 15, 44, 128, 0, 0, 1, 101, 136, 132, 4, 188, 152, 160, 0, 32, 47,
    39, 39, 39, 93, 117, 215, 93, 117, 215, 93, 117, 215, 128,
];

pub const BEGIN: u32 = 1;
pub const END: u32 = 2;
const GFX: u32 = 4;
const AVC420: u32 = 8;
const AVC444: u32 = 16;
pub const DEFER: u32 = 32;
pub const LOGON_COMPLETE: u32 = 64;

#[derive(Clone, Default)]
pub struct Graphics(Arc<AtomicU32>);

fn decoder() -> Option<Box<dyn H264Decoder>> {
    #[cfg(target_os = "macos")]
    {
        Some(Box::<super::video::Video>::default())
    }
    #[cfg(windows)]
    {
        use ironrdp_egfx_native::{MediaFoundationH264Decoder, YuvMatrix};
        MediaFoundationH264Decoder::new(YuvMatrix::Bt709Full)
            .ok()
            .map(|d| Box::new(d) as Box<dyn H264Decoder>)
    }
    #[cfg(not(any(target_os = "macos", windows)))]
    {
        None
    }
}

impl Graphics {
    pub fn channel(&self) -> GraphicsPipelineClient {
        // Only advertise AVC when we can return YUV planes. The client filters
        // unsupported capability sets and retains the V8 bitmap codecs.
        GraphicsPipelineClient::new(Box::new(self.clone()), decoder())
            .with_h264_decoder_factory(Box::new(decoder))
    }
    pub fn flags(&self) -> u32 {
        self.0.fetch_and(!END, Ordering::Relaxed)
    }
}

impl GraphicsPipelineHandler for Graphics {
    fn on_frame_complete(&mut self, _: u32) {
        self.0.fetch_or(GFX | END, Ordering::Relaxed);
    }
    fn on_bitmap_updated(&mut self, u: &BitmapUpdate) {
        let flag = match u.codec_id {
            Codec1Type::Avc420 => AVC420,
            Codec1Type::Avc444 | Codec1Type::Avc444v2 => AVC444,
            _ => 0,
        };
        if !u.data.is_empty() {
            self.0.fetch_or(GFX | flag, Ordering::Relaxed);
        }
    }
    fn on_close(&mut self) {
        self.0.store(0, Ordering::Relaxed)
    }
}

// The session consumes surface markers internally for protocol ACKs. Observe
// only self-contained surface commands. Never scan compressed bitmap bytes
// for a marker. Fragmented/unmarked legacy damage uses the bounded scheduler.
pub fn marker(data: &[u8]) -> Option<u32> {
    let mut input = ReadCursor::new(data);
    decode_cursor::<FastPathHeader>(&mut input).ok()?;
    let mut action = None;
    while !input.is_empty() {
        let p = decode_cursor::<FastPathUpdatePdu<'_>>(&mut input).ok()?;
        if p.fragmentation != Fragmentation::Single || p.compression_flags.is_some() {
            continue;
        }
        if p.update_code == UpdateCode::SurfaceCommands {
            if let FastPathUpdate::SurfaceCommands(commands) =
                FastPathUpdate::decode_with_code(p.data, p.update_code).ok()?
            {
                for cmd in commands {
                    if let SurfaceCommand::FrameMarker(m) = cmd {
                        action = Some(if m.frame_action == FrameAction::End {
                            END
                        } else {
                            BEGIN
                        });
                    }
                }
            }
        } else if p.update_code == UpdateCode::Orders {
            // A standalone TS_ALTSEC_FRAME_MARKER order, one u16 count and
            // one alternate-secondary header followed by the u32 action.
            match p.data {
                [1, 0, 0x36, 0, 0, 0, 0] => action = Some(BEGIN),
                [1, 0, 0x36, 1, 0, 0, 0] => action = Some(END),
                _ => {}
            }
        }
    }
    action
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn surface_marker_is_not_a_pixel_pattern() {
        let mut packet = [0, 13, 4, 8, 0, 4, 0, 0, 0, 1, 0, 0, 0];
        assert_eq!(marker(&packet), Some(BEGIN));
        packet[7] = 1;
        assert_eq!(marker(&packet), Some(END));
        packet[2] = 1;
        assert_eq!(marker(&packet), None);
        assert_eq!(marker(&packet[..6]), None);
    }

    #[test]
    #[cfg(any(target_os = "macos", windows))]
    fn avc_frames_commit_only_on_end() {
        use ironrdp_dvc::DvcProcessor;
        use ironrdp_egfx::pdu::*;
        use ironrdp_pdu::geometry::ExclusiveRectangle;
        let picture = decoder().unwrap().decode_yuv420(IDR).unwrap();
        assert_eq!((picture.width(), picture.height()), (64, 64));
        for codec in [Codec1Type::Avc420, Codec1Type::Avc444, Codec1Type::Avc444v2] {
            let handler = Graphics::default();
            let mut client = handler.channel();
            client.start(1).unwrap();
            fn send(c: &mut GraphicsPipelineClient, p: GfxPdu) -> usize {
                let mut wire = vec![0xe0, 0x04];
                wire.extend(ironrdp_core::encode_vec(&p).unwrap());
                c.process(1, &wire).unwrap().len()
            }
            send(
                &mut client,
                GfxPdu::CapabilitiesConfirm(CapabilitiesConfirmPdu::from_typed(
                    &CapabilitySet::V10_1,
                )),
            );
            send(
                &mut client,
                GfxPdu::ResetGraphics(ResetGraphicsPdu {
                    width: 64,
                    height: 64,
                    monitors: vec![],
                }),
            );
            send(
                &mut client,
                GfxPdu::CreateSurface(CreateSurfacePdu {
                    surface_id: 1,
                    width: 64,
                    height: 64,
                    pixel_format: PixelFormat::XRgb,
                }),
            );
            send(
                &mut client,
                GfxPdu::MapSurfaceToOutput(MapSurfaceToOutputPdu {
                    surface_id: 1,
                    output_origin_x: 0,
                    output_origin_y: 0,
                }),
            );
            send(
                &mut client,
                GfxPdu::StartFrame(StartFramePdu {
                    frame_id: 1,
                    timestamp: Timestamp {
                        milliseconds: 0,
                        seconds: 0,
                        minutes: 0,
                        hours: 0,
                    },
                }),
            );
            let stream = encode_avc420_bitmap_stream(&[Avc420Region::full_frame(64, 64, 20)], IDR);
            let bitmap_data = if codec == Codec1Type::Avc420 {
                stream
            } else {
                let mut pair = (stream.len() as u32).to_le_bytes().to_vec();
                pair.extend(&stream);
                pair.extend(stream);
                pair
            };
            send(
                &mut client,
                GfxPdu::WireToSurface1(WireToSurface1Pdu {
                    surface_id: 1,
                    codec_id: codec,
                    pixel_format: PixelFormat::XRgb,
                    destination_rectangle: ExclusiveRectangle {
                        left: 0,
                        top: 0,
                        right: 64,
                        bottom: 64,
                    },
                    bitmap_data,
                }),
            );
            assert_eq!(client.dropped_updates(), 0, "{codec:?}");
            assert!(client.drain_output().is_empty());
            assert_eq!(
                send(&mut client, GfxPdu::EndFrame(EndFramePdu { frame_id: 1 })),
                1
            );
            assert_eq!(
                handler.flags(),
                GFX | END
                    | if codec == Codec1Type::Avc420 {
                        AVC420
                    } else {
                        AVC444
                    }
            );
            let output = client.drain_output();
            assert_eq!(output.len(), 1);
            assert_eq!(output[0].data.len(), 64 * 64 * 4);
            for pixel in output[0].data.as_chunks::<4>().0 {
                assert!(
                    pixel[..3].iter().all(|v| (108..=145).contains(v)),
                    "{codec:?} {pixel:?}"
                );
            }
        }
    }
}
