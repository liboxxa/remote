#pragma once

#include <d3d11.h>
#include <d3dcompiler.h>
#include <wrl/client.h>

#include <stdexcept>
#include <string>
#include <string_view>

// 双线性采样发生在同一 D3D11 设备，供无 CPU 回读的 720p 编码路径复用。
class DesktopScaler {
public:
    DesktopScaler(ID3D11Device* device, ID3D11Texture2D* source, ID3D11Texture2D* target, unsigned rotation) {
        auto vertexCode = compile("vertexMain", "vs_4_0", rotation);
        auto pixelCode = compile("pixelMain", "ps_4_0", rotation);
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

    void draw(ID3D11DeviceContext* context) const {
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
        context->Draw(3, 0);
        source = nullptr;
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

    static Blob compile(const char* entry, const char* profile, unsigned rotation) {
        constexpr std::string_view shader = R"(
Texture2D inputTexture : register(t0);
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
    return inputTexture.Sample(filterSampler, uv);
}
)";
        Blob code;
        Blob errors;
        const auto rotationText = std::to_string(rotation);
        const D3D_SHADER_MACRO defines[]{{"ROTATION", rotationText.c_str()}, {nullptr, nullptr}};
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
};
