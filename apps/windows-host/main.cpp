#include <windows.h>
#include <d3d11.h>
#include <dxgi1_2.h>
#include <mfapi.h>
#include <mfidl.h>
#include <mfreadwrite.h>
#include <wrl/client.h>

#include <chrono>
#include <cstdint>
#include <cstring>
#include <iostream>
#include <stdexcept>
#include <string_view>

using Microsoft::WRL::ComPtr;

namespace {
struct ApiError {
    const char* operation;
    HRESULT status;
};

void check(HRESULT status, const char* operation) {
    if (FAILED(status)) {
        throw ApiError{operation, status};
    }
}

struct ComRuntime {
    ComRuntime() { check(CoInitializeEx(nullptr, COINIT_MULTITHREADED), "CoInitializeEx"); }
    ~ComRuntime() { CoUninitialize(); }
};

struct MediaFoundation {
    MediaFoundation() { check(MFStartup(MF_VERSION), "MFStartup"); }
    ~MediaFoundation() { MFShutdown(); }
};

struct AcquiredFrame {
    IDXGIOutputDuplication* duplication;
    ~AcquiredFrame() { duplication->ReleaseFrame(); }
};

void captureDesktop() {
    const HMONITOR primary = MonitorFromPoint(POINT{0, 0}, MONITOR_DEFAULTTOPRIMARY);
    ComPtr<IDXGIFactory1> factory;
    check(CreateDXGIFactory1(IID_PPV_ARGS(&factory)), "CreateDXGIFactory1");
    ComPtr<IDXGIAdapter1> adapter;
    ComPtr<IDXGIOutput1> output;
    for (UINT adapterIndex = 0; !output; ++adapterIndex) {
        adapter.Reset();
        const auto nextAdapter = factory->EnumAdapters1(adapterIndex, &adapter);
        if (nextAdapter == DXGI_ERROR_NOT_FOUND) {
            throw std::runtime_error("No adapter exposes the active primary display");
        }
        check(nextAdapter, "EnumAdapters1");
        for (UINT outputIndex = 0; ; ++outputIndex) {
            ComPtr<IDXGIOutput> candidate;
            const auto nextOutput = adapter->EnumOutputs(outputIndex, &candidate);
            if (nextOutput == DXGI_ERROR_NOT_FOUND) {
                break;
            }
            check(nextOutput, "EnumOutputs");
            DXGI_OUTPUT_DESC desc{};
            check(candidate->GetDesc(&desc), "IDXGIOutput::GetDesc");
            if (desc.AttachedToDesktop && desc.Monitor == primary) {
                check(candidate.As(&output), "IDXGIOutput1");
                break;
            }
        }
    }

    ComPtr<ID3D11Device> device;
    check(D3D11CreateDevice(adapter.Get(), D3D_DRIVER_TYPE_UNKNOWN, nullptr,
                           D3D11_CREATE_DEVICE_BGRA_SUPPORT, nullptr, 0, D3D11_SDK_VERSION,
                           &device, nullptr, nullptr), "D3D11CreateDevice");
    ComPtr<IDXGIOutputDuplication> duplication;
    check(output->DuplicateOutput(device.Get(), &duplication), "DuplicateOutput");

    using Clock = std::chrono::steady_clock;
    const auto start = Clock::now();
    unsigned frames = 0;
    unsigned pointerUpdates = 0;
    D3D11_TEXTURE2D_DESC desc{};
    while (Clock::now() - start < std::chrono::seconds(5)) {
        DXGI_OUTDUPL_FRAME_INFO info{};
        ComPtr<IDXGIResource> desktop;
        const auto status = duplication->AcquireNextFrame(100, &info, &desktop);
        if (status == DXGI_ERROR_WAIT_TIMEOUT) {
            continue;
        }
        check(status, "AcquireNextFrame");
        const AcquiredFrame frame{duplication.Get()};
        if (info.LastPresentTime.QuadPart == 0) {
            ++pointerUpdates;
            continue;
        }
        ComPtr<ID3D11Texture2D> texture;
        check(desktop.As(&texture), "Query desktop texture");
        texture->GetDesc(&desc);
        ++frames;
    }
    if (frames == 0) {
        throw std::runtime_error("No desktop presents in five seconds. Retry with a visible animation.");
    }
    const double seconds = std::chrono::duration<double>(Clock::now() - start).count();
    std::cout << "desktop=" << desc.Width << 'x' << desc.Height
              << " dxgi_format=" << desc.Format << " presents=" << frames
              << " pointer_updates=" << pointerUpdates << " elapsed_s=" << seconds
              << " present_rate=" << frames / seconds << '\n';
}

struct Encoders {
    IMFActivate** entries = nullptr;
    UINT32 count = 0;

    ~Encoders() {
        for (UINT32 i = 0; i < count; ++i) {
            entries[i]->Release();
        }
        CoTaskMemFree(entries);
    }
};

void listHardwareEncoders() {
    const MFT_REGISTER_TYPE_INFO outputType{MFMediaType_Video, MFVideoFormat_H264};
    Encoders encoders;
    check(MFTEnumEx(MFT_CATEGORY_VIDEO_ENCODER, MFT_ENUM_FLAG_HARDWARE | MFT_ENUM_FLAG_SORTANDFILTER,
                    nullptr, &outputType, &encoders.entries, &encoders.count), "MFTEnumEx");
    std::wcout << L"h264_hardware_candidates=" << encoders.count << L'\n';
    for (UINT32 i = 0; i < encoders.count; ++i) {
        wchar_t name[256]{};
        if (FAILED(encoders.entries[i]->GetString(MFT_FRIENDLY_NAME_Attribute, name, 256, nullptr))) {
            std::wcout << L"(name unavailable)\n";
        } else {
            std::wcout << name << L'\n';
        }
    }
}

constexpr UINT32 width = 320;
constexpr UINT32 height = 180;
constexpr UINT32 fps = 30;
constexpr UINT32 frameCount = 90;
constexpr DWORD frameBytes = width * height * 3 / 2;
constexpr LONGLONG ticksPerSecond = 10'000'000;

ComPtr<IMFMediaType> videoType(const GUID& subtype) {
    ComPtr<IMFMediaType> type;
    check(MFCreateMediaType(&type), "MFCreateMediaType");
    check(type->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video), "video major type");
    check(type->SetGUID(MF_MT_SUBTYPE, subtype), "video subtype");
    check(type->SetUINT32(MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive), "progressive mode");
    check(MFSetAttributeSize(type.Get(), MF_MT_FRAME_SIZE, width, height), "frame size");
    check(MFSetAttributeRatio(type.Get(), MF_MT_FRAME_RATE, fps, 1), "frame rate");
    check(MFSetAttributeRatio(type.Get(), MF_MT_PIXEL_ASPECT_RATIO, 1, 1), "pixel aspect ratio");
    return type;
}

ComPtr<IMFSample> makeFrame(UINT32 frameIndex) {
    ComPtr<IMFMediaBuffer> buffer;
    check(MFCreateMemoryBuffer(frameBytes, &buffer), "MFCreateMemoryBuffer");
    BYTE* pixels = nullptr;
    check(buffer->Lock(&pixels, nullptr, nullptr), "lock frame");
    // 中性 UV 和移动的亮条使播放器可以直观判断画面是否持续更新。
    std::memset(pixels, 32, width * height);
    std::memset(pixels + width * height, 128, frameBytes - width * height);
    const UINT32 left = frameIndex * 7 % (width - 48);
    for (UINT32 row = 0; row < height; ++row) {
        std::memset(pixels + row * width + left, 220, 48);
    }
    check(buffer->Unlock(), "unlock frame");
    check(buffer->SetCurrentLength(frameBytes), "set frame buffer length");

    ComPtr<IMFSample> sample;
    check(MFCreateSample(&sample), "MFCreateSample");
    check(sample->AddBuffer(buffer.Get()), "attach frame buffer");
    const auto start = ticksPerSecond * frameIndex / fps;
    const auto end = ticksPerSecond * (frameIndex + 1) / fps;
    check(sample->SetSampleTime(start), "sample timestamp");
    check(sample->SetSampleDuration(end - start), "sample duration");
    return sample;
}

void encodeFixture(const wchar_t* path, bool allowHardware) {
    ComPtr<IMFAttributes> attrs;
    check(MFCreateAttributes(&attrs, 1), "MFCreateAttributes");
    check(attrs->SetUINT32(MF_READWRITE_ENABLE_HARDWARE_TRANSFORMS, allowHardware),
          "hardware transform policy");
    ComPtr<IMFByteStream> output;
    check(MFCreateFile(MF_ACCESSMODE_WRITE, MF_OPENMODE_FAIL_IF_EXIST, MF_FILEFLAGS_NONE,
                       path, &output), "create new fixture file");
    ComPtr<IMFSinkWriter> writer;
    check(MFCreateSinkWriterFromURL(path, output.Get(), attrs.Get(), &writer), "create MP4 writer");
    auto outputType = videoType(MFVideoFormat_H264);
    check(outputType->SetUINT32(MF_MT_AVG_BITRATE, 600'000), "encoder bitrate");
    DWORD stream = 0;
    check(writer->AddStream(outputType.Get(), &stream), "add H.264 stream");
    auto inputType = videoType(MFVideoFormat_NV12);
    check(writer->SetInputMediaType(stream, inputType.Get(), nullptr), "set NV12 input");
    check(writer->BeginWriting(), "begin encode");

    for (UINT32 frameIndex = 0; frameIndex < frameCount; ++frameIndex) {
        auto sample = makeFrame(frameIndex);
        check(writer->WriteSample(stream, sample.Get()), "encode frame");
    }
    check(writer->Finalize(), "finalize MP4");
    std::cout << "fixture_frames=" << frameCount << " frame_size=" << width << 'x' << height
              << " fps=" << fps << " hardware_allowed=" << allowHardware << '\n';
}

void verifyFixture(const wchar_t* path) {
    ComPtr<IMFSourceReader> reader;
    check(MFCreateSourceReaderFromURL(path, nullptr, &reader), "open fixture");
    constexpr auto video = static_cast<DWORD>(MF_SOURCE_READER_FIRST_VIDEO_STREAM);
    ComPtr<IMFMediaType> nativeType;
    check(reader->GetNativeMediaType(video, 0, &nativeType), "read compressed video type");
    GUID subtype{};
    check(nativeType->GetGUID(MF_MT_SUBTYPE, &subtype), "read compressed subtype");
    UINT32 actualWidth = 0;
    UINT32 actualHeight = 0;
    check(MFGetAttributeSize(nativeType.Get(), MF_MT_FRAME_SIZE, &actualWidth, &actualHeight),
          "read dimensions");
    if (subtype != MFVideoFormat_H264 || actualWidth != width || actualHeight != height) {
        throw std::runtime_error("Unexpected fixture codec or dimensions");
    }
    auto decodedType = videoType(MFVideoFormat_NV12);
    check(reader->SetCurrentMediaType(video, nullptr, decodedType.Get()), "select NV12 decoder output");

    UINT32 decoded = 0;
    LONGLONG previous = -1;
    for (UINT32 attempt = 0; attempt < frameCount * 2; ++attempt) {
        DWORD flags = 0;
        LONGLONG timestamp = 0;
        ComPtr<IMFSample> sample;
        check(reader->ReadSample(video, 0, nullptr, &flags, &timestamp, &sample), "decode fixture");
        if (sample) {
            if (timestamp <= previous) {
                throw std::runtime_error("Fixture timestamps are not strictly increasing");
            }
            previous = timestamp;
            ++decoded;
        }
        if ((flags & MF_SOURCE_READERF_ENDOFSTREAM) != 0) {
            if (decoded != frameCount) {
                throw std::runtime_error("Unexpected decoded frame count");
            }
            std::cout << "decoded_h264_frames=" << decoded << " frame_size=" << width << 'x' << height
                      << " last_timestamp_100ns=" << previous << '\n';
            return;
        }
    }
    throw std::runtime_error("Fixture end of stream not reached");
}

void usage() {
    std::cerr << "Usage: remote-probe capture | encoders | fixture <new.mp4> [--allow-hardware]"
                 " | verify <fixture.mp4>\n";
}
}  // namespace

int wmain(int argc, wchar_t* argv[]) {
    if (argc < 2) {
        usage();
        return 2;
    }

    try {
        const std::wstring_view command = argv[1];
        if (command == L"capture" && argc == 2) {
            captureDesktop();
        } else if (command == L"encoders" && argc == 2) {
            const ComRuntime com;
            const MediaFoundation mf;
            listHardwareEncoders();
        } else if (command == L"fixture" && (argc == 3 ||
                   (argc == 4 && std::wstring_view(argv[3]) == L"--allow-hardware"))) {
            const ComRuntime com;
            const MediaFoundation mf;
            encodeFixture(argv[2], argc == 4);
        } else if (command == L"verify" && argc == 3) {
            const ComRuntime com;
            const MediaFoundation mf;
            verifyFixture(argv[2]);
        } else {
            usage();
            return 2;
        }
    } catch (const ApiError& error) {
        std::cerr << error.operation << " failed, HRESULT=0x" << std::hex
                  << static_cast<std::uint32_t>(error.status) << '\n';
        return 1;
    } catch (const std::exception& error) {
        std::cerr << error.what() << '\n';
        return 1;
    }
}
