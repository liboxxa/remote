// Isolated encoder fixture. Only device presence, Win32 cursor visibility and the DXGI pointer metadata are
// substituted. Capture pixels, physical pointer position, system arrow, GPU compositor and H.264 are real.
#include <windows.h>

static int mouseFreeMetrics(int index) { return index == SM_MOUSEPRESENT ? 0 : GetSystemMetrics(index); }
static BOOL mouseFreeCursor(CURSORINFO* info) {
    if (!GetCursorInfo(info)) return FALSE;
    info->flags = 0;
    info->hCursor = nullptr;
    return TRUE;
}

#define GetSystemMetrics mouseFreeMetrics
#define GetCursorInfo mouseFreeCursor
#include "../../apps/windows-host/desktop_pointer.h"
#undef GetCursorInfo
#undef GetSystemMetrics

class MouseFreeDesktopPointer : public DesktopPointer {
public:
    void update(ID3D11Device* device, IDXGIOutputDuplication* duplication, DXGI_OUTDUPL_FRAME_INFO frame) {
        frame.PointerShapeBufferSize = 0;
        frame.PointerPosition.Visible = FALSE;
        DesktopPointer::update(device, duplication, frame);
    }
};

#define DesktopPointer MouseFreeDesktopPointer
#include "../../apps/windows-host/nvenc_probe.cpp"
