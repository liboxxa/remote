#pragma once

#include <d3d11.h>
#include <dxgi1_2.h>
#include <wrl/client.h>
#include <cstdint>
#include <vector>
#include "system_pointer.h"

// DXGI reports the top-left of a separate hardware pointer in display coordinates.
class DesktopPointer {
public:
    void update(ID3D11Device* device, IDXGIOutputDuplication* duplication, const DXGI_OUTDUPL_FRAME_INFO& frame) {
        if (frame.LastMouseUpdateTime.QuadPart) position = frame.PointerPosition;
        if (!frame.PointerShapeBufferSize) return;
        shape.Reset();
        if (frame.PointerShapeBufferSize > 4 * 1024 * 1024) return;
        std::vector<BYTE> bytes(frame.PointerShapeBufferSize);
        DXGI_OUTDUPL_POINTER_SHAPE_INFO info{};
        UINT used = 0;
        if (FAILED(duplication->GetFramePointerShape(static_cast<UINT>(bytes.size()), bytes.data(), &used, &info))) return;
        const bool mono = info.Type == DXGI_OUTDUPL_POINTER_SHAPE_TYPE_MONOCHROME;
        const bool color = info.Type == DXGI_OUTDUPL_POINTER_SHAPE_TYPE_COLOR;
        if (!mono && !color && info.Type != DXGI_OUTDUPL_POINTER_SHAPE_TYPE_MASKED_COLOR) return;
        const UINT height = mono ? info.Height / 2 : info.Height;
        if (!info.Width || info.Width > 1024 || !height || height > 1024 || (mono && info.Height % 2) ||
            info.Pitch < (mono ? (info.Width + 7) / 8 : info.Width * 4) ||
            uint64_t(info.Pitch) * info.Height > used || used > bytes.size()) return;

        std::vector<uint32_t> expanded;
        D3D11_SUBRESOURCE_DATA data{bytes.data(), info.Pitch, 0};
        if (mono) {
            // Expand AND/XOR masks to the same per-pixel representation as masked color.
            expanded.resize(info.Width * height);
            for (UINT y = 0; y < height; ++y) {
                for (UINT x = 0; x < info.Width; ++x) {
                    const BYTE bit = static_cast<BYTE>(0x80 >> (x % 8));
                    const UINT offset = y * info.Pitch + x / 8;
                    expanded[y * info.Width + x] = (bytes[offset] & bit ? 0xff000000u : 0u) |
                        (bytes[offset + height * info.Pitch] & bit ? 0xffffffu : 0u);
                }
            }
            data = {expanded.data(), info.Width * 4, 0};
        }
        D3D11_TEXTURE2D_DESC desc{};
        desc.Width = info.Width;
        desc.Height = height;
        desc.MipLevels = desc.ArraySize = desc.SampleDesc.Count = 1;
        desc.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
        desc.Usage = D3D11_USAGE_IMMUTABLE;
        desc.BindFlags = D3D11_BIND_SHADER_RESOURCE;
        Microsoft::WRL::ComPtr<ID3D11Texture2D> texture;
        if (SUCCEEDED(device->CreateTexture2D(&desc, &data, &texture))) {
            device->CreateShaderResourceView(texture.Get(), nullptr, &shape);
        }
        masked = !color;
    }

    DXGI_OUTDUPL_POINTER_POSITION position{};
    Microsoft::WRL::ComPtr<ID3D11ShaderResourceView> shape;
    bool masked = false;
    SystemPointer system;
};
