#pragma once

#include <d3d11.h>
#include <mftransform.h>
#include <strmif.h>
#include <mfidl.h>
#include <wrl/client.h>

#include <cstdint>
#include <vector>
#include <memory>

struct SoftwareH264Packet {
    std::vector<std::uint8_t> bytes;
    bool idr;
};

// Media Foundation supports both the Windows software encoder and registered hardware encoders.
class SoftwareH264 {
public:
    static std::vector<CLSID> hardwareEncoders();
    SoftwareH264(ID3D11Device* device, UINT width, UINT height, unsigned bitrate, unsigned fps, unsigned maxLevel, unsigned mediaFps = 30, const CLSID* hardware = nullptr);
    ~SoftwareH264();
    void verifyOutput(ID3D11Device* device, ID3D11DeviceContext* context);
    bool changeRate(unsigned bitrate, unsigned fps);
    void setCadence(unsigned fps) { fps_ = fps; }
    SoftwareH264Packet encode(ID3D11DeviceContext* context, ID3D11Texture2D* texture, bool forceIdr, bool changed);
    SoftwareH264Packet encodeBgra(const BYTE* pixels, UINT pitch, bool forceIdr, bool changed);

private:
    void loadBgra(const BYTE* pixels, UINT pitch);
    SoftwareH264Packet submit(bool forceIdr);
    struct Runtime {
        Runtime();
        ~Runtime();
        Runtime(const Runtime&) = delete;
        Runtime& operator=(const Runtime&) = delete;
    private:
        HMODULE library_ = nullptr;
    };

    void waitEvent(MediaEventType type);
    struct GpuInput;
    Runtime runtime_;
    struct HardwareLifetime {
        Microsoft::WRL::ComPtr<IMFShutdown> shutdown;
        ~HardwareLifetime() { if (shutdown) shutdown->Shutdown(); }
    };
    std::unique_ptr<GpuInput> gpu_;
    unsigned inputRequests_ = 0;
    Microsoft::WRL::ComPtr<IMFMediaEventGenerator> events_;
    Microsoft::WRL::ComPtr<IMFTransform> transform_;
    Microsoft::WRL::ComPtr<ICodecAPI> options_;
    Microsoft::WRL::ComPtr<ID3D11Texture2D> staging_;
    Microsoft::WRL::ComPtr<IMFMediaBuffer> lastPixels_;
    MFT_OUTPUT_STREAM_INFO output_{};
    HardwareLifetime lifetime_;
    UINT width_;
    UINT height_;
    unsigned bitrate_;
    unsigned fps_;
    unsigned maxLevel_;
    LONGLONG timestamp_ = 0;
};
