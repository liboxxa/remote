#pragma once

#include <d3d11.h>
#include <mftransform.h>
#include <strmif.h>
#include <wrl/client.h>

#include <cstdint>
#include <vector>

struct SoftwareH264Packet {
    std::vector<std::uint8_t> bytes;
    bool idr;
};

// Windows 自带的同步 H.264 MFT。Media Foundation 只在选择此后端时加载。
class SoftwareH264 {
public:
    SoftwareH264(ID3D11Device* device, UINT width, UINT height, unsigned bitrate, unsigned fps, unsigned maxLevel);
    void verifyOutput(ID3D11Device* device, ID3D11DeviceContext* context);
    bool changeRate(unsigned bitrate, unsigned fps);
    SoftwareH264Packet encode(ID3D11DeviceContext* context, ID3D11Texture2D* texture, bool forceIdr, bool changed);

private:
    struct Runtime {
        Runtime();
        ~Runtime();
        Runtime(const Runtime&) = delete;
        Runtime& operator=(const Runtime&) = delete;
    private:
        HMODULE library_ = nullptr;
    };

    Runtime runtime_;
    Microsoft::WRL::ComPtr<IMFTransform> transform_;
    Microsoft::WRL::ComPtr<ICodecAPI> options_;
    Microsoft::WRL::ComPtr<ID3D11Texture2D> staging_;
    Microsoft::WRL::ComPtr<IMFMediaBuffer> lastPixels_;
    MFT_OUTPUT_STREAM_INFO output_{};
    UINT width_;
    UINT height_;
    unsigned bitrate_;
    unsigned fps_;
    unsigned maxLevel_;
    LONGLONG timestamp_ = 0;
};
