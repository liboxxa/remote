// Test-only augmentation of --stream-test-motion-text. The driver owns a
// random named, one-byte memory map for the duration of one isolated session.
struct FeedbackMarker {
    const volatile unsigned char* marker = nullptr;
    unsigned previous = 256;

    FeedbackMarker() {
        wchar_t key[96]{};
        DWORD size = GetEnvironmentVariableW(L"ROMATE_TEST_MARKER", key, 96);
        if (size == 0 || size >= 96 || !std::wstring_view(key).starts_with(L"Local\\RomateTest-")) return;
        HANDLE handle = OpenFileMappingW(FILE_MAP_READ, FALSE, key);
        if (!handle) throw std::runtime_error("test marker is unavailable");
        marker = static_cast<unsigned char*>(MapViewOfFile(handle, FILE_MAP_READ, 0, 0, 1));
        CloseHandle(handle);
        if (!marker) throw std::runtime_error("test marker could not be mapped");
    }

    ~FeedbackMarker() {
        if (marker) UnmapViewOfFile(const_cast<const unsigned char*>(marker));
    }

    bool draw(ID3D11DeviceContext* context, const EncodeSurface& surface, bool refreshed) {
        if (!marker) return false;
        unsigned value = *marker & 15u;
        if (!refreshed && previous == value) return false;
        previous = value;
        const auto [w, h] = surface.size;
        const unsigned unit = w / 16, height = h / 32;
        const unsigned width = unit * 10, x = (w - width) / 2, y = (h - height) / 2;
        const D3D11_BOX area{x, y, 0, x + width, y + height, 1};
        // Start/stop colors, four bits and their complements. Dropped or
        // unrecognizable strips are missing samples, never a zero latency.
        const unsigned bits = 1u | (value << 1) | ((value ^ 15u) << 5);
        std::vector<std::uint32_t> pixels(width * height);
        for (unsigned row = 0; row < height; ++row) {
            for (unsigned i = 0; i < width; ++i) {
                pixels[row * width + i] = bits & (1u << (i / unit)) ? 0xffffffff : 0xff000000;
            }
        }
        context->UpdateSubresource(surface.texture.Get(), 0, &area, pixels.data(), width * 4, 0);
        return true;
    }
};
