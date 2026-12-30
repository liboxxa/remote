package main

import (
	"bytes"
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

func protectDeviceKey(raw []byte, encrypted bool) ([]byte, error) {
	return windowsProfileData(raw, encrypted, 8192)
}

func windowsProfileData(raw []byte, encrypted bool, maximum int) ([]byte, error) {
	if len(raw) == 0 || len(raw) > maximum {
		return nil, errors.New("invalid Windows device key file")
	}
	in := windows.DataBlob{Size: uint32(len(raw)), Data: &raw[0]}
	var out windows.DataBlob
	var err error
	if encrypted {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	data := unsafe.Slice(out.Data, int(out.Size))
	defer clear(data)
	return bytes.Clone(data), nil
}
