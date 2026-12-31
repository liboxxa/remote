package main

import (
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"unsafe"
)

var (
	privacyBackgrounds sync.Map // HWND -> shared, immutable background of this opening
	privacyStretch     = gdi32.NewProc("StretchDIBits")
)

type privacyPicture struct {
	width, height int32
	pixels        []byte
}

const maxPrivacyBytes = 1280*720*4 + 10 + 4096

// The desktop application supplies a local profile directory. No image,
// path, or system lock preference is accepted through any remote channel.
func localPrivacyPicture() *privacyPicture {
	local := os.Getenv("REMOTE_PRIVACY_PROFILE")
	if !filepath.IsAbs(local) || len(local) > 2048 || len(filepath.VolumeName(local)) != 2 {
		return nil
	}
	name := filepath.Join(local, "privacy-screen.dpapi")
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxPrivacyBytes {
		return nil
	}
	f, err := os.Open(name)
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxPrivacyBytes+1))
	if err != nil {
		return nil
	}
	cleartext, err := windowsProfileData(data, true, maxPrivacyBytes)
	if err != nil {
		return nil
	}
	return parsePrivacyPicture(cleartext)
}

func parsePrivacyPicture(data []byte) *privacyPicture {
	if len(data) < 10 || string(data[:4]) != "RPP1" || data[4] > 1 || data[5] != 0 {
		return nil
	}
	w, h := int32(binary.LittleEndian.Uint16(data[6:])), int32(binary.LittleEndian.Uint16(data[8:]))
	if w < 1 || h < 1 || w > 1280 || h > 720 || len(data) != 10+int(w*h*4) {
		return nil
	}
	// Constrain luminance even when the chosen picture is pure white.
	// Exit instructions and the local status window always remain legible.
	rgb := data[10:]
	for i := 0; i < len(rgb); i += 4 {
		rgb[i], rgb[i+1], rgb[i+2], rgb[i+3] = rgb[i]/3, rgb[i+1]/3, rgb[i+2]/3, 0
	}
	return &privacyPicture{width: w, height: h, pixels: rgb}
}

func (p *privacyPicture) draw(dc uintptr, r winRect) {
	w, h := r.right-r.left, r.bottom-r.top
	if w < 1 || h < 1 || w > 65535 || h > 65535 {
		return
	}
	sw, sh := p.width, p.height
	if sw*h > sh*w {
		sw = max(1, sh*w/h)
	} else {
		sh = max(1, sw*h/w)
	}
	// BITMAPINFOHEADER, top-down, 32-bit uncompressed BGR.
	header := [10]uint32{40, uint32(p.width), uint32(-p.height), 32<<16 | 1}
	privacyStretch.Call(dc, 0, 0, uintptr(w), uintptr(h), uintptr((p.width-sw)/2), uintptr((p.height-sh)/2),
		uintptr(sw), uintptr(sh), uintptr(unsafe.Pointer(&p.pixels[0])), uintptr(unsafe.Pointer(&header[0])), 0, 0x00cc0020)
	runtime.KeepAlive(p)
}
