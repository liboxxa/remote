package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestTransferSnapshotSharing(t *testing.T) {
	root := t.TempDir()
	id := "6f7b1e79da354b4e9248087f874652b4"
	dir := filepath.Join(root, "Romate", "Transfer", id)
	for _, name := range []string{"选择的文件夹.zip", "paste.png"} {
		if !isTransferSnapshot(root, filepath.Join(dir, name)) {
			t.Fatal("rejected desktop transfer location")
		}
	}
	for _, path := range []string{
		filepath.Join(root, id, "file.png"),
		filepath.Join(dir, "sub", "file.png"),
		filepath.Join(dir, "file.txt"),
		filepath.Join(dir, "..", "wrong", "file.zip"),
		filepath.Join(root, "Romate", "Transfer", id[:31]+"q", "file.png"),
		dir + "\\..\\" + id + "\\file.zip",
	} {
		if isTransferSnapshot(root, path) {
			t.Fatalf("unexpected snapshot: %s", path)
		}
	}
	// A file from outside the snapshot workspace should still have
	// the default os.Open sharing policy, even with a matching suffix.
	path := filepath.Join(root, "private.png")
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	holder, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, nil, windows.CREATE_NEW,
		windows.FILE_FLAG_DELETE_ON_CLOSE, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(holder)
	file, err := openOutgoingFile(path)
	if file != nil {
		file.Close()
	}
	if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("normal sharing policy changed: %v", err)
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
