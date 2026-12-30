//go:build !windows

package main

import (
	"context"
	"errors"
)

var previewScreen previewSource

func localInputTick() uint64 { return 0 }

func runAttendedInput([]string) error { return errAssistance }

func prepareAttendedInput(context.Context, context.Context, context.CancelFunc, string) (inputDevice, error) {
	return nil, errAssistance
}

func openDesktopInput(context.Context, context.CancelFunc) (inputDevice, error) {
	return nil, errors.New("desktop keyboard and mouse require Windows")
}

func physicalCursor() (int32, int32, uintptr, bool) { return 0, 0, 0, false }

func cursorShapePixels(uintptr) []byte { return nil }
