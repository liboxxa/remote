// Test-only capture entry point. None of the fault injection ships in the encoder.
#define main encoderMain
#include "../../apps/windows-host/nvenc_probe.cpp"
#undef main

// A successful software 4K120 probe must not hide a usable 4K60 device.
static_assert([] {
    constexpr std::array choices{
        MediaMode{true, ultraHDMode | ultraHD60Mode | ultraHD120Mode, ultraHDSize, 60, 120},
        MediaMode{false, ultraHDMode, ultraHDSize, 51, 30},
        MediaMode{true, ultraHDMode | ultraHD60Mode, ultraHDSize, 52, 60},
    };
    int selected = 0;
    auto probe = [&](const MediaMode& mode, const int* hardware) {
        if (hardware && *hardware < static_cast<int>(mode.fps)) return false;
        selected = mode.offered ? (hardware ? *hardware : -static_cast<int>(mode.fps)) : 0;
        return true;
    };
    return selectMediaMode(choices, std::array{30, 60}, probe) && selected == 60 &&
           selectMediaMode(choices, std::array{30}, probe) && selected == -120;
}());

// Compare the packed SSE2 path with exact per-channel pixel areas, including
// odd row tails, text-width stripes, solid colors and the 2:1 fast path.
int verifyCpuScaler() {
    unsigned largest = 0;
    for (const auto& [w, h, width, height] : std::array{
            std::array{10u, 6u, 5u, 3u}, std::array{127u, 93u, 62u, 46u},
            std::array{160u, 100u, 108u, 68u}, std::array{70u, 70u, 70u, 34u},
            std::array{33u, 27u, 11u, 9u}, std::array{47u, 48u, 6u, 6u}}) {
        BgraDownscale scaler(w, h, width, height);
        std::vector<std::uint32_t> input(w * h, 0xff806040u);
        const auto* plain = scaler.scale(input.data());
        if (!std::all_of(plain, plain + width * height, [](auto value) { return value == 0xff806040u; })) return 1;
        for (unsigned j = 0; j < input.size(); ++j)
            input[j] = (j * 0x9e3779b9u & 0xffff00ffu) | ((j % w) % 2 ? 0xff00u : 0u);
        const auto* result = scaler.scale(input.data());
        for (unsigned y = 0; y < height; ++y) {
            for (unsigned x = 0; x < width; ++x) {
                for (unsigned shift = 0; shift < 32; shift += 8) {
                    unsigned sum = 0;
                    for (unsigned row = y * h / height; row * height < (y + 1) * h; ++row) {
                        const auto dy = std::min((row + 1) * height, (y + 1) * h) - std::max(row * height, y * h);
                        for (unsigned col = x * w / width; col * width < (x + 1) * w; ++col) {
                            const auto dx = std::min((col + 1) * width, (x + 1) * w) - std::max(col * width, x * w);
                            sum += ((input[row * w + col] >> shift) & 255) * dx * dy;
                        }
                    }
                    const auto expected = (sum + w * h / 2) / (w * h);
                    const auto actual = (result[y * width + x] >> shift) & 255;
                    largest = std::max(largest, std::max(expected, actual) - std::min(expected, actual));
                }
            }
        }
    }
    std::cout << "Maximum BGRA channel error: " << largest << "/255\n";
    return largest <= 3 ? 0 : 1;
}

class InterruptedStream : public std::streambuf {
public:
    InterruptedStream(std::streambuf* destination, int reason) : destination_(destination), reason_(reason) {}
private:
    std::streamsize xsputn(const char* data, std::streamsize size) override {
        pending_ |= size > 0;
        return destination_->sputn(data, size);
    }
    int_type overflow(int_type value) override { return destination_->sputc(traits_type::to_char_type(value)); }
    int sync() override {
        const int result = destination_->pubsync();
        // First flush is the pipe header, second is the first complete IDR.
        if (pending_ && ++flushes_ == (reason_ ? 6 : 2)) {
            if (reason_) ExitProcess(static_cast<UINT>(reason_));
            Sleep(INFINITE);
        }
        pending_ = false;
        return result;
    }
    std::streambuf* destination_;
    int reason_;
    int flushes_ = 0;
    bool pending_ = false;
};

int main(int argc, char* argv[]) {
    if (argc == 2 && std::string_view(argv[1]) == "--test-scale") return verifyCpuScaler();
    if (argc < 2 || std::string_view(argv[1]) != "--stream") return encoderMain(argc, argv);
    wchar_t marker[MAX_PATH]{};
    const auto count = GetEnvironmentVariableW(L"ROMATE_TEST_FREEZE_MARKER", marker, MAX_PATH);
    wchar_t faults[MAX_PATH]{};
    const auto length = GetEnvironmentVariableW(L"ROMATE_TEST_ENCODER_FAULTS", faults, MAX_PATH);
    int reason = 0;
    if (length && length < MAX_PATH) {
        HANDLE log = CreateFileW(faults, FILE_APPEND_DATA, FILE_SHARE_READ, nullptr, OPEN_EXISTING, 0, nullptr);
        if (log != INVALID_HANDLE_VALUE) {
            reason = enabled(L"ROMATE_VIDEO_SOFTWARE") ? 0 :
                enabled(L"ROMATE_VIDEO_MF") ? mfHardwareFailureExit : nvencFailureExit;
            const char code = reason == nvencFailureExit ? 'N' : reason == mfHardwareFailureExit ? 'M' : 'C';
            DWORD written = 0;
            WriteFile(log, &code, 1, &written, nullptr);
            CloseHandle(log);
        }
    }
    InterruptedStream stalled(std::cout.rdbuf(), reason);
    std::streambuf* previous = nullptr;
    if (reason) {
        previous = std::cout.rdbuf(&stalled);
    } else if (count && count < MAX_PATH) {
        HANDLE file = CreateFileW(marker, GENERIC_WRITE, FILE_SHARE_READ, nullptr, CREATE_NEW, 0, nullptr);
        if (file != INVALID_HANDLE_VALUE) {
            CloseHandle(file);
            previous = std::cout.rdbuf(&stalled);
        }
    }
    char pattern[] = "--stream-test-pattern";
    char* args[]{argv[0], pattern};
    const int status = enabled(L"ROMATE_TEST_4K_PATTERN") ? encoderMain(2, args) : encoderMain(argc, argv);
    if (previous) std::cout.rdbuf(previous);
    return status;
}
