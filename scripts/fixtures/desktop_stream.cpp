// Test-only capture entry point. The shipping encoder has neither fixture option.
#define main encoderMain
#include "../../apps/windows-host/nvenc_probe.cpp"
#undef main

class FirstFrameOnly : public std::streambuf {
public:
    explicit FirstFrameOnly(std::streambuf* destination) : destination_(destination) {}
private:
    std::streamsize xsputn(const char* data, std::streamsize size) override {
        pending_ |= size > 0;
        return destination_->sputn(data, size);
    }
    int_type overflow(int_type value) override { return destination_->sputc(traits_type::to_char_type(value)); }
    int sync() override {
        const int result = destination_->pubsync();
        // First flush is the pipe header, second is the first complete IDR.
        if (pending_ && ++flushes_ == 2) Sleep(INFINITE);
        pending_ = false;
        return result;
    }
    std::streambuf* destination_;
    int flushes_ = 0;
    bool pending_ = false;
};

int main(int argc, char* argv[]) {
    if (argc < 2 || std::string_view(argv[1]) != "--stream") return encoderMain(argc, argv);
    wchar_t marker[MAX_PATH]{};
    const auto count = GetEnvironmentVariableW(L"ROMATE_TEST_FREEZE_MARKER", marker, MAX_PATH);
    FirstFrameOnly stalled(std::cout.rdbuf());
    std::streambuf* previous = nullptr;
    if (count && count < MAX_PATH) {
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
