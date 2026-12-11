#pragma once
#include "desktop_pointer.h"

#include <d3d11.h>
#include <d3dcompiler.h>
#include <wrl/client.h>

#include <stdexcept>
#include <string>
#include <string_view>

// 双线性采样发生在同一 D3D11 设备，供无 CPU 回读的 720p 编码路径复用。
class DesktopScaler {
public:
    DesktopScaler(ID3D11Device* device, ID3D11Texture2D* source, ID3D11Texture2D* target, unsigned rotation,
                  bool compositePointer) {
        auto vertexCode = compile("vertexMain", "vs_4_0", rotation);
        auto pixelCode = compile("pixelMain", "ps_4_0", rotation, compositePointer);
        if (compositePointer) {
            D3D11_BUFFER_DESC desc{};
            desc.ByteWidth = 16;
            desc.BindFlags = D3D11_BIND_CONSTANT_BUFFER;
            require(device->CreateBuffer(&desc, nullptr, &pointerConstants_), "create pointer constants");
        }
        require(device->CreateVertexShader(vertexCode->GetBufferPointer(), vertexCode->GetBufferSize(),
                                           nullptr, &vertex_), "create vertex shader");
        require(device->CreatePixelShader(pixelCode->GetBufferPointer(), pixelCode->GetBufferSize(),
                                          nullptr, &pixel_), "create pixel shader");
        require(device->CreateShaderResourceView(source, nullptr, &source_), "create source view");
        require(device->CreateRenderTargetView(target, nullptr, &target_), "create target view");
        D3D11_SAMPLER_DESC sampler{};
        sampler.Filter = D3D11_FILTER_MIN_MAG_MIP_LINEAR;
        sampler.AddressU = D3D11_TEXTURE_ADDRESS_CLAMP;
        sampler.AddressV = D3D11_TEXTURE_ADDRESS_CLAMP;
        sampler.AddressW = D3D11_TEXTURE_ADDRESS_CLAMP;
        sampler.ComparisonFunc = D3D11_COMPARISON_NEVER;
        sampler.MaxLOD = D3D11_FLOAT32_MAX;
        require(device->CreateSamplerState(&sampler, &sampler_), "create sampler");
        D3D11_TEXTURE2D_DESC desc{};
        target->GetDesc(&desc);
        viewport_ = {0, 0, static_cast<float>(desc.Width), static_cast<float>(desc.Height), 0, 1};
    }

    void draw(ID3D11DeviceContext* context, const DesktopPointer& pointer) const {
        auto* target = target_.Get();
        auto* source = source_.Get();
        auto* sampler = sampler_.Get();
        context->IASetPrimitiveTopology(D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
        context->RSSetViewports(1, &viewport_);
        context->OMSetRenderTargets(1, &target, nullptr);
        context->VSSetShader(vertex_.Get(), nullptr, 0);
        context->PSSetShader(pixel_.Get(), nullptr, 0);
        context->PSSetShaderResources(0, 1, &source);
        context->PSSetSamplers(0, 1, &sampler);
        if (pointerConstants_) {
            const bool system = pointer.system.visible;
            const auto position = system ? pointer.system.position : pointer.position.Position;
            const auto& shape = system ? pointer.system.shape : pointer.shape;
            const bool visible = system || pointer.position.Visible;
            const bool masked = system ? pointer.system.masked : pointer.masked;
            const int coordinates[4]{position.x, position.y, visible && shape ? (masked ? 2 : 1) : 0, 0};
            context->UpdateSubresource(pointerConstants_.Get(), 0, nullptr, coordinates, 0, 0);
            context->PSSetConstantBuffers(0, 1, pointerConstants_.GetAddressOf());
            context->PSSetShaderResources(1, 1, shape.GetAddressOf());
        }
        context->Draw(3, 0);
        source = nullptr;
        if (pointerConstants_) context->PSSetShaderResources(1, 1, &source);
        context->PSSetShaderResources(0, 1, &source);
        context->OMSetRenderTargets(0, nullptr, nullptr);
    }

private:
    using Blob = Microsoft::WRL::ComPtr<ID3DBlob>;

    static void require(HRESULT result, const char* operation) {
        if (FAILED(result)) {
            throw std::runtime_error(std::string(operation) + " HRESULT=" +
                                     std::to_string(static_cast<unsigned long>(result)));
        }
    }

    static Blob compile(const char* entry, const char* profile, unsigned rotation, bool compositePointer = false) {
        constexpr std::string_view shader = R"(
Texture2D inputTexture : register(t0);
Texture2D pointerTexture : register(t1);
cbuffer Pointer : register(b0) { int2 pointerOrigin; int pointerMode; int unused; };
SamplerState filterSampler : register(s0);
struct Vertex {
    float4 position : SV_Position;
    float2 uv : TEXCOORD0;
};
Vertex vertexMain(uint index : SV_VertexID) {
    Vertex result;
    result.uv = float2((index << 1) & 2, index & 2);
    result.position = float4(result.uv * float2(2, -2) + float2(-1, 1), 0, 1);
    return result;
}
float4 pixelMain(Vertex vertex) : SV_Target {
    float2 uv = vertex.uv;
#if ROTATION == 1
    uv = float2(uv.y, 1 - uv.x);
#elif ROTATION == 2
    uv = 1 - uv;
#elif ROTATION == 3
    uv = float2(1 - uv.y, uv.x);
#endif
    float4 desktop = inputTexture.Sample(filterSampler, uv);
#if COMPOSITE_POINTER
    if (pointerMode != 0) {
        uint w, h, pw, ph;
        inputTexture.GetDimensions(w, h);
        pointerTexture.GetDimensions(pw, ph);
#if ROTATION == 1 || ROTATION == 3
        int2 displaySize = int2(h, w);
#else
        int2 displaySize = int2(w, h);
#endif
        int2 p = int2(vertex.uv * displaySize) - pointerOrigin;
        if (all(p >= 0) && all(p < int2(pw, ph))) {
            float4 pointer = pointerTexture.Load(int3(p, 0));
            if (pointerMode == 1) desktop.rgb = lerp(desktop.rgb, pointer.rgb, pointer.a);
            else if (pointer.a == 0) desktop.rgb = pointer.rgb;
            else desktop.rgb = (uint3(round(desktop.rgb * 255)) ^ uint3(round(pointer.rgb * 255))) / 255.0;
        }
    }
#endif
    return desktop;
}
)";
        Blob code;
        Blob errors;
        const auto rotationText = std::to_string(rotation);
        const D3D_SHADER_MACRO defines[]{{"ROTATION", rotationText.c_str()},
            {"COMPOSITE_POINTER", compositePointer ? "1" : "0"}, {nullptr, nullptr}};
        const auto result = D3DCompile(shader.data(), shader.size(), nullptr, defines, nullptr,
                                       entry, profile, D3DCOMPILE_ENABLE_STRICTNESS, 0,
                                       &code, &errors);
        if (FAILED(result) && errors) {
            throw std::runtime_error(static_cast<const char*>(errors->GetBufferPointer()));
        }
        require(result, "compile scaler shader");
        return code;
    }

    Microsoft::WRL::ComPtr<ID3D11VertexShader> vertex_;
    Microsoft::WRL::ComPtr<ID3D11PixelShader> pixel_;
    Microsoft::WRL::ComPtr<ID3D11ShaderResourceView> source_;
    Microsoft::WRL::ComPtr<ID3D11RenderTargetView> target_;
    Microsoft::WRL::ComPtr<ID3D11SamplerState> sampler_;
    D3D11_VIEWPORT viewport_{};
    Microsoft::WRL::ComPtr<ID3D11Buffer> pointerConstants_;
};
