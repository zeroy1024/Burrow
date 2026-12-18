// VideoToolbox accepts length-prefixed access units. Keep one synchronous
// decoder per EGFX surface; neither compressed nor output Rust slices escape.
#include <VideoToolbox/VideoToolbox.h>
#include <stdlib.h>
#include <string.h>

typedef struct {
    CMVideoFormatDescriptionRef format;
    VTDecompressionSessionRef session;
    size_t width, height;
} Video;
typedef struct {
    size_t w, h;
    unsigned char *y, *u, *v;
    int ok;
} Planes;

static void picture(void *ctx, void *source, OSStatus status, VTDecodeInfoFlags flags,
                    CVImageBufferRef img, CMTime pts, CMTime duration) {
    (void)ctx; (void)flags; (void)pts; (void)duration;
    Planes *out = source;
    if (status || !img || !out || CVPixelBufferGetPlaneCount(img) != 2 ||
        CVPixelBufferGetPixelFormatType(img) != kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange ||
        CVPixelBufferGetWidth(img) != out->w || CVPixelBufferGetHeight(img) != out->h ||
        CVPixelBufferLockBaseAddress(img, kCVPixelBufferLock_ReadOnly))
        return;
    const unsigned char *y = CVPixelBufferGetBaseAddressOfPlane(img, 0);
    const unsigned char *uv = CVPixelBufferGetBaseAddressOfPlane(img, 1);
    size_t ys = CVPixelBufferGetBytesPerRowOfPlane(img, 0);
    size_t cs = CVPixelBufferGetBytesPerRowOfPlane(img, 1);
    size_t w = out->w, h = out->h, cw = (w + 1) / 2, ch = (h + 1) / 2;
    if (y && uv && ys >= w && cs >= cw * 2 &&
        CVPixelBufferGetHeightOfPlane(img, 0) >= h && CVPixelBufferGetHeightOfPlane(img, 1) >= ch) {
        for (size_t j = 0; j < h; j++)
            memcpy(out->y + j*w, y + j*ys, w);
        for (size_t j = 0; j < ch; j++) {
            for (size_t i = 0; i < cw; i++) {
                out->u[j*cw+i] = uv[j*cs+2*i];
                out->v[j*cw+i] = uv[j*cs+2*i+1];
            }
        }
        out->ok = 1;
    }
    CVPixelBufferUnlockBaseAddress(img, kCVPixelBufferLock_ReadOnly);
}

void burrow_video_free(Video *video) {
    if (!video) return;
    if (video->session) {
        VTDecompressionSessionInvalidate(video->session);
        CFRelease(video->session);
    }
    if (video->format) CFRelease(video->format);
    free(video);
}

Video *burrow_video_new(const uint8_t *sps, size_t ns, const uint8_t *pps, size_t np,
                        size_t width, size_t height) {
    Video *v = calloc(1, sizeof(*v));
    if (!v) return NULL;
    const uint8_t *sets[] = {sps, pps};
    size_t sizes[] = {ns, np};
    if (CMVideoFormatDescriptionCreateFromH264ParameterSets(NULL, 2, sets, sizes, 4, &v->format))
        goto fail;
    CMVideoDimensions size = CMVideoFormatDescriptionGetDimensions(v->format);
    if (size.width != (int)width || size.height != (int)height) goto fail;
    v->width = width;
    v->height = height;
    VTDecompressionOutputCallbackRecord callback = {picture, NULL};
    int fmt = kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange;
    CFNumberRef pixel = CFNumberCreate(NULL, kCFNumberIntType, &fmt);
    const void *key = kCVPixelBufferPixelFormatTypeKey, *value = pixel;
    CFDictionaryRef attrs = CFDictionaryCreate(NULL, &key, &value, 1, NULL, NULL);
    key = kVTVideoDecoderSpecification_EnableHardwareAcceleratedVideoDecoder;
    value = kCFBooleanTrue;
    CFDictionaryRef request = CFDictionaryCreate(NULL, &key, &value, 1, NULL, NULL);
    OSStatus status = VTDecompressionSessionCreate(NULL, v->format, request, attrs, &callback, &v->session);
    CFRelease(request);
    CFRelease(attrs);
    CFRelease(pixel);
    if (status) goto fail;
    VTSessionSetProperty(v->session, kVTDecompressionPropertyKey_RealTime, kCFBooleanTrue);
    return v;
fail:
    burrow_video_free(v);
    return NULL;
}

int burrow_video_decode(Video *v, const uint8_t *data, size_t size,
                         uint8_t *y, uint8_t *u, uint8_t *chroma_v) {
    CMBlockBufferRef block = NULL;
    CMSampleBufferRef sample = NULL;
    Planes output = {v->width, v->height, y, u, chroma_v, 0};
    if (CMBlockBufferCreateWithMemoryBlock(NULL, NULL, size, NULL, NULL, 0, size, 0, &block))
        return 0;
    OSStatus status = CMBlockBufferReplaceDataBytes(data, block, 0, size);
    if (!status)
        status = CMSampleBufferCreateReady(NULL, block, v->format, 1, 0, NULL, 1, &size, &sample);
    // Flags zero prohibit both asynchronous delivery and temporal reordering.
    if (!status) status = VTDecompressionSessionDecodeFrame(v->session, sample, 0, &output, NULL);
    if (sample) CFRelease(sample);
    CFRelease(block);
    return !status && output.ok;
}
