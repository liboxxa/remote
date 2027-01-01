#include <windows.h>
#include <d3d11.h>
#include <dxgi1_2.h>
#include <wrl/client.h>

#include <nvEncodeAPI.h>

#include <fcntl.h>
#include <io.h>

#include <algorithm>
#include <array>
#include <bit>
#include <chrono>
#include <cstdint>
#include <cstdio>
#include <iostream>
#include <memory>
#include <optional>
#include <stdexcept>
#include <string>
#include <string_view>
#include <thread>
#include <type_traits>
#include <vector>

#include "desktop_scaler.h"
#include "frame_clock.h"
#include "gdi_capture.h"
#include "software_h264.h"

using Microsoft::WRL::ComPtr;

namespace {
constexpr unsigned frameCount = 90;
constexpr auto pixelFormat = NV_ENC_BUFFER_FORMAT_ARGB;
constexpr int captureUnavailableExit = 42;
// Keep in sync with lan/media.go. These describe failures after stream startup.
constexpr int nvencFailureExit = 43;
constexpr int mfHardwareFailureExit = 44;
constexpr int desktopTimeoutExit = 45;

class CaptureUnavailable : public std::runtime_error {
public:
    using std::runtime_error::runtime_error;
};

class StreamFailure : public std::runtime_error {
public:
    StreamFailure(int reason, const std::string& message) : std::runtime_error(message), code(reason) {}
    const int code;
};

void checkWin(HRESULT status, const char* operation) {
    if (FAILED(status)) {
        throw std::runtime_error(std::string(operation) + " HRESULT=" +
                                 std::to_string(static_cast<std::uint32_t>(status)));
    }
}

void checkNv(NVENCSTATUS status, const char* operation) {
    if (status != NV_ENC_SUCCESS) {
        throw StreamFailure(nvencFailureExit, std::string(operation) + " NVENCSTATUS=" + std::to_string(status));
    }
}

void checkCapture(HRESULT status, const char* operation) {
    if (status == DXGI_ERROR_ACCESS_LOST || status == DXGI_ERROR_NOT_CURRENTLY_AVAILABLE || status == E_ACCESSDENIED ||
        status == DXGI_ERROR_DEVICE_REMOVED || status == DXGI_ERROR_DEVICE_RESET || status == DXGI_ERROR_DEVICE_HUNG) {
        throw CaptureUnavailable(std::string(operation) + " temporarily unavailable");
    }
    checkWin(status, operation);
}

ComPtr<IDXGIAdapter1> findNvidiaAdapter() {
    ComPtr<IDXGIFactory1> factory;
    checkWin(CreateDXGIFactory1(IID_PPV_ARGS(&factory)), "CreateDXGIFactory1");
    for (UINT index = 0; ; ++index) {
        ComPtr<IDXGIAdapter1> adapter;
        const auto status = factory->EnumAdapters1(index, &adapter);
        if (status == DXGI_ERROR_NOT_FOUND) {
            throw std::runtime_error("No NVIDIA GPU exposed by DXGI");
        }
        checkWin(status, "EnumAdapters1");
        DXGI_ADAPTER_DESC1 info{};
        checkWin(adapter->GetDesc1(&info), "GetDesc1");
        if (info.VendorId == 0x10de && (info.Flags & DXGI_ADAPTER_FLAG_SOFTWARE) == 0) {
            return adapter;
        }
    }
}

struct FrameSize {
    UINT width;
    UINT height;
    bool operator==(const FrameSize&) const = default;
};

enum class Mode {
    patternProbe, desktopProbe, patternStream, desktopStream, idlePatternStream, textPatternStream, motionTextStream
};

struct Quality {
    unsigned bitrate;
    unsigned fps;
};

constexpr std::array qualities{
    Quality{1'000'000, 15}, Quality{2'200'000, 24}, Quality{4'000'000, 30},
    Quality{14'000'000, 120}, Quality{8'000'000, 60}, Quality{14'000'000, 144},
};
constexpr unsigned defaultQuality = 2;
constexpr unsigned highRefreshQuality = 3;
constexpr unsigned fullHDQuality = 4;
constexpr unsigned fps144Quality = 5;
constexpr unsigned fullHDMode = 1;
constexpr unsigned highRefreshMode = 2;
constexpr unsigned ultraHDMode = 8;
constexpr unsigned quadHDMode = 32;
constexpr unsigned ultraHD60Mode = 64;
constexpr unsigned ultraHD120Mode = 512;
constexpr unsigned quadHD120Mode = 1024;
constexpr unsigned compactMode = 4096;
constexpr unsigned fps144Mode = 8192;
constexpr unsigned colorCapMode = 1u << 17;
constexpr unsigned colorActiveMode = 1u << 18;
constexpr unsigned wideRateMode = 1u << 19;
constexpr unsigned av1CapMode = 1u << 20;
constexpr unsigned av1ActiveMode = 1u << 21;
constexpr unsigned hevcCapMode = 1u << 23;
constexpr unsigned hevcActiveMode = 1u << 24;
constexpr unsigned captureClockMode = 1u << 26;
constexpr unsigned large120Mode = quadHD120Mode | ultraHD120Mode;
constexpr unsigned supports120Mode = highRefreshMode | large120Mode;
constexpr unsigned supports60Mode = fullHDMode | quadHDMode | ultraHD60Mode;
constexpr FrameSize fullHDSize{1920, 1080};
constexpr FrameSize quadHDSize{2560, 1440};
constexpr FrameSize ultraHDSize{3840, 2160};
using Clock = std::chrono::steady_clock;

struct MediaMode {
    bool offered;
    unsigned flags;
    FrameSize limit;
    unsigned level;
    unsigned fps;
};

// Probe the full hardware ladder before accepting a CPU-only top mode.
// One successful software IDR does not prove sustained high-refresh encoding.
constexpr bool selectMediaMode(const auto& choices, const auto& hardware, auto probe) {
    for (const auto& choice : choices) {
        if (!choice.offered) continue;
        for (const auto& encoder : hardware) {
            if (probe(choice, &encoder)) return true;
        }
    }
    for (const auto& choice : choices) {
        if (choice.offered && probe(choice, nullptr)) return true;
    }
    return false;
}

bool enabled(const wchar_t* name) {
    wchar_t preference[2]{};
    return GetEnvironmentVariableW(name, preference, 2) == 1 && preference[0] == L'1';
}

struct StreamQuality {
    unsigned rate = defaultQuality;
    unsigned fps = defaultQuality;
    unsigned resolution = 2;
    unsigned ceiling = 0;
    bool wide = false;
    bool operator==(const StreamQuality&) const = default;
};

// The host opens a private stdin pipe. Standalone callers keep the RMA1 format.
HANDLE qualityPipe() {
    const auto input = GetStdHandle(STD_INPUT_HANDLE);
    return input != INVALID_HANDLE_VALUE && GetFileType(input) == FILE_TYPE_PIPE ? input : nullptr;
}

void readCommands(HANDLE input, unsigned modes, bool independent, bool resize, StreamQuality& requested,
                  bool& forceIdr, bool& automatic, bool& stable, unsigned& ratePrefix, bool& wake) {
    DWORD available = 0;
    if (!input || !PeekNamedPipe(input, nullptr, 0, nullptr, &available, nullptr) || !available) {
        return;
    }
    std::array<char, 32> buffer{};
    DWORD received = 0;
    const auto supported = [modes](unsigned index) {
        return index <= defaultQuality || (index == highRefreshQuality && (modes & supports120Mode)) ||
            (index == fullHDQuality && (modes & supports60Mode));
    };
    if (ReadFile(input, buffer.data(), std::min(available, static_cast<DWORD>(buffer.size())), &received, nullptr)) {
        for (DWORD index = 0; index < received; ++index) {
            const char command = buffer[index];
            const unsigned prefix = ratePrefix;
            ratePrefix = 0;
            if ((modes & wideRateMode) && command >= 1 && command <= 4) {
                // The prefix and continuation may cross a pipe read boundary.
                ratePrefix = static_cast<unsigned>(command);
                continue;
            }
            if (independent && (static_cast<unsigned char>(command) & 0x80u)) {
                // Private pipe only. Zero restores the selected tier. The first
                // 16 Mbps use quarter-Mbps steps, above that whole Mbps.
                const auto limit = static_cast<unsigned char>(command) & 0x7fu;
                if (prefix != 0) {
                    const unsigned mbps = (prefix - 1u) * 128u + limit;
                    if (mbps > 0 && mbps <= 500) {
                        requested.wide = true;
                        requested.ceiling = mbps * 1'000'000u;
                    }
                } else {
                    requested.wide = false;
                    requested.ceiling = limit <= 64 ? limit * 250'000u : (limit - 48u) * 1'000'000u;
                }
            } else if (command >= '0' && command <= '4' && supported(command - '0')) {
                requested.rate = requested.fps = static_cast<unsigned>(command - '0');
            } else if (independent && command >= 'A' && command <= 'E' && supported(command - 'A')) {
                requested.rate = static_cast<unsigned>(command - 'A');
            } else if (independent && command >= 'F' && command <= 'J' && supported(command - 'F')) {
                requested.fps = static_cast<unsigned>(command - 'F');
            } else if (independent && (modes & fps144Mode) && command == 'P') {
                // Cadence only. The bitrate table has no entry at index 5.
                requested.fps = fps144Quality;
            } else if (resize && command >= 'K' && command <= 'M') {
                requested.resolution = static_cast<unsigned>(command - 'K');
            } else if (resize && (modes & compactMode) && command == 'N') {
                requested.resolution = 3;
            } else if (command == 'i') {
                forceIdr = true;
            } else if (independent && command == 'w') {
                // Return a real sample for the host's profile decision. Never
                // turn an idle wake into a forced refresh or a changed capture.
                wake = true;
            } else if (independent && (command == 'g' || command == 'r')) {
                stable = command == 'g';
            } else if (command == 's' || command == 'v') {
                automatic = command == 's';
            }
        }
    }
}

FrameSize fitStream(FrameSize size, FrameSize limit) {
    if (size.width < 2 || size.height < 2) {
        throw std::runtime_error("Desktop dimensions cannot be encoded");
    }
    const double factor = std::min({1.0, double(limit.width) / size.width, double(limit.height) / size.height});
    return {std::max(2u, static_cast<UINT>(size.width * factor) & ~1u),
            std::max(2u, static_cast<UINT>(size.height * factor) & ~1u)};
}

FrameSize scaledStream(FrameSize size, unsigned resolution) {
    if (resolution == 2) return size;
    if (resolution == 3) {
        const unsigned divisor = size.width >= 3200 || size.height >= 1800 ? 4u : 3u;
        return {(size.width / divisor) & ~1u, (size.height / divisor) & ~1u};
    }
    const auto width = (resolution == 0 ? size.width / 2 : size.width * 2 / 3) & ~1u;
    const auto height = (resolution == 0 ? size.height / 2 : size.height * 2 / 3) & ~1u;
    return {width, height};
}

void writeWord(std::uint32_t value) {
    const std::array bytes{
        static_cast<unsigned char>(value),
        static_cast<unsigned char>(value >> 8),
        static_cast<unsigned char>(value >> 16),
        static_cast<unsigned char>(value >> 24),
    };
    std::cout.write(reinterpret_cast<const char*>(bytes.data()), bytes.size());
}

void beginStream(FrameSize size, bool adaptive, unsigned modes, bool idlePacing, bool independent, bool resize) {
    const int output = _fileno(stdout);
    if (_isatty(output) || _setmode(output, _O_BINARY) < 0) {
        throw std::runtime_error("Binary video requires a pipe or redirected output");
    }
    if (resize) std::cout.write("RMA7", 4);
    else if (independent) std::cout.write("RMA6", 4);
    else if (idlePacing) std::cout.write("RMA5", 4);
    else if (modes & fullHDMode) std::cout.write("RMA4", 4);
    else std::cout.write(modes & highRefreshMode ? "RMA3" : adaptive ? "RMA2" : "RMA1", 4);
    writeWord(size.width);
    writeWord(size.height);
    if (independent || idlePacing || (modes & fullHDMode)) writeWord(modes);
    std::cout.flush();
    if (!std::cout) {
        throw std::runtime_error("Could not write media stream header");
    }
}

void writeAccessUnit(const void* data, std::uint32_t bytes, std::optional<unsigned> quality,
                     std::optional<std::uint32_t> idleGapMicros, std::optional<unsigned> appliedRate,
                     std::optional<unsigned> resolution, FrameSize size, int encoderFailure,
                     std::optional<std::uint64_t> captureTick) {
    if (!bytes || bytes > 1024 * 1024) {
        // Close the pipe before writing any part of this access unit. Use
        // the normal backend fallback instead of ending the approved session.
        throw StreamFailure(encoderFailure, "Invalid encoded frame length");
    }
    writeWord(bytes);
    if (quality) {
        writeWord(*quality);
    }
    if (idleGapMicros) {
        writeWord(*idleGapMicros);
    }
    if (appliedRate) {
        writeWord(*appliedRate);
    }
    if (resolution) {
        writeWord(*resolution);
        writeWord(size.width);
        writeWord(size.height);
        if (captureTick) {
            writeWord(static_cast<std::uint32_t>(*captureTick));
            writeWord(static_cast<std::uint32_t>(*captureTick >> 32));
        }
    }
    std::cout.write(static_cast<const char*>(data), bytes);
    std::cout.flush();
    if (!std::cout) {
        throw std::runtime_error("Media stream closed");
    }
}

struct CaptureDisplay {
    ComPtr<IDXGIAdapter1> adapter;
    ComPtr<IDXGIOutput> output;
    DXGI_OUTPUT_DESC description;
    std::string name;
    bool primary;
    bool nvidia;
};

std::string displayId(std::wstring_view name) {
    constexpr std::wstring_view prefix = LR"(\\.\DISPLAY)";
    if (!name.starts_with(prefix)) return {};
    name.remove_prefix(prefix.size());
    if (name.empty() || name.size() > 4) return {};
    std::string id = "DISPLAY";
    for (const auto digit : name) {
        if (digit < L'0' || digit > L'9') return {};
        id.push_back(static_cast<char>(digit));
    }
    return id;
}

void attachAdapters(std::vector<CaptureDisplay>& displays) {
    ComPtr<IDXGIFactory1> factory;
    if (FAILED(CreateDXGIFactory1(IID_PPV_ARGS(&factory)))) return;
    for (UINT index = 0; ; ++index) {
        ComPtr<IDXGIAdapter1> adapter;
        if (FAILED(factory->EnumAdapters1(index, &adapter))) break;
        DXGI_ADAPTER_DESC1 info{};
        if (FAILED(adapter->GetDesc1(&info)) || (info.Flags & DXGI_ADAPTER_FLAG_SOFTWARE)) continue;
        for (UINT number = 0; ; ++number) {
            ComPtr<IDXGIOutput> output;
            if (FAILED(adapter->EnumOutputs(number, &output))) break;
            DXGI_OUTPUT_DESC description{};
            if (FAILED(output->GetDesc(&description)) || !description.AttachedToDesktop) continue;
            for (auto& display : displays) {
                if (description.Monitor == display.description.Monitor &&
                    EqualRect(&display.description.DesktopCoordinates, &description.DesktopCoordinates) &&
                    display.name == displayId(description.DeviceName)) {
                    display.adapter = adapter;
                    display.output = output;
                    display.nvidia = info.VendorId == 0x10de;
                    break;
                }
            }
        }
    }
}

std::vector<CaptureDisplay> captureDisplays() {
    // Win32 knows about active monitors even on the Basic Display driver.
    // A DXGI output may only accelerate that exact monitor and physical rectangle.
    std::array<HMONITOR, 16> monitors{};
    EnumDisplayMonitors(nullptr, nullptr, [](HMONITOR monitor, HDC, LPRECT, LPARAM param) -> BOOL {
        auto& list = *reinterpret_cast<decltype(monitors)*>(param);
        auto slot = std::find(list.begin(), list.end(), nullptr);
        if (slot == list.end()) return FALSE;
        *slot = monitor;
        return TRUE;
    }, reinterpret_cast<LPARAM>(&monitors));
    std::vector<CaptureDisplay> displays;
    for (auto monitor : monitors) {
        if (!monitor) break;
        MONITORINFOEXW info{};
        info.cbSize = sizeof(info);
        if (!GetMonitorInfoW(monitor, &info)) continue;
        auto id = displayId(info.szDevice);
        if (id.empty()) continue;
        DXGI_OUTPUT_DESC description{};
        wcscpy_s(description.DeviceName, info.szDevice);
        description.DesktopCoordinates = info.rcMonitor;
        description.Monitor = monitor;
        displays.push_back({{}, {}, description, id, (info.dwFlags & MONITORINFOF_PRIMARY) != 0, false});
    }
    std::stable_partition(displays.begin(), displays.end(), [](const auto& display) { return display.primary; });
    return displays;
}

CaptureDisplay selectDisplay(std::string_view name) {
    auto displays = captureDisplays();
    // --list-displays must keep working when a graphics driver hangs.
    if (!enabled(L"REMOTE_VIDEO_GDI")) attachAdapters(displays);
    if (!displays.empty() && name.empty() && displays.front().primary) {
        return displays.front();
    }
    const auto match = std::find_if(displays.begin(), displays.end(), [name](const auto& display) {
        return display.name == name;
    });
    if (match == displays.end()) {
        throw CaptureUnavailable("The requested display is unavailable");
    }
    return *match;
}

void listDisplays() {
    for (const auto& display : captureDisplays()) {
        const auto& bounds = display.description.DesktopCoordinates;
        std::cout << display.name << ' ' << bounds.left << ' ' << bounds.top << ' '
                  << bounds.right - bounds.left << ' ' << bounds.bottom - bounds.top << ' '
                  << display.primary << '\n';
    }
}

ComPtr<IDXGIOutputDuplication> openDesktop(const CaptureDisplay& display, ID3D11Device* device) {
    ComPtr<IDXGIOutput1> output;
    // The desktop scaler and cursor compositor require shader model 4.0.
    if (!display.output || !device || device->GetFeatureLevel() < D3D_FEATURE_LEVEL_10_0 ||
        display.output.As(&output) == E_NOINTERFACE) return {};
    if (!output) throw CaptureUnavailable("DXGI output temporarily unavailable");
    ComPtr<IDXGIOutputDuplication> duplication;
    const auto status = output->DuplicateOutput(device, &duplication);
    // The driver may not implement duplication or may have reached its
    // simultaneous capture limit. Access denial and lost devices stay fatal
    // to this capture attempt and must never fall through to a screen copy.
    if (status == DXGI_ERROR_UNSUPPORTED || status == E_NOTIMPL || status == DXGI_ERROR_NOT_CURRENTLY_AVAILABLE)
        return {};
    checkCapture(status, "DuplicateOutput");
    return duplication;
}

void waitUntil(Clock::time_point time, HANDLE timer) {
    const auto remaining = time - Clock::now();
    if (remaining <= Clock::duration::zero()) {
        return;
    }
    LARGE_INTEGER due{};
    due.QuadPart = -std::max(1LL, std::chrono::duration_cast<std::chrono::nanoseconds>(remaining).count() / 100);
    if (!timer || !SetWaitableTimer(timer, &due, 0, nullptr, nullptr, FALSE) ||
        WaitForSingleObject(timer, INFINITE) != WAIT_OBJECT_0) {
        std::this_thread::sleep_until(time);
    }
}

struct DesktopFrame {
    IDXGIOutputDuplication* duplication;
    ~DesktopFrame() { duplication->ReleaseFrame(); }
};

bool copyDesktopFrame(IDXGIOutputDuplication* duplication, ID3D11DeviceContext* context,
                      ID3D11Texture2D* destination, FrameSize size, UINT timeoutMs,
                      ID3D11Device* device, DesktopPointer* pointer) {
    DXGI_OUTDUPL_FRAME_INFO info{};
    ComPtr<IDXGIResource> resource;
    const auto status = duplication->AcquireNextFrame(timeoutMs, &info, &resource);
    if (status == DXGI_ERROR_WAIT_TIMEOUT) {
        return false;
    }
    checkCapture(status, "AcquireNextFrame");
    const DesktopFrame frame{duplication};
    if (pointer) pointer->update(device, duplication, info);
    if (info.LastPresentTime.QuadPart == 0 && !pointer) {
        return false;
    }
    ComPtr<ID3D11Texture2D> texture;
    checkWin(resource.As(&texture), "query desktop texture");
    D3D11_TEXTURE2D_DESC desc{};
    texture->GetDesc(&desc);
    if (desc.Width != size.width || desc.Height != size.height ||
        desc.Format != DXGI_FORMAT_B8G8R8A8_UNORM) {
        throw std::runtime_error("Desktop texture does not match the encoder frame");
    }
    context->CopyResource(destination, texture.Get());
    return true;
}

struct NvSession {
    NV_ENCODE_API_FUNCTION_LIST api{};
    NV_ENC_CONFIG config{};
    NV_ENC_INITIALIZE_PARAMS init{};
    bool fullPass = false;
    void* encoder = nullptr;
    std::array<NV_ENC_REGISTERED_PTR, 4> resources{};
    NV_ENC_OUTPUT_PTR output = nullptr;

    ~NvSession() {
        if (output) {
            api.nvEncDestroyBitstreamBuffer(encoder, output);
        }
        for (auto resource : resources) {
            if (resource) api.nvEncUnregisterResource(encoder, resource);
        }
        if (encoder) {
            api.nvEncDestroyEncoder(encoder);
        }
    }
};

// Use a one-frame VBV only in the measured middle range (0.10–0.20
// bits/pixel/frame). At low rates it can overshoot. At high rates,
// especially just after scaling down, it blurs the first text refresh.
constexpr bool roomForShortBuffer(Quality quality, FrameSize size) {
    const auto pixels = std::uint64_t{size.width} * size.height * quality.fps;
    const auto bits = std::uint64_t{quality.bitrate};
    return bits * 10 >= pixels && bits * 5 <= pixels;
}
static_assert(roomForShortBuffer({11'000'000, 30}, fullHDSize));
static_assert(roomForShortBuffer({36'000'000, 30}, ultraHDSize));
static_assert(!roomForShortBuffer({36'000'000, 30}, fullHDSize));
static_assert(!roomForShortBuffer({26'000'000, 30}, fullHDSize));
static_assert(!roomForShortBuffer({2'200'000, 24}, fullHDSize));
static_assert(!roomForShortBuffer({5'500'000, 30}, ultraHDSize));

void applyRate(NV_ENC_CONFIG& config, Quality quality, FrameSize size, bool fullPass) {
    auto& rate = config.rcParams;
    rate.averageBitRate = quality.bitrate;
    rate.maxBitRate = quality.bitrate;
    // Keep the burst budget below the host's one-MiB access-unit limit even at 15 FPS.
    // Keep Main, 4:4:4 and the high-throughput presets unchanged.
    const auto frames = IsEqualGUID(config.profileGUID, NV_ENC_AV1_PROFILE_MAIN_GUID) ||
        IsEqualGUID(config.profileGUID, NV_ENC_HEVC_PROFILE_MAIN_GUID) ||
        (fullPass && roomForShortBuffer(quality, size)) ? 1u : 3u;
    rate.vbvBufferSize = std::min(quality.bitrate * frames / quality.fps, 7'500'000u);
    rate.vbvInitialDelay = rate.vbvBufferSize;
}

Quality streamQuality(unsigned modes, unsigned rate, unsigned fps) {
    constexpr std::array ultraHDBitrate{4'000'000u, 9'000'000u, 36'000'000u, 80'000'000u, 50'000'000u};
    constexpr std::array quadHDBitrate{3'000'000u, 6'000'000u, 22'000'000u, 48'000'000u, 32'000'000u};
    constexpr std::array fullHDBitrate{1'000'000u, 2'200'000u, 11'000'000u, 26'000'000u, 16'000'000u};
    if (modes & ultraHDMode) return {ultraHDBitrate[rate], qualities[fps].fps};
    if (modes & quadHDMode) return {quadHDBitrate[rate], qualities[fps].fps};
    if (modes) return {fullHDBitrate[rate], qualities[fps].fps};
    return {qualities[rate].bitrate, qualities[fps].fps};
}

Quality effectiveQuality(unsigned modes, const StreamQuality& settings) {
    auto quality = streamQuality(modes, settings.rate, settings.fps);
    if (settings.rate == 0 && settings.resolution != 2) {
        const auto divisor = settings.resolution == 3 ? 16u : settings.resolution == 0 ? 8u : 3u;
        quality.bitrate = std::max(180'000u, quality.bitrate / divisor);
    }
    if (settings.wide && (modes & wideRateMode) && settings.resolution == 2) {
        const unsigned top = modes & supports120Mode ? highRefreshQuality :
            modes & supports60Mode ? fullHDQuality : defaultQuality;
        const unsigned profileLimit = modes & colorActiveMode ? 500'000'000u : 240'000'000u;
        if (settings.rate == top)
            quality.bitrate = std::min({settings.ceiling, profileLimit, quality.fps * 5'000'000u});
    } else if (settings.ceiling) quality.bitrate = std::min(quality.bitrate, settings.ceiling);
    // HEVC Main tier level 5.1 is limited to 40 Mbps at 4K60.
    if (modes & hevcActiveMode) quality.bitrate = std::min(quality.bitrate, 40'000'000u);
    return quality;
}

bool reconfigure(NvSession& session, Quality quality, FrameSize size) {
    auto config = session.config;
    applyRate(config, quality, size, session.fullPass);
    if (IsEqualGUID(config.profileGUID, NV_ENC_AV1_PROFILE_MAIN_GUID)) {
        // On very small per-pixel budgets NVENC can overshoot a 4K AV1
        // refresh by more than a MiB. Bound quantizer selection until the
        // picture shrinks or bandwidth returns. Simply clearing enableMinQP
        // leaves the old floor active on some drivers.
        auto& rate = config.rcParams;
        const bool constrained = rate.vbvBufferSize * 48u <= size.width * size.height;
        if (constrained || rate.enableMinQP) {
            const unsigned floor = constrained ? 254u : 1u;
            rate.enableMinQP = 1;
            rate.minQP = {floor, floor, floor};
        }
    }
    NV_ENC_RECONFIGURE_PARAMS params{};
    params.version = NV_ENC_RECONFIGURE_PARAMS_VER;
    params.reInitEncodeParams = session.init;
    params.reInitEncodeParams.encodeWidth = params.reInitEncodeParams.darWidth = size.width;
    params.reInitEncodeParams.encodeHeight = params.reInitEncodeParams.darHeight = size.height;
    params.reInitEncodeParams.frameRateNum = quality.fps;
    params.reInitEncodeParams.encodeConfig = &config;
    params.resetEncoder = session.init.encodeWidth != size.width || session.init.encodeHeight != size.height;
    params.forceIDR = params.resetEncoder;
    const auto status = session.api.nvEncReconfigureEncoder(session.encoder, &params);
    if (status != NV_ENC_SUCCESS) {
        std::cerr << "NVENC kept previous video quality, NVENCSTATUS=" << status << '\n';
        return false;
    }
    session.config = config;
    session.init.encodeWidth = session.init.darWidth = size.width;
    session.init.encodeHeight = session.init.darHeight = size.height;
    session.init.frameRateNum = quality.fps;
    return true;
}

struct Map {
    NvSession& session;
    NV_ENC_INPUT_PTR input;

    ~Map() { session.api.nvEncUnmapInputResource(session.encoder, input); }
};

struct OutputPacket {
    NvSession& session;
    ~OutputPacket() { session.api.nvEncUnlockBitstream(session.encoder, session.output); }
};

void openEncoderDevice(NvSession& session, ID3D11Device* device) {
    NV_ENC_OPEN_ENCODE_SESSION_EX_PARAMS open{};
    open.version = NV_ENC_OPEN_ENCODE_SESSION_EX_PARAMS_VER;
    open.device = device;
    open.deviceType = NV_ENC_DEVICE_TYPE_DIRECTX;
    open.apiVersion = NVENCAPI_VERSION;
    checkNv(session.api.nvEncOpenEncodeSessionEx(&open, &session.encoder), "open session");
}

void openSession(NvSession& session, HMODULE library, ID3D11Device* device) {
    const auto symbol = GetProcAddress(library, "NvEncodeAPICreateInstance");
    if (!symbol) {
        throw std::runtime_error("NVENC DLL does not export NvEncodeAPICreateInstance");
    }
    using CreateInstance = NVENCSTATUS (NVENCAPI*)(NV_ENCODE_API_FUNCTION_LIST*);
    session.api.version = NV_ENCODE_API_FUNCTION_LIST_VER;
    checkNv(std::bit_cast<CreateInstance>(symbol)(&session.api), "NvEncodeAPICreateInstance");

    openEncoderDevice(session, device);
}

int encoderCap(NvSession& session, NV_ENC_CAPS query, const GUID& codec = NV_ENC_CODEC_H264_GUID) {
    NV_ENC_CAPS_PARAM params{};
    params.version = NV_ENC_CAPS_PARAM_VER;
    params.capsToQuery = query;
    int value = 0;
    return session.api.nvEncGetEncodeCaps(session.encoder, codec, &params, &value)
        == NV_ENC_SUCCESS ? value : 0;
}

bool supportsMain(NvSession& session, FrameSize size, FrameSize minimum, const GUID& codec, NV_ENC_LEVEL level) {
    const auto cap = [&](NV_ENC_CAPS query) { return encoderCap(session, query, codec); };
    if (cap(NV_ENC_CAPS_LEVEL_MAX) < level ||
        cap(NV_ENC_CAPS_WIDTH_MAX) < static_cast<int>(size.width) ||
        cap(NV_ENC_CAPS_HEIGHT_MAX) < static_cast<int>(size.height) ||
        cap(NV_ENC_CAPS_WIDTH_MIN) > static_cast<int>(minimum.width) ||
        cap(NV_ENC_CAPS_HEIGHT_MIN) > static_cast<int>(minimum.height) ||
        !cap(NV_ENC_CAPS_SUPPORT_DYN_RES_CHANGE) || !cap(NV_ENC_CAPS_SUPPORT_DYN_BITRATE_CHANGE)) return false;
    std::array<NV_ENC_BUFFER_FORMAT, 32> formats{};
    std::uint32_t count{};
    return session.api.nvEncGetInputFormats(session.encoder, codec, formats.data(), static_cast<std::uint32_t>(formats.size()), &count) == NV_ENC_SUCCESS &&
        count <= formats.size() && std::find(formats.begin(), formats.begin() + count, pixelFormat) != formats.begin() + count;
}

bool supportsFormat(NvSession& session, FrameSize profile, unsigned fps, NV_ENC_LEVEL level) {
    const auto blocksPerSecond = (profile.width + 15) / 16 * ((profile.height + 15) / 16) * fps;
    return encoderCap(session, NV_ENC_CAPS_LEVEL_MAX) >= level &&
        encoderCap(session, NV_ENC_CAPS_WIDTH_MAX) >= static_cast<int>(profile.width) &&
        encoderCap(session, NV_ENC_CAPS_HEIGHT_MAX) >= static_cast<int>(profile.height) &&
        encoderCap(session, NV_ENC_CAPS_MB_PER_SEC_MAX) >= static_cast<int>(blocksPerSecond) &&
        encoderCap(session, NV_ENC_CAPS_SUPPORT_DYN_BITRATE_CHANGE) != 0;
}

void initializeEncoder(NvSession& session, FrameSize size, bool streaming, unsigned modes, bool resize, bool color,
                       const GUID& codec, ID3D11Device* device) {
    const bool av1 = IsEqualGUID(codec, NV_ENC_CODEC_AV1_GUID);
    const bool hevc = IsEqualGUID(codec, NV_ENC_CODEC_HEVC_GUID);
    const auto& presetGuid = modes & large120Mode ? NV_ENC_PRESET_P2_GUID : streaming ? NV_ENC_PRESET_P5_GUID : NV_ENC_PRESET_P4_GUID;
    NV_ENC_PRESET_CONFIG preset{};
    preset.version = NV_ENC_PRESET_CONFIG_VER;
    preset.presetCfg.version = NV_ENC_CONFIG_VER;
    checkNv(session.api.nvEncGetEncodePresetConfigEx(
                session.encoder, codec, presetGuid,
                NV_ENC_TUNING_INFO_ULTRA_LOW_LATENCY, &preset), "query video preset");
    preset.presetCfg.frameIntervalP = 1;
    preset.presetCfg.rcParams.enableLookahead = 0;
    preset.presetCfg.rcParams.rateControlMode = NV_ENC_PARAMS_RC_CONSTQP;
    preset.presetCfg.rcParams.constQP = {26, 26, 26};

    if (streaming) {
        auto& config = preset.presetCfg;
        config.profileGUID = av1 ? NV_ENC_AV1_PROFILE_MAIN_GUID :
            hevc ? NV_ENC_HEVC_PROFILE_MAIN_GUID :
            color ? NV_ENC_H264_PROFILE_HIGH_444_GUID : NV_ENC_H264_PROFILE_BASELINE_GUID;
        // Normal refresh remains time-based at two seconds. Allow a longer GOP
        // only when the host receives continuous healthy decoder feedback.
        config.gopLength = modes & fps144Mode ? 864 : modes & supports120Mode ? 720 : modes & supports60Mode ? 360 : 180;
        config.rcParams.rateControlMode = NV_ENC_PARAMS_RC_CBR;
        if (modes && !(modes & large120Mode) && encoderCap(session, NV_ENC_CAPS_SUPPORT_TEMPORAL_AQ, codec)) {
            config.rcParams.enableTemporalAQ = 1;
        }
        applyRate(config, streamQuality(modes, defaultQuality, defaultQuality), size, false);
        if (av1) {
            auto& main = config.encodeCodecConfig.av1Config;
            main.level = modes & (quadHDMode | ultraHDMode) ? NV_ENC_LEVEL_AV1_52 : NV_ENC_LEVEL_AV1_41;
            main.tier = NV_ENC_TIER_AV1_0;
            main.idrPeriod = config.gopLength;
            main.repeatSeqHdr = 1;
            main.chromaFormatIDC = 1;
        } else if (hevc) {
            auto& main = config.encodeCodecConfig.hevcConfig;
            main.level = modes & (quadHDMode | ultraHDMode) ? NV_ENC_LEVEL_HEVC_51 : NV_ENC_LEVEL_HEVC_41;
            main.tier = NV_ENC_TIER_HEVC_MAIN;
            main.idrPeriod = config.gopLength;
            main.repeatSPSPPS = 1; // VPS, SPS and PPS on every IDR.
            main.chromaFormatIDC = 1;
        } else {
            auto& h264 = config.encodeCodecConfig.h264Config;
            h264.level = modes & ultraHD120Mode ? NV_ENC_LEVEL_H264_60 :
                modes & (ultraHD60Mode | quadHD120Mode) ? NV_ENC_LEVEL_H264_52 :
                modes & (highRefreshMode | quadHDMode | ultraHDMode) ? NV_ENC_LEVEL_H264_51 :
                modes & fullHDMode ? NV_ENC_LEVEL_H264_42 : NV_ENC_LEVEL_H264_31;
            if (modes & fps144Mode) {
                h264.level = modes & ultraHDMode ? NV_ENC_LEVEL_H264_61 :
                    (modes & quadHDMode) && size.height > 1440 ? NV_ENC_LEVEL_H264_60 : NV_ENC_LEVEL_H264_52;
            }
            h264.idrPeriod = config.gopLength;
            h264.repeatSPSPPS = 1;
            if (color) h264.chromaFormatIDC = 3;
            h264.entropyCodingMode = color ? NV_ENC_H264_ENTROPY_CODING_MODE_CABAC : NV_ENC_H264_ENTROPY_CODING_MODE_CAVLC;
        }
    }

    session.config = preset.presetCfg;
    auto& init = session.init;
    init.version = NV_ENC_INITIALIZE_PARAMS_VER;
    init.encodeGUID = codec;
    init.presetGUID = presetGuid;
    init.tuningInfo = NV_ENC_TUNING_INFO_ULTRA_LOW_LATENCY;
    init.encodeWidth = size.width;
    init.encodeHeight = size.height;
    init.darWidth = size.width;
    init.darHeight = size.height;
    if (resize) {
        init.maxEncodeWidth = size.width;
        init.maxEncodeHeight = size.height;
    }
    init.frameRateNum = qualities[defaultQuality].fps;
    init.frameRateDen = 1;
    init.enablePTD = 1;
    init.encodeConfig = &session.config;
    // Do not change the pass count on the fly. Both modes keep one
    // reference picture interval and zero lookahead. Preserve capacity
    // for 4K60 and larger 120/144 Hz modes, even if currently scaled down.
    if (streaming && !color && !av1 && !hevc && modes && !(modes & (large120Mode | ultraHD60Mode)) &&
        session.config.rcParams.multiPass == NV_ENC_TWO_PASS_QUARTER_RESOLUTION) {
        session.config.rcParams.multiPass = NV_ENC_TWO_PASS_FULL_RESOLUTION;
        applyRate(session.config, streamQuality(modes, defaultQuality, defaultQuality), size, true);
        const auto result = session.api.nvEncInitializeEncoder(session.encoder, &init);
        if (result == NV_ENC_SUCCESS) {
            session.fullPass = true;
            return;
        }
        // No resources have been registered and no bitstream has been
        // exposed. Retry the original preset in a clean driver session.
        std::cerr << "NVENC using preset multipass, NVENCSTATUS=" << result << '\n';
        const auto closed = session.api.nvEncDestroyEncoder(session.encoder);
        session.encoder = nullptr;
        checkNv(closed, "close rejected encoder");
        openEncoderDevice(session, device);
        session.config = preset.presetCfg;
    }
    checkNv(session.api.nvEncInitializeEncoder(session.encoder, &init), "initialize video encoder");
}

NV_ENC_REGISTERED_PTR registerTexture(NvSession& session, ID3D11Texture2D* texture, FrameSize size) {
    NV_ENC_REGISTER_RESOURCE registration{};
    registration.version = NV_ENC_REGISTER_RESOURCE_VER;
    registration.resourceType = NV_ENC_INPUT_RESOURCE_TYPE_DIRECTX;
    registration.resourceToRegister = texture;
    registration.width = size.width;
    registration.height = size.height;
    registration.bufferFormat = pixelFormat;
    registration.bufferUsage = NV_ENC_INPUT_IMAGE;
    checkNv(session.api.nvEncRegisterResource(session.encoder, &registration), "register D3D11 texture");
    return registration.registeredResource;
}

void createBitstream(NvSession& session) {
    NV_ENC_CREATE_BITSTREAM_BUFFER stream{};
    stream.version = NV_ENC_CREATE_BITSTREAM_BUFFER_VER;
    checkNv(session.api.nvEncCreateBitstreamBuffer(session.encoder, &stream), "create bitstream");
    session.output = stream.bitstreamBuffer;
}

struct PacketResult {
    std::uint32_t bytes;
    bool idr;
};

struct EncodeSurface {
    FrameSize size{};
    ComPtr<ID3D11Texture2D> texture;
    std::optional<DesktopScaler> scaler;
    ComPtr<ID3D11RenderTargetView> view;
};

PacketResult encode(NvSession& session, unsigned frame, FrameSize size, unsigned surface, bool streaming,
                    std::optional<unsigned> quality, bool forceIdr, std::optional<std::uint32_t> idleGapMicros,
                    std::optional<unsigned> appliedRate, std::optional<unsigned> resolution,
                    std::optional<std::uint64_t> captureTick) {
    NV_ENC_MAP_INPUT_RESOURCE mapped{};
    mapped.version = NV_ENC_MAP_INPUT_RESOURCE_VER;
    mapped.registeredResource = session.resources[surface];
    checkNv(session.api.nvEncMapInputResource(session.encoder, &mapped), "map GPU input");
    const Map map{session, mapped.mappedResource};

    NV_ENC_PIC_PARAMS pic{};
    pic.version = NV_ENC_PIC_PARAMS_VER;
    pic.inputWidth = size.width;
    pic.inputHeight = size.height;
    pic.inputBuffer = map.input;
    pic.bufferFmt = mapped.mappedBufferFmt;
    pic.pictureStruct = NV_ENC_PIC_STRUCT_FRAME;
    pic.outputBitstream = session.output;
    pic.inputTimeStamp = frame;
    if (forceIdr || frame == 0) {
        pic.encodePicFlags = NV_ENC_PIC_FLAG_FORCEIDR | NV_ENC_PIC_FLAG_OUTPUT_SPSPPS;
    }
    checkNv(session.api.nvEncEncodePicture(session.encoder, &pic), "encode GPU frame");

    NV_ENC_LOCK_BITSTREAM bitstream{};
    bitstream.version = NV_ENC_LOCK_BITSTREAM_VER;
    bitstream.outputBitstream = session.output;
    checkNv(session.api.nvEncLockBitstream(session.encoder, &bitstream), "read hardware output");
    const OutputPacket packet{session};
    if (!bitstream.bitstreamBufferPtr || bitstream.bitstreamSizeInBytes == 0 ||
        bitstream.outputTimeStamp != frame) {
        throw StreamFailure(nvencFailureExit, "NVENC returned an empty packet or unexpected timestamp");
    }
    if (streaming) {
        writeAccessUnit(bitstream.bitstreamBufferPtr, bitstream.bitstreamSizeInBytes,
                        quality, idleGapMicros, appliedRate, resolution, size, nvencFailureExit, captureTick);
    }
    return {bitstream.bitstreamSizeInBytes, bitstream.pictureType == NV_ENC_PIC_TYPE_IDR};
}

void drawTextPattern(ID3D11DeviceContext* context, const EncodeSurface& surface, unsigned phase) {
    constexpr std::array<std::array<unsigned, 7>, 6> glyphs{{
        {30, 17, 17, 30, 20, 18, 17}, {14, 17, 17, 17, 17, 17, 14}, {17, 27, 21, 21, 17, 17, 17},
        {14, 17, 17, 31, 17, 17, 17}, {31, 4, 4, 4, 4, 4, 4}, {31, 16, 16, 30, 16, 16, 31}
    }};
    const auto [width, height] = surface.size;
    std::vector<std::uint32_t> pixels(static_cast<std::size_t>(width) * height);
    for (unsigned y = 0; y < height; ++y) {
        const unsigned scale = 1 + y * 3 / height;
        const unsigned row = y / (10 * scale), glyphY = y / scale % 10;
        for (unsigned x = 0; x < width; ++x) {
            const unsigned column = x / (7 * scale), glyphX = x / scale % 7;
            const auto& glyph = glyphs[(column * 13 + row * 7 + column * row + phase) % glyphs.size()];
            const bool ink = glyphX < 5 && glyphY < 7 && (glyph[glyphY] & (16 >> glyphX));
            const unsigned level = ink ? 15 + (column * 19 + row * 23) % 68 : 228 + row % 21;
            pixels[static_cast<std::size_t>(y) * width + x] = 0xff000000 | (level * 0x010101);
        }
    }
    context->UpdateSubresource(surface.texture.Get(), 0, nullptr, pixels.data(), width * sizeof(pixels[0]), 0);
}

// Device creation can wake a sleeping adapter and stall the entire
// machine. An approved session can do this before starting ICE. Do not
// acquire desktop duplication, capture pixels or emit video while waiting.
// "RMG1" and the codec mask arrive only on this child's inherited pipe.
unsigned awaitStreamStart(HANDLE input, const std::optional<CaptureDisplay>& display) {
    HANDLE out = GetStdHandle(STD_OUTPUT_HANDLE);
    DWORD written = 0;
    if (!input || GetFileType(out) != FILE_TYPE_PIPE ||
        !WriteFile(out, "RDP1", 4, &written, nullptr) || written != 4) {
        throw CaptureUnavailable("Device preparation pipe unavailable");
    }
    const auto deadline = Clock::now() + std::chrono::seconds(45);
    std::array<unsigned char, 5> command{};
    for (;;) {
        DWORD available = 0;
        if (!PeekNamedPipe(input, nullptr, 0, nullptr, &available, nullptr) || Clock::now() >= deadline)
            throw CaptureUnavailable("Device preparation cancelled");
        if (available >= command.size()) break;
        Sleep(10);
    }
    DWORD received = 0;
    if (!ReadFile(input, command.data(), static_cast<DWORD>(command.size()), &received, nullptr) ||
        received != command.size() || command[0] != 'R' || command[1] != 'M' ||
        command[2] != 'G' || command[3] != '1' || command[4] > 15) {
        throw CaptureUnavailable("Invalid device start command");
    }
    if (display) {
        const auto active = captureDisplays();
        if (std::none_of(active.begin(), active.end(), [&](const auto& item) {
                return item.name == display->name && item.description.Monitor == display->description.Monitor &&
                    EqualRect(&item.description.DesktopCoordinates, &display->description.DesktopCoordinates);
            })) throw CaptureUnavailable("Display changed during device preparation");
    }
    return command[4];
}

void runProbe(Mode mode, std::string_view displayName, bool software, bool& wroteHeader, bool& preparing) {
    const bool desktop = mode == Mode::desktopProbe || mode == Mode::desktopStream;
    const bool idlePattern = mode == Mode::idlePatternStream;
    const bool motionText = mode == Mode::motionTextStream;
    const bool textPattern = mode == Mode::textPatternStream || motionText;
    const bool streaming = mode == Mode::patternStream || mode == Mode::desktopStream || idlePattern || textPattern;
    const auto commands = streaming ? qualityPipe() : nullptr;
    const auto display = desktop ? std::optional{selectDisplay(displayName)} : std::nullopt;
    if (!software && display && !display->nvidia) {
        throw std::runtime_error("The requested display is not on an NVIDIA adapter");
    }
    const auto library = std::unique_ptr<std::remove_pointer_t<HMODULE>, decltype(&FreeLibrary)>(
        software ? nullptr : LoadLibraryExW(L"nvEncodeAPI64.dll", nullptr, LOAD_LIBRARY_SEARCH_SYSTEM32), &FreeLibrary);
    if (!software && !library) {
        throw std::runtime_error("NVENC driver DLL unavailable in System32");
    }
    auto adapter = display ? display->adapter : software ? nullptr : findNvidiaAdapter();
    ComPtr<ID3D11Device> device;
    ComPtr<ID3D11DeviceContext> context;
    if (!desktop || adapter) {
        const auto driver = adapter ? D3D_DRIVER_TYPE_UNKNOWN :
            enabled(L"REMOTE_VIDEO_MF") ? D3D_DRIVER_TYPE_HARDWARE : D3D_DRIVER_TYPE_WARP;
        const auto status = D3D11CreateDevice(adapter.Get(), driver, nullptr, D3D11_CREATE_DEVICE_BGRA_SUPPORT,
                                              nullptr, 0, D3D11_SDK_VERSION, &device, nullptr, &context);
        if (FAILED(status) && (status == E_ACCESSDENIED || !desktop || !software))
            checkCapture(status, "create D3D11 device");
    }

    unsigned permitted = 15;
    if (preparing) {
        permitted = awaitStreamStart(commands, display);
        preparing = false;
    }
    ComPtr<IDXGIOutputDuplication> duplication;
    DWORD desktopRefresh = 0;
    bool gdi = false;
    std::optional<GdiCapture> cpuFrame;
    const auto requestedMode = [commands](const wchar_t* name) { return commands && enabled(name); };
    const bool highRefreshRequested = requestedMode(L"REMOTE_VIDEO_HFR");
    const bool fullHDRequested = requestedMode(L"REMOTE_VIDEO_FHD");
    const bool idlePacing = (desktop || idlePattern || mode == Mode::textPatternStream) && requestedMode(L"REMOTE_VIDEO_IDLE");
    const bool independent = requestedMode(L"REMOTE_VIDEO_SETTINGS");
    const bool ultraHDRequested = independent && requestedMode(L"REMOTE_VIDEO_UHD");
    const bool ultraHD60Requested = ultraHDRequested && requestedMode(L"REMOTE_VIDEO_UHD60");
    const bool quadHDRequested = independent && requestedMode(L"REMOTE_VIDEO_QHD");
    const bool resizeRequested = independent && streaming && requestedMode(L"REMOTE_VIDEO_RESOLUTION");
    ComPtr<ID3D11Texture2D> desktopCopy;
    std::array<EncodeSurface, 4> surfaces;
    NvSession session;
    if (!software) openSession(session, library.get(), device.Get());
    FrameSize quadLimit = quadHDRequested && requestedMode(L"REMOTE_VIDEO_QHD1600")
        ? FrameSize{2560, 1600} : quadHDSize;
    FrameSize desktopSize = ultraHDRequested ? ultraHDSize : quadHDRequested ? quadLimit :
        highRefreshRequested || fullHDRequested ? fullHDSize :
        resizeRequested ? FrameSize{1280, 720} : FrameSize{320, 180};
    auto captureSize = desktopSize;
    unsigned rotation = 0;
    if (desktop) {
        DEVMODEW settings{};
        settings.dmSize = sizeof(settings);
        if (EnumDisplaySettingsW(display->description.DeviceName, ENUM_CURRENT_SETTINGS, &settings))
            desktopRefresh = settings.dmDisplayFrequency;
        duplication = openDesktop(*display, device.Get());
        DXGI_OUTDUPL_DESC desktopDesc{};
        if (duplication) {
            duplication->GetDesc(&desktopDesc);
        } else {
            if (!software) throw std::runtime_error("Desktop Duplication unsupported");
            gdi = true;
            device.Reset();
            context.Reset();
            std::cerr << "Desktop capture: GDI (system memory)\n";
        }
        const auto& bounds = display->description.DesktopCoordinates;
        desktopSize = {static_cast<UINT>(bounds.right - bounds.left), static_cast<UINT>(bounds.bottom - bounds.top)};
        rotation = desktopDesc.Rotation >= DXGI_MODE_ROTATION_ROTATE90
            ? static_cast<unsigned>(desktopDesc.Rotation - DXGI_MODE_ROTATION_IDENTITY) : 0;
        captureSize = rotation % 2 ? FrameSize{desktopSize.height, desktopSize.width} : desktopSize;
    }

    unsigned modes = 0;
    const bool supports60Hz = !desktop || desktopRefresh >= 59 || (gdi && desktopRefresh <= 1);
    const bool highRefreshSource = !gdi && highRefreshRequested && (!desktop || desktopRefresh >= 119);
    const bool wantsUHD120 = ultraHD60Requested && highRefreshSource && requestedMode(L"REMOTE_VIDEO_UHD120");
    const bool supports120 = !software && highRefreshSource &&
        supportsFormat(session, fullHDSize, qualities[highRefreshQuality].fps, NV_ENC_LEVEL_H264_51);
    if (!software && quadLimit != quadHDSize &&
        !supportsFormat(session, fitStream(desktopSize, quadLimit), 60, NV_ENC_LEVEL_H264_51)) {
        quadLimit = quadHDSize;
    }
    const FrameSize quadPicture = fitStream(desktopSize, quadLimit);
    const FrameSize quadLimit120 = requestedMode(L"REMOTE_VIDEO_QHD1600_120") ? quadLimit : quadHDSize;
    const auto quadPicture120 = fitStream(desktopSize, quadLimit120);
    const bool wantsQuad120 = highRefreshSource && quadHDRequested && requestedMode(L"REMOTE_VIDEO_QHD120") &&
        quadPicture120 != fitStream(desktopSize, fullHDSize);
    // Level 5.2 covers 2560x1600 at 120 Hz. As for 4K60 below, the driver
    // may report a lower macroblock throughput cap even on supported cards.
    const bool quad120 = !software && wantsQuad120 &&
        supportsFormat(session, quadPicture120, 60, NV_ENC_LEVEL_H264_52);
    const bool nativeUHD = desktopSize.width >= ultraHDSize.width && desktopSize.height >= ultraHDSize.height;
    const bool largeSource = fitStream(desktopSize, ultraHDSize) != fitStream(desktopSize, fullHDSize);
    if (!software && ultraHDRequested && (nativeUHD || (wantsUHD120 && largeSource)) &&
        (!quad120 || (wantsUHD120 && encoderCap(session, NV_ENC_CAPS_LEVEL_MAX) >= NV_ENC_LEVEL_H264_60)) &&
        supportsFormat(session, ultraHDSize, 30, NV_ENC_LEVEL_H264_51)) {
        modes = ultraHDMode;
        // 部分显卡实测可持续编码 4K60，但宏块吞吐量查询仍返回 Level 5.1 的上限。
        // 4K60 检查自身 Level，并沿用上面的最大尺寸和动态码率检查。
        if (ultraHD60Requested && supports60Hz && encoderCap(session, NV_ENC_CAPS_LEVEL_MAX) >= NV_ENC_LEVEL_H264_52) {
            modes |= ultraHD60Mode;
            if (wantsUHD120 && encoderCap(session, NV_ENC_CAPS_LEVEL_MAX) >= NV_ENC_LEVEL_H264_60)
                modes |= ultraHD120Mode;
        }
    } else if (quad120) {
        modes = quadHDMode | quadHD120Mode;
    } else if (!software && !supports120 && quadHDRequested && supports60Hz &&
        quadPicture != fitStream(desktopSize, fullHDSize) && supportsFormat(session, quadPicture, 60, NV_ENC_LEVEL_H264_51)) {
        modes = quadHDMode;
    } else {
        if (supports120) {
            modes |= highRefreshMode;
        }
        if (!software && fullHDRequested && supports60Hz &&
            supportsFormat(session, fullHDSize, qualities[fullHDQuality].fps, NV_ENC_LEVEL_H264_42)) {
            modes |= fullHDMode;
        }
    }
    std::unique_ptr<SoftwareH264> fallback;
    unsigned mfLevel = 31;
    unsigned mfCadence = 30;
    std::vector<CLSID> mfHardware;
    // Explicit software mode is also used for reproducible CPU-only tests.
    if (software && !enabled(L"REMOTE_VIDEO_GDI") && !enabled(L"REMOTE_VIDEO_SOFTWARE")) {
        try { mfHardware = SoftwareH264::hardwareEncoders(); }
        catch (const std::exception& e) { std::cerr << e.what() << '\n'; }
    }
    const CLSID* mfBackend = nullptr;
    const auto probeDeadline = Clock::now() + std::chrono::seconds(3);
    const auto tryMediaMode = [&](const MediaMode& choice, const CLSID* hardware) {
        const auto& [offered, flags, maximum, level, cadence] = choice;
        const auto picture = fitStream(desktopSize, maximum);
        const auto quality = streamQuality(flags, defaultQuality, defaultQuality);
        if (hardware && Clock::now() >= probeDeadline) return false;
        try {
            auto candidate = std::make_unique<SoftwareH264>(device.Get(), picture.width, picture.height,
                                                            quality.bitrate, quality.fps, level, cadence, hardware);
            candidate->verifyOutput(device.Get(), context.Get());
            fallback = std::move(candidate);
            modes = flags;
            mfLevel = level;
            mfCadence = cadence;
            mfBackend = hardware;
            std::cerr << "Media Foundation selected " << (hardware ? "hardware" : "software")
                      << " H.264 at " << picture.width << 'x' << picture.height << " up to " << cadence << " FPS\n";
            return true;
        } catch (const std::exception& e) {
            std::cerr << "Media Foundation " << picture.width << 'x' << picture.height << '@' << cadence
                      << " unavailable: " << e.what() << '\n';
            return false;
        }
    };
    if (software) {
        const bool uhd = !gdi && ultraHDRequested && (nativeUHD || (wantsUHD120 && largeSource));
        const std::array choices{
            MediaMode{uhd && wantsUHD120, ultraHDMode | ultraHD60Mode | ultraHD120Mode, ultraHDSize, 60, 120},
            MediaMode{wantsQuad120, quadHDMode | quadHD120Mode, quadLimit120, 52, 120},
            MediaMode{uhd && ultraHD60Requested && supports60Hz, ultraHDMode | ultraHD60Mode, ultraHDSize, 52, 60},
            MediaMode{fullHDRequested && highRefreshSource, fullHDMode | highRefreshMode, fullHDSize, 51, 120},
            MediaMode{!gdi && quadHDRequested && largeSource && supports60Hz, quadHDMode, quadLimit, 51, 60},
            MediaMode{uhd, ultraHDMode, ultraHDSize, 51, 30},
            MediaMode{fullHDRequested && supports60Hz, fullHDMode, fullHDSize, 42, 60},
            MediaMode{true, 0, {1280, 720}, 31, 30},
        };
        if (!selectMediaMode(choices, mfHardware, tryMediaMode))
            throw std::runtime_error("No compatible Media Foundation H.264 encoder");
    }
    const FrameSize limit = modes & ultraHDMode ? ultraHDSize : modes & quadHD120Mode ? quadLimit120 : modes & quadHDMode ? quadLimit :
        modes ? fullHDSize : FrameSize{1280, 720};
    const FrameSize size = streaming ? fitStream(desktopSize, limit) : desktopSize;
    // Refine the already validated 120 Hz format. Do not infer 144 Hz
    // from the lower display mode or raise the Media Foundation ceiling.
    if (!software && independent && (modes & supports120Mode) && requestedMode(L"REMOTE_VIDEO_HFR144") &&
        (!desktop || desktopRefresh >= 143)) {
        const int maxLevel = encoderCap(session, NV_ENC_CAPS_LEVEL_MAX);
        bool capable = false;
        if (modes & ultraHD120Mode) {
            capable = requestedMode(L"REMOTE_VIDEO_UHD144") && maxLevel >= NV_ENC_LEVEL_H264_61;
        } else if (modes & quadHD120Mode) {
            capable = requestedMode(L"REMOTE_VIDEO_QHD144") && maxLevel >= NV_ENC_LEVEL_H264_52 &&
                (size.height <= 1440 || (requestedMode(L"REMOTE_VIDEO_QHD1600_144") && maxLevel >= NV_ENC_LEVEL_H264_60));
        } else if (modes & fullHDMode) {
            capable = maxLevel >= NV_ENC_LEVEL_H264_52;
        }
        if (capable) modes |= fps144Mode;
    }
    const auto smallest = scaledStream(size, 0);
    const bool resize = resizeRequested && (software ? smallest.width >= 64 && smallest.height >= 64 :
        encoderCap(session, NV_ENC_CAPS_SUPPORT_DYN_RES_CHANGE) != 0 &&
        smallest.width >= static_cast<UINT>(std::max(2, encoderCap(session, NV_ENC_CAPS_WIDTH_MIN))) &&
        smallest.height >= static_cast<UINT>(std::max(2, encoderCap(session, NV_ENC_CAPS_HEIGHT_MIN))));
    D3D11_TEXTURE2D_DESC desc{};
    desc.Width = size.width;
    desc.Height = size.height;
    desc.MipLevels = 1;
    desc.ArraySize = 1;
    desc.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
    desc.SampleDesc.Count = 1;
    desc.Usage = D3D11_USAGE_DEFAULT;
    desc.BindFlags = D3D11_BIND_RENDER_TARGET;
    const bool videoCursor = desktop && streaming && enabled(L"REMOTE_VIDEO_CURSOR");
    // Keep the normal video cadence across brief pauses between pointer movements.
    const auto idleAfter = std::chrono::milliseconds(videoCursor ? 1000 : 200);
    DesktopPointer pointer;
    if (desktop && !gdi && (videoCursor || rotation || size != desktopSize || resize)) {
        desc.Width = captureSize.width;
        desc.Height = captureSize.height;
        desc.BindFlags = D3D11_BIND_SHADER_RESOURCE;
        checkWin(device->CreateTexture2D(&desc, nullptr, &desktopCopy), "create full-size GPU texture");
    }
    const bool colorCap = !software && resize && modes && enabled(L"REMOTE_VIDEO_COLOR_CAP") &&
        encoderCap(session, NV_ENC_CAPS_SUPPORT_YUV444_ENCODE) > 0;
    const bool color = colorCap && enabled(L"REMOTE_VIDEO_COLOR");
    const bool large = (modes & (quadHDMode | ultraHDMode)) != 0;
    const bool probeMain = !software && resize && (modes & (fullHDMode | quadHDMode | ultraHDMode));
    const bool av1Cap = probeMain && (permitted & 1) &&
        enabled(L"REMOTE_VIDEO_AV1_CAP") && (!large || ((permitted & 2) && enabled(L"REMOTE_VIDEO_AV1_LARGE"))) &&
        supportsMain(session, size, smallest, NV_ENC_CODEC_AV1_GUID, large ? NV_ENC_LEVEL_AV1_52 : NV_ENC_LEVEL_AV1_41);
    const bool hevcCap = probeMain && (permitted & 4) &&
        enabled(L"REMOTE_VIDEO_HEVC_CAP") && (!large || ((permitted & 8) && enabled(L"REMOTE_VIDEO_HEVC_LARGE"))) &&
        supportsMain(session, size, smallest, NV_ENC_CODEC_HEVC_GUID, large ? NV_ENC_LEVEL_HEVC_51 : NV_ENC_LEVEL_HEVC_41);
    const bool av1 = av1Cap && !color && enabled(L"REMOTE_VIDEO_AV1");
    const bool hevc = hevcCap && !color && !av1 && enabled(L"REMOTE_VIDEO_HEVC");
    const auto& activeCodec = av1 ? NV_ENC_CODEC_AV1_GUID : hevc ? NV_ENC_CODEC_HEVC_GUID : NV_ENC_CODEC_H264_GUID;
    if (!software) {
        // Level 6.1 UHD144 is rejected by drivers that accept UHD120 with
        // High 4:4:4 Predictive. Only this combination loses the last tier.
        if (color && (modes & ultraHDMode)) modes &= ~fps144Mode;
        // The Main decoder probe covers the regular tiers up to 60 Hz.
        if (av1 || hevc) modes &= ~(supports120Mode | fps144Mode);
        initializeEncoder(session, size, streaming, modes, resize, color, activeCodec, device.Get());
        createBitstream(session);
    }
    const auto compactSize = scaledStream(size, 3);
    const bool compactSource = (large && (size.width >= 2400 || size.height >= 1400)) ||
        ((modes & fullHDMode) && size.width >= 1800 && size.height >= 1000);
    const bool compact = resize && enabled(L"REMOTE_VIDEO_COMPACT") && compactSource &&
        compactSize.width >= 64 && compactSize.height >= 64 &&
        (software || (compactSize.width >= static_cast<UINT>(std::max(2, encoderCap(session, NV_ENC_CAPS_WIDTH_MIN, activeCodec))) &&
                      compactSize.height >= static_cast<UINT>(std::max(2, encoderCap(session, NV_ENC_CAPS_HEIGHT_MIN, activeCodec)))));
    const bool wide = !av1 && !hevc && !software && resize && (modes & (quadHDMode | ultraHDMode | highRefreshMode)) &&
        enabled(L"REMOTE_VIDEO_WIDE_RATE") && encoderCap(session, NV_ENC_CAPS_SUPPORT_DYN_BITRATE_CHANGE);
    const bool captureClock = resize && requestedMode(L"REMOTE_VIDEO_CAPTURE_CLOCK");
    const unsigned pipeModes = modes | (captureClock ? captureClockMode : 0u) |
        (compact ? compactMode : 0u) | (wide ? wideRateMode : 0u) |
        (av1Cap ? av1CapMode : 0u) | (av1 ? av1ActiveMode : 0u) |
        (hevcCap ? hevcCapMode : 0u) | (hevc ? hevcActiveMode : 0u) |
        (colorCap ? colorCapMode : 0u) | (color ? colorActiveMode : 0u);
    for (unsigned tier = resize ? 0 : 2; tier <= (compact ? 3u : 2u); ++tier) {
        auto& target = surfaces[tier];
        target.size = scaledStream(size, tier);
        if (gdi) continue;
        desc.Width = target.size.width;
        desc.Height = target.size.height;
        desc.BindFlags = D3D11_BIND_RENDER_TARGET;
        checkWin(device->CreateTexture2D(&desc, nullptr, &target.texture), "create encode texture");
        if (desktopCopy) {
            target.scaler.emplace(device.Get(), desktopCopy.Get(), target.texture.Get(), rotation, videoCursor);
        } else if (!desktop) {
            checkWin(device->CreateRenderTargetView(target.texture.Get(), nullptr, &target.view), "create pattern target");
        }
        if (!software) session.resources[tier] = registerTexture(session, target.texture.Get(), target.size);
    }
    if (desktop && !desktopCopy) desktopCopy = surfaces[2].texture;

    std::uint64_t bytes = 0;
    unsigned idrFrames = 0;
    unsigned frames = 0;
    const auto start = Clock::now();
    const auto deadline = start + std::chrono::seconds(5);
    if (streaming) {
        if (software) std::cerr << "Video encoder: Windows Media Foundation\n";
        wroteHeader = true;
        beginStream(size, commands != nullptr, pipeModes, idlePacing, independent, resize);
    }
    const auto timer = std::unique_ptr<std::remove_pointer_t<HANDLE>, decltype(&CloseHandle)>(
        modes ? CreateWaitableTimerExW(nullptr, nullptr, CREATE_WAITABLE_TIMER_HIGH_RESOLUTION,
                                             TIMER_MODIFY_STATE | SYNCHRONIZE) : nullptr, &CloseHandle);
    bool haveDesktop = false;
    bool automatic = true;
    bool stable = false;
    bool skipped = false;
    auto nextFrame = start;
    auto lastIdr = start;
    auto lastIdle = start;
    auto lastChange = start;
    auto lastEncoded = start;
    std::chrono::nanoseconds lastInterval{};
    FrameClock mediaClock;
    StreamQuality requested;
    unsigned ratePrefix = 0;
    auto attempted = requested;
    auto applied = requested;
    bool forceIdr = streaming;
    while (streaming || (frames < frameCount && (!desktop || Clock::now() < deadline))) {
        bool resized = false;
        bool wake = false;
        if (streaming) {
            waitUntil(nextFrame, timer.get());
            readCommands(commands, pipeModes, independent, resize, requested, forceIdr, automatic, stable, ratePrefix, wake);
            if (requested != attempted) {
                const bool newRateTarget = requested.rate != attempted.rate || requested.resolution != attempted.resolution;
                attempted = requested;
                const auto quality = effectiveQuality(pipeModes, requested);
                const auto target = surfaces[requested.resolution].size;
                const bool changeSize = requested.resolution != applied.resolution;
                bool accepted = false;
                if (requested != applied) {
                    if (!changeSize && requested.fps == applied.fps &&
                        quality.bitrate == effectiveQuality(pipeModes, applied).bitrate) {
                        // A changing network ceiling above the selected tier costs no encoder restart.
                        accepted = true;
                    } else if (!software) {
                        accepted = reconfigure(session, quality, target);
                    } else if (!changeSize && fallback->changeRate(quality.bitrate, quality.fps)) {
                        accepted = true;
                    } else if (changeSize || newRateTarget) {
                        // Some MFTs only accept bitrate at setup. Keep the live instance until the replacement emits an IDR.
                        try {
                            auto candidate = std::make_unique<SoftwareH264>(device.Get(), target.width, target.height,
                                                                      quality.bitrate, quality.fps, mfLevel, mfCadence, mfBackend);
                            candidate->verifyOutput(device.Get(), context.Get());
                            fallback = std::move(candidate);
                            forceIdr = true;
                            accepted = true;
                        } catch (const std::exception& e) {
                            std::cerr << "Media Foundation kept previous encoder: " << e.what() << '\n';
                        }
                    }
                }
                if (accepted) {
                    resized = changeSize;
                    // The next picture acknowledges a rate-only edit even if
                    // the desktop remains still and cadence stays automatic.
                    wake |= requested.rate != applied.rate || requested.fps != applied.fps;
                    applied = requested;
                    forceIdr |= resized;
                } else if (software && independent && !changeSize) {
                    // A single-session driver can still follow the selected cadence at its previous bitrate.
                    fallback->setCadence(quality.fps);
                    applied.fps = requested.fps;
                }
            }
        }
        auto& surface = surfaces[applied.resolution];
        const auto frameInterval = std::chrono::nanoseconds(1'000'000'000 / qualities[applied.fps].fps);
        if (streaming) {
            nextFrame = std::max(nextFrame + frameInterval, Clock::now());
        }
        // Compare only within this Windows system. A capture that started
        // before the click cannot establish a post-input video boundary.
        LARGE_INTEGER captureStart{};
        if (captureClock) QueryPerformanceCounter(&captureStart);
        bool updated = true;
        if (gdi) {
            const auto& source = display->description;
            if (!cpuFrame || resized) cpuFrame.emplace(surface.size.width, surface.size.height, source.DesktopCoordinates);
            if (!cpuFrame->read(source.Monitor, source.DeviceName, source.DesktopCoordinates, videoCursor, updated))
                throw CaptureUnavailable("Interactive desktop temporarily unavailable");
        } else if (desktop) {
            updated = copyDesktopFrame(duplication.Get(), context.Get(), desktopCopy.Get(),
                                       captureSize, streaming ? 0 : 100, device.Get(), videoCursor ? &pointer : nullptr);
            if (videoCursor && (haveDesktop || updated)) {
                updated |= pointer.system.update(device.Get(), display->description.DesktopCoordinates,
                                                 pointer.position.Visible != FALSE, pointer.shape.Get() != nullptr);
            }
            if ((updated || (resized && haveDesktop)) && surface.scaler) {
                surface.scaler->draw(context.Get(), pointer);
            }
            haveDesktop |= updated;
            if (!updated && (!streaming || !haveDesktop)) {
                if (streaming && Clock::now() >= deadline) {
                    // A driver can advertise duplication but return nothing
                    // except WAIT_TIMEOUT. Access loss has a separate exit code.
                    throw StreamFailure(desktopTimeoutExit, "No desktop frame before capture timeout");
                }
                continue;
            }
        } else if (textPattern) {
            updated = frames == 0 || resized || (motionText && frames % 10 == 0);
            if (updated) drawTextPattern(context.Get(), surface, motionText ? (frames / 10 % 2) * 3 : 0);
        } else {
            // D3D11 直接生成有变化的测试纹理。
            const auto elapsed = Clock::now() - start;
            updated = !idlePattern || elapsed < std::chrono::milliseconds(750) || elapsed >= std::chrono::seconds(5);
            if (updated || resized) {
                const std::array<float, 4> rgba{static_cast<float>(frames % 30) / 30.0f, 0.25f, 0.65f, 1.0f};
                context->ClearRenderTargetView(surface.view.Get(), rgba.data());
            }
        }
        const auto now = Clock::now();
        if (updated) lastChange = now;
        const bool idle = idlePacing && automatic && now - lastChange >= idleAfter;
        if (idle) lastIdle = now;
        // Re-sending an identical large IDR can monopolize a narrow uplink.
        // Only extend the timer with continuous confirmed decode progress.
        // Leave the first input after a quiet spell free of an overdue IDR.
        const bool quiet = idle || (lastIdle > start && now - lastIdle < std::chrono::seconds(1));
        const auto refresh = std::chrono::seconds(!stable ? 2 : quiet ? 18 : 6);
        if (streaming && now - lastIdr >= refresh) {
            forceIdr = true;
        }
        if (idle && !forceIdr && !wake &&
            now - lastEncoded < std::chrono::milliseconds(250)) {
            skipped = true;
            continue;
        }
        std::optional<std::uint32_t> idleGapMicros;
        if (idlePacing || independent) {
            idleGapMicros = 0;
            if (frames) {
                const auto late = std::chrono::duration_cast<std::chrono::nanoseconds>(now - lastEncoded) - lastInterval;
                idleGapMicros = mediaClock.advance(late, frameInterval, nextFrame - now, skipped, independent);
            }
        }
        skipped = false;
        lastEncoded = now;
        lastInterval = frameInterval;
        const auto fpsTier = commands ? std::optional{applied.fps} : std::nullopt;
        const auto rateTier = independent ? std::optional{applied.rate} : std::nullopt;
        std::optional<std::uint64_t> captureTick;
        if (captureClock) captureTick = updated ? static_cast<std::uint64_t>(captureStart.QuadPart) : 0;
        PacketResult packet;
        if (software) {
            SoftwareH264Packet frame;
            try {
                frame = gdi ? fallback->encodeBgra(cpuFrame->data(), cpuFrame->pitch(), forceIdr, updated || resized)
                            : fallback->encode(context.Get(), surface.texture.Get(), forceIdr, updated || resized);
            } catch (const std::runtime_error& error) {
                if (!mfBackend) throw;
                throw StreamFailure(mfHardwareFailureExit, error.what());
            }
            const auto length = static_cast<std::uint32_t>(frame.bytes.size());
            writeAccessUnit(frame.bytes.data(), length, fpsTier, idleGapMicros, rateTier,
                            resize ? std::optional{applied.resolution} : std::nullopt, surface.size,
                            mfBackend ? mfHardwareFailureExit : 1, captureTick);
            packet = {length, frame.idr};
        } else {
            context->Flush();
            packet = encode(session, frames, surface.size, applied.resolution, streaming,
                            fpsTier, forceIdr, idleGapMicros, rateTier,
                            resize ? std::optional{applied.resolution} : std::nullopt, captureTick);
        }
        if (packet.idr) {
            lastIdr = Clock::now();
        }
        forceIdr = false;
        bytes += packet.bytes;
        idrFrames += packet.idr ? 1u : 0u;
        ++frames;
    }
    if (frames == 0 || idrFrames == 0) {
        throw std::runtime_error("NVENC produced no independent picture");
    }
    NV_ENC_PIC_PARAMS end{};
    end.version = NV_ENC_PIC_PARAMS_VER;
    end.encodePicFlags = NV_ENC_PIC_FLAG_EOS;
    checkNv(session.api.nvEncEncodePicture(session.encoder, &end), "finish encoding");
    const double seconds = std::chrono::duration<double>(Clock::now() - start).count();
    std::cout << "backend=nvenc codec=h264 input=" << (desktop ? "dxgi" : "d3d11")
              << " frames=" << frames << " resolution=" << size.width << 'x' << size.height
              << " idr_frames=" << idrFrames << " bytes=" << bytes << " elapsed_s=" << seconds << '\n';
}
}  // namespace

int main(int argc, char* argv[]) {
    const auto dpiSymbol = GetProcAddress(GetModuleHandleW(L"user32.dll"), "SetProcessDpiAwarenessContext");
    using SetDpiContext = BOOL (WINAPI*)(DPI_AWARENESS_CONTEXT);
    if (!dpiSymbol || !std::bit_cast<SetDpiContext>(dpiSymbol)(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2)) {
        SetProcessDPIAware();
    }
    Mode mode = Mode::patternProbe;
    std::string_view display;
    bool list = false;
    bool preparing = false;
    bool valid = argc <= 3;
    if (argc >= 2 && valid) {
        const std::string_view argument = argv[1];
        if (argc == 2 && argument == "--desktop") {
            mode = Mode::desktopProbe;
        } else if (argument == "--stream") {
            mode = Mode::desktopStream;
            if (argc == 3) display = argv[2];
        } else if (argument == "--prepare-stream" && argc == 3 && std::string_view(argv[2]).starts_with("DISPLAY")) {
            mode = Mode::desktopStream;
            display = argv[2];
            preparing = true;
        } else if (argc == 2 && argument == "--stream-test-pattern") {
            mode = Mode::patternStream;
        } else if (argc == 2 && argument == "--stream-test-idle") {
            mode = Mode::idlePatternStream;
        } else if (argc == 2 && argument == "--stream-test-text") {
            mode = Mode::textPatternStream;
        } else if (argument == "--stream-test-motion-text" &&
                   (argc == 2 || (argc == 3 && std::string_view(argv[2]) == "--prepare"))) {
            mode = Mode::motionTextStream;
            preparing = argc == 3;
        } else if (argc == 2 && argument == "--list-displays") {
            list = true;
        } else {
            valid = false;
        }
    }
    if (!valid) {
        std::cerr << "Usage: remote-nvenc-probe [--desktop|--stream [DISPLAYn]|--stream-test-pattern|--stream-test-idle"
                     "|--stream-test-text|--stream-test-motion-text|--list-displays]\n";
        return 2;
    }
    try {
        if (list) {
            listDisplays();
        } else {
            bool wroteHeader = false;
            const bool software = (mode == Mode::desktopStream || mode == Mode::patternStream ||
                mode == Mode::idlePatternStream) && (enabled(L"REMOTE_VIDEO_SOFTWARE") || enabled(L"REMOTE_VIDEO_MF") ||
                    (mode == Mode::desktopStream && enabled(L"REMOTE_VIDEO_GDI")));
            try {
                runProbe(mode, display, software, wroteHeader, preparing);
            } catch (const CaptureUnavailable&) {
                throw;
            } catch (const std::exception& error) {
                if (mode != Mode::desktopStream || software || wroteHeader) throw;
                std::cerr << "NVENC unavailable, trying Media Foundation H.264: " << error.what() << '\n';
                runProbe(mode, display, true, wroteHeader, preparing);
            }
        }
    } catch (const CaptureUnavailable& error) {
        std::cerr << error.what() << '\n';
        return captureUnavailableExit;
    } catch (const StreamFailure& error) {
        std::cerr << error.what() << '\n';
        return mode == Mode::desktopStream ? error.code : 1;
    } catch (const std::exception& error) {
        std::cerr << error.what() << '\n';
        return 1;
    }
    return 0;
}
