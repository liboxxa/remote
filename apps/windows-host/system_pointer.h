#pragma once

#include <windows.h>
#include <d3d11.h>
#include <wrl/client.h>
#include <algorithm>
#include <chrono>
#include <cstdint>
#include <memory>
#include <type_traits>
#include <vector>

// Some mouse-less desktops keep a real pointer position but omit its image from Desktop Duplication.
class SystemPointer {
public:
    bool update(ID3D11Device* device, const RECT& display, bool separatePointer, bool hasShape) {
        const auto now = std::chrono::steady_clock::now();
        if (now >= nextDeviceCheck_) {
            noMouse_ = !hasMouse();
            nextDeviceCheck_ = now + std::chrono::seconds(1);
        }
        CURSORINFO cursor{sizeof(CURSORINFO)};
        POINT point{};
        const bool previous = visible;
        visible = false;
        const bool missingShape = separatePointer && !hasShape;
        if ((!missingShape && (!noMouse_ || separatePointer)) || !GetCursorInfo(&cursor) || !GetPhysicalCursorPos(&point) ||
            !PtInRect(&display, point)) return previous;
        // A visible Windows cursor can already be part of the duplicated desktop pixels.
        if (!missingShape && (cursor.flags & CURSOR_SHOWING) && cursor.hCursor && !(cursor.flags & CURSOR_SUPPRESSED)) return previous;
        const auto handle = cursor.hCursor ? cursor.hCursor : LoadCursorW(nullptr, MAKEINTRESOURCEW(32512));
        const bool changedShape = handle != handle_ || !shape;
        if (changedShape && (!handle || !load(device, handle))) return previous;
        const POINT origin{point.x - display.left - hotspot_.x, point.y - display.top - hotspot_.y};
        const bool moved = origin.x != position.x || origin.y != position.y;
        position = origin;
        visible = true;
        return !previous || moved || changedShape;
    }

    POINT position{};
    bool visible = false;
    bool masked = false;
    Microsoft::WRL::ComPtr<ID3D11ShaderResourceView> shape;

private:
    static bool hasMouse() {
        if (!GetSystemMetrics(SM_MOUSEPRESENT)) return false;
        UINT count = 0;
        if (GetRawInputDeviceList(nullptr, &count, sizeof(RAWINPUTDEVICELIST)) == UINT(-1) || count > 1024) return true;
        if (!count) return false;
        std::vector<RAWINPUTDEVICELIST> devices(count);
        const UINT used = GetRawInputDeviceList(devices.data(), &count, sizeof(RAWINPUTDEVICELIST));
        if (used > devices.size()) return true;
        for (UINT i = 0; i < used; ++i) if (devices[i].dwType == RIM_TYPEMOUSE) return true;
        return false;
    }

    static bool pixels(HDC dc, HBITMAP bitmap, UINT width, UINT height, std::vector<uint32_t>& data) {
        BITMAPINFO info{};
        info.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
        info.bmiHeader.biWidth = static_cast<LONG>(width);
        info.bmiHeader.biHeight = -static_cast<LONG>(height);
        info.bmiHeader.biPlanes = 1;
        info.bmiHeader.biBitCount = 32;
        data.resize(size_t(width) * height);
        return GetDIBits(dc, bitmap, 0, height, data.data(), &info, DIB_RGB_COLORS) == static_cast<int>(height);
    }

    bool load(ID3D11Device* device, HCURSOR cursor) {
        ICONINFO icon{};
        if (!GetIconInfo(cursor, &icon)) return false;
        const std::unique_ptr<void, decltype(&DeleteObject)> mask(icon.hbmMask, DeleteObject), color(icon.hbmColor, DeleteObject);
        BITMAP bitmap{};
        if (!GetObjectW(icon.hbmMask, sizeof(bitmap), &bitmap) || bitmap.bmWidth <= 0 || bitmap.bmWidth > 1024 ||
            bitmap.bmHeight <= 0 || bitmap.bmHeight > (color ? 1024 : 2048)) return false;
        const UINT w = bitmap.bmWidth, h = color ? bitmap.bmHeight : bitmap.bmHeight / 2;
        if (!h || (!color && bitmap.bmHeight % 2)) return false;
        const std::unique_ptr<std::remove_pointer_t<HDC>, decltype(&DeleteDC)> dc(CreateCompatibleDC(nullptr), DeleteDC);
        std::vector<uint32_t> masks, rgba;
        if (!dc || !pixels(dc.get(), icon.hbmMask, w, bitmap.bmHeight, masks)) return false;
        if (color && !pixels(dc.get(), icon.hbmColor, w, h, rgba)) return false;
        const bool hasAlpha = std::any_of(rgba.begin(), rgba.end(), [](uint32_t pixel) { return pixel >> 24; });
        if (!hasAlpha) {
            rgba.resize(size_t(w) * h);
            for (size_t i = 0; i < rgba.size(); ++i) {
                const auto xorValue = color ? rgba[i] : masks[i + rgba.size()];
                rgba[i] = ((masks[i] & 255) ? 0xff000000u : 0u) | (xorValue & 0x00ffffffu);
            }
        }
        D3D11_TEXTURE2D_DESC desc{};
        desc.Width = w;
        desc.Height = h;
        desc.MipLevels = desc.ArraySize = desc.SampleDesc.Count = 1;
        desc.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
        desc.Usage = D3D11_USAGE_IMMUTABLE;
        desc.BindFlags = D3D11_BIND_SHADER_RESOURCE;
        D3D11_SUBRESOURCE_DATA data{rgba.data(), w * 4, 0};
        Microsoft::WRL::ComPtr<ID3D11Texture2D> texture;
        Microsoft::WRL::ComPtr<ID3D11ShaderResourceView> view;
        if (FAILED(device->CreateTexture2D(&desc, &data, &texture)) ||
            FAILED(device->CreateShaderResourceView(texture.Get(), nullptr, &view))) return false;
        shape = std::move(view);
        masked = !hasAlpha;
        handle_ = cursor;
        hotspot_ = {static_cast<LONG>(icon.xHotspot), static_cast<LONG>(icon.yHotspot)};
        return true;
    }

    HCURSOR handle_ = nullptr;
    POINT hotspot_{};
    bool noMouse_ = false;
    std::chrono::steady_clock::time_point nextDeviceCheck_{};
};
