#include <windows.h>
#include <audioclient.h>
#include <mmdeviceapi.h>
#include <wrl/client.h>
#include <opus.h>

#include <algorithm>
#include <array>
#include <chrono>
#include <cstdio>
#include <fcntl.h>
#include <io.h>
#include <memory>
#include <thread>

namespace {
using Microsoft::WRL::ComPtr;
using namespace std::chrono_literals;
using Clock = std::chrono::steady_clock;

constexpr int sampleRate = 48'000;
constexpr int channels = 2;
constexpr int frameSamples = sampleRate / 50;
constexpr auto interval = 20ms;
constexpr size_t frameSize = frameSamples * channels;

void check(HRESULT status) {
    if (FAILED(status)) throw status;
}

struct Apartment {
    Apartment() { check(CoInitializeEx(nullptr, COINIT_MULTITHREADED)); }
    ~Apartment() { CoUninitialize(); }
};

class Loopback {
public:
    Loopback() {
        ComPtr<IMMDeviceEnumerator> enumerator;
        check(CoCreateInstance(__uuidof(MMDeviceEnumerator), nullptr, CLSCTX_ALL, IID_PPV_ARGS(&enumerator)));
        ComPtr<IMMDevice> endpoint;
        check(enumerator->GetDefaultAudioEndpoint(eRender, eConsole, &endpoint));
        check(endpoint->Activate(__uuidof(IAudioClient), CLSCTX_ALL, nullptr,
                                 reinterpret_cast<void**>(client_.GetAddressOf())));

        WAVEFORMATEX format{};
        format.wFormatTag = WAVE_FORMAT_IEEE_FLOAT;
        format.nChannels = channels;
        format.nSamplesPerSec = sampleRate;
        format.wBitsPerSample = sizeof(float) * 8;
        format.nBlockAlign = channels * sizeof(float);
        format.nAvgBytesPerSec = sampleRate * format.nBlockAlign;
        const DWORD flags = AUDCLNT_STREAMFLAGS_LOOPBACK | AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM |
                            AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY | AUDCLNT_STREAMFLAGS_NOPERSIST;
        check(client_->Initialize(AUDCLNT_SHAREMODE_SHARED, flags, 600'000, 0, &format, nullptr));
        check(client_->GetService(IID_PPV_ARGS(&capture_)));
        check(client_->Start());
    }

    ~Loopback() { client_->Stop(); }

    void drain() {
        UINT32 frames = 0;
        check(capture_->GetNextPacketSize(&frames));
        while (frames != 0) {
            BYTE* data = nullptr;
            DWORD flags = 0;
            check(capture_->GetBuffer(&data, &frames, &flags, nullptr, nullptr));
            auto count = static_cast<size_t>(frames) * channels;
            if (flags & AUDCLNT_BUFFERFLAGS_DATA_DISCONTINUITY) discard(queued_);
            size_t keep = std::min(count, samples_.size());
            if (queued_ + keep > samples_.size()) discard(queued_ + keep - samples_.size());
            const bool silent = (flags & AUDCLNT_BUFFERFLAGS_SILENT) != 0;
            const auto pcm = reinterpret_cast<const float*>(data);
            for (size_t i = 0; i < keep; ++i) {
                samples_[(head_ + queued_ + i) % samples_.size()] = silent ? 0.0f : pcm[count - keep + i];
            }
            queued_ += keep;
            check(capture_->ReleaseBuffer(frames));
            check(capture_->GetNextPacketSize(&frames));
        }
    }

    void read(std::array<float, frameSize>& frame) {
        frame.fill(0.0f);
        const auto available = std::min(queued_, frame.size());
        for (size_t i = 0; i < available; ++i) {
            frame[i] = samples_[(head_ + i) % samples_.size()];
        }
        discard(available);
    }

private:
    ComPtr<IAudioClient> client_;
    ComPtr<IAudioCaptureClient> capture_;
    void discard(size_t count) {
        head_ = (head_ + count) % samples_.size();
        queued_ -= count;
    }
    std::array<float, frameSize * 3> samples_{};
    size_t head_ = 0;
    size_t queued_ = 0;
};

int stream() {
    Apartment apartment;
    Loopback loopback;
    int result = OPUS_OK;
    std::unique_ptr<OpusEncoder, decltype(&opus_encoder_destroy)> encoder(
        opus_encoder_create(sampleRate, channels, OPUS_APPLICATION_AUDIO, &result), opus_encoder_destroy);
    if (!encoder || opus_encoder_ctl(encoder.get(), OPUS_SET_BITRATE(96'000)) != OPUS_OK) return 1;
    if (_setmode(_fileno(stdout), _O_BINARY) == -1 || std::fwrite("RMO1", 1, 4, stdout) != 4) return 1;

    std::array<float, frameSize> frame{};
    std::array<unsigned char, 1275> packet{};
    auto deadline = Clock::now() + interval;
    for (;;) {
        std::this_thread::sleep_until(deadline);
        loopback.drain();
        loopback.read(frame);
        const int bytes = opus_encode_float(encoder.get(), frame.data(), frameSamples, packet.data(),
                                            static_cast<opus_int32>(packet.size()));
        if (bytes < 1) return 1;
        const auto unsignedBytes = static_cast<unsigned>(bytes);
        const unsigned char length[] = {static_cast<unsigned char>(unsignedBytes & 0xffu),
                                        static_cast<unsigned char>(unsignedBytes >> 8)};
        if (std::fwrite(length, 1, sizeof(length), stdout) != sizeof(length) ||
            std::fwrite(packet.data(), 1, unsignedBytes, stdout) != unsignedBytes || std::fflush(stdout) != 0) return 0;
        deadline = std::max(deadline + interval, Clock::now());
    }
}
}  // namespace

int main() {
    try {
        return stream();
    } catch (HRESULT status) {
        std::fprintf(stderr, "WASAPI loopback failed (0x%08lX).\n", static_cast<unsigned long>(status));
        return 1;
    }
}
