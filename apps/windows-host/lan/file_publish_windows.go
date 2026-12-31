package main

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// A locally selected folder or bitmap is held open with DeleteOnClose by
// the desktop process. Request read access only, and allow its owner to
// retire that snapshot even if the session ends during a file read.
func openOutgoingFile(path string) (*os.File, error) {
	file, err := os.Open(path)
	if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return file, err
	}
	// Preserve the normal file sharing policy for user files. Only a
	// snapshot in the desktop's per-user workspace needs FILE_SHARE_DELETE.
	root, lookupErr := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if lookupErr != nil || !isTransferSnapshot(root, path) {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}

func isTransferSnapshot(root, path string) bool {
	if !filepath.IsAbs(root) || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false
	}
	dir := filepath.Dir(path)
	id := filepath.Base(dir)
	ext := strings.ToLower(filepath.Ext(path))
	if len(id) != 32 || (ext != ".zip" && ext != ".png") ||
		!strings.EqualFold(filepath.Dir(dir), filepath.Join(root, "Remote", "Transfer")) {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func publishNewFile(partial, target string) error {
	from, err := windows.UTF16PtrFromString(partial)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)
}
