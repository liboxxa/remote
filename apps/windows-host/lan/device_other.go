//go:build !windows

package main

import "errors"

func protectDeviceKey([]byte, bool) ([]byte, error) {
	return nil, errors.New("persistent host identity requires Windows DPAPI")
}
