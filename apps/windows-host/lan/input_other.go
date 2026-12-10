//go:build !windows

package main

import (
	"context"
	"errors"
)

func openDesktopInput(context.Context, context.CancelFunc) (inputDevice, error) {
	return nil, errors.New("desktop keyboard and mouse require Windows")
}

func physicalCursor() (int32, int32, bool) { return 0, 0, false }
