package main

import "golang.org/x/sys/windows"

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
