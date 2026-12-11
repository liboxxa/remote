#include <windows.h>
#include <mfapi.h>
#include <codecapi.h>
#include <wmcodecdsp.h>

#include <algorithm>
#include <emmintrin.h>
#include <cstring>
#include <stdexcept>
#include <string>

#include "software_h264.h"

using Microsoft::WRL::ComPtr;

namespace {
void check(HRESULT result, const char* operation) {
    if (FAILED(result)) {
        throw std::runtime_error(std::string(operation) + " HRESULT=" +
                                 std::to_string(static_cast<std::uint32_t>(result)));
    }
}

VARIANT number(ULONG value) {
    VARIANT setting{};
    setting.vt = VT_UI4;
    setting.ulVal = value;
    return setting;
}

struct BufferLock {
    IMFMediaBuffer* buffer;
    BYTE* data = nullptr;
    DWORD length = 0;

    explicit BufferLock(IMFMediaBuffer* value) : buffer(value) {
        check(buffer->Lock(&data, nullptr, &length), "lock Media Foundation buffer");
    }
    ~BufferLock() { buffer->Unlock(); }
};

struct TextureLock {
    ID3D11DeviceContext* context;
    ID3D11Texture2D* texture;
    D3D11_MAPPED_SUBRESOURCE pixels{};

    TextureLock(ID3D11DeviceContext* deviceContext, ID3D11Texture2D* staging)
        : context(deviceContext), texture(staging) {
        check(context->Map(texture, 0, D3D11_MAP_READ, 0, &pixels), "read scaled desktop texture");
    }
    ~TextureLock() { context->Unmap(texture, 0); }
};

ComPtr<IMFMediaType> videoType(const GUID& subtype, UINT width, UINT height, unsigned fps) {
    ComPtr<IMFMediaType> type;
    check(MFCreateMediaType(&type), "create video media type");
    check(type->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video), "set video major type");
    check(type->SetGUID(MF_MT_SUBTYPE, subtype), "set video subtype");
    check(MFSetAttributeSize(type.Get(), MF_MT_FRAME_SIZE, width, height), "set frame size");
    check(MFSetAttributeRatio(type.Get(), MF_MT_FRAME_RATE, fps, 1), "set frame rate");
    check(MFSetAttributeRatio(type.Get(), MF_MT_PIXEL_ASPECT_RATIO, 1, 1), "set pixel aspect ratio");
    check(type->SetUINT32(MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive), "set progressive video");
    check(type->SetUINT32(MF_MT_YUV_MATRIX, MFVideoTransferMatrix_BT601), "set YUV matrix");
    check(type->SetUINT32(MF_MT_VIDEO_NOMINAL_RANGE, MFNominalRange_16_235), "set nominal range");
    return type;
}

ComPtr<IMFSample> makeSample(IMFMediaBuffer* buffer) {
    ComPtr<IMFSample> sample;
    check(MFCreateSample(&sample), "create Media Foundation sample");
    check(sample->AddBuffer(buffer), "attach Media Foundation buffer");
    return sample;
}

// SSE2 is part of the Windows x64 baseline. Sum B,G,R products for two pixels at a time.
__m128i dotTwoPixels(__m128i pixels, __m128i weights) {
    const auto pairs = _mm_madd_epi16(pixels, weights);
    const auto sums = _mm_add_epi32(pairs, _mm_shuffle_epi32(pairs, _MM_SHUFFLE(2, 3, 0, 1)));
    return _mm_shuffle_epi32(sums, _MM_SHUFFLE(2, 0, 2, 0));
}

__m128i writeLuma(const BYTE* src, BYTE* dst) {
    const auto bgra = _mm_loadu_si128(reinterpret_cast<const __m128i*>(src));
    const auto lo = _mm_unpacklo_epi8(bgra, _mm_setzero_si128());
    const auto hi = _mm_unpackhi_epi8(bgra, _mm_setzero_si128());
    const auto weights = _mm_setr_epi16(25, 129, 66, 0, 25, 129, 66, 0);
    const auto y = _mm_unpacklo_epi64(dotTwoPixels(lo, weights), dotTwoPixels(hi, weights));
    const auto rounded = _mm_srli_epi32(_mm_add_epi32(y, _mm_set1_epi32(16 * 256 + 128)), 8);
    const auto words = _mm_packs_epi32(rounded, rounded);
    const int packed = _mm_cvtsi128_si32(_mm_packus_epi16(words, words));
    std::memcpy(dst, &packed, sizeof(packed));
    return _mm_unpacklo_epi64(_mm_add_epi16(lo, _mm_srli_si128(lo, 8)), _mm_add_epi16(hi, _mm_srli_si128(hi, 8)));
}

// 用 2×2 色度采样将缩放后的 BGRA 纹理转换为限幅 BT.601 NV12。
void convertNV12(const D3D11_MAPPED_SUBRESOURCE& texture, BYTE* nv12, UINT width, UINT height) {
    const auto* bgra = static_cast<const BYTE*>(texture.pData);
    BYTE* chroma = nv12 + width * height;
    for (UINT y = 0; y < height; y += 2) {
        const auto* row = bgra + size_t(y) * texture.RowPitch;
        auto* luma = nv12 + size_t(y) * width;
        UINT x = 0;
        for (; x + 4 <= width; x += 4) {
            const auto top = writeLuma(row + x * 4, luma + x);
            const auto bottom = writeLuma(row + texture.RowPitch + x * 4, luma + width + x);
            const auto sums = _mm_add_epi16(top, bottom);
            const auto u = dotTwoPixels(sums, _mm_setr_epi16(112, -74, -38, 0, 112, -74, -38, 0));
            const auto v = dotTwoPixels(sums, _mm_setr_epi16(-18, -94, 112, 0, -18, -94, 112, 0));
            const auto uv = _mm_unpacklo_epi32(u, v);
            const auto rounded = _mm_srli_epi32(_mm_add_epi32(uv, _mm_set1_epi32(131584)), 10);
            const auto words = _mm_packs_epi32(rounded, rounded);
            const int packed = _mm_cvtsi128_si32(_mm_packus_epi16(words, words));
            std::memcpy(chroma + x, &packed, sizeof(packed));
        }
        // Even-sized images can have one last pair of pixels.
        if (x < width) {
            int red = 0, green = 0, blue = 0;
            for (UINT dy = 0; dy < 2; ++dy) {
                for (UINT dx = 0; dx < 2; ++dx) {
                    const auto* pixel = row + dy * texture.RowPitch + (x + dx) * 4;
                    const int r = pixel[2], g = pixel[1], b = pixel[0];
                    luma[dy * width + x + dx] = static_cast<BYTE>((66 * r + 129 * g + 25 * b + 128) / 256 + 16);
                    red += r;
                    green += g;
                    blue += b;
                }
            }
            chroma[x] = static_cast<BYTE>((131584 - 38 * red - 74 * green + 112 * blue) / 1024);
            chroma[x + 1] = static_cast<BYTE>((131584 + 112 * red - 94 * green - 18 * blue) / 1024);
        }
        chroma += width;
    }
}

struct AnnexBInfo {
    bool picture = false;
    bool idr = false;
    bool sps = false;
    bool pps = false;
    bool constrained = false;
};

AnnexBInfo scanAnnexB(const BYTE* data, DWORD size, unsigned maxLevel) {
    AnnexBInfo info;
    for (DWORD i = 0; i + 3 < size; ++i) {
        if (data[i] != 0 || data[i + 1] != 0 || data[i + 2] != 1) continue;
        const auto type = data[i + 3] & 31;
        info.picture |= type == 1 || type == 5;
        info.idr |= type == 5;
        info.pps |= type == 8;
        if (type == 7) {
            info.sps = true;
            info.constrained = i + 6 < size && data[i + 4] == 66 && (data[i + 5] & 0x40) && data[i + 6] <= maxLevel;
        }
    }
    return info;
}
}  // namespace

SoftwareH264::Runtime::Runtime() {
    check(CoInitializeEx(nullptr, COINIT_MULTITHREADED), "initialize encoder COM");
    try {
        library_ = LoadLibraryExW(L"mfplat.dll", nullptr, LOAD_LIBRARY_SEARCH_SYSTEM32);
        if (!library_) throw std::runtime_error("Windows Media Foundation is unavailable");
        check(MFStartup(MF_VERSION), "start Media Foundation");
    } catch (...) {
        if (library_) FreeLibrary(library_);
        CoUninitialize();
        throw;
    }
}

SoftwareH264::Runtime::~Runtime() {
    MFShutdown();
    FreeLibrary(library_);
    CoUninitialize();
}

SoftwareH264::SoftwareH264(ID3D11Device* device, UINT width, UINT height, unsigned bitrate, unsigned fps, unsigned maxLevel)
    : width_(width), height_(height), bitrate_(bitrate), fps_(fps), maxLevel_(maxLevel) {
    check(CoCreateInstance(__uuidof(CMSH264EncoderMFT), nullptr, CLSCTX_INPROC_SERVER,
                           IID_PPV_ARGS(&transform_)), "create Windows software H.264 encoder");
    check(transform_.As(&options_), "query H.264 encoder controls");
    VARIANT lowLatency{};
    lowLatency.vt = VT_BOOL;
    lowLatency.boolVal = VARIANT_TRUE;
    check(options_->SetValue(&CODECAPI_AVLowLatencyMode, &lowLatency), "enable low latency");
    auto mode = number(eAVEncCommonRateControlMode_CBR);
    check(options_->SetValue(&CODECAPI_AVEncCommonRateControlMode, &mode), "enable constant bitrate");
    auto speed = number(25);
    check(options_->SetValue(&CODECAPI_AVEncCommonQualityVsSpeed, &speed), "set software encoder complexity");
    // Negotiate the top cadence once. Individual samples carry the selected frame duration.
    const unsigned mediaFps = maxLevel == 42 ? 60 : fps;
    auto output = videoType(MFVideoFormat_H264, width, height, mediaFps);
    check(output->SetUINT32(MF_MT_AVG_BITRATE, bitrate), "set output bitrate");
    check(output->SetUINT32(MF_MT_MPEG2_PROFILE, eAVEncH264VProfile_ConstrainedBase), "set constrained baseline");
    check(output->SetUINT32(MF_MT_MPEG2_LEVEL, maxLevel_), "set negotiated H.264 level");
    check(transform_->SetOutputType(0, output.Get(), 0), "configure software H.264 output");
    auto input = videoType(MFVideoFormat_NV12, width, height, mediaFps);
    check(input->SetUINT32(MF_MT_DEFAULT_STRIDE, width), "set NV12 stride");
    check(transform_->SetInputType(0, input.Get(), 0), "configure NV12 input");
    check(transform_->GetOutputStreamInfo(0, &output_), "get H.264 stream information");
    if (output_.cbSize > 8 * 1024 * 1024) throw std::runtime_error("H.264 encoder requested an oversized output buffer");
    check(transform_->ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0), "start H.264 encoder");
    check(transform_->ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0), "begin H.264 stream");

    D3D11_TEXTURE2D_DESC desc{};
    desc.Width = width;
    desc.Height = height;
    desc.MipLevels = 1;
    desc.ArraySize = 1;
    desc.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
    desc.SampleDesc.Count = 1;
    desc.Usage = D3D11_USAGE_STAGING;
    desc.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
    check(device->CreateTexture2D(&desc, nullptr, &staging_), "create scaled-frame readback texture");
}

void SoftwareH264::verifyOutput(ID3D11Device* device, ID3D11DeviceContext* context) {
    // Some transforms accept the media type before allocating their encoder on the first sample.
    D3D11_TEXTURE2D_DESC desc{};
    staging_->GetDesc(&desc);
    desc.Usage = D3D11_USAGE_DEFAULT;
    desc.CPUAccessFlags = 0;
    ComPtr<ID3D11Texture2D> texture;
    check(device->CreateTexture2D(&desc, nullptr, &texture), "create software encoder probe texture");
    encode(context, texture.Get(), true, true);
    lastPixels_.Reset();
}

bool SoftwareH264::changeRate(unsigned bitrate, unsigned fps) {
    if (bitrate != bitrate_) {
        auto rate = number(bitrate);
        if (FAILED(options_->SetValue(&CODECAPI_AVEncCommonMeanBitRate, &rate))) return false;
        bitrate_ = bitrate;
    }
    fps_ = fps;
    return true;
}

SoftwareH264Packet SoftwareH264::encode(ID3D11DeviceContext* context, ID3D11Texture2D* texture, bool forceIdr, bool changed) {
    if (changed || !lastPixels_) {
        const DWORD bytes = width_ * height_ * 3 / 2;
        ComPtr<IMFMediaBuffer> frame;
        check(MFCreateMemoryBuffer(bytes, &frame), "allocate NV12 frame");
        context->CopyResource(staging_.Get(), texture);
        {
            const TextureLock pixels(context, staging_.Get());
            const BufferLock nv12(frame.Get());
            convertNV12(pixels.pixels, nv12.data, width_, height_);
        }
        check(frame->SetCurrentLength(bytes), "set NV12 frame length");
        lastPixels_ = std::move(frame);
    }
    auto input = makeSample(lastPixels_.Get());
    const LONGLONG duration = 10'000'000 / fps_;
    check(input->SetSampleTime(timestamp_), "set encoder timestamp");
    check(input->SetSampleDuration(duration), "set encoder frame duration");
    if (forceIdr) {
        auto key = number(1);
        check(options_->SetValue(&CODECAPI_AVEncVideoForceKeyFrame, &key), "request software keyframe");
    }
    check(transform_->ProcessInput(0, input.Get(), 0), "encode software frame");
    ComPtr<IMFSample> sample;
    if (!(output_.dwFlags & MFT_OUTPUT_STREAM_PROVIDES_SAMPLES)) {
        ComPtr<IMFMediaBuffer> buffer;
        check(MFCreateMemoryBuffer(std::max<DWORD>(output_.cbSize, 1024 * 1024), &buffer), "allocate H.264 packet");
        sample = makeSample(buffer.Get());
    }
    MFT_OUTPUT_DATA_BUFFER output{};
    output.pSample = sample.Get();
    DWORD status = 0;
    const auto encoded = transform_->ProcessOutput(0, 1, &output, &status);
    if (output.pEvents) output.pEvents->Release();
    if (output.pSample != sample.Get()) sample.Attach(output.pSample);
    check(encoded, "read software H.264 output");
    LONGLONG presentation = 0;
    if (!sample || FAILED(sample->GetSampleTime(&presentation)) || presentation != timestamp_) {
        throw std::runtime_error("Unexpected software H.264 sample timestamp");
    }
    timestamp_ += duration;

    ComPtr<IMFMediaBuffer> packet;
    check(sample->ConvertToContiguousBuffer(&packet), "read H.264 access unit");
    const BufferLock data(packet.Get());
    if (data.length < 4 || data.length > 1024 * 1024) throw std::runtime_error("Invalid software H.264 access unit length");
    const auto info = scanAnnexB(data.data, data.length, maxLevel_);
    if (!info.picture || (forceIdr && !info.idr)) {
        throw std::runtime_error("Software H.264 encoder did not return the requested picture");
    }
    SoftwareH264Packet result{{}, info.idr};
    if (info.sps && !info.constrained) throw std::runtime_error("Software H.264 encoder returned an unsupported SPS");
    if (info.idr && !info.sps && !info.pps) {
        ComPtr<IMFMediaType> type;
        check(transform_->GetOutputCurrentType(0, &type), "read H.264 sequence header type");
        UINT32 size = 0;
        check(type->GetBlobSize(MF_MT_MPEG_SEQUENCE_HEADER, &size), "read H.264 sequence header size");
        if (size > 1024) throw std::runtime_error("Oversized H.264 sequence header");
        result.bytes.resize(size);
        check(type->GetBlob(MF_MT_MPEG_SEQUENCE_HEADER, result.bytes.data(), size, nullptr), "read H.264 SPS/PPS");
        const auto header = scanAnnexB(result.bytes.data(), size, maxLevel_);
        if (!header.constrained || !header.pps) throw std::runtime_error("Invalid software H.264 sequence header");
    } else if (info.idr && !(info.sps && info.pps)) {
        throw std::runtime_error("Incomplete sequence header on software H.264 IDR");
    }
    result.bytes.insert(result.bytes.end(), data.data, data.data + data.length);
    return result;
}
