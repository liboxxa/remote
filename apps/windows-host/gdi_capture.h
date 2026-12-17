#pragma once

#include <windows.h>
#include <algorithm>
#include <chrono>
#include <cstring>
#include <memory>
#include <stdexcept>
#include <type_traits>
#include <optional>

#include "gdi_scaler.h"
#include "system_pointer.h"

// CPU-only compatibility path for Basic Display and drivers without Desktop Duplication.
// No desktop switching: only the current user's active WinSta0\Default is eligible.
class GdiCapture {
public:
    GdiCapture(UINT width, UINT height, const RECT& bounds)
        : width_(width), height_(height), outputWidth_(width) {
        if (!dc_ || width < 2 || height < 2 || width > 1920 || height > 1080)
            throw std::runtime_error("Invalid GDI capture surface");
        const UINT w = bounds.right - bounds.left, h = bounds.bottom - bounds.top;
        // Prefer a single unscaled read. Bound the two native DIBs to 64 MiB
        // together, and retain HALFTONE for larger or memory-constrained hosts.
        if ((w != width || h != height) && w >= width && h >= height && w <= 4096 && h <= 4096 &&
            w * h <= 8 * 1024 * 1024 && w <= width * 8 && h <= height * 8 && allocate(w, h)) {
            try {
                scaler_.emplace(w, h, width, height);
                width_ = w;
                height_ = h;
            } catch (const std::bad_alloc&) {
                // Retry with the smaller pair of DIBs below.
            }
        }
        if (!scaler_ && !allocate(width, height))
            throw std::runtime_error("Cannot allocate GDI desktop buffer");
        native_ = width_ == w && height_ == h;
        if (!SetStretchBltMode(dc_.get(), native_ ? COLORONCOLOR : HALFTONE) ||
            !SetBrushOrgEx(dc_.get(), 0, 0, nullptr)) throw std::runtime_error("Cannot configure GDI capture");
    }

    ~GdiCapture() { if (previous_) SelectObject(dc_.get(), previous_); }
    GdiCapture(const GdiCapture&) = delete;
    GdiCapture& operator=(const GdiCapture&) = delete;

    const BYTE* data() const { return reinterpret_cast<const BYTE*>(output_); }
    UINT pitch() const { return outputWidth_ * 4; }

    // A missing frame is an interruption, never an invitation to share another monitor.
    bool read(HMONITOR monitor, const wchar_t* name, const RECT& bounds, bool cursor, bool& changed) {
        if (!accessible(monitor, name, bounds)) return false;
        const int w = bounds.right - bounds.left, h = bounds.bottom - bounds.top;
        auto old = SelectObject(dc_.get(), current_.bitmap.get());
        if (!old) return false;
        if (!previous_) previous_ = old;
        HDC screen = GetDC(nullptr);
        if (!screen) return false;
        const BOOL copied = native_
            ? BitBlt(dc_.get(), 0, 0, w, h, screen, bounds.left, bounds.top, SRCCOPY | CAPTUREBLT)
            : StretchBlt(dc_.get(), 0, 0, static_cast<int>(width_), static_cast<int>(height_),
                         screen, bounds.left, bounds.top, w, h, SRCCOPY | CAPTUREBLT);
        ReleaseDC(nullptr, screen);
        if (!copied) return false;
        if (cursor) drawCursor(bounds, w, h);
        if (!GdiFlush() || !accessible(monitor, name, bounds)) return false;
        const auto* source = static_cast<const std::uint32_t*>(current_.pixels);
        changed = !output_ || std::memcmp(last_.pixels, source, size_t(width_) * height_ * 4) != 0;
        if (!scaler_) output_ = source;
        else if (changed) output_ = scaler_->scale(source);
        std::swap(current_, last_);
        return true;
    }

private:
    struct Surface {
        std::unique_ptr<void, decltype(&DeleteObject)> bitmap{nullptr, DeleteObject};
        void* pixels = nullptr;
    };

    bool allocate(UINT width, UINT height) {
        BITMAPINFO info{};
        info.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
        info.bmiHeader.biWidth = static_cast<LONG>(width);
        info.bmiHeader.biHeight = -static_cast<LONG>(height);
        info.bmiHeader.biPlanes = 1;
        info.bmiHeader.biBitCount = 32;
        for (auto* item : {&current_, &last_}) {
            item->bitmap.reset();
            item->bitmap.reset(CreateDIBSection(dc_.get(), &info, DIB_RGB_COLORS, &item->pixels, nullptr, 0));
            if (!item->bitmap || !item->pixels) return false;
        }
        return true;
    }

    static bool named(HANDLE object, const wchar_t* expected) {
        wchar_t name[64]{};
        DWORD size{};
        return object && GetUserObjectInformationW(object, UOI_NAME, name, sizeof(name), &size) &&
               _wcsicmp(name, expected) == 0;
    }

    static bool accessible(HMONITOR monitor, const wchar_t* name, const RECT& bounds) {
        MONITORINFOEXW current{};
        current.cbSize = sizeof(current);
        BOOL interactive = FALSE;
        DWORD size{};
        auto desktop = GetThreadDesktop(GetCurrentThreadId());
        return named(GetProcessWindowStation(), L"WinSta0") && named(desktop, L"Default") &&
               GetUserObjectInformationW(desktop, UOI_IO, &interactive, sizeof(interactive), &size) && interactive &&
               GetMonitorInfoW(monitor, &current) && EqualRect(&bounds, &current.rcMonitor) &&
               _wcsicmp(name, current.szDevice) == 0;
    }

    void drawCursor(const RECT& bounds, int w, int h) {
        CURSORINFO cursor{sizeof(CURSORINFO)};
        POINT position{};
        if (!GetCursorInfo(&cursor) || !GetPhysicalCursorPos(&position) || !PtInRect(&bounds, position)) return;
        if (!(cursor.flags & CURSOR_SHOWING) || (cursor.flags & CURSOR_SUPPRESSED) || !cursor.hCursor) {
            const auto now = std::chrono::steady_clock::now();
            if (now >= nextCheck_) {
                hasMouse_ = SystemPointer::hasMouse();
                nextCheck_ = now + std::chrono::seconds(1);
            }
            if (hasMouse_) return;
            if (!cursor.hCursor) cursor.hCursor = LoadCursorW(nullptr, MAKEINTRESOURCEW(32512));
        }
        ICONINFO icon{};
        if (!cursor.hCursor || !GetIconInfo(cursor.hCursor, &icon)) return;
        const std::unique_ptr<void, decltype(&DeleteObject)> mask(icon.hbmMask, DeleteObject), color(icon.hbmColor, DeleteObject);
        BITMAP image{};
        if (!GetObjectW(icon.hbmMask, sizeof(image), &image) || image.bmWidth <= 0 || image.bmWidth > 1024 ||
            image.bmHeight <= 0 || image.bmHeight > 2048 || icon.xHotspot > 1024 || icon.yHotspot > 1024) return;
        const auto sx = [&](int x) { return MulDiv(x, static_cast<int>(width_), w); };
        const auto sy = [&](int y) { return MulDiv(y, static_cast<int>(height_), h); };
        DrawIconEx(dc_.get(), sx(position.x - bounds.left - static_cast<int>(icon.xHotspot)),
                   sy(position.y - bounds.top - static_cast<int>(icon.yHotspot)), cursor.hCursor,
                   std::max(1, sx(image.bmWidth)), std::max(1, sy(color ? image.bmHeight : image.bmHeight / 2)),
                   0, nullptr, DI_NORMAL);
    }

    UINT width_, height_;
    const UINT outputWidth_;
    std::unique_ptr<std::remove_pointer_t<HDC>, decltype(&DeleteDC)> dc_{CreateCompatibleDC(nullptr), DeleteDC};
    Surface current_, last_;
    std::optional<BgraDownscale> scaler_;
    const std::uint32_t* output_ = nullptr;
    bool native_ = false;
    HGDIOBJ previous_ = nullptr;
    std::chrono::steady_clock::time_point nextCheck_{};
    bool hasMouse_ = true;
};
